// Package loop runs prsync scan+dispatch rounds back-to-back with single-instance locking and heartbeats.
package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"text/template"
	"time"

	"github.com/chorong-sh/chorong/prsync/internal/config"
	"github.com/chorong-sh/chorong/prsync/internal/dispatch"
	"github.com/chorong-sh/chorong/prsync/internal/policy"
	"github.com/chorong-sh/chorong/prsync/internal/runlog"
	"github.com/chorong-sh/chorong/prsync/internal/scan"
	executor "github.com/jaeyeom/go-cmdexec"
)

// Default timing bounds for loop heartbeat maintenance and stale detection.
const (
	DefaultHeartbeatInterval = 30 * time.Second
	DefaultStaleAfter        = 10 * time.Minute
)

// Clock supplies current time for loop heartbeats and scheduling.
type Clock interface {
	Now() time.Time
}

// Sleeper pauses between loop rounds.
type Sleeper interface {
	Sleep(ctx context.Context, d time.Duration) error
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

type realSleeper struct{}

func (realSleeper) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("loop sleep: %w", ctx.Err())
	case <-t.C:
		return nil
	}
}

// RoundResult captures the outcome of one scan+dispatch round in loop mode.
type RoundResult struct {
	Round              int                            `json:"round"`
	StartedAt          time.Time                      `json:"started_at"` //nolint:tagliatelle // outbound contract
	EndedAt            time.Time                      `json:"ended_at"`   //nolint:tagliatelle // outbound contract
	Scan               scan.Document                  `json:"-"`
	Scanned            int                            `json:"scanned"`
	Gated              bool                           `json:"gated,omitempty"`
	GateReason         string                         `json:"gate_reason,omitempty"` //nolint:tagliatelle // outbound contract
	GateChecked        bool                           `json:"-"`
	GatePause          time.Duration                  `json:"-"`
	RateLimited        bool                           `json:"rate_limited,omitempty"`     //nolint:tagliatelle // outbound contract
	RateLimitReset     time.Time                      `json:"rate_limit_reset,omitempty"` //nolint:tagliatelle // outbound contract
	Dispatch           dispatch.Document              `json:"dispatch"`
	CIFixInbox         []dispatch.Item                `json:"ci_fix_inbox,omitempty"` //nolint:tagliatelle // outbound contract
	BotRereview        []policy.Decision              `json:"bot_rereview,omitempty"` //nolint:tagliatelle // outbound contract
	TeamRequest        []dispatch.TeamRequestDecision `json:"team_request,omitempty"` //nolint:tagliatelle // outbound contract
	RereviewPreview    []policy.Decision              `json:"-"`
	BlockedLeaseHolder *dispatch.BlockedLeaseHolder   `json:"blocked_lease_holder,omitempty"` //nolint:tagliatelle // outbound contract
	HeldPRs            []dispatch.HeldPR              `json:"held_prs,omitempty"`             //nolint:tagliatelle // outbound contract
	NeedsJudgment      []JudgmentItem                 `json:"needs_judgment"`                 //nolint:tagliatelle // outbound contract
	NeedsJudgmentCount int                            `json:"needs_judgment_count"`           //nolint:tagliatelle // outbound contract
	Dispatches         map[string]map[string]int      `json:"dispatches"`
	Skips              map[string]int                 `json:"skips"`
	Errors             []string                       `json:"errors"`
	NextPause          string                         `json:"next_pause"`                  //nolint:tagliatelle // outbound contract
	NextPauseKind      string                         `json:"next_pause_kind,omitempty"`   //nolint:tagliatelle // outbound contract
	NextPauseReason    string                         `json:"next_pause_reason,omitempty"` //nolint:tagliatelle // outbound contract
	NextPauseUntil     *time.Time                     `json:"next_pause_until,omitempty"`  //nolint:tagliatelle // outbound contract
	Err                string                         `json:"error,omitempty"`
	FatalErr           error                          `json:"-"`
}

// DispatchCount returns the total number of dispatches across all kinds and outcomes.
func (r RoundResult) DispatchCount() int {
	total := 0
	for _, byOutcome := range r.Dispatches {
		for _, n := range byOutcome {
			total += n
		}
	}
	return total
}

// SkipCount returns the total number of skipped items across all reasons.
func (r RoundResult) SkipCount() int {
	total := 0
	for _, n := range r.Skips {
		total += n
	}
	return total
}

