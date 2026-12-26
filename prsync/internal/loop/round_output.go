package loop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"
	"time"

	"github.com/chorong-sh/chorong/prsync/internal/config"
	"github.com/chorong-sh/chorong/prsync/internal/dispatch"
	"github.com/chorong-sh/chorong/prsync/internal/policy"
	"github.com/chorong-sh/chorong/prsync/internal/runlog"
	executor "github.com/jaeyeom/go-cmdexec"
)

const (
	defaultRoundHookTimeout = 30 * time.Second
	pauseKindSleep          = "pause"
)

type pausePlan struct {
	kind     string
	reason   string
	duration time.Duration
	until    time.Time
}

func planNextPause(ctx context.Context, cfg config.Config, round int, res RoundResult, opts Options, now time.Time) pausePlan {
	if res.FatalErr != nil || ctx.Err() != nil || (opts.MaxRounds > 0 && round >= opts.MaxRounds) {
		return pausePlan{}
	}
	if res.RateLimited {
		d := rateLimitPauseDuration(res.RateLimitReset, now, cfg.LoopRateLimitPause, opts.Pause)
		if d <= 0 {
			return pausePlan{}
		}
		return pausePlan{
			kind:     PauseKindRateLimit,
			reason:   rateLimitPauseReason(res.RateLimitReset),
			duration: d,
			until:    now.Add(d).UTC(),
		}
	}
	if res.Gated {
		d := res.GatePause
		if d == 0 && !res.GateChecked {
			d = cfg.LoopGatePause
		}
		if d <= 0 {
			return pausePlan{}
		}
		return pausePlan{
			kind:     PauseKindGate,
			reason:   res.GateReason,
			duration: d,
			until:    now.Add(d).UTC(),
		}
	}
	if !roundDispatched(res) && cfg.LoopQuietPause > 0 {
		d := max(cfg.LoopQuietPause, opts.Pause)
		return pausePlan{
			kind:     PauseKindQuiet,
			reason:   "quiet (no dispatches)",
			duration: d,
			until:    now.Add(d).UTC(),
		}
	}
	if opts.Pause <= 0 {
		return pausePlan{}
	}
	return pausePlan{
		kind:     pauseKindSleep,
		duration: opts.Pause,
		until:    now.Add(opts.Pause).UTC(),
	}
}

func populateRoundSummary(res *RoundResult, plan pausePlan) {
	res.Dispatches = make(map[string]map[string]int)
	res.Skips = make(map[string]int)

	var (
		itemErrs    []string
		itemDetails []string
	)
	for _, it := range res.Dispatch.Results {
		if msg, detail, ok := recordDispatchItem(res, it, dispatch.KindComment); ok {
			itemErrs = append(itemErrs, msg)
			itemDetails = append(itemDetails, detail)
		}
	}
	for _, it := range res.CIFixInbox {
		if msg, detail, ok := recordDispatchItem(res, it, dispatch.KindCIFix); ok {
			itemErrs = append(itemErrs, msg)
			itemDetails = append(itemDetails, detail)
		}
	}
	for _, d := range res.BotRereview {
		if msg, detail, ok := recordPolicyDecision(res, d); ok {
			itemErrs = append(itemErrs, msg)
			itemDetails = append(itemDetails, detail)
		}
	}
	for _, d := range res.TeamRequest {
		if msg, detail, ok := recordTeamRequestDecision(res, d); ok {
			itemErrs = append(itemErrs, msg)
			itemDetails = append(itemDetails, detail)
		}
	}
	res.Errors = mergeRoundErrors(res.Err, itemErrs, itemDetails)

	if plan.duration > 0 {
		res.NextPause = plan.duration.String()
		res.NextPauseKind = plan.kind
		res.NextPauseReason = plan.reason
		until := plan.until.UTC()
		res.NextPauseUntil = &until
	} else {
		res.NextPause = "0s"
		res.NextPauseKind = ""
		res.NextPauseReason = ""
		res.NextPauseUntil = nil
	}
}

func recordDispatchItem(res *RoundResult, it dispatch.Item, defaultKind string) (string, string, bool) {
	if it.Action == "" {
		return "", "", false
	}
	kind := it.Kind
	if kind == "" {
		kind = defaultKind
	}
	if isSkipDispatchAction(it.Action) {
		res.Skips[it.Action]++
	} else {
		addDispatchOutcome(res.Dispatches, kind, it.Action)
	}
	if isErrorDispatchAction(it.Action) {
		return formatDispatchItemError(it), strings.TrimSpace(it.Detail), true
	}
	return "", "", false
}

