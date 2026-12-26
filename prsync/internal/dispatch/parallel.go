package dispatch

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chorong-sh/chorong/prsync/internal/config"
	"github.com/chorong-sh/chorong/prsync/internal/ledger"
	"github.com/chorong-sh/chorong/prsync/internal/runlog"
	"github.com/chorong-sh/chorong/prsync/internal/scan"
)

// dispatchedSet tracks agent panes dispatched by prsync during a parallel run
// so the parallel gate can distinguish prsync-dispatched lease holders from
// external ones without data races.
type dispatchedSet struct {
	mu      sync.RWMutex
	targets []DispatchedTarget
}

func newDispatchedSet() *dispatchedSet {
	return &dispatchedSet{}
}

func (d *dispatchedSet) Add(machine, paneID string) {
	if paneID == "" {
		return
	}
	target := DispatchedTarget{Machine: machine, PaneID: paneID}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !slices.Contains(d.targets, target) {
		d.targets = append(d.targets, target)
	}
}

func (d *dispatchedSet) ContainsHolder(_ string, holder *LeaseHolder) bool {
	if d == nil || holder == nil {
		return false
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, t := range d.targets {
		if holderMatchesTarget(holder, t) {
			return true
		}
	}
	return false
}

// parallelPrecheck verifies before starting any parallel worker that
// gate_lease=required is active and the agentbus workdir lease is readable
// and guards the checkout(s).
func parallelPrecheck(ctx context.Context, h Herdr, cfg config.Config, cands []Candidate) error {
	if cfg.GateLease != "required" {
		return fmt.Errorf("%w: parallel dispatch (--parallel %d) requires gate_lease=required", ErrLeaseRequired, cfg.DispatchMaxParallel)
	}
	if key, reason := config.PrsyncLeaseHookConflict(cfg); key != "" {
		return fmt.Errorf("%w: %s: %s", ErrLeaseRequired, key, reason)
	}
	probes := probesFrom(ctx)
	if probes.Lease == nil {
		return fmt.Errorf("%w: no agentbus lease probe available", ErrLeaseRequired)
	}
	if err := gatePrecheck(ctx, h, cfg); err != nil {
		return err
	}
	if m := cfg.GateMachine(); m != "" {
		all, err := probes.Lease.All(ctx)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrLeaseRequired, err)
		}
		leaseKeys := parallelRemoteLeaseKeys(cfg, m, cands)
		if len(leaseKeys) == 0 {
			return nil
		}
		for _, leaseKey := range leaseKeys {
			found := false
			for _, st := range all {
				if st.Checkout == leaseKey {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("%w: checkout %s is not guarded by agentbus", ErrLeaseRequired, leaseKey)
			}
		}
		return nil
	}
	checkouts := parallelCheckouts(cfg, cands)
	if len(checkouts) == 0 {
		if hasPotentiallyEligible(cands, cfg) {
			return fmt.Errorf("%w: no local checkout resolved for agentbus lease check", ErrLeaseRequired)
		}
		return nil
	}
	for _, ch := range checkouts {
		guarded, err := probes.Lease.Guarded(ctx, ch.dir)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrLeaseRequired, err)
		}
		if !guarded && ch.required {
			return fmt.Errorf("%w: checkout %s is not guarded by agentbus", ErrLeaseRequired, ch.dir)
		}
	}
	return nil
}

type parallelCheckout struct {
	dir      string
	required bool
}

func parallelRemoteLeaseKeys(cfg config.Config, machine string, cands []Candidate) []string {
	seen := make(map[string]struct{})
	var out []string
	add := func(dir string) {
		if dir == "" {
			return
		}
		key := machine + ":" + dir
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, key)
	}
	if len(cands) == 0 {
		add(cfg.MachineCheckouts[machine])
		return out
	}
	for _, c := range cands {
		if dir, ok := cfg.RepoCheckout(machine, c.Repo); ok {
			add(dir)
		} else if cfg.MachineCheckouts[machine] != "" {
			add(cfg.MachineCheckouts[machine])
		}
	}
	return out
}

