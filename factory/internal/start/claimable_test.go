package start

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/factory/internal/config"
	"github.com/chorong-sh/chorong/factory/internal/gate"
	"github.com/chorong-sh/chorong/factory/internal/source"
	"github.com/chorong-sh/chorong/factory/internal/source/fake"
	"github.com/chorong-sh/chorong/factory/internal/store"
)

func newWorkflowHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	it := h.src.inner.Items[h.id]
	it.Type = "Task"
	h.src.inner.Items[h.id] = it
	h.snap.Items[h.id] = it
	h.starter.Src = h.src.inner
	return h
}

func TestStartDirectTransitionWorksInOneStep(t *testing.T) {
	h := newWorkflowHarness(t)
	h.src.inner.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
		{Project: "PRJ", Workflow: "Task"}: {
			"To Do": {{ID: "11", Name: "Start", To: "In Progress"}},
		},
	}
	h.snap.Workflows = h.src.inner.Workflows

	if err := h.starter.Start(context.Background(), h.id, h.snap, gate.Result{OK: true}, Options{Apply: true}); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	steps := h.src.inner.AppliedTransitions[h.id]
	if len(steps) != 1 || steps[0].From != "To Do" || steps[0].To != "In Progress" {
		t.Fatalf("applied steps = %+v, want 1 direct step", steps)
	}
	if h.src.inner.Items[h.id].State != "In Progress" {
		t.Fatalf("state = %q, want In Progress", h.src.inner.Items[h.id].State)
	}
	claim, err := h.st.LatestClaim(context.Background(), "jira:acme", h.id)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(claim.ClaimPath, []string{"To Do", "In Progress"}) {
		t.Fatalf("claim.ClaimPath = %v", claim.ClaimPath)
	}
}

func TestStartMultiStepClaimFollowsAndRecordsBothSteps(t *testing.T) {
	h := newWorkflowHarness(t)
	h.src.inner.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
		{Project: "PRJ", Workflow: "Task"}: {
			"To Do":    {{ID: "11", Name: "Select", To: "Selected"}},
			"Selected": {{ID: "21", Name: "Start Work", To: "In Progress"}},
		},
	}
	h.snap.Workflows = h.src.inner.Workflows

	if err := h.starter.Start(context.Background(), h.id, h.snap, gate.Result{OK: true}, Options{Apply: true}); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	steps := h.src.inner.AppliedTransitions[h.id]
	if len(steps) != 2 || steps[0].To != "Selected" || steps[1].To != "In Progress" {
		t.Fatalf("applied steps = %+v, want To Do -> Selected -> In Progress", steps)
	}
	if h.src.inner.Items[h.id].State != "In Progress" {
		t.Fatalf("state = %q, want In Progress", h.src.inner.Items[h.id].State)
	}
	if !strings.Contains(h.out.String(), "claimed via: To Do -> Selected -> In Progress") {
		t.Fatalf("output missing claimed via:\n%s", h.out.String())
	}
	claim, err := h.st.LatestClaim(context.Background(), "jira:acme", h.id)
	if err != nil {
		t.Fatal(err)
	}
	wantPath := []string{"To Do", "Selected", "In Progress"}
	if !reflect.DeepEqual(claim.ClaimPath, wantPath) {
		t.Fatalf("claim.ClaimPath = %v, want %v", claim.ClaimPath, wantPath)
	}
	runs, err := h.st.Runs(context.Background(), 10)
	if err != nil || len(runs) == 0 {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	var detail struct {
		ClaimPath []string `json:"claim_path"`
	}
	if err := json.Unmarshal([]byte(runs[0].DetailJSON), &detail); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(detail.ClaimPath, wantPath) {
		t.Fatalf("run detail claim_path = %v, want %v", detail.ClaimPath, wantPath)
	}
}

