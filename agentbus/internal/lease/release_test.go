package lease

import (
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/eventlog"
)

func noneGone(string) bool { return false }

func TestReleaseIsHolderOnly(t *testing.T) {
	tbl := openTable(t, t.TempDir(), &clock{now: t0()})
	mustClaim(t, tbl, alice, Args{For: "40m"})
	mustClaim(t, tbl, bob, Args{For: "20m"})
	for name, call := range map[string]func() (Reply, error){
		"begin":   func() (Reply, error) { return tbl.BeginRelease(bob, Args{Checkout: key}) },
		"abort":   func() (Reply, error) { return tbl.AbortRelease(bob, Args{Checkout: key}) },
		"release": func() (Reply, error) { return tbl.Release(bob, Args{Checkout: key}, noneGone) },
	} {
		if _, err := call(); err == nil || !strings.Contains(err.Error(), "only the holder") {
			t.Errorf("%s by a waiter: err = %v", name, err)
		}
	}
	r, err := tbl.Status(Args{Checkout: key})
	if err != nil {
		t.Fatal(err)
	}
	if s := r.Leases[0]; s.State != StateHeld || s.Holder.Handle != alice || len(s.Queue) != 1 {
		t.Fatalf("status after refused release = %+v", s)
	}
}

func TestBeginReleaseMarksReleasingAndAbortRestoresHeld(t *testing.T) {
	tbl := openTable(t, t.TempDir(), &clock{now: t0()})
	mustClaim(t, tbl, alice, Args{For: "40m"})
	r, err := tbl.BeginRelease(alice, Args{Checkout: key})
	if err != nil {
		t.Fatal(err)
	}
	if r.Result != ResultReleasing || r.Lease.State != StateReleasing {
		t.Fatalf("begin = %+v", r)
	}
	if r, _ := tbl.Check(alice, Args{Checkout: key}); r.Result != ResultDenied {
		t.Fatalf("check while releasing = %s", r.Result)
	}
	// Running release again after a crash finds it releasing already.
	if _, err := tbl.BeginRelease(alice, Args{Checkout: key}); err != nil {
		t.Fatalf("second begin: %v", err)
	}
	r, err = tbl.AbortRelease(alice, Args{Checkout: key})
	if err != nil {
		t.Fatal(err)
	}
	if r.Lease.State != StateHeld || r.Lease.Holder.Handle != alice {
		t.Fatalf("abort = %+v", r.Lease)
	}
}

func TestReleaseGrantsTheNextWaiter(t *testing.T) {
	c := &clock{now: t0()}
	tbl := openTable(t, t.TempDir(), c)
	mustClaim(t, tbl, alice, Args{For: "40m"})
	mustClaim(t, tbl, bob, Args{For: "20m", Why: "issue 624"})
	mustClaim(t, tbl, carol, Args{For: "10m"})
	if _, err := tbl.BeginRelease(alice, Args{Checkout: key}); err != nil {
		t.Fatal(err)
	}
	c.now = t0().Add(30 * time.Minute)
	r, err := tbl.Release(alice, Args{Checkout: key}, noneGone)
	if err != nil {
		t.Fatal(err)
	}
	if r.Result != ResultReleased || r.Granted != bob || len(r.Skipped) != 0 {
		t.Fatalf("release = %+v", r)
	}
	s := r.Lease
	want := t0().Add(50 * time.Minute).Format(time.RFC3339)
	if s.State != StateHeld || s.Holder.Handle != bob || s.Holder.Why != "issue 624" || s.Holder.Deadline != want || s.Holder.Since != c.now.Format(time.RFC3339) {
		t.Fatalf("holder = %+v", s.Holder)
	}
	if got := queueHandles(s); len(got) != 1 || got[0] != carol {
		t.Fatalf("queue = %v", got)
	}
}

