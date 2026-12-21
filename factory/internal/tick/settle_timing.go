package tick

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	executor "github.com/jaeyeom/go-cmdexec"
)

const (
	stepSync            = "sync"
	stepMirrorLookup    = "mirror lookup"
	stepPRCheck         = "pr/merge check"
	stepFinish          = "finish"
	stepTabSnapshot     = "tab snapshot"
	stepTabWait         = "tab wait"
	stepTabClose        = "tab close"
	stepWorktreeCleanup = "worktree cleanup"
	stepFastForward     = "fast-forward"
)

type settleTimer struct {
	out   io.Writer
	start time.Time
}

func newSettleTimer(out io.Writer) *settleTimer {
	return &settleTimer{out: out, start: time.Now()}
}

func (t *settleTimer) record(step string, d time.Duration) {
	if t == nil {
		return
	}
	slog.Debug("settle step", "step", step, "elapsed", d)
	if t.out != nil {
		_, _ = fmt.Fprintf(t.out, "timing: %s %s\n", step, formatTiming(d))
	}
}

func (t *settleTimer) finish() {
	if t == nil {
		return
	}
	d := time.Since(t.start)
	slog.Debug("settle total", "elapsed", d)
	if t.out != nil {
		_, _ = fmt.Fprintf(t.out, "timing: total %s\n", formatTiming(d))
	}
}

func formatTiming(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	if d >= time.Millisecond {
		return d.Round(time.Millisecond).String()
	}
	return d.Round(time.Microsecond).String()
}

func (e *Engine) effectiveSettleTimeout() (time.Duration, error) {
	if e.SettleTimeout < 0 {
		return 0, fmt.Errorf("settle: expected timeout > 0, found %s", e.SettleTimeout)
	}
	if e.SettleTimeout == 0 {
		return DefaultSettleTimeout, nil
	}
	return e.SettleTimeout, nil
}

func (e *Engine) stepTimeout(defaultLimit time.Duration) time.Duration {
	if e.SettleStepTimeout > 0 {
		return e.SettleStepTimeout
	}
	return defaultLimit
}

func (e *Engine) runStep(ctx context.Context, timer *settleTimer, step string, defaultLimit time.Duration, fn func(context.Context) error) error {
	limit := e.stepTimeout(defaultLimit)
	stepCtx := ctx
	var cancel context.CancelFunc
	if limit > 0 {
		stepCtx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	started := time.Now()
	err := fn(stepCtx)
	timer.record(step, time.Since(started))
	return wrapStepTimeout(ctx, stepCtx, step, limit, err)
}

func measureStep(timer *settleTimer, step string, fn func() error) error {
	started := time.Now()
	err := fn()
	timer.record(step, time.Since(started))
	return err
}

func wrapStepTimeout(parentCtx, stepCtx context.Context, step string, limit time.Duration, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(parentCtx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("settle timed out during %s: %w", step, ensureDeadlineErr(err, parentCtx.Err()))
	}
	if errors.Is(stepCtx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("settle timed out waiting for %s after %s: %w", step, limit, ensureDeadlineErr(err, stepCtx.Err()))
	}
	var te *executor.TimeoutError
	if errors.As(err, &te) {
		return fmt.Errorf("settle timed out waiting for %s: %w", step, err)
	}
	return err
}

func ensureDeadlineErr(err, deadlineErr error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return errors.Join(err, deadlineErr)
}

func isStepTimeout(parentCtx, stepCtx context.Context, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(parentCtx.Err(), context.DeadlineExceeded) || errors.Is(stepCtx.Err(), context.DeadlineExceeded) {
		return true
	}
	var te *executor.TimeoutError
	return errors.As(err, &te)
}
