package start

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/factory/internal/config"
	"github.com/chorong-sh/chorong/factory/internal/ready"
	"github.com/chorong-sh/chorong/factory/internal/source"
	"github.com/chorong-sh/chorong/factory/internal/store"
)

// agentUsed is the agent rule and model a claim records.
type agentUsed struct {
	rule  string
	model string
}

func chosenAgent(id string, choice config.AgentArgChoice) (agentUsed, error) {
	rule, err := choice.RuleName()
	if err != nil {
		return agentUsed{}, fmt.Errorf("start %s: %w", id, err)
	}
	model, err := config.ModelArg(choice.Args)
	if err != nil {
		return agentUsed{}, fmt.Errorf("start %s: %w", id, err)
	}
	return agentUsed{rule: rule, model: model}, nil
}

type claimResult struct {
	claimedAt      time.Time
	startedAt      time.Time
	changedTracker bool
	existing       *store.Claim
	claimPath      source.ClaimPath
}

// claim records the agent rule and model from choice on the claim row.
// When existing is non-nil (--fix-pass on an active claim), it refreshes the
// existing row instead of inserting a duplicate active claim.
// A bad --model in choice fails before anything is read or claimed.
func (s *Starter) claim(ctx context.Context, id string, snap ready.Snapshot, opts Options, ownClaim bool, choice config.AgentArgChoice, existing *store.Claim) (claimResult, Outcome, error) {
	used, err := chosenAgent(id, choice)
	if err != nil {
		return claimResult{}, refusedOutcome(id, err), err
	}
	live, err := s.Src.Get(ctx, id)
	if err != nil {
		return claimResult{}, refusedOutcome(id, err), err
	}
	if live.ID != id {
		err := fmt.Errorf("get %s: expected id %q, found %q", id, id, live.ID)
		return claimResult{}, refusedOutcome(id, err), err
	}
	liveSnap, liveTransitionsFor, err := s.refreshLiveWorkflow(ctx, live, snap)
	if err != nil {
		return claimResult{}, refusedOutcome(id, err), err
	}
	liveSnap = withLiveItem(liveSnap, live)
	if err := s.recheck(ctx, id, live, liveSnap, opts, ownClaim); err != nil {
		if errors.Is(err, ErrStaleMirror) {
			s.persistLiveItem(ctx, live)
		}
		return claimResult{}, refusedOutcome(id, err), err
	}
	claimPath, _, err := ready.ClaimPathFor(live, liveSnap, s.Cfg)
	if err != nil {
		cerr := fmt.Errorf("start %s: not ready: claimable: %w", id, err)
		return claimResult{}, refusedOutcome(id, cerr), cerr
	}
	if claimPath.UnknownBeyond != "" {
		claimPath, err = s.exploreAndApplyClaim(ctx, id, live, liveSnap, snap.Me, opts, claimPath, liveTransitionsFor)
	} else {
		err = s.applyBackendClaim(ctx, id, live, snap.Me, opts, claimPath)
	}
	if err != nil {
		var pce *source.PartialClaimError
		if errors.As(err, &pce) && len(pce.Completed) > 0 && pce.CurrentStatus != "" {
			updated := live
			updated.State = pce.CurrentStatus
			s.persistLiveItem(ctx, updated)
		}
		return claimResult{}, refusedOutcome(id, err), err
	}
	confirmed, err := s.Src.Get(ctx, id)
	if err != nil {
		cerr := claimed(id, fmt.Errorf("read claim %s: %w", id, err))
		return claimResult{}, claimKeptOutcome(id, cerr), cerr
	}
	expectedStatus := s.expectedClaimStatus(id, claimPath)
	if err := s.confirm(confirmed, snap.Me, expectedStatus); err != nil {
		if errors.Is(err, ErrLostRace) && confirmed.ID == id {
			s.persistLiveItem(ctx, confirmed)
		}
		return claimResult{}, refusedOutcome(id, err), err
	}
	changed := trackerChanged(s.Cfg, s.Kind, live, confirmed)
	now := s.Now()
	stashed, err := s.stashCount(ctx, id)
	if err != nil {
		return claimResult{}, claimKeptOutcome(id, err), err
	}
	var recordedPath []string
	if len(claimPath.Steps) > 0 {
		recordedPath = claimPath.Statuses()
	}
	if !opts.JSON && len(claimPath.Steps) > 1 {
		if _, err := io.WriteString(s.Out, claimPath.Via()+"\n"); err != nil {
			cerr := claimed(id, fmt.Errorf("write start: %w", err))
			return claimResult{}, claimKeptOutcome(id, cerr), cerr
		}
	}
	if existing != nil {
		row := store.Claim{
			Source:     s.Src.Name(),
			ID:         id,
			ClaimedAt:  existing.ClaimedAt,
			Machine:    s.Hostname,
			UpdatedAt:  now,
			StashCount: stashed,
			Lane:       s.Lane,
			AgentRule:  used.rule,
			Model:      used.model,
			Spawner:    s.effectiveSpawner(),
			OutputMode: s.effectiveOutputMode(),
			ClaimPath:  recordedPath,
		}
		if err := s.Store.RefreshClaim(ctx, row); err != nil {
			cerr := claimed(id, fmt.Errorf("refresh claim: %w", err))
			return claimResult{}, claimKeptOutcome(id, cerr), cerr
		}
		claim := s.effectiveClaim()
		if claim.Comment && !ownClaim {
			body := renderClaimComment(claim, s.effectiveAgent(), now.UTC().Format(time.RFC3339), id, s.sourceKey())
			if err := s.Src.PostClaimComment(ctx, id, body); err != nil {
				ferr := s.failExistingOrMark(ctx, row, existing, 2, fmt.Errorf("post claim comment: %w", err))
				return claimResult{}, claimKeptOutcome(id, ferr), ferr
			}
		}
		return claimResult{claimedAt: existing.ClaimedAt, startedAt: now, changedTracker: false, existing: existing, claimPath: claimPath}, Outcome{}, nil
	}
	row := store.Claim{
		Source:     s.Src.Name(),
		ID:         id,
		ClaimedAt:  now,
		Machine:    s.Hostname,
		State:      store.Claimed,
		UpdatedAt:  now,
		StashCount: stashed,
		Lane:       s.Lane,
		AgentRule:  used.rule,
		Model:      used.model,
		Spawner:    s.effectiveSpawner(),
		OutputMode: s.effectiveOutputMode(),
		ClaimPath:  recordedPath,
	}
	if err := s.Store.InsertClaim(ctx, row); err != nil {
		if errors.Is(err, store.ErrActiveClaim) {
			return claimResult{}, refusedOutcome(id, err), err
		}
		cerr := claimed(id, fmt.Errorf("insert claim: %w", err))
		return claimResult{}, claimKeptOutcome(id, cerr), cerr
	}
	claim := s.effectiveClaim()
	if claim.Comment && !ownClaim {
		body := renderClaimComment(claim, s.effectiveAgent(), now.UTC().Format(time.RFC3339), id, s.sourceKey())
		if err := s.Src.PostClaimComment(ctx, id, body); err != nil {
			ferr := s.fail(ctx, row, 2, fmt.Errorf("post claim comment: %w", err))
			return claimResult{}, claimKeptOutcome(id, ferr), ferr
		}
	}
	return claimResult{claimedAt: now, startedAt: now, changedTracker: changed, claimPath: claimPath}, Outcome{}, nil
}

