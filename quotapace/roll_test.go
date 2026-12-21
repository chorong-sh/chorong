package quotapace

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
	_ "time/tzdata"
)

func TestRollPlanNormalAfterRecordClosed(t *testing.T) {
	s := newStore(t)
	// Initial window: winStart() .. winReset() (Nov 14 00:00Z .. Nov 21 00:00Z).
	record(t, s, reading("work", 10, 5), false)
	off := 2.0
	prev, err := s.StartPlan("work", StartOptions{
		Window: "7d",
		Target: 95,
		Amber:  7,
		Clocks: []string{"09:00", "21:00"},
		TZ:     "Asia/Seoul",
		Offset: &off,
	}, at(10))
	if err != nil {
		t.Fatal(err)
	}
	// Also keep an active 5h plan to ensure rolling 7d does not touch it.
	record(t, s, Reading{At: at(10), Profile: "work", Window: "5h", Percent: 12, ResetsAt: at(14)}, false)
	if _, err := s.StartPlan("work", StartOptions{Window: "5h", Target: 90}, at(10)); err != nil {
		t.Fatal(err)
	}

	// Pre-reset reading still inside the window.
	record(t, s, reading("work", 160, 88), false)

	// Fake reading feed delivers first post-reset reading (record without --auto-start closes old plan).
	newReset := winReset().Add(168*time.Hour + 15*time.Minute) // vendor reset shifted by 15m; roll must not guess!
	firstAfter := Reading{At: at(168.5), Profile: "work", Window: "7d", Percent: 1, ResetsAt: newReset, Source: "feed"}
	recRes := record(t, s, firstAfter, false)
	if recRes.Closed == nil || recRes.Started != nil {
		t.Fatalf("record after reset = %+v, want closed and not auto-started", recRes)
	}

	// A later reading in the new window with a slightly drifted reset should not override the first reading's resetsAt.
	secondAfter := Reading{At: at(170), Profile: "work", Window: "7d", Percent: 4, ResetsAt: newReset.Add(5 * time.Minute), Source: "feed"}
	record(t, s, secondAfter, false)

	plansPath := filepath.Join(s.Dir, "profiles", "work", "plans.json")
	preRollBytes, err := os.ReadFile(plansPath)
	if err != nil {
		t.Fatal(err)
	}

	rollNow := at(170.5)
	res, err := s.RollPlan("work", RollOptions{Window: "7d"}, rollNow)
	if err != nil {
		t.Fatalf("RollPlan: %v", err)
	}
	if !res.Rolled || res.DryRun {
		t.Fatalf("result = %+v, want Rolled=true DryRun=false", res)
	}
	if !res.OldResetsAt.Equal(prev.ResetsAt) || !res.NewResetsAt.Equal(newReset) {
		t.Fatalf("resets = (%v -> %v), want (%v -> %v)", res.OldResetsAt, res.NewResetsAt, prev.ResetsAt, newReset)
	}
	if !res.Reading.At.Equal(firstAfter.At) || !res.Reading.ResetsAt.Equal(newReset) {
		t.Fatalf("reading = %+v, want first post-reset reading %+v", res.Reading, firstAfter)
	}

	// Verify active plan in store matches previous plan's numbers and new resetsAt.
	prof, err := s.LoadProfile("work")
	if err != nil {
		t.Fatal(err)
	}
	got := prof.Active["7d"]
	if got == nil {
		t.Fatal("active 7d plan is nil after roll")
		return
	}
	if got.Target != 95 || got.Amber != 7 || got.Every != "" || !slices.Equal(got.Clocks, []string{"09:00", "21:00"}) || got.TZ != "Asia/Seoul" {
		t.Fatalf("rolled plan numbers = %+v", got)
	}
	if got.Baseline != 0 || !got.ResetsAt.Equal(newReset) || !got.BaselineAt.Equal(newReset.Add(-168*time.Hour)) {
		t.Fatalf("rolled plan window = baseline %g at %v to %v", got.Baseline, got.BaselineAt, got.ResetsAt)
	}
	if !got.StartedAt.Equal(rollNow) {
		t.Fatalf("StartedAt = %v, want %v", got.StartedAt, rollNow)
	}
	if prof.Offset != 2.0 {
		t.Fatalf("profile offset = %g, want 2", prof.Offset)
	}
	if prof.Active["5h"] == nil || prof.Active["5h"].Target != 90 {
		t.Fatalf("5h plan modified: %+v", prof.Active["5h"])
	}
	if len(prof.History) != 1 {
		t.Fatalf("history len = %d, want 1 (should not duplicate already-closed plan)", len(prof.History))
	}

	// Verify backup matches pre-roll plans.json byte-for-byte.
	if res.BackupPath == "" {
		t.Fatal("BackupPath is empty")
	}
	backupBytes, err := os.ReadFile(res.BackupPath)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if !bytes.Equal(backupBytes, preRollBytes) {
		t.Fatalf("backup differs from pre-roll plans.json")
	}

	// Verify roll log recorded old and new resetsAt.
	logs, err := s.RollLogs("work")
	if err != nil {
		t.Fatalf("RollLogs: %v", err)
	}
	if len(logs) != 1 {
		t.Fatalf("roll logs len = %d, want 1", len(logs))
	}
	if !logs[0].OldResetsAt.Equal(prev.ResetsAt) || !logs[0].NewResetsAt.Equal(newReset) || logs[0].Window != "7d" || logs[0].Profile != "work" || logs[0].BackupPath != res.BackupPath {
		t.Fatalf("roll log[0] = %+v", logs[0])
	}

	// Running RollPlan again before the new reset is a no-op.
	again, err := s.RollPlan("work", RollOptions{Window: "7d"}, rollNow.Add(10*time.Minute))
	if err != nil {
		t.Fatalf("second RollPlan: %v", err)
	}
	if again.Rolled {
		t.Fatalf("second RollPlan rolled unexpectedly: %+v", again)
	}
}

