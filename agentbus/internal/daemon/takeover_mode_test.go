package daemon

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/adapter"
	"github.com/chorong-sh/chorong/agentbus/internal/eventlog"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
	"github.com/chorong-sh/chorong/agentbus/internal/paths"
)

// logOnly switches the world's daemon to lease_takeover = "log".
func (w *checkinWorld) logOnly() *checkinWorld {
	w.srv.updateLive(func(s *liveSnapshot) { s.timing.Takeover = lease.TakeoverLog })
	return w
}

// assertNoTakeover checks that alice still holds, bob still waits, and
// nobody was told about a takeover.
func (w *checkinWorld) assertNoTakeover(t *testing.T) {
	t.Helper()
	s := w.status(t)
	if s.State != lease.StateHeld || s.Holder == nil || s.Holder.Handle != ciAlice || len(s.Queue) != 1 || s.BackupRef != "" {
		t.Fatalf("status = %+v", s)
	}
	for _, text := range w.ad.Texts {
		if !strings.Contains(text, lease.CheckInText(ciKey)) {
			t.Fatalf("a message other than the check-in was posted: %q", text)
		}
	}
	if len(*w.notes) != 0 {
		t.Fatalf("notes = %q", *w.notes)
	}
	if n := len(w.events(t, eventlog.EventLeaseTakeover)); n != 0 {
		t.Fatalf("takeover events = %d", n)
	}
}

func TestLogOnlyIdleHolderIsNotTakenOverAndIsLoggedOnce(t *testing.T) {
	w := newCheckinWorld(t, true).logOnly()
	for _, m := range []int{0, 2, 5} {
		w.at(m, adapter.StateIdle)
	}
	w.assertNoTakeover(t)
	evs := w.events(t, eventlog.EventLeaseWouldTakeOver)
	if len(evs) != 1 {
		t.Fatalf("would-take-over events = %+v", evs)
	}
	if ev := evs[0]; ev.Actor != ciAlice || ev.Name != ciKey || !strings.Contains(ev.Reason, "idle and silent") || !strings.Contains(ev.Detail, ciBob) {
		t.Fatalf("would-take-over event = %+v", ev)
	}
	for _, m := range []int{7, 9, 11} {
		w.at(m, adapter.StateIdle)
	}
	w.assertNoTakeover(t)
	if n := len(w.events(t, eventlog.EventLeaseWouldTakeOver)); n != 1 {
		t.Fatalf("would-take-over events after three more intervals = %d", n)
	}
}

func TestLogOnlyGoneHolderIsNotTakenOverAndIsLoggedOnce(t *testing.T) {
	w := newCheckinWorld(t, true).logOnly()
	for _, m := range []int{-30, -28, -26, -24} {
		w.at(m, adapter.StateGone)
	}
	w.assertNoTakeover(t)
	evs := w.events(t, eventlog.EventLeaseWouldTakeOver)
	if len(evs) != 1 || evs[0].Reason != "pane gone" {
		t.Fatalf("would-take-over events = %+v", evs)
	}
}

func TestLogOnlyDoesNotCarryOutAPendingTakeover(t *testing.T) {
	w := newCheckinWorld(t, true)
	// A run with takeover on decided it and stopped before carrying it
	// out: mark it decided without taking over.
	if _, err := w.srv.leases.Observe(lease.Watch{Checkout: ciKey, Holder: ciAlice}, lease.PaneGone, w.srv.live.Load().timing); err != nil {
		t.Fatal(err)
	}
	w.logOnly()
	for _, m := range []int{-30, -28, -26, -24} {
		w.at(m, adapter.StateGone)
	}
	w.assertNoTakeover(t)
	if n := len(w.events(t, eventlog.EventLeaseWouldTakeOver)); n != 1 {
		t.Fatalf("would-take-over events = %d", n)
	}
}

