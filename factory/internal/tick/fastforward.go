package tick

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/factory/internal/agentbus"
	"github.com/chorong-sh/chorong/factory/internal/config"
)

// fastForwardTarget attempts a best-effort fast-forward of the target's local
// main checkout to origin/<base>. Remote lanes are skipped.
func (e *Engine) fastForwardTarget(ctx context.Context, target settleTarget, lane config.Lane, timer *settleTimer) error {
	if lane.Remote() {
		return nil
	}
	cwd := target.cfg.Cwd
	if lane.Checkout != "" {
		cwd = lane.Checkout
	}
	return e.fastForwardCheckout(ctx, cwd, target.cfg.Base, timer)
}

// fastForwardCheckout best-effort fast-forwards dir to origin/<base> when dir
// is clean, currently on base, and holds no active agentbus checkout lease.
// Any non-timeout failure or precondition mismatch is logged at debug level
// and ignored. A per-step timeout warns naming fast-forward so best-effort
// cleanup does not hang or block self-settle tab closing; an overall parent
// context timeout returns an error naming fast-forward.
func (e *Engine) fastForwardCheckout(ctx context.Context, dir, base string, timer *settleTimer) error {
	if e.GitFastForward == nil || dir == "" || base == "" {
		return nil
	}
	if e.Git == nil || e.GitBranch == nil {
		slog.Debug("skip fast-forward: git status or branch checker unavailable", "dir", dir)
		return nil
	}
	limit := e.stepTimeout(settleFastForwardTimeout)
	stepCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	started := time.Now()
	timedOut, err := e.doFastForwardCheckout(stepCtx, dir, base)
	timer.record(stepFastForward, time.Since(started))
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		if err == nil {
			err = ctx.Err()
		}
		return wrapStepTimeout(ctx, stepCtx, stepFastForward, limit, err)
	}
	if timedOut || isStepTimeout(ctx, stepCtx, err) {
		msg := fmt.Sprintf("warning: settle timed out waiting for %s after %s", stepFastForward, limit)
		slog.Warn("fast-forward checkout timed out", "dir", dir, "base", base, "timeout", limit, "err", err)
		if werr := e.writeLine(msg); werr != nil {
			slog.Warn("write fast-forward warning failed", "err", werr)
		}
	}
	return nil
}

func (e *Engine) doFastForwardCheckout(ctx context.Context, dir, base string) (bool, error) {
	ok, timedOut, err := e.checkoutLeaseAllowsFastForward(ctx, dir)
	if timedOut {
		return true, err
	}
	if !ok {
		return false, nil
	}
	status, err := e.Git(ctx, dir)
	if err != nil {
		if isStepTimeout(ctx, ctx, err) {
			return true, err
		}
		slog.Debug("skip fast-forward: git status failed", "dir", dir, "err", err)
		return false, nil
	}
	if strings.TrimSpace(status) != "" {
		slog.Debug("skip fast-forward: checkout is dirty", "dir", dir)
		return false, nil
	}
	branch, err := e.GitBranch(ctx, dir)
	if err != nil {
		if isStepTimeout(ctx, ctx, err) {
			return true, err
		}
		slog.Debug("skip fast-forward: git branch failed", "dir", dir, "err", err)
		return false, nil
	}
	if branch != base {
		slog.Debug("skip fast-forward: checkout not on base branch", "dir", dir, "branch", branch, "base", base)
		return false, nil
	}
	if err := e.GitFastForward(ctx, dir, base); err != nil {
		if isStepTimeout(ctx, ctx, err) {
			return true, err
		}
		slog.Debug("fast-forward checkout failed", "dir", dir, "base", base, "err", err)
	}
	return false, nil
}

func (e *Engine) checkoutLeaseAllowsFastForward(ctx context.Context, dir string) (bool, bool, error) {
	gateMode := ""
	if e.Config != nil {
		gateMode = e.Config.Lease.Gate
	}
	if gateMode == config.LeaseGateOff {
		return true, false, nil
	}
	leaseRequired := gateMode == config.LeaseGateRequired || gateMode == config.LeaseGateQueueRequired
	if e.Lease == nil {
		if leaseRequired {
			slog.Debug("skip fast-forward: lease reader unavailable", "dir", dir)
			return false, false, nil
		}
		return true, false, nil
	}
	reading, err := e.Lease(ctx, dir)
	if err != nil {
		if isStepTimeout(ctx, ctx, err) {
			return false, true, err
		}
		if errors.Is(err, agentbus.ErrMissing) && !leaseRequired {
			return true, false, nil
		}
		slog.Debug("skip fast-forward: lease check failed", "dir", dir, "err", err)
		return false, false, nil
	}
	if reading.Guarded && reading.Status.State != agentbus.StateFree {
		slog.Debug("skip fast-forward: checkout lease active", "dir", dir, "state", reading.Status.State)
		return false, false, nil
	}
	return true, false, nil
}
