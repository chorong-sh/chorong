package tick

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chorong-sh/chorong/factory/internal/agentbus"
	"github.com/chorong-sh/chorong/factory/internal/config"
	"github.com/chorong-sh/chorong/factory/internal/herdr"
	"github.com/chorong-sh/chorong/factory/internal/source"
	"github.com/chorong-sh/chorong/factory/internal/start"
	"github.com/chorong-sh/chorong/factory/internal/store"
)

func TestTickMaxWorkersStartsMultiple(t *testing.T) {
	items := []source.Item{
		readyItem("PRJ-1", "First"),
		readyItem("PRJ-2", "Second"),
		readyItem("PRJ-3", "Third"),
	}
	env := newTickEnv(t, items, true, false)
	env.eng.Config.Defaults.MaxInFlight = 3
	env.eng.Config.Sources[0].Worker = config.Worker{
		Spawner:    config.SpawnerSubagent,
		Agent:      "claude",
		MaxWorkers: 3,
	}
	env.eng.Agent = nil

	if err := env.eng.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := len(env.src.claimIDs()); got != 3 {
		t.Fatalf("claimed %d items (%v), want 3", got, env.src.claimIDs())
	}
	out := env.out.String()
	for _, id := range []string{"PRJ-1", "PRJ-2", "PRJ-3"} {
		if !strings.Contains(out, "started "+id+" (subagent)") {
			t.Fatalf("output missing started %s (subagent):\n%s", id, out)
		}
	}
}

func TestSettleRemovesWorktree(t *testing.T) {
	env := newTickEnv(t, []source.Item{readyItem("PRJ-123", "Ship it")}, true, true)
	env.eng.Config.Sources[0].Worker.Worktree = true
	repoDir := env.eng.Config.Sources[0].Cwd
	wantDir, wantBranch := start.WorktreeSpec(repoDir, "PRJ-123")
	var statusDir string
	var events []string
	env.eng.Git = func(_ context.Context, dir string) (string, error) {
		statusDir = dir
		return "", nil
	}
	env.eng.WorktreeRemove = func(_ context.Context, cwd, worktreeDir string) error {
		events = append(events, "remove:"+cwd+":"+worktreeDir)
		return nil
	}
	env.eng.BranchDelete = func(_ context.Context, cwd, branch string) error {
		events = append(events, "branch:"+cwd+":"+branch)
		return nil
	}
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-123",
		AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
	}}
	env.pulls.merged = ghPR("[PRJ-123] ship")
	if err := env.st.InsertClaim(context.Background(), store.Claim{
		Source:      "jira:acme",
		ID:          "PRJ-123",
		ClaimedAt:   env.now,
		Machine:     "test-host",
		State:       store.Started,
		UpdatedAt:   env.now,
		TabID:       "w1:t1",
		WorkspaceID: "w1",
		Worktree:    wantDir,
	}); err != nil {
		t.Fatal(err)
	}

	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if statusDir != wantDir {
		t.Fatalf("Git status dir = %q, want %q", statusDir, wantDir)
	}
	wantEvents := []string{"remove:" + repoDir + ":" + wantDir, "branch:" + repoDir + ":" + wantBranch}
	if strings.Join(events, ",") != strings.Join(wantEvents, ",") {
		t.Fatalf("cleanup events = %v, want %v", events, wantEvents)
	}
}