func TestLeaseStatusReportsTheTakeoverMode(t *testing.T) {
	for _, tt := range []struct {
		mode lease.TakeoverMode
		want string
	}{
		{"", "log"},
		{lease.TakeoverLog, "log"},
		{lease.TakeoverOn, "on"},
		{"maybe", "log"},
	} {
		dir := filepath.Join(t.TempDir(), "state")
		srv, err := newServer(context.Background(), dir, Config{LeaseTiming: lease.Timing{Takeover: tt.mode}}, eventlog.Open(dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, all := range []bool{false, true} {
			resp := srv.lease(Request{Op: "lease-status", Lease: &lease.Args{Checkout: ciKey, All: all}})
			if !resp.OK || string(resp.Lease.Takeover) != tt.want {
				t.Errorf("mode %q all=%v: status = %+v, want takeover %q", tt.mode, all, resp, tt.want)
			}
		}
	}
}

func TestServeLogsTheTakeoverModeAtStart(t *testing.T) {
	for _, tt := range []struct {
		mode lease.TakeoverMode
		want string
	}{
		{"", "lease_takeover=log"},
		{lease.TakeoverOn, "lease_takeover=on"},
	} {
		dirs := paths.Dirs{
			SocketPath: filepath.Join(shortDir(t), "daemon.sock"),
			StateDir:   filepath.Join(t.TempDir(), "state"),
		}
		stop := startWith(t, dirs, Config{LeaseTiming: lease.Timing{Takeover: tt.mode}})
		stop()
		lines, err := eventlog.Open(dirs.StateDir).Read(eventlog.Filter{Event: eventlog.EventStart})
		if err != nil {
			t.Fatal(err)
		}
		if len(lines) != 1 || !strings.Contains(lines[0], tt.want) {
			t.Fatalf("mode %q: start lines = %q, want %q", tt.mode, lines, tt.want)
		}
	}
}

func (w *checkinWorld) register(t *testing.T, pane, handle, name string) {
	t.Helper()
	if w.ad.PaneHandles == nil {
		w.ad.PaneHandles = map[string]string{}
	}
	w.ad.PaneHandles[pane] = handle
	w.ad.Reach[handle] = adapter.StateIdle
	w.ad.Result[handle] = adapter.ResultAccepted
	if _, err := w.srv.reg.Register(context.Background(), []string{"HERDR_PANE_ID=" + pane}, name, "watching"); err != nil {
		t.Fatal(err)
	}
}

func (w *checkinWorld) leaseAlerts() []string {
	var out []string
	for _, text := range w.ad.Texts {
		if strings.Contains(text, "[lease] "+ciKey+": ") {
			out = append(out, text)
		}
	}
	return out
}

func TestLeaseNotifyLogOnlyGoneRepeatsOnlyAfterInterval(t *testing.T) {
	w := newCheckinWorld(t, true).logOnly()
	const coord = "herdr:local/default/w1:p9"
	w.register(t, "p1", ciAlice, "ops/alice")
	w.register(t, "p2", ciBob, "ops/bob")
	w.register(t, "p9", coord, "ops/coord")
	w.srv.updateLive(func(s *liveSnapshot) {
		s.leaseNotify = []string{"ops/coord"}
		s.timing.NotifyRepeat = time.Hour
	})

	// Pane gone before deadline: one notice sent.
	w.at(-30, adapter.StateGone)
	alerts := w.leaseAlerts()
	if len(alerts) != 1 {
		t.Fatalf("alerts after first gone check = %q, want 1", alerts)
	}
	for _, want := range []string{ciKey, "ops/alice", ciAlice, "pane gone", "ops/bob", ciBob, "agentbus lease pause --path /home/u/src/repo"} {
		if !strings.Contains(alerts[0], want) {
			t.Errorf("alert = %q, missing %q", alerts[0], want)
		}
	}
	// Repeated checks within 1h send nothing more.
	for _, m := range []int{-28, -10, 29} {
		w.at(m, adapter.StateGone)
	}
	if alerts := w.leaseAlerts(); len(alerts) != 1 {
		t.Fatalf("alerts within repeat interval = %d (%q), want 1", len(alerts), alerts)
	}
	// After 1h (deadline+30m is 60m after deadline-30m): repeats once, now overdue by 30m.
	w.at(30, adapter.StateGone)
	alerts = w.leaseAlerts()
	if len(alerts) != 2 || !strings.Contains(alerts[1], "overdue by 30m") {
		t.Fatalf("alerts after interval = %q, want 2 with overdue by 30m", alerts)
	}
}

func TestLeaseNotifyIdlePastBidReportsOverdue(t *testing.T) {
	w := newCheckinWorld(t, true).logOnly()
	const coord = "herdr:local/default/w1:p9"
	w.register(t, "p1", ciAlice, "ops/alice")
	w.register(t, "p9", coord, "ops/coord")
	w.srv.updateLive(func(s *liveSnapshot) { s.leaseNotify = []string{"ops/coord"} })

	for _, m := range []int{0, 2, 5} {
		w.at(m, adapter.StateIdle)
	}
	alerts := w.leaseAlerts()
	if len(alerts) != 1 {
		t.Fatalf("alerts = %q, want 1", alerts)
	}
	for _, want := range []string{ciKey, "ops/alice", ciAlice, "idle", "overdue by 5m", ciBob, "agentbus lease pause --path /home/u/src/repo"} {
		if !strings.Contains(alerts[0], want) {
			t.Errorf("alert = %q, missing %q", alerts[0], want)
		}
	}
}

func TestLeaseNotifyEmptySendsNothing(t *testing.T) {
	w := newCheckinWorld(t, true).logOnly()
	w.at(-30, adapter.StateGone)
	if alerts := w.leaseAlerts(); len(alerts) != 0 {
		t.Fatalf("alerts with empty lease_notify = %q, want none", alerts)
	}
}

func TestLeaseNotifyOnRealTakeoverSendsToEachRecipient(t *testing.T) {
	w := newCheckinWorld(t, true)
	const coord1 = "herdr:local/default/w1:p8"
	const coord2 = "herdr:local/default/w1:p9"
	w.register(t, "p1", ciAlice, "ops/alice")
	w.register(t, "p8", coord1, "ops/coord1")
	w.register(t, "p9", coord2, "ops/coord2")
	w.srv.updateLive(func(s *liveSnapshot) { s.leaseNotify = []string{"ops/coord1", "ops/coord2"} })

	for _, m := range []int{0, 2, 5} {
		w.at(m, adapter.StateIdle)
	}
	alerts := w.leaseAlerts()
	if len(alerts) != 2 {
		t.Fatalf("takeover alerts = %q, want 2 (one per recipient)", alerts)
	}
	for i, a := range alerts {
		for _, want := range []string{ciKey, "took over from", "ops/alice", ciAlice, "overdue by 5m", ciBob, "agentbus lease adopt --path /home/u/src/repo"} {
			if !strings.Contains(a, want) {
				t.Errorf("alert[%d] = %q, missing %q", i, a, want)
			}
		}
	}
}

func TestLeaseStatusAndQueuedClaimIncludeHolderPaneState(t *testing.T) {
	w := newCheckinWorld(t, false)
	w.ad.PaneHandles = map[string]string{"p1": ciAlice, "p2": ciBob}
	for _, tt := range []struct {
		state adapter.State
		want  lease.Pane
	}{
		{adapter.StateWorking, lease.PaneBusy},
		{adapter.StateIdle, lease.PaneIdle},
		{adapter.StateGone, lease.PaneGone},
		{adapter.StateUnknown, lease.PaneUnknown},
	} {
		if tt.state == adapter.StateGone {
			delete(w.ad.Reach, ciAlice)
		} else {
			w.ad.Reach[ciAlice] = tt.state
		}
		resp := w.srv.lease(Request{Op: "lease-status", Lease: &lease.Args{Checkout: ciKey}})
		if !resp.OK || len(resp.Lease.Leases) != 1 || resp.Lease.Leases[0].Holder.Pane != tt.want {
			t.Fatalf("status state %q: got %+v, want pane %q", tt.state, resp.Lease, tt.want)
		}
		if resp.Lease.Now == "" {
			t.Fatalf("status state %q: Now is empty", tt.state)
		}
	}
	delete(w.ad.Reach, ciAlice)
	resp := w.srv.lease(Request{Op: "lease-claim", Env: []string{"HERDR_PANE_ID=p2"}, Lease: &lease.Args{Checkout: ciKey, For: "20m"}})
	if !resp.OK || resp.Lease.Result != lease.ResultQueued || resp.Lease.Lease.Holder.Pane != lease.PaneGone {
		t.Fatalf("queued claim = %+v, want holder pane gone", resp.Lease)
	}
}
