package tick

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/factory/internal/config"
	"github.com/chorong-sh/chorong/factory/internal/gh"
	"github.com/chorong-sh/chorong/factory/internal/herdr"
	"github.com/chorong-sh/chorong/factory/internal/source"
	"github.com/chorong-sh/chorong/factory/internal/start"
	"github.com/chorong-sh/chorong/factory/internal/store"
	"github.com/chorong-sh/chorong/factory/internal/verify"
)

func TestSettleClosesIdleTabAndDoesNotStart(t *testing.T) {
	env := newTickEnv(t, []source.Item{readyItem("PRJ-123", "Ship it")}, true, true)
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-123",
		AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
	}}
	env.pulls.merged = ghPR("[PRJ-123] ship")
	seedClaim(t, env.st, "PRJ-123", store.Started, env.now, "w1:t1", "w1")

	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if got := env.src.finishIDs(); len(got) != 1 || got[0] != "PRJ-123" {
		t.Fatalf("finishes = %v", got)
	}
	if got := claimRow(t, env.st, "PRJ-123"); got.State != store.Done {
		t.Fatalf("claim = %+v", got)
	}
	if got := env.herd.closedTabs(); len(got) != 1 || got[0] != "w1:t1" {
		t.Fatalf("closed = %v", got)
	}
	if env.out.String() != "tab_closed\nclosed tab PRJ-123 (w1:t1)\n" {
		t.Fatalf("stdout = %q", env.out.String())
	}
	if len(env.herd.createdTabs()) != 0 || len(env.herd.agentArgs()) != 0 {
		t.Fatalf("started tabs %v args %v", env.herd.createdTabs(), env.herd.agentArgs())
	}
	if env.pulls.allCalls != 0 || env.pulls.mergedCalls != 1 {
		t.Fatalf("merged calls = %d, all calls = %d", env.pulls.mergedCalls, env.pulls.allCalls)
	}
	assertNoTickRun(t, env.st)
}

func TestSettleLeavesWorkingTabOpen(t *testing.T) {
	env := newTickEnv(t, []source.Item{readyItem("PRJ-123", "Ship it")}, true, true)
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-123",
		AgentStatus: herdr.AgentStatusWorking, PaneCount: 1,
	}}
	env.pulls.merged = ghPR("[PRJ-123] ship")
	seedClaim(t, env.st, "PRJ-123", store.Started, env.now, "w1:t1", "w1")

	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if got := env.herd.closedTabs(); len(got) != 0 {
		t.Fatalf("closed = %v", got)
	}
	if env.out.String() != "left tab PRJ-123 (w1:t1) open: agent is working\n" {
		t.Fatalf("stdout = %q", env.out.String())
	}
	if got := claimRow(t, env.st, "PRJ-123"); got.State != store.Done {
		t.Fatalf("claim = %+v", got)
	}
}

func TestTickClosesIdleTabBeforeIdleLine(t *testing.T) {
	env := newTickEnv(t, []source.Item{readyItem("PRJ-123", "Ship it")}, true, true)
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-123",
		AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
	}}
	env.pulls.merged = ghPR("[PRJ-123] ship")
	seedClaim(t, env.st, "PRJ-123", store.Started, env.now, "w1:t1", "w1")

	if err := env.eng.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if env.out.String() != "tab_closed\nclosed tab PRJ-123 (w1:t1)\nno ready items\n" {
		t.Fatalf("stdout = %q", env.out.String())
	}
	if got := env.herd.closedTabs(); len(got) != 1 || got[0] != "w1:t1" {
		t.Fatalf("closed = %v", got)
	}
}

func TestSettlePrintsUnblockedDependent(t *testing.T) {
	next := readyItem("PRJ-2", "Next")
	next.BlockedBy = []source.BlockRef{{ID: "PRJ-1"}}
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Blocker"), next}, true, true)
	env.pulls.merged = ghPR("[PRJ-1] ship")
	seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "", "")

	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if env.out.String() != "unblocked PRJ-2\n" {
		t.Fatalf("stdout = %q", env.out.String())
	}
	if got := env.src.claimIDs(); len(got) != 0 {
		t.Fatalf("claims = %v", got)
	}
}

func TestSettleSkipsDependentStillBlocked(t *testing.T) {
	next := readyItem("PRJ-2", "Next")
	next.BlockedBy = []source.BlockRef{{ID: "PRJ-1"}, {ID: "PRJ-3"}}
	env := newTickEnv(t, []source.Item{
		readyItem("PRJ-1", "Blocker"),
		next,
		readyItem("PRJ-3", "Other"),
	}, true, true)
	env.pulls.merged = ghPR("[PRJ-1] ship")
	seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "", "")

	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if env.out.String() != "" {
		t.Fatalf("stdout = %q", env.out.String())
	}
}

func TestSettleUnblocksAfterEveryBlockerMerges(t *testing.T) {
	next := readyItem("PRJ-2", "Next")
	next.BlockedBy = []source.BlockRef{{ID: "PRJ-1"}, {ID: "PRJ-3"}}
	env := newTickEnv(t, []source.Item{
		readyItem("PRJ-1", "One"),
		next,
		readyItem("PRJ-3", "Three"),
	}, true, true)
	env.pulls.merged = []gh.PR{
		pullRequest("[PRJ-1] ship", true),
		{
			Repo: "acme/widgets", Number: 3, Title: "[PRJ-3] ship", URL: "https://example.test/pull/3", Merged: true,
			CreatedAt: env.now.Add(-2 * time.Hour), MergedAt: env.now.Add(-time.Hour),
		},
	}
	seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "", "")
	seedClaim(t, env.st, "PRJ-3", store.Started, env.now.Add(-time.Minute), "", "")

	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if strings.Count(env.out.String(), "unblocked PRJ-2\n") != 1 {
		t.Fatalf("stdout = %q", env.out.String())
	}
	if claimRow(t, env.st, "PRJ-1").State != store.Done || claimRow(t, env.st, "PRJ-3").State != store.Done {
		t.Fatal("claims were not both done")
	}
}

func TestSettleSkipsFinishWhenDisabledOrDone(t *testing.T) {
	t.Run("disabled", func(t *testing.T) {
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, false)
		env.pulls.merged = ghPR("[PRJ-1] ship")
		seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "", "")
		if err := env.eng.Settle(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
		if got := env.src.finishIDs(); len(got) != 0 {
			t.Fatalf("finishes = %v", got)
		}
		if env.out.String() != "" {
			t.Fatalf("stdout = %q", env.out.String())
		}
	})
	t.Run("already done", func(t *testing.T) {
		item := readyItem("PRJ-1", "Ship")
		item.Done = true
		item.State = "Done"
		env := newTickEnv(t, []source.Item{item}, true, true)
		env.pulls.merged = ghPR("[PRJ-1] ship")
		seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "", "")
		if err := env.eng.Settle(context.Background(), nil); err != nil {
			t.Fatal(err)
		}
		if got := env.src.finishIDs(); len(got) != 0 {
			t.Fatalf("finishes = %v", got)
		}
	})
}

func TestSettleNamedIDSearchesEveryMergedPullRequest(t *testing.T) {
	env := newTickEnv(t, []source.Item{readyItem("PRJ-9", "Old")}, true, true)
	old := time.Date(2020, 1, 15, 0, 0, 0, 0, time.UTC)
	prs := ghPR("[PRJ-9] ship")
	prs[0].MergedAt = old
	env.pulls.byTitle = prs
	seedClaim(t, env.st, "PRJ-9", store.HandedOff, env.now, "", "")

	if err := env.eng.Settle(context.Background(), []string{"PRJ-9"}); err != nil {
		t.Fatal(err)
	}
	if !old.Before(env.now.Add(-defaultTickLookback)) {
		t.Fatalf("merged at %s is inside the %s window ending %s", old, defaultTickLookback, env.now)
	}
	if env.pulls.mergedCalls != 0 || env.pulls.allCalls != 0 || env.pulls.titleCalls != 1 {
		t.Fatalf("window = %d, all = %d, title = %d", env.pulls.mergedCalls, env.pulls.allCalls, env.pulls.titleCalls)
	}
	if len(env.pulls.titleIDs) != 1 || env.pulls.titleIDs[0] != "PRJ-9" {
		t.Fatalf("title ids = %v", env.pulls.titleIDs)
	}
	if got := env.src.finishIDs(); len(got) != 1 || got[0] != "PRJ-9" {
		t.Fatalf("finishes = %v", got)
	}
	if claimRow(t, env.st, "PRJ-9").State != store.Done {
		t.Fatal("claim was not done")
	}
}

func TestSettleNamedIDWithoutPullRequestChangesNothing(t *testing.T) {
	env := newTickEnv(t, []source.Item{
		readyItem("PRJ-1", "One"),
		readyItem("PRJ-9", "Missing"),
	}, true, true)
	env.pulls.byTitle = ghPR("[PRJ-1] ship")
	seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "", "")
	seedClaim(t, env.st, "PRJ-9", store.Started, env.now, "", "")

	err := env.eng.Settle(context.Background(), []string{"PRJ-1", "PRJ-9"})
	if err == nil || !strings.Contains(err.Error(), "settle PRJ-9: expected a merged pull request, found none") {
		t.Fatalf("error = %v", err)
	}
	if claimRow(t, env.st, "PRJ-1").State != store.Started || claimRow(t, env.st, "PRJ-9").State != store.Started {
		t.Fatal("a claim changed")
	}
	if got := env.src.finishIDs(); len(got) != 0 {
		t.Fatalf("finishes = %v", got)
	}
}

func TestSettleUnknownID(t *testing.T) {
	env := newTickEnv(t, nil, true, true)
	env.pulls.allMerged = ghPR("[PRJ-9] ship")
	err := env.eng.Settle(context.Background(), []string{"PRJ-9"})
	if err == nil || !strings.Contains(err.Error(), "settle PRJ-9: expected one item, found none") {
		t.Fatalf("error = %v", err)
	}
}

func TestSettleRepeatedID(t *testing.T) {
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "One")}, true, true)
	err := env.eng.Settle(context.Background(), []string{"PRJ-1", "PRJ-1"})
	if err == nil || !strings.Contains(err.Error(), "expected distinct ids, found PRJ-1 repeated") {
		t.Fatalf("error = %v", err)
	}
	if env.pulls.allCalls != 0 {
		t.Fatalf("all calls = %d", env.pulls.allCalls)
	}
}

func TestSettleFinishErrorStillClosesClaim(t *testing.T) {
	env := newTickEnv(t, []source.Item{readyItem("PRJ-123", "Ship it")}, true, true)
	env.pulls.merged = ghPR("[PRJ-123] ship")
	env.src.finishErr = errors.New("finish broke")
	seedClaim(t, env.st, "PRJ-123", store.Started, env.now, "", "")
	var logs bytes.Buffer
	restore := captureLog(t, &logs)
	t.Cleanup(restore)

	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if claimRow(t, env.st, "PRJ-123").State != store.Done {
		t.Fatal("claim was not done")
	}
	if !bytes.Contains(logs.Bytes(), []byte("finish on merge failed")) || !bytes.Contains(logs.Bytes(), []byte("finish broke")) {
		t.Fatalf("log = %q", logs.String())
	}
	if env.out.String() != "" {
		t.Fatalf("stdout = %q", env.out.String())
	}
}

func TestSettleMissingRecordedTabDoesNotCloseAnother(t *testing.T) {
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t9", WorkspaceID: "w1", Label: "PRJ-1",
		AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
	}}
	env.pulls.merged = ghPR("[PRJ-1] ship")
	seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "w1:t-gone", "w1")

	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if got := env.herd.closedTabs(); len(got) != 0 {
		t.Fatalf("closed = %v", got)
	}
}

func TestSettleClosesLabelTabWhenClaimHasNone(t *testing.T) {
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t9", WorkspaceID: "w1", Label: "PRJ-1",
		AgentStatus: herdr.AgentStatusDone, PaneCount: 1,
	}}
	env.pulls.byTitle = ghPR("[PRJ-1] ship")

	if err := env.eng.Settle(context.Background(), []string{"PRJ-1"}); err != nil {
		t.Fatal(err)
	}
	if got := env.herd.closedTabs(); len(got) != 1 || got[0] != "w1:t9" {
		t.Fatalf("closed = %v", got)
	}
	assertNoClaim(t, env.st, "PRJ-1")
	if env.out.String() != "tab_closed\nclosed tab PRJ-1 (w1:t9)\n" {
		t.Fatalf("stdout = %q", env.out.String())
	}
}

func TestSettleTabAlreadyGone(t *testing.T) {
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
		AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
	}}
	env.herd.closeErr = herdr.ErrTabNotFound
	env.pulls.merged = ghPR("[PRJ-1] ship")
	seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "w1:t1", "w1")

	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if env.out.String() != "" {
		t.Fatalf("stdout = %q", env.out.String())
	}
}

func TestSettleRequiresCloserWhenTabShouldClose(t *testing.T) {
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
	env.eng.Closer = nil
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
		AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
	}}
	env.pulls.merged = ghPR("[PRJ-1] ship")
	seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "w1:t1", "w1")

	err := env.eng.Settle(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "expected a tab closer, found nil") {
		t.Fatalf("error = %v", err)
	}
}

func TestSettleReleasesDoneClaimWithoutMergedPullRequest(t *testing.T) {
	item := readyItem("PRJ-1", "Already done")
	item.Done = true
	item.State = "Done"
	open := readyItem("PRJ-2", "Still open")
	env := newTickEnv(t, []source.Item{item, open}, true, true)
	seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "w1:t1", "w1")
	seedClaim(t, env.st, "PRJ-2", store.Started, env.now, "", "")

	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Released {
		t.Fatalf("PRJ-1 claim = %+v", got)
	}
	if got := claimRow(t, env.st, "PRJ-2"); got.State != store.Started {
		t.Fatalf("PRJ-2 claim = %+v", got)
	}
	if got := env.src.finishIDs(); len(got) != 0 {
		t.Fatalf("finishes = %v", got)
	}
	if got := env.herd.closedTabs(); len(got) != 0 {
		t.Fatalf("closed = %v", got)
	}
	if env.out.String() != "released PRJ-1\n" {
		t.Fatalf("stdout = %q", env.out.String())
	}
	got, err := env.st.Item(context.Background(), "jira:acme", "PRJ-1")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Done || got.State != "Done" {
		t.Fatalf("item = %+v, want it to stay done", got)
	}
}

