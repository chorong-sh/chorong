package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/chorong-sh/chorong/quotapace"
)

func TestPlanRollNormalAndQuietTimer(t *testing.T) {
	h := newHarness(t)
	reset1 := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
	reset2 := time.Date(2026, 11, 28, 0, 15, 0, 0, time.UTC)

	// Initial reading and plan start with custom target, amber, checkpoints, tz.
	h.must(0, "", "record", "--profile", "work", "--window", "7d", "--percent", "20", "--resets-at", reset1.Format(time.RFC3339))
	h.must(0, "", "plan", "start", "--profile", "work", "--window", "7d",
		"--target", "95", "--amber", "7", "--checkpoints", "09:00,21:00", "--tz", "Asia/Seoul")

	// Before reset: default mode says nothing to roll, exits 0, no notify.
	out := h.must(0, "", "plan", "roll", "--profile", "work", "--window", "7d", "--notify-cmd", "notify-me")
	if !strings.Contains(out, "nothing to roll") || len(h.notes) != 0 {
		t.Fatalf("before reset out = %q, notes = %v", out, h.notes)
	}

	// Before reset with --quiet: silent exit 0, no notify.
	out = h.must(0, "", "plan", "roll", "--profile", "work", "--window", "7d", "--quiet", "--notify-cmd", "notify-me")
	if out != "" || h.stderr.String() != "" || len(h.notes) != 0 {
		t.Fatalf("quiet before reset: stdout=%q stderr=%q notes=%v", out, h.stderr.String(), h.notes)
	}

	// Window resets and fake reading feed delivers the first post-reset reading.
	h.now = reset1.Add(30 * time.Minute)
	h.must(0, "", "record", "--profile", "work", "--window", "7d", "--percent", "1", "--resets-at", reset2.Format(time.RFC3339))

	// --dry-run prints the plan it would start and changes nothing.
	plansPath := filepath.Join(h.data, "quotapace", "profiles", "work", "plans.json")
	preBytes, err := os.ReadFile(plansPath)
	if err != nil {
		t.Fatal(err)
	}
	dryOut := h.must(0, "", "plan", "roll", "--profile", "work", "--window", "7d", "--dry-run", "--notify-cmd", "notify-me")
	for _, want := range []string{"dry-run", reset1.Format(time.RFC3339), reset2.Format(time.RFC3339), "95%", "amber +7", "09:00,21:00", "Asia/Seoul"} {
		if !strings.Contains(dryOut, want) {
			t.Errorf("dry-run output lacks %q:\n%s", want, dryOut)
		}
	}
	afterDryBytes, err := os.ReadFile(plansPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(preBytes, afterDryBytes) {
		t.Fatal("dry-run modified plans.json")
	}
	if len(h.notes) != 0 {
		t.Fatalf("dry-run triggered notify: %v", h.notes)
	}

	// Real roll after first post-reset reading.
	h.now = reset1.Add(35 * time.Minute)
	rollOut := h.must(0, "", "plan", "roll", "--profile", "work", "--window", "7d", "--notify-cmd", "notify-me")
	for _, want := range []string{"rolled plan", reset1.Format(time.RFC3339), reset2.Format(time.RFC3339), "95%", "amber +7", "09:00,21:00", "Asia/Seoul"} {
		if !strings.Contains(rollOut, want) {
			t.Errorf("roll output lacks %q:\n%s", want, rollOut)
		}
	}
	if len(h.notes) != 0 {
		t.Fatalf("successful roll triggered notify: %v", h.notes)
	}

	// Verify saved plan in store.
	store := quotapace.Store{Dir: filepath.Join(h.data, "quotapace")}
	prof, err := store.LoadProfile("work")
	if err != nil {
		t.Fatal(err)
	}
	got := prof.Active["7d"]
	if got == nil {
		t.Fatal("active 7d plan missing after roll")
		return
	}
	if got.Target != 95 || got.Amber != 7 || !slices.Equal(got.Clocks, []string{"09:00", "21:00"}) || got.TZ != "Asia/Seoul" || !got.ResetsAt.Equal(reset2) {
		t.Fatalf("rolled plan = %+v", got)
	}
	logs, err := store.RollLogs("work")
	if err != nil || len(logs) != 1 || !logs[0].OldResetsAt.Equal(reset1) || !logs[0].NewResetsAt.Equal(reset2) {
		t.Fatalf("roll logs = %+v, err = %v", logs, err)
	}

	// Timer tick immediately after roll exits 0 quietly.
	h.now = h.now.Add(5 * time.Minute)
	out = h.must(0, "", "plan", "roll", "--profile", "work", "--window", "7d", "--quiet", "--notify-cmd", "notify-me")
	if out != "" || len(h.notes) != 0 {
		t.Fatalf("quiet after roll: out=%q notes=%v", out, h.notes)
	}
}

func TestPlanRollPreservesEvery(t *testing.T) {
	h := newHarness(t)
	reset1 := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
	reset2 := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)

	h.must(0, "", "record", "--profile", "work", "--window", "7d", "--percent", "10", "--resets-at", reset1.Format(time.RFC3339))
	h.must(0, "", "plan", "start", "--profile", "work", "--window", "7d", "--target", "90", "--amber", "6", "--every", "12h", "--tz", "America/Los_Angeles")

	h.now = reset1.Add(15 * time.Minute)
	h.must(0, "", "record", "--profile", "work", "--window", "7d", "--percent", "1", "--resets-at", reset2.Format(time.RFC3339))

	out := h.must(0, "", "plan", "roll", "--profile", "work", "--window", "7d")
	if !strings.Contains(out, "every 12h") || !strings.Contains(out, "America/Los_Angeles") {
		t.Fatalf("roll output = %q", out)
	}
	store := quotapace.Store{Dir: filepath.Join(h.data, "quotapace")}
	prof, err := store.LoadProfile("work")
	if err != nil {
		t.Fatal(err)
	}
	got := prof.Active["7d"]
	if got == nil || got.Target != 90 || got.Amber != 6 || got.Every != "12h" || len(got.Clocks) != 0 || got.TZ != "America/Los_Angeles" || !got.ResetsAt.Equal(reset2) {
		t.Fatalf("rolled plan = %+v", got)
	}
}

