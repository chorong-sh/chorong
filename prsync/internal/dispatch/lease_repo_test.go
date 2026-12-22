package dispatch

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/prsync/internal/config"
	"github.com/chorong-sh/chorong/prsync/internal/herdr"
	"github.com/chorong-sh/chorong/prsync/internal/scan"
)

func gitRepoWithOrigin(t *testing.T, repo string) string {
	t.Helper()
	dir := gitRepo(t)
	runGit(t, dir, "remote", "add", "origin", "git@github.com:"+repo+".git")
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks(%q): %v", dir, err)
	}
	return resolved
}

func prForRepo(repo string, num int, paneID, tabID string) scan.PR {
	pr := fixtureEligiblePR()
	pr.Repo = repo
	pr.Number = num
	id := "PROJ-" + itoa(num)
	pr.Identifier = &id
	pr.Head = "fix-" + itoa(num)
	pr.HeadSHA = "sha-" + itoa(num)
	pr.URL = "https://github.com/" + repo + "/pull/" + itoa(num)
	pane := paneID
	pr.Tab = &scan.Tab{
		TabID:       tabID,
		PaneID:      &pane,
		WorkspaceID: "w2",
		Label:       id,
		AgentStatus: "idle",
	}
	pr.BlockingComments = []scan.Comment{{
		ThreadID:  "PRRT_" + itoa(num),
		CommentID: "PRRC_" + itoa(num),
		Author:    "reviewer",
		Path:      "a.go",
		URL:       pr.URL + "#r1",
		Body:      "fix this",
	}}
	return pr
}

func TestOtherRepoUnguardedSkipsMainCheckoutLease(t *testing.T) {
	t.Parallel()

	mainDir := gitRepoWithOrigin(t, "acme/main")
	lease := &fakeLease{
		guardedByPath: map[string]bool{mainDir: true},
		statusByPath: map[string]LeaseStatus{
			mainDir: {Checkout: "local:" + mainDir, State: "held", Holder: &LeaseHolder{Handle: "h1", Name: "pm/main"}},
		},
		all: []LeaseStatus{
			{Checkout: "local:" + mainDir, State: "held", Holder: &LeaseHolder{Handle: "h1", Name: "pm/main"}},
		},
	}

	t.Run("idle tabs pass gate despite held main lease", func(t *testing.T) {
		t.Parallel()
		cfg := signalCfg(mainDir)
		cfg.TargetRepo = "acme/other"
		got := gateWith(t, Probes{Lease: lease}, cfg, idleAgent("w3:p2", "w3:t2"))
		if !got.Safe || len(got.Busy) != 0 {
			t.Fatalf("result = %+v, want safe for unguarded second repo", got)
		}
	})

	t.Run("other gate signals apply when unguarded", func(t *testing.T) {
		t.Parallel()
		cfg := signalCfg(mainDir)
		cfg.TargetRepo = "acme/other"
		got := gateWith(t, Probes{Lease: lease}, cfg, workingAgent("w3:p2", "w3:t2"))
		if got.Safe || len(got.Busy) != 1 || got.Busy[0].Signal != SignalWorking {
			t.Fatalf("result = %+v, want working signal for unguarded second repo", got)
		}
	})

	t.Run("dirty main checkout does not block other repo", func(t *testing.T) {
		t.Parallel()
		dirtyMain := gitRepoWithOrigin(t, "acme/main")
		writeTestFile(t, filepath.Join(dirtyMain, "a.txt"), "dirty\n")
		l := &fakeLease{
			guardedByPath: map[string]bool{dirtyMain: true},
			statusByPath: map[string]LeaseStatus{
				dirtyMain: {Checkout: "local:" + dirtyMain, State: "held", Holder: &LeaseHolder{Handle: "h1", Name: "pm/main"}},
			},
			all: []LeaseStatus{
				{Checkout: "local:" + dirtyMain, State: "held", Holder: &LeaseHolder{Handle: "h1", Name: "pm/main"}},
			},
		}
		cfg := signalCfg(dirtyMain)
		cfg.TargetRepo = "acme/other"
		got := gateWith(t, Probes{Lease: l}, cfg, idleAgent("w3:p2", "w3:t2"))
		if !got.Safe || got.Reason != "" {
			t.Fatalf("result = %+v, want safe despite dirty main checkout", got)
		}
	})

	t.Run("main repo PR is unchanged and still held by main lease", func(t *testing.T) {
		t.Parallel()
		cfg := signalCfg(mainDir)
		cfg.TargetRepo = "acme/main"
		got := gateWith(t, Probes{Lease: lease}, cfg, idleAgent("w3:p2", "w3:t2"))
		if got.Safe || len(got.Busy) != 1 || got.Busy[0].Signal != SignalLease || got.Busy[0].Checkout != mainDir {
			t.Fatalf("result = %+v, want main repo held by main lease", got)
		}
	})
}