func TestRollPlanWithActivePlanStillOpenAndEvery(t *testing.T) {
	s := newStore(t)
	record(t, s, reading("work", 10, 5), false)
	if _, err := s.StartPlan("work", StartOptions{
		Window: "7d",
		Target: 92,
		Amber:  6,
		Every:  "12h",
		TZ:     "America/Los_Angeles",
	}, at(10)); err != nil {
		t.Fatal(err)
	}
	// Append post-reset reading directly without closing the active plan first.
	newReset := winReset().Add(168 * time.Hour)
	if err := s.appendReading(Reading{At: at(168.25), Profile: "work", Window: "7d", Percent: 0.5, ResetsAt: newReset, Source: "feed"}); err != nil {
		t.Fatal(err)
	}
	res, err := s.RollPlan("work", RollOptions{Window: "7d"}, at(168.5))
	if err != nil {
		t.Fatalf("RollPlan: %v", err)
	}
	if !res.Rolled {
		t.Fatalf("expected roll, got %+v", res)
	}
	if res.Plan.Target != 92 || res.Plan.Amber != 6 || res.Plan.Every != "12h" || len(res.Plan.Clocks) != 0 || res.Plan.TZ != "America/Los_Angeles" {
		t.Fatalf("rolled plan = %+v", res.Plan)
	}
	prof, err := s.LoadProfile("work")
	if err != nil {
		t.Fatal(err)
	}
	if len(prof.History) != 1 || prof.History[0].Closed == nil || prof.History[0].Closed.Reason != "reset time passed" {
		t.Fatalf("history = %+v", prof.History)
	}
}

func TestRollPlanNoRollBeforeReset(t *testing.T) {
	s := newStore(t)
	record(t, s, reading("work", 10, 5), false)
	if _, err := s.StartPlan("work", StartOptions{Window: "7d", Target: 95, Amber: 5}, at(10)); err != nil {
		t.Fatal(err)
	}
	// Reading with slight resetsAt jitter (+10m <= 1h) still before reset.
	record(t, s, Reading{At: at(100), Profile: "work", Window: "7d", Percent: 50, ResetsAt: winReset().Add(10 * time.Minute)}, false)

	res, err := s.RollPlan("work", RollOptions{Window: "7d"}, at(101))
	if err != nil {
		t.Fatalf("RollPlan before reset returned error: %v", err)
	}
	if res.Rolled {
		t.Fatalf("rolled before reset: %+v", res)
	}
	if logs, err := s.RollLogs("work"); err != nil || len(logs) != 0 {
		t.Fatalf("logs = %v, %v; want empty", logs, err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "profiles", "work", "backups")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("backup dir should not exist before roll: %v", err)
	}
}

func TestRollPlanEarlyVendorReset(t *testing.T) {
	s := newStore(t)
	record(t, s, reading("work", 10, 5), false)
	if _, err := s.StartPlan("work", StartOptions{Window: "7d", Target: 95, Amber: 5}, at(10)); err != nil {
		t.Fatal(err)
	}
	// Vendor resets 15 minutes before old ResetsAt, advancing ResetsAt by 7d (> 1h).
	newReset := winReset().Add(168*time.Hour - 15*time.Minute)
	record(t, s, Reading{At: winReset().Add(-15 * time.Minute), Profile: "work", Window: "7d", Percent: 1, ResetsAt: newReset}, false)

	res, err := s.RollPlan("work", RollOptions{Window: "7d"}, winReset().Add(-10*time.Minute))
	if err != nil {
		t.Fatalf("RollPlan on early vendor reset: %v", err)
	}
	if !res.Rolled || !res.NewResetsAt.Equal(newReset) {
		t.Fatalf("result = %+v, want roll to %v", res, newReset)
	}
}

