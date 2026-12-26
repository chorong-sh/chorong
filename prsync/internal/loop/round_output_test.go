package loop

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/prsync/internal/config"
	"github.com/chorong-sh/chorong/prsync/internal/dispatch"
	"github.com/chorong-sh/chorong/prsync/internal/policy"
	"github.com/chorong-sh/chorong/prsync/internal/runlog"
	executor "github.com/jaeyeom/go-cmdexec"
)

func TestLoopRoundHookReceivesJSONWithSummaryFields(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	hookOut := filepath.Join(dir, "hook.jsonl")
	argsOut := filepath.Join(dir, "hook.args")
	pwned := filepath.Join(dir, "pwned")
	hookScript := writeExecScript(t, dir, "hook.sh", "printf '%s\\n' \"$@\" > "+argsOut+"\ncat >> "+hookOut+"\n")

	cfg := testCfg(t, "hook-json.config")
	cfg.LoopQuietPause = 0
	cfg.LoopRoundHook = []string{hookScript, "safe; touch " + pwned}

	clk := &fakeClock{now: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)}
	slp := &fakeSleeper{clock: clk}

	runner := RoundFunc(func(_ context.Context, _ config.Config, round int) RoundResult {
		clk.Advance(2 * time.Second)
		if round == 1 {
			return RoundResult{
				Scanned: 4,
				Dispatch: dispatch.Document{
					DryRun: true,
					Results: []dispatch.Item{
						{Repo: "acme/widgets", Number: 1, Action: dispatch.ActionDispatched, Kind: dispatch.KindComment},
						{Repo: "acme/widgets", Number: 2, Action: dispatch.ActionWouldDispatch, Kind: dispatch.KindMerge},
						{Repo: "acme/widgets", Number: 3, Action: dispatch.ActionSkippedDeduped, Kind: dispatch.KindComment},
						{Repo: "acme/widgets", Number: 4, Action: dispatch.ActionSkippedNoTab, Kind: dispatch.KindComment},
					},
				},
				CIFixInbox: []dispatch.Item{
					{Repo: "acme/widgets", Number: 5, Action: dispatch.ActionDispatched, Kind: dispatch.KindCIFix},
					{Action: dispatch.ActionBadRequest, Kind: dispatch.KindCIFix, InboxFile: "bad.json", Detail: "missing hint"},
				},
				BotRereview: []policy.Decision{
					{PR: "acme/widgets#6", Kind: policy.KindBotRereview, Decision: policy.DecisionDispatch, Outcome: "posted"},
					{PR: "acme/widgets#7", Kind: policy.KindBotRereview, Decision: policy.DecisionSkip, Reason: "bot_has_not_reviewed"},
				},
			}
		}
		return RoundResult{
			Scanned: 1,
			Dispatch: dispatch.Document{
				Results: []dispatch.Item{
					{Repo: "acme/widgets", Number: 1, Action: dispatch.ActionFailed, Kind: dispatch.KindComment, Detail: "pane busy"},
				},
			},
			Err: "dispatch failed: pane busy",
		}
	})

	if err := Run(context.Background(), cfg, runner, Options{
		MaxRounds:         2,
		Pause:             45 * time.Second,
		HeartbeatInterval: time.Hour,
		Clock:             clk,
		Sleeper:           slp,
		Exec:              executor.NewBasicExecutor(),
	}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if _, err := os.Stat(pwned); err == nil {
		t.Fatal("shell metacharacter executed; hook ran through shell")
	}
	argsRaw, err := os.ReadFile(argsOut)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(argsRaw)) != "safe; touch "+pwned {
		t.Fatalf("hook argv = %q", string(argsRaw))
	}

	raw, err := os.ReadFile(hookOut)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("hook lines = %d, want 2:\n%s", len(lines), string(raw))
	}

	var r1 map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &r1); err != nil {
		t.Fatalf("round 1 invalid JSON: %v\n%s", err, lines[0])
	}
	for _, key := range []string{"round", "started_at", "ended_at", "scanned", "dispatches", "skips", "errors", "next_pause"} {
		if _, ok := r1[key]; !ok {
			t.Fatalf("round 1 JSON missing %q: %s", key, lines[0])
		}
	}

	var rr1, rr2 RoundResult
	if err := json.Unmarshal([]byte(lines[0]), &rr1); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &rr2); err != nil {
		t.Fatal(err)
	}

	if rr1.Round != 1 || rr1.Scanned != 4 || !rr1.EndedAt.After(rr1.StartedAt) {
		t.Fatalf("round 1 header = %+v", rr1)
	}
	if rr1.Dispatches[dispatch.KindComment][dispatch.ActionDispatched] != 1 ||
		rr1.Dispatches[dispatch.KindMerge][dispatch.ActionWouldDispatch] != 1 ||
		rr1.Dispatches[dispatch.KindCIFix][dispatch.ActionDispatched] != 1 ||
		rr1.Dispatches[policy.KindBotRereview]["posted"] != 1 {
		t.Fatalf("round 1 dispatches = %+v", rr1.Dispatches)
	}
	if rr1.Skips[dispatch.ActionSkippedDeduped] != 1 ||
		rr1.Skips[dispatch.ActionSkippedNoTab] != 1 ||
		rr1.Skips[dispatch.ActionBadRequest] != 1 ||
		rr1.Skips["bot_has_not_reviewed"] != 1 {
		t.Fatalf("round 1 skips = %+v", rr1.Skips)
	}
	if len(rr1.Errors) != 1 || rr1.Errors[0] != "bad.json (bad_request): missing hint" {
		t.Fatalf("round 1 errors = %+v", rr1.Errors)
	}
	if rr1.NextPause != "45s" || rr1.NextPauseKind != pauseKindSleep || rr1.NextPauseUntil == nil {
		t.Fatalf("round 1 next_pause = %q kind=%q until=%v", rr1.NextPause, rr1.NextPauseKind, rr1.NextPauseUntil)
	}

	if rr2.Round != 2 || rr2.Dispatches[dispatch.KindComment][dispatch.ActionFailed] != 1 {
		t.Fatalf("round 2 dispatches = %+v", rr2.Dispatches)
	}
	if len(rr2.Errors) != 1 || rr2.Errors[0] != "dispatch failed: pane busy" {
		t.Fatalf("round 2 errors = %+v", rr2.Errors)
	}
	if rr2.NextPause != "0s" || rr2.NextPauseKind != "" || rr2.NextPauseUntil != nil {
		t.Fatalf("round 2 next_pause = %q kind=%q until=%v, want 0s", rr2.NextPause, rr2.NextPauseKind, rr2.NextPauseUntil)
	}
}