func parallelCheckouts(cfg config.Config, cands []Candidate) []parallelCheckout {
	seen := make(map[string]int)
	var out []parallelCheckout
	add := func(dir string, required bool) {
		if dir == "" {
			return
		}
		if idx, ok := seen[dir]; ok {
			if required {
				out[idx].required = true
			}
			return
		}
		seen[dir] = len(out)
		out = append(out, parallelCheckout{dir: dir, required: required})
	}
	add(cfg.Checkout, true)
	for _, c := range cands {
		if dir, ok := cfg.RepoCheckout(config.LocalMachine, c.Repo); ok {
			add(dir, cfg.Checkout == "" || dir == cfg.Checkout)
			continue
		}
		add(gateConfig(cfg, c.Repo).Checkout, true)
	}
	if len(out) == 0 {
		add(CheckoutOfRepos(cfg.Repos), true)
	}
	if len(out) == 0 {
		add(cfg.OpenTabCwd(config.LocalMachine), true)
	}
	return out
}

func hasPotentiallyEligible(cands []Candidate, cfg config.Config) bool {
	for _, c := range cands {
		if c.PR == nil {
			continue
		}
		if c.PR.OutOfScope != "" {
			continue
		}
		if c.PR.IsDraft && !cfg.IncludeDrafts {
			continue
		}
		return true
	}
	return false
}

type workerJob struct {
	idx       int
	cand      Candidate
	needsOpen bool
	stSnap    State
	prKey     string
	tabKey    string
	paneKey   string
}

type workerDone struct {
	idx           int
	cand          Candidate
	item          Item
	prKey         string
	tabKey        string
	paneKey       string
	blockedHolder *BlockedLeaseHolder
	gateStopErr   error
	fatalErr      error
}

type parallelCoordinator struct {
	ctx           context.Context
	h             Herdr
	store         StateStore
	cfg           config.Config
	req           Request
	now           time.Time
	cands         []Candidate
	st            State
	matched       map[string]struct{}
	clock         Clock
	sleeper       Sleeper
	reg           InFlightRegistry
	budget        *tabBudget
	openMu        sync.Mutex
	gateMu        sync.Mutex
	stopGate      atomic.Bool
	dispatched    *dispatchedSet
	results       []Item
	pending       []int
	inFlightPR    map[string]struct{}
	inFlightTab   map[string]struct{}
	inFlightPan   map[string]struct{}
	active        int
	maxInFlight   int
	stopping      bool
	gateErr       error
	fatalErr      error
	settledTO     bool
	blockedHolder *BlockedLeaseHolder
	doneCh        chan workerDone
	followUps     []Candidate
}

func dispatchLiveParallel(ctx context.Context, h Herdr, store StateStore, cfg config.Config, req Request, now time.Time, cands []Candidate, doc Document) (Document, error) {
	if err := parallelPrecheck(ctx, h, cfg, cands); err != nil {
		return doc, err
	}
	st, err := loadState(store)
	if err != nil {
		return doc, err
	}
	clock, sleeper := reqClockSleeper(req)
	ctx = WithRoundStart(ctx, now)
	reg := resolveInFlightRegistry(store, cfg, req, clock)
	if reg != nil {
		defer func() { _ = reg.ReleaseAll(ctx) }()
	}
	runlog.FromContext(ctx).Info("dispatch_parallel_start", "max_parallel", cfg.DispatchMaxParallel, "candidates", len(cands))

	pc := &parallelCoordinator{
		ctx:         ctx,
		h:           h,
		store:       store,
		cfg:         cfg,
		req:         req,
		now:         now,
		cands:       cands,
		st:          st,
		matched:     MatchedTabs(req.Doc),
		clock:       clock,
		sleeper:     sleeper,
		reg:         reg,
		budget:      newTabBudget(cfg),
		dispatched:  newDispatchedSet(),
		results:     make([]Item, len(cands)),
		pending:     make([]int, len(cands)),
		inFlightPR:  make(map[string]struct{}),
		inFlightTab: make(map[string]struct{}),
		inFlightPan: make(map[string]struct{}),
		doneCh:      make(chan workerDone, max(1, len(cands))),
	}
	for i := range cands {
		pc.pending[i] = i
	}
	pc.runLoop()

	doc.Results = pc.results
	doc.BlockedLeaseHolder = pc.blockedHolder
	summary := summarizeParallel(doc.Results, pc.maxInFlight)
	doc.Summary = &summary
	logParallelSummary(ctx, summary)

	switch {
	case pc.gateErr != nil:
		return doc, pc.gateErr
	case pc.fatalErr != nil:
		return doc, pc.fatalErr
	case pc.settledTO:
		return doc, ErrSettleTimeout
	default:
		return doc, nil
	}
}

