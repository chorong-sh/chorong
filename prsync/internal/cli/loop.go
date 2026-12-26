package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chorong-sh/chorong/prsync/internal/config"
	"github.com/chorong-sh/chorong/prsync/internal/dispatch"
	"github.com/chorong-sh/chorong/prsync/internal/gh"
	"github.com/chorong-sh/chorong/prsync/internal/herdr"
	"github.com/chorong-sh/chorong/prsync/internal/ledger"
	"github.com/chorong-sh/chorong/prsync/internal/loop"
	"github.com/chorong-sh/chorong/prsync/internal/policy"
	"github.com/chorong-sh/chorong/prsync/internal/runlog"
	"github.com/chorong-sh/chorong/prsync/internal/scan"
	executor "github.com/jaeyeom/go-cmdexec"
	"github.com/spf13/cobra"
	"golang.org/x/sys/unix"
)

// ensureSpawner launches detached `prsync loop` processes for `--ensure`.
// Tests may replace it to verify spawning without execing the test binary.
var ensureSpawner = loop.DefaultSpawner

// ensureIsAlive reports whether pid is alive for `--ensure`. Tests may
// replace it to simulate live or dead PIDs deterministically.
var ensureIsAlive = loop.ProcessAlive

func newLoopCmd(stdout io.Writer, exec executor.Executor) *cobra.Command {
	var (
		configPath string
		maxRounds  int
		pause      time.Duration
		parallel   int
		dryRun     bool
		ensure     bool
	)
	cmd := &cobra.Command{
		Use:   "loop",
		Short: "Run scan and dispatch continuously in rounds, or ensure the loop is alive",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("max-rounds") && maxRounds < 0 {
				return &ExitError{Code: ExitUsage, Err: errors.New("--max-rounds: must be >= 0")}
			}
			if cmd.Flags().Changed("pause") && pause < 0 {
				return &ExitError{Code: ExitUsage, Err: errors.New("--pause: must be >= 0")}
			}
			if cmd.Flags().Changed("parallel") && parallel < 1 {
				return &ExitError{Code: ExitUsage, Err: errors.New("--parallel: must be >= 1")}
			}
			parallelSet := cmd.Flags().Changed("parallel")
			cfg, err := loadLoopConfig(configPath, parallelSet, parallel, dryRun)
			if err != nil {
				return err
			}

			if ensure {
				args := buildEnsureArgs(cmd, cfg, configPath, maxRounds, pause, parallel, dryRun)
				if _, err := loop.Ensure(cfg, loop.EnsureOptions{
					Args:    args,
					IsAlive: ensureIsAlive,
					Spawner: ensureSpawner,
				}); err != nil {
					return fmt.Errorf("loop ensure: %w", err)
				}
				return nil
			}

			logStartup(cmd.Context(), "loop", cfg)
			ctx := dispatch.WithStatusWriter(cmd.Context(), cmd.ErrOrStderr())
			wakeCh, stopWake := startSignalForwarder(unix.SIGUSR1)
			defer stopWake()
			reloadCh, stopReload := startSignalForwarder(unix.SIGHUP)
			defer stopReload()

			var reloadConfig func() (config.Config, error)
			if cfg.SourcePath != "" {
				reloadPath := cfg.SourcePath
				if abs, absErr := filepath.Abs(reloadPath); absErr == nil {
					reloadPath = abs
				}
				origSourcePath := cfg.SourcePath
				reloadConfig = func() (config.Config, error) {
					reloaded, loadErr := loadLoopConfig(reloadPath, parallelSet, parallel, dryRun)
					if loadErr != nil {
						return config.Config{}, loadErr
					}
					reloaded.SourcePath = origSourcePath
					return reloaded, nil
				}
			}

			runner := cliLoopRunner(exec)
			err = loop.Run(ctx, cfg, runner, loop.Options{
				MaxRounds:    maxRounds,
				Pause:        pause,
				Exec:         exec,
				WakeCh:       wakeCh,
				ReloadCh:     reloadCh,
				ReloadConfig: reloadConfig,
				WakeWaiterFor: func(c config.Config) loop.WakeWaiter {
					if c.LoopWakeAgentbusName == "" {
						return nil
					}
					return loop.AgentbusWakeWaiter{
						Bin:  c.AgentbusBin,
						Name: c.LoopWakeAgentbusName,
					}
				},
				Stdout: stdout,
				Stderr: cmd.ErrOrStderr(),
			})
			if err != nil {
				if errors.Is(err, loop.ErrAlreadyRunning) {
					return &ExitError{Code: ExitPrecondition, Err: err}
				}
				return fmt.Errorf("loop run: %w", err)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "", "config file path")
	cmd.Flags().IntVar(&maxRounds, "max-rounds", 0, "stop after this many rounds (0 runs until signaled)")
	cmd.Flags().DurationVar(&pause, "pause", 0, "delay between rounds (default 0 starts the next scan at once)")
	cmd.Flags().IntVar(&parallel, "parallel", 0, "max concurrent PR dispatches (overrides dispatch_max_parallel)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "run dispatch in dry-run mode without sending prompts")
	cmd.Flags().BoolVar(&ensure, "ensure", false, "check heartbeat and PID; exit 0 if healthy or start the loop detached")
	return cmd
}

func buildEnsureArgs(cmd *cobra.Command, cfg config.Config, configPath string, maxRounds int, pause time.Duration, parallel int, dryRun bool) []string {
	args := []string{"loop"}
	if configPath != "" {
		if abs, err := filepath.Abs(configPath); err == nil {
			configPath = abs
		}
		args = append(args, "--config", configPath)
	} else if cfg.SourcePath != "" {
		if abs, err := filepath.Abs(cfg.SourcePath); err == nil {
			args = append(args, "--config", abs)
		} else {
			args = append(args, "--config", cfg.SourcePath)
		}
	}
	if cmd.Flags().Changed("max-rounds") {
		args = append(args, "--max-rounds", strconv.Itoa(maxRounds))
	}
	if cmd.Flags().Changed("pause") {
		args = append(args, "--pause", pause.String())
	}
	if cmd.Flags().Changed("parallel") {
		args = append(args, "--parallel", strconv.Itoa(parallel))
	}
	if dryRun {
		args = append(args, "--dry-run")
	}
	if f := cmd.Flag("log-level"); f != nil && f.Changed {
		args = append(args, "--log-level", f.Value.String())
	}
	return args
}

func loadLoopConfig(path string, parallelSet bool, parallel int, dryRun bool) (config.Config, error) {
	cfg, err := config.Load(path)
	if err != nil {
		return config.Config{}, fmt.Errorf("load config: %w", err)
	}
	if parallelSet {
		cfg.DispatchMaxParallel = parallel
	}
	if err := cfg.Validate(); err != nil {
		return config.Config{}, fmt.Errorf("validate config: %w", err)
	}
	cfg.DryRun = dryRun
	return cfg, nil
}

func startSignalForwarder(sig os.Signal) (<-chan struct{}, func()) {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, sig)
	outCh := make(chan struct{}, 1)
	stopCh := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stopCh:
				return
			case <-sigCh:
				select {
				case outCh <- struct{}{}:
				default:
				}
			}
		}
	}()
	return outCh, func() {
		signal.Stop(sigCh)
		close(stopCh)
		wg.Wait()
	}
}