// RoundRunner executes a single scan+dispatch round. Implementations may wrap
// another RoundRunner to add pre-round gates or prompt transformations.
type RoundRunner interface {
	RunRound(ctx context.Context, cfg config.Config, round int) RoundResult
}

// RoundFunc adapts a function into a RoundRunner.
type RoundFunc func(ctx context.Context, cfg config.Config, round int) RoundResult

// RunRound calls f(ctx, cfg, round).
func (f RoundFunc) RunRound(ctx context.Context, cfg config.Config, round int) RoundResult {
	return f(ctx, cfg, round)
}

// Options configures Run.
type Options struct {
	MaxRounds         int
	Pause             time.Duration
	HeartbeatInterval time.Duration
	Clock             Clock
	Sleeper           Sleeper
	Exec              executor.Executor
	WakeCh            <-chan struct{}
	WakeWaiter        WakeWaiter
	WakeWaiterFor     func(config.Config) WakeWaiter
	ReloadConfig      func() (config.Config, error)
	ReloadCh          <-chan struct{}
	Stdout            io.Writer
	Stderr            io.Writer
	OnRound           func(RoundResult)
}

// Run executes scan+dispatch rounds until ctx is canceled (stopping cleanly
// after the current round finishes), MaxRounds is reached, or a fatal setup
// error occurs. Only one loop per config may run at a time.
func Run(ctx context.Context, cfg config.Config, runner RoundRunner, opts Options) error {
	if runner == nil {
		return errors.New("loop: nil round runner")
	}
	opts = defaultLoopOptions(opts)
	roundLogTmpl, err := parseRoundLogTemplate(cfg)
	if err != nil {
		return err
	}

	stateDir := filepath.Dir(cfg.StateFile)
	lock, err := AcquireLock(LockPath(stateDir, cfg.SourcePath))
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()

	hbPath := HeartbeatPath(stateDir, cfg.SourcePath)
	now := opts.Clock.Now().UTC()
	hb := &heartbeatState{
		path: hbPath,
		hb: Heartbeat{
			PID:        os.Getpid(),
			ConfigPath: NormalizedConfigPath(cfg.SourcePath),
			Round:      0,
			State:      "starting",
			StartedAt:  now,
			UpdatedAt:  now,
		},
	}
	if err := hb.write(); err != nil {
		return err
	}
	stopTicker := hb.startTicker(opts.HeartbeatInterval, opts.Clock)
	defer func() {
		stopTicker()
		_ = RemoveHeartbeat(hbPath)
	}()

	log := runlog.FromContext(ctx)
	log.Info("loop_start", "pid", hb.hb.PID, "config_path", cfg.SourcePath, "max_rounds", opts.MaxRounds, "pause", opts.Pause.String())

	live := &liveConfig{
		cfg:          cfg,
		roundLogTmpl: roundLogTmpl,
	}
	onSIGHUP := func() {
		live.reload(ctx, opts, reloadTriggerSIGHUP)
	}

	for round := 1; opts.MaxRounds <= 0 || round <= opts.MaxRounds; round++ {
		if ctx.Err() != nil {
			log.Info("loop_stop", "reason", "signal_before_round", "round", round-1)
			return nil
		}
		if drainSignal(opts.ReloadCh) {
			live.reload(ctx, opts, reloadTriggerSIGHUP)
		} else if round > 1 {
			live.reload(ctx, opts, reloadTriggerRound)
		}
		curCfg, curTmpl := live.snapshot()
		done, err := executeRound(ctx, live, curCfg, runner, hb, round, opts, curTmpl, onSIGHUP)
		if err != nil || done {
			return err
		}
	}
	return nil
}

func defaultLoopOptions(opts Options) Options {
	if opts.Clock == nil {
		opts.Clock = realClock{}
	}
	if opts.Sleeper == nil {
		opts.Sleeper = realSleeper{}
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = DefaultHeartbeatInterval
	}
	return opts
}