func (s *Starter) refreshLiveWorkflow(ctx context.Context, live source.Item, snap ready.Snapshot) (ready.Snapshot, string, error) {
	claim := s.effectiveClaim()
	if !claim.MarkInProgress {
		return snap, "", nil
	}
	targetStatus, targetTransition, _ := claim.TargetForProject(source.ProjectKey(live.ID))
	if targetStatus == "" && targetTransition == "" {
		return snap, "", nil
	}
	if targetStatus != "" && live.State == targetStatus {
		return snap, "", nil
	}
	wk := source.WorkflowKeyFor(live)
	if wk.Project == "" {
		return snap, "", nil
	}
	wf, err := source.ReadWorkflowTransitions(ctx, s.Src, wk.Project, wk.Workflow)
	if err == nil {
		if wf == nil {
			wf = source.WorkflowGraph{}
		}
		if _, exists := wf[live.State]; !exists {
			wf[live.State] = []source.Transition{}
		}
		return s.withWorkflowGraph(ctx, snap, wk, wf), "", nil
	}
	if !errors.Is(err, source.ErrNotSupported) {
		return snap, "", fmt.Errorf("start %s: read workflow transitions: %w", live.ID, err)
	}
	trs, err := source.ReadTransitions(ctx, s.Src, live.ID)
	if err == nil {
		graph := snap.Workflows[wk].Clone()
		if graph == nil && wk.Workflow != "" {
			graph = snap.Workflows[source.WorkflowKey{Project: wk.Project}].Clone()
		}
		if graph == nil {
			graph = source.WorkflowGraph{}
		}
		if trs == nil {
			trs = []source.Transition{}
		}
		graph[live.State] = trs
		s.persistWorkflowStatus(ctx, wk, live.State, trs)
		return withSnapshotWorkflow(snap, wk, graph), live.State, nil
	}
	if !errors.Is(err, source.ErrNotSupported) {
		return snap, "", fmt.Errorf("start %s: read transitions: %w", live.ID, err)
	}
	return snap, "", nil
}