func (pc *parallelCoordinator) runLoop() {
	var wg sync.WaitGroup
	defer wg.Wait()

	for len(pc.pending) > 0 || len(pc.followUps) > 0 || pc.active > 0 {
		pc.flushFollowUps()
		if !pc.stopping && pc.ctx.Err() == nil && pc.active < pc.cfg.DispatchMaxParallel {
			pc.scheduleReady(&wg)
			pc.flushFollowUps()
		}
		if (pc.stopping || pc.ctx.Err() != nil) && pc.active == 0 && len(pc.pending) > 0 {
			pc.drainRemaining()
			break
		}
		if pc.active == 0 {
			if len(pc.pending) > 0 && !pc.stopping && pc.ctx.Err() == nil {
				continue
			}
			break
		}
		done := <-pc.doneCh
		pc.handleDone(done)
	}
}

func (pc *parallelCoordinator) flushFollowUps() {
	if len(pc.followUps) == 0 {
		return
	}
	for _, follow := range pc.followUps {
		newIdx := len(pc.cands)
		pc.cands = append(pc.cands, follow)
		pc.results = append(pc.results, Item{})
		pc.pending = append(pc.pending, newIdx)
	}
	pc.followUps = nil
}

func (pc *parallelCoordinator) candidateRequest(c Candidate) Request {
	if c.forceCatchup {
		return autoCatchupRequest(pc.req, pc.cfg)
	}
	return pc.req
}

func (pc *parallelCoordinator) maybeQueueFollowUp(c Candidate, item Item) {
	if pc.stopping || !shouldFollowUpCatchup(c, pc.cfg, pc.req, item, false) {
		return
	}
	follow := c
	follow.forceCatchup = true
	pc.followUps = append(pc.followUps, follow)
}

func (pc *parallelCoordinator) scheduleReady(wg *sync.WaitGroup) {
	kept := pc.pending[:0]
	for p := 0; p < len(pc.pending); p++ {
		if pc.stopping || pc.ctx.Err() != nil || pc.active >= pc.cfg.DispatchMaxParallel {
			kept = append(kept, pc.pending[p:]...)
			break
		}
		idx := pc.pending[p]
		if pc.tryScheduleCandidate(idx, wg) {
			kept = append(kept, idx)
		}
	}
	pc.pending = kept
}

func (pc *parallelCoordinator) tryScheduleCandidate(idx int, wg *sync.WaitGroup) bool {
	c := pc.cands[idx]
	key := prKey(c.Repo, c.Number)
	if _, busy := pc.inFlightPR[key]; busy {
		return true
	}
	needsOpen, item := pc.planCandidate(c)
	if item.Action != "" && nonCompetingSkip(item.Action) {
		pc.recordStaticItem(idx, key, c, item)
		return false
	}
	tabKey, paneKey, busy := pc.targetKeys(c, needsOpen)
	if busy {
		return true
	}
	if pc.reg != nil {
		acquired, holder, err := pc.reg.TryAcquire(pc.ctx, key, tabKey, paneKey)
		if err != nil {
			fail := failItem(c, err)
			fail.Kind = candidateKind(c, pc.cfg, pc.candidateRequest(c))
			fail.ReviewID = candidateReviewID(c)
			logResult(pc.ctx, fail)
			pc.results[idx] = fail
			if pc.fatalErr == nil {
				pc.fatalErr = err
			}
			pc.stopping = true
			return false
		}
		if !acquired {
			skipped := inFlightItem(c, key, tabKey, holder)
			skipped.Kind = candidateKind(c, pc.cfg, pc.candidateRequest(c))
			skipped.ReviewID = candidateReviewID(c)
			pc.recordStaticItem(idx, key, c, skipped)
			return false
		}
		if pc.store != nil {
			fresh, err := loadState(pc.store)
			if err != nil {
				_ = pc.reg.Release(pc.ctx, key)
				fail := failItem(c, err)
				fail.Kind = candidateKind(c, pc.cfg, pc.candidateRequest(c))
				fail.ReviewID = candidateReviewID(c)
				logResult(pc.ctx, fail)
				pc.results[idx] = fail
				if pc.fatalErr == nil {
					pc.fatalErr = err
				}
				pc.stopping = true
				return false
			}
			pc.st = fresh
			needsOpen, item = pc.planCandidate(c)
		}
		if item.Action != "" {
			_ = pc.reg.Release(pc.ctx, key)
			pc.recordStaticItem(idx, key, c, item)
			return false
		}
	} else if item.Action != "" {
		pc.recordStaticItem(idx, key, c, item)
		return false
	}
	if refreshed, skipItem, skipped := recheckThreads(pc.ctx, c, pc.cfg, pc.st, pc.candidateRequest(c), pc.now); skipped {
		if pc.reg != nil {
			_ = pc.reg.Release(pc.ctx, key)
		}
		pc.recordStaticItem(idx, key, c, skipItem)
		return false
	} else {
		c = refreshed
	}
	pc.launchWorker(idx, c, key, tabKey, paneKey, needsOpen, wg)
	return false
}