func TestSettleAcceptsDoneItemWhosePullRequestPredatesTheClaim(t *testing.T) {
	item := readyItem("PRJ-1", "Already done")
	item.Done = true
	item.State = "Done"
	env := newTickEnv(t, []source.Item{item}, true, true)
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
		AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
	}}
	claimedAt := env.now.Add(-time.Hour)
	mergedAt := time.Date(2020, 1, 15, 0, 0, 0, 0, time.UTC)
	if !mergedAt.Before(claimedAt) {
		t.Fatalf("merged at %s does not predate the claim at %s", mergedAt, claimedAt)
	}
	prs := ghPR("[PRJ-1] ship")
	prs[0].MergedAt = mergedAt
	env.pulls.byTitle = prs
	seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "w1:t1", "w1")

	if err := env.eng.Settle(context.Background(), []string{"PRJ-1"}); err != nil {
		t.Fatal(err)
	}
	if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Done || !got.ClaimedAt.Equal(claimedAt) {
		t.Fatalf("claim = %+v", got)
	}
	if got := env.herd.closedTabs(); len(got) != 1 || got[0] != "w1:t1" {
		t.Fatalf("closed = %v", got)
	}
	if got := env.src.finishIDs(); len(got) != 0 {
		t.Fatalf("finishes = %v", got)
	}
	assertTrackerDone(t, env.src, "PRJ-1")
	got, err := env.st.Item(context.Background(), "jira:acme", "PRJ-1")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Done || got.State != "Done" {
		t.Fatalf("mirror item = %+v, want it to stay done", got)
	}
}

func TestSettleDoneItemWithMergedPullRequestStaysDone(t *testing.T) {
	item := readyItem("PRJ-1", "Merged and done")
	item.Done = true
	item.State = "Done"
	env := newTickEnv(t, []source.Item{item}, true, true)
	env.pulls.merged = ghPR("[PRJ-1] ship")
	seedClaim(t, env.st, "PRJ-1", store.HandedOff, env.now, "", "")

	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Done {
		t.Fatalf("claim = %+v", got)
	}
	if strings.Contains(env.out.String(), "released") {
		t.Fatalf("stdout = %q", env.out.String())
	}
}

func TestSettleOKCloseFinishesItem(t *testing.T) {
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
		AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
	}}
	env.herd.closeType = "ok"
	env.pulls.merged = ghPR("[PRJ-1] ship")
	seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "w1:t1", "w1")

	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if got := env.src.finishIDs(); len(got) != 1 || got[0] != "PRJ-1" {
		t.Fatalf("finishes = %v", got)
	}
	assertTrackerDone(t, env.src, "PRJ-1")
	if env.out.String() != "ok\nclosed tab PRJ-1 (w1:t1)\n" {
		t.Fatalf("stdout = %q", env.out.String())
	}
}

func TestSettleUnexpectedCloseStillFinishesItem(t *testing.T) {
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
		AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
	}}
	env.herd.closeErr = errors.New("herdr: boom")
	env.pulls.merged = ghPR("[PRJ-1] ship")
	seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "w1:t1", "w1")

	err := env.eng.Settle(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "herdr: boom") {
		t.Fatalf("Settle() error = %v", err)
	}
	if got := env.src.finishIDs(); len(got) != 1 || got[0] != "PRJ-1" {
		t.Fatalf("finishes = %v", got)
	}
	assertTrackerDone(t, env.src, "PRJ-1")
	if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Done {
		t.Fatalf("claim = %+v", got)
	}
}

func assertTrackerDone(t *testing.T, src *memSource, id string) {
	t.Helper()
	src.mu.Lock()
	it, ok := src.items[id]
	src.mu.Unlock()
	if !ok || !it.Done || it.State != "Done" {
		t.Fatalf("tracker item = %+v, ok = %v", it, ok)
	}
}

func ghPR(title string) []gh.PR {
	return []gh.PR{pullRequest(title, true)}
}

func TestSettleFinishRemovesRowThatLeftQuery(t *testing.T) {
	next := readyItem("PRJ-2", "Next")
	next.BlockedBy = []source.BlockRef{{ID: "PRJ-1"}}
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Blocker"), next}, true, true)
	// The query is statusCategory != Done, so Finish moves PRJ-1 out of it.
	env.src.query = func(it source.Item) bool { return !it.Done }
	env.pulls.merged = ghPR("[PRJ-1] ship")
	seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "", "")

	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if env.out.String() != "unblocked PRJ-2\n" {
		t.Fatalf("stdout = %q", env.out.String())
	}
	if _, err := env.st.Item(context.Background(), "jira:acme", "PRJ-1"); !errors.Is(err, source.ErrNotFound) {
		t.Fatalf("PRJ-1 error = %v, want ErrNotFound", err)
	}
	got, err := env.st.Item(context.Background(), "jira:acme", "PRJ-2")
	if err != nil || len(got.BlockedBy) != 0 {
		t.Fatalf("PRJ-2 = %+v, %v, want no blockers left", got, err)
	}
}

func TestSettleFinishUpdatesRowThatStillMatches(t *testing.T) {
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
	env.pulls.merged = ghPR("[PRJ-1] ship")
	seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "", "")

	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	got, err := env.st.Item(context.Background(), "jira:acme", "PRJ-1")
	if err != nil || !got.Done || got.State != "Done" {
		t.Fatalf("PRJ-1 = %+v, %v, want the done row", got, err)
	}
}

func TestSettleFinishMembershipFailureLogsAndUpdatesRow(t *testing.T) {
	var logBuf bytes.Buffer
	defer captureLog(t, &logBuf)()
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
	env.pulls.merged = ghPR("[PRJ-1] ship")
	seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "", "")
	// The first sync is full and does not ask for IDs; the refresh does.
	env.src.query = func(it source.Item) bool { return !it.Done }
	env.src.idsErr = errors.New("search down")

	if err := env.eng.Settle(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	got, err := env.st.Item(context.Background(), "jira:acme", "PRJ-1")
	if err != nil || !got.Done {
		t.Fatalf("PRJ-1 = %+v, %v, want the done row kept", got, err)
	}
	if !strings.Contains(logBuf.String(), "refresh after finish failed") || !strings.Contains(logBuf.String(), "search down") {
		t.Fatalf("log = %q", logBuf.String())
	}
	if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Done {
		t.Fatalf("claim = %+v", got)
	}
}

func TestTickAndSettleIgnoreUnconfiguredSourceClaims(t *testing.T) {
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
	ctx := context.Background()

	// Seed an active claim from a source not present in env.eng.Config.Sources.
	if err := env.st.InsertClaim(ctx, store.Claim{
		Source: "github:other", ID: "acme/other#9", State: store.Started,
		ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour), Machine: "test-host",
	}); err != nil {
		t.Fatal(err)
	}

	// Tick with an open PR for the configured claim should hand it off and ignore github:other.
	seedClaim(t, env.st, "PRJ-1", store.Started, env.now.Add(-time.Hour), "", "")
	env.pulls.open = ghPR("[PRJ-1] ship")
	if err := env.eng.Tick(ctx); err != nil {
		t.Fatalf("Tick() error = %v", err)
	}
	if got := claimRow(t, env.st, "PRJ-1"); got.State != store.HandedOff {
		t.Fatalf("PRJ-1 claim = %+v, want handed_off", got)
	}

	// Settle with a merged PR for the configured claim should finish it and ignore github:other.
	env.pulls.open = nil
	env.pulls.merged = ghPR("[PRJ-1] ship")
	if err := env.eng.Settle(ctx, nil); err != nil {
		t.Fatalf("Settle() error = %v", err)
	}
	if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Done {
		t.Fatalf("PRJ-1 claim = %+v, want done", got)
	}
}

func TestTickAndSettleMergeModeClaim(t *testing.T) {
	ctx := context.Background()
	next := readyItem("PRJ-2", "Next")
	next.BlockedBy = []source.BlockRef{{ID: "PRJ-1"}}
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship"), next}, true, true)
	env.eng.Config.Sources[0].Cwd = "/repo"
	env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
		AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
	}}
	if err := env.st.InsertClaim(ctx, store.Claim{
		Source:      "jira:acme",
		ID:          "PRJ-1",
		ClaimedAt:   env.now.Add(-time.Hour),
		UpdatedAt:   env.now.Add(-time.Hour),
		Machine:     "test-host",
		TabID:       "w1:t1",
		WorkspaceID: "w1",
		State:       store.Started,
		OutputMode:  config.OutputModeMerge,
	}); err != nil {
		t.Fatal(err)
	}

	var checkedDir, checkedBase, checkedID string
	landed := false
	env.eng.GitMerge = func(_ context.Context, dir, base, id, _ string) (verify.LandedCommit, string, error) {
		checkedDir, checkedBase, checkedID = dir, base, id
		if !landed {
			return verify.LandedCommit{}, "merge: expected a commit referencing " + id + " on origin/" + base + ", found none", nil
		}
		return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
	}

	// Before commit lands, Tick does not settle or hand off the merge claim.
	if err := env.eng.Tick(ctx); err != nil {
		t.Fatalf("Tick() error = %v", err)
	}
	if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Started {
		t.Fatalf("before land: claim state = %s, want started", got.State)
	}
	if checkedBase != "main" || checkedID != "PRJ-1" || checkedDir == "" {
		t.Fatalf("checked = (%q, %q, %q)", checkedDir, checkedBase, checkedID)
	}

	// settle PRJ-1 before commit lands errors clearly.
	if err := env.eng.Settle(ctx, []string{"PRJ-1"}); err == nil || !strings.Contains(err.Error(), "expected a commit referencing PRJ-1 on origin/main, found none") {
		t.Fatalf("Settle(PRJ-1) before land err = %v", err)
	}

	// Once commit lands on origin/main, Settle finishes Jira, closes tab, records finished, and prints unblocked.
	landed = true
	env.out.Reset()
	if err := env.eng.Settle(ctx, nil); err != nil {
		t.Fatalf("Settle() error = %v", err)
	}
	if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Done {
		t.Fatalf("after land: claim = %+v", got)
	}
	if got := env.src.finishIDs(); len(got) != 1 || got[0] != "PRJ-1" {
		t.Fatalf("finishes = %v", got)
	}
	if got := env.herd.closedTabs(); len(got) != 1 || got[0] != "w1:t1" {
		t.Fatalf("closed = %v", got)
	}
	finished, err := env.st.FinishedItems(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(finished) != 1 || finished[0].ID != "PRJ-1" {
		t.Fatalf("finished = %+v", finished)
	}
	if !strings.Contains(env.out.String(), "unblocked PRJ-2\n") {
		t.Fatalf("stdout = %q", env.out.String())
	}
}

func TestSettleIDMergeModeRemoteLane(t *testing.T) {
	ctx := context.Background()
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
	env.eng.Config.Lanes = []config.Lane{{
		Name:     "mac",
		Machine:  "mac-box",
		Checkout: "/remote/repo",
		Exec:     []string{"ssh", "mac-box"},
		Output:   config.Output{Mode: config.OutputModeMerge},
	}}
	remoteHerd := &fakeHerd{}
	env.eng.Machine = func(machine string) (LaneMachine, error) {
		if machine != "mac-box" {
			t.Fatalf("machine = %q", machine)
		}
		return LaneMachine{Sessions: remoteHerd, Closer: remoteHerd, Agent: remoteHerd}, nil
	}
	if err := env.st.InsertClaim(ctx, store.Claim{
		Source:     "jira:acme",
		ID:         "PRJ-1",
		ClaimedAt:  env.now.Add(-time.Hour),
		UpdatedAt:  env.now.Add(-time.Hour),
		Machine:    "mac-box",
		Lane:       "mac",
		State:      store.Started,
		OutputMode: config.OutputModeMerge,
	}); err != nil {
		t.Fatal(err)
	}

	var gotLane string
	var gotDir string
	env.eng.RemoteGitMerge = func(lane config.Lane) (MergeChecker, error) {
		gotLane = lane.Name
		return func(_ context.Context, dir, _, _, _ string) (verify.LandedCommit, string, error) {
			gotDir = dir
			return verify.LandedCommit{SHA: "def5678", Subject: "[PRJ-1] Remote ship"}, "", nil
		}, nil
	}

	if err := env.eng.Settle(ctx, []string{"PRJ-1"}); err != nil {
		t.Fatalf("Settle(PRJ-1) error = %v", err)
	}
	if gotLane != "mac" || gotDir != "/remote/repo" {
		t.Fatalf("lane = %q, dir = %q", gotLane, gotDir)
	}
	if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Done {
		t.Fatalf("claim = %+v", got)
	}
}

