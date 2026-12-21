package tick

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/factory/internal/config"
	"github.com/chorong-sh/chorong/factory/internal/gh"
	"github.com/chorong-sh/chorong/factory/internal/herdr"
	"github.com/chorong-sh/chorong/factory/internal/prlog"
	"github.com/chorong-sh/chorong/factory/internal/ready"
	"github.com/chorong-sh/chorong/factory/internal/source"
	"github.com/chorong-sh/chorong/factory/internal/start"
	"github.com/chorong-sh/chorong/factory/internal/store"
	"github.com/chorong-sh/chorong/factory/internal/syncer"
	"github.com/chorong-sh/chorong/factory/internal/verify"
)

// Settle syncs, finishes merged work, and stops. It does not start an agent.
// An empty ids list uses the same merged-pull-request window as tick and every
// active claim. Ids search merged pull requests by the item key in the title,
// with no merged-after date. An id with no merged pull request is an error
// unless the item is already done and has no open pull request, or the item
// has left the mirror while still having an active claim, in which case its
// active claims are released without tracker writes.
func (e *Engine) Settle(ctx context.Context, ids []string) error {
	if err := e.validate(ctx); err != nil {
		return err
	}
	overall, err := e.effectiveSettleTimeout()
	if err != nil {
		return err
	}
	at := e.Now()
	if at.IsZero() {
		return errors.New("settle: expected a clock time, found zero")
	}
	settleCtx, cancel := context.WithTimeout(ctx, overall)
	defer cancel()
	timer := newSettleTimer(e.TimingOut)
	defer timer.finish()
	if err := e.runStep(settleCtx, timer, stepSync, settleSyncTimeout, func(stepCtx context.Context) error {
		return e.sync(stepCtx, at)
	}); err != nil {
		return err
	}
	_, err = e.settleWithTimer(settleCtx, at, ids, timer)
	return err
}

type settleTarget struct {
	it     source.Item
	cfg    config.Source
	claims []store.Claim
}

type tabSnap struct {
	tabs       []herdr.Tab
	workspaces []herdr.Workspace
	panes      []herdr.Pane
	panesReady bool
}

// machineSnaps holds one tab snapshot per herdr machine, keyed by machine
// name. The empty key is the local server. A remote one is listed on first use.
type machineSnaps map[string]tabSnap

func (e *Engine) settle(ctx context.Context, now time.Time, ids []string) (map[string]struct{}, error) {
	return e.settleWithTimer(ctx, now, ids, nil)
}

func (e *Engine) settleWithTimer(ctx context.Context, now time.Time, ids []string, timer *settleTimer) (map[string]struct{}, error) {
	if err := distinctIDs(ids); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		prs, err := e.settlePRs(ctx, now, timer)
		if err != nil {
			return nil, err
		}
		return e.settleActive(ctx, prs, timer)
	}
	return e.settleIDs(ctx, now, ids, timer)
}

func distinctIDs(ids []string) error {
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id == "" {
			return errors.New("settle: expected a non-empty id, found empty")
		}
		if _, ok := seen[id]; ok {
			return fmt.Errorf("settle: expected distinct ids, found %s repeated", id)
		}
		seen[id] = struct{}{}
	}
	return nil
}