func withSnapshotWorkflow(snap ready.Snapshot, wk source.WorkflowKey, graph source.WorkflowGraph) ready.Snapshot {
	workflows := make(map[source.WorkflowKey]source.WorkflowGraph, len(snap.Workflows)+1)
	for k, v := range snap.Workflows {
		workflows[k] = v
	}
	workflows[wk] = graph
	snap.Workflows = workflows
	return snap
}

func (s *Starter) withWorkflowGraph(ctx context.Context, snap ready.Snapshot, wk source.WorkflowKey, graph source.WorkflowGraph) ready.Snapshot {
	snap = withSnapshotWorkflow(snap, wk, graph)
	if s.Store != nil {
		if key := s.sourceKey(); key != "" {
			if err := s.Store.UpsertWorkflowTransitions(ctx, key, map[source.WorkflowKey]source.WorkflowGraph{wk: graph}, s.clock()); err != nil {
				slog.Warn("persist workflow transitions failed", "source", key, "project", wk.Project, "workflow", wk.Workflow, "err", err)
			}
		}
	}
	return snap
}

func (s *Starter) persistWorkflowStatus(ctx context.Context, wk source.WorkflowKey, status string, trs []source.Transition) {
	if s.Store == nil || wk.Project == "" || status == "" {
		return
	}
	key := s.sourceKey()
	if key == "" {
		return
	}
	if trs == nil {
		trs = []source.Transition{}
	}
	update := map[source.WorkflowKey]source.WorkflowGraph{
		wk: {status: trs},
	}
	if err := s.Store.UpsertWorkflowTransitions(ctx, key, update, s.clock()); err != nil {
		slog.Warn("persist workflow transitions failed", "source", key, "project", wk.Project, "workflow", wk.Workflow, "status", status, "err", err)
	}
}

const maxExploreSteps = 16