func recordPolicyDecision(res *RoundResult, d policy.Decision) (string, string, bool) {
	kind := d.Kind
	if kind == "" {
		kind = policy.KindBotRereview
	}
	switch d.Decision {
	case policy.DecisionSkip, policy.DecisionReport:
		reason := d.Reason
		if reason == "" {
			reason = string(d.Decision)
		}
		res.Skips[reason]++
		return "", "", false
	case policy.DecisionDispatch:
		outcome := d.Outcome
		if outcome == "" {
			outcome = "dispatched"
		}
		addDispatchOutcome(res.Dispatches, kind, outcome)
		return "", "", false
	case policy.DecisionDryRun:
		outcome := d.Outcome
		if outcome == "" {
			outcome = string(policy.DecisionDryRun)
		}
		addDispatchOutcome(res.Dispatches, kind, outcome)
		return "", "", false
	case policy.DecisionError:
		addDispatchOutcome(res.Dispatches, kind, string(policy.DecisionError))
		detail := strings.TrimSpace(d.Detail)
		msg := fmt.Sprintf("%s %s", d.PR, kind)
		if detail != "" {
			msg = fmt.Sprintf("%s %s: %s", d.PR, kind, detail)
		}
		return msg, detail, true
	default:
		return "", "", false
	}
}

func recordTeamRequestDecision(res *RoundResult, d dispatch.TeamRequestDecision) (string, string, bool) {
	kind := d.Kind
	if kind == "" {
		kind = dispatch.KindTeamRequest
	}
	switch d.Decision {
	case dispatch.TeamRequestDecisionSkip:
		reason := d.Reason
		if reason == "" {
			reason = dispatch.TeamRequestDecisionSkip
		}
		res.Skips[reason]++
		return "", "", false
	case dispatch.TeamRequestDecisionDispatch:
		outcome := d.Outcome
		if outcome == "" {
			outcome = "dispatched"
		}
		addDispatchOutcome(res.Dispatches, kind, outcome)
		return "", "", false
	case dispatch.TeamRequestDecisionDryRun:
		outcome := d.Outcome
		if outcome == "" {
			outcome = dispatch.TeamRequestDecisionDryRun
		}
		addDispatchOutcome(res.Dispatches, kind, outcome)
		return "", "", false
	case dispatch.TeamRequestDecisionError:
		outcome := dispatch.TeamRequestDecisionError
		if d.Outcome != "" && d.Outcome != "failed" {
			outcome = d.Outcome
		}
		addDispatchOutcome(res.Dispatches, kind, outcome)
		detail := strings.TrimSpace(d.Detail)
		msg := fmt.Sprintf("%s %s", d.PR, kind)
		if d.Reason == dispatch.ActionRefusedTypedOnly || d.Reason == dispatch.ActionNoSkillStart {
			msg = fmt.Sprintf("%s %s (%s)", d.PR, kind, d.Reason)
		}
		if detail != "" {
			msg = fmt.Sprintf("%s: %s", msg, detail)
		}
		return msg, detail, true
	default:
		return "", "", false
	}
}

func addDispatchOutcome(dst map[string]map[string]int, kind, outcome string) {
	byOutcome, ok := dst[kind]
	if !ok {
		byOutcome = make(map[string]int)
		dst[kind] = byOutcome
	}
	byOutcome[outcome]++
}

func isSkipDispatchAction(action string) bool {
	return strings.HasPrefix(action, "skipped_") ||
		action == dispatch.ActionDispatchedUnresolved ||
		action == dispatch.ActionQueued ||
		action == dispatch.ActionBadRequest
}

func isErrorDispatchAction(action string) bool {
	return action == dispatch.ActionFailed ||
		action == dispatch.ActionOpenTabFailed ||
		action == dispatch.ActionBadRequest
}

func formatDispatchItemError(it dispatch.Item) string {
	var target string
	switch {
	case it.Repo != "" && it.Number > 0:
		target = fmt.Sprintf("%s#%d", it.Repo, it.Number)
	case it.InboxFile != "":
		target = it.InboxFile
	}
	detail := strings.TrimSpace(it.Detail)
	switch {
	case target != "" && detail != "":
		return fmt.Sprintf("%s (%s): %s", target, it.Action, detail)
	case target != "":
		return fmt.Sprintf("%s (%s)", target, it.Action)
	case detail != "":
		return fmt.Sprintf("%s: %s", it.Action, detail)
	default:
		return it.Action
	}
}

func mergeRoundErrors(roundErr string, itemErrs, itemDetails []string) []string {
	out := []string{}
	if roundErr != "" {
		out = append(out, roundErr)
	}
	for i, msg := range itemErrs {
		detail := itemDetails[i]
		if roundErr != "" && (msg == roundErr || (detail != "" && strings.Contains(roundErr, detail))) {
			continue
		}
		out = append(out, msg)
	}
	return out
}

