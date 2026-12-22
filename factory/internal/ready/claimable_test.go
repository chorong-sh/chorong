package ready

import (
	"testing"

	"github.com/chorong-sh/chorong/factory/internal/config"
	"github.com/chorong-sh/chorong/factory/internal/source"
)

func TestCheckClaimable(t *testing.T) {
	t.Parallel()

	t.Run("unclaimable project fails with available statuses", func(t *testing.T) {
		it, snap, cfg := jiraFixture()
		cfg.ClaimStatus = "In Progress"
		it.ID = "OPS-1"
		snap.Items = map[string]source.Item{it.ID: it}
		snap.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "OPS", Workflow: "Task"}: {
				"To Do": {
					{ID: "11", Name: "Start Doing", To: "Doing"},
					{ID: "12", Name: "Cancel", To: "Cancelled", ToDone: true},
				},
				"Doing": {},
			},
		}
		got := eval(t, it, snap, cfg, "jira")
		if got.Ready {
			t.Fatal("Ready = true, want false")
		}
		assertRule(t, got, RuleClaimable, false, "no transition to In Progress from To Do; available: Doing, Cancelled")
		open, blocked, notEligible := Classify(got)
		if open != 1 || blocked != 0 || notEligible != 1 {
			t.Fatalf("Classify = (%d, %d, %d), want (1, 0, 1)", open, blocked, notEligible)
		}
	})

	t.Run("mapped project with status is claimable", func(t *testing.T) {
		it, snap, cfg := jiraFixture()
		it.ID = "OPS-1"
		snap.Items = map[string]source.Item{it.ID: it}
		cfg.Claim = config.Claim{
			MarkInProgress: true,
			Status:         "In Progress",
			Projects: map[string]config.ProjectClaim{
				"OPS": {Status: "Doing"},
			},
		}
		snap.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "OPS", Workflow: "Task"}: {
				"To Do": {{ID: "11", Name: "Start Doing", To: "Doing"}},
			},
		}
		got := eval(t, it, snap, cfg, "jira")
		if !got.Ready {
			t.Fatalf("Ready = false, checks = %+v", got.Checks)
		}
		assertRule(t, got, RuleClaimable, true, "")
	})

	t.Run("mapped project with transition only is claimable", func(t *testing.T) {
		it, snap, cfg := jiraFixture()
		it.ID = "OPS-1"
		snap.Items = map[string]source.Item{it.ID: it}
		cfg.Claim = config.Claim{
			MarkInProgress: true,
			Status:         "In Progress",
			Projects: map[string]config.ProjectClaim{
				"OPS": {Transition: "Start Doing"},
			},
		}
		snap.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "OPS", Workflow: "Task"}: {
				"To Do": {{ID: "11", Name: "Start Doing", To: "Doing"}},
			},
		}
		got := eval(t, it, snap, cfg, "jira")
		if !got.Ready {
			t.Fatalf("Ready = false, checks = %+v", got.Checks)
		}
		assertRule(t, got, RuleClaimable, true, "")
	})

	t.Run("two-step forward path is claimable and shows path in detail", func(t *testing.T) {
		it, snap, cfg := jiraFixture()
		cfg.ClaimStatus = "In Progress"
		snap.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Task"}: {
				"To Do":    {{ID: "11", Name: "Select", To: "Selected"}},
				"Selected": {{ID: "21", Name: "Start", To: "In Progress"}},
			},
		}
		got := eval(t, it, snap, cfg, "jira")
		if !got.Ready {
			t.Fatalf("Ready = false, checks = %+v", got.Checks)
		}
		assertRule(t, got, RuleClaimable, true, "To Do -> Selected -> In Progress")
	})

	t.Run("path only through done or rejected is not claimable", func(t *testing.T) {
		it, snap, cfg := jiraFixture()
		cfg.ClaimStatus = "In Progress"
		snap.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Task"}: {
				"To Do":    {{ID: "11", Name: "Reject", To: "Rejected"}},
				"Rejected": {{ID: "21", Name: "Reopen", To: "In Progress"}},
			},
		}
		got := eval(t, it, snap, cfg, "jira")
		if got.Ready {
			t.Fatal("Ready = true, want false")
		}
		assertRule(t, got, RuleClaimable, false, "no transition to In Progress from To Do; available: Rejected")
	})

	t.Run("mirror status differing from live status is included in detail", func(t *testing.T) {
		it, snap, cfg := jiraFixture()
		cfg.ClaimStatus = "In Progress"
		it.State = "Not Started"
		snap.MirrorStates = map[string]string{it.ID: "To Do"}
		snap.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Task"}: {
				"Not Started": {{ID: "11", Name: "Cancel", To: "Cancelled", ToDone: true}},
			},
		}
		c := CheckClaimable(it, snap, cfg)
		if c.Pass {
			t.Fatal("CheckClaimable passed, want false")
		}
		want := "no transition to In Progress from Not Started (mirror: To Do); available: Cancelled"
		if c.Detail != want {
			t.Fatalf("Detail = %q, want %q", c.Detail, want)
		}
	})

	t.Run("forward edge to status with unknown transitions passes as unknown beyond", func(t *testing.T) {
		it, snap, cfg := jiraFixture()
		cfg.ClaimStatus = "In Progress"
		cfg.ReadyStatuses = []string{"Not Started", "To Do"}
		it.State = "Not Started"
		it.Type = "Bug"
		snap.Items = map[string]source.Item{it.ID: it}
		snap.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Bug"}: {
				"Not Started": {
					{ID: "11", Name: "Valid", To: "To Do"},
					{ID: "12", Name: "Close", To: "Closed", ToDone: true},
				},
			},
		}
		got := eval(t, it, snap, cfg, "jira")
		if !got.Ready {
			t.Fatalf("Ready = false, checks = %+v", got.Checks)
		}
		assertRule(t, got, RuleClaimable, true, "unknown beyond To Do")
	})

	t.Run("forward edge to status with known dead-end transitions fails", func(t *testing.T) {
		it, snap, cfg := jiraFixture()
		cfg.ClaimStatus = "In Progress"
		cfg.ReadyStatuses = []string{"Not Started", "To Do"}
		it.State = "Not Started"
		it.Type = "Bug"
		snap.Items = map[string]source.Item{it.ID: it}
		snap.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Bug"}: {
				"Not Started": {{ID: "11", Name: "Valid", To: "To Do"}},
				"To Do":       {{ID: "12", Name: "Cancel", To: "Cancelled", ToDone: true}},
			},
		}
		got := eval(t, it, snap, cfg, "jira")
		if got.Ready {
			t.Fatal("Ready = true, want false")
		}
		assertRule(t, got, RuleClaimable, false, "no transition to In Progress from Not Started; available: To Do, Cancelled")
	})

	t.Run("release-state merged status before to-do picks to-do", func(t *testing.T) {
		it, snap, cfg := jiraFixture()
		cfg.ClaimStatus = "In Progress"
		cfg.ReadyStatuses = []string{"Not Started", "To Do"}
		it.State = "Not Started"
		it.Type = "Bug"
		snap.Items = map[string]source.Item{it.ID: it}
		snap.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Bug"}: {
				"Not Started": {
					{ID: "10", Name: "Merge", To: "Release Merged"},
					{ID: "11", Name: "Valid", To: "To Do"},
				},
			},
		}
		got := eval(t, it, snap, cfg, "jira")
		if !got.Ready {
			t.Fatalf("Ready = false, checks = %+v", got.Checks)
		}
		assertRule(t, got, RuleClaimable, true, "unknown beyond To Do")
	})

	t.Run("unrelated non-terminal status fails claimable", func(t *testing.T) {
		it, snap, cfg := jiraFixture()
		cfg.ClaimStatus = "In Progress"
		cfg.ReadyStatuses = []string{"Not Started"}
		it.State = "Not Started"
		it.Type = "Bug"
		snap.Items = map[string]source.Item{it.ID: it}
		snap.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Bug"}: {
				"Not Started": {{ID: "11", Name: "Hold", To: "On Hold"}},
			},
		}
		got := eval(t, it, snap, cfg, "jira")
		if got.Ready {
			t.Fatal("Ready = true, want false")
		}
		assertRule(t, got, RuleClaimable, false, "no transition to In Progress from Not Started; available: On Hold")
	})

	t.Run("configured never_traverse skips even sole unknown frontier", func(t *testing.T) {
		it, snap, cfg := jiraFixture()
		cfg.ReadyStatuses = []string{"Not Started"}
		cfg.Claim = config.Claim{
			MarkInProgress: true,
			Status:         "In Progress",
			NeverTraverse:  []string{"To Do"},
		}
		it.State = "Not Started"
		it.Type = "Bug"
		snap.Items = map[string]source.Item{it.ID: it}
		snap.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Bug"}: {
				"Not Started": {{ID: "11", Name: "Valid", To: "To Do"}},
			},
		}
		got := eval(t, it, snap, cfg, "jira")
		if got.Ready {
			t.Fatal("Ready = true, want false")
		}
		assertRule(t, got, RuleClaimable, false, "no transition to In Progress from Not Started; available: To Do")
	})

	t.Run("multiple unknown frontiers pick one with known transitions to target in sibling workflow", func(t *testing.T) {
		it, snap, cfg := jiraFixture()
		cfg.ClaimStatus = "In Progress"
		cfg.ReadyStatuses = []string{"Not Started"}
		it.State = "Not Started"
		it.Type = "Bug"
		snap.Items = map[string]source.Item{it.ID: it}
		snap.Workflows = map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Bug"}: {
				"Not Started": {
					{ID: "11", Name: "Mark Ready", To: "Ready"},
					{ID: "12", Name: "Valid", To: "To Do"},
				},
			},
			{Project: "PRJ", Workflow: "Task"}: {
				"To Do": {{ID: "55", Name: "Start", To: "In Progress"}},
			},
		}
		got := eval(t, it, snap, cfg, "jira")
		if !got.Ready {
			t.Fatalf("Ready = false, checks = %+v", got.Checks)
		}
		assertRule(t, got, RuleClaimable, true, "unknown beyond To Do")
	})
}
