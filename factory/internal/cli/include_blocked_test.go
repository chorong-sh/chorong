package cli

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	executor "github.com/jaeyeom/go-cmdexec"

	"github.com/chorong-sh/chorong/factory/internal/source"
	"github.com/chorong-sh/chorong/factory/internal/source/fake"
	"github.com/chorong-sh/chorong/factory/internal/store"
)

func includeBlockedFixture(t *testing.T, rankOrder []string) (string, string) {
	t.Helper()
	cfgPath := writeNextConfig(t, nextSource{
		name:      "acme",
		parents:   []string{"EPIC-A", "EPIC-B"},
		rankOrder: rankOrder,
	})
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	ready := []string{"agent-ready"}
	future := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	deferredBlocked := rankItem("jira:acme", "PRJ-DEF", "Blocked and deferred", "Task", "To Do", "EPIC-A", "alice", 0, false, day1, ready, "PRJ-R2")
	deferredBlocked.NotBefore = &future

	items := []source.Item{
		// Priority 0: blocked-only by open blocker PRJ-R2 (ranks 1st when included).
		rankItem("jira:acme", "PRJ-B0", "Urgent blocked task", "Task", "To Do", "EPIC-A", "alice", 0, false, day1, ready, "PRJ-R2"),
		// Priority 1: ready (ranks 2nd when included, 1st by default).
		rankItem("jira:acme", "PRJ-R1", "High ready task", "Task", "To Do", "EPIC-B", "alice", 1, false, day1, ready),
		// Priority 1, created day2: blocked-only by open child PRJ-R2 (ranks 3rd when included).
		rankItem("jira:acme", "PRJ-P1", "Parent with open child", "Task", "To Do", "EPIC-A", "alice", 1, false, day2, ready),
		// Priority 2, unblocks 2 (PRJ-B0 and PRJ-BOTH; PRJ-DEF/PRJ-HIDE also counted): ready child of PRJ-P1.
		rankItem("jira:acme", "PRJ-R2", "Ready child and blocker", "Task", "To Do", "PRJ-P1", "alice", 2, false, day1, ready),
		// Priority 3: blocked by BOTH an open blocker (PRJ-R1) and an open child (PRJ-R2).
		rankItem("jira:acme", "PRJ-BOTH", "Blocked by blocker and child", "Task", "To Do", "EPIC-A", "alice", 3, false, day1, ready, "PRJ-R1"),
		// Ready child of PRJ-BOTH (priority 4, so ranks last).
		rankItem("jira:acme", "PRJ-R3", "Low ready child", "Task", "To Do", "PRJ-BOTH", "alice", 4, false, day1, ready),
		// Blocked AND failing another rule (must stay hidden even with --include-blocked):
		rankItem("jira:acme", "PRJ-NOLAB", "Blocked missing label", "Task", "To Do", "EPIC-A", "alice", 0, false, day1, nil, "PRJ-R2"),
		rankItem("jira:acme", "PRJ-EXCL", "Blocked excluded label", "Task", "To Do", "EPIC-A", "alice", 0, false, day1, []string{"agent-ready", "needs-human"}, "PRJ-R2"),
		rankItem("jira:acme", "PRJ-STAT", "Blocked wrong status", "Task", "In Progress", "EPIC-A", "alice", 0, false, day1, ready, "PRJ-R2"),
		rankItem("jira:acme", "PRJ-WHO", "Blocked foreign assignee", "Task", "To Do", "EPIC-A", "bob", 0, false, day1, ready, "PRJ-R2"),
		rankItem("jira:acme", "PRJ-DONE", "Blocked done item", "Task", "Done", "EPIC-A", "alice", 0, true, day1, ready, "PRJ-R2"),
		rankItem("jira:acme", "PRJ-EPIC", "Blocked epic", "Epic", "To Do", "EPIC-A", "alice", 0, false, day1, ready, "PRJ-R2"),
		rankItem("jira:acme", "PRJ-CLAIM", "Blocked claimed", "Task", "To Do", "EPIC-A", "alice", 0, false, day1, ready, "PRJ-R2"),
		deferredBlocked,
	}

	seedDB(t, dbPath, func(st *store.Store) {
		ctx := context.Background()
		if err := st.UpsertItems(ctx, "jira:acme", items); err != nil {
			t.Fatal(err)
		}
		if err := st.InsertClaim(ctx, store.Claim{
			Source:    "jira:acme",
			ID:        "PRJ-CLAIM",
			State:     store.Started,
			ClaimedAt: day1,
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetSyncState(ctx, "jira:acme", day1, day1); err != nil {
			t.Fatal(err)
		}
		if err := st.SetMe(ctx, "jira:acme", "alice"); err != nil {
			t.Fatal(err)
		}
	})
	return cfgPath, dbPath
}

func TestNextIncludeBlockedTable(t *testing.T) {
	cfgPath, dbPath := includeBlockedFixture(t, nil)
	pinNowUTC(t, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))

	// Without --include-blocked: only ready items, no STATE/UNMET columns.
	useHerdrGH(t, emptyWorkspaces, emptyTabs, emptyPRs)
	defOut, stderr, code := runCmd(t, "next", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("default next exit = %d, stderr = %s", code, stderr)
	}
	defLines := rankedTableRows(defOut)
	wantDefault := []string{"PRJ-R1", "PRJ-R2", "PRJ-R3"}
	if len(defLines) != len(wantDefault) {
		t.Fatalf("default rows = %d, want %d\n%s", len(defLines), len(wantDefault), defOut)
	}
	for i, id := range wantDefault {
		if fields := strings.Fields(defLines[i]); len(fields) < 2 || fields[1] != id {
			t.Fatalf("default row %d = %q, want id %s\n%s", i, defLines[i], id, defOut)
		}
	}
	for _, hidden := range []string{"STATE", "UNMET"} {
		if strings.Contains(defOut, hidden) {
			t.Fatalf("default output unexpectedly contains %q:\n%s", hidden, defOut)
		}
	}

	// With --include-blocked: mixed ready and blocked-only items in rank order.
	useHerdrGH(t, emptyWorkspaces, emptyTabs, emptyPRs)
	out, stderr, code := runCmd(t, "next", "--include-blocked", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("include-blocked next exit = %d, stderr = %s", code, stderr)
	}
	if !strings.Contains(out, "STATE") || !strings.Contains(out, "UNMET") {
		t.Fatalf("missing STATE/UNMET headers:\n%s", out)
	}
	lines := rankedTableRows(out)
	// Rank order (priority asc, unblocks desc, parent_rank asc, created asc):
	// 1. PRJ-B0   (pri=0, blocked: blocker PRJ-R2 is not done)
	// 2. PRJ-R1   (pri=1, unblocks=1 [PRJ-BOTH], ready)
	// 3. PRJ-P1   (pri=1, unblocks=0, blocked: has open child PRJ-R2)
	// 4. PRJ-R2   (pri=2, ready)
	// 5. PRJ-BOTH (pri=3, blocked: blocker PRJ-R1 is not done; has open child PRJ-R3)
	// 6. PRJ-R3   (pri=4, ready)
	wantRows := []struct {
		id    string
		state string
		unmet string
	}{
		{id: "PRJ-B0", state: "blocked", unmet: "blocker PRJ-R2 is not done"},
		{id: "PRJ-R1", state: "ready"},
		{id: "PRJ-P1", state: "blocked", unmet: "has open child PRJ-R2"},
		{id: "PRJ-R2", state: "ready"},
		{id: "PRJ-BOTH", state: "blocked", unmet: "blocker PRJ-R1 is not done; has open child PRJ-R3"},
		{id: "PRJ-R3", state: "ready"},
	}
	if len(lines) != len(wantRows) {
		t.Fatalf("rows = %d, want %d\n%s", len(lines), len(wantRows), out)
	}
	for i, want := range wantRows {
		if !strings.Contains(lines[i], want.id) {
			t.Fatalf("row %d = %q, want id %s\n%s", i, lines[i], want.id, out)
		}
		if !strings.Contains(lines[i], want.state) {
			t.Fatalf("row %d = %q, want state %s\n%s", i, lines[i], want.state, out)
		}
		if want.unmet != "" && !strings.Contains(lines[i], want.unmet) {
			t.Fatalf("row %d = %q, want unmet %q\n%s", i, lines[i], want.unmet, out)
		}
	}
	// Items failing any other rule alongside blockers stay hidden.
	for _, hidden := range []string{"PRJ-NOLAB", "PRJ-EXCL", "PRJ-STAT", "PRJ-WHO", "PRJ-DONE", "PRJ-EPIC", "PRJ-CLAIM", "PRJ-DEF"} {
		if strings.Contains(out, hidden) {
			t.Fatalf("output unexpectedly included ineligible item %s:\n%s", hidden, out)
		}
	}
	// Deferred summary still reports PRJ-DEF.
	if !strings.Contains(out, "1 deferred (earliest 2026-12-01)") {
		t.Fatalf("missing deferred summary:\n%s", out)
	}

	// Limit -n applies to the combined ranked list.
	useHerdrGH(t, emptyWorkspaces, emptyTabs, emptyPRs)
	limited, stderr, code := runCmd(t, "next", "--include-blocked", "-n", "2", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("limited exit = %d, stderr = %s", code, stderr)
	}
	limLines := rankedTableRows(limited)
	if len(limLines) != 2 || !strings.Contains(limLines[0], "PRJ-B0") || !strings.Contains(limLines[1], "PRJ-R1") {
		t.Fatalf("limited rows = %v\n%s", limLines, limited)
	}

	// Custom rank_order interleaves ready and blocked items by that order.
	unblocksCfg, unblocksDB := includeBlockedFixture(t, []string{"unblocks", "parent_rank", "priority", "created"})
	useHerdrGH(t, emptyWorkspaces, emptyTabs, emptyPRs)
	reordered, stderr, code := runCmd(t, "next", "--include-blocked", "--config", unblocksCfg, "--db", unblocksDB)
	if code != ExitOK || stderr != "" {
		t.Fatalf("custom rank_order exit = %d, stderr = %s", code, stderr)
	}
	reorderedLines := rankedTableRows(reordered)
	// PRJ-R2 unblocks 8 (ready), PRJ-R1 unblocks 1 (ready), then unblocks=0 in EPIC-A (PRJ-B0, PRJ-P1, PRJ-BOTH, PRJ-R3).
	wantReordered := []string{"PRJ-R2", "PRJ-R1", "PRJ-B0", "PRJ-P1", "PRJ-BOTH", "PRJ-R3"}
	if len(reorderedLines) != len(wantReordered) {
		t.Fatalf("reordered rows = %d, want %d\n%s", len(reorderedLines), len(wantReordered), reordered)
	}
	for i, id := range wantReordered {
		if fields := strings.Fields(reorderedLines[i]); len(fields) < 2 || fields[1] != id {
			t.Fatalf("reordered row %d = %q, want id %s\n%s", i, reorderedLines[i], id, reordered)
		}
	}
}

func rankedTableRows(stdout string) []string {
	var rows []string
	for _, line := range dataLines(stdout) {
		if strings.Contains(line, "deferred (earliest ") {
			continue
		}
		rows = append(rows, line)
	}
	return rows
}

func TestNextIncludeBlockedJSON(t *testing.T) {
	cfgPath, dbPath := includeBlockedFixture(t, nil)
	pinNowUTC(t, time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))

	// Default --json is unchanged: only ready items, no state/unmetChecks fields.
	useHerdrGH(t, emptyWorkspaces, emptyTabs, emptyPRs)
	defOut, stderr, code := runCmd(t, "next", "--json", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK {
		t.Fatalf("default json exit = %d, stderr = %s", code, stderr)
	}
	var defRows []map[string]any
	if err := json.Unmarshal([]byte(defOut), &defRows); err != nil {
		t.Fatalf("unmarshal default json: %v\n%s", err, defOut)
	}
	if len(defRows) != 3 {
		t.Fatalf("default json rows = %d, want 3\n%s", len(defRows), defOut)
	}
	for _, row := range defRows {
		if _, ok := row["state"]; ok {
			t.Fatalf("default json row has state: %#v", row)
		}
		if _, ok := row["unmetChecks"]; ok {
			t.Fatalf("default json row has unmetChecks: %#v", row)
		}
	}

	// --include-blocked --json includes state and unmetChecks.
	useHerdrGH(t, emptyWorkspaces, emptyTabs, emptyPRs)
	out, stderr, code := runCmd(t, "next", "--include-blocked", "--json", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK {
		t.Fatalf("include-blocked json exit = %d, stderr = %s", code, stderr)
	}
	type jsonCheck struct {
		Rule   string `json:"rule"`
		Detail string `json:"detail"`
	}
	type jsonRow struct {
		ID          string      `json:"id"`
		State       string      `json:"state"`
		UnmetChecks []jsonCheck `json:"unmetChecks"`
	}
	var rows []jsonRow
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		t.Fatalf("unmarshal json: %v\n%s", err, out)
	}
	wantIDs := []string{"PRJ-B0", "PRJ-R1", "PRJ-P1", "PRJ-R2", "PRJ-BOTH", "PRJ-R3"}
	if len(rows) != len(wantIDs) {
		t.Fatalf("rows = %d, want %d\n%s", len(rows), len(wantIDs), out)
	}
	for i, id := range wantIDs {
		if rows[i].ID != id {
			t.Fatalf("row %d id = %q, want %q\n%s", i, rows[i].ID, id, out)
		}
	}
	// PRJ-B0: blocked by blocker.
	if rows[0].State != "blocked" || len(rows[0].UnmetChecks) != 1 ||
		rows[0].UnmetChecks[0].Rule != "blockers" ||
		rows[0].UnmetChecks[0].Detail != "blocker PRJ-R2 is not done" {
		t.Fatalf("row 0 = %+v", rows[0])
	}
	// PRJ-R1: ready, no unmet checks.
	if rows[1].State != "ready" || len(rows[1].UnmetChecks) != 0 {
		t.Fatalf("row 1 = %+v", rows[1])
	}
	// PRJ-P1: blocked by open child.
	if rows[2].State != "blocked" || len(rows[2].UnmetChecks) != 1 ||
		rows[2].UnmetChecks[0].Rule != "children" ||
		rows[2].UnmetChecks[0].Detail != "has open child PRJ-R2" {
		t.Fatalf("row 2 = %+v", rows[2])
	}
	// PRJ-BOTH: blocked by both blocker and open child.
	if rows[4].State != "blocked" || len(rows[4].UnmetChecks) != 2 ||
		rows[4].UnmetChecks[0].Rule != "blockers" || rows[4].UnmetChecks[0].Detail != "blocker PRJ-R1 is not done" ||
		rows[4].UnmetChecks[1].Rule != "children" || rows[4].UnmetChecks[1].Detail != "has open child PRJ-R3" {
		t.Fatalf("row 4 = %+v", rows[4])
	}
}

func TestNextIncludeBlockedUsage(t *testing.T) {
	cfgPath := writeNextConfig(t, nextSource{name: "acme"})
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	for _, tc := range []struct {
		name string
		args []string
	}{
		{name: "with explain", args: []string{"next", "--include-blocked", "--explain", "PRJ-1"}},
		{name: "with deferred", args: []string{"next", "--include-blocked", "--deferred"}},
		{name: "with human", args: []string{"next", "--include-blocked", "--human"}},
		{name: "with only-label", args: []string{"next", "--include-blocked", "--only-label", "needs-human"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := append(tc.args, "--config", cfgPath, "--db", dbPath)
			_, stderr, code := runCmd(t, args...)
			if code != ExitUsage || !strings.Contains(stderr, "--include-blocked") {
				t.Fatalf("exit = %d, stderr = %q", code, stderr)
			}
		})
	}
}

func TestStartAndTickNeverSelectBlockedItems(t *testing.T) {
	cfgPath, cwd := writeStartConfig(t, "", "")
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	readyLabels := []string{"agent-ready"}

	// Blocked items have higher priority (0) than the ready item (2).
	blockerBlocked := rankItem("jira:acme", "PRJ-B", "Urgent blocked by PRJ-1", "Task", "To Do", "EPIC-A", "alice", 0, false, day1, readyLabels, "PRJ-1")
	childBlocked := rankItem("jira:acme", "PRJ-P", "Urgent parent with open child", "Task", "To Do", "EPIC-A", "alice", 0, false, day1, readyLabels)
	readyChild := rankItem("jira:acme", "PRJ-1", "Fix it", "Task", "To Do", "PRJ-P", "alice", 2, false, day1, readyLabels)

	src := &fake.Source{
		SourceName: "jira:acme",
		Account:    "alice",
		Items: map[string]source.Item{
			"PRJ-B": blockerBlocked,
			"PRJ-P": childBlocked,
			"PRJ-1": readyChild,
		},
	}
	useSources(t, map[string]*fake.Source{"acme": src})

	seedDB(t, dbPath, func(st *store.Store) {
		ctx := context.Background()
		if err := st.UpsertItems(ctx, "jira:acme", []source.Item{blockerBlocked, childBlocked, readyChild}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetSyncState(ctx, "jira:acme", day1, day1); err != nil {
			t.Fatal(err)
		}
		if err := st.SetMe(ctx, "jira:acme", "alice"); err != nil {
			t.Fatal(err)
		}
	})

	// Confirm --include-blocked ranks the blocked items ahead of PRJ-1.
	useHerdrGH(t, emptyWorkspaces, emptyTabs, emptyPRs)
	nextOut, stderr, code := runCmd(t, "next", "--include-blocked", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("next --include-blocked exit = %d, stderr = %s", code, stderr)
	}
	lines := dataLines(nextOut)
	if len(lines) != 3 || !strings.Contains(lines[0], "PRJ-B") || !strings.Contains(lines[1], "PRJ-P") || !strings.Contains(lines[2], "PRJ-1") {
		t.Fatalf("unexpected --include-blocked order:\n%s", nextOut)
	}

	// start refuses both blocked items and never claims them.
	for _, tc := range []struct {
		id   string
		want string
	}{
		{id: "PRJ-B", want: "blocker PRJ-1 is not done"},
		{id: "PRJ-P", want: "has open child PRJ-1"},
	} {
		t.Run("start refuses "+tc.id, func(t *testing.T) {
			mock := executor.NewMockExecutor()
			mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
			mock.ExpectCommandWithArgs("herdr", "workspace", "list").WillSucceed(rankWorkspaces, 0).Build()
			mock.ExpectCommandWithArgs("herdr", "tab", "list").WillSucceed(emptyTabs, 0).Build()
			mock.ExpectCommandWithArgs("herdr", "pane", "list").WillSucceed(emptyPanes, 0).Build()
			mock.ExpectCommand("gh").WillSucceed(emptyPRs, 0).Build()
			mock.ExpectCommandWithArgs("git", "-C", cwd, "status", "--porcelain").WillSucceed("", 0).Build()
			useExec(t, mock)
			_, stderr, code := runCmd(t, "start", tc.id, "--apply", "--config", cfgPath, "--db", dbPath)
			if code != ExitStartRefused || !strings.Contains(stderr, tc.want) {
				t.Fatalf("start %s exit = %d, stderr = %q, want %q", tc.id, code, stderr, tc.want)
			}
			assertNoClaimCall(t, src)
		})
	}

	// tick selects PRJ-1 (the lower-priority ready item), never PRJ-B or PRJ-P.
	t.Run("tick skips higher-priority blocked items and selects ready item", func(t *testing.T) {
		mock := tickMock(t, emptyTabs, true, cwd)
		stdout, stderr, code := runCmd(t, "tick", "--apply", "--config", cfgPath, "--db", dbPath)
		if code != ExitOK || stderr != "" {
			t.Fatalf("tick exit = %d, stderr = %s, stdout = %s", code, stderr, stdout)
		}
		if !strings.Contains(stdout, "started PRJ-1 in factory/PRJ-1\n") {
			t.Fatalf("tick stdout = %q", stdout)
		}
		if err := mock.AssertExpectationsMet(); err != nil {
			t.Fatal(err)
		}
	})

	// When only blocked items exist, tick reports no ready items and claims nothing.
	t.Run("tick with only blocked items is idle", func(t *testing.T) {
		onlyBlockedDB := filepath.Join(t.TempDir(), "factory.db")
		blockedSrc := &fake.Source{
			SourceName: "jira:acme",
			Account:    "alice",
			Items: map[string]source.Item{
				"PRJ-OPEN": rankItem("jira:acme", "PRJ-OPEN", "In progress blocker", "Task", "In Progress", "EPIC-A", "alice", 2, false, day1, readyLabels),
				"PRJ-B":    rankItem("jira:acme", "PRJ-B", "Blocked by in-progress item", "Task", "To Do", "EPIC-A", "alice", 0, false, day1, readyLabels, "PRJ-OPEN"),
			},
		}
		useSources(t, map[string]*fake.Source{"acme": blockedSrc})
		mock := executor.NewMockExecutor()
		mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
		mock.ExpectCommandWithArgs("herdr", "workspace", "list").WillSucceed(rankWorkspaces, 0).Build()
		mock.ExpectCommandWithArgs("herdr", "tab", "list").WillSucceed(emptyTabs, 0).Build()
		mock.ExpectCommandWithArgs("herdr", "pane", "list").WillSucceed(emptyPanes, 0).Build()
		mock.ExpectCommand("gh").WillSucceed(emptyPRs, 0).Build()
		useExec(t, mock)
		stdout, stderr, code := runCmd(t, "tick", "--apply", "--config", cfgPath, "--db", onlyBlockedDB)
		if code != ExitOK || stderr != "" {
			t.Fatalf("tick idle exit = %d, stderr = %s, stdout = %s", code, stderr, stdout)
		}
		if stdout != "no ready items\n" {
			t.Fatalf("tick idle stdout = %q, want %q", stdout, "no ready items\n")
		}
		assertNoClaimCall(t, blockedSrc)
	})
}