func runRoundHook(ctx context.Context, cfg config.Config, res RoundResult, opts Options) {
	if len(cfg.LoopRoundHook) == 0 {
		return
	}
	payload, err := json.Marshal(res)
	if err != nil {
		msg := fmt.Sprintf("marshal round result: %v", err)
		logRoundHookFailure(ctx, opts, cfg.LoopRoundHook[0], res.Round, 0, msg)
		return
	}
	payload = append(payload, '\n')

	timeout := cfg.LoopRoundHookTimeout
	if timeout <= 0 {
		timeout = defaultRoundHookTimeout
	}
	exec := opts.Exec
	if exec == nil {
		exec = executor.NewBasicExecutor()
	}

	// Run hook for a completed round even if shutdown signal arrived mid-round;
	// LoopRoundHookTimeout bounds its runtime.
	execRes, err := exec.Execute(context.WithoutCancel(ctx), executor.ToolConfig{
		Command: cfg.LoopRoundHook[0],
		Args:    cfg.LoopRoundHook[1:],
		Stdin:   bytes.NewReader(payload),
		Timeout: timeout,
	})
	if err != nil || execRes == nil || execRes.TimedOut || execRes.Error != "" {
		errMsg := formatExecError(err, execRes, timeout)
		logRoundHookFailure(ctx, opts, cfg.LoopRoundHook[0], res.Round, 0, errMsg)
		return
	}
	if execRes.ExitCode != 0 {
		detail := strings.TrimSpace(execRes.Stderr)
		if detail == "" {
			detail = strings.TrimSpace(execRes.Output)
		}
		msg := fmt.Sprintf("exit %d", execRes.ExitCode)
		if detail != "" {
			msg = fmt.Sprintf("exit %d (%s)", execRes.ExitCode, detail)
		}
		logRoundHookFailure(ctx, opts, cfg.LoopRoundHook[0], res.Round, execRes.ExitCode, msg)
	}
}

func logRoundHookFailure(ctx context.Context, opts Options, cmd string, round, exitCode int, errMsg string) {
	attrs := []any{"cmd", cmd, "round", round, "error", errMsg}
	if exitCode != 0 {
		attrs = append(attrs, "exit_code", exitCode)
	}
	runlog.FromContext(ctx).Warn("loop_round_hook_error", attrs...)
	if opts.Stderr != nil {
		_, _ = fmt.Fprintf(opts.Stderr, "prsync: loop round %d hook (%s): %s\n", round, cmd, errMsg)
	}
}

func parseRoundLogTemplate(cfg config.Config) (*template.Template, error) {
	if strings.TrimSpace(cfg.LoopRoundLog) == "" {
		return nil, nil
	}
	format := cfg.LoopRoundFormat
	if format == "" {
		format = config.DefaultLoopRoundFormat
	}
	tmpl, err := template.New("loop_round_format").Parse(format)
	if err != nil {
		return nil, fmt.Errorf("parse loop_round_format: %w", err)
	}
	return tmpl, nil
}

func writeRoundLog(ctx context.Context, logPath string, tmpl *template.Template, res RoundResult, opts Options) {
	if strings.TrimSpace(logPath) == "" || tmpl == nil {
		return
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, res); err != nil {
		logRoundLogError(ctx, opts, logPath, res.Round, fmt.Errorf("render template: %w", err))
		return
	}
	line := strings.TrimRight(buf.String(), "\r\n")
	line = strings.ReplaceAll(line, "\r\n", " ")
	line = strings.ReplaceAll(line, "\n", " ")
	line = strings.ReplaceAll(line, "\r", " ")

	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		logRoundLogError(ctx, opts, logPath, res.Round, fmt.Errorf("create dir: %w", err))
		return
	}
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // operator-configured round log file
	if err != nil {
		logRoundLogError(ctx, opts, logPath, res.Round, fmt.Errorf("open: %w", err))
		return
	}
	_, writeErr := fmt.Fprintf(f, "%s\n", line)
	closeErr := f.Close()
	if writeErr != nil {
		logRoundLogError(ctx, opts, logPath, res.Round, fmt.Errorf("write: %w", writeErr))
		return
	}
	if closeErr != nil {
		logRoundLogError(ctx, opts, logPath, res.Round, fmt.Errorf("close: %w", closeErr))
	}
}

func logRoundLogError(ctx context.Context, opts Options, logPath string, round int, err error) {
	runlog.FromContext(ctx).Warn("loop_round_log_error", "path", logPath, "round", round, "error", err.Error())
	if opts.Stderr != nil {
		_, _ = fmt.Fprintf(opts.Stderr, "prsync: loop round %d log (%s): %v\n", round, logPath, err)
	}
}