func TestSettlePreservesDirtyWorktree(t *testing.T) {
	env := newTickEnv(t, []source.Item{readyItem("PRJ-123", "Ship it")}, true, true)
	wantDir, _ := start.WorktreeSpec(env.eng.Config.Sources[0].Cwd, "PRJ-123")
	env.eng.Git = func(_ context.Context, dir string) (string, error) {
		if dir != wantDir {
			t.Fatalf("Git status dir = %q, want %q", dir, wantDir)
		}
		return " M uncommitted.go\n", nil
	}
	removed := false
	env.eng.WorktreeRemove = func(_ context.Context, _ string, _ string) error {
		removed = true
		return nil
	}
	branchDeleted := false
	env.eng.BranchDelete = func(_ context.Context, _, _ string) error {
		branchDeleted = true
		return nil
	}
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-123",
		AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
	}}
	env.pulls.merged = ghPR("[PRJ-123] ship")
	c := store.Claim{
		Source:      "jira:acme",
		ID:          "PRJ-123",
		ClaimedAt:   env.now,
		Machine:     "host",
		State:       store.Started,
		UpdatedAt:   env.now,
		TabID:       "w1:t1",
		WorkspaceID: "w1",
		Worktree:    wantDir,
	}
	if err := env.st.InsertClaim(context.Background(), c); err != nil {
		t.Fatal(err)
	}

	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if removed {
		t.Fatal("WorktreeRemove called on dirty worktree; want preserved")
	}
	if branchDeleted {
		t.Fatal("BranchDelete called on dirty worktree; want preserved")
	}
	out := env.out.String()
	if !strings.Contains(out, wantDir) || !strings.Contains(out, "uncommitted") {
		t.Fatalf("output missing dirty worktree warning naming %q:\n%s", wantDir, out)
	}
}

func TestSettlePreservesUnmergedWorktreeBranch(t *testing.T) {
	env := newTickEnv(t, []source.Item{readyItem("PRJ-123", "Ship it")}, true, true)
	wantDir, wantBranch := start.WorktreeSpec(env.eng.Config.Sources[0].Cwd, "PRJ-123")
	env.eng.Git = func(_ context.Context, _ string) (string, error) { return "", nil }
	removed := ""
	env.eng.WorktreeRemove = func(_ context.Context, _, worktreeDir string) error {
		removed = worktreeDir
		return nil
	}
	env.eng.BranchDelete = func(_ context.Context, _, branch string) error {
		if branch != wantBranch {
			t.Fatalf("BranchDelete branch = %q, want %q", branch, wantBranch)
		}
		return errors.New("git branch -d: error: The branch 'factory/PRJ-123' is not fully merged.")
	}
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-123",
		AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
	}}
	env.pulls.merged = ghPR("[PRJ-123] ship")
	if err := env.st.InsertClaim(context.Background(), store.Claim{
		Source:      "jira:acme",
		ID:          "PRJ-123",
		ClaimedAt:   env.now,
		Machine:     "host",
		State:       store.Started,
		UpdatedAt:   env.now,
		TabID:       "w1:t1",
		WorkspaceID: "w1",
		Worktree:    wantDir,
	}); err != nil {
		t.Fatal(err)
	}

	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatalf("Settle() error = %v", err)
	}
	if removed != wantDir {
		t.Fatalf("WorktreeRemove = %q, want %q", removed, wantDir)
	}
	out := env.out.String()
	if !strings.Contains(out, wantBranch) || !strings.Contains(out, "not fully merged") {
		t.Fatalf("output missing preserved branch warning naming %q:\n%s", wantBranch, out)
	}
}

func TestSettleReleaseDoneClaimRemovesWorktreeAndBranch(t *testing.T) {
	done := readyItem("PRJ-123", "Already done")
	done.Done = true
	env := newTickEnv(t, []source.Item{done}, true, true)
	repoDir := env.eng.Config.Sources[0].Cwd
	wantDir, wantBranch := start.WorktreeSpec(repoDir, "PRJ-123")
	var events []string
	env.eng.Git = func(_ context.Context, _ string) (string, error) { return "", nil }
	env.eng.WorktreeRemove = func(_ context.Context, cwd, worktreeDir string) error {
		events = append(events, "remove:"+cwd+":"+worktreeDir)
		return nil
	}
	env.eng.BranchDelete = func(_ context.Context, cwd, branch string) error {
		events = append(events, "branch:"+cwd+":"+branch)
		return nil
	}
	if err := env.st.InsertClaim(context.Background(), store.Claim{
		Source:    "jira:acme",
		ID:        "PRJ-123",
		ClaimedAt: env.now,
		Machine:   "host",
		State:     store.Started,
		UpdatedAt: env.now,
		Worktree:  wantDir,
	}); err != nil {
		t.Fatal(err)
	}

	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatalf("Settle() error = %v", err)
	}
	wantEvents := []string{"remove:" + repoDir + ":" + wantDir, "branch:" + repoDir + ":" + wantBranch}
	if strings.Join(events, ",") != strings.Join(wantEvents, ",") {
		t.Fatalf("cleanup events = %v, want %v", events, wantEvents)
	}
}

