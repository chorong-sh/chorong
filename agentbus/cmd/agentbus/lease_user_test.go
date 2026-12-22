package main

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/adapter"
	"github.com/chorong-sh/chorong/agentbus/internal/eventlog"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
)

// userPane makes p5 the user's plain terminal pane.
func (w *leaseWorld) userPane() *leaseWorld {
	w.ad.Reach[leaseUserPane] = adapter.StateNoAgent
	w.ad.PaneHandles["p5"] = leaseUserPane
	return w
}

func TestLeasePauseIsRefusedFromAnAgentPaneAndGrantedFromAPlainOne(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t).userPane()
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	code, _, stderr := w.lease(t, "p1", "pause")
	if code != 1 || !strings.Contains(stderr, "is for the user") {
		t.Fatalf("pause from an agent pane = %d %q", code, stderr)
	}
	if code, _, stderr := w.lease(t, "p1", "resume"); code != 1 || !strings.Contains(stderr, "is for the user") {
		t.Fatalf("resume from an agent pane = %d %q", code, stderr)
	}
	out := w.mustLease(t, "p5", "pause")
	if !strings.Contains(out, "paused local:"+w.repo) {
		t.Fatalf("pause = %q", out)
	}
	status := w.mustLease(t, "p1", "status")
	if !strings.Contains(status, ": paused") || !strings.Contains(status, "holder: user") || strings.Contains(status, "bid ends") {
		t.Fatalf("status:\n%s", status)
	}
	if code, _, stderr := w.lease(t, "p1", "check"); code != 1 || !strings.Contains(stderr, "paused by the user") {
		t.Fatalf("check under the pause = %d %q", code, stderr)
	}
}

func TestLeasePauseWhileAnAgentHoldsAsksItToRelease(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t).userPane()
	stop := sync.OnceFunc(startDaemon(t, w.dirs, w.cfg))
	defer stop()
	w.mustLease(t, "p1", "claim", "--for", "40m")
	w.mustLease(t, "p2", "claim", "--for", "20m", "--urgent")
	out := w.mustLease(t, "p5", "pause")
	if !strings.Contains(out, "queued for local:"+w.repo+", position 1") || !strings.Contains(out, "asked "+leaseAlice) {
		t.Fatalf("pause = %q", out)
	}
	var st lease.Status
	if err := json.Unmarshal([]byte(w.mustLease(t, "p1", "status", "--json")), &st); err != nil {
		t.Fatal(err)
	}
	if st.Queue[0].Handle != lease.UserHolder || st.Queue[1].Handle != leaseBob {
		t.Fatalf("queue = %+v", st.Queue)
	}
	stop()
	// Alice was told bob queued, then asked by the user's pause, which
	// sends no waiting notice of its own.
	if len(w.ad.Texts) != 2 || !strings.Contains(w.ad.Texts[0], "1 waiting for") || !strings.Contains(w.ad.Texts[1], lease.PauseAskText("local:"+w.repo)) {
		t.Fatalf("deliveries = %q", w.ad.Texts)
	}
}

func TestLeasePauseWithSharesTheHoldUntilUnshare(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t).userPane()
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.mustLease(t, "p5", "pause", "--with", "p2")
	if code, _, _ := w.lease(t, "p2", "check"); code != 0 {
		t.Fatalf("check by p2 = %d", code)
	}
	if code, _, _ := w.lease(t, "p3", "check"); code != 1 {
		t.Fatalf("check by p3 = %d", code)
	}
	for _, sub := range [][]string{{"release"}, {"extend", "--for", "10m"}} {
		if code, _, stderr := w.lease(t, "p2", sub...); code != 1 || !strings.Contains(stderr, "only the user") {
			t.Fatalf("%s by p2 = %d %q", sub[0], code, stderr)
		}
	}
	if code, _, _ := w.lease(t, "p2", "resume"); code != 1 {
		t.Fatalf("resume by p2 = %d", code)
	}
	w.mustLease(t, "p5", "pause", "--with", "p3")
	js := w.mustLease(t, "p5", "status", "--json")
	var st lease.Status
	if err := json.Unmarshal([]byte(js), &st); err != nil || !slices.Equal(st.With, []string{leaseBob, leaseCarol}) {
		t.Fatalf("status --json = %s, %v", js, err)
	}
	if text := w.mustLease(t, "p5", "status"); !strings.Contains(text, "with: "+leaseBob+", "+leaseCarol) {
		t.Fatalf("status:\n%s", text)
	}
	if out := w.mustLease(t, "p5", "unshare", "p2"); !strings.Contains(out, "unshared") {
		t.Fatalf("unshare = %q", out)
	}
	if code, _, _ := w.lease(t, "p2", "check"); code != 1 {
		t.Fatalf("check by p2 after unshare = %d", code)
	}
	if code, _, stderr := w.lease(t, "p5", "unshare"); code != 2 || !strings.Contains(stderr, "name") {
		t.Fatalf("unshare of nobody = %d %q", code, stderr)
	}
	events := strings.Join(w.leaseEvents(t), "\n")
	for _, want := range []string{eventlog.EventLeasePause, eventlog.EventLeaseWith, eventlog.EventLeaseUnshare} {
		if !strings.Contains(events, want+" "+lease.UserHolder) {
			t.Errorf("events are missing %s:\n%s", want, events)
		}
	}
}

