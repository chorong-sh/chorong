package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	executor "github.com/jaeyeom/go-cmdexec"

	"github.com/chorong-sh/chorong/factory/internal/source"
	"github.com/chorong-sh/chorong/factory/internal/source/fake"
	"github.com/chorong-sh/chorong/factory/internal/store"
)

func seedFixPassItems(t *testing.T, dbPath string, existingState, host string) {
	t.Helper()
	seedDB(t, dbPath, func(st *store.Store) {
		ctx := context.Background()
		items := []source.Item{
			{
				Source: "jira:acme", ID: "PRJ-1", Title: "Fix existing",
				URL: "https://example.test/browse/PRJ-1", Type: "Task", State: existingState, Assignee: "ada",
			},
			{
				Source: "jira:acme", ID: "PRJ-2", Title: "New item",
				URL: "https://example.test/browse/PRJ-2", Type: "Task", State: "To Do",
			},
		}
		if err := st.UpsertItems(ctx, "jira:acme", items); err != nil {
			t.Fatal(err)
		}
		if err := st.SetSyncState(ctx, "jira:acme", day1, day1); err != nil {
			t.Fatal(err)
		}
		if err := st.SetMe(ctx, "jira:acme", "ada"); err != nil {
			t.Fatal(err)
		}
		if host != "" {
			at := time.Now().UTC().Add(-2 * time.Hour)
			if err := st.InsertClaim(ctx, store.Claim{
				Source:    "jira:acme",
				ID:        "PRJ-1",
				ClaimedAt: at,
				Machine:   host,
				State:     store.HandedOff,
				UpdatedAt: at,
				PRs: []store.ClaimPR{{
					Repo: "acme/widgets", Number: 10, URL: "https://github.com/acme/widgets/pull/10", Title: "fix [PRJ-1]", Head: "prj-1",
				}},
			}); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestStartFixPassCapReachedAndHolds(t *testing.T) {
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	holdPath := filepath.Join(t.TempDir(), "hold")
	cfgPath, cwd := writeStartConfig(t, `
[defaults]
max_in_flight = 1

[gate]
hold_files = [`+`"`+holdPath+`"`+`]
hold_tabs = ["coord"]
`, "")
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	seedFixPassItems(t, dbPath, "In Progress", host)
	src := &fake.Source{
		SourceName: "jira:acme",
		Account:    "ada",
		Items: map[string]source.Item{
			"PRJ-1": {Source: "jira:acme", ID: "PRJ-1", Title: "Fix existing", State: "In Progress", Assignee: "ada"},
			"PRJ-2": {Source: "jira:acme", ID: "PRJ-2", Title: "New item", State: "To Do"},
		},
	}
	useSources(t, map[string]*fake.Source{"acme": src})

	// 1. Cap reached (1/1): new item PRJ-2 is refused with the usual in flight line.
	mock := startMockFull(t, rankWorkspaces, emptyTabs, emptyPanes, false, cwd, nil)
	stdout, stderr, code := runCmd(t, "start", "PRJ-2", "--config", cfgPath, "--db", dbPath)
	if code != ExitStartRefused {
		t.Fatalf("new item exit = %d, stdout = %q, stderr = %s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "in flight: 1 (claims 1, PRs 0, overlap 0) of max 1") {
		t.Fatalf("new item stdout = %q", stdout)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}

	// 2. Cap reached (1/1): new item PRJ-2 with --fix-pass is also refused (no claim or PR).
	mock = startMockFull(t, rankWorkspaces, emptyTabs, emptyPanes, false, cwd, nil)
	stdout, stderr, code = runCmd(t, "start", "PRJ-2", "--fix-pass", "--config", cfgPath, "--db", dbPath)
	if code != ExitStartRefused {
		t.Fatalf("new item --fix-pass exit = %d, stdout = %q, stderr = %s", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "--fix-pass requires an active claim or an open pull request") {
		t.Fatalf("new item --fix-pass stderr = %q", stderr)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}

	// 3. Cap reached (1/1): existing claim PRJ-1 starts through --fix-pass and names skipped max_in_flight.
	mock = startMockFull(t, rankWorkspaces, emptyTabs, emptyPanes, false, cwd, nil)
	stdout, stderr, code = runCmd(t, "start", "PRJ-1", "--fix-pass", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("existing --fix-pass dry-run exit = %d, stdout = %q, stderr = %s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "skipped max_in_flight check (--fix-pass)") {
		t.Fatalf("existing --fix-pass stdout missing skipped note:\n%s", stdout)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}

	// 4. Hold file refuses BOTH normal start and --fix-pass.
	if err := os.WriteFile(holdPath, []byte("paused\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mock = startMockFull(t, rankWorkspaces, emptyTabs, emptyPanes, false, cwd, nil)
	stdout, stderr, code = runCmd(t, "start", "PRJ-1", "--fix-pass", "--config", cfgPath, "--db", dbPath)
	if code != ExitStartRefused || !strings.Contains(stderr, "hold "+holdPath) {
		t.Fatalf("hold file --fix-pass exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}
	mock = startMockFull(t, rankWorkspaces, emptyTabs, emptyPanes, false, cwd, nil)
	stdout, stderr, code = runCmd(t, "start", "PRJ-2", "--config", cfgPath, "--db", dbPath)
	if code != ExitStartRefused || !strings.Contains(stderr, "hold "+holdPath) {
		t.Fatalf("hold file new item exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(holdPath); err != nil {
		t.Fatal(err)
	}

	// 5. Hold tab refuses --fix-pass.
	coordTabs := tabsJSON(tabSpec{id: "w1:t9", label: "coord", status: "idle"})
	mock = startMockFull(t, rankWorkspaces, coordTabs, emptyPanes, false, cwd, nil)
	stdout, stderr, code = runCmd(t, "start", "PRJ-1", "--fix-pass", "--config", cfgPath, "--db", dbPath)
	if code != ExitStartRefused || !strings.Contains(stderr, "hold tab") {
		t.Fatalf("hold tab --fix-pass exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}

	// 6. --force and --fix-pass together is a usage error.
	_, stderr, code = runCmd(t, "start", "PRJ-1", "--force", "--fix-pass", "--config", cfgPath, "--db", dbPath)
	if code != ExitUsage || !strings.Contains(stderr, "found both") {
		t.Fatalf("--force --fix-pass exit = %d, stderr = %q", code, stderr)
	}

	// 7. --fix-pass --apply launches and reuses the existing active claim with PRs preserved.
	applyMock := executor.NewMockExecutor()
	applyMock.SetDefaultBehavior(nil, errors.New("unexpected command"))
	applyMock.ExpectCommandWithArgs("herdr", "workspace", "list").WillSucceed(rankWorkspaces, 0).Once().Build()
	applyMock.ExpectCommandWithArgs("herdr", "tab", "list").WillSucceed(emptyTabs, 0).Once().Build()
	applyMock.ExpectCommand("gh").WillSucceed(emptyPRs, 0).Once().Build()
	applyMock.ExpectCommandWithArgs("herdr", "pane", "list").WillSucceed(emptyPanes, 0).Once().Build()
	applyMock.ExpectCommand("git").WillSucceed("", 0).Once().Build()
	applyMock.ExpectCommandWithArgs("herdr", "tab", "list").WillSucceed(emptyTabs, 0).Once().Build()
	applyMock.ExpectCommand("git").WillSucceed("", 0).Once().Build()
	applyMock.ExpectCommandWithArgs("herdr", "workspace", "list").WillSucceed(rankWorkspaces, 0).Once().Build()
	applyMock.ExpectCommandWithArgs("herdr", "tab", "create", "--workspace", "w1", "--label", "PRJ-1", "--cwd", cwd, "--env", "FACTORY_ITEM_SOURCE=jira:acme", "--env", "FACTORY_OUTPUT_MODE=pr", "--no-focus").
		WillSucceed(startTab, 0).Once().Build()
	applyMock.ExpectCommandWithArgs("herdr", "agent", "start", "prj-1", "--kind", "claude", "--pane", "w1:p1", "--timeout", "60000").
		WillSucceed(startAgent, 0).Once().Build()
	applyMock.ExpectCommandWithArgs("herdr", "agent", "wait", "w1:p1", "--until", "idle", "--timeout", "60000").WillSucceed(agentIdle, 0).Once().Build()
	applyMock.ExpectCommandWithArgs("herdr", "agent", "prompt", "w1:p1", "Implement PRJ-1 Fix existing", "--wait", "--until", "working", "--timeout", "30000").
		WillSucceed(startPrompted, 0).Once().Build()
	useExec(t, applyMock)
	stdout, stderr, code = runCmd(t, "start", "PRJ-1", "--fix-pass", "--apply", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("existing --fix-pass --apply exit = %d, stdout = %q, stderr = %s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "skipped max_in_flight check (--fix-pass)") || !strings.Contains(stdout, "factory start PRJ-1: started (tab w1:t1") {
		t.Fatalf("existing --fix-pass --apply stdout =\n%s", stdout)
	}
	if err := applyMock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cerr := st.Close(); cerr != nil {
			t.Errorf("close store: %v", cerr)
		}
	}()
	claims, err := st.Claims(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(claims) != 1 || claims[0].State != store.Started || claims[0].TabID != "w1:t1" || len(claims[0].PRs) != 1 {
		t.Fatalf("claims after --fix-pass --apply = %+v", claims)
	}
}

func TestStartFixPassOpenPRAtCapStartsWhileNewItemRefused(t *testing.T) {
	cfgPath, cwd := writeStartConfig(t, "[defaults]\nmax_in_flight = 1\n", "")
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	// No local claim; PRJ-1 has an open PR matched by title, which also fills max_in_flight = 1.
	seedFixPassItems(t, dbPath, "To Do", "")
	src := &fake.Source{
		SourceName: "jira:acme",
		Account:    "ada",
		Items: map[string]source.Item{
			"PRJ-1": {Source: "jira:acme", ID: "PRJ-1", Title: "Fix existing", State: "To Do", Assignee: "ada"},
			"PRJ-2": {Source: "jira:acme", ID: "PRJ-2", Title: "New item", State: "To Do"},
		},
	}
	useSources(t, map[string]*fake.Source{"acme": src})

	openPRFor1 := `{
	  "data": {"search": {"pageInfo": {"hasNextPage": false, "endCursor": null}, "nodes": [{
	    "number": 10,
	    "title": "fix [PRJ-1]",
	    "url": "https://github.com/acme/widgets/pull/10",
	    "isDraft": false,
	    "merged": false,
	    "mergedAt": null,
	    "createdAt": "2026-01-01T00:00:00Z",
	    "closedAt": null,
	    "headRefName": "prj-1",
	    "repository": {"nameWithOwner": "acme/widgets"},
	    "closingIssuesReferences": {"nodes": []}
	  }]}}
	}`
	mock := executor.NewMockExecutor()
	mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
	mock.ExpectCommandWithArgs("herdr", "workspace", "list").WillSucceed(rankWorkspaces, 0).Once().Build()
	mock.ExpectCommandWithArgs("herdr", "tab", "list").WillSucceed(emptyTabs, 0).Once().Build()
	mock.ExpectCommand("gh").WillSucceed(openPRFor1, 0).Once().Build()
	mock.ExpectCommandWithArgs("herdr", "pane", "list").WillSucceed(emptyPanes, 0).Once().Build()
	mock.ExpectCommand("git").WillSucceed("", 0).Once().Build()
	useExec(t, mock)

	stdout, stderr, code := runCmd(t, "start", "PRJ-1", "--fix-pass", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("open PR --fix-pass exit = %d, stdout = %q, stderr = %s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "skipped max_in_flight check (--fix-pass)") || !strings.Contains(stdout, "claim    PRJ-1") {
		t.Fatalf("open PR --fix-pass stdout =\n%s", stdout)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}
	_ = cwd
}

func TestStartFixPassLaneMaxWorkersStillRefuses(t *testing.T) {
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	setup := writeLaneConfig(t, laneSetup{
		defaults: "[defaults]\nmax_in_flight = 1\n",
		linuxMax: 1,
		order:    `"linux"`,
	})
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	seedFixPassItems(t, dbPath, "In Progress", host)
	// Add a running worker on lane linux so max_workers (1/1) is full.
	seedDB(t, dbPath, func(st *store.Store) {
		at := time.Now().UTC().Add(-time.Hour)
		if err := st.InsertClaim(context.Background(), store.Claim{
			Source: "jira:acme", ID: "PRJ-99", ClaimedAt: at,
			Machine: host, State: store.Started, UpdatedAt: at, Lane: "linux", TabID: "w1:t99",
		}); err != nil {
			t.Fatal(err)
		}
	})
	src := &fake.Source{
		SourceName: "jira:acme",
		Account:    "ada",
		Items: map[string]source.Item{
			"PRJ-1": {Source: "jira:acme", ID: "PRJ-1", Title: "Fix existing", State: "In Progress", Assignee: "ada"},
		},
	}
	useSources(t, map[string]*fake.Source{"acme": src})

	runningTabs := tabsJSON(tabSpec{id: "w1:t99", label: "PRJ-99", status: "idle"})
	mock := laneMock(t)
	mock.ExpectCommandWithArgs("herdr", "workspace", "list").WillSucceed(rankWorkspaces, 0).Once().Build()
	mock.ExpectCommandWithArgs("herdr", "tab", "list").WillSucceed(runningTabs, 0).Once().Build()
	mock.ExpectCommand("gh").WillSucceed(emptyPRs, 0).Once().Build()
	expectLinuxLane(mock, setup.linux)

	stdout, stderr, code := runCmd(t, "start", "PRJ-1", "--fix-pass", "--machine", "linux", "--config", setup.cfgPath, "--db", dbPath)
	if code != ExitStartRefused {
		t.Fatalf("lane max_workers exit = %d, stdout = %q, stderr = %s", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "1 running workers on lane linux (max_workers 1)") {
		t.Fatalf("lane max_workers stderr = %q", stderr)
	}
	if strings.Contains(stderr, "in flight:") {
		t.Fatalf("lane max_workers stderr should not include in flight: %q", stderr)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}
}

func TestGateJSONExcludedClaims(t *testing.T) {
	cfgPath, cwds := writeGateConfig(t, `
[defaults]
max_in_flight = 1

[gate]
cap_excludes_claims_with_pr = true
`, gateSrc{name: "acme"})
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	at := time.Now().UTC().Add(-2 * time.Hour)
	seedDB(t, dbPath, func(st *store.Store) {
		if err := st.InsertClaim(context.Background(), store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: at,
			Machine: "laptop", State: store.HandedOff, UpdatedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
	})
	open := `{
	  "data": {"search": {"pageInfo": {"hasNextPage": false, "endCursor": null}, "nodes": [{
	    "number": 11,
	    "title": "fix [PRJ-1]",
	    "url": "https://github.com/acme/widgets/pull/11",
	    "isDraft": false,
	    "merged": false,
	    "mergedAt": null,
	    "createdAt": "2026-01-01T00:00:00Z",
	    "closedAt": null,
	    "headRefName": "prj-1",
	    "repository": {"nameWithOwner": "acme/widgets"},
	    "closingIssuesReferences": {"nodes": []}
	  }]}}
	}`
	mock := executor.NewMockExecutor()
	mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
	mock.ExpectCommandWithArgs("herdr", "tab", "list").WillSucceed(tabsJSON(tabSpec{id: "w1:t1", label: "idle", status: "idle"}), 0).Once().Build()
	mock.ExpectCommandWithArgs("herdr", "pane", "list").WillSucceed(emptyPanes, 0).Once().Build()
	mock.ExpectCommand("gh").WillSucceed(open, 0).Once().Build()
	mock.ExpectCommand("git").WillSucceed("", 0).Once().Build()
	useExec(t, mock)

	stdout, stderr, code := runCmd(t, "gate", "--json", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("exit = %d, stdout = %q, stderr = %s", code, stdout, stderr)
	}
	var got struct {
		OK             bool     `json:"ok"`
		Reasons        []string `json:"reasons"`
		InFlight       int      `json:"inFlight"`
		Claims         int      `json:"claims"`
		OpenPRs        int      `json:"openPRs"`
		Overlap        int      `json:"overlap"`
		ExcludedClaims int      `json:"excludedClaims"`
		MaxInFlight    int      `json:"maxInFlight"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("json: %v\n%s", err, stdout)
	}
	if !got.OK || got.InFlight != 0 || got.Claims != 1 || got.OpenPRs != 1 || got.Overlap != 1 || got.ExcludedClaims != 1 || got.MaxInFlight != 1 {
		t.Fatalf("gate json = %+v", got)
	}
	assertGateCalls(t, mock, cwds["jira:acme"])
}

func TestGateJSONExcludedDoneClaims(t *testing.T) {
	cfgPath, cwds := writeGateConfig(t, `
[defaults]
max_in_flight = 1

[gate]
cap_excludes_done_claims = true
`, gateSrc{name: "acme"})
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	at := time.Now().UTC().Add(-2 * time.Hour)
	seedDB(t, dbPath, func(st *store.Store) {
		ctx := context.Background()
		if err := st.UpsertItems(ctx, "jira:acme", []source.Item{
			{Source: "jira:acme", ID: "PRJ-1", Title: "Done no PR", State: "Done", Done: true},
			{Source: "jira:acme", ID: "PRJ-2", Title: "Done with open PR", State: "Done", Done: true},
		}); err != nil {
			t.Fatal(err)
		}
		for _, c := range []store.Claim{
			{Source: "jira:acme", ID: "PRJ-1", ClaimedAt: at, Machine: "laptop", State: store.Started, UpdatedAt: at},
			{Source: "jira:acme", ID: "PRJ-2", ClaimedAt: at.Add(time.Minute), Machine: "laptop", State: store.HandedOff, UpdatedAt: at},
		} {
			if err := st.InsertClaim(ctx, c); err != nil {
				t.Fatal(err)
			}
		}
	})
	open := `{
	  "data": {"search": {"pageInfo": {"hasNextPage": false, "endCursor": null}, "nodes": [{
	    "number": 22,
	    "title": "fix [PRJ-2]",
	    "url": "https://github.com/acme/widgets/pull/22",
	    "isDraft": false,
	    "merged": false,
	    "mergedAt": null,
	    "createdAt": "2026-01-01T00:00:00Z",
	    "closedAt": null,
	    "headRefName": "prj-2",
	    "repository": {"nameWithOwner": "acme/widgets"},
	    "closingIssuesReferences": {"nodes": []}
	  }]}}
	}`
	mock := executor.NewMockExecutor()
	mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
	mock.ExpectCommandWithArgs("herdr", "tab", "list").WillSucceed(tabsJSON(tabSpec{id: "w1:t1", label: "idle", status: "idle"}), 0).Once().Build()
	mock.ExpectCommandWithArgs("herdr", "pane", "list").WillSucceed(emptyPanes, 0).Once().Build()
	mock.ExpectCommand("gh").WillSucceed(open, 0).Once().Build()
	mock.ExpectCommand("git").WillSucceed("", 0).Once().Build()
	useExec(t, mock)

	stdout, stderr, code := runCmd(t, "gate", "--json", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("exit = %d, stdout = %q, stderr = %s", code, stdout, stderr)
	}
	var got struct {
		OK                 bool     `json:"ok"`
		Reasons            []string `json:"reasons"`
		InFlight           int      `json:"inFlight"`
		Claims             int      `json:"claims"`
		OpenPRs            int      `json:"openPRs"`
		Overlap            int      `json:"overlap"`
		ExcludedClaims     int      `json:"excludedClaims"`
		ExcludedDoneClaims []string `json:"excludedDoneClaims"`
		MaxInFlight        int      `json:"maxInFlight"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("json: %v\n%s", err, stdout)
	}
	wantReason := "in flight: 1 (claims 2, PRs 1, overlap 1, excluded done 1) of max 1"
	if got.OK || got.InFlight != 1 || got.Claims != 2 || got.OpenPRs != 1 || got.Overlap != 1 || got.ExcludedClaims != 0 ||
		!slices.Equal(got.ExcludedDoneClaims, []string{"PRJ-1"}) || !slices.Equal(got.Reasons, []string{wantReason}) || got.MaxInFlight != 1 {
		t.Fatalf("gate json = %+v", got)
	}
	assertGateCalls(t, mock, cwds["jira:acme"])
}

func TestStartUsesCapExcludesDoneClaims(t *testing.T) {
	cfgPath, cwd := writeStartConfig(t, `
[defaults]
max_in_flight = 1

[gate]
cap_excludes_done_claims = true
`, "")
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	at := time.Now().UTC().Add(-2 * time.Hour)
	seedDB(t, dbPath, func(st *store.Store) {
		ctx := context.Background()
		if err := st.UpsertItems(ctx, "jira:acme", []source.Item{
			{Source: "jira:acme", ID: "PRJ-1", Title: "Done item", URL: "https://example.test/browse/PRJ-1", Type: "Task", State: "Done", Done: true},
			{Source: "jira:acme", ID: "PRJ-2", Title: "Ready item", URL: "https://example.test/browse/PRJ-2", Type: "Task", State: "To Do"},
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetSyncState(ctx, "jira:acme", day1, day1); err != nil {
			t.Fatal(err)
		}
		if err := st.SetMe(ctx, "jira:acme", "ada"); err != nil {
			t.Fatal(err)
		}
		if err := st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: at,
			Machine: "laptop", State: store.Started, UpdatedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
	})
	src := &fake.Source{
		SourceName: "jira:acme",
		Account:    "ada",
		Items: map[string]source.Item{
			"PRJ-2": {Source: "jira:acme", ID: "PRJ-2", Title: "Ready item", State: "To Do"},
		},
	}
	useSources(t, map[string]*fake.Source{"acme": src})

	mock := startMockFull(t, rankWorkspaces, emptyTabs, emptyPanes, false, cwd, nil)
	stdout, stderr, code := runCmd(t, "start", "PRJ-2", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("start exit = %d, stdout = %q, stderr = %s", code, stdout, stderr)
	}
	if strings.Contains(stdout, "blocked") {
		t.Fatalf("start unexpectedly blocked:\n%s", stdout)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}
}

func TestStartFixPassOpenChildren(t *testing.T) {
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	holdPath := filepath.Join(t.TempDir(), "hold")
	cfgPath, cwd := writeStartConfig(t, `
[defaults]
max_in_flight = 1

[gate]
hold_files = [`+`"`+holdPath+`"`+`]
`, "")
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	seedFixPassItems(t, dbPath, "In Progress", host)
	seedDB(t, dbPath, func(st *store.Store) {
		ctx := context.Background()
		children := []source.Item{
			{
				Source: "jira:acme", ID: "PRJ-10", Title: "Open child of PRJ-1",
				URL: "https://example.test/browse/PRJ-10", Type: "Sub-task", State: "To Do", Parent: "PRJ-1",
			},
			{
				Source: "jira:acme", ID: "PRJ-20", Title: "Open child of PRJ-2",
				URL: "https://example.test/browse/PRJ-20", Type: "Sub-task", State: "To Do", Parent: "PRJ-2",
			},
			{
				Source: "jira:acme", ID: "PRJ-3", Title: "Open PR parent",
				URL: "https://example.test/browse/PRJ-3", Type: "Task", State: "To Do", Assignee: "ada",
			},
			{
				Source: "jira:acme", ID: "PRJ-30", Title: "Open child of PRJ-3",
				URL: "https://example.test/browse/PRJ-30", Type: "Sub-task", State: "To Do", Parent: "PRJ-3",
			},
			{
				Source: "jira:acme", ID: "PRJ-4", Title: "Closed claimed parent",
				URL: "https://example.test/browse/PRJ-4", Type: "Task", State: "Done", Done: true, Assignee: "ada",
			},
			{
				Source: "jira:acme", ID: "PRJ-40", Title: "Open child of PRJ-4",
				URL: "https://example.test/browse/PRJ-40", Type: "Sub-task", State: "To Do", Parent: "PRJ-4",
			},
		}
		if err := st.UpsertItems(ctx, "jira:acme", children); err != nil {
			t.Fatal(err)
		}
		at := time.Now().UTC().Add(-2 * time.Hour)
		if err := st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-4", ClaimedAt: at,
			Machine: host, State: store.HandedOff, UpdatedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
	})
	src := &fake.Source{
		SourceName: "jira:acme",
		Account:    "ada",
		Items: map[string]source.Item{
			"PRJ-1": {Source: "jira:acme", ID: "PRJ-1", Title: "Fix existing", State: "In Progress", Assignee: "ada"},
			"PRJ-2": {Source: "jira:acme", ID: "PRJ-2", Title: "New item", State: "To Do"},
			"PRJ-3": {Source: "jira:acme", ID: "PRJ-3", Title: "Open PR parent", State: "To Do", Assignee: "ada"},
			"PRJ-4": {Source: "jira:acme", ID: "PRJ-4", Title: "Closed claimed parent", State: "Done", Done: true, Assignee: "ada"},
		},
	}
	useSources(t, map[string]*fake.Source{"acme": src})

	// 1. Active claim + open child: --fix-pass passes and names skipped children check.
	mock := startMockFull(t, rankWorkspaces, emptyTabs, emptyPanes, false, cwd, nil)
	stdout, stderr, code := runCmd(t, "start", "PRJ-1", "--fix-pass", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("active claim + open child exit = %d, stdout = %q, stderr = %s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "skipped children check (--fix-pass): has open child PRJ-10") {
		t.Fatalf("active claim + open child stdout missing skipped children note:\n%s", stdout)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}

	// 2. Open PR without claim + open child: --fix-pass passes and names skipped children check.
	openPRFor3 := `{
	  "data": {"search": {"pageInfo": {"hasNextPage": false, "endCursor": null}, "nodes": [{
	    "number": 30,
	    "title": "fix [PRJ-3]",
	    "url": "https://github.com/acme/widgets/pull/30",
	    "isDraft": false,
	    "merged": false,
	    "mergedAt": null,
	    "createdAt": "2026-01-01T00:00:00Z",
	    "closedAt": null,
	    "headRefName": "prj-3",
	    "repository": {"nameWithOwner": "acme/widgets"},
	    "closingIssuesReferences": {"nodes": []}
	  }]}}
	}`
	mock = executor.NewMockExecutor()
	mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
	mock.ExpectCommandWithArgs("herdr", "workspace", "list").WillSucceed(rankWorkspaces, 0).Once().Build()
	mock.ExpectCommandWithArgs("herdr", "tab", "list").WillSucceed(emptyTabs, 0).Once().Build()
	mock.ExpectCommand("gh").WillSucceed(openPRFor3, 0).Once().Build()
	mock.ExpectCommandWithArgs("herdr", "pane", "list").WillSucceed(emptyPanes, 0).Once().Build()
	mock.ExpectCommand("git").WillSucceed("", 0).Once().Build()
	useExec(t, mock)
	stdout, stderr, code = runCmd(t, "start", "PRJ-3", "--fix-pass", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("open PR + open child exit = %d, stdout = %q, stderr = %s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "skipped children check (--fix-pass): has open child PRJ-30") {
		t.Fatalf("open PR + open child stdout missing skipped children note:\n%s", stdout)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}

	// 3. Neither claim nor PR + open child: refused with and without --fix-pass.
	mock = startMockFull(t, rankWorkspaces, emptyTabs, emptyPanes, false, cwd, nil)
	_, stderr, code = runCmd(t, "start", "PRJ-2", "--fix-pass", "--config", cfgPath, "--db", dbPath)
	if code != ExitStartRefused || !strings.Contains(stderr, "--fix-pass requires an active claim or an open pull request") {
		t.Fatalf("no claim/PR --fix-pass exit = %d, stderr = %q", code, stderr)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}

	mock = startMockFull(t, rankWorkspaces, emptyTabs, emptyPanes, false, cwd, nil)
	_, stderr, code = runCmd(t, "start", "PRJ-2", "--config", cfgPath, "--db", dbPath)
	if code != ExitStartRefused || !strings.Contains(stderr, "has open child PRJ-20") {
		t.Fatalf("no claim/PR normal start exit = %d, stderr = %q", code, stderr)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}

	// 4. Hold file, live tab, and closed item still refuse --fix-pass even with open child.
	if err := os.WriteFile(holdPath, []byte("paused\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mock = startMockFull(t, rankWorkspaces, emptyTabs, emptyPanes, false, cwd, nil)
	_, stderr, code = runCmd(t, "start", "PRJ-1", "--fix-pass", "--config", cfgPath, "--db", dbPath)
	if code != ExitStartRefused || !strings.Contains(stderr, "hold "+holdPath) {
		t.Fatalf("hold file exit = %d, stderr = %q", code, stderr)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(holdPath); err != nil {
		t.Fatal(err)
	}

	liveTabs := tabsJSON(tabSpec{id: "w1:t1", label: "PRJ-1", status: "idle"})
	mock = startMockFull(t, rankWorkspaces, liveTabs, emptyPanes, false, cwd, nil)
	_, stderr, code = runCmd(t, "start", "PRJ-1", "--fix-pass", "--config", cfgPath, "--db", dbPath)
	if code != ExitStartRefused || !strings.Contains(stderr, "tab PRJ-1") {
		t.Fatalf("live tab exit = %d, stderr = %q", code, stderr)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}

	mock = startMockFull(t, rankWorkspaces, emptyTabs, emptyPanes, false, cwd, nil)
	_, stderr, code = runCmd(t, "start", "PRJ-4", "--fix-pass", "--config", cfgPath, "--db", dbPath)
	if code != ExitStartRefused || !strings.Contains(stderr, "done") {
		t.Fatalf("closed item exit = %d, stderr = %q", code, stderr)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}
}

func TestStartFixPassOpenChildrenFullLaneStillRefuses(t *testing.T) {
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	setup := writeLaneConfig(t, laneSetup{
		defaults: "[defaults]\nmax_in_flight = 1\n",
		linuxMax: 1,
		order:    `"linux"`,
	})
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	seedFixPassItems(t, dbPath, "In Progress", host)
	seedDB(t, dbPath, func(st *store.Store) {
		ctx := context.Background()
		if err := st.UpsertItems(ctx, "jira:acme", []source.Item{{
			Source: "jira:acme", ID: "PRJ-10", Title: "Open child of PRJ-1",
			URL: "https://example.test/browse/PRJ-10", Type: "Sub-task", State: "To Do", Parent: "PRJ-1",
		}}); err != nil {
			t.Fatal(err)
		}
		at := time.Now().UTC().Add(-time.Hour)
		if err := st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-99", ClaimedAt: at,
			Machine: host, State: store.Started, UpdatedAt: at, Lane: "linux", TabID: "w1:t99",
		}); err != nil {
			t.Fatal(err)
		}
	})
	src := &fake.Source{
		SourceName: "jira:acme",
		Account:    "ada",
		Items: map[string]source.Item{
			"PRJ-1": {Source: "jira:acme", ID: "PRJ-1", Title: "Fix existing", State: "In Progress", Assignee: "ada"},
		},
	}
	useSources(t, map[string]*fake.Source{"acme": src})

	runningTabs := tabsJSON(tabSpec{id: "w1:t99", label: "PRJ-99", status: "idle"})
	mock := laneMock(t)
	mock.ExpectCommandWithArgs("herdr", "workspace", "list").WillSucceed(rankWorkspaces, 0).Once().Build()
	mock.ExpectCommandWithArgs("herdr", "tab", "list").WillSucceed(runningTabs, 0).Once().Build()
	mock.ExpectCommand("gh").WillSucceed(emptyPRs, 0).Once().Build()
	expectLinuxLane(mock, setup.linux)

	_, stderr, code := runCmd(t, "start", "PRJ-1", "--fix-pass", "--machine", "linux", "--config", setup.cfgPath, "--db", dbPath)
	if code != ExitStartRefused {
		t.Fatalf("full lane exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(stderr, "1 running workers on lane linux (max_workers 1)") {
		t.Fatalf("full lane stderr = %q", stderr)
	}
	if strings.Contains(stderr, "has open child") {
		t.Fatalf("full lane stderr should not include children refusal: %q", stderr)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}
}