func TestSettleSubagentSkipsCloseTab(t *testing.T) {
	env := newTickEnv(t, []source.Item{readyItem("PRJ-123", "Ship it")}, true, true)
	env.eng.Closer = nil
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-123",
		AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
	}}
	env.pulls.merged = ghPR("[PRJ-123] ship")
	c := store.Claim{
		Source:    "jira:acme",
		ID:        "PRJ-123",
		ClaimedAt: env.now,
		Machine:   "host",
		State:     store.Started,
		UpdatedAt: env.now,
		Spawner:   config.SpawnerSubagent,
	}
	if err := env.st.InsertClaim(context.Background(), c); err != nil {
		t.Fatal(err)
	}

	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if len(env.herd.closed) != 0 {
		t.Fatalf("closed tabs = %v, want none", env.herd.closed)
	}
	got, err := env.st.LatestClaim(context.Background(), "jira:acme", "PRJ-123")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != store.Done {
		t.Fatalf("claim state = %q, want done", got.State)
	}
}

func TestTickWorktreeSlotReuseAfterSettle(t *testing.T) {
	items := []source.Item{
		readyItem("PRJ-1", "First"),
		readyItem("PRJ-2", "Second"),
	}
	env := newTickEnv(t, items, true, true)
	repoDir := filepath.Join(t.TempDir(), "monorepo")
	env.eng.Config.Defaults.MaxInFlight = 2
	env.eng.Config.Defaults.MinStartInterval = 0
	env.eng.Config.Sources[0].Cwd = repoDir
	env.eng.Config.Sources[0].Worker = config.Worker{
		Spawner:    config.SpawnerSubagent,
		Agent:      "claude",
		MaxWorkers: 2,
		Worktree:   true,
	}
	env.eng.Agent = nil
	env.eng.WorktreeAdd = func(_ context.Context, _, worktreeDir, _, _ string) error {
		return os.MkdirAll(worktreeDir, 0o755)
	}
	env.eng.WorktreeRemove = func(_ context.Context, _, worktreeDir string) error {
		return os.RemoveAll(worktreeDir)
	}

	// First tick claims PRJ-1 -> slot-1 and PRJ-2 -> slot-2.
	if err := env.eng.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	slot1Dir, _ := start.WorktreeSlotSpec(repoDir, "PRJ-1", 1)
	slot2Dir, _ := start.WorktreeSlotSpec(repoDir, "PRJ-2", 2)
	c1 := claimRow(t, env.st, "PRJ-1")
	c2 := claimRow(t, env.st, "PRJ-2")
	if c1.Worktree != slot1Dir || c2.Worktree != slot2Dir {
		t.Fatalf("worktrees = (%q, %q), want (%q, %q)", c1.Worktree, c2.Worktree, slot1Dir, slot2Dir)
	}

	// PRJ-1 merges cleanly; settle removes slot-1 while PRJ-2 remains in slot-2.
	env.pulls.merged = ghPR("[PRJ-1] First")
	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(slot1Dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("slot-1 still exists after clean settle: err=%v", err)
	}

	// Next tick starts PRJ-3 and reuses slot-1.
	env.pulls.merged = nil
	item3 := readyItem("PRJ-3", "Third")
	env.src.items["PRJ-3"] = item3
	if err := env.eng.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	c3 := claimRow(t, env.st, "PRJ-3")
	if c3.Worktree != slot1Dir {
		t.Fatalf("PRJ-3 worktree = %q, want reused %q", c3.Worktree, slot1Dir)
	}
}