func TestOtherRepoGuardedInLeaseCheckoutsGatesOnItsLease(t *testing.T) {
	t.Parallel()

	mainDir := gitRepoWithOrigin(t, "acme/main")
	otherDir := gitRepoWithOrigin(t, "acme/other")

	t.Run("discovered via agentbus lease list when other is held and main is free", func(t *testing.T) {
		t.Parallel()
		lease := &fakeLease{
			guardedByPath: map[string]bool{mainDir: true, otherDir: true},
			statusByPath: map[string]LeaseStatus{
				mainDir:  {Checkout: "local:" + mainDir, State: "free"},
				otherDir: {Checkout: "local:" + otherDir, State: "held", Holder: &LeaseHolder{Handle: "h2", Name: "pm/other"}},
			},
			all: []LeaseStatus{
				{Checkout: "local:" + mainDir, State: "free"},
				{Checkout: "local:" + otherDir, State: "held", Holder: &LeaseHolder{Handle: "h2", Name: "pm/other"}},
			},
		}
		cfg := signalCfg(mainDir)
		cfg.TargetRepo = "acme/other"
		got := gateWith(t, Probes{Lease: lease}, cfg, idleAgent("w3:p2", "w3:t2"))
		if got.Safe || len(got.Busy) != 1 || got.Busy[0].Signal != SignalLease || got.Busy[0].Checkout != otherDir || !strings.Contains(got.Busy[0].Detail, "pm/other") {
			t.Fatalf("result = %+v, want lease hold on %s by pm/other", got, otherDir)
		}
	})

	t.Run("discovered via agentbus lease list when other is free and main is held", func(t *testing.T) {
		t.Parallel()
		lease := &fakeLease{
			guardedByPath: map[string]bool{mainDir: true, otherDir: true},
			statusByPath: map[string]LeaseStatus{
				mainDir:  {Checkout: "local:" + mainDir, State: "held", Holder: &LeaseHolder{Handle: "h1", Name: "pm/main"}},
				otherDir: {Checkout: "local:" + otherDir, State: "free"},
			},
			all: []LeaseStatus{
				{Checkout: "local:" + mainDir, State: "held", Holder: &LeaseHolder{Handle: "h1", Name: "pm/main"}},
				{Checkout: "local:" + otherDir, State: "free"},
			},
		}
		cfg := signalCfg(mainDir)
		cfg.TargetRepo = "acme/other"
		// Working tab does not hold a free guarded checkout: the lease decides alone.
		got := gateWith(t, Probes{Lease: lease}, cfg, workingAgent("w3:p2", "w3:t2"))
		if !got.Safe || len(got.Busy) != 0 {
			t.Fatalf("result = %+v, want safe when other repo lease is free", got)
		}
	})

	t.Run("discovered via target tab cwd even when lease all is empty", func(t *testing.T) {
		t.Parallel()
		lease := &fakeLease{
			guardedByPath: map[string]bool{mainDir: true, otherDir: true},
			statusByPath: map[string]LeaseStatus{
				mainDir:  {Checkout: "local:" + mainDir, State: "free"},
				otherDir: {Checkout: "local:" + otherDir, State: "held", Holder: &LeaseHolder{Handle: "h2", Name: "pm/tab"}},
			},
		}
		cfg := signalCfg(mainDir)
		cfg.TargetRepo = "acme/other"
		cfg.TargetPane = "w3:p2"
		tabAgent := idleAgent("w3:p2", "w3:t2")
		tabAgent.Cwd = otherDir
		got := gateWith(t, Probes{Lease: lease}, cfg, tabAgent)
		if got.Safe || len(got.Busy) != 1 || got.Busy[0].Signal != SignalLease || got.Busy[0].Checkout != otherDir {
			t.Fatalf("result = %+v, want lease hold on %s via tab cwd", got, otherDir)
		}
	})

	t.Run("configured via per-repo open_tabs_cwd", func(t *testing.T) {
		t.Parallel()
		lease := &fakeLease{
			guardedByPath: map[string]bool{mainDir: true, otherDir: true},
			statusByPath: map[string]LeaseStatus{
				mainDir:  {Checkout: "local:" + mainDir, State: "held", Holder: &LeaseHolder{Handle: "h1", Name: "pm/main"}},
				otherDir: {Checkout: "local:" + otherDir, State: "held", Holder: &LeaseHolder{Handle: "h2", Name: "pm/other"}},
			},
		}
		cfg := signalCfg(mainDir)
		cfg.OpenTabsRepoCwd = map[string]map[string]string{
			config.LocalMachine: {"acme/other": otherDir},
		}
		cfg.TargetRepo = "acme/other"
		got := gateWith(t, Probes{Lease: lease}, cfg, idleAgent("w3:p2", "w3:t2"))
		if got.Safe || len(got.Busy) != 1 || got.Busy[0].Signal != SignalLease || got.Busy[0].Checkout != otherDir {
			t.Fatalf("result = %+v, want lease hold on configured %s", got, otherDir)
		}
		if lease.allN != 0 {
			t.Fatalf("all calls = %d, want 0 when per-repo checkout is configured", lease.allN)
		}
	})

	t.Run("configured per-repo open_tabs_cwd unguarded skips main lease", func(t *testing.T) {
		t.Parallel()
		lease := &fakeLease{
			guardedByPath: map[string]bool{mainDir: true, otherDir: false},
			statusByPath: map[string]LeaseStatus{
				mainDir: {Checkout: "local:" + mainDir, State: "held", Holder: &LeaseHolder{Handle: "h1", Name: "pm/main"}},
			},
		}
		cfg := signalCfg(mainDir)
		cfg.OpenTabsRepoCwd = map[string]map[string]string{
			config.LocalMachine: {"acme/other": otherDir},
		}
		cfg.TargetRepo = "acme/other"
		got := gateWith(t, Probes{Lease: lease}, cfg, idleAgent("w3:p2", "w3:t2"))
		if !got.Safe || len(got.Busy) != 0 {
			t.Fatalf("result = %+v, want safe for unguarded configured other repo", got)
		}
	})
}