func (pc *parallelCoordinator) planCandidate(c Candidate) (bool, Item) {
	req := pc.candidateRequest(c)
	item := Evaluate(c, pc.cfg, pc.st, req, pc.now)
	if item.Action != ActionSkippedNoTab {
		return false, item
	}
	pc.openMu.Lock()
	_, alt, ok := planOpen(c, pc.cfg, pc.st, req, pc.now, item, pc.budget)
	pc.openMu.Unlock()
	if !ok {
		if alt.Kind == "" {
			alt.Kind = candidateKind(c, pc.cfg, req)
		}
		return false, alt
	}
	return true, Item{}
}

func (pc *parallelCoordinator) recordStaticItem(idx int, key string, c Candidate, item Item) {
	logResult(pc.ctx, item)
	pc.results[idx] = item
	if item.Action == ActionDispatchedUnresolved {
		pc.st.NoteUnresolvedScan(key)
		if err := saveEntry(pc.store, pc.st, key); err != nil && pc.fatalErr == nil {
			pc.fatalErr = err
			pc.stopping = true
		}
	}
	pc.maybeQueueFollowUp(c, item)
}

func (pc *parallelCoordinator) targetKeys(c Candidate, needsOpen bool) (tabKey, paneKey string, busy bool) {
	if needsOpen || c.PR == nil || c.PR.Tab == nil {
		return "", "", false
	}
	if c.PR.Tab.TabID != "" {
		tabKey = scan.TabKey(c.PR.Tab.Machine, c.PR.Tab.TabID)
		if _, exists := pc.inFlightTab[tabKey]; exists {
			return "", "", true
		}
	}
	if c.PR.Tab.PaneID != nil && *c.PR.Tab.PaneID != "" {
		paneKey = scan.TabKey(c.PR.Tab.Machine, *c.PR.Tab.PaneID)
		if _, exists := pc.inFlightPan[paneKey]; exists {
			return "", "", true
		}
	}
	return tabKey, paneKey, false
}

func (pc *parallelCoordinator) launchWorker(idx int, c Candidate, key, tabKey, paneKey string, needsOpen bool, wg *sync.WaitGroup) {
	pc.inFlightPR[key] = struct{}{}
	if tabKey != "" {
		pc.inFlightTab[tabKey] = struct{}{}
	}
	if paneKey != "" {
		pc.inFlightPan[paneKey] = struct{}{}
	}
	pc.active++
	if pc.active > pc.maxInFlight {
		pc.maxInFlight = pc.active
	}
	var stSnap State
	if needsOpen {
		if e, ok := pc.st[key]; ok {
			stSnap = State{key: e}
		} else {
			stSnap = State{}
		}
	}
	job := workerJob{
		idx:       idx,
		cand:      c,
		needsOpen: needsOpen,
		stSnap:    stSnap,
		prKey:     key,
		tabKey:    tabKey,
		paneKey:   paneKey,
	}
	wg.Add(1)
	go func(j workerJob) {
		defer wg.Done()
		pc.doneCh <- pc.runWorker(j)
	}(job)
}