func TestTickSourceMaxWorkersIgnoresUnrelatedSources(t *testing.T) {
	items := []source.Item{
		readyItem("PRJ-1", "First"),
		readyItem("PRJ-2", "Second"),
		readyItem("PRJ-3", "Third"),
		readyItem("PRJ-4", "Fourth"),
	}
	env := newTickEnv(t, items, true, false)
	env.eng.Config.Defaults.MaxInFlight = 10
	env.eng.Config.Defaults.MinStartInterval = 0
	env.eng.Config.Sources[0].Worker = config.Worker{
		Spawner:    config.SpawnerSubagent,
		Agent:      "claude",
		MaxWorkers: 3,
	}
	env.eng.Agent = nil
	env.eng.Only = "jira:acme"

	// Two open-tab active claims in unrelated sources must not consume jira:acme's 3 slots.
	otherCwd1 := filepath.Join(t.TempDir(), "other-1")
	otherCwd2 := filepath.Join(t.TempDir(), "other-2")
	env.herd.tabs = []herdr.Tab{
		{ID: "w0:tD", WorkspaceID: "w0", Label: "HIVEMIND-31", AgentStatus: herdr.AgentStatusWorking, PaneCount: 1},
		{ID: "wR:t3X", WorkspaceID: "wR", Label: "CHORONG-175", AgentStatus: herdr.AgentStatusWorking, PaneCount: 1},
	}
	env.herd.panes = []herdr.Pane{
		{ID: "w0:p1", TabID: "w0:tD", WorkspaceID: "w0", AgentStatus: herdr.AgentStatusWorking, Cwd: otherCwd1},
		{ID: "wR:p1", TabID: "wR:t3X", WorkspaceID: "wR", AgentStatus: herdr.AgentStatusWorking, Cwd: otherCwd2},
	}
	for _, c := range []store.Claim{
		{Source: "github:project-hivemind", ID: "roboco-io/project-hivemind#31", ClaimedAt: env.now, Machine: "host", State: store.Started, UpdatedAt: env.now, TabID: "w0:tD", WorkspaceID: "w0"},
		{Source: "github:chorong", ID: "chorong-sh/chorong#175", ClaimedAt: env.now, Machine: "host", State: store.Started, UpdatedAt: env.now, TabID: "wR:t3X", WorkspaceID: "wR"},
	} {
		if err := env.st.InsertClaim(context.Background(), c); err != nil {
			t.Fatal(err)
		}
	}

	if err := env.eng.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := len(env.src.claimIDs()); got != 3 {
		t.Fatalf("claimed %d items (%v), want 3; out:\n%s", got, env.src.claimIDs(), env.out.String())
	}

	// Next tick with 3 running jira:acme workers refuses PRJ-4 with max_workers 3.
	env.out.Reset()
	if err := env.eng.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := len(env.src.claimIDs()); got != 3 {
		t.Fatalf("claimed %d items (%v), want still 3", got, env.src.claimIDs())
	}
	if out := env.out.String(); !strings.Contains(out, "gate: 3 running workers (max_workers 3)") {
		t.Fatalf("second tick output = %q, want gate: 3 running workers (max_workers 3)", out)
	}
}