func TestLoopRoundHookReportsQuietGateAndRateLimitNextPause(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	hookOut := filepath.Join(dir, "pauses.jsonl")
	hookScript := writeExecScript(t, dir, "hook.sh", "cat >> "+hookOut+"\n")

	cfg := testCfg(t, "hook-pauses.config")
	cfg.LoopQuietPause = 5 * time.Minute
	cfg.LoopGatePause = 7 * time.Minute
	cfg.LoopRateLimitPause = 9 * time.Minute
	cfg.LoopRoundHook = []string{hookScript}

	start := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	clk := &fakeClock{now: start}
	slp := &fakeSleeper{clock: clk}

	runner := RoundFunc(func(_ context.Context, _ config.Config, round int) RoundResult {
		switch round {
		case 1:
			return RoundResult{Scanned: 1} // quiet
		case 2:
			return RoundResult{Scanned: 1, GateChecked: true, Gated: true, GateReason: "quota low", GatePause: 12 * time.Minute}
		case 3:
			return RoundResult{Scanned: 0, RateLimited: true, RateLimitReset: clk.Now().Add(15 * time.Minute), Err: "rate limited"}
		default:
			return RoundResult{Scanned: 1}
		}
	})

	if err := Run(context.Background(), cfg, runner, Options{
		MaxRounds:         4,
		HeartbeatInterval: time.Hour,
		Clock:             clk,
		Sleeper:           slp,
		Exec:              executor.NewBasicExecutor(),
	}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	raw, err := os.ReadFile(hookOut)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 4 {
		t.Fatalf("lines = %d, want 4", len(lines))
	}
	want := []struct {
		pause string
		kind  string
	}{
		{"5m0s", PauseKindQuiet},
		{"12m0s", PauseKindGate},
		{"15m0s", PauseKindRateLimit},
		{"0s", ""},
	}
	for i, tc := range want {
		var r RoundResult
		if err := json.Unmarshal([]byte(lines[i]), &r); err != nil {
			t.Fatal(err)
		}
		if r.NextPause != tc.pause || r.NextPauseKind != tc.kind {
			t.Fatalf("round %d next_pause=%q kind=%q, want %q / %q", i+1, r.NextPause, r.NextPauseKind, tc.pause, tc.kind)
		}
	}
}

func TestLoopRoundHookFailuresAreLoggedNeverFatal(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		setup   func(t *testing.T, cfg *config.Config)
		wantLog string
	}{
		{
			name: "non-zero exit",
			setup: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				script := writeExecScript(t, t.TempDir(), "fail.sh", "echo hook exploded >&2\nexit 3\n")
				cfg.LoopRoundHook = []string{script}
			},
			wantLog: "hook exploded",
		},
		{
			name: "not found",
			setup: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				cfg.LoopRoundHook = []string{filepath.Join(t.TempDir(), "missing-hook")}
			},
			wantLog: "loop_round_hook_error",
		},
		{
			name: "timeout",
			setup: func(t *testing.T, cfg *config.Config) {
				t.Helper()
				script := writeExecScript(t, t.TempDir(), "slow.sh", "sleep 2\nexit 0\n")
				cfg.LoopRoundHook = []string{script}
				cfg.LoopRoundHookTimeout = 50 * time.Millisecond
			},
			wantLog: "timed out",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := testCfg(t, "hook-fail.config")
			cfg.LoopQuietPause = 0
			tc.setup(t, &cfg)

			var logBuf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
			ctx := runlog.WithLogger(context.Background(), logger)
			var stderr bytes.Buffer
			rounds := 0
			runner := RoundFunc(func(_ context.Context, _ config.Config, _ int) RoundResult {
				rounds++
				return RoundResult{Scanned: 1}
			})

			err := Run(ctx, cfg, runner, Options{
				MaxRounds:         2,
				HeartbeatInterval: time.Hour,
				Stderr:            &stderr,
				Exec:              executor.NewBasicExecutor(),
			})
			if err != nil {
				t.Fatalf("Run() error = %v, want nil (hook failures must not be fatal)", err)
			}
			if rounds != 2 {
				t.Fatalf("rounds = %d, want 2", rounds)
			}
			if !strings.Contains(logBuf.String(), `"level":"WARN"`) || !strings.Contains(logBuf.String(), "loop_round_hook_error") || !strings.Contains(logBuf.String(), tc.wantLog) {
				t.Fatalf("warn log = %q, want loop_round_hook_error containing %q", logBuf.String(), tc.wantLog)
			}
			if !strings.Contains(stderr.String(), "hook") {
				t.Fatalf("stderr = %q, expected hook warning", stderr.String())
			}
		})
	}
}