func TestRemoteGatePerRepoCheckoutAndUnguardedSecondRepo(t *testing.T) {
	t.Parallel()

	const macMain = "/Users/me/src/main"
	const macOther = "/Users/me/src/other"
	localMain := gitRepoWithOrigin(t, "acme/main")

	t.Run("per-repo machine_checkouts gates other repo on its lease", func(t *testing.T) {
		t.Parallel()
		cfg := macCfg()
		cfg.MachineCheckouts = map[string]string{"mac": macMain}
		cfg.MachineRepoCheckouts = map[string]map[string]string{"mac": {"acme/other": macOther}}
		cfg.TargetRepo = "acme/other"
		lease := &fakeLease{all: []LeaseStatus{
			{Checkout: "mac:" + macMain, State: "held", Holder: &LeaseHolder{Handle: "h1", Name: "pm/main"}},
			{Checkout: "mac:" + macOther, State: "free"},
		}}
		got, err := macGate(t, cfg, fakeRemote{}, lease)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Safe || got.LeaseKey != "mac:"+macOther {
			t.Fatalf("result = %+v, want safe with lease_key mac:%s", got, macOther)
		}

		// Now hold macOther while macMain is free.
		lease.all = []LeaseStatus{
			{Checkout: "mac:" + macMain, State: "free"},
			{Checkout: "mac:" + macOther, State: "held", Holder: &LeaseHolder{Handle: "h2", Name: "pm/other"}},
		}
		got, err = macGate(t, cfg, fakeRemote{}, lease)
		if err != nil {
			t.Fatal(err)
		}
		if got.Safe || len(got.Busy) != 1 || got.Busy[0].Checkout != macOther || got.LeaseKey != "mac:"+macOther {
			t.Fatalf("result = %+v, want held on mac:%s", got, macOther)
		}
	})

	t.Run("per-repo machine_checkouts only for main treats other repo as unguarded", func(t *testing.T) {
		t.Parallel()
		cfg := macCfg()
		cfg.MachineCheckouts = nil
		cfg.MachineRepoCheckouts = map[string]map[string]string{"mac": {"acme/main": macMain}}
		cfg.TargetRepo = "acme/other"
		lease := &fakeLease{all: []LeaseStatus{
			{Checkout: "mac:" + macMain, State: "held", Holder: &LeaseHolder{Handle: "h1", Name: "pm/main"}},
		}}
		got, err := macGate(t, cfg, fakeRemote{}, lease)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Safe || got.LeaseKey != "" {
			t.Fatalf("result = %+v, want safe with empty lease_key for unmapped second repo", got)
		}
	})

	t.Run("unscoped machine_checkouts skips main lease when local dispatch checkout repo differs", func(t *testing.T) {
		t.Parallel()
		cfg := macCfg()
		cfg.Checkout = localMain
		cfg.MachineCheckouts = map[string]string{"mac": macMain}
		cfg.TargetRepo = "acme/other"
		lease := &fakeLease{all: []LeaseStatus{
			{Checkout: "mac:" + macMain, State: "held", Holder: &LeaseHolder{Handle: "h1", Name: "pm/main"}},
		}}
		got, err := macGate(t, cfg, fakeRemote{}, lease)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Safe || got.LeaseKey != "" {
			t.Fatalf("result = %+v, want safe for unguarded second repo on mac", got)
		}

		// Tab on mac in macOther whose lease is in Lease.All is gated on macOther.
		cfg.TargetPane = "w3:p2"
		mac := fakeRemote{agents: []herdr.Agent{agentIn(idleAgent("w3:p2", "w3:t2"), macOther)}}
		lease.all = []LeaseStatus{
			{Checkout: "mac:" + macMain, State: "free"},
			{Checkout: "mac:" + macOther, State: "held", Holder: &LeaseHolder{Handle: "h2", Name: "pm/other"}},
		}
		got, err = macGate(t, cfg, mac, lease)
		if err != nil {
			t.Fatal(err)
		}
		if got.Safe || len(got.Busy) != 1 || got.Busy[0].Checkout != macOther || got.LeaseKey != "mac:"+macOther {
			t.Fatalf("result = %+v, want held on mac:%s discovered from tab cwd", got, macOther)
		}
	})
}