func executeRound(ctx context.Context, live *liveConfig, cfg config.Config, runner RoundRunner, hb *heartbeatState, round int, opts Options, roundLogTmpl *template.Template, onSIGHUP func()) (bool, error) {
	log := runlog.FromContext(ctx)
	roundStart := opts.Clock.Now().UTC()
	if err := hb.update(func(h *Heartbeat) {
		h.Round = round
		h.State = "running"
		h.LastRoundStart = roundStart
		h.PauseKind = ""
		h.PauseReason = ""
		h.PausedUntil = time.Time{}
		h.UpdatedAt = roundStart
	}); err != nil {
		return false, err
	}

	// Finish the in-progress round before honoring SIGTERM/SIGINT.
	res := runner.RunRound(context.WithoutCancel(ctx), cfg, round)
	res.Round = round
	if res.StartedAt.IsZero() {
		res.StartedAt = roundStart
	}
	roundEnd := opts.Clock.Now().UTC()
	if res.EndedAt.IsZero() {
		res.EndedAt = roundEnd
	}
	if err := hb.update(func(h *Heartbeat) {
		h.Round = round
		h.State = "idle"
		h.LastRoundEnd = roundEnd
		h.UpdatedAt = roundEnd
		h.BlockedLeaseHolder = res.BlockedLeaseHolder
		switch {
		case res.Gated:
			h.LastGateResult = GateResultGated
			h.LastGateReason = res.GateReason
		case res.GateChecked:
			h.LastGateResult = GateResultPass
			h.LastGateReason = ""
		}
	}); err != nil {
		return false, err
	}

	if drainSignal(opts.ReloadCh) {
		live.reload(ctx, opts, reloadTriggerSIGHUP)
	}
	pauseCfg, _ := live.snapshot()

	plan := planNextPause(ctx, pauseCfg, round, res, opts, roundEnd)
	populateRoundSummary(&res, plan)

	if err := emitRoundResult(opts, &res); err != nil {
		return false, err
	}
	logArgs := []any{"round", round, "scanned", res.Scanned, "results", len(res.Dispatch.Results), "dispatches", res.DispatchCount(), "skips", res.SkipCount(), "errors", len(res.Errors), "needs_judgment", res.NeedsJudgmentCount, "next_pause", res.NextPause, "gated", res.Gated, "gate_reason", res.GateReason, "error", res.Err}
	if res.BlockedLeaseHolder != nil {
		logArgs = append(logArgs, "blocked_lease_holder", res.BlockedLeaseHolder.Handle, "blocked_for", res.BlockedLeaseHolder.BlockedFor)
	}
	if len(res.HeldPRs) > 0 {
		logArgs = append(logArgs, "held", len(res.HeldPRs))
	}
	log.Info("loop_round_end", logArgs...)

	runRoundHook(ctx, cfg, res, opts)
	writeRoundLog(ctx, cfg.LoopRoundLog, roundLogTmpl, res, opts)

	if res.FatalErr != nil {
		return false, res.FatalErr
	}
	if ctx.Err() != nil {
		log.Info("loop_stop", "reason", "signal_after_round", "round", round)
		return true, nil
	}
	if opts.MaxRounds > 0 && round >= opts.MaxRounds {
		log.Info("loop_stop", "reason", "max_rounds", "round", round)
		return true, nil
	}
	return executePausePlan(ctx, hb, round, res, pauseCfg, plan, opts, onSIGHUP)
}

func executePausePlan(ctx context.Context, hb *heartbeatState, round int, res RoundResult, cfg config.Config, plan pausePlan, opts Options, onSIGHUP func()) (bool, error) {
	if plan.duration <= 0 {
		return false, nil
	}
	sleepAt := opts.Clock.Now().UTC()
	d := plan.duration
	if plan.kind == PauseKindRateLimit && !res.RateLimitReset.IsZero() {
		d = rateLimitPauseDuration(res.RateLimitReset, sleepAt, cfg.LoopRateLimitPause, opts.Pause)
		if d <= 0 {
			return false, nil
		}
	}
	waiter := opts.WakeWaiter
	if waiter == nil && opts.WakeWaiterFor != nil {
		waiter = opts.WakeWaiterFor(cfg)
	}
	switch plan.kind {
	case PauseKindRateLimit, PauseKindGate, PauseKindQuiet:
		return runNamedPause(ctx, hb, round, plan.kind, plan.reason, d, sleepAt, waiter, opts, onSIGHUP)
	default:
		if err := hb.update(func(h *Heartbeat) {
			h.State = "sleeping"
			h.PauseKind = ""
			h.PauseReason = ""
			h.PausedUntil = time.Time{}
			h.UpdatedAt = sleepAt
		}); err != nil {
			return false, err
		}
		if _, canceled := waitForPause(ctx, opts.Sleeper, d, opts.WakeCh, waiter, opts.ReloadCh, onSIGHUP, sleepAt); canceled {
			runlog.FromContext(ctx).Info("loop_stop", "reason", "signal_during_pause", "round", round)
			return true, nil
		}
		return false, nil
	}
}

