package syncer_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/factory/internal/source"
	"github.com/chorong-sh/chorong/factory/internal/source/fake"
	"github.com/chorong-sh/chorong/factory/internal/store"
	"github.com/chorong-sh/chorong/factory/internal/syncer"
)

type transitionsOnlySource struct {
	*fake.Source
	transitionsCalls int
	transitionsIDs   []string
	transitionsFn    func(ctx context.Context, id string) ([]source.Transition, error)
}

func (s *transitionsOnlySource) Transitions(ctx context.Context, id string) ([]source.Transition, error) {
	s.transitionsCalls++
	s.transitionsIDs = append(s.transitionsIDs, id)
	if s.transitionsFn != nil {
		return s.transitionsFn(ctx, id)
	}
	return s.Source.Transitions(ctx, id)
}

func TestSyncCachesWorkflowTransitionsPerProjectAndWorkflow(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	src := &fake.Source{
		SourceName: "jira:acme",
		Account:    "alice",
		Items: map[string]source.Item{
			"PRJ-1": {Source: "jira:acme", ID: "PRJ-1", Type: "Task", State: "To Do", Updated: now},
			"PRJ-2": {Source: "jira:acme", ID: "PRJ-2", Type: "Task", State: "To Do", Updated: now},
			"PRJ-3": {Source: "jira:acme", ID: "PRJ-3", Type: "Task", State: "Selected", Updated: now},
			"OPS-1": {Source: "jira:acme", ID: "OPS-1", Type: "Task", State: "To Do", Updated: now},
			"OPS-2": {Source: "jira:acme", ID: "OPS-2", Type: "Task", State: "To Do", Updated: now},
			"OPS-3": {Source: "jira:acme", ID: "OPS-3", Type: "Task", State: "Done", Done: true, Updated: now},
		},
		Workflows: map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Task"}: {
				"To Do":    {{ID: "11", Name: "Select", To: "Selected"}},
				"Selected": {{ID: "21", Name: "Start", To: "In Progress"}},
			},
			{Project: "OPS", Workflow: "Task"}: {
				"To Do": {{ID: "31", Name: "Doing", To: "Doing"}},
			},
		},
	}

	if _, err := syncer.Sync(ctx, st, map[string]source.Source{"jira:acme": src}, now, syncer.Options{Full: true}); err != nil {
		t.Fatal(err)
	}

	wfCalls := 0
	for _, c := range src.Calls {
		if c.Method == "WorkflowTransitions" {
			wfCalls++
		}
	}
	// 5 open items across 2 (project, workflow) pairs -> only 2 lookups.
	if wfCalls != 2 {
		t.Fatalf("WorkflowTransitions calls = %d, want 2 (%+v)", wfCalls, src.Calls)
	}

	cached, err := st.WorkflowTransitions(ctx, "jira:acme")
	if err != nil {
		t.Fatal(err)
	}
	if len(cached) != 2 {
		t.Fatalf("cached workflows = %d, want 2 (%+v)", len(cached), cached)
	}
	if len(cached[source.WorkflowKey{Project: "PRJ", Workflow: "Task"}]["Selected"]) != 1 {
		t.Fatalf("PRJ Selected transitions = %+v", cached[source.WorkflowKey{Project: "PRJ", Workflow: "Task"}])
	}
}

func TestSyncCachesPerStatusWhenOnlyTransitionReaderImplemented(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	base := &fake.Source{
		SourceName: "jira:acme",
		Account:    "alice",
		Items: map[string]source.Item{
			"PRJ-1": {Source: "jira:acme", ID: "PRJ-1", Type: "Task", State: "To Do", Updated: now},
			"PRJ-2": {Source: "jira:acme", ID: "PRJ-2", Type: "Task", State: "To Do", Updated: now},
			"PRJ-3": {Source: "jira:acme", ID: "PRJ-3", Type: "Task", State: "Selected", Updated: now},
		},
		Workflows: map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Task"}: {
				"To Do":    {{ID: "11", Name: "Select", To: "Selected"}},
				"Selected": {{ID: "21", Name: "Start", To: "In Progress"}},
			},
		},
	}
	wrapped := &transitionsOnlySource{Source: base}
	// Wrap so only TransitionReader (not WorkflowReader) is satisfied.
	src := &hideWorkflowReader{inner: wrapped}

	if _, err := syncer.Sync(ctx, st, map[string]source.Source{"jira:acme": src}, now, syncer.Options{Full: true}); err != nil {
		t.Fatal(err)
	}
	// 2 items in "To Do" + 1 item in "Selected" -> 2 Transitions calls total.
	if wrapped.transitionsCalls != 2 {
		t.Fatalf("Transitions calls = %d, want 2", wrapped.transitionsCalls)
	}
	cached, err := st.WorkflowTransitions(ctx, "jira:acme")
	if err != nil {
		t.Fatal(err)
	}
	g := cached[source.WorkflowKey{Project: "PRJ", Workflow: "Task"}]
	if len(g["To Do"]) != 1 || len(g["Selected"]) != 1 {
		t.Fatalf("cached graph = %+v", g)
	}
}

