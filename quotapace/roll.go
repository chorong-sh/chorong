package quotapace

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Sentinel errors returned when RollPlan fails closed.
var (
	ErrNoPreviousPlan = errors.New("no previous plan")
	ErrMissingReading = errors.New("missing first post-reset reading")
	ErrInvalidPlan    = errors.New("invalid previous plan")
)

// RollOptions configures RollPlan.
type RollOptions struct {
	Window string
	DryRun bool
}

// RollRecord is one entry appended to profiles/<profile>/rolls.jsonl when a
// plan rolls over to a new window.
type RollRecord struct {
	At          time.Time `json:"at"`
	Profile     string    `json:"profile"`
	Window      string    `json:"window"`
	OldResetsAt time.Time `json:"oldResetsAt"`
	NewResetsAt time.Time `json:"newResetsAt"`
	ReadingAt   time.Time `json:"readingAt"`
	BackupPath  string    `json:"backupPath,omitempty"`
}

// RollResult describes what RollPlan did (or would do when DryRun is true).
type RollResult struct {
	Rolled      bool
	DryRun      bool
	Previous    Plan
	Plan        Plan
	Reading     Reading
	OldResetsAt time.Time
	NewResetsAt time.Time
	BackupPath  string
	Reason      string
}

// RollPlan restarts a plan after its usage window resets using the previous
// plan's target, amber, checkpoints/every, and tz and the first post-reset
// reading's own resetsAt. It returns Rolled=false without error when the
// active plan has not reset yet. It fails closed when the previous plan is
// missing, its numbers are invalid, or the first post-reset reading is missing.
func (s Store) RollPlan(profile string, o RollOptions, now time.Time) (RollResult, error) {
	if err := CheckProfileName(profile); err != nil {
		return RollResult{}, err
	}
	length, err := WindowLength(o.Window)
	if err != nil {
		return RollResult{}, err
	}
	prof, err := s.LoadProfile(profile)
	if err != nil {
		return RollResult{}, err
	}
	readings, err := s.Readings(profile)
	if err != nil {
		return RollResult{}, err
	}
	prev, fromActive, err := previousPlanForRoll(prof, profile, o.Window)
	if err != nil {
		return RollResult{}, err
	}
	if err := validateRollPlan(prev); err != nil {
		return RollResult{}, fmt.Errorf("%w: %w", ErrInvalidPlan, err)
	}
	first, resetReason, found := firstPostResetReading(prev, readings, now)
	if !found {
		if fromActive && now.Before(prev.ResetsAt) {
			return RollResult{
				Rolled:      false,
				DryRun:      o.DryRun,
				Previous:    prev,
				OldResetsAt: prev.ResetsAt,
				Reason:      "active plan has not reset yet",
			}, nil
		}
		return RollResult{}, fmt.Errorf("%w: %s %s (previous reset %s)",
			ErrMissingReading, profile, o.Window, prev.ResetsAt.UTC().Format(time.RFC3339))
	}
	next := Plan{
		Window:     o.Window,
		StartedAt:  now,
		BaselineAt: first.ResetsAt.Add(-length),
		Baseline:   0,
		ResetsAt:   first.ResetsAt,
		Target:     prev.Target,
		Amber:      prev.Amber,
		Every:      prev.Every,
		Clocks:     slices.Clone(prev.Clocks),
		TZ:         prev.TZ,
	}
	if _, err := next.CheckpointTimes(); err != nil {
		return RollResult{}, fmt.Errorf("%w: %w", ErrInvalidPlan, err)
	}
	res := RollResult{
		Rolled:      true,
		DryRun:      o.DryRun,
		Previous:    prev,
		Plan:        next,
		Reading:     first,
		OldResetsAt: prev.ResetsAt,
		NewResetsAt: next.ResetsAt,
	}
	if o.DryRun {
		return res, nil
	}
	backupPath, err := s.backupPlans(profile, now)
	if err != nil {
		return RollResult{}, err
	}
	res.BackupPath = backupPath
	if fromActive {
		final := prev.Baseline
		if in := windowReadings(prev, readings); len(in) > 0 {
			final = in[len(in)-1].Percent + prof.Offset
		}
		closed := prev
		closed.Closed = &Closure{At: first.At, Final: final, Reason: resetReason}
		prof.History = append(prof.History, closed)
	}
	prof.Active[o.Window] = &next
	if err := s.SaveProfile(profile, prof); err != nil {
		return RollResult{}, err
	}
	rec := RollRecord{
		At:          now,
		Profile:     profile,
		Window:      o.Window,
		OldResetsAt: prev.ResetsAt,
		NewResetsAt: next.ResetsAt,
		ReadingAt:   first.At,
		BackupPath:  backupPath,
	}
	if err := s.appendRollLog(rec); err != nil {
		return RollResult{}, err
	}
	return res, nil
}