func TestStartUnclaimableRefusesBeforeAnyWrite(t *testing.T) {
	for _, force := range []bool{false, true} {
		name := "normal"
		if force {
			name = "force"
		}
		t.Run(name, func(t *testing.T) {
			h := newWorkflowHarness(t)
			h.src.inner.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
				{Project: "PRJ", Workflow: "Task"}: {
					"To Do": {
						{ID: "11", Name: "Doing", To: "Doing"},
						{ID: "12", Name: "Close", To: "Closed", ToDone: true},
					},
					"Doing": {},
				},
			}
			h.snap.Workflows = h.src.inner.Workflows

			err := h.starter.Start(context.Background(), h.id, h.snap, gate.Result{OK: true}, Options{Apply: true, Force: force})
			if err == nil {
				t.Fatal("Start() = nil, want unclaimable error")
			}
			if !strings.Contains(err.Error(), "claimable: no transition to In Progress from To Do; available: Doing, Closed") {
				t.Fatalf("err = %v", err)
			}
			if h.src.inner.Items[h.id].State != "To Do" || h.src.inner.Items[h.id].Assignee != "" {
				t.Fatalf("item mutated on refusal: %+v", h.src.inner.Items[h.id])
			}
			for _, c := range h.src.inner.Calls {
				if c.Method == "Claim" || c.Method == "ClaimWithOptions" || c.Method == "PostClaimComment" {
					t.Fatalf("unexpected write call %s: %+v", c.Method, h.src.inner.Calls)
				}
			}
			if _, ok, err := h.st.ActiveClaim(context.Background(), "jira:acme", h.id); err != nil || ok {
				t.Fatalf("unexpected active claim: ok=%v err=%v", ok, err)
			}
		})
	}
}

func TestStartMultiStepPartialFailureReportsStepAndResultingStatus(t *testing.T) {
	h := newWorkflowHarness(t)
	h.src.inner.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
		{Project: "PRJ", Workflow: "Task"}: {
			"To Do":    {{ID: "11", Name: "Select", To: "Selected"}},
			"Selected": {{ID: "21", Name: "Start Work", To: "In Progress"}},
		},
	}
	h.snap.Workflows = h.src.inner.Workflows
	h.src.inner.FailOnTransition = func(_ string, step source.ClaimStep) error {
		if step.To == "In Progress" {
			return errors.New("permission denied")
		}
		return nil
	}

	err := h.starter.Start(context.Background(), h.id, h.snap, gate.Result{OK: true}, Options{Apply: true})
	if err == nil {
		t.Fatal("Start() = nil, want partial failure error")
	}
	if !strings.Contains(err.Error(), "step 2/2") || !strings.Contains(err.Error(), "Selected -> In Progress") ||
		!strings.Contains(err.Error(), `item left in status "Selected"`) {
		t.Fatalf("err = %v, want step 2/2 and resulting status Selected", err)
	}
	if h.src.inner.Items[h.id].State != "Selected" {
		t.Fatalf("tracker state = %q, want Selected", h.src.inner.Items[h.id].State)
	}
	if h.src.inner.Items[h.id].Assignee != "" {
		t.Fatalf("assignee = %q, want empty after transition failure", h.src.inner.Items[h.id].Assignee)
	}
	mirrored, err := h.st.Item(context.Background(), "jira:acme", h.id)
	if err != nil {
		t.Fatal(err)
	}
	if mirrored.State != "Selected" {
		t.Fatalf("mirrored state = %q, want Selected", mirrored.State)
	}
	if _, ok, err := h.st.ActiveClaim(context.Background(), "jira:acme", h.id); err != nil || ok {
		t.Fatalf("unexpected active claim after partial failure: ok=%v err=%v", ok, err)
	}
}