func TestSettleOneSelfSettleClosesTabLast(t *testing.T) {
	ctx := context.Background()
	next := readyItem("PRJ-2", "Next")
	next.BlockedBy = []source.BlockRef{{ID: "PRJ-1"}}
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship"), next}, true, true)
	env.eng.Config.CallerPaneID = "w1:p1"
	env.eng.Config.Lanes = []config.Lane{{
		Name:     "linux",
		Checkout: env.eng.Config.Sources[0].Cwd,
		Output:   config.Output{Mode: config.OutputModeMerge},
	}}
	env.eng.Config.LaneOrder = config.LaneOrder{Default: []string{"linux"}}
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
		AgentStatus: herdr.AgentStatusWorking, PaneCount: 1,
	}}
	env.herd.panes = []herdr.Pane{{
		ID: "w1:p1", TabID: "w1:t1", WorkspaceID: "w1", AgentStatus: herdr.AgentStatusWorking,
	}}
	wtDir := "/repo/.worktrees/PRJ-1"
	if err := env.st.InsertClaim(ctx, store.Claim{
		Source:      "jira:acme",
		ID:          "PRJ-1",
		ClaimedAt:   env.now.Add(-time.Hour),
		UpdatedAt:   env.now.Add(-time.Hour),
		Machine:     "test-host",
		Lane:        "linux",
		TabID:       "w1:t1",
		WorkspaceID: "w1",
		Worktree:    wtDir,
		State:       store.Started,
		OutputMode:  config.OutputModeMerge,
	}); err != nil {
		t.Fatal(err)
	}
	env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
		return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
	}
	env.eng.Git = func(_ context.Context, _ string) (string, error) { return "", nil }
	var order []string
	env.eng.WorktreeRemove = func(_ context.Context, _, dir string) error {
		if dir != wtDir {
			t.Fatalf("worktree remove dir = %q, want %q", dir, wtDir)
		}
		if got := env.herd.closedTabs(); len(got) != 0 {
			t.Fatalf("CloseTab called before WorktreeRemove: %v", got)
		}
		order = append(order, "remove:"+dir)
		return nil
	}
	env.eng.Closer = tabCloserFunc(func(closeCtx context.Context, tabID string) (string, error) {
		if got := env.src.finishIDs(); len(got) != 1 || got[0] != "PRJ-1" {
			t.Fatalf("Finish not called before CloseTab: %v", got)
		}
		gotClaim, err := env.st.LatestClaim(closeCtx, "jira:acme", "PRJ-1")
		if err != nil || gotClaim.State != store.Done {
			t.Fatalf("claim not done before CloseTab: %+v, %v", gotClaim, err)
		}
		if it, err := env.st.Item(closeCtx, "jira:acme", "PRJ-1"); err != nil || !it.Done {
			t.Fatalf("mirror not refreshed before CloseTab: %+v, %v", it, err)
		}
		runs, err := env.st.Runs(closeCtx, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) == 0 || runs[0].Command != settleCommand {
			t.Fatalf("settle run not recorded before CloseTab: %+v", runs)
		}
		if !strings.Contains(env.out.String(), "unblocked PRJ-2\n") {
			t.Fatalf("unblocked not printed before CloseTab: %q", env.out.String())
		}
		order = append(order, "close:"+tabID)
		return env.herd.CloseTab(closeCtx, tabID)
	})

	if err := env.eng.Settle(ctx, []string{"PRJ-1"}); err != nil {
		t.Fatalf("Settle() error = %v", err)
	}
	if got := env.herd.closedTabs(); len(got) != 1 || got[0] != "w1:t1" {
		t.Fatalf("closed = %v", got)
	}
	wantOrder := []string{"remove:" + wtDir, "close:w1:t1"}
	if strings.Join(order, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("order = %v, want %v", order, wantOrder)
	}
}

type tabCloserFunc func(context.Context, string) (string, error)

func (f tabCloserFunc) CloseTab(ctx context.Context, tabID string) (string, error) {
	return f(ctx, tabID)
}

func TestSettleMergeModeSelfSettleClosesWorkingTab(t *testing.T) {
	ctx := context.Background()
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
	env.eng.Config.CallerPaneID = "w1:p1"
	env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
		AgentStatus: herdr.AgentStatusWorking, PaneCount: 1,
	}}
	env.herd.panes = []herdr.Pane{{
		ID: "w1:p1", TabID: "w1:t1", WorkspaceID: "w1", AgentStatus: herdr.AgentStatusWorking,
	}}
	if err := env.st.InsertClaim(ctx, store.Claim{
		Source:      "jira:acme",
		ID:          "PRJ-1",
		ClaimedAt:   env.now.Add(-time.Hour),
		UpdatedAt:   env.now.Add(-time.Hour),
		Machine:     "test-host",
		TabID:       "w1:t1",
		WorkspaceID: "w1",
		State:       store.Started,
		OutputMode:  config.OutputModeMerge,
	}); err != nil {
		t.Fatal(err)
	}
	env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
		return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
	}
	waitCalled := false
	env.eng.WaitAgent = func(_ context.Context, _ string, _ []string, _ time.Duration) (string, error) {
		waitCalled = true
		return herdr.AgentStatusIdle, nil
	}

	if err := env.eng.Settle(ctx, []string{"PRJ-1"}); err != nil {
		t.Fatalf("Settle() error = %v", err)
	}
	if waitCalled {
		t.Fatal("self-settle called WaitAgent, want direct CloseTab")
	}
	if got := env.herd.closedTabs(); len(got) != 1 || got[0] != "w1:t1" {
		t.Fatalf("closed = %v", got)
	}
	if !strings.Contains(env.out.String(), "closed tab PRJ-1 (w1:t1)\n") {
		t.Fatalf("stdout = %q", env.out.String())
	}
}

func TestSettleMergeModeExternalWaitsAndClosesWorkingTab(t *testing.T) {
	ctx := context.Background()
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
	env.eng.Config.CallerPaneID = "w1:p9"
	env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
		AgentStatus: herdr.AgentStatusWorking, PaneCount: 1,
	}}
	env.herd.panes = []herdr.Pane{
		{ID: "w1:p1", TabID: "w1:t1", WorkspaceID: "w1", AgentStatus: herdr.AgentStatusWorking},
		{ID: "w1:p9", TabID: "w1:t9", WorkspaceID: "w1", AgentStatus: herdr.AgentStatusWorking},
	}
	if err := env.st.InsertClaim(ctx, store.Claim{
		Source:      "jira:acme",
		ID:          "PRJ-1",
		ClaimedAt:   env.now.Add(-time.Hour),
		UpdatedAt:   env.now.Add(-time.Hour),
		Machine:     "test-host",
		TabID:       "w1:t1",
		WorkspaceID: "w1",
		State:       store.Started,
		OutputMode:  config.OutputModeMerge,
	}); err != nil {
		t.Fatal(err)
	}
	env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
		return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
	}
	var gotTarget string
	var gotUntil []string
	var gotTimeout time.Duration
	env.eng.WaitAgent = func(_ context.Context, target string, until []string, timeout time.Duration) (string, error) {
		gotTarget, gotUntil, gotTimeout = target, until, timeout
		return herdr.AgentStatusDone, nil
	}

	if err := env.eng.Tick(ctx); err != nil {
		t.Fatalf("Tick() error = %v", err)
	}
	if gotTarget != "w1:p1" || len(gotUntil) != 2 || gotUntil[0] != herdr.AgentStatusIdle || gotUntil[1] != herdr.AgentStatusDone || gotTimeout != mergeSettleWaitTimeout {
		t.Fatalf("WaitAgent = (%q, %v, %s), want target w1:p1", gotTarget, gotUntil, gotTimeout)
	}
	if got := env.herd.closedTabs(); len(got) != 1 || got[0] != "w1:t1" {
		t.Fatalf("closed = %v", got)
	}
}

func TestSettleMergeModeWaitTimeoutLeavesTabOpenWithoutFailing(t *testing.T) {
	ctx := context.Background()
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
	env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
		AgentStatus: herdr.AgentStatusWorking, PaneCount: 1,
	}}
	env.herd.panes = []herdr.Pane{{
		ID: "w1:p1", TabID: "w1:t1", WorkspaceID: "w1", AgentStatus: herdr.AgentStatusWorking,
	}}
	if err := env.st.InsertClaim(ctx, store.Claim{
		Source:      "jira:acme",
		ID:          "PRJ-1",
		ClaimedAt:   env.now.Add(-time.Hour),
		UpdatedAt:   env.now.Add(-time.Hour),
		Machine:     "test-host",
		TabID:       "w1:t1",
		WorkspaceID: "w1",
		State:       store.Started,
		OutputMode:  config.OutputModeMerge,
	}); err != nil {
		t.Fatal(err)
	}
	env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
		return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
	}
	var gotTarget string
	env.eng.WaitAgent = func(_ context.Context, target string, _ []string, _ time.Duration) (string, error) {
		gotTarget = target
		return "", errors.New("wait timed out")
	}

	if err := env.eng.Settle(ctx, []string{"PRJ-1"}); err != nil {
		t.Fatalf("Settle() error = %v", err)
	}
	if gotTarget != "w1:p1" {
		t.Fatalf("WaitAgent target = %q, want w1:p1", gotTarget)
	}
	if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Done {
		t.Fatalf("claim = %+v", got)
	}
	if got := env.herd.closedTabs(); len(got) != 0 {
		t.Fatalf("closed = %v", got)
	}
	if !strings.Contains(env.out.String(), "left tab PRJ-1 (w1:t1) open: agent is working (wait timed out)\n") {
		t.Fatalf("stdout = %q", env.out.String())
	}
}

func TestSettleExternalWaitsAndClosesTabBeforeRemovingWorktree(t *testing.T) {
	t.Run("working merge tab without caller pane", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
		env.herd.tabs = []herdr.Tab{{
			ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
			AgentStatus: herdr.AgentStatusWorking, PaneCount: 2,
		}}
		env.herd.panes = []herdr.Pane{
			{ID: "w1:p1", TabID: "w1:t1", WorkspaceID: "w1", AgentStatus: herdr.AgentStatusWorking},
			{ID: "w1:p2", TabID: "w1:t1", WorkspaceID: "w1", AgentStatus: herdr.AgentStatusIdle},
		}
		wtDir := "/repo/.worktrees/slot-1"
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "test-host", TabID: "w1:t1", WorkspaceID: "w1", Worktree: wtDir,
			State: store.Started, OutputMode: config.OutputModeMerge,
		}); err != nil {
			t.Fatal(err)
		}
		env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
			return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
		}
		env.eng.Git = func(_ context.Context, _ string) (string, error) { return "", nil }
		var order []string
		env.eng.WaitAgent = func(_ context.Context, target string, _ []string, _ time.Duration) (string, error) {
			order = append(order, "wait:"+target)
			return herdr.AgentStatusIdle, nil
		}
		env.eng.Closer = tabCloserFunc(func(closeCtx context.Context, tabID string) (string, error) {
			order = append(order, "close:"+tabID)
			return env.herd.CloseTab(closeCtx, tabID)
		})
		env.eng.WorktreeRemove = func(_ context.Context, _, dir string) error {
			order = append(order, "remove:"+dir)
			return nil
		}

		if err := env.eng.Tick(ctx); err != nil {
			t.Fatalf("Tick() error = %v", err)
		}
		want := []string{"wait:w1:p1", "close:w1:t1", "remove:" + wtDir}
		if strings.Join(order, ",") != strings.Join(want, ",") {
			t.Fatalf("order = %v, want %v", order, want)
		}
	})

	t.Run("idle tab closes before worktree removal", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
		env.herd.tabs = []herdr.Tab{{
			ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
			AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
		}}
		wtDir := "/repo/.worktrees/slot-1"
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "test-host", TabID: "w1:t1", WorkspaceID: "w1", Worktree: wtDir,
			State: store.Started, OutputMode: config.OutputModeMerge,
		}); err != nil {
			t.Fatal(err)
		}
		env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
			return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
		}
		env.eng.Git = func(_ context.Context, _ string) (string, error) { return "", nil }
		var order []string
		env.eng.Closer = tabCloserFunc(func(closeCtx context.Context, tabID string) (string, error) {
			order = append(order, "close:"+tabID)
			return env.herd.CloseTab(closeCtx, tabID)
		})
		env.eng.WorktreeRemove = func(_ context.Context, _, dir string) error {
			order = append(order, "remove:"+dir)
			return nil
		}

		if err := env.eng.Settle(ctx, []string{"PRJ-1"}); err != nil {
			t.Fatalf("Settle() error = %v", err)
		}
		want := []string{"close:w1:t1", "remove:" + wtDir}
		if strings.Join(order, ",") != strings.Join(want, ",") {
			t.Fatalf("order = %v, want %v", order, want)
		}
	})

	t.Run("wait timeout keeps worktree on disk", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
		env.herd.tabs = []herdr.Tab{{
			ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
			AgentStatus: herdr.AgentStatusWorking, PaneCount: 1,
		}}
		env.herd.panes = []herdr.Pane{{
			ID: "w1:p1", TabID: "w1:t1", WorkspaceID: "w1", AgentStatus: herdr.AgentStatusWorking,
		}}
		wtDir := "/repo/.worktrees/slot-1"
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "test-host", TabID: "w1:t1", WorkspaceID: "w1", Worktree: wtDir,
			State: store.Started, OutputMode: config.OutputModeMerge,
		}); err != nil {
			t.Fatal(err)
		}
		env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
			return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
		}
		env.eng.WaitAgent = func(_ context.Context, target string, _ []string, _ time.Duration) (string, error) {
			if target != "w1:p1" {
				t.Fatalf("WaitAgent target = %q, want w1:p1", target)
			}
			return "", errors.New("wait timed out")
		}
		removed := false
		env.eng.WorktreeRemove = func(_ context.Context, _, _ string) error {
			removed = true
			return nil
		}

		if err := env.eng.Tick(ctx); err != nil {
			t.Fatalf("Tick() error = %v", err)
		}
		if removed {
			t.Fatal("WorktreeRemove called while working tab was left open")
		}
		if got := env.herd.closedTabs(); len(got) != 0 {
			t.Fatalf("closed = %v, want none", got)
		}
		if !strings.Contains(env.out.String(), wtDir) {
			t.Fatalf("stdout missing preserved worktree warning:\n%s", env.out.String())
		}
	})

	t.Run("PR mode working tab keeps worktree on disk", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.herd.tabs = []herdr.Tab{{
			ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
			AgentStatus: herdr.AgentStatusWorking, PaneCount: 1,
		}}
		env.pulls.merged = ghPR("[PRJ-1] ship")
		wtDir := "/repo/.worktrees/slot-1"
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "test-host", TabID: "w1:t1", WorkspaceID: "w1", Worktree: wtDir,
			State: store.Started,
		}); err != nil {
			t.Fatal(err)
		}
		removed := false
		env.eng.WorktreeRemove = func(_ context.Context, _, _ string) error {
			removed = true
			return nil
		}

		if err := env.eng.Settle(ctx, nil); err != nil {
			t.Fatalf("Settle() error = %v", err)
		}
		if removed {
			t.Fatal("WorktreeRemove called while PR-mode working tab was left open")
		}
		if got := env.herd.closedTabs(); len(got) != 0 {
			t.Fatalf("closed = %v, want none", got)
		}
	})

	t.Run("missing panes for working merge tab skips wait and preserves worktree", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
		env.herd.tabs = []herdr.Tab{{
			ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
			AgentStatus: herdr.AgentStatusWorking, PaneCount: 1,
		}}
		wtDir := "/repo/.worktrees/slot-1"
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "test-host", TabID: "w1:t1", WorkspaceID: "w1", Worktree: wtDir,
			State: store.Started, OutputMode: config.OutputModeMerge,
		}); err != nil {
			t.Fatal(err)
		}
		env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
			return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
		}
		waitCalled := false
		env.eng.WaitAgent = func(_ context.Context, _ string, _ []string, _ time.Duration) (string, error) {
			waitCalled = true
			return herdr.AgentStatusIdle, nil
		}
		removed := false
		env.eng.WorktreeRemove = func(_ context.Context, _, _ string) error {
			removed = true
			return nil
		}

		if err := env.eng.Settle(ctx, []string{"PRJ-1"}); err != nil {
			t.Fatalf("Settle() error = %v", err)
		}
		if waitCalled {
			t.Fatal("WaitAgent called with no pane for tab")
		}
		if removed {
			t.Fatal("WorktreeRemove called when tab had no panes and stayed open")
		}
		if got := env.herd.closedTabs(); len(got) != 0 {
			t.Fatalf("closed = %v, want none", got)
		}
		if !strings.Contains(env.out.String(), "left tab PRJ-1 (w1:t1) open: agent is working (no pane found)") {
			t.Fatalf("stdout = %q", env.out.String())
		}
	})

	t.Run("pane already idle skips wait and closes before worktree removal", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
		env.herd.tabs = []herdr.Tab{{
			ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
			AgentStatus: herdr.AgentStatusWorking, PaneCount: 1,
		}}
		env.herd.panes = []herdr.Pane{{
			ID: "w1:p1", TabID: "w1:t1", WorkspaceID: "w1", AgentStatus: herdr.AgentStatusIdle,
		}}
		wtDir := "/repo/.worktrees/slot-1"
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "test-host", TabID: "w1:t1", WorkspaceID: "w1", Worktree: wtDir,
			State: store.Started, OutputMode: config.OutputModeMerge,
		}); err != nil {
			t.Fatal(err)
		}
		env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
			return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
		}
		env.eng.Git = func(_ context.Context, _ string) (string, error) { return "", nil }
		waitCalled := false
		env.eng.WaitAgent = func(_ context.Context, _ string, _ []string, _ time.Duration) (string, error) {
			waitCalled = true
			return herdr.AgentStatusIdle, nil
		}
		var order []string
		env.eng.Closer = tabCloserFunc(func(closeCtx context.Context, tabID string) (string, error) {
			order = append(order, "close:"+tabID)
			return env.herd.CloseTab(closeCtx, tabID)
		})
		env.eng.WorktreeRemove = func(_ context.Context, _, dir string) error {
			order = append(order, "remove:"+dir)
			return nil
		}

		if err := env.eng.Settle(ctx, []string{"PRJ-1"}); err != nil {
			t.Fatalf("Settle() error = %v", err)
		}
		if waitCalled {
			t.Fatal("WaitAgent called when pane was already idle")
		}
		want := []string{"close:w1:t1", "remove:" + wtDir}
		if strings.Join(order, ",") != strings.Join(want, ",") {
			t.Fatalf("order = %v, want %v", order, want)
		}
	})

	t.Run("remote lane working merge tab waits on pane ID", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Config.Lanes = []config.Lane{{
			Name:     "mac",
			Machine:  "mac-box",
			Checkout: "/remote/repo",
			Exec:     []string{"ssh", "mac-box"},
			Output:   config.Output{Mode: config.OutputModeMerge},
		}}
		remoteHerd := &fakeHerd{
			tabs: []herdr.Tab{{
				ID: "w2:t7", WorkspaceID: "w2", Label: "PRJ-1",
				AgentStatus: herdr.AgentStatusWorking, PaneCount: 1,
			}},
			panes: []herdr.Pane{{
				ID: "w2:p7", TabID: "w2:t7", WorkspaceID: "w2", AgentStatus: herdr.AgentStatusWorking,
			}},
		}
		var gotTarget string
		env.eng.Machine = func(machine string) (LaneMachine, error) {
			if machine != "mac-box" {
				t.Fatalf("machine = %q", machine)
			}
			return LaneMachine{
				Sessions: remoteHerd,
				Closer:   remoteHerd,
				Agent:    remoteHerd,
				WaitAgent: func(_ context.Context, target string, _ []string, _ time.Duration) (string, error) {
					gotTarget = target
					return herdr.AgentStatusDone, nil
				},
			}, nil
		}
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "mac-box", Lane: "mac", TabID: "w2:t7", WorkspaceID: "w2",
			State: store.Started, OutputMode: config.OutputModeMerge,
		}); err != nil {
			t.Fatal(err)
		}
		env.eng.RemoteGitMerge = func(_ config.Lane) (MergeChecker, error) {
			return func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
				return verify.LandedCommit{SHA: "def5678", Subject: "[PRJ-1] Ship"}, "", nil
			}, nil
		}

		if err := env.eng.Settle(ctx, []string{"PRJ-1"}); err != nil {
			t.Fatalf("Settle() error = %v", err)
		}
		if gotTarget != "w2:p7" {
			t.Fatalf("WaitAgent target = %q, want w2:p7", gotTarget)
		}
		if got := remoteHerd.closedTabs(); len(got) != 1 || got[0] != "w2:t7" {
			t.Fatalf("closed = %v, want [w2:t7]", got)
		}
	})
}

