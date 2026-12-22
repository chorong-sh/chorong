package source

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestProjectKey(t *testing.T) {
	tests := []struct {
		id   string
		want string
	}{
		{id: "PRJ-123", want: "PRJ"},
		{id: "OPS-1", want: "OPS"},
		{id: "MY_PROJ-42", want: "MY_PROJ"},
		{id: "acme/widgets#7", want: ""},
		{id: "my-org/my-repo#12", want: ""},
		{id: "nohyphen", want: ""},
		{id: "-1", want: ""},
		{id: "PRJ-", want: ""},
		{id: "", want: ""},
	}
	for _, tc := range tests {
		if got := ProjectKey(tc.id); got != tc.want {
			t.Errorf("ProjectKey(%q) = %q, want %q", tc.id, got, tc.want)
		}
	}
}

func TestIsTerminalStatus(t *testing.T) {
	tests := []struct {
		name   string
		toDone bool
		want   bool
	}{
		{name: "To Do", want: false},
		{name: "Selected for Development", want: false},
		{name: "Not Started", want: false},
		{name: "In Progress", want: false},
		{name: "Done", want: true},
		{name: "Closed", want: true},
		{name: "Rejected", want: true},
		{name: "Cancelled", want: true},
		{name: "Canceled", want: true},
		{name: "Won't Do", want: true},
		{name: "Won't Fix", want: true},
		{name: "WontFix", want: true},
		{name: "Won't Implement", want: true},
		{name: "Closed - Duplicate", want: true},
		{name: "Merged", want: true},
		{name: "Release - Merged", want: true},
		{name: "Released", want: true},
		{name: "Released to Production", want: true},
		{name: "Invalid", want: true},
		{name: "Invalid Bug", want: true},
		{name: "Custom Final", toDone: true, want: true},
	}
	for _, tc := range tests {
		if got := IsTerminalStatus(tc.name, tc.toDone); got != tc.want {
			t.Errorf("IsTerminalStatus(%q, %v) = %v, want %v", tc.name, tc.toDone, got, tc.want)
		}
	}
}