func (e *Engine) settlePRs(ctx context.Context, now time.Time, timer *settleTimer) ([]gh.PR, error) {
	since, err := e.mergeSince(ctx, now)
	if err != nil {
		return nil, err
	}
	var prs []gh.PR
	if err := e.runStep(ctx, timer, stepPRCheck, settlePRCheckTimeout, func(stepCtx context.Context) error {
		var perr error
		prs, perr = e.Pulls.MergedByMeSince(stepCtx, since)
		if perr != nil {
			return fmt.Errorf("tick: merged pull requests: %w", perr)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	// Record before settling: settled claims are no longer active.
	if err := e.observe(ctx, now, prs); err != nil {
		return nil, err
	}
	return prs, nil
}

func (e *Engine) settleActive(ctx context.Context, prs []gh.PR, timer *settleTimer) (map[string]struct{}, error) {
	if err := e.settlePendingCleanups(ctx, timer); err != nil {
		return nil, err
	}
	var claims []store.Claim
	if err := measureStep(timer, stepMirrorLookup, func() error {
		var err error
		claims, err = e.Store.ActiveClaims(ctx)
		return err
	}); err != nil {
		return nil, err //nolint:wrapcheck // propagate context cancellation
	}
	order := make([]string, 0, len(claims))
	grouped := map[string]*settleTarget{}
	var release []store.Claim
	var releaseMissing []store.Claim
	var openPRs []gh.PR
	openLoaded := false
	loadOpen := func() ([]gh.PR, error) {
		if !openLoaded {
			if err := e.runStep(ctx, timer, stepPRCheck, settlePRCheckTimeout, func(stepCtx context.Context) error {
				var err error
				openPRs, err = e.Pulls.OpenByMe(stepCtx)
				if err != nil {
					return fmt.Errorf("tick: open pull requests: %w", err)
				}
				return nil
			}); err != nil {
				return nil, err
			}
			openLoaded = true
		}
		return openPRs, nil
	}
	for _, claim := range claims {
		if e.Only != "" && claim.Source != e.Only {
			slog.Debug("skipping active claim for unscoped source", "source", claim.Source, "id", claim.ID)
			continue
		}
		matched, cfg, it, err := e.claimSettled(ctx, claim, prs, timer)
		if errors.Is(err, config.ErrSourceNotFound) {
			slog.Debug("skipping active claim for unconfigured source", "source", claim.Source, "id", claim.ID)
			continue
		}
		if errors.Is(err, source.ErrNotFound) {
			releaseMissing = append(releaseMissing, claim)
			continue
		}
		if err != nil {
			return nil, err
		}
		if !matched {
			if it.Done {
				if claim.OutputMode != config.OutputModeMerge {
					open, err := loadOpen()
					if err != nil {
						return nil, err
					}
					hasOpen, err := hasOpenPR(open, it, cfg, []store.Claim{claim})
					if err != nil {
						return nil, err
					}
					if hasOpen {
						continue
					}
				}
				release = append(release, claim)
			}
			continue
		}
		key := closedKey(claim.Source, claim.ID)
		target, ok := grouped[key]
		if !ok {
			target = &settleTarget{it: it, cfg: cfg}
			grouped[key] = target
			order = append(order, key)
		}
		target.claims = append(target.claims, claim)
	}
	if err := e.releaseDoneClaims(ctx, release, "", timer); err != nil {
		return nil, err
	}
	if err := e.releaseDoneClaims(ctx, releaseMissing, "item not in mirror", timer); err != nil {
		return nil, err
	}
	return e.finishTargets(ctx, targetsInOrder(grouped, order), timer)
}

// releaseDoneClaims marks active claims released when the item is already done
// (or no longer in the local mirror) and no merged pull request matched. It
// does not call Source.Release, so the tracker item stays unchanged. When
// reason is non-empty, each line is printed as "released <id>: <reason>".
func (e *Engine) releaseDoneClaims(ctx context.Context, claims []store.Claim, reason string, timer *settleTimer) error {
	for _, claim := range claims {
		if err := e.setClaim(ctx, claim, store.Released); err != nil {
			return err
		}
		line := "released " + claim.ID
		if reason != "" {
			line += ": " + reason
		}
		if err := e.writeLine(line); err != nil {
			return err
		}
		cfg, err := e.configFor(claim.Source)
		if err != nil {
			return err
		}
		lane, err := e.claimLane(claim.Lane)
		if err != nil {
			return err
		}
		if !lane.Remote() {
			cwd := cfg.Cwd
			if lane.Checkout != "" {
				cwd = lane.Checkout
			}
			if claim.Worktree != "" {
				if err := e.cleanupOneWorktree(ctx, claim.ID, cwd, claim.Worktree, timer); err != nil {
					return err
				}
			}
			if err := e.fastForwardCheckout(ctx, cwd, cfg.Base, timer); err != nil {
				return err
			}
		}
	}
	return nil
}

func hasOpenPR(open []gh.PR, it source.Item, cfg config.Source, claims []store.Claim) (bool, error) {
	byItem, err := prsForItem(open, it, cfg.PRTitlePattern)
	if err != nil {
		return false, err
	}
	if len(byItem) > 0 {
		return true, nil
	}
	if len(claims) == 0 {
		matched, err := gh.Matches(open, it.ID, nil, cfg.PRTitlePattern)
		if err != nil {
			return false, err //nolint:wrapcheck // internal factory error already carries context
		}
		return len(matched) > 0, nil
	}
	for _, claim := range claims {
		matched, err := gh.Matches(open, claim.ID, claim.PRs, cfg.PRTitlePattern)
		if err != nil {
			return false, err //nolint:wrapcheck // internal factory error already carries context
		}
		if len(matched) > 0 {
			return true, nil
		}
	}
	return false, nil
}

func (e *Engine) claimSettled(ctx context.Context, claim store.Claim, prs []gh.PR, timer *settleTimer) (bool, config.Source, source.Item, error) {
	if claim.OutputMode != config.OutputModeMerge {
		return e.matched(ctx, claim, prs)
	}
	cfg, err := e.configFor(claim.Source)
	if err != nil {
		return false, config.Source{}, source.Item{}, err
	}
	it, err := e.Store.Item(ctx, claim.Source, claim.ID)
	if err != nil {
		return false, config.Source{}, source.Item{}, err //nolint:wrapcheck // propagate context cancellation
	}
	var reason string
	if err := e.runStep(ctx, timer, stepPRCheck, settlePRCheckTimeout, func(stepCtx context.Context) error {
		var merr error
		_, reason, merr = e.mergeLanded(stepCtx, claim, cfg, it)
		return merr
	}); err != nil {
		return false, cfg, it, err
	}
	return reason == "", cfg, it, nil
}

func (e *Engine) mergeLanded(ctx context.Context, claim store.Claim, cfg config.Source, it source.Item) (verify.LandedCommit, string, error) {
	lane, err := e.claimLane(claim.Lane)
	if err != nil {
		return verify.LandedCommit{}, "", err
	}
	srcCfg := cfg
	if lane.Name != "" {
		srcCfg = config.LaneSource(cfg, lane)
	}
	dir := srcCfg.Cwd
	if claim.State.Active() && claim.Worktree != "" {
		dir = claim.Worktree
	}
	checker, err := e.mergeCheckerFor(lane)
	if err != nil {
		return verify.LandedCommit{}, "", err
	}
	return checker(ctx, dir, srcCfg.Base, it.ID, srcCfg.PRTitlePattern)
}

func (e *Engine) mergeCheckerFor(lane config.Lane) (MergeChecker, error) {
	if !lane.Remote() {
		if e.GitMerge == nil {
			return nil, errors.New("settle: expected a git merge checker, found nil")
		}
		return e.GitMerge, nil
	}
	if e.RemoteGitMerge == nil {
		return nil, fmt.Errorf("settle: lane %s: expected a remote git merge checker, found nil", lane.Name)
	}
	return e.RemoteGitMerge(lane)
}

func (e *Engine) settleIDs(ctx context.Context, now time.Time, ids []string, timer *settleTimer) (map[string]struct{}, error) {
	var (
		claims        []store.Claim
		pendingClaims []store.Claim
	)
	if err := measureStep(timer, stepMirrorLookup, func() error {
		var err error
		claims, err = e.Store.ActiveClaims(ctx)
		if err != nil {
			return err
		}
		pendingClaims, err = e.Store.PendingCleanupClaims(ctx)
		return err
	}); err != nil {
		return nil, err //nolint:wrapcheck // propagate context cancellation
	}
	targets := make([]settleTarget, 0, len(ids))
	var release []store.Claim
	var releaseMissing []store.Claim
	var pendingToRetry []store.Claim
	var openPRs []gh.PR
	openLoaded := false
	loadOpen := func(id string) ([]gh.PR, error) {
		if !openLoaded {
			if err := e.runStep(ctx, timer, stepPRCheck, settlePRCheckTimeout, func(stepCtx context.Context) error {
				var err error
				openPRs, err = e.Pulls.OpenByMe(stepCtx)
				if err != nil {
					return fmt.Errorf("settle %s: open pull requests: %w", id, err)
				}
				return nil
			}); err != nil {
				return nil, err
			}
			openLoaded = true
		}
		return openPRs, nil
	}
	for _, id := range ids {
		var (
			it        source.Item
			foundItem bool
		)
		if err := measureStep(timer, stepMirrorLookup, func() error {
			var err error
			it, foundItem, err = e.findOneItem(ctx, id)
			return err
		}); err != nil {
			return nil, err
		}
		if !foundItem {
			matchedActive, err := e.claimsForID(claims, id)
			if err != nil {
				return nil, err
			}
			matchedPending, err := e.claimsForID(pendingClaims, id)
			if err != nil {
				return nil, err
			}
			if len(matchedActive) == 0 && len(matchedPending) == 0 {
				return nil, fmt.Errorf("settle %s: expected one item, found none", id)
			}
			releaseMissing = append(releaseMissing, matchedActive...)
			pendingToRetry = append(pendingToRetry, matchedPending...)
			continue
		}
		cfg, err := e.configFor(it.Source)
		if err != nil {
			return nil, err
		}
		var itemClaims []store.Claim
		for _, claim := range claims {
			if claim.Source == it.Source && claim.ID == it.ID {
				itemClaims = append(itemClaims, claim)
			}
		}
		if len(itemClaims) == 0 {
			var itemPending []store.Claim
			for _, claim := range pendingClaims {
				if claim.Source == it.Source && claim.ID == it.ID {
					itemPending = append(itemPending, claim)
				}
			}
			if len(itemPending) > 0 {
				pendingToRetry = append(pendingToRetry, itemPending...)
				continue
			}
		}
		var firstClaim store.Claim
		if len(itemClaims) > 0 {
			firstClaim = itemClaims[0]
		}
		if verify.EffectiveOutputMode(len(itemClaims) > 0, firstClaim, cfg) == config.OutputModeMerge {
			var reason string
			if err := e.runStep(ctx, timer, stepPRCheck, settlePRCheckTimeout, func(stepCtx context.Context) error {
				var merr error
				_, reason, merr = e.mergeLanded(stepCtx, firstClaim, cfg, it)
				if merr != nil {
					return fmt.Errorf("settle %s: %w", id, merr)
				}
				return nil
			}); err != nil {
				return nil, err
			}
			if reason != "" {
				return nil, fmt.Errorf("settle %s: %s", id, reason)
			}
		} else {
			var found []gh.PR
			if err := e.runStep(ctx, timer, stepPRCheck, settlePRCheckTimeout, func(stepCtx context.Context) error {
				var perr error
				found, perr = e.mergedByTitle(stepCtx, it, cfg.PRTitlePattern)
				return perr
			}); err != nil {
				return nil, err
			}
			if len(found) == 0 {
				if !it.Done {
					return nil, fmt.Errorf("settle %s: expected a merged pull request, found none", id)
				}
				open, err := loadOpen(id)
				if err != nil {
					return nil, err
				}
				hasOpen, err := hasOpenPR(open, it, cfg, itemClaims)
				if err != nil {
					return nil, fmt.Errorf("settle %s: %w", id, err)
				}
				if hasOpen {
					return nil, fmt.Errorf("settle %s: expected a merged pull request, found none", id)
				}
				release = append(release, itemClaims...)
				continue
			}
			if err := prlog.Record(ctx, e.Store, now, it, found); err != nil {
				return nil, fmt.Errorf("settle %s: %w", id, err)
			}
		}
		targets = append(targets, settleTarget{it: it, cfg: cfg, claims: itemClaims})
	}
	if err := e.releaseDoneClaims(ctx, release, "Done without a PR", timer); err != nil {
		return nil, err
	}
	if err := e.releaseDoneClaims(ctx, releaseMissing, "item not in mirror", timer); err != nil {
		return nil, err
	}
	closed, err := e.finishTargets(ctx, targets, timer)
	if err != nil {
		return nil, err
	}
	if err := e.retryPendingCleanups(ctx, pendingToRetry, timer); err != nil {
		return nil, err
	}
	return closed, nil
}

func (e *Engine) mergedByTitle(ctx context.Context, it source.Item, pattern string) ([]gh.PR, error) {
	prs, err := e.Pulls.MergedByTitle(ctx, it.ID)
	if err != nil {
		return nil, fmt.Errorf("settle %s: merged pull requests: %w", it.ID, err)
	}
	return prsForItem(prs, it, pattern)
}

func targetsInOrder(grouped map[string]*settleTarget, order []string) []settleTarget {
	out := make([]settleTarget, 0, len(order))
	for _, key := range order {
		out = append(out, *grouped[key])
	}
	return out
}

func (e *Engine) finishTargets(ctx context.Context, targets []settleTarget, timer *settleTimer) (map[string]struct{}, error) {
	closed := map[string]struct{}{}
	if len(targets) == 0 {
		return closed, nil
	}
	snaps := machineSnaps{}
	// Closed claims are not start candidates in this tick. Finish updates the
	// source, not the mirror, so the item would still look ready.
	doneNow := map[string]struct{}{}
	for _, target := range targets {
		if err := e.settleOne(ctx, target, snaps, doneNow, timer); err != nil {
			return nil, err
		}
		closed[closedKey(target.it.Source, target.it.ID)] = struct{}{}
	}
	return closed, nil
}

func (e *Engine) settleOne(ctx context.Context, target settleTarget, snaps machineSnaps, doneNow map[string]struct{}, timer *settleTimer) error {
	newly, err := e.finishIfOpen(ctx, target.it, target.cfg, timer)
	if err != nil {
		return err
	}
	for _, claim := range target.claims {
		if err := e.setClaim(ctx, claim, store.Done); err != nil {
			return err
		}
	}
	lane, err := e.settleLane(target.claims)
	if err != nil {
		return err
	}
	if lane.Name != "" {
		if err := e.recordSettle(ctx, target.it.ID, lane.Name); err != nil {
			return err
		}
	}
	if newly {
		doneNow[target.it.ID] = struct{}{}
		if err := e.printUnblocked(ctx, target.it, doneNow); err != nil {
			return err
		}
		e.refreshFinished(ctx, target.it)
	}
	if subagentOnly(target.claims) {
		if err := e.cleanupTargetWorktree(ctx, target, lane, timer); err != nil {
			e.saveCleanupPendingBestEffort(ctx, target.claims)
			return err
		}
		if err := e.fastForwardTarget(ctx, target, lane, timer); err != nil {
			return err
		}
	} else {
		deferred, err := e.settleTabAndWorktree(ctx, target, lane, snaps, timer)
		if err != nil {
			e.saveCleanupPendingBestEffort(ctx, target.claims)
			return err
		}
		if deferred {
			if err := e.markCleanupPending(ctx, target.claims, true); err != nil {
				return err
			}
		}
	}
	if at, err := e.clock(); err == nil {
		e.emitSettled(ctx, at, target, lane)
	}
	return nil
}

func (e *Engine) saveCleanupPendingBestEffort(ctx context.Context, claims []store.Claim) {
	if len(claims) == 0 {
		return
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleCleanupSaveTimeout)
	defer cancel()
	if err := e.markCleanupPending(saveCtx, claims, true); err != nil {
		slog.Warn("record deferred settle cleanup failed", "err", err)
	}
}

// refreshFinished rereads a newly finished item so the mirror shows it done
// before the next sync. An item that left the source query, such as one whose
// query excludes done work, loses its mirror row. It runs after
// printUnblocked, which reads the item's links from the mirror.
// A failure is logged like a failed Finish: the claim is already done, and
// the next sync repairs the row.
func (e *Engine) refreshFinished(ctx context.Context, it source.Item) {
	stepCtx, cancel := context.WithTimeout(ctx, e.stepTimeout(settleFinishTimeout))
	defer cancel()
	src, err := e.backend(it.Source)
	if err == nil {
		_, err = syncer.Refresh(stepCtx, e.Store, it.Source, src, it.ID)
	}
	if err != nil {
		slog.Warn("refresh after finish failed", "source", it.Source, "id", it.ID, "err", err)
	}
}

func (e *Engine) finishIfOpen(ctx context.Context, it source.Item, cfg config.Source, timer *settleTimer) (bool, error) {
	if !cfg.FinishOnMerge || it.Done {
		return false, nil
	}
	src, err := e.backend(it.Source)
	if err != nil {
		return false, err
	}
	limit := e.stepTimeout(settleFinishTimeout)
	stepCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	started := time.Now()
	err = src.Finish(stepCtx, it.ID)
	timer.record(stepFinish, time.Since(started))
	if err != nil {
		if isStepTimeout(ctx, stepCtx, err) {
			return false, wrapStepTimeout(ctx, stepCtx, stepFinish, limit, err)
		}
		slog.Warn("finish on merge failed", "source", it.Source, "id", it.ID, "err", err)
		return false, nil
	}
	return true, nil
}

func subagentOnly(claims []store.Claim) bool {
	if len(claims) == 0 {
		return false
	}
	for _, claim := range claims {
		if claim.Spawner != config.SpawnerSubagent {
			return false
		}
	}
	return true
}

func oneTabID(claims []store.Claim) (string, error) {
	var ids []string
	for _, claim := range claims {
		if claim.TabID == "" || slices.Contains(ids, claim.TabID) {
			continue
		}
		ids = append(ids, claim.TabID)
	}
	switch len(ids) {
	case 0:
		return "", nil
	case 1:
		return ids[0], nil
	default:
		return "", fmt.Errorf("settle %s/%s: expected one tab id, found %s", claims[0].Source, claims[0].ID, strings.Join(ids, ", "))
	}
}

func (e *Engine) cleanupTargetWorktree(ctx context.Context, target settleTarget, lane config.Lane, timer *settleTimer) error {
	if lane.Remote() {
		return nil
	}
	cwd := target.cfg.Cwd
	if lane.Checkout != "" {
		cwd = lane.Checkout
	}
	dirs := worktreeDirsForClaims(target.claims)
	for _, dir := range dirs {
		if err := e.cleanupOneWorktree(ctx, target.it.ID, cwd, dir, timer); err != nil {
			return err
		}
	}
	return nil
}

func worktreeDirsForClaims(claims []store.Claim) []string {
	var dirs []string
	for _, claim := range claims {
		if claim.Worktree != "" && !slices.Contains(dirs, claim.Worktree) {
			dirs = append(dirs, claim.Worktree)
		}
	}
	return dirs
}

func (e *Engine) cleanupOneWorktree(ctx context.Context, id, cwd, dir string, timer *settleTimer) error {
	if dir == "" || e.WorktreeRemove == nil {
		return nil
	}
	if e.Git == nil {
		msg := fmt.Sprintf("warning: left worktree %s on disk: git status unavailable", dir)
		slog.Warn("skip worktree removal: git status unavailable", "id", id, "dir", dir)
		if err := e.writeLine(msg); err != nil {
			slog.Warn("write worktree warning failed", "err", err)
		}
		return nil
	}
	limit := e.stepTimeout(settleWorktreeTimeout)
	stepCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	started := time.Now()
	defer func() {
		timer.record(stepWorktreeCleanup, time.Since(started))
	}()
	out, err := e.Git(stepCtx, dir)
	if err != nil {
		if isStepTimeout(ctx, stepCtx, err) {
			return wrapStepTimeout(ctx, stepCtx, stepWorktreeCleanup, limit, err)
		}
		msg := fmt.Sprintf("warning: left worktree %s on disk: %v", dir, err)
		slog.Warn("check worktree status before removal failed", "id", id, "dir", dir, "err", err)
		if werr := e.writeLine(msg); werr != nil {
			slog.Warn("write worktree warning failed", "err", werr)
		}
		return nil
	}
	if strings.TrimSpace(out) != "" {
		msg := fmt.Sprintf("warning: left dirty worktree %s on disk (uncommitted changes)", dir)
		slog.Warn("left dirty worktree on disk", "id", id, "dir", dir)
		if werr := e.writeLine(msg); werr != nil {
			slog.Warn("write worktree warning failed", "err", werr)
		}
		return nil
	}
	if err := e.WorktreeRemove(stepCtx, cwd, dir); err != nil {
		if isStepTimeout(ctx, stepCtx, err) {
			return wrapStepTimeout(ctx, stepCtx, stepWorktreeCleanup, limit, err)
		}
		msg := fmt.Sprintf("warning: remove worktree %s failed: %v", dir, err)
		slog.Warn("remove worktree after settle failed", "id", id, "dir", dir, "err", err)
		if werr := e.writeLine(msg); werr != nil {
			slog.Warn("write worktree warning failed", "err", werr)
		}
		return nil
	}
	if e.BranchDelete != nil {
		branch := start.WorktreeBranch(id)
		if err := e.BranchDelete(stepCtx, cwd, branch); err != nil {
			if isStepTimeout(ctx, stepCtx, err) {
				return wrapStepTimeout(ctx, stepCtx, stepWorktreeCleanup, limit, err)
			}
			msg := fmt.Sprintf("warning: left branch %s: %v", branch, err)
			slog.Warn("delete worktree branch after settle failed", "id", id, "branch", branch, "err", err)
			if werr := e.writeLine(msg); werr != nil {
				slog.Warn("write branch warning failed", "err", werr)
			}
		}
	}
	return nil
}

func (e *Engine) warnWorktreeLeftForTab(target settleTarget, lane config.Lane, reason string) {
	if lane.Remote() {
		return
	}
	for _, dir := range worktreeDirsForClaims(target.claims) {
		msg := fmt.Sprintf("warning: left worktree %s on disk: %s", dir, reason)
		slog.Warn("skip worktree removal", "id", target.it.ID, "dir", dir, "reason", reason)
		if err := e.writeLine(msg); err != nil {
			slog.Warn("write worktree warning failed", "err", err)
		}
	}
}

// settleLane is the one lane recorded on claims. No claims, or claims made
// without lanes, is the zero lane: the local server.
func (e *Engine) settleLane(claims []store.Claim) (config.Lane, error) {
	var names []string
	for _, claim := range claims {
		if !slices.Contains(names, claim.Lane) {
			names = append(names, claim.Lane)
		}
	}
	switch len(names) {
	case 0:
		return config.Lane{}, nil
	case 1:
		return e.claimLane(names[0])
	default:
		return config.Lane{}, fmt.Errorf("settle %s/%s: expected one lane, found %q", claims[0].Source, claims[0].ID, names)
	}
}

// settlePendingCleanups retries tab close and worktree cleanup for previously
// settled claims whose cleanup was deferred (e.g. working tab or unreachable
// remote machine). It never re-runs tracker Finish.
func (e *Engine) settlePendingCleanups(ctx context.Context, timer *settleTimer) error {
	claims, err := e.Store.PendingCleanupClaims(ctx)
	if err != nil {
		return err //nolint:wrapcheck // propagate context cancellation
	}
	if e.Only != "" {
		scoped := make([]store.Claim, 0, len(claims))
		for _, claim := range claims {
			if claim.Source != e.Only {
				slog.Debug("skipping pending cleanup for unscoped source", "source", claim.Source, "id", claim.ID)
				continue
			}
			scoped = append(scoped, claim)
		}
		claims = scoped
	}
	return e.retryPendingCleanups(ctx, claims, timer)
}

func (e *Engine) retryPendingCleanups(ctx context.Context, claims []store.Claim, timer *settleTimer) error {
	if len(claims) == 0 {
		return nil
	}
	snaps := machineSnaps{}
	for _, claim := range claims {
		if err := e.retryPendingCleanup(ctx, claim, snaps, timer); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) retryPendingCleanup(ctx context.Context, claim store.Claim, snaps machineSnaps, timer *settleTimer) error {
	cfg, err := e.configFor(claim.Source)
	if errors.Is(err, config.ErrSourceNotFound) {
		slog.Debug("skipping pending cleanup for unconfigured source", "source", claim.Source, "id", claim.ID)
		return nil
	}
	if err != nil {
		return err
	}
	it, err := e.Store.Item(ctx, claim.Source, claim.ID)
	if errors.Is(err, source.ErrNotFound) {
		it = source.Item{Source: claim.Source, ID: claim.ID}
	} else if err != nil {
		return err //nolint:wrapcheck // propagate context cancellation
	}
	lane, err := e.claimLane(claim.Lane)
	if err != nil {
		return err
	}
	target := settleTarget{it: it, cfg: cfg, claims: []store.Claim{claim}}
	if subagentOnly(target.claims) {
		if err := e.cleanupTargetWorktree(ctx, target, lane, timer); err != nil {
			return err
		}
		if err := e.fastForwardTarget(ctx, target, lane, timer); err != nil {
			return err
		}
		return e.setClaimCleanupPending(ctx, claim, false)
	}
	deferred, err := e.settleTabAndWorktree(ctx, target, lane, snaps, timer)
	if err != nil {
		return err
	}
	if !deferred {
		if err := e.setClaimCleanupPending(ctx, claim, false); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) claimsForID(list []store.Claim, id string) ([]store.Claim, error) {
	var matched []store.Claim
	var sources []string
	for _, claim := range list {
		if claim.ID != id {
			continue
		}
		if _, err := e.configFor(claim.Source); errors.Is(err, config.ErrSourceNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		matched = append(matched, claim)
		if !slices.Contains(sources, claim.Source) {
			sources = append(sources, claim.Source)
		}
	}
	if len(sources) > 1 {
		return nil, fmt.Errorf("settle %s: expected one source, found %s", id, strings.Join(sources, ", "))
	}
	return matched, nil
}

func (e *Engine) markCleanupPending(ctx context.Context, claims []store.Claim, pending bool) error {
	for _, claim := range claims {
		if err := e.setClaimCleanupPending(ctx, claim, pending); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) setClaimCleanupPending(ctx context.Context, claim store.Claim, pending bool) error {
	if err := e.Store.SetClaimCleanupPending(ctx, claim.Source, claim.ID, claim.ClaimedAt, pending); err != nil {
		return fmt.Errorf("tick: update claim cleanup_pending %s/%s: %w", claim.Source, claim.ID, err)
	}
	return nil
}

// settleTabAndWorktree closes the item's tab on the lane's machine and cleans
// up its local worktree in the safe order, reporting whether cleanup was
// deferred because the tab could not be checked or was left open. A remote
// machine that does not answer leaves the tab and says so: the claim is already
// done, and one offline machine must not stop the rest of settle.
//
// For external settle (!selfSettle), the tab is waited on (when working in
// merge mode) and closed before removing the worktree; if the tab is left open
// or not checked, the worktree is preserved so a live agent does not lose its
// working directory. For self-settle (running inside the worker's own tab), the
// worktree is removed before closing the tab because closing our own tab
// terminates this process.
func (e *Engine) settleTabAndWorktree(ctx context.Context, target settleTarget, lane config.Lane, snaps machineSnaps, timer *settleTimer) (bool, error) {
	tabID, err := oneTabID(target.claims)
	if err != nil {
		return false, err
	}
	m, err := e.machineFor(lane)
	if err != nil {
		return false, err
	}
	snap, ok := snaps[lane.Machine]
	if !ok {
		limit := e.stepTimeout(settleTabSnapshotTimeout)
		stepCtx, cancel := context.WithTimeout(ctx, limit)
		started := time.Now()
		snap, err = e.tabSnap(stepCtx, m.Sessions)
		timer.record(stepTabSnapshot, time.Since(started))
		stepTimedOut := errors.Is(stepCtx.Err(), context.DeadlineExceeded)
		cancel()
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return false, wrapStepTimeout(ctx, stepCtx, stepTabSnapshot, limit, err)
			}
			if lane.Remote() && (herdr.Unreachable(err) || stepTimedOut) {
				whyCtx, whyCancel := context.WithTimeout(ctx, e.stepTimeout(settleWhyTimeout))
				why := unreachableWhy(whyCtx, m, err)
				whyCancel()
				if werr := e.writeLine(fmt.Sprintf("lane %s: tab for %s not checked: %s", lane.Name, target.it.ID, why)); werr != nil {
					return false, werr
				}
				e.warnWorktreeLeftForTab(target, lane, "worker tab not checked")
				return true, nil
			}
			wrapped := wrapStepTimeout(ctx, stepCtx, stepTabSnapshot, limit, err)
			if lane.Name != "" {
				return false, fmt.Errorf("lane %s: %w", lane.Name, wrapped)
			}
			return false, wrapped
		}
		snaps[lane.Machine] = snap
	}
	tab, found, err := snap.find(target.it, target.cfg, tabID)
	if err != nil {
		return false, err
	}
	if !found {
		if err := e.cleanupTargetWorktree(ctx, target, lane, timer); err != nil {
			return false, err
		}
		if err := e.fastForwardTarget(ctx, target, lane, timer); err != nil {
			return false, err
		}
		return false, nil
	}
	mode := targetOutputMode(target, lane)
	caller := ""
	if !lane.Remote() {
		caller = e.callerPaneID()
	}
	needPanes := caller != "" || (mode == config.OutputModeMerge && tab.AgentStatus == herdr.AgentStatusWorking)
	if needPanes && !snap.panesReady {
		limit := e.stepTimeout(settleTabSnapshotTimeout)
		stepCtx, cancel := context.WithTimeout(ctx, limit)
		started := time.Now()
		panes, err := m.Sessions.Panes(stepCtx)
		timer.record(stepTabSnapshot, time.Since(started))
		stepTimedOut := errors.Is(stepCtx.Err(), context.DeadlineExceeded)
		cancel()
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return false, wrapStepTimeout(ctx, stepCtx, stepTabSnapshot, limit, err)
			}
			if lane.Remote() && (herdr.Unreachable(err) || stepTimedOut) {
				whyCtx, whyCancel := context.WithTimeout(ctx, e.stepTimeout(settleWhyTimeout))
				why := unreachableWhy(whyCtx, m, err)
				whyCancel()
				if werr := e.writeLine(fmt.Sprintf("lane %s: tab for %s not checked: %s", lane.Name, target.it.ID, why)); werr != nil {
					return false, werr
				}
				e.warnWorktreeLeftForTab(target, lane, "worker tab not checked")
				return true, nil
			}
			wrapped := wrapStepTimeout(ctx, stepCtx, stepTabSnapshot, limit, err)
			if lane.Name != "" {
				return false, fmt.Errorf("lane %s: herdr panes: %w", lane.Name, wrapped)
			}
			return false, fmt.Errorf("herdr panes: %w", wrapped)
		}
		snap.panes = panes
		snap.panesReady = true
		snaps[lane.Machine] = snap
	}
	selfSettle := caller != "" && paneInTab(snap.panes, caller, tab.ID)
	if selfSettle {
		if err := validateTabAgentStatus(tab); err != nil {
			return false, err
		}
		if tab.AgentStatus == herdr.AgentStatusWorking && mode != config.OutputModeMerge {
			if _, err := e.closeSettledTab(ctx, m, tab, snap.panes, lane.Name, mode, true, timer); err != nil {
				return false, err
			}
			e.warnWorktreeLeftForTab(target, lane, fmt.Sprintf("worker tab %s (%s) is still open", tab.Label, tab.ID))
			return true, nil
		}
		if m.Closer == nil {
			return false, errors.New("settle: expected a tab closer, found nil")
		}
		if err := e.cleanupTargetWorktree(ctx, target, lane, timer); err != nil {
			return false, err
		}
		if err := e.fastForwardTarget(ctx, target, lane, timer); err != nil {
			return false, err
		}
		for _, claim := range target.claims {
			if claim.CleanupPending {
				if err := e.setClaimCleanupPending(ctx, claim, false); err != nil {
					return false, err
				}
			}
		}
		_, err := e.closeSettledTab(ctx, m, tab, snap.panes, lane.Name, mode, true, timer)
		return false, err
	}
	closedOrGone, err := e.closeSettledTab(ctx, m, tab, snap.panes, lane.Name, mode, false, timer)
	if err != nil {
		return false, err
	}
	if closedOrGone {
		if err := e.cleanupTargetWorktree(ctx, target, lane, timer); err != nil {
			return false, err
		}
		if err := e.fastForwardTarget(ctx, target, lane, timer); err != nil {
			return false, err
		}
		return false, nil
	}
	e.warnWorktreeLeftForTab(target, lane, fmt.Sprintf("worker tab %s (%s) is still open", tab.Label, tab.ID))
	return true, nil
}

func unreachableWhy(ctx context.Context, m LaneMachine, err error) string {
	if m.Why != nil {
		return m.Why(ctx, err)
	}
	return err.Error()
}

func (e *Engine) callerPaneID() string {
	if e.Config == nil {
		return ""
	}
	return e.Config.CallerPaneID
}

func targetOutputMode(target settleTarget, lane config.Lane) string {
	srcCfg := target.cfg
	if lane.Name != "" {
		srcCfg = config.LaneSource(target.cfg, lane)
	}
	var first store.Claim
	if len(target.claims) > 0 {
		first = target.claims[0]
	}
	return verify.EffectiveOutputMode(len(target.claims) > 0, first, srcCfg)
}

func paneInTab(panes []herdr.Pane, paneID, tabID string) bool {
	if paneID == "" || tabID == "" {
		return false
	}
	for _, pane := range panes {
		if pane.ID == paneID && pane.TabID == tabID {
			return true
		}
	}
	return false
}

func waitAgentFor(m LaneMachine) func(context.Context, string, []string, time.Duration) (string, error) {
	if m.WaitAgent != nil {
		return m.WaitAgent
	}
	if m.Agent != nil {
		return m.Agent.WaitAgent
	}
	return nil
}

// recordSettle writes a settle run row that names the lane.
func (e *Engine) recordSettle(ctx context.Context, id, lane string) error {
	at, err := e.clock()
	if err != nil {
		return err
	}
	return e.recordAs(ctx, settleCommand, at, outcomeSettled, fmt.Sprintf("settled %s (lane %s)", id, lane))
}

func (e *Engine) tabSnap(ctx context.Context, sessions Sessions) (tabSnap, error) {
	if sessions == nil {
		return tabSnap{}, errors.New("settle: expected a herdr client, found nil")
	}
	workspaces, err := sessions.Workspaces(ctx)
	if err != nil {
		return tabSnap{}, fmt.Errorf("herdr workspaces: %w", err)
	}
	tabs, err := sessions.Tabs(ctx)
	if err != nil {
		return tabSnap{}, fmt.Errorf("herdr tabs: %w", err)
	}
	return tabSnap{tabs: tabs, workspaces: workspaces}, nil
}

func (s tabSnap) find(it source.Item, cfg config.Source, claimTab string) (herdr.Tab, bool, error) {
	if claimTab != "" {
		for _, tab := range s.tabs {
			if tab.ID == claimTab {
				return tab, true, nil
			}
		}
		return herdr.Tab{}, false, nil
	}
	wsLabel, tabLabel := ready.TabRef(it, cfg, cfg.Kind)
	switch cfg.Kind {
	case "jira":
		return herdr.FindTab(s.tabs, "", tabLabel) //nolint:wrapcheck // internal factory error already carries context
	case "github":
		ws, ok, err := herdr.FindWorkspace(s.workspaces, wsLabel)
		if err != nil || !ok {
			return herdr.Tab{}, false, err //nolint:wrapcheck // internal factory error already carries context
		}
		return herdr.FindTab(s.tabs, ws.ID, tabLabel) //nolint:wrapcheck // internal factory error already carries context
	default:
		return herdr.Tab{}, false, fmt.Errorf("settle: expected kind jira or github, found %q", cfg.Kind)
	}
}

func validateTabAgentStatus(tab herdr.Tab) error {
	switch tab.AgentStatus {
	case herdr.AgentStatusIdle, herdr.AgentStatusWorking, herdr.AgentStatusBlocked, herdr.AgentStatusDone, herdr.AgentStatusUnknown:
		return nil
	default:
		return fmt.Errorf("settle: tab %s: expected agent_status one of idle, working, blocked, done, unknown, found %q", tab.ID, tab.AgentStatus)
	}
}

// waitTargetsInTab returns the pane IDs in tabID to wait on before closing a
// working merge-mode tab. It reports hasPanes=false when panes contains no
// entries belonging to tabID.
func waitTargetsInTab(panes []herdr.Pane, tabID string) ([]string, bool) {
	if tabID == "" {
		return nil, false
	}
	var working, unset []string
	hasPanes := false
	for _, pane := range panes {
		if pane.TabID != tabID || pane.ID == "" {
			continue
		}
		hasPanes = true
		switch pane.AgentStatus {
		case herdr.AgentStatusWorking:
			working = append(working, pane.ID)
		case "":
			unset = append(unset, pane.ID)
		}
	}
	if len(working) > 0 {
		return working, true
	}
	return unset, hasPanes
}

// closeSettledTab closes tab through m.Closer and reports whether the tab is
// closed or already gone (true) versus left open (false). A non-empty lane is
// named at the end of the tab lines. Under output.mode = "pr", a working tab is
// left open. Under output.mode = "merge", self-settle closes a working tab
// directly and external settle waits briefly for idle/done before closing.
func (e *Engine) closeSettledTab(ctx context.Context, m LaneMachine, tab herdr.Tab, panes []herdr.Pane, lane, outputMode string, selfSettle bool, timer *settleTimer) (bool, error) {
	if err := validateTabAgentStatus(tab); err != nil {
		return false, err
	}
	on := ""
	if lane != "" {
		on = " on lane " + lane
	}
	if tab.AgentStatus == herdr.AgentStatusWorking {
		if outputMode != config.OutputModeMerge {
			return false, e.writeLine(fmt.Sprintf("left tab %s (%s) open%s: agent is working", tab.Label, tab.ID, on))
		}
		if !selfSettle {
			proceed, gone, err := e.waitWorkingMergeTab(ctx, m, tab, panes, on, timer)
			if err != nil {
				return false, err
			}
			if !proceed {
				return gone, nil
			}
		}
	}
	if m.Closer == nil {
		return false, errors.New("settle: expected a tab closer, found nil")
	}
	var (
		result  string
		notGone bool
	)
	if err := e.runStep(ctx, timer, stepTabClose, settleTabCloseTimeout, func(stepCtx context.Context) error {
		var cerr error
		result, cerr = m.Closer.CloseTab(stepCtx, tab.ID)
		if cerr != nil {
			if errors.Is(cerr, herdr.ErrTabNotFound) {
				notGone = true
				return nil
			}
			return fmt.Errorf("settle: close tab %s: %w", tab.ID, cerr)
		}
		return nil
	}); err != nil {
		return false, err
	}
	if notGone {
		return true, nil
	}
	if result == "" {
		return false, fmt.Errorf("settle: close tab %s: expected a result type, found empty", tab.ID)
	}
	if err := e.writeLine(result); err != nil {
		return false, err
	}
	if err := e.writeLine(fmt.Sprintf("closed tab %s (%s)%s", tab.Label, tab.ID, on)); err != nil {
		return false, err
	}
	return true, nil
}

// waitWorkingMergeTab waits briefly for a working merge-mode worker tab's
// pane(s) to finish their turn before closing. It returns (true, false, nil)
// when the tab should be closed, (false, true, nil) when it was already closed,
// or (false, false, nil) when it was left open with a note.
func (e *Engine) waitWorkingMergeTab(ctx context.Context, m LaneMachine, tab herdr.Tab, panes []herdr.Pane, on string, timer *settleTimer) (bool, bool, error) {
	wait := waitAgentFor(m)
	if wait == nil {
		return false, false, e.writeLine(fmt.Sprintf("left tab %s (%s) open%s: agent is working", tab.Label, tab.ID, on))
	}
	targets, hasPanes := waitTargetsInTab(panes, tab.ID)
	if !hasPanes {
		slog.Warn("wait for merge-mode agent before tab close skipped: no panes found for tab", "tab", tab.ID)
		return false, false, e.writeLine(fmt.Sprintf("left tab %s (%s) open%s: agent is working (no pane found)", tab.Label, tab.ID, on))
	}
	limit := e.stepTimeout(mergeSettleWaitTimeout + 5*time.Second)
	for _, paneID := range targets {
		stepCtx, cancel := context.WithTimeout(ctx, limit)
		started := time.Now()
		_, err := wait(stepCtx, paneID, []string{herdr.AgentStatusIdle, herdr.AgentStatusDone}, mergeSettleWaitTimeout)
		timer.record(stepTabWait, time.Since(started))
		cancel()
		if err != nil {
			if errors.Is(err, herdr.ErrTabNotFound) {
				return false, true, nil
			}
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return false, false, wrapStepTimeout(ctx, stepCtx, stepTabWait, limit, err)
			}
			slog.Warn("wait for merge-mode agent before tab close failed", "tab", tab.ID, "pane", paneID, "err", err)
			return false, false, e.writeLine(fmt.Sprintf("left tab %s (%s) open%s: agent is working (%v)", tab.Label, tab.ID, on, err))
		}
	}
	return true, false, nil
}

func (e *Engine) printUnblocked(ctx context.Context, it source.Item, doneNow map[string]struct{}) error {
	deps, err := e.Store.Blocks(ctx, it.Source, it.ID)
	if err != nil {
		return err //nolint:wrapcheck // propagate context cancellation
	}
	items, err := e.Store.Items(ctx, it.Source)
	if err != nil {
		return err //nolint:wrapcheck // propagate context cancellation
	}
	byID := make(map[string]source.Item, len(items))
	for _, item := range items {
		byID[item.ID] = item
	}
	var lines []string
	for _, dep := range deps {
		other, ok := byID[dep]
		if !ok {
			return fmt.Errorf("settle %s: expected dependent %s in the mirror, found none", it.ID, dep)
		}
		if blockersDone(other, byID, doneNow) {
			lines = append(lines, dep)
		}
	}
	slices.Sort(lines)
	for _, id := range lines {
		if err := e.writeLine("unblocked " + id); err != nil {
			return err
		}
	}
	return nil
}

func blockersDone(it source.Item, byID map[string]source.Item, doneNow map[string]struct{}) bool {
	if len(it.BlockedBy) == 0 {
		return false
	}
	for _, ref := range it.BlockedBy {
		if _, ok := doneNow[ref.ID]; ok {
			continue
		}
		blocker, ok := byID[ref.ID]
		if !ok || !blocker.Done {
			return false
		}
	}
	return true
}

func (e *Engine) findOneItem(ctx context.Context, id string) (source.Item, bool, error) {
	items, err := e.Store.FindItem(ctx, id)
	if err != nil {
		return source.Item{}, false, err //nolint:wrapcheck // propagate context cancellation
	}
	switch len(items) {
	case 0:
		return source.Item{}, false, nil
	case 1:
		return items[0], true, nil
	default:
		names := make([]string, len(items))
		for i, it := range items {
			names[i] = it.Source
		}
		return source.Item{}, false, fmt.Errorf("settle %s: expected one source, found %s", id, strings.Join(names, ", "))
	}
}
