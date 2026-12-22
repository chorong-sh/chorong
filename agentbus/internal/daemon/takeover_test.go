package daemon

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/adapter"
	"github.com/chorong-sh/chorong/agentbus/internal/adapter/herdr"
	"github.com/chorong-sh/chorong/agentbus/internal/eventlog"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
)

const ciCarol = "herdr:local/default/w1:p3"

func (w *checkinWorld) status(t *testing.T) lease.Status {
	t.Helper()
	r, err := w.srv.leases.Status(lease.Args{Checkout: ciKey})
	if err != nil {
		t.Fatal(err)
	}
	return r.Leases[0]
}

func (w *checkinWorld) textsWith(prefix string) []string {
	var out []string
	for _, text := range w.ad.Texts {
		if strings.Contains(text, prefix) {
			out = append(out, text)
		}
	}
	return out
}

func TestTakeOverMessagesTheOldHolderWakesTheAdopterAndNotesTheUser(t *testing.T) {
	w := newCheckinWorld(t, true)
	// alice stays idle and silent past the grace, so its pane still gets
	// the message.
	for _, m := range []int{0, 2, 5} {
		w.at(m, adapter.StateIdle)
	}

	s := w.status(t)
	if s.State != lease.StateNeedsAdopt || s.Holder == nil || s.Holder.Handle != ciBob || !strings.HasPrefix(s.BackupRef, lease.BackupRefPrefix) {
		t.Fatalf("status after takeover = %+v", s)
	}
	if got := w.textsWith("[lease] taken over from you"); len(got) != 1 || !strings.Contains(got[0], lease.TakenOverText(ciKey, s.BackupRef)) {
		t.Fatalf("old holder messages = %q (all %q)", got, w.ad.Texts)
	}
	wake := w.textsWith("[lease] granted ")
	if len(wake) != 1 || !strings.Contains(wake[0], lease.AdoptWakeText(ciKey, ciAlice, s.BackupRef)) {
		t.Fatalf("adopter wake = %q", wake)
	}
	if len(*w.notes) != 1 || !strings.Contains((*w.notes)[0], ciKey) || !strings.Contains((*w.notes)[0], "needs adopt") {
		t.Fatalf("notes = %q", *w.notes)
	}
	// A second check does not take over again.
	w.at(7, adapter.StateIdle)
	if n := len(w.events(t, eventlog.EventLeaseTakeover)); n != 1 {
		t.Fatalf("takeovers = %d", n)
	}
}

func TestTakeOverWithoutANotifierSendsNoNote(t *testing.T) {
	w := newCheckinWorld(t, true)
	w.srv.updateLive(func(s *liveSnapshot) { s.notify = nil })
	w.at(-30, adapter.StateGone)
	if s := w.status(t); s.State != lease.StateNeedsAdopt {
		t.Fatalf("state = %s", s.State)
	}
}

func TestCheckLeasesTakesOverAnIdleReleasingHolderAfterTheGrace(t *testing.T) {
	w := newCheckinWorld(t, true)
	if _, err := w.srv.leases.BeginRelease(ciAlice, lease.Args{Checkout: ciKey}); err != nil {
		t.Fatal(err)
	}
	for _, m := range []int{0, 2, 4} {
		w.at(m, adapter.StateIdle)
	}
	if n := len(w.events(t, eventlog.EventLeaseTakeover)); n != 0 {
		t.Fatalf("takeover within the grace: %d", n)
	}
	if w.checkIns() != 1 {
		t.Fatalf("check-ins = %d", w.checkIns())
	}
	w.at(5, adapter.StateIdle)
	if s := w.status(t); s.State != lease.StateNeedsAdopt || s.Holder.Handle != ciBob {
		t.Fatalf("status = %+v", s)
	}
}

func TestCheckLeasesTakesOverAGoneReleasingHolderAtOnce(t *testing.T) {
	w := newCheckinWorld(t, true)
	if _, err := w.srv.leases.BeginRelease(ciAlice, lease.Args{Checkout: ciKey}); err != nil {
		t.Fatal(err)
	}
	w.at(-30, adapter.StateGone)
	if s := w.status(t); s.State != lease.StateNeedsAdopt || s.Holder.Handle != ciBob {
		t.Fatalf("status = %+v", s)
	}
}

func TestAGoneAdopterPassesTheLeaseToTheNextWaiter(t *testing.T) {
	w := newCheckinWorld(t, true)
	w.ad.Reach[ciCarol] = adapter.StateWorking
	if _, err := w.srv.leases.Claim(ciCarol, lease.Args{Checkout: ciKey, For: "10m"}); err != nil {
		t.Fatal(err)
	}
	w.at(-30, adapter.StateGone)
	first := w.status(t)
	if first.Holder.Handle != ciBob {
		t.Fatalf("first adopter = %+v", first.Holder)
	}
	// bob's pane goes gone before it adopts.
	delete(w.ad.Reach, ciBob)
	w.srv.checkLeases()
	s := w.status(t)
	if s.State != lease.StateNeedsAdopt || s.Holder == nil || s.Holder.Handle != ciCarol || s.BackupRef != first.BackupRef {
		t.Fatalf("status after the adopter left = %+v", s)
	}
}