func TestReleaseSkipsAGoneWaiter(t *testing.T) {
	tbl := openTable(t, t.TempDir(), &clock{now: t0()})
	mustClaim(t, tbl, alice, Args{For: "40m"})
	mustClaim(t, tbl, bob, Args{For: "20m"})
	mustClaim(t, tbl, carol, Args{For: "10m"})
	r, err := tbl.Release(alice, Args{Checkout: key}, func(h string) bool { return h == bob })
	if err != nil {
		t.Fatal(err)
	}
	if r.Granted != carol || len(r.Skipped) != 1 || r.Skipped[0] != bob {
		t.Fatalf("release = %+v", r)
	}
	if r.Lease.Holder.Handle != carol || len(r.Lease.Queue) != 0 {
		t.Fatalf("lease = %+v", r.Lease)
	}
}

func TestReleaseWithNoWaiterFreesTheCheckout(t *testing.T) {
	tbl := openTable(t, t.TempDir(), &clock{now: t0()})
	mustClaim(t, tbl, alice, Args{For: "40m"})
	mustClaim(t, tbl, bob, Args{For: "20m"})
	r, err := tbl.Release(alice, Args{Checkout: key}, func(string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if r.Granted != "" || r.Lease.State != StateFree || r.Lease.Holder != nil || len(r.Lease.Queue) != 0 {
		t.Fatalf("release = %+v %+v", r, r.Lease)
	}
}

func TestReleaseGrantAndSkipAreLogged(t *testing.T) {
	dir := t.TempDir()
	tbl := openTable(t, dir, &clock{now: t0()})
	mustClaim(t, tbl, alice, Args{For: "40m"})
	mustClaim(t, tbl, bob, Args{For: "20m"})
	mustClaim(t, tbl, carol, Args{For: "10m"})
	if _, err := tbl.Release(alice, Args{Checkout: key, PullError: "could not read from remote"}, func(h string) bool { return h == bob }); err != nil {
		t.Fatal(err)
	}
	lines, err := eventlog.Open(dir).Read(eventlog.Filter{Name: key})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	var release eventlog.Event
	// The two claims, the grant, and the two waiting notices come first.
	for _, line := range lines[6:] {
		ev, err := eventlog.Parse(line)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, ev.Event+" "+ev.Actor)
		if ev.Event == eventlog.EventLeaseRelease {
			release = ev
		}
	}
	want := []string{
		eventlog.EventLeaseRelease + " " + alice,
		eventlog.EventLeaseSkip + " " + bob,
		eventlog.EventLeaseGrant + " " + carol,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("events =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !strings.Contains(release.Reason, "could not read from remote") {
		t.Fatalf("release event = %+v", release)
	}
}

func TestWakeText(t *testing.T) {
	deadline := time.Date(2026, 11, 10, 9, 40, 0, 0, time.UTC)
	h := HolderView{Handle: bob, Deadline: deadline.Format(time.RFC3339), Why: "issue 624"}
	hhmm := deadline.Local().Format("15:04")
	want := "[lease] granted " + key + " until " + hhmm + " (for: issue 624); checkout on main. Release with: agentbus lease release"
	if got := WakeText(key, h, "main"); got != want {
		t.Fatalf("wake = %q, want %q", got, want)
	}
	h.Why = ""
	want = "[lease] granted " + key + " until " + hhmm + ". Release with: agentbus lease release"
	if got := WakeText(key, h, ""); got != want {
		t.Fatalf("wake without why or branch = %q", got)
	}
}

func TestNeedsAdoptReleaseAndLeaveHandOnWithoutLosingBackupRef(t *testing.T) {
	dir := t.TempDir()
	c := &clock{now: t0()}
	tbl := openTable(t, dir, c)
	mustClaim(t, tbl, alice, Args{For: "40m"})
	mustClaim(t, tbl, bob, Args{For: "20m"})
	mustClaim(t, tbl, carol, Args{For: "10m"})

	// Takeover puts bob in needs-adopt with a backup ref.
	tk, err := tbl.TakeOver(Watch{Checkout: key, Holder: alice}, "pane gone", noneGone)
	if err != nil || !tk.Done || tk.To != bob || tk.BackupRef == "" {
		t.Fatalf("takeover = %+v, %v", tk, err)
	}
	backupRef := tk.BackupRef

	// BeginRelease on needs-adopt leaves state needs-adopt (not releasing).
	begun, err := tbl.BeginRelease(bob, Args{Checkout: key})
	if err != nil || begun.Lease.State != StateNeedsAdopt || begun.Lease.BackupRef != backupRef {
		t.Fatalf("begin release on needs-adopt = %+v, %v", begun, err)
	}

	// Release hands on to carol, still needs-adopt with the same backup ref.
	r, err := tbl.Release(bob, Args{Checkout: key}, noneGone)
	if err != nil {
		t.Fatal(err)
	}
	if r.Result != ResultReleased || r.Granted != carol || r.Lease.State != StateNeedsAdopt || r.Lease.Holder.Handle != carol || r.Lease.BackupRef != backupRef {
		t.Fatalf("release needs-adopt = %+v %+v", r, r.Lease)
	}

	// Queue alice (marked gone) and user, then carol runs Leave.
	mustClaim(t, tbl, alice, Args{For: "15m"})
	if _, err := tbl.Pause(Args{Checkout: key}); err != nil {
		t.Fatal(err)
	}
	// User is ranked ahead of alice; make alice wait behind user so user gets it.
	r, err = tbl.Leave(carol, Args{Checkout: key}, func(h string) bool { return h == alice })
	if err != nil {
		t.Fatal(err)
	}
	if r.Result != ResultReleased || r.Granted != UserHolder || r.Lease.State != StateNeedsAdopt || r.Lease.Holder.Handle != UserHolder || r.Lease.BackupRef != backupRef {
		t.Fatalf("leave needs-adopt to user = %+v %+v", r, r.Lease)
	}

	// Release by user isn't used; test leave with nobody live waiting on a
	// second checkout.
	key2 := "local:/repo2"
	if _, err := tbl.Claim(alice, Args{Checkout: key2, For: "40m"}); err != nil {
		t.Fatal(err)
	}
	if _, err := tbl.Claim(bob, Args{Checkout: key2, For: "20m"}); err != nil {
		t.Fatal(err)
	}
	tk2, err := tbl.TakeOver(Watch{Checkout: key2, Holder: alice}, "pane gone", noneGone)
	if err != nil || !tk2.Done {
		t.Fatalf("takeover2 = %+v, %v", tk2, err)
	}
	r2, err := tbl.Leave(bob, Args{Checkout: key2}, noneGone)
	if err != nil {
		t.Fatal(err)
	}
	if r2.Result != ResultReleased || r2.Granted != "" || r2.Lease.State != StateNeedsAdopt || r2.Lease.Holder != nil || r2.Lease.BackupRef != tk2.BackupRef {
		t.Fatalf("leave needs-adopt with no waiter = %+v %+v", r2, r2.Lease)
	}
	// Next claim gets it still needs-adopt with the same backup ref.
	cl, err := tbl.Claim(carol, Args{Checkout: key2, For: "30m"})
	if err != nil {
		t.Fatal(err)
	}
	if cl.Result != ResultGranted || cl.Lease.State != StateNeedsAdopt || cl.Lease.Holder.Handle != carol || cl.Lease.BackupRef != tk2.BackupRef {
		t.Fatalf("reclaim after unassigned needs-adopt = %+v %+v", cl, cl.Lease)
	}

	// Events were logged for both release and leave hand-ons.
	lines, err := eventlog.Open(dir).Read(eventlog.Filter{Name: key})
	if err != nil {
		t.Fatal(err)
	}
	var sawRelease, sawLeave bool
	for _, line := range lines {
		ev, err := eventlog.Parse(line)
		if err != nil {
			t.Fatal(err)
		}
		if ev.Event == eventlog.EventLeaseRelease && ev.Actor == bob && strings.Contains(ev.Detail, "needs-adopt") {
			sawRelease = true
		}
		if ev.Event == eventlog.EventLeaseLeave && ev.Actor == carol && strings.Contains(ev.Detail, "needs-adopt") {
			sawLeave = true
		}
	}
	if !sawRelease || !sawLeave {
		t.Fatalf("missing hand-on events: release=%v leave=%v", sawRelease, sawLeave)
	}
}

func TestHandOnRequiresNeedsAdoptAndHolder(t *testing.T) {
	dir := t.TempDir()
	tbl := openTable(t, dir, &clock{now: t0()})
	mustClaim(t, tbl, alice, Args{For: "40m"})
	mustClaim(t, tbl, bob, Args{For: "20m"})

	// Refuses a held lease without mutating it.
	if _, err := tbl.HandOn(alice, Args{Checkout: key}, noneGone); err == nil || !strings.Contains(err.Error(), "not needs-adopt") {
		t.Fatalf("HandOn on held = %v, want not needs-adopt error", err)
	}
	if st, err := tbl.Status(Args{Checkout: key}); err != nil || st.Leases[0].State != StateHeld || st.Leases[0].Holder.Handle != alice {
		t.Fatalf("status after refused HandOn on held = %+v, %v", st, err)
	}

	// Move to needs-adopt held by bob via takeover.
	mustClaim(t, tbl, carol, Args{For: "10m"})
	tk, err := tbl.TakeOver(Watch{Checkout: key, Holder: alice}, "pane gone", noneGone)
	if err != nil || !tk.Done || tk.To != bob {
		t.Fatalf("takeover = %+v, %v", tk, err)
	}

	// Non-holder is refused.
	if _, err := tbl.HandOn(carol, Args{Checkout: key}, noneGone); err == nil || !strings.Contains(err.Error(), "only the holder") {
		t.Fatalf("HandOn by non-holder = %v, want only the holder error", err)
	}

	// Holder hands on to carol, keeping needs-adopt and backup ref, logging EventLeaseRelease.
	r, err := tbl.HandOn(bob, Args{Checkout: key}, noneGone)
	if err != nil {
		t.Fatalf("HandOn by holder: %v", err)
	}
	if r.Result != ResultReleased || r.Granted != carol || r.Lease.State != StateNeedsAdopt || r.Lease.Holder.Handle != carol || r.Lease.BackupRef != tk.BackupRef {
		t.Fatalf("HandOn reply = %+v, lease = %+v", r, r.Lease)
	}

	// Carol hands on with nobody waiting -> unassigned needs-adopt.
	r2, err := tbl.HandOn(carol, Args{Checkout: key}, noneGone)
	if err != nil {
		t.Fatalf("HandOn with no waiter: %v", err)
	}
	if r2.Result != ResultReleased || r2.Granted != "" || r2.Lease.State != StateNeedsAdopt || r2.Lease.Holder != nil || r2.Lease.BackupRef != tk.BackupRef {
		t.Fatalf("HandOn unassigned reply = %+v, lease = %+v", r2, r2.Lease)
	}

	lines, err := eventlog.Open(dir).Read(eventlog.Filter{Name: key})
	if err != nil {
		t.Fatal(err)
	}
	var sawBob, sawCarol bool
	for _, line := range lines {
		ev, err := eventlog.Parse(line)
		if err != nil {
			t.Fatal(err)
		}
		if ev.Event == eventlog.EventLeaseRelease && ev.Actor == bob && strings.Contains(ev.Detail, "needs-adopt") {
			sawBob = true
		}
		if ev.Event == eventlog.EventLeaseRelease && ev.Actor == carol && strings.Contains(ev.Detail, "nobody waiting") {
			sawCarol = true
		}
	}
	if !sawBob || !sawCarol {
		t.Fatalf("missing EventLeaseRelease hand-on events: bob=%v carol=%v", sawBob, sawCarol)
	}
}