func TestStartPerProjectMappingClaimsMappedTransition(t *testing.T) {
	h := newWorkflowHarness(t)
	opsItem := h.src.inner.Items[h.id]
	opsItem.ID = "OPS-7"
	h.src.inner.Items["OPS-7"] = opsItem
	h.snap.Items["OPS-7"] = opsItem
	h.herdr.tab.Label = "OPS-7"
	h.src.inner.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
		{Project: "OPS", Workflow: "Task"}: {
			"To Do": {{ID: "31", Name: "Start Doing", To: "Doing"}},
		},
	}
	h.snap.Workflows = h.src.inner.Workflows
	h.starter.Cfg.Claim = config.Claim{
		RequireLeaf:      true,
		RequireUnblocked: true,
		Assign:           true,
		OwnershipRule:    config.OwnershipUnassignedOrMe,
		MarkInProgress:   true,
		InProgressRule:   config.InProgressBlock,
		Status:           "In Progress",
		Projects: map[string]config.ProjectClaim{
			"OPS": {Status: "Doing", Transition: "Start Doing"},
		},
	}

	if err := h.starter.Start(context.Background(), "OPS-7", h.snap, gate.Result{OK: true}, Options{Apply: true}); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if h.src.inner.Items["OPS-7"].State != "Doing" {
		t.Fatalf("state = %q, want Doing", h.src.inner.Items["OPS-7"].State)
	}
	if h.src.inner.Items["OPS-7"].Assignee != "ada" {
		t.Fatalf("assignee = %q, want ada", h.src.inner.Items["OPS-7"].Assignee)
	}
	claim, err := h.st.LatestClaim(context.Background(), "jira:acme", "OPS-7")
	if err != nil {
		t.Fatal(err)
	}
	if claim.State != store.Started {
		t.Fatalf("claim state = %s, want started", claim.State)
	}
}

func TestStartUnclaimableLiveDiffersFromMirrorNamesBothStatuses(t *testing.T) {
	for _, force := range []bool{false, true} {
		name := "normal"
		if force {
			name = "force"
		}
		t.Run(name, func(t *testing.T) {
			h := newWorkflowHarness(t)
			h.starter.Cfg.ReadyStatuses = []string{"To Do", "Not Started"}
			// Mirror says "To Do" (claimable in cached graph), while live is "Not Started"
			// with no transition path to "In Progress".
			live := h.src.inner.Items[h.id]
			live.State = "Not Started"
			h.src.inner.Items[h.id] = live

			h.src.inner.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
				{Project: "PRJ", Workflow: "Task"}: {
					"To Do": {{ID: "11", Name: "Start", To: "In Progress"}},
					"Not Started": {
						{ID: "12", Name: "Cancel", To: "Closed", ToDone: true},
					},
				},
			}
			h.snap.Workflows = h.src.inner.Workflows

			err := h.starter.Start(context.Background(), h.id, h.snap, gate.Result{OK: true}, Options{Apply: true, Force: force})
			if err == nil {
				t.Fatal("Start() = nil, want unclaimable error")
			}
			want := "claimable: no transition to In Progress from Not Started (mirror: To Do); available: Closed"
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %q, want substring %q", err.Error(), want)
			}
			for _, c := range h.src.inner.Calls {
				if c.Method == "Claim" || c.Method == "ClaimWithOptions" || c.Method == "PostClaimComment" {
					t.Fatalf("unexpected write call %s: %+v", c.Method, h.src.inner.Calls)
				}
			}
		})
	}
}

// transitionsOnlySource wraps *fake.Source and hides WorkflowReader so start
// behaves like Jira, which only exposes per-item live transitions.
type transitionsOnlySource struct {
	inner *fake.Source
}

func (s *transitionsOnlySource) Name() string { return s.inner.Name() }
func (s *transitionsOnlySource) Me(ctx context.Context) (string, error) {
	return s.inner.Me(ctx)
}

func (s *transitionsOnlySource) Sync(ctx context.Context, since time.Time) ([]source.Item, error) {
	return s.inner.Sync(ctx, since)
}

func (s *transitionsOnlySource) IDs(ctx context.Context) ([]string, error) {
	return s.inner.IDs(ctx)
}

func (s *transitionsOnlySource) Get(ctx context.Context, id string) (source.Item, error) {
	return s.inner.Get(ctx, id)
}

func (s *transitionsOnlySource) Claim(ctx context.Context, id string) error {
	return s.inner.Claim(ctx, id)
}