type hideWorkflowReader struct {
	inner *transitionsOnlySource
}

func (h *hideWorkflowReader) Name() string                           { return h.inner.Name() }
func (h *hideWorkflowReader) Me(ctx context.Context) (string, error) { return h.inner.Me(ctx) }
func (h *hideWorkflowReader) Sync(ctx context.Context, since time.Time) ([]source.Item, error) {
	return h.inner.Sync(ctx, since)
}
func (h *hideWorkflowReader) IDs(ctx context.Context) ([]string, error) { return h.inner.IDs(ctx) }
func (h *hideWorkflowReader) Get(ctx context.Context, id string) (source.Item, error) {
	return h.inner.Get(ctx, id)
}

func (h *hideWorkflowReader) Claim(ctx context.Context, id string) error {
	return h.inner.Claim(ctx, id)
}

func (h *hideWorkflowReader) ClaimWithOptions(ctx context.Context, id string, opts source.ClaimOptions) error {
	return h.inner.ClaimWithOptions(ctx, id, opts)
}

func (h *hideWorkflowReader) PostClaimComment(ctx context.Context, id, body string) error {
	return h.inner.PostClaimComment(ctx, id, body)
}

func (h *hideWorkflowReader) LatestClaimComment(ctx context.Context, id string) (*source.ClaimComment, error) {
	return h.inner.LatestClaimComment(ctx, id)
}

func (h *hideWorkflowReader) Release(ctx context.Context, id string) error {
	return h.inner.Release(ctx, id)
}

func (h *hideWorkflowReader) Finish(ctx context.Context, id string) error {
	return h.inner.Finish(ctx, id)
}

func (h *hideWorkflowReader) Close(ctx context.Context, id, comment string) error {
	return h.inner.Close(ctx, id, comment)
}

func (h *hideWorkflowReader) Link(ctx context.Context, blocker, blocked string) error {
	return h.inner.Link(ctx, blocker, blocked)
}

func (h *hideWorkflowReader) Unlink(ctx context.Context, blocker, blocked string) error {
	return h.inner.Unlink(ctx, blocker, blocked)
}

func (h *hideWorkflowReader) Create(ctx context.Context, req source.CreateRequest) (string, error) {
	return h.inner.Create(ctx, req)
}

func (h *hideWorkflowReader) SetPriority(ctx context.Context, id string, rank int) error {
	return h.inner.SetPriority(ctx, id, rank)
}

func (h *hideWorkflowReader) Transitions(ctx context.Context, id string) ([]source.Transition, error) {
	return h.inner.Transitions(ctx, id)
}

func captureSyncerLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestSyncSurvivesSlowTransitionsCallAndKeepsOldCache(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	wk := source.WorkflowKey{Project: "PRJ", Workflow: "Task"}
	oldToDo := []source.Transition{{ID: "11", Name: "Old Select", To: "Selected"}}
	if err := st.UpsertWorkflowTransitions(ctx, "jira:acme", map[source.WorkflowKey]source.WorkflowGraph{
		wk: {
			"To Do":    oldToDo,
			"Selected": {{ID: "20", Name: "Old Start", To: "In Progress"}},
		},
	}, t0); err != nil {
		t.Fatal(err)
	}

	t1 := t0.Add(2 * time.Hour)
	base := &fake.Source{
		SourceName: "jira:acme",
		Account:    "alice",
		Items: map[string]source.Item{
			"PRJ-1": {Source: "jira:acme", ID: "PRJ-1", Type: "Task", State: "To Do", Updated: t1},
			"PRJ-2": {Source: "jira:acme", ID: "PRJ-2", Type: "Task", State: "Selected", Updated: t1},
		},
		Workflows: map[source.WorkflowKey]source.WorkflowGraph{
			wk: {
				"To Do":    {{ID: "12", Name: "New Select", To: "Selected"}},
				"Selected": {{ID: "21", Name: "New Start", To: "In Progress"}},
			},
		},
	}
	wrapped := &transitionsOnlySource{
		Source: base,
		transitionsFn: func(callCtx context.Context, id string) ([]source.Transition, error) {
			if id == "PRJ-1" {
				<-callCtx.Done()
				return nil, callCtx.Err()
			}
			return base.Transitions(callCtx, id)
		},
	}
	src := &hideWorkflowReader{inner: wrapped}
	logs := captureSyncerLogs(t)

	results, err := syncer.Sync(ctx, st, map[string]source.Source{"jira:acme": src}, t1, syncer.Options{
		Full:               true,
		TransitionsTimeout: map[string]time.Duration{"jira:acme": 40 * time.Millisecond},
		TransitionsMaxAge:  map[string]time.Duration{"jira:acme": time.Hour},
	})
	if err != nil {
		t.Fatalf("Sync() error = %v, want nil", err)
	}
	if ctx.Err() != nil {
		t.Fatalf("parent sync context expired: %v", ctx.Err())
	}
	if len(results) != 1 || results[0].Err != nil {
		t.Fatalf("results = %+v, want success", results)
	}
	if !strings.Contains(logs.String(), "PRJ-1") {
		t.Fatalf("warning logs = %q, want item PRJ-1 named", logs.String())
	}

	cached, err := st.WorkflowTransitions(ctx, "jira:acme")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cached[wk]["To Do"], oldToDo) {
		t.Fatalf("cached To Do = %+v, want preserved old graph %+v", cached[wk]["To Do"], oldToDo)
	}
	if got := cached[wk]["Selected"]; len(got) != 1 || got[0].ID != "21" {
		t.Fatalf("cached Selected = %+v, want refreshed transition 21", got)
	}
}

func TestSyncRetriesTransientTransitionsFailureWithBackoff(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	wk := source.WorkflowKey{Project: "PRJ", Workflow: "Task"}
	base := &fake.Source{
		SourceName: "jira:acme",
		Account:    "alice",
		Items: map[string]source.Item{
			"PRJ-1": {Source: "jira:acme", ID: "PRJ-1", Type: "Task", State: "To Do", Updated: now},
		},
		Workflows: map[source.WorkflowKey]source.WorkflowGraph{
			wk: {
				"To Do": {{ID: "11", Name: "Start", To: "In Progress"}},
			},
		},
	}
	attempts := 0
	wrapped := &transitionsOnlySource{
		Source: base,
		transitionsFn: func(callCtx context.Context, id string) ([]source.Transition, error) {
			attempts++
			if attempts < 3 {
				return nil, errors.New("temporary 502")
			}
			return base.Transitions(callCtx, id)
		},
	}
	src := &hideWorkflowReader{inner: wrapped}

	var sleeps []time.Duration
	results, err := syncer.Sync(ctx, st, map[string]source.Source{"jira:acme": src}, now, syncer.Options{
		Full: true,
		Sleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		},
	})
	if err != nil || len(results) != 1 || results[0].Err != nil {
		t.Fatalf("Sync() = %+v, %v", results, err)
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
	if len(sleeps) != 2 || sleeps[0] <= 0 || sleeps[1] <= sleeps[0] {
		t.Fatalf("backoff sleeps = %v, want 2 increasing positive durations", sleeps)
	}
	cached, err := st.WorkflowTransitions(ctx, "jira:acme")
	if err != nil {
		t.Fatal(err)
	}
	if got := cached[wk]["To Do"]; len(got) != 1 || got[0].ID != "11" {
		t.Fatalf("cached To Do = %+v, want transition 11", got)
	}
}

