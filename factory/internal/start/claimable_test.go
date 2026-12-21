package start

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/chorong-sh/chorong/factory/internal/config"
	"github.com/chorong-sh/chorong/factory/internal/gate"
	"github.com/chorong-sh/chorong/factory/internal/source"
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