func TestTakeOverWithOnlyGoneWaitersLeavesItUnassigned(t *testing.T) {
	w := newCheckinWorld(t, true)
	delete(w.ad.Reach, ciBob)
	w.at(-30, adapter.StateGone)
	s := w.status(t)
	if s.State != lease.StateNeedsAdopt || s.Holder != nil || len(s.Queue) != 0 {
		t.Fatalf("status = %+v", s)
	}
	if len(*w.notes) != 1 || !strings.Contains((*w.notes)[0], "nobody is waiting") {
		t.Fatalf("notes = %q", *w.notes)
	}
}

func TestCheckLeasesReclaimsOverdueNeedsAdoptOnSessionMismatchAndIdleGrace(t *testing.T) {
	const (
		parentUUID   = "a64cb56d-1111-2222-3333-444444444444"
		subagentUUID = "63462b65-4075-4313-aca0-fb17d4d66ad4"
		subHandle    = "herdr:local/" + subagentUUID + "/wM:p39"
		waiterHandle = "herdr:local/waiter-sess/wM:p40"
	)

	t.Run("session UUID mismatch on overdue needs-adopt is reclaimed immediately", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "state")
		herdrAd := &herdr.Adapter{Run: func(_ context.Context, args []string) (string, string, int, error) {
			if strings.Join(args, " ") == "agent list" {
				return fmt.Sprintf(
					`{"result":{"agents":[`+
						`{"pane_id":"wM:p39","tab_id":"wM:t1","agent":"agy","agent_status":"idle","agent_session":{"value":%q}},`+
						`{"pane_id":"wM:p40","tab_id":"wM:t2","agent":"agy","agent_status":"idle","agent_session":{"value":"waiter-sess"}}`+
						`]}}`,
					parentUUID,
				), "", 0, nil
			}
			return `{"result":{}}`, "", 0, nil
		}}
		c := &clock{now: ciT0()}
		srv, err := newServer(t.Context(), dir, Config{
			Adapters:    []adapter.Adapter{herdrAd},
			Now:         c.Now,
			LeaseTiming: lease.Timing{Takeover: lease.TakeoverOn},
		}, eventlog.Open(dir))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := srv.leases.Claim(subHandle, lease.Args{Checkout: ciKey, For: "15m", Tree: "dirty"}); err != nil {
			t.Fatal(err)
		}
		if _, err := srv.leases.Claim(waiterHandle, lease.Args{Checkout: ciKey, For: "20m"}); err != nil {
			t.Fatal(err)
		}

		// Overdue by 24m: live pane wM:p39 now has parentUUID != subagentUUID.
		c.Set(ciT0().Add(39 * time.Minute))
		srv.checkLeases()

		st, err := srv.leases.Status(lease.Args{Checkout: ciKey})
		if err != nil {
			t.Fatal(err)
		}
		if got := st.Leases[0]; got.State != lease.StateNeedsAdopt || got.Holder == nil || got.Holder.Handle != waiterHandle {
			t.Fatalf("status after session-mismatch auto-takeover = %+v, want needs-adopt held by %s", got, waiterHandle)
		}
	})

	t.Run("matching session on overdue needs-adopt is reclaimed after lease_idle_grace", func(t *testing.T) {
		w := newCheckinWorld(t, false)
		// Replace alice's held lease with a dirty needs-adopt lease + waiter bob.
		if _, err := w.srv.leases.Release(ciAlice, lease.Args{Checkout: ciKey}, func(string) bool { return false }); err != nil {
			t.Fatal(err)
		}
		if _, err := w.srv.leases.Claim(ciAlice, lease.Args{Checkout: ciKey, For: "15m", Tree: "dirty"}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.srv.leases.Claim(ciBob, lease.Args{Checkout: ciKey, For: "20m"}); err != nil {
			t.Fatal(err)
		}
		w.ad.Reach[ciAlice] = adapter.StateIdle
		w.clock.Set(ciT0().Add(15 * time.Minute))
		w.srv.checkLeases()
		if s := w.status(t); s.Holder.Handle != ciAlice {
			t.Fatalf("took over immediately at deadline: %+v", s)
		}
		w.clock.Set(ciT0().Add(20 * time.Minute))
		w.srv.checkLeases()
		if s := w.status(t); s.State != lease.StateNeedsAdopt || s.Holder == nil || s.Holder.Handle != ciBob {
			t.Fatalf("status after idle grace on overdue needs-adopt = %+v, want needs-adopt held by %s", s, ciBob)
		}
	})
}