// exploreAndApplyClaim executes a claim whose initial path ended at a status
// with unknown outgoing transitions. It takes one forward step at a time,
// re-reads live transitions after each step, persists learned transitions to
// the cached workflow graph, and continues toward the claim target without
// revisiting any status. If a live re-read shows no forward path, it stops
// before any further write and returns *source.PartialClaimError naming the
// status the item was left in.
func (s *Starter) exploreAndApplyClaim(
	ctx context.Context,
	id string,
	live source.Item,
	snap ready.Snapshot,
	me string,
	opts Options,
	initialPath source.ClaimPath,
	liveTransitionsFor string,
) (source.ClaimPath, error) {
	claim := s.effectiveClaim()
	project := source.ProjectKey(id)
	targetStatus, targetTransition, _ := claim.TargetForProject(project)
	neverTraverse, allowedIntermediates := claim.PathPolicyForProject(project)
	targetName := targetStatus
	if targetName == "" {
		targetName = targetTransition
	}
	wk := source.WorkflowKeyFor(live)
	selectedKey := wk
	graph := snap.Workflows[wk].Clone()
	if graph == nil && wk.Workflow != "" {
		fallback := source.WorkflowKey{Project: wk.Project}
		if g := snap.Workflows[fallback]; g != nil {
			graph = g.Clone()
			selectedKey = fallback
		}
	}
	if graph == nil {
		graph = source.WorkflowGraph{}
	}
	hintGraphs := ready.SiblingWorkflowGraphs(snap.Workflows, selectedKey)

	current := live.State
	visited := map[string]bool{current: true}
	completed := make([]source.ClaimStep, 0, len(initialPath.Steps)+1)
	nextPath := initialPath
	pathOpts := func() source.ClaimPathOptions {
		return source.ClaimPathOptions{
			Exclude:              visited,
			NeverTraverse:        neverTraverse,
			AllowedIntermediates: allowedIntermediates,
			HintGraphs:           hintGraphs,
		}
	}

	for nextPath.UnknownBeyond != "" {
		if len(nextPath.Steps) == 0 {
			err := &source.NoClaimPathError{Target: targetName, From: current}
			return source.ClaimPath{}, partialExploreError(id, current, targetName, completed, err)
		}
		if len(completed) >= maxExploreSteps {
			err := fmt.Errorf("exceeded %d transition steps while searching for %s", maxExploreSteps, targetName)
			return source.ClaimPath{}, partialExploreError(id, current, targetName, completed, err)
		}
		if liveTransitionsFor != current {
			trs, err := source.ReadTransitions(ctx, s.Src, id)
			if err != nil {
				if !errors.Is(err, source.ErrNotSupported) || nextPath.Steps[0].Transition.ID == "" {
					if len(completed) > 0 {
						return source.ClaimPath{}, partialStepError(id, nextPath.Steps[0], current, completed, len(nextPath.Steps), err)
					}
					return source.ClaimPath{}, fmt.Errorf("start %s: read transitions: %w", id, err)
				}
			} else {
				if trs == nil {
					trs = []source.Transition{}
				}
				graph[current] = trs
				s.persistWorkflowStatus(ctx, wk, current, trs)
				nextPath, err = source.FindClaimPathWithOptions(current, targetStatus, targetTransition, graph, pathOpts())
				if err != nil {
					if len(completed) > 0 {
						return source.ClaimPath{}, partialExploreError(id, current, targetName, completed, err)
					}
					return source.ClaimPath{}, fmt.Errorf("start %s: not ready: claimable: %w", id, err)
				}
				if nextPath.UnknownBeyond == "" {
					break
				}
			}
		}

		step := nextPath.Steps[0]

		if err := source.ApplyTransition(ctx, s.Src, id, step); err != nil {
			if len(completed) > 0 {
				return source.ClaimPath{}, partialStepError(id, step, current, completed, len(nextPath.Steps), err)
			}
			return source.ClaimPath{}, fmt.Errorf("start %s: transition %s -> %s: %w", id, step.From, step.To, err)
		}
		if step.To != "" {
			current = step.To
		}
		visited[current] = true
		completed = append(completed, step)

		trs, err := source.ReadTransitions(ctx, s.Src, id)
		if err != nil {
			return source.ClaimPath{}, partialExploreError(id, current, targetName, completed, err)
		}
		if trs == nil {
			trs = []source.Transition{}
		}
		graph[current] = trs
		liveTransitionsFor = current
		s.persistWorkflowStatus(ctx, wk, current, trs)

		nextPath, err = source.FindClaimPathWithOptions(current, targetStatus, targetTransition, graph, pathOpts())
		if err != nil {
			return source.ClaimPath{}, partialExploreError(id, current, targetName, completed, err)
		}
	}

	currentLive := live
	currentLive.State = current
	if err := s.applyBackendClaim(ctx, id, currentLive, me, opts, nextPath); err != nil {
		var pce *source.PartialClaimError
		if errors.As(err, &pce) {
			pce.StepIndex += len(completed)
			pce.TotalSteps += len(completed)
			pce.Completed = append(slices.Clone(completed), pce.Completed...)
			if pce.CurrentStatus == "" {
				pce.CurrentStatus = current
			}
			return source.ClaimPath{}, pce
		}
		return source.ClaimPath{}, err
	}

	allSteps := make([]source.ClaimStep, 0, len(completed)+len(nextPath.Steps))
	allSteps = append(allSteps, completed...)
	allSteps = append(allSteps, nextPath.Steps...)
	target := nextPath.Target
	if target == "" {
		target = targetStatus
	}
	return source.ClaimPath{
		Start:  live.State,
		Target: target,
		Steps:  allSteps,
	}, nil
}

