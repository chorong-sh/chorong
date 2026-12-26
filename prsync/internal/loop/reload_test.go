package loop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/prsync/internal/config"
	"github.com/chorong-sh/chorong/prsync/internal/runlog"
)

type logRecord struct {
	Level   string   `json:"level"`
	Msg     string   `json:"msg"`
	Trigger string   `json:"trigger"`
	Key     string   `json:"key"`
	Reason  string   `json:"reason"`
	Error   string   `json:"error"`
	Changed []string `json:"changed"`
}

func parseLogRecords(t *testing.T, raw string) []logRecord {
	t.Helper()
	var out []logRecord
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec logRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		out = append(out, rec)
	}
	return out
}

func TestLoopReloadsConfigBetweenRoundsAndLogsChangedKeys(t *testing.T) {
	t.Parallel()

	cfg := testCfg(t, "reload.config")
	cfg.LoopQuietPause = 0
	cfg.TeamRequestDispatch = config.PolicyAuto
	cfg.TeamRequestTeams = []string{"acme/reviewers"}
	cfg.TeamRequestPromptTemplate = "review please"

	updated := cfg
	updated.TeamRequestDispatch = config.PolicyDryRun
	updated.DispatchThreads = config.DispatchThreadsUnresolved
	updated.LoopRoundLog = filepath.Join(filepath.Dir(cfg.StateFile), "rounds.log")
	updated.LoopRoundFormat = "r={{.Round}}"

	var (
		mu      sync.Mutex
		current = cfg
	)
	var logBuf, stderr bytes.Buffer
	ctx := runlog.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo})))

	var seenModes []string
	var seenThreads []string
	err := Run(ctx, cfg, RoundFunc(func(_ context.Context, rcfg config.Config, round int) RoundResult {
		seenModes = append(seenModes, rcfg.TeamRequestDispatch)
		seenThreads = append(seenThreads, rcfg.DispatchThreads)
		if round == 1 {
			mu.Lock()
			current = updated
			mu.Unlock()
		}
		return RoundResult{}
	}), Options{
		MaxRounds:         3,
		HeartbeatInterval: time.Hour,
		Clock:             &fakeClock{now: time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)},
		Sleeper:           &fakeSleeper{clock: &fakeClock{now: time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)}},
		Stderr:            &stderr,
		ReloadConfig: func() (config.Config, error) {
			mu.Lock()
			defer mu.Unlock()
			return current, nil
		},
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	wantModes := []string{config.PolicyAuto, config.PolicyDryRun, config.PolicyDryRun}
	wantThreads := []string{config.DispatchThreadsUnaddressed, config.DispatchThreadsUnresolved, config.DispatchThreadsUnresolved}
	for i := range wantModes {
		if seenModes[i] != wantModes[i] || seenThreads[i] != wantThreads[i] {
			t.Fatalf("round %d saw mode=%q threads=%q, want mode=%q threads=%q", i+1, seenModes[i], seenThreads[i], wantModes[i], wantThreads[i])
		}
	}

	records := parseLogRecords(t, logBuf.String())
	var reloads []logRecord
	for _, rec := range records {
		if rec.Msg == "loop_config_reload" {
			reloads = append(reloads, rec)
		}
	}
	// Reload should log once (round 2), not again on round 3 when unchanged.
	if len(reloads) != 1 {
		t.Fatalf("loop_config_reload records = %+v, want exactly 1 (all logs:\n%s)", reloads, logBuf.String())
	}
	got := reloads[0]
	if got.Trigger != "round" {
		t.Fatalf("trigger = %q, want round", got.Trigger)
	}
	wantChanged := []string{"dispatch_threads", "loop_round_format", "loop_round_log", "team_request_dispatch"}
	if strings.Join(got.Changed, ",") != strings.Join(wantChanged, ",") {
		t.Fatalf("changed = %v, want %v", got.Changed, wantChanged)
	}
	if !strings.Contains(stderr.String(), "team_request_dispatch") {
		t.Fatalf("stderr = %q, want changed key logged", stderr.String())
	}
	roundLogData, err := os.ReadFile(updated.LoopRoundLog)
	if err != nil {
		t.Fatalf("read reloaded LoopRoundLog %q: %v", updated.LoopRoundLog, err)
	}
	if gotLog := strings.TrimSpace(string(roundLogData)); gotLog != "r=2\nr=3" {
		t.Fatalf("LoopRoundLog = %q, want %q", gotLog, "r=2\nr=3")
	}
}