func TestUserAdoptAndResumeDropsDeadSubagentNeedsAdoptHolder(t *testing.T) {
	const (
		parentUUID   = "a64cb56d-1111-2222-3333-444444444444"
		subagentUUID = "63462b65-4075-4313-aca0-fb17d4d66ad4"
		subHandle    = "herdr:local/" + subagentUUID + "/wM:p39"
	)
	dir := filepath.Join(t.TempDir(), "state")
	herdrAd := &herdr.Adapter{Run: func(_ context.Context, args []string) (string, string, int, error) {
		if strings.Join(args, " ") == "agent list" {
			return fmt.Sprintf(
				`{"result":{"agents":[{"pane_id":"wM:p39","tab_id":"wM:t1","agent":"agy","agent_status":"idle","agent_session":{"value":%q}}]}}`,
				parentUUID,
			), "", 0, nil
		}
		return `{"result":{}}`, "", 0, nil
	}}
	c := &clock{now: ciT0()}
	srv, err := newServer(t.Context(), dir, Config{
		Adapters:    []adapter.Adapter{herdrAd},
		Now:         c.Now,
		LeaseTiming: lease.Timing{Takeover: lease.TakeoverOn},
	}, eventlog.Open(dir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.leases.Claim(subHandle, lease.Args{Checkout: ciKey, For: "15m", Tree: "dirty"}); err != nil {
		t.Fatal(err)
	}
	// Even BEFORE the bid ends, subHandle's UUID does not match live pane wM:p39.
	// User adopts and resumes from outside herdr: checkout becomes free instead of re-granting subHandle.
	c.Set(ciT0().Add(5 * time.Minute))
	if resp := srv.dispatch(Request{Op: "lease-adopt-begin", Lease: &lease.Args{Checkout: ciKey}}, 0); !resp.OK {
		t.Fatalf("lease-adopt-begin = %+v", resp)
	}
	if resp := srv.dispatch(Request{Op: "lease-adopt", Lease: &lease.Args{Checkout: ciKey}}, 0); !resp.OK {
		t.Fatalf("lease-adopt = %+v", resp)
	}
	if resp := srv.dispatch(Request{Op: "lease-resume-begin", Lease: &lease.Args{Checkout: ciKey}}, 0); !resp.OK {
		t.Fatalf("lease-resume-begin = %+v", resp)
	}
	resp := srv.dispatch(Request{Op: "lease-resume", Lease: &lease.Args{Checkout: ciKey}}, 0)
	if !resp.OK || resp.Lease.Granted != "" || resp.Lease.Lease.State != lease.StateFree {
		t.Fatalf("lease-resume = %+v, want checkout free (not re-granted to dead subagent %s)", resp, subHandle)
	}
}

func TestActiveWorkingSubagentDoesNotTriggerFalseTakeoverOrWaiterDrop(t *testing.T) {
	const (
		parentUUID   = "a64cb56d-1111-2222-3333-444444444444"
		subagentUUID = "63462b65-4075-4313-aca0-fb17d4d66ad4"
		parentHandle = "herdr:local/" + parentUUID + "/wM:p39"
		subHandle    = "herdr:local/" + subagentUUID + "/wM:p39"
		waiterHandle = "herdr:local/waiter-sess/wM:p40"
	)
	dir := filepath.Join(t.TempDir(), "state")
	paneStatus := "working"
	liveSession := subagentUUID
	herdrAd := &herdr.Adapter{Run: func(_ context.Context, args []string) (string, string, int, error) {
		if strings.Join(args, " ") == "agent list" {
			return fmt.Sprintf(
				`{"result":{"agents":[`+
					`{"pane_id":"wM:p39","tab_id":"wM:t1","agent":"agy","agent_status":%q,"agent_session":{"value":%q}},`+
					`{"pane_id":"wM:p40","tab_id":"wM:t2","agent":"agy","agent_status":"idle","agent_session":{"value":"waiter-sess"}}`+
					`]}}`,
				paneStatus, liveSession,
			), "", 0, nil
		}
		return `{"result":{}}`, "", 0, nil
	}}
	c := &clock{now: ciT0()}
	srv, err := newServer(t.Context(), dir, Config{
		Adapters:    []adapter.Adapter{herdrAd},
		Now:         c.Now,
		LeaseTiming: lease.Timing{Takeover: lease.TakeoverOn},
	}, eventlog.Open(dir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.leases.Claim(parentHandle, lease.Args{Checkout: ciKey, For: "40m"}); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.leases.Claim(waiterHandle, lease.Args{Checkout: ciKey, For: "20m"}); err != nil {
		t.Fatal(err)
	}

	// While subagent is working in wM:p39, parent's non-overdue held lease must NOT be taken over,
	// and paneGone must NOT treat a working pane with a transient subagent session as gone.
	c.Set(ciT0().Add(10 * time.Minute))
	srv.checkLeases()
	st, err := srv.leases.Status(lease.Args{Checkout: ciKey})
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Leases[0]; got.State != lease.StateHeld || got.Holder == nil || got.Holder.Handle != parentHandle {
		t.Fatalf("status while subagent working = %+v, want held by parent", got)
	}
	if srv.paneGone(parentHandle) {
		t.Fatal("paneGone(parentHandle) = true while subagent is working, want false")
	}

	// Once subagent exits and pane returns to parentUUID/idle, a dead subagent handle IS paneGone.
	paneStatus = "idle"
	liveSession = parentUUID
	if !srv.paneGone(subHandle) {
		t.Fatal("paneGone(dead subagent) = false on idle pane with parent UUID, want true")
	}
}
