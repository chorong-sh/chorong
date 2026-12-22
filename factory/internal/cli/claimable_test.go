package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	executor "github.com/jaeyeom/go-cmdexec"

	"github.com/chorong-sh/chorong/factory/internal/config"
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
				"Doing": {},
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

// cliTransitionsOnlySource wraps *fake.Source and hides WorkflowReader so sync
// and start exercise the exact Jira path (per-item live transitions only).
type cliTransitionsOnlySource struct {
	inner *fake.Source
}

func (s *cliTransitionsOnlySource) Name() string { return s.inner.Name() }
func (s *cliTransitionsOnlySource) Me(ctx context.Context) (string, error) {
	return s.inner.Me(ctx)
}

func (s *cliTransitionsOnlySource) Sync(ctx context.Context, since time.Time) ([]source.Item, error) {
	return s.inner.Sync(ctx, since)
}

func (s *cliTransitionsOnlySource) IDs(ctx context.Context) ([]string, error) {
	return s.inner.IDs(ctx)
}

func (s *cliTransitionsOnlySource) Get(ctx context.Context, id string) (source.Item, error) {
	return s.inner.Get(ctx, id)
}

func (s *cliTransitionsOnlySource) Claim(ctx context.Context, id string) error {
	return s.inner.Claim(ctx, id)
}

func (s *cliTransitionsOnlySource) ClaimWithOptions(ctx context.Context, id string, opts source.ClaimOptions) error {
	return s.inner.ClaimWithOptions(ctx, id, opts)
}

func (s *cliTransitionsOnlySource) PostClaimComment(ctx context.Context, id, body string) error {
	return s.inner.PostClaimComment(ctx, id, body)
}

func (s *cliTransitionsOnlySource) LatestClaimComment(ctx context.Context, id string) (*source.ClaimComment, error) {
	return s.inner.LatestClaimComment(ctx, id)
}

func (s *cliTransitionsOnlySource) Release(ctx context.Context, id string) error {
	return s.inner.Release(ctx, id)
}

func (s *cliTransitionsOnlySource) Finish(ctx context.Context, id string) error {
	return s.inner.Finish(ctx, id)
}

func (s *cliTransitionsOnlySource) Close(ctx context.Context, id, comment string) error {
	return s.inner.Close(ctx, id, comment)
}

func (s *cliTransitionsOnlySource) Link(ctx context.Context, blocker, blocked string) error {
	return s.inner.Link(ctx, blocker, blocked)
}

func (s *cliTransitionsOnlySource) Unlink(ctx context.Context, blocker, blocked string) error {
	return s.inner.Unlink(ctx, blocker, blocked)
}

func (s *cliTransitionsOnlySource) Create(ctx context.Context, req source.CreateRequest) (string, error) {
	return s.inner.Create(ctx, req)
}

func (s *cliTransitionsOnlySource) SetPriority(ctx context.Context, id string, rank int) error {
	return s.inner.SetPriority(ctx, id, rank)
}

func (s *cliTransitionsOnlySource) Transitions(ctx context.Context, id string) ([]source.Transition, error) {
	return s.inner.Transitions(ctx, id)
}

func (s *cliTransitionsOnlySource) ApplyTransition(ctx context.Context, id string, step source.ClaimStep) error {
	return s.inner.ApplyTransition(ctx, id, step)
}