func partialStepError(id string, failed source.ClaimStep, current string, completed []source.ClaimStep, remaining int, err error) *source.PartialClaimError {
	return &source.PartialClaimError{
		ItemID:        id,
		FailedStep:    failed,
		StepIndex:     len(completed) + 1,
		TotalSteps:    len(completed) + remaining,
		Completed:     slices.Clone(completed),
		CurrentStatus: current,
		Err:           err,
	}
}

func partialExploreError(id, current, target string, completed []source.ClaimStep, err error) *source.PartialClaimError {
	return &source.PartialClaimError{
		ItemID:        id,
		FailedStep:    source.ClaimStep{From: current, To: target},
		StepIndex:     len(completed) + 1,
		TotalSteps:    len(completed) + 1,
		Completed:     slices.Clone(completed),
		CurrentStatus: current,
		Err:           err,
	}
}

func (s *Starter) expectedClaimStatus(id string, path source.ClaimPath) string {
	if path.Target != "" {
		return path.Target
	}
	claim := s.effectiveClaim()
	status, _, _ := claim.TargetForProject(source.ProjectKey(id))
	return status
}

func (s *Starter) applyBackendClaim(ctx context.Context, id string, live source.Item, me string, opts Options, path source.ClaimPath) error {
	claim := s.effectiveClaim()
	targetStatus, targetTransition, mapped := claim.TargetForProject(source.ProjectKey(id))
	if s.Cfg.Claim.IsZero() && !opts.ForceTakeOwnership && !mapped && len(path.Steps) == 0 {
		return s.Src.Claim(ctx, id) //nolint:wrapcheck // propagate context cancellation
	}
	assign := claim.Assign
	markInProgress := claim.MarkInProgress
	createLabel := claim.CreateLabel
	claimOpts := source.ClaimOptions{
		Assign:           &assign,
		MarkInProgress:   &markInProgress,
		CreateLabel:      &createLabel,
		TargetStatus:     targetStatus,
		TargetTransition: targetTransition,
		Steps:            path.Steps,
	}
	if opts.ForceTakeOwnership && live.Assignee != "" && !strings.EqualFold(live.Assignee, me) {
		claimOpts.RemoveAssignees = []string{live.Assignee}
	}
	return s.Src.ClaimWithOptions(ctx, id, claimOpts) //nolint:wrapcheck // propagate context cancellation
}

func trackerChanged(cfg config.Source, kind string, before, after source.Item) bool {
	if before.State != after.State || before.Assignee != after.Assignee {
		return true
	}
	claim := effectiveClaimFor(cfg, kind)
	if claim.Label != "" {
		return !slices.Contains(before.Labels, claim.Label) && slices.Contains(after.Labels, claim.Label)
	}
	return false
}

func claimKeptOutcome(id string, err error) Outcome {
	return Outcome{
		ID:       id,
		Status:   OutcomeFailedClaimKept,
		Reason:   err.Error(),
		NextStep: fmt.Sprintf("fix and re-run with --force, or factory release %s", id),
		ExitCode: ExitClaimKept,
	}
}

// stashCount reads the checkout's stash length. A remote lane's checkout is
// on another machine, so nothing is recorded and verify skips that check.
func (s *Starter) stashCount(ctx context.Context, id string) (*int, error) {
	if s.Machine != "" {
		return nil, nil
	}
	if s.Stash == nil {
		return nil, claimed(id, errors.New("start: expected a stash count function, found nil"))
	}
	stashed, err := s.Stash(ctx, s.Cfg.Cwd)
	if err != nil {
		return nil, claimed(id, fmt.Errorf("stash count: %w", err))
	}
	return &stashed, nil
}