func TestLeaseResumeRefusesADirtyTree(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t).userPane()
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.mustLease(t, "p5", "pause")
	writeFile(t, filepath.Join(w.repo, "a.txt"), []byte("changed\n"))
	for _, args := range [][]string{{"resume"}, {"resume", "--as-is"}} {
		code, _, stderr := w.lease(t, "p5", args...)
		if code != 1 || !strings.Contains(stderr, "a.txt") {
			t.Fatalf("%v with a dirty tree = %d %q", args, code, stderr)
		}
	}
	if status := w.mustLease(t, "p5", "status"); !strings.Contains(status, ": paused") {
		t.Fatalf("status after a refused resume:\n%s", status)
	}
}

func TestLeaseResumeAsIsLeavesTheBranchAndGrantsTheNextWaiter(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t).userPane()
	stop := sync.OnceFunc(startDaemon(t, w.dirs, w.cfg))
	defer stop()
	w.mustLease(t, "p5", "pause", "--with", "p3")
	w.mustLease(t, "p2", "claim", "--for", "20m")
	w.git(t, w.repo, "switch", "-q", "-c", "feature")
	out := w.mustLease(t, "p5", "resume", "--as-is")
	if !strings.Contains(out, "kept feature as is; no switch or pull\n") || !strings.Contains(out, "resumed local:"+w.repo+"; granted to "+leaseBob) || strings.Contains(out, "pulled") {
		t.Fatalf("resume --as-is = %q", out)
	}
	if branch := w.git(t, w.repo, "branch", "--show-current"); branch != "feature" {
		t.Fatalf("branch = %q", branch)
	}
	if code, _, _ := w.lease(t, "p2", "check"); code != 0 {
		t.Fatalf("check by the new holder = %d", code)
	}
	if code, _, _ := w.lease(t, "p3", "check"); code != 1 {
		t.Fatalf("check by a --with pane after resume = %d", code)
	}
	events := strings.Join(w.leaseEvents(t), "\n")
	if !strings.Contains(events, eventlog.EventLeaseResume+" "+lease.UserHolder) {
		t.Fatalf("events:\n%s", events)
	}
	stop()
	if len(w.ad.Texts) != 1 || !strings.Contains(w.ad.Texts[0], "[lease] granted local:"+w.repo) {
		t.Fatalf("deliveries = %q", w.ad.Texts)
	}
}

func TestLeaseResumeSwitchesToTheDefaultBranch(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t).userPane()
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.mustLease(t, "p5", "pause")
	w.git(t, w.repo, "switch", "-q", "-c", "feature")
	out := w.mustLease(t, "p5", "resume")
	if !strings.Contains(out, "switched feature -> main\npulled: already up to date\nresumed local:"+w.repo+"; checkout free\n") {
		t.Fatalf("resume = %q", out)
	}
	w.assertCleanOnMain(t)
}

func TestLeaseResumeAfterTheUserAdopted(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t).userPane()
	w.noProcs()
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.dirty(t)
	w.mustLease(t, "p1", "claim", "--for", "40m")
	w.mustLease(t, "p5", "adopt")
	out := w.mustLease(t, "p5", "resume")
	if !strings.Contains(out, "granted to "+leaseAlice) {
		t.Fatalf("resume after adopt = %q", out)
	}
}