func (pc *parallelCoordinator) runWorker(j workerJob) workerDone {
	c := j.cand
	req := pc.candidateRequest(c)
	kind := candidateKind(c, pc.cfg, req)
	reviewID := candidateReviewID(c)
	openedTab := ""
	if j.needsOpen {
		pc.openMu.Lock()
		var item Item
		c, item, openedTab = openIfUntabbed(pc.ctx, pc.cfg, j.stSnap, req, pc.now, c, Item{Action: ActionSkippedNoTab}, pc.budget)
		pc.openMu.Unlock()
		if item.Action != "" {
			if item.Kind == "" {
				item.Kind = kind
			}
			if item.ReviewID == "" {
				item.ReviewID = reviewID
			}
			logResult(pc.ctx, item)
			return workerDone{
				idx:     j.idx,
				cand:    c,
				item:    item,
				prKey:   j.prKey,
				tabKey:  j.tabKey,
				paneKey: j.paneKey,
			}
		}
		if openedTab != "" && pc.reg != nil && c.PR != nil && c.PR.Tab != nil {
			_ = pc.reg.UpdateTab(pc.ctx, j.prKey, scan.TabKey(c.PR.Tab.Machine, c.PR.Tab.TabID), tabPaneKey(c.PR.Tab))
		}
	}
	if err := pc.ctx.Err(); err != nil {
		item := failItem(c, err)
		item.Kind = kind
		item.ReviewID = reviewID
		logResult(pc.ctx, item)
		return workerDone{
			idx:      j.idx,
			cand:     c,
			item:     item,
			prKey:    j.prKey,
			tabKey:   j.tabKey,
			paneKey:  j.paneKey,
			fatalErr: fmt.Errorf("dispatch: %w", err),
		}
	}

	gCfg := exemptNewPane(gateConfigForTab(pc.cfg, c.Repo, c.PR.Tab), c.PR.Tab, openedTab)
	pc.gateMu.Lock()
	if pc.stopGate.Load() {
		pc.gateMu.Unlock()
		item := Item{Repo: c.Repo, Number: c.Number, Action: ActionQueued, Kind: kind, ReviewID: reviewID}
		logResult(pc.ctx, item)
		return workerDone{
			idx:     j.idx,
			cand:    c,
			item:    item,
			prKey:   j.prKey,
			tabKey:  j.tabKey,
			paneKey: j.paneKey,
		}
	}
	res, err := waitWithPolicy(pc.ctx, pc.h, gCfg, pc.req.RunnerPane, pc.matched, pc.dispatched.ContainsHolder, pc.clock, pc.sleeper)
	if err != nil {
		pc.stopGate.Store(true)
	}
	pc.gateMu.Unlock()

	if errors.Is(err, ErrTimeout) {
		item := gateTimeoutItem(c, res.Busy, pc.req.Doc)
		item.Kind = kind
		item.ReviewID = reviewID
		logResult(pc.ctx, item)
		return workerDone{
			idx:           j.idx,
			cand:          c,
			item:          item,
			prKey:         j.prKey,
			tabKey:        j.tabKey,
			paneKey:       j.paneKey,
			blockedHolder: res.BlockedLeaseHolder,
			gateStopErr:   fmt.Errorf("%w: %s", ErrTimeout, item.Detail),
		}
	}
	if errors.Is(err, ErrDirtyTree) {
		item := Item{Repo: c.Repo, Number: c.Number, Action: ActionGateUnsafe, Kind: kind, ReviewID: reviewID, Detail: res.Reason}
		logResult(pc.ctx, item)
		return workerDone{
			idx:           j.idx,
			cand:          c,
			item:          item,
			prKey:         j.prKey,
			tabKey:        j.tabKey,
			paneKey:       j.paneKey,
			blockedHolder: res.BlockedLeaseHolder,
			gateStopErr:   fmt.Errorf("%w: %s", ErrDirtyTree, res.Reason),
		}
	}
	if err != nil {
		failed := failItem(c, err)
		failed.Kind = kind
		failed.ReviewID = reviewID
		logResult(pc.ctx, failed)
		return workerDone{
			idx:           j.idx,
			cand:          c,
			item:          failed,
			prKey:         j.prKey,
			tabKey:        j.tabKey,
			paneKey:       j.paneKey,
			blockedHolder: res.BlockedLeaseHolder,
			fatalErr:      err,
		}
	}

	pc.dispatched.Add(c.PR.Tab.Machine, *c.PR.Tab.PaneID)
	sendArgs := []any{"repo", c.Repo, "number", c.Number, "pane_id", *c.PR.Tab.PaneID}
	if c.PR.Tab.Machine != "" {
		sendArgs = append(sendArgs, "machine", c.PR.Tab.Machine)
	}
	runlog.FromContext(pc.ctx).Info("dispatch_send", sendArgs...)

	item := markOpenedTab(sendPrompt(pc.ctx, pc.h, pc.cfg, c, req, pc.clock, pc.sleeper), openedTab)
	item.Kind = kind
	item.ReviewID = reviewID
	logResult(pc.ctx, item)
	return workerDone{
		idx:           j.idx,
		cand:          c,
		item:          item,
		prKey:         j.prKey,
		tabKey:        j.tabKey,
		paneKey:       j.paneKey,
		blockedHolder: res.BlockedLeaseHolder,
	}
}