// recheck applies the live ready/safety rules after Get.
// --force skips queue checks but still enforces done, require_leaf,
// require_unblocked, ownership_rule, and in_progress_rule.
func (s *Starter) recheck(ctx context.Context, id string, live source.Item, snap ready.Snapshot, opts Options, ownClaim bool) error {
	liveSnap, err := s.withStoreApproval(ctx, id, withLiveItem(snap, live))
	if err != nil {
		return err
	}
	if opts.Force {
		if err := checkSafety(id, live, liveSnap, s.Cfg, s.Kind, opts, ownClaim); err != nil {
			return staleMirrorError{err: err}
		}
	} else {
		part, err := readyFailureForStart(live, liveSnap, s.Cfg, s.Kind, opts, ownClaim)
		if err != nil {
			return err
		}
		if part != "" {
			return staleMirrorError{err: fmt.Errorf("start %s: %s", id, part)}
		}
	}
	claim := s.effectiveClaim()
	if !opts.ForceTakeOwnership && !ownClaim && claim.Nickname != "" && isInProgress(live, claim, s.Kind) {
		if err := checkNicknameComment(ctx, s.Src, id, claim); err != nil {
			return err
		}
	}
	return nil
}

func (s *Starter) persistLiveItem(ctx context.Context, live source.Item) {
	if s.Store == nil {
		return
	}
	srcName := s.sourceKey()
	if srcName == "" {
		return
	}
	item := live
	if item.Source == "" {
		item.Source = srcName
	}
	if item.Source != srcName {
		return
	}
	if err := s.Store.UpsertItems(ctx, srcName, []source.Item{item}); err != nil {
		slog.Warn("persist refreshed item failed", "source", srcName, "id", item.ID, "err", err)
	}
}

func (s *Starter) withStoreApproval(ctx context.Context, id string, snap ready.Snapshot) (ready.Snapshot, error) {
	if s.Store == nil {
		return snap, nil
	}
	key := s.sourceKey()
	if key == "" {
		return snap, nil
	}
	approval, err := s.Store.Approval(ctx, key, id)
	if errors.Is(err, source.ErrNotFound) {
		return snap, nil
	}
	if err != nil {
		return snap, err //nolint:wrapcheck // propagate context cancellation
	}
	approvals := make(map[string]store.Approval, len(snap.Approvals)+1)
	for k, v := range snap.Approvals {
		approvals[k] = v
	}
	approvals[id] = approval
	snap.Approvals = approvals
	return snap, nil
}

func withLiveItem(snap ready.Snapshot, it source.Item) ready.Snapshot {
	items := make(map[string]source.Item, len(snap.Items)+1)
	for id, item := range snap.Items {
		items[id] = item
	}
	if _, already := snap.MirrorStates[it.ID]; !already {
		if prev, ok := snap.Items[it.ID]; ok && prev.State != "" && prev.State != it.State {
			mirrorStates := make(map[string]string, len(snap.MirrorStates)+1)
			for id, state := range snap.MirrorStates {
				mirrorStates[id] = state
			}
			mirrorStates[it.ID] = prev.State
			snap.MirrorStates = mirrorStates
		}
	}
	items[it.ID] = it
	snap.Items = items
	return snap
}

func (s *Starter) confirm(it source.Item, me, expectedStatus string) error {
	claim := s.effectiveClaim()
	if claim.Assign && it.Assignee != me {
		return fmt.Errorf("claim %s: expected assignee %q, found %q: %w", it.ID, me, it.Assignee, ErrLostRace)
	}
	if !claim.MarkInProgress {
		return nil
	}
	switch s.Kind {
	case "jira", "github":
		if expectedStatus != "" && it.State != expectedStatus {
			return fmt.Errorf("claim %s: expected status %q, found %q: %w", it.ID, expectedStatus, it.State, ErrLostRace)
		}
		if claim.Label != "" && !slices.Contains(it.Labels, claim.Label) {
			return fmt.Errorf("claim %s: expected label %q, found labels %q: %w", it.ID, claim.Label, it.Labels, ErrLostRace)
		}
		return nil
	default:
		return fmt.Errorf("start: expected kind jira or github, found %q", s.Kind)
	}
}

func claimed(id string, err error) error {
	return fmt.Errorf("%w; item is claimed; fix and re-run with --force, or factory release %s", err, id)
}