func TestLoopRoundLogWritesOneFormattedLinePerRound(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	logPath := filepath.Join(dir, "nested", "rounds.log")
	cfg := testCfg(t, "round-log.config")
	cfg.LoopQuietPause = 5 * time.Minute
	cfg.LoopRoundLog = logPath
	cfg.LoopRoundFormat = "r={{.Round}} start={{.StartedAt.UTC.Format \"15:04:05\"}} end={{.EndedAt.UTC.Format \"15:04:05\"}} scanned={{.Scanned}} disp={{.DispatchCount}} skips={{.SkipCount}} errs={{len .Errors}} err0={{if .Errors}}{{index .Errors 0}}{{else}}none{{end}} pause={{.NextPause}}"

	clk := &fakeClock{now: time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)}
	slp := &fakeSleeper{clock: clk}

	runner := RoundFunc(func(_ context.Context, _ config.Config, round int) RoundResult {
		clk.Advance(time.Second)
		if round == 1 {
			return RoundResult{
				Scanned: 2,
				Dispatch: dispatch.Document{
					Results: []dispatch.Item{
						{Repo: "acme/widgets", Number: 1, Action: dispatch.ActionDispatched, Kind: dispatch.KindComment},
						{Repo: "acme/widgets", Number: 2, Action: dispatch.ActionSkippedDeduped, Kind: dispatch.KindComment},
					},
				},
			}
		}
		return RoundResult{
			Scanned: 0,
			Err:     "line1\nline2",
		}
	})

	if err := Run(context.Background(), cfg, runner, Options{
		MaxRounds:         2,
		HeartbeatInterval: time.Hour,
		Clock:             clk,
		Sleeper:           slp,
	}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	raw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("round log lines = %d, want 2:\n%s", len(lines), string(raw))
	}
	want1 := "r=1 start=09:00:00 end=09:00:01 scanned=2 disp=1 skips=1 errs=0 err0=none pause=0s"
	want2 := "r=2 start=09:00:01 end=09:00:02 scanned=0 disp=0 skips=0 errs=1 err0=line1 line2 pause=0s"
	if lines[0] != want1 {
		t.Fatalf("line 1 = %q, want %q", lines[0], want1)
	}
	if lines[1] != want2 {
		t.Fatalf("line 2 = %q, want %q", lines[1], want2)
	}
}