func cliLoopRunner(exec executor.Executor) loop.RoundRunner {
	deduper := loop.NewRoundDeduper()
	return loop.RoundFunc(func(ctx context.Context, cfg config.Config, round int) loop.RoundResult {
		started := time.Now().UTC()
		res := loop.RoundResult{Round: round, StartedAt: started}

		scanDoc, err := loadFullScanRaw(ctx, cfg, exec)
		if err != nil {
			res.EndedAt = time.Now().UTC()
			if gh.IsRateLimited(err) {
				res.RateLimited = true
				res.RateLimitReset = resolveRateLimitReset(ctx, exec, cfg, err, res.EndedAt)
			}
			res.Err = scanExit(err, cfg).Error()
			return res
		}
		res.Scan = scanDoc
		res.Scanned = len(scanDoc.PRs)
		pruneRoundDeduper(deduper, scanDoc)

		held := dispatch.LoadHoldFile(ctx, cfg.DispatchHoldFile)
		res.HeldPRs = dispatch.HeldPRs(scanDoc, cfg, held)

		if checkLoopPreRoundGate(ctx, exec, cfg, &res) {
			finalizeLoopRound(ctx, exec, cfg, held, &res)
			return res
		}

		out, err := dispatchWithDocDedupe(ctx, exec, cfg, scanDoc, nil, dispatchModes{}, "", false, deduper, "prsync loop", held)
		if out != nil {
			res.Dispatch = *out
		}
		if err != nil {
			if errors.Is(err, dispatch.ErrLeaseRequired) {
				res.FatalErr = dispatchExit(err, cfg)
			}
			if gh.IsRateLimited(err) {
				res.RateLimited = true
				res.RateLimitReset = resolveRateLimitReset(ctx, exec, cfg, err, time.Now().UTC())
			}
			res.Err = err.Error()
			finalizeLoopRound(ctx, exec, cfg, held, &res)
			return res
		}
		var inboxDoc *dispatch.Document
		if cfg.Policy.CIFix != config.PolicyOff {
			var inboxErr error
			inboxDoc, inboxErr = processCIFixInboxWithDocDedupe(ctx, exec, cfg, scanDoc, nil, false, dispatchedPRSet(out), deduper, "prsync loop", held)
			if inboxDoc != nil && len(inboxDoc.Results) > 0 {
				res.CIFixInbox = inboxDoc.Results
			}
			if inboxErr != nil {
				if errors.Is(inboxErr, dispatch.ErrLeaseRequired) {
					res.FatalErr = dispatchExit(inboxErr, cfg)
				}
				if gh.IsRateLimited(inboxErr) {
					res.RateLimited = true
					res.RateLimitReset = resolveRateLimitReset(ctx, exec, cfg, inboxErr, time.Now().UTC())
				}
				res.Err = inboxErr.Error()
			}
		}
		if res.FatalErr == nil && cfg.TeamRequestDispatch != config.PolicyOff {
			skipPRs := roundDispatchedPRSet(cfg.DryRun, out, inboxDoc)
			teamDoc, teamErr := processTeamRequestsWithDoc(ctx, exec, cfg, scanDoc, skipPRs, deduper, "prsync loop", held)
			if len(teamDoc.Decisions) > 0 {
				res.TeamRequest = teamDoc.Decisions
			}
			if teamDoc.BlockedLeaseHolder != nil && res.BlockedLeaseHolder == nil {
				res.BlockedLeaseHolder = teamDoc.BlockedLeaseHolder
			}
			if teamErr != nil {
				if errors.Is(teamErr, dispatch.ErrLeaseRequired) {
					res.FatalErr = dispatchExit(teamErr, cfg)
				}
				if gh.IsRateLimited(teamErr) {
					res.RateLimited = true
					res.RateLimitReset = resolveRateLimitReset(ctx, exec, cfg, teamErr, time.Now().UTC())
				}
				if res.Err != "" {
					res.Err += "; " + teamErr.Error()
				} else {
					res.Err = teamErr.Error()
				}
			}
		}
		if cfg.Policy.BotRereview != config.PolicyOff {
			botDecisions, botErr := runLoopBotRereview(ctx, exec, cfg, scanDoc, held)
			if len(botDecisions) > 0 {
				res.BotRereview = botDecisions
			}
			if botErr != nil {
				if gh.IsRateLimited(botErr) {
					res.RateLimited = true
					res.RateLimitReset = resolveRateLimitReset(ctx, exec, cfg, botErr, time.Now().UTC())
				}
				if res.Err != "" {
					res.Err += "; " + botErr.Error()
				} else {
					res.Err = botErr.Error()
				}
			}
		}
		finalizeLoopRound(ctx, exec, cfg, held, &res)
		return res
	})
}