func (pc *parallelCoordinator) handleDone(done workerDone) {
	pc.active--
	delete(pc.inFlightPR, done.prKey)
	if done.tabKey != "" {
		delete(pc.inFlightTab, done.tabKey)
	}
	if done.paneKey != "" {
		delete(pc.inFlightPan, done.paneKey)
	}
	pc.results[done.idx] = done.item
	if done.item.TabID != "" && done.cand.PR != nil && done.cand.PR.Tab != nil {
		for _, pIdx := range pc.pending {
			if pc.cands[pIdx].Repo == done.cand.Repo && pc.cands[pIdx].Number == done.cand.Number &&
				pc.cands[pIdx].PR != nil && pc.cands[pIdx].PR.Tab == nil {
				pc.cands[pIdx] = withTab(pc.cands[pIdx], *done.cand.PR.Tab)
			}
		}
	}
	if done.blockedHolder != nil {
		pc.blockedHolder = done.blockedHolder
	}
	pc.persistWorkerOutcome(done)
	if pc.reg != nil {
		_ = pc.reg.Release(pc.ctx, done.prKey)
	}
	pc.applyWorkerStop(done)
	pc.maybeQueueFollowUp(done.cand, done.item)
}

func (pc *parallelCoordinator) persistWorkerOutcome(done workerDone) {
	req := pc.candidateRequest(done.cand)
	if recordsDispatch(done.item.Action) {
		recordDispatch(pc.st, done.cand, pc.cfg, req, pc.now)
		if err := saveEntry(pc.store, pc.st, done.prKey); err != nil && pc.fatalErr == nil {
			pc.fatalErr = err
			pc.stopping = true
		}
	}
	if err := appendLedgerEntry(pc.req.Ledger, done.cand, pc.cfg, req, done.item, pc.now); err != nil && pc.fatalErr == nil {
		pc.fatalErr = err
		pc.stopping = true
	}
}

func (pc *parallelCoordinator) applyWorkerStop(done workerDone) {
	if done.item.Action == ActionDispatchedTimeout {
		pc.settledTO = true
	}
	switch {
	case done.gateStopErr != nil:
		if pc.gateErr == nil {
			pc.gateErr = done.gateStopErr
		}
		pc.stopping = true
	case done.fatalErr != nil:
		pc.stopGate.Store(true)
		if pc.fatalErr == nil {
			pc.fatalErr = done.fatalErr
		}
		pc.stopping = true
	case done.item.Action == ActionFailed:
		pc.stopGate.Store(true)
		if pc.fatalErr == nil {
			if err := pc.ctx.Err(); err != nil {
				pc.fatalErr = fmt.Errorf("dispatch: %w", err)
			} else {
				pc.fatalErr = fmt.Errorf("%w: %s", ErrFailed, done.item.Detail)
			}
		}
		pc.stopping = true
	}
}