func (s *transitionsOnlySource) ClaimWithOptions(ctx context.Context, id string, opts source.ClaimOptions) error {
	return s.inner.ClaimWithOptions(ctx, id, opts)
}

func (s *transitionsOnlySource) PostClaimComment(ctx context.Context, id, body string) error {
	return s.inner.PostClaimComment(ctx, id, body)
}

func (s *transitionsOnlySource) LatestClaimComment(ctx context.Context, id string) (*source.ClaimComment, error) {
	return s.inner.LatestClaimComment(ctx, id)
}

func (s *transitionsOnlySource) Release(ctx context.Context, id string) error {
	return s.inner.Release(ctx, id)
}

func (s *transitionsOnlySource) Finish(ctx context.Context, id string) error {
	return s.inner.Finish(ctx, id)
}

func (s *transitionsOnlySource) Close(ctx context.Context, id, comment string) error {
	return s.inner.Close(ctx, id, comment)
}

func (s *transitionsOnlySource) Link(ctx context.Context, blocker, blocked string) error {
	return s.inner.Link(ctx, blocker, blocked)
}

func (s *transitionsOnlySource) Unlink(ctx context.Context, blocker, blocked string) error {
	return s.inner.Unlink(ctx, blocker, blocked)
}

func (s *transitionsOnlySource) Create(ctx context.Context, req source.CreateRequest) (string, error) {
	return s.inner.Create(ctx, req)
}

func (s *transitionsOnlySource) SetPriority(ctx context.Context, id string, rank int) error {
	return s.inner.SetPriority(ctx, id, rank)
}

func (s *transitionsOnlySource) Transitions(ctx context.Context, id string) ([]source.Transition, error) {
	return s.inner.Transitions(ctx, id)
}

func (s *transitionsOnlySource) ApplyTransition(ctx context.Context, id string, step source.ClaimStep) error {
	return s.inner.ApplyTransition(ctx, id, step)
}

func TestStartUnknownBeyondTakesStepOneReReadsAndReachesClaimStatus(t *testing.T) {
	h := newWorkflowHarness(t)
	h.starter.Cfg.ReadyStatuses = []string{"Not Started", "To Do"}
	it := h.src.inner.Items[h.id]
	it.Type = "Bug"
	it.State = "Not Started"
	h.src.inner.Items[h.id] = it
	h.snap.Items[h.id] = it

	// Tracker knows both steps, but cached snapshot only knows "Not Started"
	// (no open Bug sat in "To Do" during sync).
	h.src.inner.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
		{Project: "PRJ", Workflow: "Bug"}: {
			"Not Started": {{ID: "11", Name: "Valid", To: "To Do"}},
			"To Do":       {{ID: "55", Name: "Start", To: "In Progress"}},
		},
	}
	h.snap.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
		{Project: "PRJ", Workflow: "Bug"}: {
			"Not Started": {{ID: "11", Name: "Valid", To: "To Do"}},
		},
	}
	h.starter.Src = &transitionsOnlySource{inner: h.src.inner}

	if err := h.starter.Start(context.Background(), h.id, h.snap, gate.Result{OK: true}, Options{Apply: true}); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if h.src.inner.Items[h.id].State != "In Progress" {
		t.Fatalf("state = %q, want In Progress", h.src.inner.Items[h.id].State)
	}
	if h.src.inner.Items[h.id].Assignee != "ada" {
		t.Fatalf("assignee = %q, want ada", h.src.inner.Items[h.id].Assignee)
	}
	steps := h.src.inner.AppliedTransitions[h.id]
	if len(steps) != 2 || steps[0].From != "Not Started" || steps[0].To != "To Do" || steps[1].From != "To Do" || steps[1].To != "In Progress" {
		t.Fatalf("applied steps = %+v, want Not Started -> To Do -> In Progress", steps)
	}
	if !strings.Contains(h.out.String(), "claimed via: Not Started -> To Do -> In Progress") {
		t.Fatalf("output missing claimed via:\n%s", h.out.String())
	}
	claim, err := h.st.LatestClaim(context.Background(), "jira:acme", h.id)
	if err != nil {
		t.Fatal(err)
	}
	wantPath := []string{"Not Started", "To Do", "In Progress"}
	if !reflect.DeepEqual(claim.ClaimPath, wantPath) {
		t.Fatalf("claim.ClaimPath = %v, want %v", claim.ClaimPath, wantPath)
	}
	cached, err := h.st.WorkflowTransitions(context.Background(), "jira:acme")
	if err != nil {
		t.Fatal(err)
	}
	gotToDo := cached[source.WorkflowKey{Project: "PRJ", Workflow: "Bug"}]["To Do"]
	if len(gotToDo) != 1 || gotToDo[0].Name != "Start" || gotToDo[0].To != "In Progress" {
		t.Fatalf("cached graph missing learned To Do transitions: %+v", cached)
	}
}