func previousPlanForRoll(prof Profile, profile, window string) (Plan, bool, error) {
	if active := prof.Active[window]; active != nil {
		return *active, true, nil
	}
	if prof.Schedules[window] != nil {
		return Plan{}, false, fmt.Errorf("%w: %s %s uses a recurring schedule (plan set)", ErrInvalidPlan, profile, window)
	}
	for i := len(prof.History) - 1; i >= 0; i-- {
		if prof.History[i].Window == window {
			return prof.History[i], false, nil
		}
	}
	return Plan{}, false, fmt.Errorf("%w: %s %s", ErrNoPreviousPlan, profile, window)
}

func validateRollPlan(p Plan) error {
	if p.ResetsAt.IsZero() {
		return errors.New("missing resetsAt")
	}
	if math.IsNaN(p.Target) || math.IsInf(p.Target, 0) || p.Target <= 0 || p.Target > Limit {
		return fmt.Errorf("invalid target %g: must be in (0, %.0f]", p.Target, Limit)
	}
	if math.IsNaN(p.Amber) || math.IsInf(p.Amber, 0) || p.Amber <= 0 || p.Amber > Limit {
		return fmt.Errorf("invalid amber %g: must be in (0, %.0f]", p.Amber, Limit)
	}
	if _, err := p.Location(); err != nil {
		return fmt.Errorf("invalid tz: %w", err)
	}
	if p.Every != "" {
		if _, err := ParseDuration(p.Every); err != nil {
			return fmt.Errorf("invalid every %q: %w", p.Every, err)
		}
	}
	for _, c := range p.Clocks {
		if _, err := time.Parse("15:04", c); err != nil {
			return fmt.Errorf("invalid checkpoint clock %q: want HH:MM", c)
		}
	}
	return nil
}

// firstPostResetReading finds the earliest reading for prev's window that
// shows a reset and carries a valid new resetsAt in the future relative to
// prev.ResetsAt, the reading time, and now.
func firstPostResetReading(prev Plan, readings []Reading, now time.Time) (Reading, string, bool) {
	var matching []Reading
	for _, r := range readings {
		if r.Window == prev.Window {
			matching = append(matching, r)
		}
	}
	slices.SortStableFunc(matching, func(a, b Reading) int { return a.At.Compare(b.At) })

	var prevInWin *Reading
	for i := range matching {
		r := matching[i]
		if !prev.BaselineAt.IsZero() && r.At.Before(prev.BaselineAt) {
			continue
		}
		if reason := ResetReason(prev, prevInWin, r); reason != "" {
			if !r.ResetsAt.IsZero() && r.ResetsAt.After(prev.ResetsAt) && r.ResetsAt.After(r.At) && r.ResetsAt.After(now) {
				return r, reason, true
			}
		}
		if prev.InWindow(r) {
			cp := r
			prevInWin = &cp
		}
	}
	return Reading{}, "", false
}

func (s Store) backupPlans(profile string, now time.Time) (string, error) {
	src := filepath.Join(s.profileDir(profile), "plans.json")
	data, err := os.ReadFile(src)
	if err != nil {
		return "", fmt.Errorf("read plans for backup: %w", err)
	}
	dir := filepath.Join(s.profileDir(profile), "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create backup dir: %w", err)
	}
	stamp := now.UTC().Format("20060102T150405Z")
	for i := 0; ; i++ {
		name := fmt.Sprintf("plans-%s.json", stamp)
		if i > 0 {
			name = fmt.Sprintf("plans-%s-%d.json", stamp, i)
		}
		dst := filepath.Join(dir, name)
		f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("create backup %s: %w", name, err)
		}
		_, err = f.Write(data)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(dst)
			return "", fmt.Errorf("write backup %s: %w", name, err)
		}
		return dst, nil
	}
}

func (s Store) rollLogPath(profile string) string {
	return filepath.Join(s.profileDir(profile), "rolls.jsonl")
}

func (s Store) appendRollLog(rec RollRecord) error {
	dir := s.profileDir(rec.Profile)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create profile dir: %w", err)
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("encode roll record: %w", err)
	}
	f, err := os.OpenFile(s.rollLogPath(rec.Profile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open roll log: %w", err)
	}
	_, err = f.Write(append(line, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("append roll log: %w", err)
	}
	return nil
}

// RollLogs returns the profile's logged plan rolls in log order.
func (s Store) RollLogs(profile string) ([]RollRecord, error) {
	if err := CheckProfileName(profile); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(s.rollLogPath(profile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read roll log: %w", err)
	}
	var out []RollRecord
	sc := bufio.NewScanner(bytes.NewReader(data))
	for line := 1; sc.Scan(); line++ {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var rec RollRecord
		if err := json.Unmarshal(sc.Bytes(), &rec); err != nil {
			return nil, fmt.Errorf("rolls.jsonl line %d: %w", line, err)
		}
		out = append(out, rec)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read roll log: %w", err)
	}
	return out, nil
}