func TestPlanRollFailClosedNotifies(t *testing.T) {
	t.Run("missing previous plan", func(t *testing.T) {
		h := newHarness(t)
		h.must(0, "", "record", "--profile", "work", "--window", "7d", "--percent", "10", "--resets-in", "6d")
		code := h.run("", "plan", "roll", "--profile", "work", "--window", "7d", "--notify-cmd", "alert --chan ops")
		if code != exitSoftware {
			t.Fatalf("exit = %d, want %d; stderr=%s", code, exitSoftware, h.stderr.String())
		}
		if len(h.notes) != 1 || !strings.Contains(h.notes[0], "alert --chan ops:") || !strings.Contains(h.notes[0], "no previous plan") {
			t.Fatalf("notes = %v", h.notes)
		}
	})

	t.Run("missing post-reset reading", func(t *testing.T) {
		h := newHarness(t)
		reset1 := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
		h.must(0, "", "record", "--profile", "work", "--window", "7d", "--percent", "80", "--resets-at", reset1.Format(time.RFC3339))
		h.must(0, "", "plan", "start", "--profile", "work", "--window", "7d", "--target", "95")

		// Advance past reset without delivering a post-reset reading.
		h.now = reset1.Add(30 * time.Minute)
		code := h.run("", "plan", "roll", "--profile", "work", "--window", "7d", "--quiet", "--notify-cmd", "alert --chan ops")
		if code != exitSoftware {
			t.Fatalf("exit = %d, want %d; stderr=%s", code, exitSoftware, h.stderr.String())
		}
		if len(h.notes) != 1 || !strings.Contains(h.notes[0], "missing first post-reset reading") {
			t.Fatalf("notes = %v", h.notes)
		}
	})

	t.Run("invalid numbers in previous plan", func(t *testing.T) {
		h := newHarness(t)
		reset1 := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
		reset2 := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
		store := quotapace.Store{Dir: filepath.Join(h.data, "quotapace")}
		bad := quotapace.Profile{
			Active: map[string]*quotapace.Plan{
				"7d": {
					Window:     "7d",
					StartedAt:  h.now,
					BaselineAt: reset1.Add(-7 * 24 * time.Hour),
					ResetsAt:   reset1,
					Target:     150, // invalid (> 100)
					Amber:      5,
				},
			},
		}
		if err := store.SaveProfile("work", bad); err != nil {
			t.Fatal(err)
		}
		h.now = reset1.Add(30 * time.Minute)
		h.must(0, "", "record", "--profile", "work", "--window", "7d", "--percent", "2", "--resets-at", reset2.Format(time.RFC3339))

		code := h.run("", "plan", "roll", "--profile", "work", "--window", "7d", "--notify-cmd", "alert --chan ops")
		if code != exitSoftware {
			t.Fatalf("exit = %d, want %d; stderr=%s", code, exitSoftware, h.stderr.String())
		}
		if len(h.notes) != 1 || !strings.Contains(h.notes[0], "invalid target") {
			t.Fatalf("notes = %v", h.notes)
		}
		// Ensure plans.json did not activate a new plan.
		prof, err := store.LoadProfile("work")
		if err != nil {
			t.Fatal(err)
		}
		if prof.Active["7d"] != nil {
			t.Fatalf("active plan should stay closed/nil after failed roll, got %+v", prof.Active["7d"])
		}
	})

	t.Run("uses QUOTAPACE_NOTIFY_CMD env fallback", func(t *testing.T) {
		h := newHarness(t)
		var notes []string
		var stdout, stderr bytes.Buffer
		code := run([]string{"plan", "roll", "--profile", "work", "--window", "7d"}, env{
			getenv: func(k string) string {
				switch k {
				case "XDG_DATA_HOME":
					return h.data
				case "QUOTAPACE_NOTIFY_CMD":
					return "env-notify --tag roll"
				default:
					return ""
				}
			},
			stdin:  strings.NewReader(""),
			stdout: &stdout,
			stderr: &stderr,
			now:    func() time.Time { return h.now },
			notify: func(argv []string, text string) error {
				notes = append(notes, strings.Join(argv, " ")+": "+text)
				return nil
			},
		})
		if code != exitSoftware {
			t.Fatalf("exit = %d, want %d", code, exitSoftware)
		}
		if len(notes) != 1 || !strings.HasPrefix(notes[0], "env-notify --tag roll: ") {
			t.Fatalf("notes = %v", notes)
		}
	})

	t.Run("dry-run fails closed without running notify", func(t *testing.T) {
		h := newHarness(t)
		code := h.run("", "plan", "roll", "--profile", "work", "--window", "7d", "--dry-run", "--notify-cmd", "alert --chan ops")
		if code != exitSoftware {
			t.Fatalf("exit = %d, want %d", code, exitSoftware)
		}
		if len(h.notes) != 0 {
			t.Fatalf("dry-run should not notify, got %v", h.notes)
		}
	})
}