func TestSettleMergeModeAlreadyClosedAndSubagentCleanNoOps(t *testing.T) {
	t.Run("missing tab", func(t *testing.T) {
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
		if err := env.st.InsertClaim(context.Background(), store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "test-host", TabID: "w1:t1", WorkspaceID: "w1", State: store.Started, OutputMode: config.OutputModeMerge,
		}); err != nil {
			t.Fatal(err)
		}
		env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
			return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
		}
		if err := env.eng.Settle(context.Background(), []string{"PRJ-1"}); err != nil {
			t.Fatalf("Settle() error = %v", err)
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Done {
			t.Fatalf("claim = %+v", got)
		}
		if got := env.herd.closedTabs(); len(got) != 0 {
			t.Fatalf("closed = %v", got)
		}
	})

	t.Run("ErrTabNotFound", func(t *testing.T) {
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
		env.herd.tabs = []herdr.Tab{{ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1", AgentStatus: herdr.AgentStatusIdle}}
		env.herd.closeErr = herdr.ErrTabNotFound
		if err := env.st.InsertClaim(context.Background(), store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "test-host", TabID: "w1:t1", WorkspaceID: "w1", State: store.Started, OutputMode: config.OutputModeMerge,
		}); err != nil {
			t.Fatal(err)
		}
		env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
			return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
		}
		if err := env.eng.Settle(context.Background(), []string{"PRJ-1"}); err != nil {
			t.Fatalf("Settle() error = %v", err)
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Done {
			t.Fatalf("claim = %+v", got)
		}
	})

	t.Run("subagent", func(t *testing.T) {
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
		if err := env.st.InsertClaim(context.Background(), store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "test-host", State: store.Started, OutputMode: config.OutputModeMerge, Spawner: config.SpawnerSubagent,
		}); err != nil {
			t.Fatal(err)
		}
		env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
			return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
		}
		if err := env.eng.Settle(context.Background(), []string{"PRJ-1"}); err != nil {
			t.Fatalf("Settle() error = %v", err)
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Done {
			t.Fatalf("claim = %+v", got)
		}
		if got := env.herd.closedTabs(); len(got) != 0 {
			t.Fatalf("closed = %v", got)
		}
	})
}

func TestSettlePRModeLeavesWorkingTabOpenEvenWithCallerPane(t *testing.T) {
	ctx := context.Background()
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
	env.eng.Config.CallerPaneID = "w1:p1"
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
		AgentStatus: herdr.AgentStatusWorking, PaneCount: 1,
	}}
	env.herd.panes = []herdr.Pane{{
		ID: "w1:p1", TabID: "w1:t1", WorkspaceID: "w1", AgentStatus: herdr.AgentStatusWorking,
	}}
	env.pulls.merged = ghPR("[PRJ-1] ship")
	seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "w1:t1", "w1")

	if err := env.eng.Settle(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if got := env.herd.closedTabs(); len(got) != 0 {
		t.Fatalf("closed = %v", got)
	}
	if env.out.String() != "left tab PRJ-1 (w1:t1) open: agent is working\n" {
		t.Fatalf("stdout = %q", env.out.String())
	}
}

func TestSettleNamedIDDoneWithoutPRReleasesClaim(t *testing.T) {
	item := readyItem("PRJ-1", "Closed with other evidence")
	item.Done = true
	item.State = "Done"
	item.Assignee = "alice"
	env := newTickEnv(t, []source.Item{item}, true, true)
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
		AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
	}}
	// Unrelated open PR must not block releasing PRJ-1.
	env.pulls.open = []gh.PR{pullRequest("[PRJ-2] unrelated", false)}
	seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "w1:t1", "w1")

	if err := env.eng.Settle(context.Background(), []string{"PRJ-1"}); err != nil {
		t.Fatalf("Settle() error = %v", err)
	}
	if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Released {
		t.Fatalf("claim = %+v, want released", got)
	}
	if got := env.src.finishIDs(); len(got) != 0 {
		t.Fatalf("finishes = %v, want none", got)
	}
	assertTrackerDone(t, env.src, "PRJ-1")
	env.src.mu.Lock()
	assignee := env.src.items["PRJ-1"].Assignee
	env.src.mu.Unlock()
	if assignee != "alice" {
		t.Fatalf("tracker assignee = %q, want alice", assignee)
	}
	if got := env.herd.closedTabs(); len(got) != 0 {
		t.Fatalf("closed = %v, want none", got)
	}
	if env.out.String() != "released PRJ-1: Done without a PR\n" {
		t.Fatalf("stdout = %q, want %q", env.out.String(), "released PRJ-1: Done without a PR\n")
	}
}