func runNamedPause(ctx context.Context, hb *heartbeatState, round int, kind, reason string, d time.Duration, sleepAt time.Time, waiter WakeWaiter, opts Options, onSIGHUP func()) (bool, error) {
	until := sleepAt.Add(d).UTC()
	if err := hb.update(func(h *Heartbeat) {
		h.State = StatePaused
		h.PauseKind = kind
		h.PauseReason = reason
		h.PausedUntil = until
		h.UpdatedAt = sleepAt
	}); err != nil {
		return false, err
	}
	log := runlog.FromContext(ctx)
	log.Info(pauseLogEvent(kind), "round", round, "kind", kind, "duration", d.String(), "until", until.Format(time.RFC3339), "reason", reason)
	via, canceled := waitForPause(ctx, opts.Sleeper, d, opts.WakeCh, waiter, opts.ReloadCh, onSIGHUP, sleepAt)
	if canceled {
		log.Info("loop_stop", "reason", "signal_during_pause", "round", round)
		return true, nil
	}
	if via != "" {
		if kind == PauseKindGate {
			log.Info("loop_gate_wake", "round", round, "via", via, "reason", reason)
		} else {
			log.Info("loop_pause_wake", "round", round, "kind", kind, "via", via, "reason", reason)
		}
	} else {
		if kind == PauseKindGate {
			log.Info("loop_gate_resume", "round", round, "reason", "timer")
		} else {
			log.Info("loop_pause_resume", "round", round, "kind", kind, "reason", "timer")
		}
	}
	if err := hb.update(func(h *Heartbeat) {
		h.State = "idle"
		h.PauseKind = ""
		h.PauseReason = ""
		h.PausedUntil = time.Time{}
		h.UpdatedAt = opts.Clock.Now().UTC()
	}); err != nil {
		return false, err
	}
	return false, nil
}

func pauseLogEvent(kind string) string {
	switch kind {
	case PauseKindGate:
		return "loop_gate_pause"
	case PauseKindRateLimit:
		return "loop_ratelimit_pause"
	case PauseKindQuiet:
		return "loop_quiet_pause"
	default:
		return "loop_pause"
	}
}

func rateLimitPauseDuration(resetAt, now time.Time, floor, minPause time.Duration) time.Duration {
	d := floor
	if !resetAt.IsZero() {
		if untilReset := resetAt.Sub(now); untilReset > d {
			d = untilReset
		}
	}
	if minPause > d {
		d = minPause
	}
	if d < 0 {
		return 0
	}
	return d
}

func rateLimitPauseReason(resetAt time.Time) string {
	if !resetAt.IsZero() {
		return fmt.Sprintf("github rate limit (reset %s)", resetAt.UTC().Format(time.RFC3339))
	}
	return "github rate limit"
}

func roundDispatched(res RoundResult) bool {
	dryRun := res.Dispatch.DryRun
	for _, it := range res.Dispatch.Results {
		if isDispatchedAction(it.Action, dryRun) {
			return true
		}
	}
	for _, it := range res.CIFixInbox {
		if isDispatchedAction(it.Action, dryRun) {
			return true
		}
	}
	for _, d := range res.BotRereview {
		if d.Decision == policy.DecisionDispatch || (dryRun && d.Decision == policy.DecisionDryRun) {
			return true
		}
	}
	for _, d := range res.TeamRequest {
		if d.Decision == dispatch.TeamRequestDecisionDispatch || (dryRun && d.Decision == dispatch.TeamRequestDecisionDryRun) {
			return true
		}
	}
	return false
}

func isDispatchedAction(action string, dryRun bool) bool {
	switch action {
	case dispatch.ActionDispatched, dispatch.ActionDispatchedTimeout,
		dispatch.ActionDispatchedBlocked, dispatch.ActionOpenedTabAndDispatched:
		return true
	case dispatch.ActionWouldDispatch, dispatch.ActionWouldOpenTab:
		return dryRun
	default:
		return false
	}
}