func TestLoopReloadInvalidConfigKeepsOldAndLogsWarning(t *testing.T) {
	t.Parallel()

	t.Run("loader error", func(t *testing.T) {
		t.Parallel()
		cfg := testCfg(t, "bad-parse.config")
		cfg.LoopQuietPause = 0
		cfg.DispatchThreads = config.DispatchThreadsUnaddressed

		var logBuf, stderr bytes.Buffer
		ctx := runlog.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo})))

		var seen []string
		err := Run(ctx, cfg, RoundFunc(func(_ context.Context, rcfg config.Config, _ int) RoundResult {
			seen = append(seen, rcfg.DispatchThreads)
			return RoundResult{}
		}), Options{
			MaxRounds:         2,
			HeartbeatInterval: time.Hour,
			Stderr:            &stderr,
			ReloadConfig: func() (config.Config, error) {
				return config.Config{}, errors.New("line 4: missing '='")
			},
		})
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if len(seen) != 2 || seen[0] != config.DispatchThreadsUnaddressed || seen[1] != config.DispatchThreadsUnaddressed {
			t.Fatalf("seen DispatchThreads = %v, want old value kept", seen)
		}
		var foundWarn bool
		for _, rec := range parseLogRecords(t, logBuf.String()) {
			if rec.Level == "WARN" && rec.Msg == "loop_config_reload_error" && strings.Contains(rec.Error, "missing '='") {
				foundWarn = true
			}
		}
		if !foundWarn {
			t.Fatalf("logs missing WARN naming reload error:\n%s", logBuf.String())
		}
		if !strings.Contains(stderr.String(), "missing '='") {
			t.Fatalf("stderr = %q, want error detail", stderr.String())
		}
	})

	t.Run("validation error", func(t *testing.T) {
		t.Parallel()
		cfg := testCfg(t, "bad-validate.config")
		cfg.LoopQuietPause = 0
		cfg.DispatchThreads = config.DispatchThreadsUnaddressed

		var logBuf, stderr bytes.Buffer
		ctx := runlog.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo})))

		var seen []string
		err := Run(ctx, cfg, RoundFunc(func(_ context.Context, rcfg config.Config, _ int) RoundResult {
			seen = append(seen, rcfg.DispatchThreads)
			return RoundResult{}
		}), Options{
			MaxRounds:         2,
			HeartbeatInterval: time.Hour,
			Stderr:            &stderr,
			ReloadConfig: func() (config.Config, error) {
				bad := cfg
				bad.DispatchThreads = "bogus"
				return bad, nil
			},
		})
		if err != nil {
			t.Fatalf("Run() error = %v", err)
		}
		if len(seen) != 2 || seen[1] != config.DispatchThreadsUnaddressed {
			t.Fatalf("seen DispatchThreads = %v, want old value kept", seen)
		}
		var foundWarn bool
		for _, rec := range parseLogRecords(t, logBuf.String()) {
			if rec.Level == "WARN" && rec.Msg == "loop_config_reload_error" && strings.Contains(rec.Error, "dispatch_threads") {
				foundWarn = true
			}
		}
		if !foundWarn {
			t.Fatalf("logs missing WARN naming validation error:\n%s", logBuf.String())
		}
	})
}