func TestSettleDoneWithOpenPRRefused(t *testing.T) {
	t.Run("named id with matching open PR by title", func(t *testing.T) {
		item := readyItem("PRJ-1", "Closed early")
		item.Done = true
		item.State = "Done"
		env := newTickEnv(t, []source.Item{item}, true, true)
		env.pulls.open = []gh.PR{pullRequest("[PRJ-1] wip", false)}
		seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "", "")

		err := env.eng.Settle(context.Background(), []string{"PRJ-1"})
		if err == nil || !strings.Contains(err.Error(), "settle PRJ-1: expected a merged pull request, found none") {
			t.Fatalf("Settle() error = %v", err)
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Started {
			t.Fatalf("claim = %+v, want started", got)
		}
		if env.out.String() != "" {
			t.Fatalf("stdout = %q, want empty", env.out.String())
		}
	})

	t.Run("named id with recorded open PR", func(t *testing.T) {
		item := readyItem("PRJ-1", "Closed early")
		item.Done = true
		item.State = "Done"
		env := newTickEnv(t, []source.Item{item}, true, true)
		openPR := gh.PR{
			Repo:      "acme/widgets",
			Number:    42,
			Title:     "unrelated title",
			URL:       "https://example.test/pull/42",
			Merged:    false,
			CreatedAt: env.now.Add(-time.Hour),
		}
		env.pulls.open = []gh.PR{openPR}
		if err := env.st.InsertClaim(context.Background(), store.Claim{
			Source: "jira:acme", ID: "PRJ-1",
			ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "test-host", State: store.HandedOff,
			PRs: []store.ClaimPR{{Repo: "acme/widgets", Number: 42, URL: "https://example.test/pull/42"}},
		}); err != nil {
			t.Fatal(err)
		}

		err := env.eng.Settle(context.Background(), []string{"PRJ-1"})
		if err == nil || !strings.Contains(err.Error(), "settle PRJ-1: expected a merged pull request, found none") {
			t.Fatalf("Settle() error = %v", err)
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.State != store.HandedOff {
			t.Fatalf("claim = %+v, want handed_off", got)
		}
	})

	t.Run("unscoped settle does not release Done claim with open PR", func(t *testing.T) {
		item := readyItem("PRJ-1", "Closed early")
		item.Done = true
		item.State = "Done"
		env := newTickEnv(t, []source.Item{item}, true, true)
		env.pulls.open = []gh.PR{pullRequest("[PRJ-1] wip", false)}
		seedClaim(t, env.st, "PRJ-1", store.HandedOff, env.now, "", "")

		if err := env.eng.Settle(context.Background(), nil); err != nil {
			t.Fatalf("Settle() error = %v", err)
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.State != store.HandedOff {
			t.Fatalf("claim = %+v, want handed_off", got)
		}
		if env.out.String() != "" {
			t.Fatalf("stdout = %q, want empty", env.out.String())
		}
	})

	t.Run("named id with open PR lookup error fails without releasing", func(t *testing.T) {
		item := readyItem("PRJ-1", "Closed")
		item.Done = true
		item.State = "Done"
		env := newTickEnv(t, []source.Item{item}, true, true)
		env.pulls.openErr = errors.New("gh down")
		seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "", "")

		err := env.eng.Settle(context.Background(), []string{"PRJ-1"})
		if err == nil || !strings.Contains(err.Error(), "gh down") {
			t.Fatalf("Settle() error = %v", err)
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Started {
			t.Fatalf("claim = %+v, want started", got)
		}
	})
}

func TestSettleNamedIDMultiAtomicWithDoneAndNotDone(t *testing.T) {
	done := readyItem("PRJ-1", "Done without PR")
	done.Done = true
	done.State = "Done"
	open := readyItem("PRJ-2", "Not done")
	env := newTickEnv(t, []source.Item{done, open}, true, true)
	seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "", "")
	seedClaim(t, env.st, "PRJ-2", store.Started, env.now, "", "")

	err := env.eng.Settle(context.Background(), []string{"PRJ-1", "PRJ-2"})
	if err == nil || !strings.Contains(err.Error(), "settle PRJ-2: expected a merged pull request, found none") {
		t.Fatalf("Settle() error = %v", err)
	}
	if claimRow(t, env.st, "PRJ-1").State != store.Started || claimRow(t, env.st, "PRJ-2").State != store.Started {
		t.Fatal("a claim changed despite another id failing validation")
	}
	if env.out.String() != "" {
		t.Fatalf("stdout = %q, want empty", env.out.String())
	}
}

func TestSettleNamedIDNotDoneAndDoneMergedUnchanged(t *testing.T) {
	t.Run("not done with no PR fails without calling OpenByMe", func(t *testing.T) {
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Still open")}, true, true)
		seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "", "")

		err := env.eng.Settle(context.Background(), []string{"PRJ-1"})
		if err == nil || !strings.Contains(err.Error(), "settle PRJ-1: expected a merged pull request, found none") {
			t.Fatalf("Settle() error = %v", err)
		}
		if env.pulls.openCalls != 0 {
			t.Fatalf("OpenByMe calls = %d, want 0", env.pulls.openCalls)
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Started {
			t.Fatalf("claim = %+v, want started", got)
		}
	})

	t.Run("done with merged PR marks claim done without calling OpenByMe", func(t *testing.T) {
		item := readyItem("PRJ-1", "Merged and done")
		item.Done = true
		item.State = "Done"
		env := newTickEnv(t, []source.Item{item}, true, true)
		env.pulls.byTitle = ghPR("[PRJ-1] ship")
		seedClaim(t, env.st, "PRJ-1", store.HandedOff, env.now, "", "")

		if err := env.eng.Settle(context.Background(), []string{"PRJ-1"}); err != nil {
			t.Fatalf("Settle() error = %v", err)
		}
		if env.pulls.openCalls != 0 {
			t.Fatalf("OpenByMe calls = %d, want 0", env.pulls.openCalls)
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Done {
			t.Fatalf("claim = %+v, want done", got)
		}
		if got := env.src.finishIDs(); len(got) != 0 {
			t.Fatalf("finishes = %v, want none", got)
		}
		if strings.Contains(env.out.String(), "released") {
			t.Fatalf("stdout = %q", env.out.String())
		}
	})
}

func TestSettleDeferredCleanupRetriesOnNextTick(t *testing.T) {
	t.Run("merge working tab times out on tick 1 then closes and removes worktree on tick 2 with slot reuse", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{
			readyItem("PRJ-1", "First"),
			readyItem("PRJ-2", "Second"),
		}, true, true)
		repoDir := filepath.Join(t.TempDir(), "monorepo")
		env.eng.Config.Sources[0].Cwd = repoDir
		env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
		env.eng.Config.Sources[0].Worker = config.Worker{
			Spawner:    config.SpawnerHerdr,
			Agent:      "claude",
			MaxWorkers: 1,
			Worktree:   true,
		}
		env.eng.Config.Defaults.MinStartInterval = 0
		env.eng.Apply = false

		slot1Dir, wantBranch := start.WorktreeSlotSpec(repoDir, "PRJ-1", 1)
		if err := os.MkdirAll(slot1Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source:      "jira:acme",
			ID:          "PRJ-1",
			ClaimedAt:   env.now.Add(-time.Hour),
			UpdatedAt:   env.now.Add(-time.Hour),
			Machine:     "test-host",
			TabID:       "w1:t1",
			WorkspaceID: "w1",
			Worktree:    slot1Dir,
			State:       store.Started,
			OutputMode:  config.OutputModeMerge,
		}); err != nil {
			t.Fatal(err)
		}
		env.herd.tabs = []herdr.Tab{{
			ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
			AgentStatus: herdr.AgentStatusWorking, PaneCount: 1,
		}}
		env.herd.panes = []herdr.Pane{{
			ID: "w1:p1", TabID: "w1:t1", WorkspaceID: "w1",
			AgentStatus: herdr.AgentStatusWorking, Cwd: slot1Dir,
		}}
		env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
			return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] First"}, "", nil
		}
		env.eng.Git = func(_ context.Context, _ string) (string, error) { return "", nil }
		env.eng.WaitAgent = func(_ context.Context, _ string, _ []string, _ time.Duration) (string, error) {
			return "", errors.New("timed out waiting for agent status")
		}
		var removed []string
		var deletedBranches []string
		env.eng.WorktreeAdd = func(_ context.Context, _, dir, _, _ string) error {
			return os.MkdirAll(dir, 0o755)
		}
		env.eng.WorktreeRemove = func(_ context.Context, _, dir string) error {
			removed = append(removed, dir)
			return os.RemoveAll(dir)
		}
		env.eng.BranchDelete = func(_ context.Context, _, branch string) error {
			deletedBranches = append(deletedBranches, branch)
			return nil
		}

		// Tick 1: settles PRJ-1 while its pane is working and WaitAgent times out.
		if err := env.eng.Tick(ctx); err != nil {
			t.Fatalf("Tick 1 error = %v", err)
		}
		got := claimRow(t, env.st, "PRJ-1")
		if got.State != store.Done || !got.CleanupPending {
			t.Fatalf("after tick 1: claim = %+v, want done with cleanup_pending=true", got)
		}
		if active, err := env.st.ActiveClaims(ctx); err != nil || len(active) != 0 {
			t.Fatalf("after tick 1: ActiveClaims = %+v, %v, want none", active, err)
		}
		if fin := env.src.finishIDs(); len(fin) != 1 || fin[0] != "PRJ-1" {
			t.Fatalf("after tick 1: finishes = %v, want [PRJ-1]", fin)
		}
		if closed := env.herd.closedTabs(); len(closed) != 0 {
			t.Fatalf("after tick 1: closed = %v, want none", closed)
		}
		if len(removed) != 0 {
			t.Fatalf("after tick 1: removed = %v, want none", removed)
		}
		if _, err := os.Stat(slot1Dir); err != nil {
			t.Fatalf("after tick 1: slot-1 missing on disk: %v", err)
		}

		// Tick 2: worker pane transitions to done; next tick closes tab, removes slot-1,
		// does not re-run Finish, and reuses slot-1 when starting PRJ-2.
		env.herd.tabs = []herdr.Tab{{
			ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
			AgentStatus: herdr.AgentStatusDone, PaneCount: 1,
		}}
		env.herd.panes = []herdr.Pane{{
			ID: "w1:p1", TabID: "w1:t1", WorkspaceID: "w1",
			AgentStatus: herdr.AgentStatusDone, Cwd: slot1Dir,
		}}
		env.eng.Apply = true
		env.eng.Config.Sources[0].Worker.Spawner = config.SpawnerSubagent
		env.eng.Agent = nil
		env.out.Reset()
		env.now = env.now.Add(time.Minute)

		if err := env.eng.Tick(ctx); err != nil {
			t.Fatalf("Tick 2 error = %v", err)
		}
		if closed := env.herd.closedTabs(); len(closed) != 1 || closed[0] != "w1:t1" {
			t.Fatalf("after tick 2: closed = %v, want [w1:t1]", closed)
		}
		if len(removed) != 1 || removed[0] != slot1Dir {
			t.Fatalf("after tick 2: removed = %v, want [%s]", removed, slot1Dir)
		}
		if len(deletedBranches) != 1 || deletedBranches[0] != wantBranch {
			t.Fatalf("after tick 2: deleted branches = %v, want [%s]", deletedBranches, wantBranch)
		}
		got = claimRow(t, env.st, "PRJ-1")
		if got.State != store.Done || got.CleanupPending {
			t.Fatalf("after tick 2: PRJ-1 claim = %+v, want done with cleanup_pending=false", got)
		}
		if fin := env.src.finishIDs(); len(fin) != 1 {
			t.Fatalf("after tick 2: finishes = %v, want Finish not re-run", fin)
		}
		got2 := claimRow(t, env.st, "PRJ-2")
		if got2.Worktree != slot1Dir {
			t.Fatalf("after tick 2: PRJ-2 worktree = %q, want reused %q", got2.Worktree, slot1Dir)
		}
	})

	t.Run("merge working tab times out on tick 1 then tab gone on tick 2 even after item leaves mirror", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		// Simulate query excluding done items (like GitHub is:open): refresh removes PRJ-1 from items.
		env.src.query = func(it source.Item) bool { return !it.Done }
		env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
		wtDir := "/repo/.worktrees/slot-2"
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "test-host", TabID: "w1:t1", WorkspaceID: "w1", Worktree: wtDir,
			State: store.Started, OutputMode: config.OutputModeMerge,
		}); err != nil {
			t.Fatal(err)
		}
		env.herd.tabs = []herdr.Tab{{
			ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
			AgentStatus: herdr.AgentStatusWorking, PaneCount: 1,
		}}
		env.herd.panes = []herdr.Pane{{
			ID: "w1:p1", TabID: "w1:t1", WorkspaceID: "w1", AgentStatus: herdr.AgentStatusWorking,
		}}
		env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
			return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
		}
		env.eng.Git = func(_ context.Context, _ string) (string, error) { return "", nil }
		env.eng.WaitAgent = func(_ context.Context, _ string, _ []string, _ time.Duration) (string, error) {
			return "", errors.New("wait timed out")
		}
		var removed []string
		env.eng.WorktreeRemove = func(_ context.Context, _, dir string) error {
			removed = append(removed, dir)
			return nil
		}

		// Tick 1 settles and defers cleanup; PRJ-1 leaves the mirror.
		if err := env.eng.Tick(ctx); err != nil {
			t.Fatalf("Tick 1 error = %v", err)
		}
		if _, err := env.st.Item(ctx, "jira:acme", "PRJ-1"); !errors.Is(err, source.ErrNotFound) {
			t.Fatalf("PRJ-1 mirror item err = %v, want ErrNotFound", err)
		}
		if len(removed) != 0 {
			t.Fatalf("after tick 1: removed = %v, want none", removed)
		}

		// Tab exits externally before Tick 2.
		env.herd.tabs = nil
		env.herd.panes = nil
		env.now = env.now.Add(time.Minute)

		if err := env.eng.Tick(ctx); err != nil {
			t.Fatalf("Tick 2 error = %v", err)
		}
		if closed := env.herd.closedTabs(); len(closed) != 0 {
			t.Fatalf("after tick 2: closed = %v, want none (already gone)", closed)
		}
		if len(removed) != 1 || removed[0] != wtDir {
			t.Fatalf("after tick 2: removed = %v, want [%s]", removed, wtDir)
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.CleanupPending {
			t.Fatalf("after tick 2: CleanupPending = true, want false")
		}
	})

	t.Run("dirty worktree preserved with warning on deferred cleanup retry", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
		wtDir := "/repo/.worktrees/slot-3"
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "test-host", TabID: "w1:t1", WorkspaceID: "w1", Worktree: wtDir,
			State: store.Started, OutputMode: config.OutputModeMerge,
		}); err != nil {
			t.Fatal(err)
		}
		env.herd.tabs = []herdr.Tab{{
			ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
			AgentStatus: herdr.AgentStatusWorking, PaneCount: 1,
		}}
		env.herd.panes = []herdr.Pane{{
			ID: "w1:p1", TabID: "w1:t1", WorkspaceID: "w1", AgentStatus: herdr.AgentStatusWorking,
		}}
		env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
			return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
		}
		env.eng.Git = func(_ context.Context, dir string) (string, error) {
			if dir == wtDir {
				return " M uncommitted.go\n", nil
			}
			return "", nil
		}
		env.eng.WaitAgent = func(_ context.Context, _ string, _ []string, _ time.Duration) (string, error) {
			return "", errors.New("wait timed out")
		}
		removed := false
		env.eng.WorktreeRemove = func(_ context.Context, _, _ string) error {
			removed = true
			return nil
		}

		if err := env.eng.Settle(ctx, nil); err != nil {
			t.Fatalf("Settle 1 error = %v", err)
		}

		// Tab becomes idle on tick 2, but worktree is dirty.
		env.herd.tabs = []herdr.Tab{{
			ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
			AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
		}}
		env.out.Reset()
		env.now = env.now.Add(time.Minute)

		if err := env.eng.Settle(ctx, nil); err != nil {
			t.Fatalf("Settle 2 error = %v", err)
		}
		if closed := env.herd.closedTabs(); len(closed) != 1 || closed[0] != "w1:t1" {
			t.Fatalf("after settle 2: closed = %v, want [w1:t1]", closed)
		}
		if removed {
			t.Fatal("WorktreeRemove called on dirty worktree")
		}
		if !strings.Contains(env.out.String(), "warning: left dirty worktree "+wtDir+" on disk (uncommitted changes)") {
			t.Fatalf("stdout missing dirty worktree warning:\n%s", env.out.String())
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.CleanupPending {
			t.Fatalf("after settle 2: CleanupPending = true, want false so dirty warning does not repeat forever")
		}
	})

	t.Run("remote lane unreachable on tick 1 retries tab close on tick 2", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Config.Lanes = []config.Lane{{
			Name:     "mac",
			Machine:  "mac-box",
			Checkout: "/remote/repo",
			Exec:     []string{"ssh", "mac-box"},
			Output:   config.Output{Mode: config.OutputModeMerge},
		}}
		remoteHerd := &fakeHerd{
			tabs: []herdr.Tab{{
				ID: "w2:t7", WorkspaceID: "w2", Label: "PRJ-1",
				AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
			}},
		}
		remoteDown := true
		env.eng.Machine = func(string) (LaneMachine, error) {
			if remoteDown {
				return LaneMachine{Sessions: downHerd{remoteHerd}, Closer: remoteHerd, Agent: remoteHerd}, nil
			}
			return LaneMachine{Sessions: remoteHerd, Closer: remoteHerd, Agent: remoteHerd}, nil
		}
		env.eng.RemoteGitMerge = func(config.Lane) (MergeChecker, error) {
			return func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
				return verify.LandedCommit{SHA: "def5678", Subject: "[PRJ-1] Ship"}, "", nil
			}, nil
		}
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "mac-box", Lane: "mac", TabID: "w2:t7", WorkspaceID: "w2",
			State: store.Started, OutputMode: config.OutputModeMerge,
		}); err != nil {
			t.Fatal(err)
		}

		// Tick 1: remote machine unreachable -> deferred.
		if err := env.eng.Settle(ctx, nil); err != nil {
			t.Fatalf("Settle 1 error = %v", err)
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Done || !got.CleanupPending {
			t.Fatalf("after settle 1: claim = %+v, want done with cleanup_pending=true", got)
		}
		if closed := remoteHerd.closedTabs(); len(closed) != 0 {
			t.Fatalf("after settle 1: closed = %v, want none", closed)
		}

		// Tick 2: remote machine reachable -> tab closed and cleanup cleared.
		remoteDown = false
		env.now = env.now.Add(time.Minute)
		if err := env.eng.Settle(ctx, nil); err != nil {
			t.Fatalf("Settle 2 error = %v", err)
		}
		if closed := remoteHerd.closedTabs(); len(closed) != 1 || closed[0] != "w2:t7" {
			t.Fatalf("after settle 2: closed = %v, want [w2:t7]", closed)
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.CleanupPending {
			t.Fatalf("after settle 2: CleanupPending = true, want false")
		}
		if fin := env.src.finishIDs(); len(fin) != 1 {
			t.Fatalf("after settle 2: finishes = %v, want Finish called once", fin)
		}
	})

	t.Run("PR mode working tab stays open while working then cleans up when idle", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		wtDir := "/repo/.worktrees/slot-4"
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "test-host", TabID: "w1:t1", WorkspaceID: "w1", Worktree: wtDir,
			State: store.Started,
		}); err != nil {
			t.Fatal(err)
		}
		env.pulls.merged = ghPR("[PRJ-1] ship")
		env.herd.tabs = []herdr.Tab{{
			ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
			AgentStatus: herdr.AgentStatusWorking, PaneCount: 1,
		}}
		env.eng.Git = func(_ context.Context, _ string) (string, error) { return "", nil }
		var removed []string
		env.eng.WorktreeRemove = func(_ context.Context, _, dir string) error {
			removed = append(removed, dir)
			return nil
		}

		// Tick 1: working -> left open, cleanup pending.
		if err := env.eng.Settle(ctx, nil); err != nil {
			t.Fatalf("Settle 1 error = %v", err)
		}
		if got := claimRow(t, env.st, "PRJ-1"); !got.CleanupPending {
			t.Fatalf("after settle 1: CleanupPending = false, want true")
		}
		if len(removed) != 0 || len(env.herd.closedTabs()) != 0 {
			t.Fatalf("after settle 1: closed=%v removed=%v", env.herd.closedTabs(), removed)
		}

		// Tick 2: still working -> still left open and pending.
		env.now = env.now.Add(time.Minute)
		if err := env.eng.Settle(ctx, nil); err != nil {
			t.Fatalf("Settle 2 error = %v", err)
		}
		if got := claimRow(t, env.st, "PRJ-1"); !got.CleanupPending {
			t.Fatalf("after settle 2: CleanupPending = false, want true")
		}
		if len(removed) != 0 || len(env.herd.closedTabs()) != 0 {
			t.Fatalf("after settle 2: closed=%v removed=%v", env.herd.closedTabs(), removed)
		}

		// Tick 3: transitions to idle -> closed and worktree removed.
		env.herd.tabs = []herdr.Tab{{
			ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
			AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
		}}
		env.now = env.now.Add(time.Minute)
		if err := env.eng.Settle(ctx, nil); err != nil {
			t.Fatalf("Settle 3 error = %v", err)
		}
		if closed := env.herd.closedTabs(); len(closed) != 1 || closed[0] != "w1:t1" {
			t.Fatalf("after settle 3: closed = %v, want [w1:t1]", closed)
		}
		if len(removed) != 1 || removed[0] != wtDir {
			t.Fatalf("after settle 3: removed = %v, want [%s]", removed, wtDir)
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.CleanupPending {
			t.Fatalf("after settle 3: CleanupPending = true, want false")
		}
	})

	t.Run("explicit settle ID finishes deferred self-settle cleanup", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.src.query = func(it source.Item) bool { return !it.Done }
		env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
		wtDir := "/repo/.worktrees/slot-5"
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "test-host", TabID: "w1:t1", WorkspaceID: "w1", Worktree: wtDir,
			State: store.Started, OutputMode: config.OutputModeMerge,
		}); err != nil {
			t.Fatal(err)
		}
		env.herd.tabs = []herdr.Tab{{
			ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
			AgentStatus: herdr.AgentStatusWorking, PaneCount: 1,
		}}
		env.herd.panes = []herdr.Pane{{
			ID: "w1:p1", TabID: "w1:t1", WorkspaceID: "w1", AgentStatus: herdr.AgentStatusWorking,
		}}
		env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
			return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
		}
		env.eng.Git = func(_ context.Context, _ string) (string, error) { return "", nil }
		env.eng.WaitAgent = func(_ context.Context, _ string, _ []string, _ time.Duration) (string, error) {
			return "", errors.New("wait timed out")
		}
		var order []string
		env.eng.WorktreeRemove = func(_ context.Context, _, dir string) error {
			order = append(order, "remove:"+dir)
			return nil
		}

		// Background tick settles PRJ-1 while worker is still running -> deferred.
		if err := env.eng.Tick(ctx); err != nil {
			t.Fatalf("Tick 1 error = %v", err)
		}
		if got := claimRow(t, env.st, "PRJ-1"); !got.CleanupPending {
			t.Fatalf("after tick 1: CleanupPending = false, want true")
		}

		// Worker runs `factory settle PRJ-1` from inside its own tab.
		env.eng.Config.CallerPaneID = "w1:p1"
		env.eng.Closer = tabCloserFunc(func(closeCtx context.Context, tabID string) (string, error) {
			got, err := env.st.LatestClaim(closeCtx, "jira:acme", "PRJ-1")
			if err != nil || got.CleanupPending {
				t.Fatalf("CleanupPending not cleared before CloseTab: %+v, %v", got, err)
			}
			order = append(order, "close:"+tabID)
			return env.herd.CloseTab(closeCtx, tabID)
		})
		if err := env.eng.Settle(ctx, []string{"PRJ-1"}); err != nil {
			t.Fatalf("Settle(PRJ-1) error = %v", err)
		}
		wantOrder := []string{"remove:" + wtDir, "close:w1:t1"}
		if strings.Join(order, ",") != strings.Join(wantOrder, ",") {
			t.Fatalf("order = %v, want %v", order, wantOrder)
		}
		if fin := env.src.finishIDs(); len(fin) != 1 {
			t.Fatalf("finishes = %v, want Finish called once", fin)
		}
	})
}