func TestStartUnknownBeyondRefusesWhenReReadShowsNoPath(t *testing.T) {
	h := newWorkflowHarness(t)
	h.starter.Cfg.ReadyStatuses = []string{"Not Started", "To Do"}
	it := h.src.inner.Items[h.id]
	it.Type = "Bug"
	it.State = "Not Started"
	h.src.inner.Items[h.id] = it
	h.snap.Items[h.id] = it

	// After stepping into "To Do", live transitions only go back to "Not Started"
	// (already visited) or to terminal "Cancelled".
	h.src.inner.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
		{Project: "PRJ", Workflow: "Bug"}: {
			"Not Started": {{ID: "11", Name: "Valid", To: "To Do"}},
			"To Do": {
				{ID: "12", Name: "Back", To: "Not Started"},
				{ID: "13", Name: "Cancel", To: "Cancelled", ToDone: true},
			},
		},
	}
	h.snap.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
		{Project: "PRJ", Workflow: "Bug"}: {
			"Not Started": {{ID: "11", Name: "Valid", To: "To Do"}},
		},
	}
	h.starter.Src = &transitionsOnlySource{inner: h.src.inner}

	err := h.starter.Start(context.Background(), h.id, h.snap, gate.Result{OK: true}, Options{Apply: true})
	if err == nil {
		t.Fatal("Start() = nil, want partial refusal error")
	}
	var pce *source.PartialClaimError
	if !errors.As(err, &pce) {
		t.Fatalf("err = %v, want *source.PartialClaimError", err)
	}
	if pce.CurrentStatus != "To Do" || len(pce.Completed) != 1 {
		t.Fatalf("PartialClaimError = %+v", pce)
	}
	if !strings.Contains(err.Error(), `item left in status "To Do"`) {
		t.Fatalf("err = %q, want item left in status \"To Do\"", err.Error())
	}
	if h.src.inner.Items[h.id].State != "To Do" {
		t.Fatalf("tracker state = %q, want To Do", h.src.inner.Items[h.id].State)
	}
	if h.src.inner.Items[h.id].Assignee != "" {
		t.Fatalf("assignee = %q, want empty (no further write)", h.src.inner.Items[h.id].Assignee)
	}
	for _, c := range h.src.inner.Calls {
		if c.Method == "Claim" || c.Method == "ClaimWithOptions" || c.Method == "PostClaimComment" {
			t.Fatalf("unexpected write call %s after dead-end re-read: %+v", c.Method, h.src.inner.Calls)
		}
	}
	if _, ok, err := h.st.ActiveClaim(context.Background(), "jira:acme", h.id); err != nil || ok {
		t.Fatalf("unexpected active claim after refusal: ok=%v err=%v", ok, err)
	}
	mirrored, err := h.st.Item(context.Background(), "jira:acme", h.id)
	if err != nil {
		t.Fatal(err)
	}
	if mirrored.State != "To Do" {
		t.Fatalf("mirrored state = %q, want To Do", mirrored.State)
	}
	cached, err := h.st.WorkflowTransitions(context.Background(), "jira:acme")
	if err != nil {
		t.Fatal(err)
	}
	gotToDo := cached[source.WorkflowKey{Project: "PRJ", Workflow: "Bug"}]["To Do"]
	if len(gotToDo) != 2 {
		t.Fatalf("cached graph missing learned dead-end To Do transitions: %+v", cached)
	}
}