func resolveRateLimitReset(ctx context.Context, exec executor.Executor, cfg config.Config, err error, now time.Time) time.Time {
	if resetAt, ok := gh.RateLimitResetFromError(err, now); ok {
		return resetAt
	}
	if resetAt, ok := gh.NewClient(exec, cfg.GHBin).RateLimitReset(ctx); ok {
		return resetAt
	}
	return time.Time{}
}

func pruneRoundDeduper(d *loop.RoundDeduper, doc scan.Document) {
	if d == nil || !scan.Started(doc) {
		return
	}
	open := make(map[string]struct{}, len(doc.PRs))
	for _, pr := range doc.PRs {
		open[fmt.Sprintf("%s#%d", pr.Repo, pr.Number)] = struct{}{}
	}
	d.Prune(open)
}

func checkLoopPreRoundGate(ctx context.Context, exec executor.Executor, cfg config.Config, res *loop.RoundResult) bool {
	if len(cfg.LoopPreRoundCmd) == 0 {
		return false
	}
	gate := loop.CheckPreRoundGate(ctx, exec, cfg, time.Now().UTC())
	res.GateChecked = gate.Checked
	if !gate.Gated {
		return false
	}
	res.Gated = true
	res.GateReason = gate.Reason
	res.GatePause = gate.Pause
	res.Dispatch = dispatch.Document{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		DryRun:      cfg.DryRun,
		Results:     []dispatch.Item{},
	}
	return true
}

