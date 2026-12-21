package tick

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/chorong-sh/chorong/factory/internal/agentbus"
	"github.com/chorong-sh/chorong/factory/internal/config"
)

// fastForwardTarget attempts a best-effort fast-forward of the target's local
// main checkout to origin/<base>. Remote lanes are skipped.
func (e *Engine) fastForwardTarget(ctx context.Context, target settleTarget, lane config.Lane) {
	if lane.Remote() {
		return
	}
	cwd := target.cfg.Cwd
	if lane.Checkout != "" {
		cwd = lane.Checkout
	}
	e.fastForwardCheckout(ctx, cwd, target.cfg.Base)
}

// fastForwardCheckout best-effort fast-forwards dir to origin/<base> when dir
// is clean, currently on base, and holds no active agentbus checkout lease.
// Any failure or precondition mismatch is logged at debug level and ignored.
func (e *Engine) fastForwardCheckout(ctx context.Context, dir, base string) {
	if e.GitFastForward == nil || dir == "" || base == "" {
		return
	}
	if e.Git == nil || e.GitBranch == nil {
		slog.Debug("skip fast-forward: git status or branch checker unavailable", "dir", dir)
		return
	}
	if !e.checkoutLeaseAllowsFastForward(ctx, dir) {
		return
	}
	status, err := e.Git(ctx, dir)
	if err != nil {
		slog.Debug("skip fast-forward: git status failed", "dir", dir, "err", err)
		return
	}
	if strings.TrimSpace(status) != "" {
		slog.Debug("skip fast-forward: checkout is dirty", "dir", dir)
		return
	}
	branch, err := e.GitBranch(ctx, dir)
	if err != nil {
		slog.Debug("skip fast-forward: git branch failed", "dir", dir, "err", err)
		return
	}
	if branch != base {
		slog.Debug("skip fast-forward: checkout not on base branch", "dir", dir, "branch", branch, "base", base)
		return
	}
	if err := e.GitFastForward(ctx, dir, base); err != nil {
		slog.Debug("fast-forward checkout failed", "dir", dir, "base", base, "err", err)
	}
}

func (e *Engine) checkoutLeaseAllowsFastForward(ctx context.Context, dir string) bool {
	gateMode := ""
	if e.Config != nil {
		gateMode = e.Config.Lease.Gate
	}
	if gateMode == config.LeaseGateOff {
		return true
	}
	leaseRequired := gateMode == config.LeaseGateRequired || gateMode == config.LeaseGateQueueRequired
	if e.Lease == nil {
		if leaseRequired {
			slog.Debug("skip fast-forward: lease reader unavailable", "dir", dir)
			return false
		}
		return true
	}
	reading, err := e.Lease(ctx, dir)
	if err != nil {
		if errors.Is(err, agentbus.ErrMissing) && !leaseRequired {
			return true
		}
		slog.Debug("skip fast-forward: lease check failed", "dir", dir, "err", err)
		return false
	}
	if reading.Guarded && reading.Status.State != agentbus.StateFree {
		slog.Debug("skip fast-forward: checkout lease active", "dir", dir, "state", reading.Status.State)
		return false
	}
	return true
}