func TestSyncStopsRetryingWhenPerCallTimeoutExpiresDuringBackoff(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	wk := source.WorkflowKey{Project: "PRJ", Workflow: "Task"}
	oldToDo := []source.Transition{{ID: "11", Name: "Old Select", To: "Selected"}}
	if err := st.UpsertWorkflowTransitions(ctx, "jira:acme", map[source.WorkflowKey]source.WorkflowGraph{
		wk: {"To Do": oldToDo},
	}, t0); err != nil {
		t.Fatal(err)
	}

	t1 := t0.Add(2 * time.Hour)
	base := &fake.Source{
		SourceName: "jira:acme",
		Account:    "alice",
		Items: map[string]source.Item{
			"PRJ-1": {Source: "jira:acme", ID: "PRJ-1", Type: "Task", State: "To Do", Updated: t1},
		},
		Workflows: map[source.WorkflowKey]source.WorkflowGraph{
			wk: {"To Do": {{ID: "12", Name: "New Select", To: "Selected"}}},
		},
	}
	attempts := 0
	wrapped := &transitionsOnlySource{
		Source: base,
		transitionsFn: func(_ context.Context, _ string) ([]source.Transition, error) {
			attempts++
			return nil, errors.New("temporary 503")
		},
	}
	src := &hideWorkflowReader{inner: wrapped}
	logs := captureSyncerLogs(t)

	// Per-call timeout (30ms) is shorter than the initial 200ms retry backoff,
	// so retry stops within the timeout, warns naming PRJ-1, and keeps old cache.
	results, err := syncer.Sync(ctx, st, map[string]source.Source{"jira:acme": src}, t1, syncer.Options{
		Full:               true,
		TransitionsTimeout: map[string]time.Duration{"jira:acme": 30 * time.Millisecond},
		TransitionsMaxAge:  map[string]time.Duration{"jira:acme": time.Hour},
	})
	if err != nil || len(results) != 1 || results[0].Err != nil {
		t.Fatalf("Sync() = %+v, %v", results, err)
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1 (backoff aborted by per-call timeout)", attempts)
	}
	if !strings.Contains(logs.String(), "PRJ-1") {
		t.Fatalf("logs = %q, want warning naming PRJ-1", logs.String())
	}
	cached, err := st.WorkflowTransitions(ctx, "jira:acme")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cached[wk]["To Do"], oldToDo) {
		t.Fatalf("cached To Do = %+v, want preserved %+v", cached[wk]["To Do"], oldToDo)
	}
}

func TestSyncHonorsConfiguredTransitionsTimeout(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	wk := source.WorkflowKey{Project: "PRJ", Workflow: "Task"}
	base := &fake.Source{
		SourceName: "jira:acme",
		Account:    "alice",
		Items: map[string]source.Item{
			"PRJ-1": {Source: "jira:acme", ID: "PRJ-1", Type: "Task", State: "To Do", Updated: now},
		},
		Workflows: map[source.WorkflowKey]source.WorkflowGraph{
			wk: {"To Do": {{ID: "11", Name: "Start", To: "In Progress"}}},
		},
	}
	var gotRemaining time.Duration
	var hasDeadline bool
	wrapped := &transitionsOnlySource{
		Source: base,
		transitionsFn: func(callCtx context.Context, id string) ([]source.Transition, error) {
			deadline, ok := callCtx.Deadline()
			hasDeadline = ok
			if ok {
				gotRemaining = time.Until(deadline)
			}
			return base.Transitions(callCtx, id)
		},
	}
	src := &hideWorkflowReader{inner: wrapped}

	configured := 1500 * time.Millisecond
	if _, err := syncer.Sync(ctx, st, map[string]source.Source{"jira:acme": src}, now, syncer.Options{
		Full:               true,
		TransitionsTimeout: map[string]time.Duration{"jira:acme": configured},
	}); err != nil {
		t.Fatal(err)
	}
	if !hasDeadline {
		t.Fatal("expected per-call context to carry a deadline")
	}
	if gotRemaining <= 0 || gotRemaining > configured+50*time.Millisecond {
		t.Fatalf("per-call deadline remaining = %v, want <= %v", gotRemaining, configured)
	}
}