func TestStartPerTypeWorkflowShapesNoRegressions(t *testing.T) {
	t.Run("Project A sub-task claims in one step via direct Restart transition", func(t *testing.T) {
		h := newWorkflowHarness(t)
		h.starter.Cfg.ReadyStatuses = []string{"Not Started", "To Do"}
		it := h.src.inner.Items[h.id]
		it.ID = "PROJA-2"
		it.Type = "Sub-task"
		it.State = "Not Started"
		h.src.inner.Items[it.ID] = it
		h.snap.Items[it.ID] = it
		h.herdr.tab.Label = it.ID

		h.src.inner.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PROJA", Workflow: "Sub-task"}: {
				"Not Started": {{ID: "31", Name: "Restart", To: "In Progress"}},
			},
		}
		h.snap.Workflows = h.src.inner.Workflows
		h.starter.Src = &transitionsOnlySource{inner: h.src.inner}

		if err := h.starter.Start(context.Background(), it.ID, h.snap, gate.Result{OK: true}, Options{Apply: true}); err != nil {
			t.Fatalf("Start() error = %v", err)
		}
		steps := h.src.inner.AppliedTransitions[it.ID]
		if len(steps) != 1 || steps[0].Transition.Name != "Restart" || steps[0].To != "In Progress" {
			t.Fatalf("applied steps = %+v, want 1 Restart step", steps)
		}
		if h.src.inner.Items[it.ID].State != "In Progress" {
			t.Fatalf("state = %q, want In Progress", h.src.inner.Items[it.ID].State)
		}
	})

	t.Run("Project B task claims in one step with direct Start work and global any-status transition", func(t *testing.T) {
		h := newWorkflowHarness(t)
		h.starter.Cfg.ReadyStatuses = []string{"Not Started"}
		it := h.src.inner.Items[h.id]
		it.ID = "PROJB-1"
		it.Type = "Task"
		it.State = "Not Started"
		h.src.inner.Items[it.ID] = it
		h.snap.Items[it.ID] = it
		h.herdr.tab.Label = it.ID

		h.src.inner.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PROJB", Workflow: "Task"}: {
				"Not Started": {
					{ID: "11", Name: "Start work", To: "In Progress"},
					{ID: "21", Name: "In Progress", To: "In Progress"},
				},
			},
		}
		h.snap.Workflows = h.src.inner.Workflows
		h.starter.Src = &transitionsOnlySource{inner: h.src.inner}

		if err := h.starter.Start(context.Background(), it.ID, h.snap, gate.Result{OK: true}, Options{Apply: true}); err != nil {
			t.Fatalf("Start() error = %v", err)
		}
		steps := h.src.inner.AppliedTransitions[it.ID]
		if len(steps) != 1 || steps[0].To != "In Progress" {
			t.Fatalf("applied steps = %+v, want 1 direct step", steps)
		}
		if h.src.inner.Items[it.ID].State != "In Progress" {
			t.Fatalf("state = %q, want In Progress", h.src.inner.Items[it.ID].State)
		}
	})

	t.Run("three-step unknown chain learns each intermediate status and records full path", func(t *testing.T) {
		h := newWorkflowHarness(t)
		h.starter.Cfg.ReadyStatuses = []string{"Backlog", "Triage", "To Do"}
		h.starter.Cfg.Claim = config.Claim{
			RequireLeaf:          true,
			RequireUnblocked:     true,
			Assign:               true,
			OwnershipRule:        config.OwnershipUnassignedOrMe,
			MarkInProgress:       true,
			InProgressRule:       config.InProgressBlock,
			Status:               "In Progress",
			AllowedIntermediates: []string{"Triage", "To Do"},
		}
		it := h.src.inner.Items[h.id]
		it.Type = "Improvement"
		it.State = "Backlog"
		h.src.inner.Items[h.id] = it
		h.snap.Items[h.id] = it

		h.src.inner.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Improvement"}: {
				"Backlog": {{ID: "1", Name: "Triage", To: "Triage"}},
				"Triage":  {{ID: "2", Name: "Valid", To: "To Do"}},
				"To Do":   {{ID: "3", Name: "Start", To: "In Progress"}},
			},
		}
		h.snap.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Improvement"}: {
				"Backlog": {{ID: "1", Name: "Triage", To: "Triage"}},
			},
		}
		h.starter.Src = &transitionsOnlySource{inner: h.src.inner}

		if err := h.starter.Start(context.Background(), h.id, h.snap, gate.Result{OK: true}, Options{Apply: true}); err != nil {
			t.Fatalf("Start() error = %v", err)
		}
		wantPath := []string{"Backlog", "Triage", "To Do", "In Progress"}
		claim, err := h.st.LatestClaim(context.Background(), "jira:acme", h.id)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(claim.ClaimPath, wantPath) {
			t.Fatalf("claim.ClaimPath = %v, want %v", claim.ClaimPath, wantPath)
		}
		if !strings.Contains(h.out.String(), "claimed via: Backlog -> Triage -> To Do -> In Progress") {
			t.Fatalf("output missing full claimed via:\n%s", h.out.String())
		}
	})
}