func TestDispatchMultiRepoDryAndLiveGateIsolation(t *testing.T) {
	t.Parallel()

	mainDir := gitRepoWithOrigin(t, "acme/main")
	otherDir := gitRepoWithOrigin(t, "acme/other")

	t.Run("dry-run annotates main PR as held and unguarded second repo PR as clean", func(t *testing.T) {
		t.Parallel()
		cfg, store := liveCfg(t)
		cfg.DryRun = true
		cfg.Checkout = mainDir
		cfg.GateLease = "auto"
		lease := &fakeLease{
			guardedByPath: map[string]bool{mainDir: true},
			statusByPath: map[string]LeaseStatus{
				mainDir: {Checkout: "local:" + mainDir, State: "held", Holder: &LeaseHolder{Handle: "h1", Name: "pm/main"}},
			},
			all: []LeaseStatus{
				{Checkout: "local:" + mainDir, State: "held", Holder: &LeaseHolder{Handle: "h1", Name: "pm/main"}},
			},
		}
		prs := []scan.PR{
			prForRepo("acme/main", 1, "w2:p1", "w2:t1"),
			prForRepo("acme/other", 2, "w2:p2", "w2:t2"),
		}
		h := &scriptHerdr{lists: [][]herdr.Agent{{idleAgent("w2:p1", "w2:t1"), idleAgent("w2:p2", "w2:t2")}}}
		doc, err := Run(WithProbes(context.Background(), Probes{Lease: lease}), h, store, cfg, Request{
			Doc: scan.Document{PRs: prs},
		}, fixtureNow)
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if len(doc.Results) != 2 {
			t.Fatalf("results = %+v, want 2", doc.Results)
		}
		if doc.Results[0].Repo != "acme/main" || doc.Results[0].GateSignal != SignalLease {
			t.Fatalf("main result = %+v, want lease hold", doc.Results[0])
		}
		if doc.Results[1].Repo != "acme/other" || doc.Results[1].GateSignal != "" || doc.Results[1].Detail != "" {
			t.Fatalf("other result = %+v, want no lease hold", doc.Results[1])
		}
	})

	t.Run("live dispatch sends to unguarded second repo while main lease is held", func(t *testing.T) {
		t.Parallel()
		cfg, store := liveCfg(t)
		cfg.Checkout = mainDir
		cfg.GateLease = "auto"
		cfg.GateTimeout = 50 * time.Millisecond
		lease := &fakeLease{
			guardedByPath: map[string]bool{mainDir: true},
			statusByPath: map[string]LeaseStatus{
				mainDir: {Checkout: "local:" + mainDir, State: "held", Holder: &LeaseHolder{Handle: "h1", Name: "pm/main"}},
			},
			all: []LeaseStatus{
				{Checkout: "local:" + mainDir, State: "held", Holder: &LeaseHolder{Handle: "h1", Name: "pm/main"}},
			},
		}
		h := newConcurrentHerdr()
		h.setStatus("w2:p2", "idle")
		doc, err := Run(WithProbes(context.Background(), Probes{Lease: lease}), h, store, cfg, Request{
			Doc: scan.Document{PRs: []scan.PR{prForRepo("acme/other", 2, "w2:p2", "w2:t2")}},
		}, fixtureNow)
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if len(doc.Results) != 1 || doc.Results[0].Action != ActionDispatched {
			t.Fatalf("results = %+v, want dispatched", doc.Results)
		}
	})

	t.Run("parallel dispatch gates second repo on its own guarded checkout or unguarded", func(t *testing.T) {
		t.Parallel()
		cfg, store := parallelCfg(t, 2, mainDir)
		cfg.OpenTabsRepoCwd = map[string]map[string]string{
			config.LocalMachine: {"acme/other": otherDir},
		}
		lease := &fakeLease{
			guardedByPath: map[string]bool{mainDir: true, otherDir: true},
			statusByPath: map[string]LeaseStatus{
				mainDir:  {Checkout: "local:" + mainDir, State: "held", Holder: &LeaseHolder{Handle: "h1", Name: "pm/main"}},
				otherDir: {Checkout: "local:" + otherDir, State: "free"},
			},
		}
		h := newConcurrentHerdr()
		h.setStatus("w2:p2", "idle")
		doc, err := Run(WithProbes(context.Background(), Probes{Lease: lease}), h, store, cfg, Request{
			Doc: scan.Document{PRs: []scan.PR{prForRepo("acme/other", 2, "w2:p2", "w2:t2")}},
		}, fixtureNow)
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if len(doc.Results) != 1 || doc.Results[0].Action != ActionDispatched {
			t.Fatalf("results = %+v, want dispatched", doc.Results)
		}
	})

	t.Run("parallel dispatch lets unguarded second repo proceed while main lease is held", func(t *testing.T) {
		t.Parallel()
		cfg, store := parallelCfg(t, 2, mainDir)
		lease := &fakeLease{
			guardedByPath: map[string]bool{mainDir: true},
			statusByPath: map[string]LeaseStatus{
				mainDir: {Checkout: "local:" + mainDir, State: "held", Holder: &LeaseHolder{Handle: "h1", Name: "pm/main"}},
			},
			all: []LeaseStatus{
				{Checkout: "local:" + mainDir, State: "held", Holder: &LeaseHolder{Handle: "h1", Name: "pm/main"}},
			},
		}
		h := newConcurrentHerdr()
		h.setStatus("w2:p2", "idle")
		doc, err := Run(WithProbes(context.Background(), Probes{Lease: lease}), h, store, cfg, Request{
			Doc: scan.Document{PRs: []scan.PR{prForRepo("acme/other", 2, "w2:p2", "w2:t2")}},
		}, fixtureNow)
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if len(doc.Results) != 1 || doc.Results[0].Action != ActionDispatched {
			t.Fatalf("results = %+v, want dispatched", doc.Results)
		}
	})

	t.Run("open_missing_tabs dry-run uses per-repo open_tabs_cwd", func(t *testing.T) {
		t.Parallel()
		cfg, store := liveCfg(t)
		cfg.DryRun = true
		cfg.OpenMissingTabs = true
		cfg.OpenTabsCwd = map[string]string{config.LocalMachine: mainDir}
		cfg.OpenTabsRepoCwd = map[string]map[string]string{
			config.LocalMachine: {"acme/other": otherDir},
		}
		pr := prForRepo("acme/other", 2, "w2:p2", "w2:t2")
		pr.Tab = nil
		doc, err := Run(context.Background(), &scriptHerdr{lists: [][]herdr.Agent{{}}}, store, cfg, Request{
			Doc: scan.Document{PRs: []scan.PR{pr}},
		}, fixtureNow)
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if len(doc.Results) != 1 || doc.Results[0].Action != ActionWouldOpenTab || !strings.Contains(doc.Results[0].Detail, "cwd "+otherDir) {
			t.Fatalf("results = %+v, want would_open_tab with cwd %s", doc.Results, otherDir)
		}
	})
}
