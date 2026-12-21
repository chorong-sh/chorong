package syncer_test

import (
	"context"
	"path/filepath"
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
}

func (s *transitionsOnlySource) Transitions(ctx context.Context, id string) ([]source.Transition, error) {
	s.transitionsCalls++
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