func TestStartNeverStepsThroughMergedUnrelatedOrForbiddenStatus(t *testing.T) {
	t.Run("release-state merged listed before to-do steps through to-do only", func(t *testing.T) {
		h := newWorkflowHarness(t)
		h.starter.Cfg.ReadyStatuses = []string{"Not Started", "To Do"}
		it := h.src.inner.Items[h.id]
		it.Type = "Bug"
		it.State = "Not Started"
		h.src.inner.Items[h.id] = it
		h.snap.Items[h.id] = it

		h.src.inner.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Bug"}: {
				"Not Started": {
					{ID: "10", Name: "Merge Release", To: "Release Merged"},
					{ID: "11", Name: "Mark Invalid", To: "Invalid"},
					{ID: "12", Name: "Valid", To: "To Do"},
				},
				"To Do": {{ID: "55", Name: "Start", To: "In Progress"}},
			},
		}
		h.snap.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Bug"}: {
				"Not Started": h.src.inner.Workflows[source.WorkflowKey{Project: "PRJ", Workflow: "Bug"}]["Not Started"],
			},
		}
		h.starter.Src = &transitionsOnlySource{inner: h.src.inner}

		if err := h.starter.Start(context.Background(), h.id, h.snap, gate.Result{OK: true}, Options{Apply: true}); err != nil {
			t.Fatalf("Start() error = %v", err)
		}
		steps := h.src.inner.AppliedTransitions[h.id]
		if len(steps) != 2 || steps[0].To != "To Do" || steps[1].To != "In Progress" {
			t.Fatalf("applied steps = %+v, want Not Started -> To Do -> In Progress", steps)
		}
	})

	t.Run("configured never_traverse refuses before any write", func(t *testing.T) {
		h := newWorkflowHarness(t)
		h.starter.Cfg.ReadyStatuses = []string{"Not Started"}
		h.starter.Cfg.Claim = config.Claim{
			RequireLeaf:      true,
			RequireUnblocked: true,
			Assign:           true,
			OwnershipRule:    config.OwnershipUnassignedOrMe,
			MarkInProgress:   true,
			InProgressRule:   config.InProgressBlock,
			Status:           "In Progress",
			NeverTraverse:    []string{"To Do"},
		}
		it := h.src.inner.Items[h.id]
		it.Type = "Bug"
		it.State = "Not Started"
		h.src.inner.Items[h.id] = it
		h.snap.Items[h.id] = it

		h.src.inner.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Bug"}: {
				"Not Started": {{ID: "11", Name: "Valid", To: "To Do"}},
				"To Do":       {{ID: "55", Name: "Start", To: "In Progress"}},
			},
		}
		h.snap.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Bug"}: {
				"Not Started": {{ID: "11", Name: "Valid", To: "To Do"}},
			},
		}
		h.starter.Src = &transitionsOnlySource{inner: h.src.inner}

		err := h.starter.Start(context.Background(), h.id, h.snap, gate.Result{OK: true}, Options{Apply: true})
		if err == nil {
			t.Fatal("Start() = nil, want refusal")
		}
		if h.src.inner.Items[h.id].State != "Not Started" || len(h.src.inner.AppliedTransitions[h.id]) != 0 {
			t.Fatalf("item mutated on refusal: state=%q steps=%+v", h.src.inner.Items[h.id].State, h.src.inner.AppliedTransitions[h.id])
		}
	})

	t.Run("unrelated non-terminal status refuses before any write", func(t *testing.T) {
		for _, force := range []bool{false, true} {
			name := "normal"
			if force {
				name = "force"
			}
			t.Run(name, func(t *testing.T) {
				h := newWorkflowHarness(t)
				h.starter.Cfg.ReadyStatuses = []string{"Not Started"}
				it := h.src.inner.Items[h.id]
				it.Type = "Bug"
				it.State = "Not Started"
				h.src.inner.Items[h.id] = it
				h.snap.Items[h.id] = it

				h.src.inner.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
					{Project: "PRJ", Workflow: "Bug"}: {
						"Not Started": {{ID: "11", Name: "Hold", To: "On Hold"}},
					},
				}
				h.snap.Workflows = h.src.inner.Workflows
				h.starter.Src = &transitionsOnlySource{inner: h.src.inner}

				err := h.starter.Start(context.Background(), h.id, h.snap, gate.Result{OK: true}, Options{Apply: true, Force: force})
				if err == nil {
					t.Fatal("Start() = nil, want refusal")
				}
				if !strings.Contains(err.Error(), "available: On Hold") {
					t.Fatalf("err = %v, want available: On Hold", err)
				}
				if h.src.inner.Items[h.id].State != "Not Started" || len(h.src.inner.AppliedTransitions[h.id]) != 0 {
					t.Fatalf("item mutated on refusal: state=%q steps=%+v", h.src.inner.Items[h.id].State, h.src.inner.AppliedTransitions[h.id])
				}
			})
		}
	})

	t.Run("several unknown frontiers prefer one with known transitions to target", func(t *testing.T) {
		h := newWorkflowHarness(t)
		h.starter.Cfg.ReadyStatuses = []string{"Not Started", "To Do"}
		it := h.src.inner.Items[h.id]
		it.Type = "Bug"
		it.State = "Not Started"
		h.src.inner.Items[h.id] = it
		h.snap.Items[h.id] = it

		h.src.inner.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Bug"}: {
				"Not Started": {
					{ID: "11", Name: "Mark Ready", To: "Ready"},
					{ID: "12", Name: "Valid", To: "To Do"},
				},
				"To Do": {{ID: "55", Name: "Start", To: "In Progress"}},
			},
			{Project: "PRJ", Workflow: "Task"}: {
				"To Do": {{ID: "55", Name: "Start", To: "In Progress"}},
			},
		}
		h.snap.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Bug"}: {
				"Not Started": h.src.inner.Workflows[source.WorkflowKey{Project: "PRJ", Workflow: "Bug"}]["Not Started"],
			},
			{Project: "PRJ", Workflow: "Task"}: {
				"To Do": {{ID: "55", Name: "Start", To: "In Progress"}},
			},
		}
		h.starter.Src = &transitionsOnlySource{inner: h.src.inner}

		if err := h.starter.Start(context.Background(), h.id, h.snap, gate.Result{OK: true}, Options{Apply: true}); err != nil {
			t.Fatalf("Start() error = %v", err)
		}
		steps := h.src.inner.AppliedTransitions[h.id]
		if len(steps) != 2 || steps[0].To != "To Do" || steps[1].To != "In Progress" {
			t.Fatalf("applied steps = %+v, want Not Started -> To Do -> In Progress", steps)
		}
	})
}