func finalizeLoopRound(ctx context.Context, exec executor.Executor, cfg config.Config, held *dispatch.HoldSet, res *loop.RoundResult) {
	res.EndedAt = time.Now().UTC()
	if cfg.GateLease != "off" && cfg.LeaseBlockedHolderAfter > 0 {
		h := herdr.NewClient(exec, cfg.HerdrBin)
		p := gateProbes(exec, h)
		p.Remote = func(machine string) dispatch.RemoteHerdr { return machineHerdr(exec, cfg, machine) }
		if holder, checked, err := dispatch.CheckBlockedLeaseHolder(ctx, h, cfg, p, res.EndedAt); err == nil && checked {
			res.BlockedLeaseHolder = holder
		} else if res.Dispatch.BlockedLeaseHolder != nil {
			res.BlockedLeaseHolder = res.Dispatch.BlockedLeaseHolder
		}
	}
	if res.FatalErr == nil &&
		cfg.Policy.BotRereview == config.PolicyOff &&
		strings.TrimSpace(cfg.Policy.BotRereviewLogin) != "" &&
		strings.TrimSpace(cfg.Policy.BotRereviewBody) != "" {
		res.RereviewPreview = runLoopBotRereviewPreview(ctx, exec, cfg, res.Scan, held)
	}

	var blockedSince map[string]time.Time
	if cfg.StateFile != "" {
		tracker, err := loop.LoadBlockedTracker(loop.BlockedStatePath(cfg.StateDir(), cfg.SourcePath))
		if err != nil {
			runlog.FromContext(ctx).Warn("loop_blocked_state_load", "error", err.Error())
		} else {
			tracker.Update(res.Scan, *res, res.EndedAt)
			if err := tracker.Save(); err != nil {
				runlog.FromContext(ctx).Warn("loop_blocked_state_save", "error", err.Error())
			}
			blockedSince = tracker.Since
		}
	}

	var lgr *ledger.Store
	if cfg.Policy.LedgerFileConfigured || cfg.StateFile != "" {
		if path := cfg.ResolvedLedgerFile(); path != "" {
			lgr = &ledger.Store{Path: path}
		}
	}
	loop.PopulateNeedsJudgment(ctx, res, loop.JudgmentInput{
		Config:       cfg,
		Now:          res.EndedAt,
		Ledger:       lgr,
		BlockedSince: blockedSince,
	})
}