func TestSettleStaleClaimMissingFromMirror(t *testing.T) {
	t.Run("named id releases active claim without tracker write and cleans worktree", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, nil, true, true)
		wtDir := "/repo/.worktrees/slot-1"
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-9", ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "test-host", Worktree: wtDir, State: store.Started,
		}); err != nil {
			t.Fatal(err)
		}
		env.eng.Git = func(_ context.Context, _ string) (string, error) { return "", nil }
		var removed []string
		env.eng.WorktreeRemove = func(_ context.Context, _, dir string) error {
			removed = append(removed, dir)
			return nil
		}

		if err := env.eng.Settle(ctx, []string{"PRJ-9"}); err != nil {
			t.Fatalf("Settle(PRJ-9) error = %v", err)
		}
		if got := claimRow(t, env.st, "PRJ-9"); got.State != store.Released {
			t.Fatalf("claim state = %s, want released", got.State)
		}
		if env.out.String() != "released PRJ-9: item not in mirror\n" {
			t.Fatalf("stdout = %q, want %q", env.out.String(), "released PRJ-9: item not in mirror\n")
		}
		if fin := env.src.finishIDs(); len(fin) != 0 {
			t.Fatalf("finishes = %v, want none", fin)
		}
		if len(removed) != 1 || removed[0] != wtDir {
			t.Fatalf("removed worktrees = %v, want [%s]", removed, wtDir)
		}
	})

	t.Run("unscoped settle releases stale claim missing from mirror and settles others", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Merged")}, true, true)
		env.pulls.merged = ghPR("[PRJ-1] ship")
		seedClaim(t, env.st, "PRJ-9", store.Started, env.now, "", "")
		seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "", "")

		if err := env.eng.Settle(ctx, nil); err != nil {
			t.Fatalf("Settle() error = %v", err)
		}
		if got := claimRow(t, env.st, "PRJ-9"); got.State != store.Released {
			t.Fatalf("PRJ-9 claim state = %s, want released", got.State)
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Done {
			t.Fatalf("PRJ-1 claim state = %s, want done", got.State)
		}
		if !strings.Contains(env.out.String(), "released PRJ-9: item not in mirror\n") {
			t.Fatalf("stdout = %q, want released PRJ-9: item not in mirror", env.out.String())
		}
		if fin := env.src.finishIDs(); len(fin) != 1 || fin[0] != "PRJ-1" {
			t.Fatalf("finishes = %v, want [PRJ-1]", fin)
		}
	})

	t.Run("multi-id settle stays atomic when another id fails", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Open")}, true, true)
		seedClaim(t, env.st, "PRJ-9", store.Started, env.now, "", "")
		seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "", "")

		err := env.eng.Settle(ctx, []string{"PRJ-9", "PRJ-1"})
		if err == nil || !strings.Contains(err.Error(), "settle PRJ-1: expected a merged pull request, found none") {
			t.Fatalf("Settle() error = %v", err)
		}
		if got := claimRow(t, env.st, "PRJ-9"); got.State != store.Started {
			t.Fatalf("PRJ-9 claim state = %s, want started (atomic)", got.State)
		}
		if env.out.Len() != 0 {
			t.Fatalf("stdout = %q, want empty", env.out.String())
		}
	})

	t.Run("scoped tick does not release missing claim from another source", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, nil, true, false)
		cubSrc := newMemSource()
		cubSrc.name = "jira:cub"
		env.eng.Sources["jira:cub"] = cubSrc
		env.eng.Config.Sources = append(env.eng.Config.Sources, config.Source{
			Name:              "cub",
			Kind:              "jira",
			Cwd:               t.TempDir(),
			Workspace:         "factory",
			StartPrompt:       "Implement {id}",
			AssigneeOK:        "me",
			ParentBlocksChild: config.ParentBlocksIgnore,
			ClaimStatus:       "In Progress",
			PRTitlePattern:    `\[{id}\]`,
			Base:              "main",
		})
		seedClaim(t, env.st, "PRJ-9", store.Started, env.now, "", "")
		env.eng.Only = "jira:cub"

		if err := env.eng.Tick(ctx); err != nil {
			t.Fatalf("Tick() error = %v", err)
		}
		if got := claimRow(t, env.st, "PRJ-9"); got.State != store.Started {
			t.Fatalf("PRJ-9 claim state = %s, want started (other source not synced)", got.State)
		}
	})
}

type blockingSource struct {
	*memSource
	blockSync   bool
	blockFinish bool
}

func (b *blockingSource) Sync(ctx context.Context, since time.Time) ([]source.Item, error) {
	if b.blockSync {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return b.memSource.Sync(ctx, since)
}

func (b *blockingSource) Finish(ctx context.Context, id string) error {
	if b.blockFinish {
		<-ctx.Done()
		return ctx.Err()
	}
	return b.memSource.Finish(ctx, id)
}

type blockingPulls struct {
	*fakePulls
	blockTitle bool
}

func (b *blockingPulls) MergedByTitle(ctx context.Context, id string) ([]gh.PR, error) {
	if b.blockTitle {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return b.fakePulls.MergedByTitle(ctx, id)
}

type blockingSessions struct {
	*fakeHerd
	blockTabs bool
}

func (b *blockingSessions) Tabs(ctx context.Context) ([]herdr.Tab, error) {
	if b.blockTabs {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return b.fakeHerd.Tabs(ctx)
}

func TestSettleTimeoutsNameStep(t *testing.T) {
	const shortTimeout = 30 * time.Millisecond

	t.Run("sync timeout names sync step", func(t *testing.T) {
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Sources["jira:acme"] = &blockingSource{memSource: env.src, blockSync: true}
		env.eng.SettleStepTimeout = shortTimeout

		err := env.eng.Settle(context.Background(), []string{"PRJ-1"})
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "sync") {
			t.Fatalf("Settle() error = %v, want DeadlineExceeded naming sync", err)
		}
	})

	t.Run("pr check timeout names pr/merge check step", func(t *testing.T) {
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Pulls = &blockingPulls{fakePulls: env.pulls, blockTitle: true}
		env.eng.SettleStepTimeout = shortTimeout

		err := env.eng.Settle(context.Background(), []string{"PRJ-1"})
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "pr/merge check") {
			t.Fatalf("Settle() error = %v, want DeadlineExceeded naming pr/merge check", err)
		}
	})

	t.Run("merge check timeout names pr/merge check step", func(t *testing.T) {
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
		env.eng.GitMerge = func(ctx context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
			<-ctx.Done()
			return verify.LandedCommit{}, "", ctx.Err()
		}
		env.eng.SettleStepTimeout = shortTimeout

		err := env.eng.Settle(context.Background(), []string{"PRJ-1"})
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "pr/merge check") {
			t.Fatalf("Settle() error = %v, want DeadlineExceeded naming pr/merge check", err)
		}
	})

	t.Run("finish timeout names finish step", func(t *testing.T) {
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Sources["jira:acme"] = &blockingSource{memSource: env.src, blockFinish: true}
		env.pulls.byTitle = ghPR("[PRJ-1] ship")
		seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "", "")
		env.eng.SettleStepTimeout = shortTimeout

		err := env.eng.Settle(context.Background(), []string{"PRJ-1"})
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "finish") {
			t.Fatalf("Settle() error = %v, want DeadlineExceeded naming finish", err)
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Started {
			t.Fatalf("claim = %+v, want started when finish times out", got)
		}
	})

	t.Run("local tab snapshot timeout names tab snapshot and retries on second settle", func(t *testing.T) {
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.herd.tabs = []herdr.Tab{{
			ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
			AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
		}}
		env.pulls.byTitle = ghPR("[PRJ-1] ship")
		seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "w1:t1", "w1")
		bs := &blockingSessions{fakeHerd: env.herd, blockTabs: true}
		env.eng.Sessions = bs
		env.eng.SettleStepTimeout = shortTimeout

		err := env.eng.Settle(context.Background(), []string{"PRJ-1"})
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "tab snapshot") {
			t.Fatalf("Settle 1 error = %v, want DeadlineExceeded naming tab snapshot", err)
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Done || !got.CleanupPending {
			t.Fatalf("after settle 1: claim = %+v, want done with cleanup_pending=true", got)
		}

		// Second settle succeeds and closes the idle tab.
		bs.blockTabs = false
		env.eng.SettleStepTimeout = time.Second
		if err := env.eng.Settle(context.Background(), []string{"PRJ-1"}); err != nil {
			t.Fatalf("Settle 2 error = %v", err)
		}
		if closed := env.herd.closedTabs(); len(closed) != 1 || closed[0] != "w1:t1" {
			t.Fatalf("closed = %v, want [w1:t1]", closed)
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.CleanupPending {
			t.Fatalf("after settle 2: CleanupPending = true, want false")
		}
	})

	t.Run("idle tab close timeout names tab close and retries on second settle", func(t *testing.T) {
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.herd.tabs = []herdr.Tab{{
			ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
			AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
		}}
		env.pulls.byTitle = ghPR("[PRJ-1] ship")
		seedClaim(t, env.st, "PRJ-1", store.Started, env.now, "w1:t1", "w1")
		env.eng.Closer = tabCloserFunc(func(ctx context.Context, _ string) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		})
		env.eng.SettleStepTimeout = shortTimeout

		err := env.eng.Settle(context.Background(), []string{"PRJ-1"})
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "tab close") {
			t.Fatalf("Settle 1 error = %v, want DeadlineExceeded naming tab close", err)
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.State != store.Done || !got.CleanupPending {
			t.Fatalf("after settle 1: claim = %+v, want done with cleanup_pending=true", got)
		}

		// Second settle closes the idle tab cleanly.
		env.eng.Closer = env.herd
		env.eng.SettleStepTimeout = time.Second
		if err := env.eng.Settle(context.Background(), []string{"PRJ-1"}); err != nil {
			t.Fatalf("Settle 2 error = %v", err)
		}
		if closed := env.herd.closedTabs(); len(closed) != 1 || closed[0] != "w1:t1" {
			t.Fatalf("closed = %v, want [w1:t1]", closed)
		}
		if got := claimRow(t, env.st, "PRJ-1"); got.CleanupPending {
			t.Fatalf("after settle 2: CleanupPending = true, want false")
		}
	})

	t.Run("worktree cleanup timeout names worktree cleanup step", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		wtDir := "/repo/.worktrees/slot-1"
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "test-host", Worktree: wtDir, State: store.Started,
		}); err != nil {
			t.Fatal(err)
		}
		env.pulls.byTitle = ghPR("[PRJ-1] ship")
		env.eng.Git = func(_ context.Context, _ string) (string, error) { return "", nil }
		env.eng.WorktreeRemove = func(ctx context.Context, _, _ string) error {
			<-ctx.Done()
			return ctx.Err()
		}
		env.eng.SettleStepTimeout = shortTimeout

		err := env.eng.Settle(ctx, []string{"PRJ-1"})
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "worktree cleanup") {
			t.Fatalf("Settle() error = %v, want DeadlineExceeded naming worktree cleanup", err)
		}
	})

	t.Run("overall settle timeout names active step", func(t *testing.T) {
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Pulls = &blockingPulls{fakePulls: env.pulls, blockTitle: true}
		env.eng.SettleTimeout = shortTimeout

		err := env.eng.Settle(context.Background(), []string{"PRJ-1"})
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "pr/merge check") {
			t.Fatalf("Settle() error = %v, want DeadlineExceeded naming pr/merge check", err)
		}
	})

	t.Run("fast-forward step timeout warns naming fast-forward without blocking self-settle tab close", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
		env.eng.Config.CallerPaneID = "w1:p1"
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "test-host", TabID: "w1:t1", WorkspaceID: "w1",
			State: store.Started, OutputMode: config.OutputModeMerge,
		}); err != nil {
			t.Fatal(err)
		}
		env.herd.tabs = []herdr.Tab{{
			ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
			AgentStatus: herdr.AgentStatusWorking, PaneCount: 1,
		}}
		env.herd.panes = []herdr.Pane{{
			ID: "w1:p1", TabID: "w1:t1", WorkspaceID: "w1", AgentStatus: herdr.AgentStatusWorking,
		}}
		env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
			return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
		}
		env.eng.Git = func(_ context.Context, _ string) (string, error) { return "", nil }
		env.eng.GitBranch = func(_ context.Context, _ string) (string, error) { return "main", nil }
		env.eng.GitFastForward = func(ctx context.Context, _, _ string) error {
			<-ctx.Done()
			return ctx.Err()
		}
		env.eng.SettleTimeout = time.Second
		env.eng.SettleStepTimeout = shortTimeout

		if err := env.eng.Settle(ctx, []string{"PRJ-1"}); err != nil {
			t.Fatalf("Settle() error = %v", err)
		}
		if closed := env.herd.closedTabs(); len(closed) != 1 || closed[0] != "w1:t1" {
			t.Fatalf("closed = %v, want [w1:t1]", closed)
		}
		if !strings.Contains(env.out.String(), "fast-forward") {
			t.Fatalf("stdout = %q, want warning naming fast-forward", env.out.String())
		}
	})
}