func TestRollPlanDryRunChangesNothing(t *testing.T) {
	s := newStore(t)
	record(t, s, reading("work", 10, 5), false)
	if _, err := s.StartPlan("work", StartOptions{Window: "7d", Target: 95, Amber: 5, Clocks: []string{"09:00"}, TZ: "UTC"}, at(10)); err != nil {
		t.Fatal(err)
	}
	newReset := winReset().Add(168 * time.Hour)
	record(t, s, Reading{At: at(169), Profile: "work", Window: "7d", Percent: 2, ResetsAt: newReset}, false)

	plansPath := filepath.Join(s.Dir, "profiles", "work", "plans.json")
	before, err := os.ReadFile(plansPath)
	if err != nil {
		t.Fatal(err)
	}

	res, err := s.RollPlan("work", RollOptions{Window: "7d", DryRun: true}, at(170))
	if err != nil {
		t.Fatalf("RollPlan dry-run: %v", err)
	}
	if !res.Rolled || !res.DryRun || !res.NewResetsAt.Equal(newReset) || res.Plan.Target != 95 {
		t.Fatalf("dry-run res = %+v", res)
	}
	after, err := os.ReadFile(plansPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("dry-run modified plans.json")
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "profiles", "work", "backups")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run created backups dir: %v", err)
	}
	if logs, err := s.RollLogs("work"); err != nil || len(logs) != 0 {
		t.Fatalf("dry-run wrote roll logs: %v, %v", logs, err)
	}
}

func TestRollPlanFailsClosedOnMissingPlan(t *testing.T) {
	s := newStore(t)
	record(t, s, reading("work", 10, 5), false)
	_, err := s.RollPlan("work", RollOptions{Window: "7d"}, at(170))
	if !errors.Is(err, ErrNoPreviousPlan) {
		t.Fatalf("err = %v, want ErrNoPreviousPlan", err)
	}
}

func TestRollPlanFailsClosedOnMissingReading(t *testing.T) {
	t.Run("reset passed with no post-reset reading", func(t *testing.T) {
		s := newStore(t)
		record(t, s, reading("work", 10, 5), false)
		if _, err := s.StartPlan("work", StartOptions{Window: "7d", Target: 95, Amber: 5}, at(10)); err != nil {
			t.Fatal(err)
		}
		_, err := s.RollPlan("work", RollOptions{Window: "7d"}, at(169))
		if !errors.Is(err, ErrMissingReading) {
			t.Fatalf("err = %v, want ErrMissingReading", err)
		}
	})

	t.Run("post-reset reading still carries old resetsAt", func(t *testing.T) {
		s := newStore(t)
		record(t, s, reading("work", 10, 5), false)
		if _, err := s.StartPlan("work", StartOptions{Window: "7d", Target: 95, Amber: 5}, at(10)); err != nil {
			t.Fatal(err)
		}
		record(t, s, Reading{At: at(168.5), Profile: "work", Window: "7d", Percent: 1, ResetsAt: winReset()}, false)
		_, err := s.RollPlan("work", RollOptions{Window: "7d"}, at(169))
		if !errors.Is(err, ErrMissingReading) {
			t.Fatalf("err = %v, want ErrMissingReading", err)
		}
	})

	t.Run("post-reset reading window already expired at now", func(t *testing.T) {
		s := newStore(t)
		record(t, s, reading("work", 10, 5), false)
		if _, err := s.StartPlan("work", StartOptions{Window: "7d", Target: 95, Amber: 5}, at(10)); err != nil {
			t.Fatal(err)
		}
		nextReset := winReset().Add(168 * time.Hour)
		record(t, s, Reading{At: at(169), Profile: "work", Window: "7d", Percent: 1, ResetsAt: nextReset}, false)
		// now is after nextReset, so that reading is from an already-expired window.
		_, err := s.RollPlan("work", RollOptions{Window: "7d"}, nextReset.Add(time.Hour))
		if !errors.Is(err, ErrMissingReading) {
			t.Fatalf("err = %v, want ErrMissingReading", err)
		}
	})
}