func runLoopBotRereviewPreview(ctx context.Context, exec executor.Executor, cfg config.Config, scanDoc scan.Document, held *dispatch.HoldSet) []policy.Decision {
	previewCfg := cfg
	previewCfg.Policy.BotRereview = config.PolicyDryRun
	previewCfg.DryRun = true
	decisions, err := runLoopBotRereview(ctx, exec, previewCfg, scanDoc, held)
	if err != nil {
		runlog.FromContext(ctx).Warn("loop_rereview_due_check", "error", err.Error())
	}
	return decisions
}

func runLoopBotRereview(ctx context.Context, exec executor.Executor, cfg config.Config, scanDoc scan.Document, held *dispatch.HoldSet) ([]policy.Decision, error) {
	botCfg := cfg
	botCfg.Policy.CatchUp = config.PolicyOff
	botCfg.Policy.Rebase = config.PolicyOff
	botCfg.Policy.NitReply = config.PolicyOff
	botCfg.Policy.CIFix = config.PolicyOff
	botCfg.Policy.QueueFix = config.PolicyOff

	eng := &policy.Engine{
		Ledger: &ledger.Store{Path: cfg.ResolvedLedgerFile()},
		Guard:  policy.ExecGuardRunner{Exec: exec},
		GH:     gh.NewClient(exec, cfg.GHBin),
	}
	doc, err := eng.Run(ctx, botCfg, scanDoc, policy.RunOptions{DryRun: cfg.DryRun, Held: held})
	if err != nil {
		return doc.Decisions, fmt.Errorf("bot_rereview: %w", err)
	}
	for _, d := range doc.Decisions {
		if d.Decision == policy.DecisionError {
			return doc.Decisions, fmt.Errorf("bot_rereview %s: %s", d.PR, d.Detail)
		}
	}
	return doc.Decisions, nil
}

func processTeamRequestsWithDoc(
	ctx context.Context,
	exec executor.Executor,
	cfg config.Config,
	doc scan.Document,
	skipPRs map[string]bool,
	roundDedupe dispatch.RoundDeduper,
	processName string,
	held *dispatch.HoldSet,
) (dispatch.TeamRequestDocument, error) {
	h := herdr.NewClient(exec, cfg.HerdrBin)
	ctx = withGateProbes(ctx, exec, cfg, h)
	opts := dispatch.TeamRequestOptions{
		Doc:         doc,
		SkipPRs:     skipPRs,
		RunnerPane:  h.RunnerPane(ctx),
		Ledger:      &ledger.Store{Path: cfg.ResolvedLedgerFile()},
		Guard:       dispatch.ExecGuardRunner{Exec: exec},
		RoundDedupe: roundDedupe,
		ProcessName: processName,
		Held:        held,
		Remote:      func(machine string) dispatch.Herdr { return machineHerdr(exec, cfg, machine) },
		Opener: func(machine string) dispatch.TabOpener {
			if machine == "" {
				return h
			}
			return machineHerdr(exec, cfg, machine)
		},
	}
	if cfg.WakeBeforePrompt == "auto" {
		opts.Waker = promptWaker(exec)
	}
	out, err := dispatch.RunTeamRequests(ctx, h, dispatch.FileStore{Path: cfg.StateFile, Scope: cfg.TabMachine}, cfg, opts, time.Now())
	return out, err //nolint:wrapcheck // caller classifies dispatch errors
}

func dispatchedPRSet(doc *dispatch.Document) map[string]bool {
	return roundDispatchedPRSet(false, doc)
}

func roundDispatchedPRSet(dryRun bool, docs ...*dispatch.Document) map[string]bool {
	var out map[string]bool
	for _, doc := range docs {
		if doc == nil {
			continue
		}
		for _, r := range doc.Results {
			matched := false
			switch r.Action {
			case dispatch.ActionDispatched, dispatch.ActionDispatchedTimeout,
				dispatch.ActionDispatchedBlocked, dispatch.ActionOpenedTabAndDispatched:
				matched = true
			case dispatch.ActionWouldDispatch, dispatch.ActionWouldOpenTab:
				matched = dryRun
			}
			if matched {
				if out == nil {
					out = make(map[string]bool)
				}
				out[fmt.Sprintf("%s#%d", r.Repo, r.Number)] = true
			}
		}
	}
	return out
}