func waitForPause(ctx context.Context, sleeper Sleeper, d time.Duration, wakeCh <-chan struct{}, waiter WakeWaiter, reloadCh <-chan struct{}, onReload func(), pauseStart time.Time) (string, bool) {
	if d <= 0 {
		return "", ctx.Err() != nil
	}
	pauseCtx, cancelPause := context.WithCancel(ctx)
	defer cancelPause()

	var (
		mu      sync.Mutex
		wakeVia string
	)
	setWake := func(via string) {
		mu.Lock()
		if wakeVia == "" {
			wakeVia = via
		}
		mu.Unlock()
		cancelPause()
	}

	var wg sync.WaitGroup
	if waiter != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			via, err := waiter.Wait(pauseCtx, pauseStart)
			if err != nil {
				if pauseCtx.Err() == nil {
					runlog.FromContext(ctx).Warn("loop_wake_waiter_error", "error", err.Error())
				}
				return
			}
			if via == "" {
				via = "agentbus"
			}
			setWake(via)
		}()
	}
	if wakeCh != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case <-pauseCtx.Done():
			case <-wakeCh:
				setWake("signal")
			}
		}()
	}
	if reloadCh != nil && onReload != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-pauseCtx.Done():
					return
				case <-reloadCh:
					onReload()
				}
			}
		}()
	}

	_ = sleeper.Sleep(pauseCtx, d)
	cancelPause()
	wg.Wait()

	if ctx.Err() != nil {
		return "", true
	}
	mu.Lock()
	via := wakeVia
	mu.Unlock()
	return via, false
}

func emitRoundResult(opts Options, res *RoundResult) error {
	if len(res.HeldPRs) > 1 {
		sort.Slice(res.HeldPRs, func(i, j int) bool {
			if res.HeldPRs[i].Repo != res.HeldPRs[j].Repo {
				return res.HeldPRs[i].Repo < res.HeldPRs[j].Repo
			}
			if res.HeldPRs[i].Number != res.HeldPRs[j].Number {
				return res.HeldPRs[i].Number < res.HeldPRs[j].Number
			}
			return res.HeldPRs[i].Source < res.HeldPRs[j].Source
		})
	}
	if res.NeedsJudgment == nil {
		res.NeedsJudgment = []JudgmentItem{}
	} else {
		sort.Slice(res.NeedsJudgment, func(i, j int) bool {
			if res.NeedsJudgment[i].Repo != res.NeedsJudgment[j].Repo {
				return res.NeedsJudgment[i].Repo < res.NeedsJudgment[j].Repo
			}
			if res.NeedsJudgment[i].PR != res.NeedsJudgment[j].PR {
				return res.NeedsJudgment[i].PR < res.NeedsJudgment[j].PR
			}
			return res.NeedsJudgment[i].Reason < res.NeedsJudgment[j].Reason
		})
	}
	res.NeedsJudgmentCount = len(res.NeedsJudgment)
	if opts.OnRound != nil {
		opts.OnRound(*res)
	}
	if opts.Stdout != nil {
		line, err := json.Marshal(*res)
		if err != nil {
			return fmt.Errorf("encode round %d result: %w", res.Round, err)
		}
		if _, err := fmt.Fprintf(opts.Stdout, "%s\n", line); err != nil {
			return fmt.Errorf("write round %d result: %w", res.Round, err)
		}
	}
	if opts.Stderr != nil && res.Err != "" {
		_, _ = fmt.Fprintf(opts.Stderr, "prsync: loop round %d: %s\n", res.Round, res.Err)
	}
	return nil
}

type heartbeatState struct {
	mu   sync.Mutex
	path string
	hb   Heartbeat
}

func (s *heartbeatState) write() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return WriteHeartbeat(s.path, s.hb)
}

func (s *heartbeatState) update(fn func(*Heartbeat)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.hb)
	return WriteHeartbeat(s.path, s.hb)
}

func (s *heartbeatState) startTicker(interval time.Duration, clock Clock) func() {
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				_ = s.update(func(h *Heartbeat) {
					h.UpdatedAt = clock.Now().UTC()
				})
			}
		}
	}()
	return func() {
		close(stop)
		wg.Wait()
	}
}
