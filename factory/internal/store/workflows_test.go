package store_test

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/factory/internal/source"
	"github.com/chorong-sh/chorong/factory/internal/store"
)

func TestWorkflowTransitionsRoundTripAndPrune(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	prjTask := source.WorkflowKey{Project: "PRJ", Workflow: "Task"}
	opsTask := source.WorkflowKey{Project: "OPS", Workflow: "Task"}

	initial := map[source.WorkflowKey]source.WorkflowGraph{
		prjTask: {
			"To Do":    {{ID: "11", Name: "Select", To: "Selected"}},
			"Selected": {{ID: "21", Name: "Start", To: "In Progress"}},
		},
		opsTask: {
			"To Do": {{ID: "31", Name: "Doing", To: "Doing"}, {ID: "32", Name: "Close", To: "Closed", ToDone: true}},
		},
	}
	if err := st.ReplaceWorkflowTransitions(ctx, "jira:acme", initial, now); err != nil {
		t.Fatal(err)
	}
	got, err := st.WorkflowTransitions(ctx, "jira:acme")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, initial) {
		t.Fatalf("WorkflowTransitions() = %+v, want %+v", got, initial)
	}

	// Upsert updates one status without erasing others.
	update := map[source.WorkflowKey]source.WorkflowGraph{
		prjTask: {
			"To Do": {{ID: "12", Name: "Fast Start", To: "In Progress"}},
		},
	}
	if err := st.UpsertWorkflowTransitions(ctx, "jira:acme", update, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, err = st.WorkflowTransitions(ctx, "jira:acme")
	if err != nil {
		t.Fatal(err)
	}
	if len(got[prjTask]["Selected"]) != 1 || got[prjTask]["To Do"][0].ID != "12" {
		t.Fatalf("after upsert = %+v", got[prjTask])
	}

	// Prune removes unreferenced workflows only.
	if err := st.PruneWorkflowTransitions(ctx, "jira:acme", map[source.WorkflowKey]bool{prjTask: true}); err != nil {
		t.Fatal(err)
	}
	got, err = st.WorkflowTransitions(ctx, "jira:acme")
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := got[opsTask]; exists {
		t.Fatalf("expected opsTask to be pruned, got %+v", got)
	}
	if _, exists := got[prjTask]; !exists {
		t.Fatalf("expected prjTask to remain, got %+v", got)
	}
}

func TestWorkflowTransitionTimes(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	t0 := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	t1 := t0.Add(15 * time.Minute)
	prjTask := source.WorkflowKey{Project: "PRJ", Workflow: "Task"}
	opsTask := source.WorkflowKey{Project: "OPS", Workflow: "Task"}

	times, err := st.WorkflowTransitionTimes(ctx, "jira:acme")
	if err != nil {
		t.Fatal(err)
	}
	if len(times) != 0 {
		t.Fatalf("empty WorkflowTransitionTimes() = %+v, want empty", times)
	}

	initial := map[source.WorkflowKey]source.WorkflowGraph{
		prjTask: {
			"To Do":    {{ID: "11", Name: "Select", To: "Selected"}},
			"Selected": {{ID: "21", Name: "Start", To: "In Progress"}},
		},
		opsTask: {
			"To Do": {{ID: "31", Name: "Doing", To: "Doing"}},
		},
	}
	if err := st.UpsertWorkflowTransitions(ctx, "jira:acme", initial, t0); err != nil {
		t.Fatal(err)
	}

	// Updating only one status updates only its fetched_at timestamp.
	if err := st.UpsertWorkflowTransitions(ctx, "jira:acme", map[source.WorkflowKey]source.WorkflowGraph{
		prjTask: {"To Do": {{ID: "12", Name: "Fast", To: "In Progress"}}},
	}, t1); err != nil {
		t.Fatal(err)
	}

	times, err = st.WorkflowTransitionTimes(ctx, "jira:acme")
	if err != nil {
		t.Fatal(err)
	}
	if got := times[prjTask]["To Do"]; !got.Equal(t1) {
		t.Fatalf("PRJ/Task To Do fetched_at = %v, want %v", got, t1)
	}
	if got := times[prjTask]["Selected"]; !got.Equal(t0) {
		t.Fatalf("PRJ/Task Selected fetched_at = %v, want %v", got, t0)
	}
	if got := times[opsTask]["To Do"]; !got.Equal(t0) {
		t.Fatalf("OPS/Task To Do fetched_at = %v, want %v", got, t0)
	}

	if err := st.PruneWorkflowTransitions(ctx, "jira:acme", map[source.WorkflowKey]bool{prjTask: true}); err != nil {
		t.Fatal(err)
	}
	times, err = st.WorkflowTransitionTimes(ctx, "jira:acme")
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := times[opsTask]; exists {
		t.Fatalf("expected pruned opsTask to disappear from WorkflowTransitionTimes, got %+v", times)
	}
}

func TestClaimPathPreservedAcrossUpdates(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "factory.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	wantPath := []string{"To Do", "Selected", "In Progress"}
	if err := st.InsertClaim(ctx, store.Claim{
		Source:    "jira:acme",
		ID:        "PRJ-1",
		ClaimedAt: now,
		Machine:   "mac1",
		State:     store.Claimed,
		UpdatedAt: now,
		ClaimPath: wantPath,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateClaim(ctx, "jira:acme", "PRJ-1", now, store.Started, "", "tab-1", "ws-1"); err != nil {
		t.Fatal(err)
	}
	got, err := st.LatestClaim(ctx, "jira:acme", "PRJ-1")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.ClaimPath, wantPath) {
		t.Fatalf("ClaimPath = %v, want %v", got.ClaimPath, wantPath)
	}
}