func TestSyncReusesFreshWorkflowTransitionsAndFetchesNewOrStale(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	wk := source.WorkflowKey{Project: "PRJ", Workflow: "Task"}
	base := &fake.Source{
		SourceName: "jira:acme",
		Account:    "alice",
		Items: map[string]source.Item{
			"PRJ-1": {Source: "jira:acme", ID: "PRJ-1", Type: "Task", State: "To Do", Updated: t0},
			"PRJ-2": {Source: "jira:acme", ID: "PRJ-2", Type: "Task", State: "Selected", Updated: t0},
		},
		Workflows: map[source.WorkflowKey]source.WorkflowGraph{
			wk: {
				"To Do":    {{ID: "11", Name: "Select", To: "Selected"}},
				"Selected": {{ID: "21", Name: "Start", To: "In Progress"}},
				"Blocked":  {{ID: "31", Name: "Resume", To: "In Progress"}},
			},
		},
	}
	wrapped := &transitionsOnlySource{Source: base}
	src := &hideWorkflowReader{inner: wrapped}
	opts := syncer.Options{
		FullSyncEvery:     24 * time.Hour,
		TransitionsMaxAge: map[string]time.Duration{"jira:acme": time.Hour},
	}

	// 1. Initial sync fetches both statuses.
	if _, err := syncer.Sync(ctx, st, map[string]source.Source{"jira:acme": src}, t0, opts); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(wrapped.transitionsIDs, []string{"PRJ-2", "PRJ-1"}) {
		t.Fatalf("initial Transitions IDs = %v, want [PRJ-2 PRJ-1]", wrapped.transitionsIDs)
	}

	// 2. Sync within max_age makes zero transition calls.
	wrapped.transitionsIDs = nil
	if _, err := syncer.Sync(ctx, st, map[string]source.Source{"jira:acme": src}, t0.Add(30*time.Minute), opts); err != nil {
		t.Fatal(err)
	}
	if len(wrapped.transitionsIDs) != 0 {
		t.Fatalf("fresh sync Transitions IDs = %v, want none", wrapped.transitionsIDs)
	}

	// 3. New status appears -> fetches only the new status.
	tNew := t0.Add(40 * time.Minute)
	base.Items["PRJ-3"] = source.Item{Source: "jira:acme", ID: "PRJ-3", Type: "Task", State: "Blocked", Updated: tNew}
	wrapped.transitionsIDs = nil
	if _, err := syncer.Sync(ctx, st, map[string]source.Source{"jira:acme": src}, tNew, opts); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(wrapped.transitionsIDs, []string{"PRJ-3"}) {
		t.Fatalf("new-status sync Transitions IDs = %v, want [PRJ-3]", wrapped.transitionsIDs)
	}

	// 4. Past max_age for original statuses (65m >= 1h) while Blocked is still fresh (25m < 1h).
	tStale := t0.Add(65 * time.Minute)
	wrapped.transitionsIDs = nil
	if _, err := syncer.Sync(ctx, st, map[string]source.Source{"jira:acme": src}, tStale, opts); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(wrapped.transitionsIDs, []string{"PRJ-2", "PRJ-1"}) {
		t.Fatalf("stale sync Transitions IDs = %v, want [PRJ-2 PRJ-1]", wrapped.transitionsIDs)
	}

	// 5. Explicit max_age = 0 refetches all statuses every sync.
	wrapped.transitionsIDs = nil
	zeroOpts := syncer.Options{
		FullSyncEvery:     24 * time.Hour,
		TransitionsMaxAge: map[string]time.Duration{"jira:acme": 0},
	}
	if _, err := syncer.Sync(ctx, st, map[string]source.Source{"jira:acme": src}, tStale.Add(time.Minute), zeroOpts); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(wrapped.transitionsIDs, []string{"PRJ-3", "PRJ-2", "PRJ-1"}) {
		t.Fatalf("zero max_age sync Transitions IDs = %v, want [PRJ-3 PRJ-2 PRJ-1]", wrapped.transitionsIDs)
	}
}

type workflowReaderHookSource struct {
	*fake.Source
	workflowFn       func(ctx context.Context, project, workflow string) (source.WorkflowGraph, error)
	transitionsCalls int
}

func (s *workflowReaderHookSource) WorkflowTransitions(ctx context.Context, project, workflow string) (source.WorkflowGraph, error) {
	if s.workflowFn != nil {
		return s.workflowFn(ctx, project, workflow)
	}
	return s.Source.WorkflowTransitions(ctx, project, workflow)
}