func (pc *parallelCoordinator) drainRemaining() {
	for _, idx := range pc.pending {
		c := pc.cands[idx]
		kind := candidateKind(c, pc.cfg, pc.candidateRequest(c))
		reviewID := candidateReviewID(c)
		var item Item
		if pc.gateErr == nil && pc.fatalErr == nil && pc.ctx.Err() != nil {
			item = failItem(c, pc.ctx.Err())
			item.Kind = kind
			item.ReviewID = reviewID
			pc.fatalErr = fmt.Errorf("dispatch: %w", pc.ctx.Err())
		} else {
			item = Item{Repo: c.Repo, Number: c.Number, Action: ActionQueued, Kind: kind, ReviewID: reviewID}
		}
		logResult(pc.ctx, item)
		pc.results[idx] = item
	}
	pc.pending = nil
}

func summarizeParallel(results []Item, maxInFlight int) RunSummary {
	out := RunSummary{MaxInFlight: maxInFlight}
	for _, r := range results {
		switch r.Action {
		case ActionDispatched, ActionOpenedTabAndDispatched:
			out.Finished++
		case ActionDispatchedTimeout, ActionGateTimeout:
			out.TimedOut++
		case ActionDispatchedBlocked, ActionGateUnsafe:
			out.Blocked++
		case ActionFailed, ActionOpenTabFailed, ActionRefusedTypedOnly, ActionNoSkillStart:
			out.Failed++
		case ActionQueued:
			out.Queued++
		default:
			out.Skipped++
		}
	}
	return out
}

func logParallelSummary(ctx context.Context, s RunSummary) {
	runlog.FromContext(ctx).Info("dispatch_parallel_summary",
		"max_in_flight", s.MaxInFlight,
		"in_flight", s.InFlight,
		"finished", s.Finished,
		"timed_out", s.TimedOut,
		"blocked", s.Blocked,
		"failed", s.Failed,
		"queued", s.Queued,
		"skipped", s.Skipped,
	)
	writeStatus(ctx, fmt.Sprintf(
		"parallel summary: max_in_flight=%d in_flight=%d finished=%d timed_out=%d blocked=%d failed=%d queued=%d skipped=%d",
		s.MaxInFlight, s.InFlight, s.Finished, s.TimedOut, s.Blocked, s.Failed, s.Queued, s.Skipped,
	))
}

func appendLedgerEntry(lgr *ledger.Store, c Candidate, cfg config.Config, req Request, item Item, now time.Time) error {
	if lgr == nil {
		return nil
	}
	outcome, ok := ledgerOutcome(item.Action)
	if !ok {
		return nil
	}
	var headSHA string
	if c.PR != nil {
		headSHA = c.PR.HeadSHA
	}
	kind := item.Kind
	if kind == "" {
		kind = candidateKind(c, cfg, req)
	}
	detail := item.Detail
	if c.TeamRequest != nil && c.TeamRequest.Team != "" {
		if detail != "" {
			detail = "team=" + c.TeamRequest.Team + "; " + detail
		} else {
			detail = "team=" + c.TeamRequest.Team
		}
	}
	if err := lgr.Append(ledger.Entry{
		PR:      prKey(c.Repo, c.Number),
		HeadSHA: headSHA,
		Kind:    kind,
		Time:    now,
		Outcome: outcome,
		Detail:  detail,
	}); err != nil {
		return fmt.Errorf("append ledger: %w", err)
	}
	return nil
}

func ledgerOutcome(action string) (string, bool) {
	switch action {
	case ActionDispatched, ActionOpenedTabAndDispatched:
		return ledger.OutcomeDispatched, true
	case ActionDispatchedTimeout:
		return ledger.OutcomeTimeout, true
	case ActionDispatchedBlocked:
		return ledger.OutcomeBlocked, true
	case ActionFailed, ActionOpenTabFailed:
		return ledger.OutcomeFailed, true
	case ActionRefusedTypedOnly:
		return ledger.OutcomeRefusedTypedOnly, true
	case ActionNoSkillStart:
		return ledger.OutcomeNoSkillStart, true
	default:
		return "", false
	}
}