func TestPlanRollUsageAndNoNumberChangeFlags(t *testing.T) {
	h := newHarness(t)
	for _, args := range [][]string{
		{"plan", "roll"},
		{"plan", "roll", "--profile", "work"},
		{"plan", "roll", "--window", "7d"},
		{"plan", "roll", "--profile", "a/b", "--window", "7d"},
		{"plan", "roll", "--profile", "work", "--window", "bogus"},
		{"plan", "roll", "--profile", "work", "--window", "7d", "--notify-cmd", "echo 'unterminated"},
		// Guard: roll never accepts number-changing flags.
		{"plan", "roll", "--profile", "work", "--window", "7d", "--target", "90"},
		{"plan", "roll", "--profile", "work", "--window", "7d", "--amber", "4"},
		{"plan", "roll", "--profile", "work", "--window", "7d", "--checkpoints", "09:00"},
		{"plan", "roll", "--profile", "work", "--window", "7d", "--every", "12h"},
		{"plan", "roll", "--profile", "work", "--window", "7d", "--tz", "UTC"},
		{"plan", "roll", "--profile", "work", "--window", "7d", "--resets-at", "2026-11-28T00:00:00Z"},
	} {
		if code := h.run("", args...); code != exitUsage {
			t.Errorf("%v: exit %d, want 64; stderr=%s", args, code, h.stderr.String())
		}
		if len(h.notes) != 0 {
			t.Errorf("%v: usage error should not notify, got %v", args, h.notes)
		}
	}
	// Quick sanity check that json.Marshal works on RollRecord.
	if _, err := json.Marshal(quotapace.RollRecord{}); err != nil {
		t.Fatal(err)
	}
}
