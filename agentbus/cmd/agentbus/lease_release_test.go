package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/chorong-sh/chorong/agentbus/internal/daemon"
	"github.com/chorong-sh/chorong/agentbus/internal/eventlog"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
)

func (w *leaseWorld) git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...) //nolint:gosec // G204: test git in a temp repo
	cmd.Env = w.base
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// pushUpstream lands a commit adding file on origin's main from another
// clone.
func (w *leaseWorld) pushUpstream(t *testing.T, file string) {
	t.Helper()
	other := filepath.Join(t.TempDir(), "other")
	w.git(t, w.repo, "clone", "-q", w.origin, other)
	writeFile(t, filepath.Join(other, file), []byte("upstream\n"))
	w.git(t, other, "add", file)
	w.git(t, other, "commit", "-q", "-m", "upstream")
	w.git(t, other, "push", "-q", "origin", "main")
}

func (w *leaseWorld) leaseEvents(t *testing.T) []string {
	t.Helper()
	lines, err := eventlog.Open(w.dirs.StateDir).Read(eventlog.Filter{Name: "local:" + w.repo})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range lines {
		ev, err := eventlog.Parse(line)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, ev.Event+" "+ev.Actor)
	}
	return out
}

func TestLeaseReleaseSwitchesPullsAndWakesTheNextWaiter(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.mustLease(t, "p1", "claim", "--for", "40m")
	w.mustLease(t, "p2", "claim", "--for", "20m", "--why", "issue 624")

	// The holder works on a feature branch and leaves an unpushed commit.
	w.git(t, w.repo, "switch", "-q", "-c", "feature")
	writeFile(t, filepath.Join(w.repo, "f.txt"), []byte("f\n"))
	w.git(t, w.repo, "add", "f.txt")
	w.git(t, w.repo, "commit", "-q", "-m", "feature")
	w.pushUpstream(t, "up.txt")

	out := w.mustLease(t, "p1", "release")
	for _, want := range []string{"switched feature -> main\n", "pulled: ", "released local:" + w.repo + "; granted to " + leaseBob} {
		if !strings.Contains(out, want) {
			t.Errorf("release output is missing %q:\n%s", want, out)
		}
	}
	if branch := w.git(t, w.repo, "branch", "--show-current"); branch != "main" {
		t.Fatalf("branch after release = %q", branch)
	}
	if _, err := os.Stat(filepath.Join(w.repo, "up.txt")); err != nil {
		t.Fatalf("release did not pull: %v", err)
	}
	status := w.mustLease(t, "p1", "status")
	if !strings.Contains(status, "held") || !strings.Contains(status, "holder: "+leaseBob) {
		t.Fatalf("status after release:\n%s", status)
	}
	if code, _, _ := w.lease(t, "p2", "check"); code != 0 {
		t.Fatalf("new holder check = %d", code)
	}
	// Alice was told bob queued, then bob was woken.
	if len(w.ad.Texts) != 2 || !strings.Contains(w.ad.Texts[0], "[lease] 1 waiting for local:"+w.repo+": "+leaseBob+" (issue 624, for 20m).") {
		t.Fatalf("deliveries = %q", w.ad.Texts)
	}
	wake := w.ad.Texts[1]
	if !strings.Contains(wake, "[lease] granted local:"+w.repo+" until ") || !strings.Contains(wake, "(for: issue 624); checkout on main. Release with: agentbus lease release") {
		t.Fatalf("wake message = %q", wake)
	}
	events := strings.Join(w.leaseEvents(t), "\n")
	for _, want := range []string{eventlog.EventLeaseRelease + " " + leaseAlice, eventlog.EventLeaseGrant + " " + leaseBob} {
		if !strings.Contains(events, want) {
			t.Errorf("events are missing %q:\n%s", want, events)
		}
	}
}