func TestLoopReloadRestartOnlyKeyKeepsOldValueAndLogsRestartNeeded(t *testing.T) {
	t.Parallel()

	cfg := testCfg(t, "restart.config")
	cfg.LoopQuietPause = 0
	cfg.CIFixInbox = filepath.Join(filepath.Dir(cfg.StateFile), "ci_fix_inbox")
	origStateFile := cfg.StateFile
	origInbox := cfg.CIFixInbox

	otherDir := t.TempDir()
	updated := cfg
	updated.StateFile = filepath.Join(otherDir, "state.json")
	updated.CIFixInbox = filepath.Join(otherDir, "ci_fix_inbox")
	updated.DispatchThreads = config.DispatchThreadsUnresolved

	var logBuf, stderr bytes.Buffer
	ctx := runlog.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo})))

	var round2Cfg config.Config
	err := Run(ctx, cfg, RoundFunc(func(_ context.Context, rcfg config.Config, round int) RoundResult {
		if round == 2 {
			round2Cfg = rcfg
		}
		return RoundResult{}
	}), Options{
		MaxRounds:         2,
		HeartbeatInterval: time.Hour,
		Stderr:            &stderr,
		ReloadConfig: func() (config.Config, error) {
			return updated, nil
		},
	})
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if round2Cfg.StateFile != origStateFile {
		t.Fatalf("round 2 StateFile = %q, want original %q", round2Cfg.StateFile, origStateFile)
	}
	if round2Cfg.CIFixInbox != origInbox {
		t.Fatalf("round 2 CIFixInbox = %q, want original default %q", round2Cfg.CIFixInbox, origInbox)
	}
	if round2Cfg.DispatchThreads != config.DispatchThreadsUnresolved {
		t.Fatalf("round 2 DispatchThreads = %q, want live key change %q applied", round2Cfg.DispatchThreads, config.DispatchThreadsUnresolved)
	}

	var foundRestart, foundReload bool
	for _, rec := range parseLogRecords(t, logBuf.String()) {
		if rec.Level == "WARN" && rec.Msg == "loop_config_restart_needed" && rec.Key == "state_file" && strings.Contains(rec.Reason, "restart needed: state_file") {
			foundRestart = true
		}
		if rec.Msg == "loop_config_reload" && strings.Join(rec.Changed, ",") == "dispatch_threads" {
			foundReload = true
		}
	}
	if !foundRestart {
		t.Fatalf("logs missing restart needed warning:\n%s", logBuf.String())
	}
	if !foundReload {
		t.Fatalf("logs missing live changed key dispatch_threads:\n%s", logBuf.String())
	}
	if !strings.Contains(stderr.String(), "restart needed: state_file") {
		t.Fatalf("stderr = %q, want restart needed: state_file", stderr.String())
	}
}

type blockingSleeper struct {
	entered chan struct{}
	release chan struct{}
}

func (s *blockingSleeper) Sleep(ctx context.Context, _ time.Duration) error {
	select {
	case <-s.entered:
	default:
		close(s.entered)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.release:
		return nil
	}
}

func TestLoopReloadChTriggersImmediateReloadWhilePaused(t *testing.T) {
	t.Parallel()

	cfg := testCfg(t, "sighup.config")
	cfg.LoopQuietPause = 5 * time.Minute
	cfg.DispatchThreads = config.DispatchThreadsUnaddressed

	updated := cfg
	updated.DispatchThreads = config.DispatchThreadsUnresolved

	var (
		mu      sync.Mutex
		current = cfg
	)
	reloaded := make(chan struct{}, 1)
	reloadCh := make(chan struct{}, 1)
	slp := &blockingSleeper{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}

	var logBuf bytes.Buffer
	ctx := runlog.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo})))

	var round2Threads string
	runDone := make(chan error, 1)
	go func() {
		runDone <- Run(ctx, cfg, RoundFunc(func(_ context.Context, rcfg config.Config, round int) RoundResult {
			if round == 2 {
				round2Threads = rcfg.DispatchThreads
			}
			return RoundResult{}
		}), Options{
			MaxRounds:         2,
			HeartbeatInterval: time.Hour,
			Clock:             &fakeClock{now: time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)},
			Sleeper:           slp,
			ReloadCh:          reloadCh,
			ReloadConfig: func() (config.Config, error) {
				mu.Lock()
				c := current
				mu.Unlock()
				select {
				case reloaded <- struct{}{}:
				default:
				}
				return c, nil
			},
		})
	}()

	// Wait until loop enters pause after round 1.
	<-slp.entered

	// Edit config and signal SIGHUP while paused.
	mu.Lock()
	current = updated
	mu.Unlock()
	reloadCh <- struct{}{}

	select {
	case <-reloaded:
	case <-time.After(2 * time.Second):
		t.Fatal("ReloadCh did not trigger reload while paused")
	}

	// Release pause and confirm round 2 sees reloaded config.
	close(slp.release)
	if err := <-runDone; err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if round2Threads != config.DispatchThreadsUnresolved {
		t.Fatalf("round 2 DispatchThreads = %q, want %q", round2Threads, config.DispatchThreadsUnresolved)
	}

	var foundSIGHUP bool
	for _, rec := range parseLogRecords(t, logBuf.String()) {
		if rec.Msg == "loop_config_reload" && rec.Trigger == "sighup" && strings.Join(rec.Changed, ",") == "dispatch_threads" {
			foundSIGHUP = true
		}
	}
	if !foundSIGHUP {
		t.Fatalf("logs missing sighup reload record:\n%s", logBuf.String())
	}
}