func TestSettleTimingOutput(t *testing.T) {
	t.Run("prints per-step timing and total", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
		wtDir := "/repo/.worktrees/slot-1"
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-1", ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "test-host", TabID: "w1:t1", WorkspaceID: "w1", Worktree: wtDir,
			State: store.Started, OutputMode: config.OutputModeMerge,
		}); err != nil {
			t.Fatal(err)
		}
		env.herd.tabs = []herdr.Tab{{
			ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
			AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
		}}
		env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
			return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
		}
		env.eng.Git = func(_ context.Context, _ string) (string, error) { return "", nil }
		env.eng.GitBranch = func(_ context.Context, _ string) (string, error) { return "main", nil }
		env.eng.GitFastForward = func(_ context.Context, _, _ string) error { return nil }
		env.eng.WorktreeRemove = func(_ context.Context, _, _ string) error { return nil }
		var timing bytes.Buffer
		env.eng.TimingOut = &timing

		if err := env.eng.Settle(ctx, []string{"PRJ-1"}); err != nil {
			t.Fatalf("Settle() error = %v", err)
		}
		got := timing.String()
		for _, want := range []string{
			"timing: sync ",
			"timing: mirror lookup ",
			"timing: pr/merge check ",
			"timing: finish ",
			"timing: tab snapshot ",
			"timing: tab close ",
			"timing: worktree cleanup ",
			"timing: fast-forward ",
			"timing: total ",
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("timing output missing %q:\n%s", want, got)
			}
		}
		if strings.Contains(env.out.String(), "timing:") {
			t.Fatalf("timing leaked into stdout:\n%s", env.out.String())
		}
	})

	t.Run("prints elapsed timing even when a step times out", func(t *testing.T) {
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Pulls = &blockingPulls{fakePulls: env.pulls, blockTitle: true}
		env.eng.SettleStepTimeout = 20 * time.Millisecond
		var timing bytes.Buffer
		env.eng.TimingOut = &timing

		err := env.eng.Settle(context.Background(), []string{"PRJ-1"})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Settle() error = %v, want DeadlineExceeded", err)
		}
		got := timing.String()
		for _, want := range []string{"timing: sync ", "timing: mirror lookup ", "timing: pr/merge check ", "timing: total "} {
			if !strings.Contains(got, want) {
				t.Fatalf("timing output missing %q:\n%s", want, got)
			}
		}
	})
}