func TestLeaseResumeWhileQueuedWithdrawsThePause(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t).userPane()
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.mustLease(t, "p1", "claim", "--for", "40m")
	w.mustLease(t, "p5", "pause")
	writeFile(t, filepath.Join(w.repo, "a.txt"), []byte("alice's work\n"))
	out := w.mustLease(t, "p5", "resume")
	if !strings.Contains(out, "withdrew") {
		t.Fatalf("resume while queued = %q", out)
	}
	if status := w.mustLease(t, "p1", "status"); strings.Contains(status, "user") {
		t.Fatalf("status:\n%s", status)
	}
	if got := w.git(t, w.repo, "status", "--porcelain"); got == "" {
		t.Fatal("withdrawing the pause touched the tree")
	}
}

func TestLeaseTakeoverFromPlainHerdrPaneAndAdoptRecovery(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	w.noProcs()
	now := w.cfg.Now()
	w.cfg.Now = func() time.Time { return now }
	w.cfg.LeaseTiming.Takeover = lease.TakeoverLog
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()

	w.mustLease(t, "p1", "claim", "--for", "40m")
	// Agent pane cannot run takeover.
	if code, _, stderr := w.lease(t, "p2", "takeover"); code != 1 || !strings.Contains(stderr, "is for the user") {
		t.Fatalf("takeover from agent pane = %d %q", code, stderr)
	}
	// Advance past deadline and make holder pane unknown (adapter error).
	now = now.Add(time.Hour)
	w.ad.StateErr = map[string]error{leaseAlice: errors.New("herdr socket down")}

	// p6 is a plain herdr shell pane (HERDR_PANE_ID=p6, absent from agent list).
	// Attempting adopt on a held lease explains to run takeover first.
	if code, _, stderr := w.lease(t, "p6", "adopt"); code != 1 || !strings.Contains(stderr, "does not need adopt") || !strings.Contains(stderr, "agentbus lease takeover") {
		t.Fatalf("adopt on held lease from plain pane = %d %q", code, stderr)
	}
	out := w.mustLease(t, "p6", "takeover")
	for _, want := range []string{"took over local:" + w.repo + " from " + leaseAlice, "needs-adopt", "agentbus lease adopt"} {
		if !strings.Contains(out, want) {
			t.Errorf("takeover output missing %q:\n%s", want, out)
		}
	}
	// User adopts from the same plain herdr shell pane, then resumes to free it.
	w.mustLease(t, "p6", "adopt")
	res := w.mustLease(t, "p6", "resume")
	if !strings.Contains(res, "checkout free") {
		t.Fatalf("resume after takeover+adopt = %q", res)
	}
}

func TestLeaseAdoptAndResumeOnOverdueNeedsAdoptDoesNotRegrantStuckHolder(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t).userPane()
	w.noProcs()
	now := w.cfg.Now()
	w.cfg.Now = func() time.Time { return now }
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()

	w.dirty(t)
	w.mustLease(t, "p1", "claim", "--for", "15m")
	w.mustLease(t, "p2", "claim", "--for", "20m")

	// Advance past p1's bid so p1 is a stuck overdue needs-adopt holder.
	now = now.Add(40 * time.Minute)
	w.mustLease(t, "p5", "adopt")
	res := w.mustLease(t, "p5", "resume")
	if !strings.Contains(res, "granted to "+leaseBob) || strings.Contains(res, leaseAlice) {
		t.Fatalf("resume after user adopt of overdue needs-adopt = %q, want granted to %s", res, leaseBob)
	}
}

func TestLeaseTakeoverOnStuckNeedsAdoptEvictsHolder(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t).userPane()
	w.noProcs()
	now := w.cfg.Now()
	w.cfg.Now = func() time.Time { return now }
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()

	w.dirty(t)
	w.mustLease(t, "p1", "claim", "--for", "15m")
	now = now.Add(40 * time.Minute)

	out := w.mustLease(t, "p5", "takeover")
	if !strings.Contains(out, "took over local:"+w.repo+" from "+leaseAlice) {
		t.Fatalf("takeover of overdue needs-adopt = %q", out)
	}
	w.mustLease(t, "p5", "adopt")
	res := w.mustLease(t, "p5", "resume")
	if !strings.Contains(res, "checkout free") {
		t.Fatalf("resume after takeover+adopt = %q, want checkout free", res)
	}
}