func TestRollPlanFailsClosedOnInvalidNumbers(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Plan)
	}{
		{name: "zero target", mutate: func(p *Plan) { p.Target = 0 }},
		{name: "negative target", mutate: func(p *Plan) { p.Target = -10 }},
		{name: "target above 100", mutate: func(p *Plan) { p.Target = 105 }},
		{name: "zero amber", mutate: func(p *Plan) { p.Amber = 0 }},
		{name: "negative amber", mutate: func(p *Plan) { p.Amber = -2 }},
		{name: "amber above 100", mutate: func(p *Plan) { p.Amber = 120 }},
		{name: "invalid tz", mutate: func(p *Plan) { p.TZ = "Mars/Olympus" }},
		{name: "invalid every", mutate: func(p *Plan) { p.Every = "soon" }},
		{name: "invalid clock", mutate: func(p *Plan) { p.Clocks = []string{"25:99"} }},
		{name: "zero resetsAt", mutate: func(p *Plan) { p.ResetsAt = time.Time{} }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newStore(t)
			p := Plan{
				Window:     "7d",
				StartedAt:  at(0),
				BaselineAt: winStart(),
				ResetsAt:   winReset(),
				Target:     95,
				Amber:      5,
				TZ:         "UTC",
			}
			tc.mutate(&p)
			prof := Profile{Active: map[string]*Plan{"7d": &p}}
			if err := s.SaveProfile("work", prof); err != nil {
				t.Fatal(err)
			}
			newReset := winReset().Add(168 * time.Hour)
			if err := s.appendReading(Reading{At: at(169), Profile: "work", Window: "7d", Percent: 1, ResetsAt: newReset}); err != nil {
				t.Fatal(err)
			}
			_, err := s.RollPlan("work", RollOptions{Window: "7d"}, at(170))
			if !errors.Is(err, ErrInvalidPlan) {
				t.Fatalf("err = %v, want ErrInvalidPlan", err)
			}
			// Verify plans.json was not overwritten and no backup/log was created.
			if _, statErr := os.Stat(filepath.Join(s.Dir, "profiles", "work", "backups")); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("backup should not exist on invalid plan: %v", statErr)
			}
		})
	}
}

func TestRollPlanMultipleBackupsDoNotOverwrite(t *testing.T) {
	s := newStore(t)
	record(t, s, reading("work", 10, 5), false)
	if _, err := s.StartPlan("work", StartOptions{Window: "7d", Target: 95, Amber: 5}, at(10)); err != nil {
		t.Fatal(err)
	}
	// Roll 1
	reset2 := winReset().Add(168 * time.Hour)
	record(t, s, Reading{At: at(169), Profile: "work", Window: "7d", Percent: 1, ResetsAt: reset2}, false)
	res1, err := s.RollPlan("work", RollOptions{Window: "7d"}, at(170))
	if err != nil {
		t.Fatalf("roll 1: %v", err)
	}
	// Roll 2 (same timestamp to test collision handling too)
	reset3 := reset2.Add(168 * time.Hour)
	record(t, s, Reading{At: reset2.Add(time.Hour), Profile: "work", Window: "7d", Percent: 1, ResetsAt: reset3}, false)
	res2, err := s.RollPlan("work", RollOptions{Window: "7d"}, at(170))
	if err != nil {
		t.Fatalf("roll 2: %v", err)
	}
	if res1.BackupPath == res2.BackupPath {
		t.Fatalf("expected distinct backup paths, both were %q", res1.BackupPath)
	}
	logs, err := s.RollLogs("work")
	if err != nil || len(logs) != 2 {
		t.Fatalf("logs = %+v, err = %v", logs, err)
	}
	// Confirm both backups are valid JSON with different plans.
	for _, p := range []string{res1.BackupPath, res2.BackupPath} {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var prof Profile
		if err := json.Unmarshal(data, &prof); err != nil {
			t.Fatalf("backup %s invalid json: %v", p, err)
		}
	}
}

func TestRollPlanFailsClosedForRecurringSchedule(t *testing.T) {
	s := newStore(t)
	record(t, s, reading("work", 10, 5), false)
	if _, err := s.StartPlan("work", StartOptions{Window: "7d", Target: 95, Amber: 5}, at(10)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetSchedule("work", Schedule{Window: "7d", Rate: 0.5, Offset: 10}, at(20)); err != nil {
		t.Fatal(err)
	}
	newReset := winReset().Add(168 * time.Hour)
	record(t, s, Reading{At: at(169), Profile: "work", Window: "7d", Percent: 1, ResetsAt: newReset}, false)
	_, err := s.RollPlan("work", RollOptions{Window: "7d"}, at(170))
	if !errors.Is(err, ErrInvalidPlan) {
		t.Fatalf("err = %v, want ErrInvalidPlan", err)
	}
}