func TestUnknownBeyondNextExplainStartShowAndGraphUpdate(t *testing.T) {
	// PRJ-1 and PRJ-2 are Bugs in "Not Started". Because no open Bug sits in
	// "To Do" during sync and the source exposes only per-item live
	// transitions (like Jira), sync caches only "Not Started" -> "To Do".
	src := &fake.Source{
		SourceName: "jira:acme",
		Account:    "alice",
		Items: map[string]source.Item{
			"PRJ-1": rankItem("jira:acme", "PRJ-1", "First bug", "Bug", "Not Started", "", "", 1, false, day1, []string{"agent-ready"}),
			"PRJ-2": rankItem("jira:acme", "PRJ-2", "Second bug", "Bug", "Not Started", "", "", 2, false, day1, []string{"agent-ready"}),
		},
		Workflows: map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Bug"}: {
				"Not Started": {{ID: "11", Name: "Valid", To: "To Do"}},
				"To Do":       {{ID: "55", Name: "Start", To: "In Progress"}},
			},
		},
	}
	prev := newSource
	newSource = func(cfg *config.Source, _ Deps) (source.Source, error) {
		if cfg == nil || cfg.Name != "acme" {
			return nil, errors.New("unexpected source")
		}
		return &cliTransitionsOnlySource{inner: src}, nil
	}
	t.Cleanup(func() { newSource = prev })
	useClaimableExec(t)

	cfgPath := writeClaimableConfig(t, "")
	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	updatedCfg := strings.Replace(string(rawCfg), `ready_statuses = ["To Do"]`, `ready_statuses = ["Not Started", "To Do"]`, 1)
	if err := os.WriteFile(cfgPath, []byte(updatedCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	if _, stderr, code := runCmd(t, "sync", "--config", cfgPath, "--db", dbPath); code != ExitOK {
		t.Fatalf("sync exit = %d, stderr = %s", code, stderr)
	}

	// 1. Both bugs remain in next and next --explain shows unknown beyond To Do.
	stdout, stderr, code := runCmd(t, "next", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("next exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}
	assertRankedIDs(t, stdout, []string{"PRJ-1", "PRJ-2"})

	stdout, stderr, code = runCmd(t, "next", "--explain", "PRJ-1", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("explain exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "PASS claimable  unknown beyond To Do\n") {
		t.Fatalf("explain stdout missing unknown-beyond detail:\n%s", stdout)
	}

	// 2. Dry-run start shows the known prefix and unknown-beyond hint.
	stdout, stderr, code = runCmd(t, "start", "--config", cfgPath, "--db", dbPath, "PRJ-1")
	if code != ExitOK || stderr != "" {
		t.Fatalf("dry-run start exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "Not Started -> To Do -> ... (unknown beyond To Do)") {
		t.Fatalf("dry-run start stdout missing unknown-beyond via:\n%s", stdout)
	}

	// 3. start --apply takes step 1, re-reads live transitions in "To Do",
	// learns "Start" -> "In Progress", reaches "In Progress", and records both steps.
	stdout, stderr, code = runCmd(t, "start", "--apply", "--config", cfgPath, "--db", dbPath, "PRJ-1")
	if code != ExitOK {
		t.Fatalf("start exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "claimed via: Not Started -> To Do -> In Progress") {
		t.Fatalf("start stdout missing claimed via:\n%s", stdout)
	}
	if src.Items["PRJ-1"].State != "In Progress" {
		t.Fatalf("PRJ-1 state = %q, want In Progress", src.Items["PRJ-1"].State)
	}
	if len(src.AppliedTransitions["PRJ-1"]) != 2 {
		t.Fatalf("applied transitions = %+v, want 2", src.AppliedTransitions["PRJ-1"])
	}

	// 4. show displays both steps, and PRJ-2 now sees the learned full path in next --explain.
	stdout, stderr, code = runCmd(t, "show", "--config", cfgPath, "--db", dbPath, "PRJ-1")
	if code != ExitOK || stderr != "" {
		t.Fatalf("show exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "claimed_via: Not Started -> To Do -> In Progress\n") {
		t.Fatalf("show stdout missing claimed_via:\n%s", stdout)
	}

	stdout, stderr, code = runCmd(t, "next", "--explain", "PRJ-2", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("explain PRJ-2 exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "PASS claimable  Not Started -> To Do -> In Progress\n") {
		t.Fatalf("explain PRJ-2 stdout missing learned full path:\n%s", stdout)
	}
}

func TestSafeMultiStepClaimPolicyCLI(t *testing.T) {
	// PRJ-1 is a Bug in "Not Started" with a merged release status listed first,
	// plus Ready and To Do. PRJ-2 is a Task already in To Do so sync caches
	// (PRJ, Task)["To Do"] -> "In Progress" as a sibling hint graph.
	src := &fake.Source{
		SourceName: "jira:acme",
		Account:    "alice",
		Items: map[string]source.Item{
			"PRJ-1": rankItem("jira:acme", "PRJ-1", "Bug with merged and multiple frontiers", "Bug", "Not Started", "", "", 1, false, day1, []string{"agent-ready"}),
			"PRJ-2": rankItem("jira:acme", "PRJ-2", "Task in To Do", "Task", "To Do", "", "", 2, false, day1, []string{"agent-ready"}),
			"OPS-1": rankItem("jira:acme", "OPS-1", "Unrelated non-terminal only", "Bug", "Not Started", "", "", 3, false, day1, []string{"agent-ready"}),
		},
		Workflows: map[source.WorkflowKey]source.WorkflowGraph{
			{Project: "PRJ", Workflow: "Bug"}: {
				"Not Started": {
					{ID: "10", Name: "Merge Release", To: "Release Merged"},
					{ID: "11", Name: "Mark Ready", To: "Ready"},
					{ID: "12", Name: "Valid", To: "To Do"},
				},
				"To Do": {{ID: "55", Name: "Start", To: "In Progress"}},
			},
			{Project: "PRJ", Workflow: "Task"}: {
				"To Do": {{ID: "55", Name: "Start", To: "In Progress"}},
			},
			{Project: "OPS", Workflow: "Bug"}: {
				"Not Started": {{ID: "31", Name: "Hold", To: "On Hold"}},
				"On Hold":     {{ID: "32", Name: "Resume", To: "In Progress"}},
			},
		},
	}
	prev := newSource
	newSource = func(cfg *config.Source, _ Deps) (source.Source, error) {
		if cfg == nil || cfg.Name != "acme" {
			return nil, errors.New("unexpected source")
		}
		return &cliTransitionsOnlySource{inner: src}, nil
	}
	t.Cleanup(func() { newSource = prev })
	useClaimableExec(t)

	cfgPath := writeClaimableConfig(t, "")
	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	updatedCfg := strings.Replace(string(rawCfg), `ready_statuses = ["To Do"]`, `ready_statuses = ["Not Started", "To Do"]`, 1)
	if err := os.WriteFile(cfgPath, []byte(updatedCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	if _, stderr, code := runCmd(t, "sync", "--config", cfgPath, "--db", dbPath); code != ExitOK {
		t.Fatalf("sync exit = %d, stderr = %s", code, stderr)
	}

	// OPS-1 only has unrelated "On Hold" -> excluded from next and refused before any write.
	stdout, stderr, code := runCmd(t, "next", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("next exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}
	assertRankedIDs(t, stdout, []string{"PRJ-1", "PRJ-2"})
	assertAbsent(t, stdout, "OPS-1")

	// PRJ-1 skips Release Merged and picks To Do over Ready using the sibling Task hint.
	stdout, stderr, code = runCmd(t, "next", "--explain", "PRJ-1", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("explain PRJ-1 exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "PASS claimable  unknown beyond To Do\n") {
		t.Fatalf("explain PRJ-1 stdout:\n%s", stdout)
	}

	// start --apply on PRJ-1 takes Not Started -> To Do -> In Progress, never touching Release Merged or Ready.
	stdout, stderr, code = runCmd(t, "start", "--apply", "--config", cfgPath, "--db", dbPath, "PRJ-1")
	if code != ExitOK {
		t.Fatalf("start PRJ-1 exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "claimed via: Not Started -> To Do -> In Progress") {
		t.Fatalf("start PRJ-1 stdout:\n%s", stdout)
	}

	// start --apply on OPS-1 refuses before any write.
	src.Calls = nil
	_, stderr, code = runCmd(t, "start", "--apply", "--config", cfgPath, "--db", dbPath, "OPS-1")
	if code == ExitOK {
		t.Fatal("start OPS-1 succeeded, want refusal")
	}
	if !strings.Contains(stderr, "available: On Hold") {
		t.Fatalf("start OPS-1 stderr = %q", stderr)
	}
	if src.Items["OPS-1"].State != "Not Started" || len(src.AppliedTransitions["OPS-1"]) != 0 {
		t.Fatalf("OPS-1 mutated on refusal: %+v", src.Items["OPS-1"])
	}

	// With a per-project allowed_intermediates override for OPS, OPS-1 becomes claimable.
	cfgAllowed := writeClaimableConfig(t, `
[source.claim.projects.OPS]
allowed_intermediates = ["On Hold"]
`)
	rawAllowed, err := os.ReadFile(cfgAllowed)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgAllowed, []byte(strings.Replace(string(rawAllowed), `ready_statuses = ["To Do"]`, `ready_statuses = ["Not Started", "To Do"]`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code = runCmd(t, "next", "--explain", "OPS-1", "--config", cfgAllowed, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("explain OPS-1 with allow-list exit = %d, stderr = %s\n%s", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "PASS claimable  unknown beyond On Hold\n") {
		t.Fatalf("explain OPS-1 with allow-list stdout:\n%s", stdout)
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