func TestSettleScopedToOnlySource(t *testing.T) {
	addCubSource := func(t *testing.T, env *tickEnv, mode string, items ...source.Item) (*memSource, string) {
		t.Helper()
		cubCwd := t.TempDir()
		cubSrc := newMemSource(items...)
		cubSrc.name = "jira:cub"
		env.eng.Sources["jira:cub"] = cubSrc
		env.eng.Config.Sources = append(env.eng.Config.Sources, config.Source{
			Name:              "cub",
			Kind:              "jira",
			Cwd:               cubCwd,
			Workspace:         "factory",
			StartPrompt:       "Implement {id}",
			AssigneeOK:        "me",
			ParentBlocksChild: config.ParentBlocksIgnore,
			ClaimStatus:       "In Progress",
			FinishOnMerge:     true,
			PRTitlePattern:    `\[{id}\]`,
			Base:              "main",
			Output:            config.Output{Mode: mode},
		})
		return cubSrc, cubCwd
	}

	claimRowFor := func(t *testing.T, st *store.Store, src, id string) store.Claim {
		t.Helper()
		got, err := st.LatestClaim(context.Background(), src, id)
		if err != nil {
			t.Fatalf("LatestClaim(%s, %s) error = %v", src, id, err)
		}
		return got
	}

	t.Run("active PR-mode claims in another source are skipped when Only is set", func(t *testing.T) {
		ctx := context.Background()
		acmeItem := readyItem("ACME-1", "Acme work")
		cubItem := readyItem("CUB-1", "Cub work")
		cubItem.Source = "jira:cub"
		env := newTickEnv(t, []source.Item{acmeItem}, true, true)
		cubSrc, cubCwd := addCubSource(t, env, config.OutputModePR, cubItem)

		acmeWT := filepath.Join(env.eng.Config.Sources[0].Cwd, ".worktrees", "slot-1")
		cubWT := filepath.Join(cubCwd, ".worktrees", "slot-1")
		at := env.now.Add(-time.Hour)
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "ACME-1", ClaimedAt: at, UpdatedAt: at,
			Machine: "test-host", TabID: "w1:t1", WorkspaceID: "w1", Worktree: acmeWT,
			State: store.Started,
		}); err != nil {
			t.Fatal(err)
		}
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:cub", ID: "CUB-1", ClaimedAt: at, UpdatedAt: at,
			Machine: "test-host", TabID: "w1:t2", WorkspaceID: "w1", Worktree: cubWT,
			State: store.Started,
		}); err != nil {
			t.Fatal(err)
		}
		// Seed both items in the mirror so jira:acme's item is present even though Only skips syncing it.
		if err := env.st.UpsertItems(ctx, "jira:acme", []source.Item{acmeItem}); err != nil {
			t.Fatal(err)
		}
		env.pulls.merged = []gh.PR{
			pullRequest("[ACME-1] ship acme", true),
			{
				Repo: "cub/widgets", Number: 2, Title: "[CUB-1] ship cub", URL: "https://example.test/pull/2", Merged: true,
				CreatedAt: env.now.Add(-2 * time.Hour), MergedAt: env.now.Add(-time.Hour),
			},
		}
		env.herd.tabs = []herdr.Tab{
			{ID: "w1:t1", WorkspaceID: "w1", Label: "ACME-1", AgentStatus: herdr.AgentStatusIdle, PaneCount: 1},
			{ID: "w1:t2", WorkspaceID: "w1", Label: "CUB-1", AgentStatus: herdr.AgentStatusIdle, PaneCount: 1},
		}
		var removedWT []string
		var fastForwarded []string
		env.eng.Git = func(_ context.Context, _ string) (string, error) { return "", nil }
		env.eng.GitBranch = func(_ context.Context, _ string) (string, error) { return "main", nil }
		env.eng.WorktreeRemove = func(_ context.Context, _, dir string) error {
			removedWT = append(removedWT, dir)
			return nil
		}
		env.eng.GitFastForward = func(_ context.Context, dir, _ string) error {
			fastForwarded = append(fastForwarded, dir)
			return nil
		}
		env.eng.Only = "jira:cub"

		if err := env.eng.Tick(ctx); err != nil {
			t.Fatalf("Tick() error = %v", err)
		}
		if got := claimRowFor(t, env.st, "jira:cub", "CUB-1"); got.State != store.Done {
			t.Fatalf("CUB-1 state = %s, want done", got.State)
		}
		if got := claimRowFor(t, env.st, "jira:acme", "ACME-1"); got.State != store.Started {
			t.Fatalf("ACME-1 state = %s, want started (unscoped source)", got.State)
		}
		if fin := cubSrc.finishIDs(); len(fin) != 1 || fin[0] != "CUB-1" {
			t.Fatalf("cub finishes = %v, want [CUB-1]", fin)
		}
		if fin := env.src.finishIDs(); len(fin) != 0 {
			t.Fatalf("acme finishes = %v, want none", fin)
		}
		if closed := env.herd.closedTabs(); len(closed) != 1 || closed[0] != "w1:t2" {
			t.Fatalf("closed tabs = %v, want [w1:t2]", closed)
		}
		if len(removedWT) != 1 || removedWT[0] != cubWT {
			t.Fatalf("removed worktrees = %v, want [%s]", removedWT, cubWT)
		}
		if len(fastForwarded) != 1 || fastForwarded[0] != cubCwd {
			t.Fatalf("fast-forwarded = %v, want [%s]", fastForwarded, cubCwd)
		}
	})

	t.Run("active merge-mode claims in another source are skipped without merge check when Only is set", func(t *testing.T) {
		ctx := context.Background()
		acmeItem := readyItem("ACME-1", "Acme merge work")
		cubItem := readyItem("CUB-1", "Cub merge work")
		cubItem.Source = "jira:cub"
		env := newTickEnv(t, []source.Item{acmeItem}, true, true)
		env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
		cubSrc, cubCwd := addCubSource(t, env, config.OutputModeMerge, cubItem)

		acmeWT := filepath.Join(env.eng.Config.Sources[0].Cwd, ".worktrees", "slot-1")
		cubWT := filepath.Join(cubCwd, ".worktrees", "slot-1")
		at := env.now.Add(-time.Hour)
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "ACME-1", ClaimedAt: at, UpdatedAt: at,
			Machine: "test-host", TabID: "w1:t1", WorkspaceID: "w1", Worktree: acmeWT,
			State: store.Started, OutputMode: config.OutputModeMerge,
		}); err != nil {
			t.Fatal(err)
		}
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:cub", ID: "CUB-1", ClaimedAt: at, UpdatedAt: at,
			Machine: "test-host", TabID: "w1:t2", WorkspaceID: "w1", Worktree: cubWT,
			State: store.Started, OutputMode: config.OutputModeMerge,
		}); err != nil {
			t.Fatal(err)
		}
		if err := env.st.UpsertItems(ctx, "jira:acme", []source.Item{acmeItem}); err != nil {
			t.Fatal(err)
		}
		env.herd.tabs = []herdr.Tab{
			{ID: "w1:t1", WorkspaceID: "w1", Label: "ACME-1", AgentStatus: herdr.AgentStatusDone, PaneCount: 1},
			{ID: "w1:t2", WorkspaceID: "w1", Label: "CUB-1", AgentStatus: herdr.AgentStatusDone, PaneCount: 1},
		}
		var checkedIDs []string
		env.eng.GitMerge = func(_ context.Context, _, _, id, _ string) (verify.LandedCommit, string, error) {
			checkedIDs = append(checkedIDs, id)
			return verify.LandedCommit{SHA: "abc1234", Subject: "[" + id + "] landed"}, "", nil
		}
		var removedWT []string
		var fastForwarded []string
		env.eng.Git = func(_ context.Context, _ string) (string, error) { return "", nil }
		env.eng.GitBranch = func(_ context.Context, _ string) (string, error) { return "main", nil }
		env.eng.WorktreeRemove = func(_ context.Context, _, dir string) error {
			removedWT = append(removedWT, dir)
			return nil
		}
		env.eng.GitFastForward = func(_ context.Context, dir, _ string) error {
			fastForwarded = append(fastForwarded, dir)
			return nil
		}
		env.eng.Only = "jira:cub"

		if err := env.eng.Tick(ctx); err != nil {
			t.Fatalf("Tick() error = %v", err)
		}
		if len(checkedIDs) != 1 || checkedIDs[0] != "CUB-1" {
			t.Fatalf("GitMerge checked = %v, want [CUB-1]", checkedIDs)
		}
		if got := claimRowFor(t, env.st, "jira:cub", "CUB-1"); got.State != store.Done {
			t.Fatalf("CUB-1 state = %s, want done", got.State)
		}
		if got := claimRowFor(t, env.st, "jira:acme", "ACME-1"); got.State != store.Started {
			t.Fatalf("ACME-1 state = %s, want started (unscoped source)", got.State)
		}
		if fin := cubSrc.finishIDs(); len(fin) != 1 || fin[0] != "CUB-1" {
			t.Fatalf("cub finishes = %v, want [CUB-1]", fin)
		}
		if fin := env.src.finishIDs(); len(fin) != 0 {
			t.Fatalf("acme finishes = %v, want none", fin)
		}
		if closed := env.herd.closedTabs(); len(closed) != 1 || closed[0] != "w1:t2" {
			t.Fatalf("closed tabs = %v, want [w1:t2]", closed)
		}
		if len(removedWT) != 1 || removedWT[0] != cubWT {
			t.Fatalf("removed worktrees = %v, want [%s]", removedWT, cubWT)
		}
		if len(fastForwarded) != 1 || fastForwarded[0] != cubCwd {
			t.Fatalf("fast-forwarded = %v, want [%s]", fastForwarded, cubCwd)
		}
	})

	t.Run("active done claims without PR in another source are skipped when Only is set", func(t *testing.T) {
		ctx := context.Background()
		acmeItem := readyItem("ACME-1", "Done externally")
		acmeItem.Done = true
		env := newTickEnv(t, []source.Item{acmeItem}, true, true)
		addCubSource(t, env, config.OutputModePR)

		at := env.now.Add(-time.Hour)
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "ACME-1", ClaimedAt: at, UpdatedAt: at,
			Machine: "test-host", State: store.Started,
		}); err != nil {
			t.Fatal(err)
		}
		if err := env.st.UpsertItems(ctx, "jira:acme", []source.Item{acmeItem}); err != nil {
			t.Fatal(err)
		}
		env.eng.Only = "jira:cub"

		if err := env.eng.Settle(ctx, nil); err != nil {
			t.Fatalf("Settle() error = %v", err)
		}
		if got := claimRowFor(t, env.st, "jira:acme", "ACME-1"); got.State != store.Started {
			t.Fatalf("ACME-1 state = %s, want started (unscoped source)", got.State)
		}
	})

	t.Run("pending-cleanup claims in another source are skipped when Only is set", func(t *testing.T) {
		ctx := context.Background()
		acmeItem := readyItem("ACME-1", "Acme pending cleanup")
		cubItem := readyItem("CUB-1", "Cub pending cleanup")
		cubItem.Source = "jira:cub"
		env := newTickEnv(t, []source.Item{acmeItem}, true, true)
		_, cubCwd := addCubSource(t, env, config.OutputModeMerge, cubItem)

		acmeWT := filepath.Join(env.eng.Config.Sources[0].Cwd, ".worktrees", "slot-1")
		cubWT := filepath.Join(cubCwd, ".worktrees", "slot-1")
		at := env.now.Add(-time.Hour)
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "ACME-1", ClaimedAt: at, UpdatedAt: at,
			Machine: "test-host", TabID: "w1:t1", WorkspaceID: "w1", Worktree: acmeWT,
			State: store.Done, OutputMode: config.OutputModeMerge, CleanupPending: true,
		}); err != nil {
			t.Fatal(err)
		}
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:cub", ID: "CUB-1", ClaimedAt: at, UpdatedAt: at,
			Machine: "test-host", TabID: "w1:t2", WorkspaceID: "w1", Worktree: cubWT,
			State: store.Done, OutputMode: config.OutputModeMerge, CleanupPending: true,
		}); err != nil {
			t.Fatal(err)
		}
		env.herd.tabs = []herdr.Tab{
			{ID: "w1:t1", WorkspaceID: "w1", Label: "ACME-1", AgentStatus: herdr.AgentStatusDone, PaneCount: 1},
			{ID: "w1:t2", WorkspaceID: "w1", Label: "CUB-1", AgentStatus: herdr.AgentStatusDone, PaneCount: 1},
		}
		var removedWT []string
		var fastForwarded []string
		env.eng.Git = func(_ context.Context, _ string) (string, error) { return "", nil }
		env.eng.GitBranch = func(_ context.Context, _ string) (string, error) { return "main", nil }
		env.eng.WorktreeRemove = func(_ context.Context, _, dir string) error {
			removedWT = append(removedWT, dir)
			return nil
		}
		env.eng.GitFastForward = func(_ context.Context, dir, _ string) error {
			fastForwarded = append(fastForwarded, dir)
			return nil
		}
		env.eng.Only = "jira:cub"

		if err := env.eng.Tick(ctx); err != nil {
			t.Fatalf("Tick() error = %v", err)
		}
		if got := claimRowFor(t, env.st, "jira:cub", "CUB-1"); got.CleanupPending {
			t.Fatalf("CUB-1 CleanupPending = true, want false")
		}
		if got := claimRowFor(t, env.st, "jira:acme", "ACME-1"); !got.CleanupPending {
			t.Fatalf("ACME-1 CleanupPending = false, want true (unscoped source)")
		}
		if closed := env.herd.closedTabs(); len(closed) != 1 || closed[0] != "w1:t2" {
			t.Fatalf("closed tabs = %v, want [w1:t2]", closed)
		}
		if len(removedWT) != 1 || removedWT[0] != cubWT {
			t.Fatalf("removed worktrees = %v, want [%s]", removedWT, cubWT)
		}
		if len(fastForwarded) != 1 || fastForwarded[0] != cubCwd {
			t.Fatalf("fast-forwarded = %v, want [%s]", fastForwarded, cubCwd)
		}
	})

	t.Run("all sources settle active and pending-cleanup claims when Only is empty", func(t *testing.T) {
		ctx := context.Background()
		acmeItem := readyItem("ACME-1", "Acme active")
		cubItem := readyItem("CUB-1", "Cub active")
		cubItem.Source = "jira:cub"
		env := newTickEnv(t, []source.Item{acmeItem}, true, true)
		cubSrc, cubCwd := addCubSource(t, env, config.OutputModePR, cubItem)

		acmePendingWT := filepath.Join(env.eng.Config.Sources[0].Cwd, ".worktrees", "slot-2")
		cubPendingWT := filepath.Join(cubCwd, ".worktrees", "slot-2")
		at := env.now.Add(-time.Hour)
		for _, c := range []store.Claim{
			{
				Source: "jira:acme", ID: "ACME-1", ClaimedAt: at, UpdatedAt: at,
				Machine: "test-host", TabID: "w1:t1", WorkspaceID: "w1", State: store.Started,
			},
			{
				Source: "jira:cub", ID: "CUB-1", ClaimedAt: at, UpdatedAt: at,
				Machine: "test-host", TabID: "w1:t2", WorkspaceID: "w1", State: store.Started,
			},
			{
				Source: "jira:acme", ID: "ACME-2", ClaimedAt: at, UpdatedAt: at,
				Machine: "test-host", TabID: "w1:t3", WorkspaceID: "w1", Worktree: acmePendingWT,
				State: store.Done, CleanupPending: true,
			},
			{
				Source: "jira:cub", ID: "CUB-2", ClaimedAt: at, UpdatedAt: at,
				Machine: "test-host", TabID: "w1:t4", WorkspaceID: "w1", Worktree: cubPendingWT,
				State: store.Done, CleanupPending: true,
			},
		} {
			if err := env.st.InsertClaim(ctx, c); err != nil {
				t.Fatal(err)
			}
		}
		env.pulls.merged = []gh.PR{
			pullRequest("[ACME-1] ship acme", true),
			{
				Repo: "cub/widgets", Number: 2, Title: "[CUB-1] ship cub", URL: "https://example.test/pull/2", Merged: true,
				CreatedAt: env.now.Add(-2 * time.Hour), MergedAt: env.now.Add(-time.Hour),
			},
		}
		env.herd.tabs = []herdr.Tab{
			{ID: "w1:t1", WorkspaceID: "w1", Label: "ACME-1", AgentStatus: herdr.AgentStatusIdle, PaneCount: 1},
			{ID: "w1:t2", WorkspaceID: "w1", Label: "CUB-1", AgentStatus: herdr.AgentStatusIdle, PaneCount: 1},
			{ID: "w1:t3", WorkspaceID: "w1", Label: "ACME-2", AgentStatus: herdr.AgentStatusDone, PaneCount: 1},
			{ID: "w1:t4", WorkspaceID: "w1", Label: "CUB-2", AgentStatus: herdr.AgentStatusDone, PaneCount: 1},
		}
		var removedWT []string
		env.eng.Git = func(_ context.Context, _ string) (string, error) { return "", nil }
		env.eng.WorktreeRemove = func(_ context.Context, _, dir string) error {
			removedWT = append(removedWT, dir)
			return nil
		}

		if err := env.eng.Settle(ctx, nil); err != nil {
			t.Fatalf("Settle() error = %v", err)
		}
		if got := claimRowFor(t, env.st, "jira:acme", "ACME-1"); got.State != store.Done {
			t.Fatalf("ACME-1 state = %s, want done", got.State)
		}
		if got := claimRowFor(t, env.st, "jira:cub", "CUB-1"); got.State != store.Done {
			t.Fatalf("CUB-1 state = %s, want done", got.State)
		}
		if got := claimRowFor(t, env.st, "jira:acme", "ACME-2"); got.CleanupPending {
			t.Fatalf("ACME-2 CleanupPending = true, want false")
		}
		if got := claimRowFor(t, env.st, "jira:cub", "CUB-2"); got.CleanupPending {
			t.Fatalf("CUB-2 CleanupPending = true, want false")
		}
		if fin := env.src.finishIDs(); len(fin) != 1 || fin[0] != "ACME-1" {
			t.Fatalf("acme finishes = %v, want [ACME-1]", fin)
		}
		if fin := cubSrc.finishIDs(); len(fin) != 1 || fin[0] != "CUB-1" {
			t.Fatalf("cub finishes = %v, want [CUB-1]", fin)
		}
		if closed := env.herd.closedTabs(); len(closed) != 4 {
			t.Fatalf("closed tabs = %v, want all 4 tabs closed", closed)
		}
		if len(removedWT) != 2 {
			t.Fatalf("removed worktrees = %v, want 2", removedWT)
		}
	})
}

type slowTransitionsSource struct {
	*memSource
	fn func(ctx context.Context, id string) ([]source.Transition, error)
}

func (s *slowTransitionsSource) Transitions(ctx context.Context, id string) ([]source.Transition, error) {
	return s.fn(ctx, id)
}

func TestSettleSurvivesHangingTransitionsCallAndSettlesOtherItems(t *testing.T) {
	ctx := context.Background()
	itemSlow := readyItem("PRJ-1", "Slow transitions")
	itemSlow.State = "To Do"
	itemSettle := readyItem("PRJ-2", "Ready to settle")
	itemSettle.State = "Selected"

	env := newTickEnv(t, []source.Item{itemSlow, itemSettle}, true, true)
	wk := source.WorkflowKey{Project: "PRJ", Workflow: "Task"}
	oldToDo := []source.Transition{{ID: "11", Name: "Old Select", To: "Selected"}}
	if err := env.st.UpsertWorkflowTransitions(ctx, "jira:acme", map[source.WorkflowKey]source.WorkflowGraph{
		wk: {"To Do": oldToDo},
	}, env.now.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}

	wrapped := &slowTransitionsSource{
		memSource: env.src,
		fn: func(callCtx context.Context, id string) ([]source.Transition, error) {
			if id == "PRJ-1" {
				<-callCtx.Done()
				return nil, callCtx.Err()
			}
			return []source.Transition{{ID: "21", Name: "Start", To: "In Progress"}}, nil
		},
	}
	env.eng.Sources["jira:acme"] = wrapped

	perCall := 40 * time.Millisecond
	env.eng.Config.Sources[0].TransitionsTimeout = &perCall
	env.eng.SettleStepTimeout = time.Second
	env.eng.SettleTimeout = 2 * time.Second

	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t2", WorkspaceID: "w1", Label: "PRJ-2",
		AgentStatus: herdr.AgentStatusIdle, PaneCount: 1,
	}}
	env.pulls.merged = ghPR("[PRJ-2] ship")
	seedClaim(t, env.st, "PRJ-2", store.Started, env.now, "w1:t2", "w1")

	var logs bytes.Buffer
	restoreLogs := captureLog(t, &logs)
	defer restoreLogs()

	if err := env.eng.Settle(ctx, nil); err != nil {
		t.Fatalf("Settle() error = %v, want nil", err)
	}
	if !strings.Contains(logs.String(), "PRJ-1") {
		t.Fatalf("logs = %q, want warning naming PRJ-1", logs.String())
	}
	if got := env.src.finishIDs(); len(got) != 1 || got[0] != "PRJ-2" {
		t.Fatalf("finishes = %v, want [PRJ-2]", got)
	}
	if got := claimRow(t, env.st, "PRJ-2"); got.State != store.Done {
		t.Fatalf("PRJ-2 claim state = %s, want done", got.State)
	}
	cached, err := env.st.WorkflowTransitions(ctx, "jira:acme")
	if err != nil {
		t.Fatal(err)
	}
	if got := cached[wk]["To Do"]; len(got) != 1 || got[0].ID != "11" {
		t.Fatalf("cached To Do = %+v, want preserved old transition 11", got)
	}
	if got := cached[wk]["Selected"]; len(got) != 1 || got[0].ID != "21" {
		t.Fatalf("cached Selected = %+v, want refreshed transition 21", got)
	}
}