func TestFindClaimPath(t *testing.T) {
	t.Run("already in target status", func(t *testing.T) {
		path, err := FindClaimPath("In Progress", "In Progress", "", WorkflowGraph{})
		if err != nil {
			t.Fatalf("FindClaimPath() error = %v", err)
		}
		if len(path.Steps) != 0 || path.Target != "In Progress" || path.Via() != "" {
			t.Fatalf("path = %+v", path)
		}
	})

	t.Run("direct transition in one step", func(t *testing.T) {
		graph := WorkflowGraph{
			"To Do": {
				{ID: "11", Name: "Start", To: "In Progress"},
				{ID: "21", Name: "Select", To: "Selected"},
			},
		}
		path, err := FindClaimPath("To Do", "In Progress", "", graph)
		if err != nil {
			t.Fatalf("FindClaimPath() error = %v", err)
		}
		if len(path.Steps) != 1 || path.Steps[0].Transition.ID != "11" {
			t.Fatalf("steps = %+v, want 1 step via 11", path.Steps)
		}
		if got := path.String(); got != "To Do -> In Progress" {
			t.Fatalf("String() = %q", got)
		}
	})

	t.Run("two-step shortest path", func(t *testing.T) {
		graph := WorkflowGraph{
			"To Do": {
				{ID: "11", Name: "Select", To: "Selected"},
				{ID: "12", Name: "Triage", To: "Triaged"},
			},
			"Selected": {
				{ID: "21", Name: "Start Work", To: "In Progress"},
			},
			"Triaged": {
				{ID: "31", Name: "Queue", To: "Queued"},
			},
			"Queued": {
				{ID: "41", Name: "Begin", To: "In Progress"},
			},
		}
		path, err := FindClaimPath("To Do", "In Progress", "", graph)
		if err != nil {
			t.Fatalf("FindClaimPath() error = %v", err)
		}
		wantStatuses := []string{"To Do", "Selected", "In Progress"}
		if !reflect.DeepEqual(path.Statuses(), wantStatuses) {
			t.Fatalf("Statuses() = %v, want %v", path.Statuses(), wantStatuses)
		}
		if got := path.Via(); got != "claimed via: To Do -> Selected -> In Progress" {
			t.Fatalf("Via() = %q", got)
		}
	})

	t.Run("skips done closed rejected intermediate statuses", func(t *testing.T) {
		graph := WorkflowGraph{
			"To Do": {
				{ID: "1", Name: "Close", To: "Closed"},
				{ID: "2", Name: "Reject", To: "Rejected"},
				{ID: "3", Name: "Finish", To: "Shipped", ToDone: true},
				{ID: "4", Name: "Select", To: "Selected"},
			},
			"Closed":   {{ID: "10", Name: "Reopen", To: "In Progress"}},
			"Rejected": {{ID: "20", Name: "Reopen", To: "In Progress"}},
			"Shipped":  {{ID: "30", Name: "Reopen", To: "In Progress"}},
			"Selected": {{ID: "40", Name: "Ready", To: "Ready"}},
			"Ready":    {{ID: "50", Name: "Start", To: "In Progress"}},
		}
		path, err := FindClaimPath("To Do", "In Progress", "", graph)
		if err != nil {
			t.Fatalf("FindClaimPath() error = %v", err)
		}
		wantStatuses := []string{"To Do", "Selected", "Ready", "In Progress"}
		if !reflect.DeepEqual(path.Statuses(), wantStatuses) {
			t.Fatalf("Statuses() = %v, want %v", path.Statuses(), wantStatuses)
		}
	})

	t.Run("only path through done is rejected", func(t *testing.T) {
		graph := WorkflowGraph{
			"To Do": {{ID: "1", Name: "Finish", To: "Done", ToDone: true}},
			"Done":  {{ID: "2", Name: "Reopen", To: "In Progress"}},
		}
		_, err := FindClaimPath("To Do", "In Progress", "", graph)
		var noPath *NoClaimPathError
		if !errors.As(err, &noPath) {
			t.Fatalf("err = %v, want *NoClaimPathError", err)
		}
		if want := "no transition to In Progress from To Do; available: Done"; err.Error() != want {
			t.Fatalf("err = %q, want %q", err.Error(), want)
		}
	})

	t.Run("cycle without target terminates and reports available", func(t *testing.T) {
		graph := WorkflowGraph{
			"To Do":    {{ID: "1", Name: "Select", To: "Selected"}},
			"Selected": {{ID: "2", Name: "Back", To: "To Do"}, {ID: "3", Name: "Doing", To: "Doing"}},
			"Doing":    {{ID: "4", Name: "Back", To: "Selected"}},
		}
		_, err := FindClaimPath("To Do", "In Progress", "", graph)
		var noPath *NoClaimPathError
		if !errors.As(err, &noPath) {
			t.Fatalf("err = %v, want *NoClaimPathError", err)
		}
		if !strings.Contains(err.Error(), "no transition to In Progress from To Do; available: Selected, Doing") {
			t.Fatalf("err = %q", err.Error())
		}
	})

	t.Run("transition-only target matches by name or id", func(t *testing.T) {
		graph := WorkflowGraph{
			"To Do": {
				{ID: "31", Name: "Begin Doing", To: "Doing"},
				{ID: "32", Name: "Cancel", To: "Cancelled", ToDone: true},
			},
		}
		path, err := FindClaimPath("To Do", "", "Begin Doing", graph)
		if err != nil {
			t.Fatalf("FindClaimPath() error = %v", err)
		}
		if path.Target != "Doing" || len(path.Steps) != 1 || path.Steps[0].Transition.ID != "31" {
			t.Fatalf("path = %+v", path)
		}
	})

	t.Run("no transitions at all reports available none", func(t *testing.T) {
		_, err := FindClaimPath("To Do", "In Progress", "", WorkflowGraph{})
		if err == nil || err.Error() != "no transition to In Progress from To Do; available: none" {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("forward edge to status absent from graph returns unknown-beyond path", func(t *testing.T) {
		graph := WorkflowGraph{
			"Not Started": {
				{ID: "11", Name: "Valid", To: "To Do"},
				{ID: "12", Name: "Close", To: "Closed", ToDone: true},
			},
		}
		path, err := FindClaimPath("Not Started", "In Progress", "", graph)
		if err != nil {
			t.Fatalf("FindClaimPath() error = %v", err)
		}
		if len(path.Steps) != 1 || path.Steps[0].To != "To Do" || path.Steps[0].Transition.Name != "Valid" {
			t.Fatalf("steps = %+v, want 1 step Not Started -> To Do", path.Steps)
		}
		if path.Target != "In Progress" {
			t.Fatalf("Target = %q, want In Progress", path.Target)
		}
		if path.UnknownBeyond != "To Do" {
			t.Fatalf("UnknownBeyond = %q, want To Do", path.UnknownBeyond)
		}
	})

	t.Run("known status with no forward path still fails", func(t *testing.T) {
		graph := WorkflowGraph{
			"Not Started": {{ID: "11", Name: "Valid", To: "To Do"}},
			"To Do": {
				{ID: "12", Name: "Back", To: "Not Started"},
				{ID: "13", Name: "Cancel", To: "Cancelled", ToDone: true},
			},
		}
		_, err := FindClaimPath("Not Started", "In Progress", "", graph)
		var noPath *NoClaimPathError
		if !errors.As(err, &noPath) {
			t.Fatalf("err = %v, want *NoClaimPathError", err)
		}
	})

	t.Run("FindClaimPathExcluding skips already-visited statuses", func(t *testing.T) {
		graph := WorkflowGraph{
			"Not Started": {
				{ID: "11", Name: "Hold", To: "On Hold"},
				{ID: "12", Name: "Valid", To: "To Do"},
			},
			"On Hold": {
				{ID: "21", Name: "Return", To: "Not Started"},
			},
		}
		_, err := FindClaimPathExcluding("On Hold", "In Progress", "", graph, map[string]bool{"Not Started": true})
		var noPath *NoClaimPathError
		if !errors.As(err, &noPath) {
			t.Fatalf("err = %v, want *NoClaimPathError (must not backtrack through visited Not Started)", err)
		}
	})

	t.Run("known path is preferred over unknown branch", func(t *testing.T) {
		graph := WorkflowGraph{
			"Not Started": {
				{ID: "11", Name: "Hold", To: "On Hold"},
				{ID: "12", Name: "Valid", To: "To Do"},
			},
			"To Do": {
				{ID: "21", Name: "Start", To: "In Progress"},
			},
		}
		path, err := FindClaimPath("Not Started", "In Progress", "", graph)
		if err != nil {
			t.Fatalf("FindClaimPath() error = %v", err)
		}
		if path.UnknownBeyond != "" {
			t.Fatalf("UnknownBeyond = %q, want empty", path.UnknownBeyond)
		}
		wantStatuses := []string{"Not Started", "To Do", "In Progress"}
		if !reflect.DeepEqual(path.Statuses(), wantStatuses) {
			t.Fatalf("Statuses() = %v, want %v", path.Statuses(), wantStatuses)
		}
	})

	t.Run("global any-status and direct transition still claim in one step", func(t *testing.T) {
		graph := WorkflowGraph{
			"Not Started": {
				{ID: "11", Name: "Start work", To: "In Progress"},
				{ID: "21", Name: "In Progress", To: "In Progress"},
			},
		}
		path, err := FindClaimPath("Not Started", "In Progress", "", graph)
		if err != nil {
			t.Fatalf("FindClaimPath() error = %v", err)
		}
		if len(path.Steps) != 1 || path.Steps[0].Transition.ID != "21" {
			t.Fatalf("steps = %+v, want 1 direct step via 21", path.Steps)
		}
	})

	t.Run("sub-task direct restart transition claims in one step", func(t *testing.T) {
		graph := WorkflowGraph{
			"Not Started": {
				{ID: "31", Name: "Restart", To: "In Progress"},
			},
		}
		path, err := FindClaimPath("Not Started", "In Progress", "", graph)
		if err != nil {
			t.Fatalf("FindClaimPath() error = %v", err)
		}
		if len(path.Steps) != 1 || path.Steps[0].Transition.Name != "Restart" {
			t.Fatalf("steps = %+v, want 1 step via Restart", path.Steps)
		}
	})

	t.Run("release-state merged status before to-do picks to-do and never merged", func(t *testing.T) {
		graph := WorkflowGraph{
			"Not Started": {
				{ID: "10", Name: "Mark Invalid", To: "Invalid"},
				{ID: "11", Name: "Merge Release", To: "Release Merged"},
				{ID: "12", Name: "Valid", To: "To Do"},
			},
		}
		path, err := FindClaimPath("Not Started", "In Progress", "", graph)
		if err != nil {
			t.Fatalf("FindClaimPath() error = %v", err)
		}
		if len(path.Steps) != 1 || path.Steps[0].To != "To Do" || path.UnknownBeyond != "To Do" {
			t.Fatalf("path = %+v, want 1 step to To Do (unknown beyond To Do)", path)
		}
	})

	t.Run("unrelated non-terminal status refused as unknown-beyond first step", func(t *testing.T) {
		for _, status := range []string{"On Hold", "Waiting for QA", "Ready for Release", "Needs Info"} {
			t.Run(status, func(t *testing.T) {
				graph := WorkflowGraph{
					"Not Started": {
						{ID: "11", Name: "Move", To: status},
					},
				}
				_, err := FindClaimPath("Not Started", "In Progress", "", graph)
				var noPath *NoClaimPathError
				if !errors.As(err, &noPath) {
					t.Fatalf("err = %v, want *NoClaimPathError", err)
				}
				if !strings.Contains(err.Error(), "available: "+status) {
					t.Fatalf("err = %q, want available: %s", err.Error(), status)
				}
			})
		}
	})

	t.Run("unrelated non-terminal status refused in known two-step path", func(t *testing.T) {
		graph := WorkflowGraph{
			"Not Started": {{ID: "11", Name: "Hold", To: "On Hold"}},
			"On Hold":     {{ID: "21", Name: "Resume", To: "In Progress"}},
		}
		_, err := FindClaimPath("Not Started", "In Progress", "", graph)
		var noPath *NoClaimPathError
		if !errors.As(err, &noPath) {
			t.Fatalf("err = %v, want *NoClaimPathError", err)
		}
		if !strings.Contains(err.Error(), "available: On Hold") {
			t.Fatalf("err = %q, want available: On Hold", err.Error())
		}
	})

	t.Run("ambiguous to-do unknown frontiers without hints or allow-list are refused", func(t *testing.T) {
		graph := WorkflowGraph{
			"Not Started": {
				{ID: "11", Name: "Mark Ready", To: "Ready"},
				{ID: "12", Name: "Valid", To: "To Do"},
			},
		}
		_, err := FindClaimPath("Not Started", "In Progress", "", graph)
		var noPath *NoClaimPathError
		if !errors.As(err, &noPath) {
			t.Fatalf("err = %v, want *NoClaimPathError", err)
		}
		if !strings.Contains(err.Error(), "candidates: Ready, To Do") {
			t.Fatalf("err = %q, want candidate statuses Ready, To Do", err.Error())
		}
	})

	t.Run("never_traverse skips status even when it is the only unknown frontier", func(t *testing.T) {
		graph := WorkflowGraph{
			"Not Started": {
				{ID: "11", Name: "Valid", To: "To Do"},
			},
		}
		_, err := FindClaimPathWithOptions("Not Started", "In Progress", "", graph, ClaimPathOptions{
			NeverTraverse: []string{"To Do"},
		})
		var noPath *NoClaimPathError
		if !errors.As(err, &noPath) {
			t.Fatalf("err = %v, want *NoClaimPathError", err)
		}
		if !strings.Contains(err.Error(), "available: To Do") {
			t.Fatalf("err = %q, want available: To Do", err.Error())
		}
	})

	t.Run("allow-list restricts intermediates strictly to listed statuses or transitions", func(t *testing.T) {
		graph := WorkflowGraph{
			"Not Started": {
				{ID: "11", Name: "Valid", To: "To Do"},
				{ID: "12", Name: "Stage", To: "Staging"},
			},
			"To Do":   {{ID: "21", Name: "Start", To: "In Progress"}},
			"Staging": {{ID: "22", Name: "Start", To: "In Progress"}},
		}
		// Allow-list permits Staging and blocks To Do even though To Do is to-do-style.
		path, err := FindClaimPathWithOptions("Not Started", "In Progress", "", graph, ClaimPathOptions{
			AllowedIntermediates: []string{"Staging"},
		})
		if err != nil {
			t.Fatalf("FindClaimPathWithOptions() error = %v", err)
		}
		want := []string{"Not Started", "Staging", "In Progress"}
		if !reflect.DeepEqual(path.Statuses(), want) {
			t.Fatalf("Statuses() = %v, want %v", path.Statuses(), want)
		}

		// Allow-list with an unlisted status refuses both To Do and Staging.
		_, err = FindClaimPathWithOptions("Not Started", "In Progress", "", graph, ClaimPathOptions{
			AllowedIntermediates: []string{"Ready"},
		})
		var noPath *NoClaimPathError
		if !errors.As(err, &noPath) {
			t.Fatalf("err = %v, want *NoClaimPathError", err)
		}

		// Explicit empty allow-list blocks multi-step but keeps direct 1-step claims.
		_, err = FindClaimPathWithOptions("Not Started", "In Progress", "", graph, ClaimPathOptions{
			AllowedIntermediates: []string{},
		})
		if !errors.As(err, &noPath) {
			t.Fatalf("empty allow-list err = %v, want *NoClaimPathError", err)
		}
		directPath, err := FindClaimPathWithOptions("To Do", "In Progress", "", graph, ClaimPathOptions{
			AllowedIntermediates: []string{},
		})
		if err != nil || len(directPath.Steps) != 1 {
			t.Fatalf("direct with empty allow-list = (%+v, %v), want 1 step", directPath, err)
		}

		// Allow-list matches by transition name and still enforces terminal / never_traverse.
		pathByTr, err := FindClaimPathWithOptions("Not Started", "In Progress", "", graph, ClaimPathOptions{
			AllowedIntermediates: []string{"Stage"},
		})
		if err != nil || !reflect.DeepEqual(pathByTr.Statuses(), want) {
			t.Fatalf("by transition name = (%+v, %v), want %v", pathByTr, err, want)
		}
		_, err = FindClaimPathWithOptions("Not Started", "In Progress", "", WorkflowGraph{
			"Not Started": {{ID: "1", Name: "Merge", To: "Merged"}},
			"Merged":      {{ID: "2", Name: "Start", To: "In Progress"}},
		}, ClaimPathOptions{
			AllowedIntermediates: []string{"Merged"},
		})
		if !errors.As(err, &noPath) {
			t.Fatalf("terminal in allow-list err = %v, want *NoClaimPathError", err)
		}
	})

	t.Run("several unknown frontiers prefer one with known transitions to target in cached graph", func(t *testing.T) {
		graph := WorkflowGraph{
			"Not Started": {
				{ID: "11", Name: "Mark Ready", To: "Ready"},
				{ID: "12", Name: "Valid", To: "To Do"},
			},
		}
		sibling := WorkflowGraph{
			"To Do": {{ID: "55", Name: "Start", To: "In Progress"}},
		}
		path, err := FindClaimPathWithOptions("Not Started", "In Progress", "", graph, ClaimPathOptions{
			HintGraphs: []WorkflowGraph{sibling},
		})
		if err != nil {
			t.Fatalf("FindClaimPathWithOptions() error = %v", err)
		}
		if path.UnknownBeyond != "To Do" || len(path.Steps) != 1 || path.Steps[0].To != "To Do" {
			t.Fatalf("path = %+v, want unknown beyond To Do", path)
		}

		// Known hint path also beats configured allow-list order.
		path2, err := FindClaimPathWithOptions("Not Started", "In Progress", "", graph, ClaimPathOptions{
			AllowedIntermediates: []string{"Ready", "To Do"},
			HintGraphs:           []WorkflowGraph{sibling},
		})
		if err != nil {
			t.Fatalf("FindClaimPathWithOptions() with allow-list error = %v", err)
		}
		if path2.UnknownBeyond != "To Do" {
			t.Fatalf("path2 = %+v, want unknown beyond To Do", path2)
		}

		// Without hints, configured allow-list order disambiguates instead of tracker order.
		path3, err := FindClaimPathWithOptions("Not Started", "In Progress", "", graph, ClaimPathOptions{
			AllowedIntermediates: []string{"To Do", "Ready"},
		})
		if err != nil {
			t.Fatalf("FindClaimPathWithOptions() allow-list preference error = %v", err)
		}
		if path3.UnknownBeyond != "To Do" {
			t.Fatalf("path3 = %+v, want unknown beyond To Do", path3)
		}
	})
}

func TestNoClaimPathErrorFormatting(t *testing.T) {
	tests := []struct {
		name string
		err  NoClaimPathError
		want string
	}{
		{
			name: "live status only",
			err:  NoClaimPathError{Target: "In Progress", From: "Not Started", Available: []string{"Closed"}},
			want: "no transition to In Progress from Not Started; available: Closed",
		},
		{
			name: "live differs from mirror",
			err:  NoClaimPathError{Target: "In Progress", From: "Not Started", Mirror: "To Do", Available: []string{"Closed"}},
			want: "no transition to In Progress from Not Started (mirror: To Do); available: Closed",
		},
		{
			name: "live matches mirror omits mirror suffix",
			err:  NoClaimPathError{Target: "In Progress", From: "To Do", Mirror: "To Do", Available: []string{"Closed"}},
			want: "no transition to In Progress from To Do; available: Closed",
		},
		{
			name: "empty from omits from clause",
			err:  NoClaimPathError{Target: "In Progress"},
			want: "no transition to In Progress; available: none",
		},
		{
			name: "ambiguous unknown candidates lists candidates and available",
			err: NoClaimPathError{
				Target:     "In Progress",
				From:       "Not Started",
				Candidates: []string{"Ready", "To Do"},
				Available:  []string{"Ready", "To Do", "Closed"},
			},
			want: "no unambiguous transition to In Progress from Not Started; candidates: Ready, To Do; available: Ready, To Do, Closed",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.err.Error(); got != tc.want {
				t.Errorf("Error() = %q, want %q", got, tc.want)
			}
		})
	}
}