func TestLoopRoundOutputSortsAndSerializesHeldPRs(t *testing.T) {
	t.Parallel()

	cfg := testCfg(t, "held-json.config")
	cfg.LoopQuietPause = 0
	clk := &fakeClock{now: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	slp := &fakeSleeper{clock: clk}

	var stdout bytes.Buffer
	runner := RoundFunc(func(_ context.Context, _ config.Config, _ int) RoundResult {
		clk.Advance(time.Second)
		return RoundResult{
			Scanned: 2,
			HeldPRs: []dispatch.HeldPR{
				{PR: "acme/widgets#9", Repo: "acme/widgets", Number: 9, Source: dispatch.HoldSourceLabel, Label: "hold"},
				{PR: "acme/widgets#2", Repo: "acme/widgets", Number: 2, Source: dispatch.HoldSourceFile, File: "/tmp/holds.tsv"},
			},
			Dispatch: dispatch.Document{
				Results: []dispatch.Item{
					{Repo: "acme/widgets", Number: 2, Action: dispatch.ActionSkippedHeld, Kind: dispatch.KindComment},
					{Repo: "acme/widgets", Number: 9, Action: dispatch.ActionSkippedHeld, Kind: dispatch.KindComment},
				},
			},
		}
	})

	if err := Run(context.Background(), cfg, runner, Options{
		MaxRounds:         1,
		HeartbeatInterval: time.Hour,
		Clock:             clk,
		Sleeper:           slp,
		Stdout:            &stdout,
	}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	var got RoundResult
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &got); err != nil {
		t.Fatalf("decode stdout JSON: %v\n%s", err, stdout.String())
	}
	if len(got.HeldPRs) != 2 {
		t.Fatalf("held_prs = %+v, want 2", got.HeldPRs)
	}
	if got.HeldPRs[0].PR != "acme/widgets#2" || got.HeldPRs[0].Source != dispatch.HoldSourceFile {
		t.Errorf("held_prs[0] = %+v, want #2 from file", got.HeldPRs[0])
	}
	if got.HeldPRs[1].PR != "acme/widgets#9" || got.HeldPRs[1].Source != dispatch.HoldSourceLabel || got.HeldPRs[1].Label != "hold" {
		t.Errorf("held_prs[1] = %+v, want #9 from label", got.HeldPRs[1])
	}
	if got.Skips[dispatch.ActionSkippedHeld] != 2 {
		t.Errorf("skips = %+v, want skipped_held=2", got.Skips)
	}
}

func TestLoopRoundOutputReportsMainReviewDispatchesAndSkips(t *testing.T) {
	t.Parallel()

	cfg := testCfg(t, "main-review-json.config")
	cfg.LoopQuietPause = 0
	clk := &fakeClock{now: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	slp := &fakeSleeper{clock: clk}

	var stdout bytes.Buffer
	runner := RoundFunc(func(_ context.Context, _ config.Config, _ int) RoundResult {
		clk.Advance(time.Second)
		return RoundResult{
			Scanned: 3,
			Dispatch: dispatch.Document{
				Results: []dispatch.Item{
					{Repo: "acme/widgets", Number: 1, Action: dispatch.ActionDispatched, Kind: dispatch.KindMainReview, ReviewID: "PRR_1"},
					{Repo: "acme/widgets", Number: 2, Action: dispatch.ActionSkippedAddressed, Kind: dispatch.KindMainReview, ReviewID: "PRR_2", Detail: "replied by author"},
					{Repo: "acme/widgets", Number: 3, Action: dispatch.ActionSkippedHeld, Kind: dispatch.KindMainReview, ReviewID: "PRR_3", Detail: "held by file"},
				},
			},
		}
	})

	if err := Run(context.Background(), cfg, runner, Options{
		MaxRounds:         1,
		HeartbeatInterval: time.Hour,
		Clock:             clk,
		Sleeper:           slp,
		Stdout:            &stdout,
	}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	var got RoundResult
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &got); err != nil {
		t.Fatalf("decode stdout JSON: %v\n%s", err, stdout.String())
	}
	if got.Dispatches[dispatch.KindMainReview][dispatch.ActionDispatched] != 1 {
		t.Errorf("dispatches = %+v, want main_review.dispatched=1", got.Dispatches)
	}
	if got.Skips[dispatch.ActionSkippedAddressed] != 1 || got.Skips[dispatch.ActionSkippedHeld] != 1 {
		t.Errorf("skips = %+v, want skipped_addressed=1 skipped_held=1", got.Skips)
	}
	if len(got.Dispatch.Results) != 3 || got.Dispatch.Results[0].Kind != dispatch.KindMainReview || got.Dispatch.Results[1].Detail != "replied by author" {
		t.Errorf("dispatch.results = %+v", got.Dispatch.Results)
	}
}

func TestLoopRoundOutputReportsTeamRequestDispatchesAndSkips(t *testing.T) {
	t.Parallel()

	cfg := testCfg(t, "team-request-json.config")
	cfg.LoopQuietPause = 5 * time.Minute
	clk := &fakeClock{now: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	slp := &fakeSleeper{clock: clk}

	var stdout bytes.Buffer
	runner := RoundFunc(func(_ context.Context, _ config.Config, round int) RoundResult {
		clk.Advance(time.Second)
		if round == 1 {
			return RoundResult{
				Scanned: 4,
				TeamRequest: []dispatch.TeamRequestDecision{
					{PR: "acme/widgets#1", Repo: "acme/widgets", Number: 1, HeadSHA: "h1", Kind: dispatch.KindTeamRequest, Mode: config.PolicyAuto, Team: "acme/security", Decision: dispatch.TeamRequestDecisionDispatch, Outcome: "dispatched"},
					{PR: "acme/widgets#2", Repo: "acme/widgets", Number: 2, HeadSHA: "h2", Kind: dispatch.KindTeamRequest, Mode: config.PolicyAuto, Team: "acme/security", Decision: dispatch.TeamRequestDecisionSkip, Reason: "already_sent_for_head"},
					{PR: "acme/widgets#3", Repo: "acme/widgets", Number: 3, HeadSHA: "h3", Kind: dispatch.KindTeamRequest, Mode: config.PolicyAuto, Decision: dispatch.TeamRequestDecisionSkip, Reason: "no_team_request"},
					{PR: "acme/widgets#4", Repo: "acme/widgets", Number: 4, HeadSHA: "h4", Kind: dispatch.KindTeamRequest, Mode: config.PolicyAuto, Team: "acme/security", Decision: dispatch.TeamRequestDecisionError, Reason: "send_failed", Detail: "pane vanished"},
				},
			}
		}
		return RoundResult{
			Scanned: 1,
			TeamRequest: []dispatch.TeamRequestDecision{
				{PR: "acme/widgets#1", Repo: "acme/widgets", Number: 1, HeadSHA: "h1", Kind: dispatch.KindTeamRequest, Mode: config.PolicyDryRun, Team: "acme/security", Decision: dispatch.TeamRequestDecisionDryRun, Outcome: "dry-run"},
			},
		}
	})

	if err := Run(context.Background(), cfg, runner, Options{
		MaxRounds:         2,
		Pause:             30 * time.Second,
		HeartbeatInterval: time.Hour,
		Clock:             clk,
		Sleeper:           slp,
		Stdout:            &stdout,
	}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines = %d, want 2:\n%s", len(lines), stdout.String())
	}
	var r1, r2 RoundResult
	if err := json.Unmarshal([]byte(lines[0]), &r1); err != nil {
		t.Fatalf("decode round 1: %v", err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &r2); err != nil {
		t.Fatalf("decode round 2: %v", err)
	}
	if r1.Dispatches[dispatch.KindTeamRequest]["dispatched"] != 1 || r1.Dispatches[dispatch.KindTeamRequest]["error"] != 1 {
		t.Errorf("round 1 dispatches = %+v", r1.Dispatches)
	}
	if r1.Skips["already_sent_for_head"] != 1 || r1.Skips["no_team_request"] != 1 {
		t.Errorf("round 1 skips = %+v", r1.Skips)
	}
	if len(r1.Errors) != 1 || r1.Errors[0] != "acme/widgets#4 team-request: pane vanished" {
		t.Errorf("round 1 errors = %+v", r1.Errors)
	}
	// Round 1 had a live dispatch, so it uses normal pause (30s) rather than quiet pause (5m).
	if r1.NextPauseKind != pauseKindSleep || r1.NextPause != "30s" {
		t.Errorf("round 1 next_pause = %q (%q), want 30s (pause)", r1.NextPause, r1.NextPauseKind)
	}
	if r2.Dispatches[dispatch.KindTeamRequest]["dry-run"] != 1 {
		t.Errorf("round 2 dispatches = %+v, want team-request.dry-run=1", r2.Dispatches)
	}
}

func TestLoopRoundOutputReportsTeamRequestRefusedAndNoSkillStart(t *testing.T) {
	t.Parallel()

	cfg := testCfg(t, "team-request-refused.config")
	cfg.LoopQuietPause = 5 * time.Minute
	clk := &fakeClock{now: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	slp := &fakeSleeper{clock: clk}

	var stdout bytes.Buffer
	runner := RoundFunc(func(_ context.Context, _ config.Config, _ int) RoundResult {
		clk.Advance(time.Second)
		return RoundResult{
			Scanned: 2,
			TeamRequest: []dispatch.TeamRequestDecision{
				{
					PR: "acme/widgets#1", Repo: "acme/widgets", Number: 1, HeadSHA: "h1",
					Kind: dispatch.KindTeamRequest, Mode: config.PolicyAuto, Team: "acme/security",
					Decision: dispatch.TeamRequestDecisionError,
					Reason:   dispatch.ActionRefusedTypedOnly,
					Outcome:  dispatch.ActionRefusedTypedOnly,
					Detail:   "Please type /pre-review yourself.",
				},
				{
					PR: "acme/widgets#2", Repo: "acme/widgets", Number: 2, HeadSHA: "h2",
					Kind: dispatch.KindTeamRequest, Mode: config.PolicyAuto, Team: "acme/security",
					Decision: dispatch.TeamRequestDecisionError,
					Reason:   dispatch.ActionNoSkillStart,
					Outcome:  dispatch.ActionNoSkillStart,
					Detail:   "agent did not start after typed slash command",
				},
			},
		}
	})

	if err := Run(context.Background(), cfg, runner, Options{
		MaxRounds:         1,
		Pause:             30 * time.Second,
		HeartbeatInterval: time.Hour,
		Clock:             clk,
		Sleeper:           slp,
		Stdout:            &stdout,
	}); err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	var r RoundResult
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &r); err != nil {
		t.Fatalf("decode round: %v", err)
	}
	if r.Dispatches[dispatch.KindTeamRequest][dispatch.ActionRefusedTypedOnly] != 1 {
		t.Errorf("dispatches = %+v, want refused_typed_only=1", r.Dispatches)
	}
	if r.Dispatches[dispatch.KindTeamRequest][dispatch.ActionNoSkillStart] != 1 {
		t.Errorf("dispatches = %+v, want no_skill_start=1", r.Dispatches)
	}
	if len(r.Errors) != 2 ||
		!strings.Contains(r.Errors[0], "refused_typed_only") ||
		!strings.Contains(r.Errors[1], "no_skill_start") {
		t.Errorf("errors = %+v, want refused_typed_only and no_skill_start", r.Errors)
	}
}
