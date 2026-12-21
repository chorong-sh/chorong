package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	executor "github.com/jaeyeom/go-cmdexec"

	"github.com/chorong-sh/chorong/factory/internal/source"
	"github.com/chorong-sh/chorong/factory/internal/source/fake"
	"github.com/chorong-sh/chorong/factory/internal/store"
)

func writeClaimableConfig(t *testing.T, extraClaim string) string {
	t.Helper()
	dir := t.TempDir()
	cwd := filepath.Join(dir, "repo")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	tokenFile := filepath.Join(dir, "jira-token")
	if err := os.WriteFile(tokenFile, []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := `
[defaults]
dry_run = true
min_start_interval = "0s"

[lease]
gate = "off"

[worker]
spawner = "subagent"

[[source]]
name = "acme"
kind = "jira"
site = "https://example.atlassian.net"
email = "alice@example.com"
token_file = "` + tokenFile + `"
jql = "project in (PRJ, OPS)"
ready_statuses = ["To Do"]
claim_status = "In Progress"
require_labels = ["agent-ready"]
blocks_link_type = "Blocks"
pr_title_pattern = '\[{id}\]'
cwd = "` + cwd + `"
base = "main"
workspace = "factory"
start_prompt = "Work {id}"
` + extraClaim
	cfgPath := filepath.Join(dir, "factory.toml")
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return cfgPath
}

func useClaimableExec(t *testing.T) {
	t.Helper()
	mock := executor.NewMockExecutor()
	mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
	mock.ExpectCommandWithArgs("herdr", "workspace", "list").WillSucceed(emptyWorkspaces, 0).Build()
	mock.ExpectCommandWithArgs("herdr", "tab", "list").WillSucceed(emptyTabs, 0).Build()
	mock.ExpectCommandWithArgs("herdr", "pane", "list").WillSucceed(`{"id":"cli:pane:list","result":{"type":"pane_list","panes":[]}}`, 0).Build()
	mock.ExpectCommand("gh").WillSucceed(emptyPRs, 0).Build()
	mock.ExpectCommand("git").WillSucceed("", 0).Build()
	useExec(t, mock)
}

func TestClaimableNextExplainStartAndProjectMapping(t *testing.T) {
	src := &fake.Source{
		SourceName: "jira:acme",
		Account:    "alice",
		Items: map[string]source.Item{
			"PRJ-1": rankItem("jira:acme", "PRJ-1", "Mapped default project", "Task", "To Do", "", "", 2, false, day1, []string{"agent-ready"}),
			"OPS-1": rankItem("jira:acme", "OPS-1", "Different workflow project", "Task", "To Do", "", "", 0, false, day1, []string{"agent-ready"}),
		},
		Workflows: map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Task"}: {
				"To Do": {{ID: "11", Name: "Start", To: "In Progress"}},
			},
			{Project: "OPS", Workflow: "Task"}: {
				"To Do": {
					{ID: "21", Name: "Start Doing", To: "Doing"},
					{ID: "22", Name: "Cancel", To: "Closed", ToDone: true},
				},
			},
		},
	}
	useSources(t, map[string]*fake.Source{"acme": src})
	useClaimableExec(t)

	// 1. Without a per-project mapping, OPS-1 is excluded from next, PRJ-1 is listed.
	cfgUnmapped := writeClaimableConfig(t, "")
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	if stdout, stderr, code := runCmd(t, "sync", "--config", cfgUnmapped, "--db", dbPath); code != ExitOK {
		t.Fatalf("sync exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}

	stdout, stderr, code := runCmd(t, "next", "--config", cfgUnmapped, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("next exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}
	assertRankedIDs(t, stdout, []string{"PRJ-1"})
	assertAbsent(t, stdout, "OPS-1")

	// --explain names the claimable check and available transitions.
	stdout, stderr, code = runCmd(t, "next", "--explain", "OPS-1", "--config", cfgUnmapped, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("explain exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "FAIL claimable  no transition to In Progress from To Do; available: Doing, Closed\n") {
		t.Fatalf("explain stdout missing claimable failure:\n%s", stdout)
	}

	// start on unclaimable item fails with the same reason before any write.
	src.Calls = nil
	stdout, stderr, code = runCmd(t, "start", "--apply", "--config", cfgUnmapped, "--db", dbPath, "OPS-1")
	if code == ExitOK {
		t.Fatalf("start on unclaimable item succeeded:\n%s", stdout)
	}
	if !strings.Contains(stderr, "claimable: no transition to In Progress from To Do; available: Doing, Closed") {
		t.Fatalf("start stderr = %q", stderr)
	}
	if src.Items["OPS-1"].State != "To Do" || src.Items["OPS-1"].Assignee != "" {
		t.Fatalf("OPS-1 mutated on refusal: %+v", src.Items["OPS-1"])
	}
	for _, c := range src.Calls {
		if c.Method == "Claim" || c.Method == "ClaimWithOptions" || c.Method == "PostClaimComment" {
			t.Fatalf("unexpected write call %s on unclaimable start: %+v", c.Method, src.Calls)
		}
	}

	// 2. With a per-project mapping for OPS, OPS-1 is listed and start claims it through the mapped transition.
	cfgMapped := writeClaimableConfig(t, `
[source.claim.projects.OPS]
status = "Doing"
transition = "Start Doing"
`)
	stdout, stderr, code = runCmd(t, "next", "--config", cfgMapped, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("mapped next exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}
	assertRankedIDs(t, stdout, []string{"OPS-1", "PRJ-1"})

	stdout, stderr, code = runCmd(t, "start", "--apply", "--config", cfgMapped, "--db", dbPath, "OPS-1")
	if code != ExitOK {
		t.Fatalf("mapped start exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}
	if src.Items["OPS-1"].State != "Doing" {
		t.Fatalf("OPS-1 state = %q, want Doing", src.Items["OPS-1"].State)
	}
	if src.Items["OPS-1"].Assignee != "alice" {
		t.Fatalf("OPS-1 assignee = %q, want alice", src.Items["OPS-1"].Assignee)
	}
	// Unmapped PRJ-1 still claims normally with source claim_status.
	claim, err := reopen(t, dbPath).LatestClaim(context.Background(), "jira:acme", "OPS-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := reopen(t, dbPath).UpdateClaim(context.Background(), "jira:acme", "OPS-1", claim.ClaimedAt, store.Done, "", "", ""); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code = runCmd(t, "start", "--apply", "--config", cfgMapped, "--db", dbPath, "PRJ-1")
	if code != ExitOK {
		t.Fatalf("unmapped PRJ-1 start exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}
	if src.Items["PRJ-1"].State != "In Progress" {
		t.Fatalf("PRJ-1 state = %q, want In Progress", src.Items["PRJ-1"].State)
	}
}

func TestMultiStepClaimNextExplainStartShowAndPartialFailure(t *testing.T) {
	src := &fake.Source{
		SourceName: "jira:acme",
		Account:    "alice",
		Items: map[string]source.Item{
			"PRJ-1": rankItem("jira:acme", "PRJ-1", "Two-step item", "Task", "To Do", "", "", 1, false, day1, []string{"agent-ready"}),
			"PRJ-2": rankItem("jira:acme", "PRJ-2", "Fails partway", "Task", "To Do", "", "", 2, false, day1, []string{"agent-ready"}),
		},
		Workflows: map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Task"}: {
				"To Do":    {{ID: "11", Name: "Select", To: "Selected"}},
				"Selected": {{ID: "21", Name: "Start Work", To: "In Progress"}},
			},
		},
	}
	useSources(t, map[string]*fake.Source{"acme": src})
	useClaimableExec(t)

	cfgPath := writeClaimableConfig(t, "")
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	if _, stderr, code := runCmd(t, "sync", "--config", cfgPath, "--db", dbPath); code != ExitOK {
		t.Fatalf("sync exit = %d, stderr = %s", code, stderr)
	}

	// Both items are listed as claimable via the two-step path.
	stdout, stderr, code := runCmd(t, "next", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("next exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}
	assertRankedIDs(t, stdout, []string{"PRJ-1", "PRJ-2"})

	// --explain shows the multi-step path.
	stdout, stderr, code = runCmd(t, "next", "--explain", "PRJ-1", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("explain exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "PASS claimable  To Do -> Selected -> In Progress\n") {
		t.Fatalf("explain stdout missing multi-step path:\n%s", stdout)
	}

	// start --apply follows both steps and records them.
	stdout, stderr, code = runCmd(t, "start", "--apply", "--config", cfgPath, "--db", dbPath, "PRJ-1")
	if code != ExitOK {
		t.Fatalf("start exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "claimed via: To Do -> Selected -> In Progress") {
		t.Fatalf("start stdout missing claimed via:\n%s", stdout)
	}
	if len(src.AppliedTransitions["PRJ-1"]) != 2 {
		t.Fatalf("applied transitions = %+v, want 2", src.AppliedTransitions["PRJ-1"])
	}

	// show displays the recorded multi-step claim path.
	stdout, stderr, code = runCmd(t, "show", "--config", cfgPath, "--db", dbPath, "PRJ-1")
	if code != ExitOK || stderr != "" {
		t.Fatalf("show exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "claimed_via: To Do -> Selected -> In Progress\n") {
		t.Fatalf("show stdout missing claimed_via:\n%s", stdout)
	}

	// Partial failure on step 2 reports the failed step and resulting status.
	src.FailOnTransition = func(id string, step source.ClaimStep) error {
		if id == "PRJ-2" && step.To == "In Progress" {
			return errors.New("workflow validator failed")
		}
		return nil
	}
	stdout, stderr, code = runCmd(t, "start", "--apply", "--force", "--config", cfgPath, "--db", dbPath, "PRJ-2")
	if code == ExitOK {
		t.Fatalf("expected partial failure error, got stdout:\n%s", stdout)
	}
	if !strings.Contains(stderr, "step 2/2") || !strings.Contains(stderr, `item left in status "Selected"`) {
		t.Fatalf("partial failure stderr = %q", stderr)
	}
	if src.Items["PRJ-2"].State != "Selected" {
		t.Fatalf("PRJ-2 state = %q, want Selected", src.Items["PRJ-2"].State)
	}
}

func assertRankedIDs(t *testing.T, stdout string, want []string) {
	t.Helper()
	var got []string
	for _, line := range strings.Split(strings.TrimSpace(stdout), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] == "#" || fields[0] == "mirror" {
			continue
		}
		got = append(got, fields[1])
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ranked ids = %v, want %v\n%s", got, want, stdout)
	}
}