func (s *workflowReaderHookSource) Transitions(ctx context.Context, id string) ([]source.Transition, error) {
	s.transitionsCalls++
	return s.Source.Transitions(ctx, id)
}

func TestSyncWorkflowReaderReusesFreshAndPreservesCacheOnTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	prjKey := source.WorkflowKey{Project: "PRJ", Workflow: "Task"}
	opsKey := source.WorkflowKey{Project: "OPS", Workflow: "Task"}
	oldPRJ := []source.Transition{{ID: "11", Name: "Old Select", To: "Selected"}}
	base := &fake.Source{
		SourceName: "jira:acme",
		Account:    "alice",
		Items: map[string]source.Item{
			"PRJ-1": {Source: "jira:acme", ID: "PRJ-1", Type: "Task", State: "To Do", Updated: t0},
			"OPS-1": {Source: "jira:acme", ID: "OPS-1", Type: "Task", State: "To Do", Updated: t0},
		},
		Workflows: map[source.WorkflowKey]source.WorkflowGraph{
			prjKey: {"To Do": oldPRJ},
			opsKey: {"To Do": {{ID: "31", Name: "Doing", To: "Doing"}}},
		},
	}

	var wfCalls []source.WorkflowKey
	hangPRJ := false
	src := &workflowReaderHookSource{
		Source: base,
		workflowFn: func(callCtx context.Context, project, workflow string) (source.WorkflowGraph, error) {
			wk := source.WorkflowKey{Project: project, Workflow: workflow}
			wfCalls = append(wfCalls, wk)
			if hangPRJ && wk == prjKey {
				<-callCtx.Done()
				return nil, callCtx.Err()
			}
			return base.WorkflowTransitions(callCtx, project, workflow)
		},
	}

	opts := syncer.Options{
		Full:               true,
		TransitionsTimeout: map[string]time.Duration{"jira:acme": 40 * time.Millisecond},
		TransitionsMaxAge:  map[string]time.Duration{"jira:acme": time.Hour},
	}

	// Initial sync caches both workflows.
	if _, err := syncer.Sync(ctx, st, map[string]source.Source{"jira:acme": src}, t0, opts); err != nil {
		t.Fatal(err)
	}
	if len(wfCalls) != 2 {
		t.Fatalf("initial WorkflowTransitions calls = %v, want 2", wfCalls)
	}

	// Fresh sync skips both workflows.
	wfCalls = nil
	if _, err := syncer.Sync(ctx, st, map[string]source.Source{"jira:acme": src}, t0.Add(30*time.Minute), opts); err != nil {
		t.Fatal(err)
	}
	if len(wfCalls) != 0 {
		t.Fatalf("fresh WorkflowTransitions calls = %v, want none", wfCalls)
	}

	// Stale sync where PRJ hangs preserves old PRJ graph, updates OPS, and does
	// not fall back to TransitionReader.
	hangPRJ = true
	base.Workflows[opsKey] = source.WorkflowGraph{"To Do": {{ID: "32", Name: "New Doing", To: "Doing"}}}
	wfCalls = nil
	logs := captureSyncerLogs(t)
	if _, err := syncer.Sync(ctx, st, map[string]source.Source{"jira:acme": src}, t0.Add(2*time.Hour), opts); err != nil {
		t.Fatalf("stale Sync() error = %v, want nil", err)
	}
	if src.transitionsCalls != 0 {
		t.Fatalf("Transitions fallback calls = %d, want 0", src.transitionsCalls)
	}
	if !strings.Contains(logs.String(), "PRJ") {
		t.Fatalf("logs = %q, want warning naming PRJ", logs.String())
	}
	cached, err := st.WorkflowTransitions(ctx, "jira:acme")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cached[prjKey]["To Do"], oldPRJ) {
		t.Fatalf("cached PRJ = %+v, want preserved %+v", cached[prjKey]["To Do"], oldPRJ)
	}
	if got := cached[opsKey]["To Do"]; len(got) != 1 || got[0].ID != "32" {
		t.Fatalf("cached OPS = %+v, want updated transition 32", got)
	}
}