func TestLeaseReleaseRefusesADirtyTree(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.mustLease(t, "p1", "claim", "--for", "40m")
	w.mustLease(t, "p2", "claim", "--for", "20m")
	writeFile(t, filepath.Join(w.repo, "a.txt"), []byte("changed\n"))
	writeFile(t, filepath.Join(w.repo, "new.txt"), []byte("new\n"))

	code, _, stderr := w.lease(t, "p1", "release")
	if code != 1 || !strings.Contains(stderr, "not clean") || !strings.Contains(stderr, "a.txt") || !strings.Contains(stderr, "new.txt") {
		t.Fatalf("dirty release = %d %q", code, stderr)
	}
	if status := w.mustLease(t, "p1", "status"); !strings.Contains(status, "held") || !strings.Contains(status, "holder: "+leaseAlice) {
		t.Fatalf("status after refused release:\n%s", status)
	}
	// Only the notice that bob queued.
	if len(w.ad.Texts) != 1 || !strings.Contains(w.ad.Texts[0], "1 waiting for") {
		t.Fatalf("deliveries = %q", w.ad.Texts)
	}
}

func TestLeaseReleaseRefusesAMidRebaseTree(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.mustLease(t, "p1", "claim", "--for", "40m")
	if err := os.Mkdir(filepath.Join(w.repo, ".git", "rebase-merge"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := w.lease(t, "p1", "release")
	if code != 1 || !strings.Contains(stderr, "rebase in progress") {
		t.Fatalf("mid-rebase release = %d %q", code, stderr)
	}
	if status := w.mustLease(t, "p1", "status"); !strings.Contains(status, ": held") {
		t.Fatalf("status after refused release:\n%s", status)
	}
}

func TestLeaseReleaseStillReleasesWhenThePullFails(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.mustLease(t, "p1", "claim", "--for", "40m")
	w.mustLease(t, "p2", "claim", "--for", "20m")
	if err := os.Rename(w.origin, w.origin+".unreachable"); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := w.lease(t, "p1", "release")
	if code != 0 || !strings.Contains(stdout, "already on main\npull failed: ") || !strings.Contains(stdout, "released local:"+w.repo+"; granted to "+leaseBob) {
		t.Fatalf("release with a failed pull = %d\nstdout %s\nstderr %s", code, stdout, stderr)
	}
	if status := w.mustLease(t, "p1", "status"); !strings.Contains(status, "holder: "+leaseBob) {
		t.Fatalf("status after release:\n%s", status)
	}
}

func TestLeaseReleaseSkipsAGoneWaiter(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.mustLease(t, "p1", "claim", "--for", "40m")
	w.mustLease(t, "p4", "claim", "--for", "20m")
	w.mustLease(t, "p3", "claim", "--for", "10m")

	out := w.mustLease(t, "p1", "release")
	if !strings.Contains(out, "skipped "+leaseDave+" (pane gone)") || !strings.Contains(out, "granted to "+leaseCarol) {
		t.Fatalf("release = %q", out)
	}
	status := w.mustLease(t, "p1", "status")
	if !strings.Contains(status, "holder: "+leaseCarol) || strings.Contains(status, leaseDave) {
		t.Fatalf("status after release:\n%s", status)
	}
	events := strings.Join(w.leaseEvents(t), "\n")
	if !strings.Contains(events, eventlog.EventLeaseSkip+" "+leaseDave) {
		t.Fatalf("events are missing the skip:\n%s", events)
	}
}

func TestLeaseReleaseWithNoWaiterFreesTheCheckout(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.mustLease(t, "p1", "claim", "--for", "40m")
	out := w.mustLease(t, "p1", "release", "--json")
	if !strings.Contains(out, `"result": "released"`) || !strings.Contains(out, `"state": "free"`) {
		t.Fatalf("release --json = %s", out)
	}
}

func TestLeaseReleaseByANonHolderIsRefused(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.mustLease(t, "p1", "claim", "--for", "40m")
	w.mustLease(t, "p2", "claim", "--for", "20m")
	w.git(t, w.repo, "switch", "-q", "-c", "feature")

	code, _, stderr := w.lease(t, "p2", "release")
	if code != 1 || !strings.Contains(stderr, "only the holder") {
		t.Fatalf("non-holder release = %d %q", code, stderr)
	}
	if branch := w.git(t, w.repo, "branch", "--show-current"); branch != "feature" {
		t.Fatalf("a refused release switched the branch to %q", branch)
	}
	if status := w.mustLease(t, "p1", "status"); !strings.Contains(status, ": held") || !strings.Contains(status, "holder: "+leaseAlice) {
		t.Fatalf("status after refused release:\n%s", status)
	}
}

func TestLeaseReleaseWithoutOriginHeadKeepsTheHold(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.mustLease(t, "p1", "claim", "--for", "40m")
	w.git(t, w.repo, "remote", "set-head", "origin", "--delete")

	code, _, stderr := w.lease(t, "p1", "release")
	if code != 1 || !strings.Contains(stderr, "origin/HEAD") {
		t.Fatalf("release without origin/HEAD = %d %q", code, stderr)
	}
	if status := w.mustLease(t, "p1", "status"); !strings.Contains(status, ": held") {
		t.Fatalf("status after a failed switch:\n%s", status)
	}
}

// releaseReport is the part of release --json that reports the steps.
//
//nolint:tagliatelle // snake_case like gitSteps
type releaseReport struct {
	Result     string `json:"result"`
	FromBranch string `json:"from_branch"`
	ToBranch   string `json:"to_branch"`
	PulledFrom string `json:"pulled_from"`
	PulledTo   string `json:"pulled_to"`
	PullError  string `json:"pull_error"`
	GrantedTo  string `json:"granted_to"`
}

func (w *leaseWorld) releaseJSON(t *testing.T, pane string, args ...string) releaseReport {
	t.Helper()
	out := w.mustLease(t, pane, append(args, "--json")...)
	var r releaseReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("%v --json = %s: %v", args, out, err)
	}
	return r
}

func TestLeaseReleaseReportsTheSwitchAndTheFastForward(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()

	for _, asJSON := range []bool{false, true} {
		w.mustLease(t, "p1", "claim", "--for", "40m")
		w.git(t, w.repo, "switch", "-q", "-C", "feature/x")
		before := w.git(t, w.repo, "rev-parse", "--short", "main")
		w.pushUpstream(t, "up-"+strconv.FormatBool(asJSON)+".txt")
		w.git(t, w.repo, "fetch", "-q", "origin")
		after := w.git(t, w.repo, "rev-parse", "--short", "origin/main")

		if !asJSON {
			out := w.mustLease(t, "p1", "release")
			want := "switched feature/x -> main\npulled: fast-forward " + before + ".." + after + "\nreleased local:" + w.repo + "; checkout free\n"
			if out != want {
				t.Fatalf("release =\n%s\nwant\n%s", out, want)
			}
			continue
		}
		r := w.releaseJSON(t, "p1", "release")
		want := releaseReport{Result: "released", FromBranch: "feature/x", ToBranch: "main", PulledFrom: before, PulledTo: after}
		if r != want {
			t.Fatalf("release --json = %+v, want %+v", r, want)
		}
	}
}

func TestLeaseReleaseOnTheDefaultBranchUpToDate(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	head := w.git(t, w.repo, "rev-parse", "--short", "HEAD")

	w.mustLease(t, "p1", "claim", "--for", "40m")
	out := w.mustLease(t, "p1", "release")
	if want := "already on main\npulled: already up to date\nreleased local:" + w.repo + "; checkout free\n"; out != want {
		t.Fatalf("release =\n%s\nwant\n%s", out, want)
	}

	w.mustLease(t, "p1", "claim", "--for", "40m")
	w.mustLease(t, "p2", "claim", "--for", "20m")
	r := w.releaseJSON(t, "p1", "release")
	want := releaseReport{Result: "released", FromBranch: "main", ToBranch: "main", PulledFrom: head, PulledTo: head, GrantedTo: leaseBob}
	if r != want {
		t.Fatalf("release --json = %+v, want %+v", r, want)
	}
}

func TestLeaseReleaseFromADetachedHead(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.mustLease(t, "p1", "claim", "--for", "40m")
	w.git(t, w.repo, "switch", "-q", "--detach")
	head := w.git(t, w.repo, "rev-parse", "--short", "HEAD")

	out := w.mustLease(t, "p1", "release")
	if !strings.HasPrefix(out, "switched (detached at "+head+") -> main\n") {
		t.Fatalf("release = %q", out)
	}
}

func TestLeaseReleaseJSONCarriesThePullError(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()
	w.mustLease(t, "p1", "claim", "--for", "40m")
	w.mustLease(t, "p2", "claim", "--for", "20m")
	if err := os.Rename(w.origin, w.origin+".unreachable"); err != nil {
		t.Fatal(err)
	}

	r := w.releaseJSON(t, "p1", "release")
	if r.Result != "released" || r.PullError == "" || r.PulledFrom != "" || r.PulledTo != "" || r.GrantedTo != leaseBob {
		t.Fatalf("release --json with a failed pull = %+v", r)
	}
}

func TestLeaseReleaseAndLeaveHandOnNeedsAdoptWithDirtyTree(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	stop := startDaemon(t, w.dirs, w.cfg)
	defer stop()

	// Dirty free checkout with one untracked leftover file grants p1 as needs-adopt.
	leftover := filepath.Join(w.repo, "note.txt")
	writeFile(t, leftover, []byte("leftover\n"))
	if out := w.mustLease(t, "p1", "claim", "--for", "40m"); !strings.Contains(out, "needs-adopt") {
		t.Fatalf("claim dirty checkout = %q", out)
	}
	w.mustLease(t, "p2", "claim", "--for", "20m")

	// Release succeeds without --force and without running git or deleting the leftover.
	out := w.mustLease(t, "p1", "release")
	if !strings.Contains(out, "handed on local:"+w.repo+" (needs-adopt); granted to "+leaseBob) {
		t.Fatalf("release needs-adopt = %q", out)
	}
	if data, err := os.ReadFile(leftover); err != nil || string(data) != "leftover\n" {
		t.Fatalf("leftover after release = %q, %v", data, err)
	}
	if st := w.mustLease(t, "p2", "status", "--json"); !strings.Contains(st, `"state": "needs-adopt"`) || !strings.Contains(st, `"handle": "`+leaseBob+`"`) {
		t.Fatalf("status after hand-on release = %s", st)
	}
	if len(w.ad.Texts) == 0 || !strings.Contains(w.ad.Texts[len(w.ad.Texts)-1], "as needs-adopt") || !strings.Contains(w.ad.Texts[len(w.ad.Texts)-1], "agentbus lease adopt") {
		t.Fatalf("wake after hand-on release = %q", w.ad.Texts)
	}

	// Leave by p2 with nobody waiting hands the lease on unassigned, still needs-adopt.
	out = w.mustLease(t, "p2", "leave")
	if !strings.Contains(out, "handed on local:"+w.repo+" (needs-adopt); nobody waiting, unassigned") {
		t.Fatalf("leave needs-adopt = %q", out)
	}
	if data, err := os.ReadFile(leftover); err != nil || string(data) != "leftover\n" {
		t.Fatalf("leftover after leave = %q, %v", data, err)
	}
	if st := w.mustLease(t, "p2", "status", "--json"); !strings.Contains(st, `"state": "needs-adopt"`) || strings.Contains(st, `"holder"`) {
		t.Fatalf("status after unassigned hand-on = %s", st)
	}

	// Events were recorded for both release and leave.
	events := strings.Join(w.leaseEvents(t), "\n")
	for _, want := range []string{eventlog.EventLeaseRelease + " " + leaseAlice, eventlog.EventLeaseLeave + " " + leaseBob} {
		if !strings.Contains(events, want) {
			t.Errorf("events missing %q:\n%s", want, events)
		}
	}
}

// installPreHandOnDaemon installs hooks on w simulating a daemon built
// before needs-adopt hand-on: lease-release-begin unconditionally sets
// releasing, lease-release-abort turns releasing into held, lease-release
// frees or grants held without preserving needs-adopt, and lease-hand-on
// returns "unknown op".
func (w *leaseWorld) installPreHandOnDaemon(status lease.Status, statusOverride *lease.State) (*lease.Status, *[]string) {
	cur := status
	var ops []string
	w.hooks.ensureDaemon = func([]string, io.Writer) int { return 0 }
	w.hooks.dialDaemon = func(_ context.Context, _ string, req daemon.Request) (daemon.Response, error) {
		ops = append(ops, req.Op)
		switch req.Op {
		case "lease-status":
			reported := cur
			if statusOverride != nil {
				reported.State = *statusOverride
			}
			return daemon.Response{OK: true, Lease: &lease.Reply{Result: lease.ResultStatus, Leases: []lease.Status{reported}}}, nil
		case "lease-release-begin":
			cur.State = lease.StateReleasing
			snap := cur
			return daemon.Response{OK: true, Lease: &lease.Reply{Result: lease.ResultReleasing, Lease: &snap}}, nil
		case "lease-release-abort":
			if cur.State == lease.StateReleasing {
				cur.State = lease.StateHeld
			}
			snap := cur
			return daemon.Response{OK: true, Lease: &lease.Reply{Result: lease.ResultHeld, Lease: &snap}}, nil
		case "lease-release":
			if len(cur.Queue) > 0 {
				next := cur.Queue[0]
				cur.Queue = cur.Queue[1:]
				cur.State = lease.StateHeld
				cur.Holder = &lease.HolderView{Handle: next.Handle}
			} else {
				cur.State = lease.StateFree
				cur.Holder = nil
			}
			snap := cur
			return daemon.Response{OK: true, Lease: &lease.Reply{Result: lease.ResultReleased, Lease: &snap}}, nil
		default:
			return daemon.Response{Error: "unknown op"}, nil
		}
	}
	return &cur, &ops
}

func TestLeaseReleaseNeedsAdoptAgainstOlderDaemonLeavesNeedsAdopt(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		queue []lease.WaiterView
	}{
		{name: "with waiter queued", queue: []lease.WaiterView{{Handle: leaseBob, For: "20m"}}},
		{name: "with nobody waiting"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newLeaseWorld(t)
			leftover := filepath.Join(w.repo, "note.txt")
			writeFile(t, leftover, []byte("leftover\n"))

			key := "local:" + w.repo
			const backupRef = "refs/lease-backup/20261110T090000Z-prev"
			cur, ops := w.installPreHandOnDaemon(lease.Status{
				Checkout:  key,
				State:     lease.StateNeedsAdopt,
				Holder:    &lease.HolderView{Handle: leaseAlice},
				Queue:     tc.queue,
				BackupRef: backupRef,
			}, nil)

			code, stdout, stderr := w.lease(t, "p1", "release")
			if code != 1 || stdout != "" {
				t.Fatalf("release against older daemon = %d\nstdout %q\nstderr %q", code, stdout, stderr)
			}
			for _, want := range []string{"older than this CLI", "agentbus service restart", "needs-adopt"} {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr missing %q:\n%s", want, stderr)
				}
			}
			if cur.State != lease.StateNeedsAdopt || cur.Holder == nil || cur.Holder.Handle != leaseAlice || cur.BackupRef != backupRef {
				t.Fatalf("daemon lease mutated = %+v, want needs-adopt held by %s with backup %s", *cur, leaseAlice, backupRef)
			}
			if slices.Contains(*ops, "lease-release-begin") || slices.Contains(*ops, "lease-release") || slices.Contains(*ops, "lease-release-abort") {
				t.Fatalf("CLI sent mutating release ops to older daemon: %v", *ops)
			}
			if data, err := os.ReadFile(leftover); err != nil || string(data) != "leftover\n" {
				t.Fatalf("leftover after refused release = %q, %v", data, err)
			}
		})
	}
}

func TestLeaseReleaseRaceDirtyTreeAgainstOlderDaemonLeavesNeedsAdopt(t *testing.T) {
	t.Parallel()
	w := newLeaseWorld(t)
	leftover := filepath.Join(w.repo, "note.txt")
	writeFile(t, leftover, []byte("leftover\n"))

	// Status read sees held right before the checkout became needs-adopt on
	// an older daemon; the clean check must refuse before lease-release-begin.
	stale := lease.StateHeld
	cur, ops := w.installPreHandOnDaemon(lease.Status{
		Checkout: "local:" + w.repo,
		State:    lease.StateNeedsAdopt,
		Holder:   &lease.HolderView{Handle: leaseAlice},
	}, &stale)

	code, _, stderr := w.lease(t, "p1", "release")
	if code != 1 || !strings.Contains(stderr, "not clean") {
		t.Fatalf("dirty race release = %d %q", code, stderr)
	}
	if cur.State != lease.StateNeedsAdopt {
		t.Fatalf("daemon lease state = %s, want needs-adopt", cur.State)
	}
	if slices.Contains(*ops, "lease-release-begin") || slices.Contains(*ops, "lease-release-abort") {
		t.Fatalf("CLI sent begin/abort on dirty tree: %v", *ops)
	}
}