func TestTickWorktreeSkipsMainLeaseAndCheckoutGates(t *testing.T) {
	t.Run("worktree=true starts despite leased and dirty off-base main checkout", func(t *testing.T) {
		for _, mode := range []string{config.LeaseGateAuto, config.LeaseGateRequired} {
			t.Run(mode, func(t *testing.T) {
				env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "First")}, true, false)
				repoDir := filepath.Join(t.TempDir(), "tactics")
				env.eng.Config.Defaults.MaxInFlight = 3
				env.eng.Config.Defaults.MinStartInterval = 0
				env.eng.Config.Lease.Gate = mode
				env.eng.Config.Gate.BaseBranch = "main"
				env.eng.Config.Gate.Require = config.GateCleanAgainstBase
				env.eng.Config.Sources[0].Cwd = repoDir
				env.eng.Config.Sources[0].Worker = config.Worker{
					Spawner:    config.SpawnerSubagent,
					Agent:      "claude",
					MaxWorkers: 3,
					Worktree:   true,
				}
				env.eng.Agent = nil

				var gitCalls, leaseCalls int
				env.eng.Git = func(context.Context, string) (string, error) {
					gitCalls++
					return " M main-dirty.go\n", nil
				}
				env.eng.GitBranch = func(context.Context, string) (string, error) {
					gitCalls++
					return "other-branch", nil
				}
				env.eng.GitAhead = func(context.Context, string, string) (int, error) {
					gitCalls++
					return 2, nil
				}
				env.eng.Lease = func(context.Context, string) (agentbus.Reading, error) {
					leaseCalls++
					return agentbus.Reading{
						Guarded: true,
						Status: agentbus.Status{
							Checkout: "local:" + repoDir,
							State:    agentbus.StateHeld,
							Holder: &agentbus.Holder{
								Handle:   "herdr:local/default/wM:p39",
								Deadline: "2026-10-31T20:57:00Z",
								Why:      "stale lease",
							},
						},
					}, nil
				}
				env.eng.WorktreeAdd = func(_ context.Context, _, worktreeDir, _, _ string) error {
					return os.MkdirAll(worktreeDir, 0o755)
				}

				if err := env.eng.Tick(context.Background()); err != nil {
					t.Fatal(err)
				}
				if gitCalls != 0 || leaseCalls != 0 {
					t.Fatalf("gitCalls=%d leaseCalls=%d, want 0, 0", gitCalls, leaseCalls)
				}
				if got := env.src.claimIDs(); len(got) != 1 || got[0] != "PRJ-1" {
					t.Fatalf("claims = %v, want [PRJ-1]; out:\n%s", got, env.out.String())
				}
				wantSlot, _ := start.WorktreeSlotSpec(repoDir, "PRJ-1", 1)
				if c := claimRow(t, env.st, "PRJ-1"); c.Worktree != wantSlot {
					t.Fatalf("claim worktree = %q, want %q", c.Worktree, wantSlot)
				}
			})
		}
	})

	t.Run("worktree=false still gates on main checkout lease and dirty tree", func(t *testing.T) {
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "First")}, true, false)
		repoDir := filepath.Join(t.TempDir(), "tactics")
		env.eng.Config.Lease.Gate = config.LeaseGateAuto
		env.eng.Config.Sources[0].Cwd = repoDir
		env.eng.Config.Sources[0].Worker = config.Worker{
			Spawner:    config.SpawnerSubagent,
			Agent:      "claude",
			MaxWorkers: 3,
			Worktree:   false,
		}
		env.eng.Agent = nil
		env.eng.Git = func(context.Context, string) (string, error) {
			return " M main-dirty.go\n", nil
		}
		env.eng.Lease = func(context.Context, string) (agentbus.Reading, error) {
			return agentbus.Reading{
				Guarded: true,
				Status: agentbus.Status{
					Checkout: "local:" + repoDir,
					State:    agentbus.StateHeld,
					Holder: &agentbus.Holder{
						Handle:   "herdr:local/default/wM:p39",
						Deadline: "2026-10-31T20:57:00Z",
						Why:      "stale lease",
					},
				},
			}, nil
		}

		if err := env.eng.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := env.src.claimIDs(); len(got) != 0 {
			t.Fatalf("claims = %v, want none", got)
		}
		out := env.out.String()
		if !strings.Contains(out, "has uncommitted changes") || !strings.Contains(out, "lease held by") {
			t.Fatalf("stdout = %q, want dirty-tree and lease-held gate reasons", out)
		}
	})
}
