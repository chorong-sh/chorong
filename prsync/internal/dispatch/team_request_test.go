package dispatch

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/prsync/internal/config"
	"github.com/chorong-sh/chorong/prsync/internal/herdr"
	"github.com/chorong-sh/chorong/prsync/internal/ledger"
	"github.com/chorong-sh/chorong/prsync/internal/scan"
)

type fakeGuardRunner struct {
	mu      sync.Mutex
	calls   []GuardContext
	allowFn func(gctx GuardContext) (bool, string, error)
}

func (f *fakeGuardRunner) Check(_ context.Context, _ string, gctx GuardContext) (bool, string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, gctx)
	f.mu.Unlock()
	if f.allowFn != nil {
		return f.allowFn(gctx)
	}
	return true, "", nil
}

func fixtureTeamRequestPR(num int, headSHA string, reqs ...string) scan.PR {
	pr := fixtureEligiblePR()
	pr.Number = num
	pr.URL = "https://github.com/acme/widgets/pull/" + string(rune('0'+num%10))
	pr.HeadSHA = headSHA
	pr.Base = "main"
	pr.DefaultBranch = "main"
	pr.Unaddressed = false
	pr.BlockingComments = nil
	pr.ReviewRequests = reqs
	return pr
}

func TestMatchTeamRequest(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		repo      string
		reqs      []string
		teams     []string
		wantTeam  string
		wantMatch bool
	}{
		{
			name:      "matches slug in same org",
			repo:      "acme/widgets",
			reqs:      []string{"User:bob", "Team:security"},
			teams:     []string{"acme/security"},
			wantTeam:  "acme/security",
			wantMatch: true,
		},
		{
			name:      "does not match slug in different org",
			repo:      "other/widgets",
			reqs:      []string{"Team:security"},
			teams:     []string{"acme/security"},
			wantMatch: false,
		},
		{
			name:      "case-insensitive returns configured casing",
			repo:      "ACME/widgets",
			reqs:      []string{"Team:Security-Team"},
			teams:     []string{"acme/security-team"},
			wantTeam:  "acme/security-team",
			wantMatch: true,
		},
		{
			name:      "full org/slug in review requests",
			repo:      "other/widgets",
			reqs:      []string{"Team:acme/security"},
			teams:     []string{"acme/security"},
			wantTeam:  "acme/security",
			wantMatch: true,
		},
		{
			name:      "config order wins when multiple teams pending",
			repo:      "acme/widgets",
			reqs:      []string{"Team:perf", "Team:security"},
			teams:     []string{"acme/security", "acme/perf"},
			wantTeam:  "acme/security",
			wantMatch: true,
		},
		{
			name:      "no team requests",
			repo:      "acme/widgets",
			reqs:      []string{"User:alice"},
			teams:     []string{"acme/security"},
			wantMatch: false,
		},
		{
			name:      "empty requests",
			repo:      "acme/widgets",
			reqs:      nil,
			teams:     []string{"acme/security"},
			wantMatch: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pr := scan.PR{Repo: tc.repo, ReviewRequests: tc.reqs}
			gotTeam, gotMatch := MatchTeamRequest(pr, tc.teams)
			if gotMatch != tc.wantMatch || gotTeam != tc.wantTeam {
				t.Fatalf("MatchTeamRequest() = (%q, %v), want (%q, %v)", gotTeam, gotMatch, tc.wantTeam, tc.wantMatch)
			}
		})
	}
}

func TestRenderTeamRequestPrompt(t *testing.T) {
	t.Parallel()

	id := "PROJ-42"
	pr := scan.PR{
		Repo:       "acme/widgets",
		Number:     42,
		URL:        "https://github.com/acme/widgets/pull/42",
		Head:       "feat-auth",
		HeadSHA:    "deadbeef",
		Base:       "main",
		Title:      "[PROJ-42] Add auth check",
		State:      "OPEN",
		Identifier: &id,
	}
	tmpl := "repo={{.Repo}} num={{.Number}} url={{.URL}} head={{.Head}} sha={{.HeadSHA}} base={{.Base}} title={{.Title}} state={{.State}} id={{.Identifier}} team={{.Team}} org={{.TeamOrg}} slug={{.TeamSlug}}"
	got, err := RenderTeamRequestPrompt(tmpl, pr, "acme/security")
	if err != nil {
		t.Fatalf("RenderTeamRequestPrompt() error = %v", err)
	}
	want := "repo=acme/widgets num=42 url=https://github.com/acme/widgets/pull/42 head=feat-auth sha=deadbeef base=main title=[PROJ-42] Add auth check state=open id=PROJ-42 team=acme/security org=acme slug=security"
	if got != want {
		t.Fatalf("RenderTeamRequestPrompt() =\n%s\nwant:\n%s", got, want)
	}

	if _, err := RenderTeamRequestPrompt("bad {{.NoSuchField}}", pr, "acme/security"); err == nil {
		t.Fatal("RenderTeamRequestPrompt(unknown field) succeeded, want error")
	}
}

func TestRunTeamRequestsAutoAndHeadDedupe(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfg := config.Defaults()
	cfg.DryRun = false
	cfg.StateFile = filepath.Join(dir, "state.json")
	cfg.Policy.LedgerFile = filepath.Join(dir, "ledger.jsonl")
	cfg.GatePoll = time.Millisecond
	cfg.TeamRequestDispatch = config.PolicyAuto
	cfg.TeamRequestTeams = []string{"acme/security"}
	cfg.TeamRequestPromptTemplate = "Run /pre-review for {{.Team}} on {{.Repo}}#{{.Number}} ({{.URL}}) branch={{.Head}} base={{.Base}} title={{.Title}}"
	cfg.TeamRequestOnce = config.TeamRequestOnceHead

	store := FileStore{Path: cfg.StateFile}
	// Seed prior comment dedupe state to verify team-request never clobbers it.
	if err := store.Save(State{
		"acme/widgets#123": {
			DispatchedCommentIDs: []string{"c1"},
			DispatchedAt:         fixtureNow.Add(-time.Hour).Format(time.RFC3339),
		},
	}); err != nil {
		t.Fatalf("seed state: %v", err)
	}
	lgr := &ledger.Store{Path: cfg.Policy.LedgerFile}

	pr := fixtureTeamRequestPR(123, "head1", "Team:security")
	h := &scriptHerdr{
		lists:   [][]herdr.Agent{{idleAgent("w2:pC", "w2:tC")}},
		prompts: []herdr.PromptOutcome{{Status: herdr.PromptMatched}},
	}
	clk := &fakeClock{now: fixtureNow}

	// Round 1: dispatches once with matched team filled in.
	doc1, err := RunTeamRequests(context.Background(), h, store, cfg, TeamRequestOptions{
		Doc:     scan.Document{PRs: []scan.PR{pr}},
		Ledger:  lgr,
		Clock:   clk,
		Sleeper: &fakeSleeper{clock: clk},
	}, fixtureNow)
	if err != nil {
		t.Fatalf("round 1 RunTeamRequests() error = %v", err)
	}
	if len(doc1.Decisions) != 1 {
		t.Fatalf("round 1 decisions = %+v, want 1", doc1.Decisions)
	}
	d1 := doc1.Decisions[0]
	if d1.Decision != TeamRequestDecisionDispatch || d1.Kind != KindTeamRequest || d1.Team != "acme/security" || d1.Outcome != ledger.OutcomeDispatched {
		t.Fatalf("round 1 decision = %+v", d1)
	}
	if h.promptN != 1 {
		t.Fatalf("round 1 prompts sent = %d, want 1", h.promptN)
	}
	if !strings.Contains(d1.Prompt, "Run /pre-review for acme/security on acme/widgets#123") {
		t.Errorf("round 1 prompt = %q", d1.Prompt)
	}
	// Verify prior comment dedupe state was preserved.
	stAfter, err := store.Load()
	if err != nil {
		t.Fatalf("reload state: %v", err)
	}
	if len(stAfter["acme/widgets#123"].DispatchedCommentIDs) != 1 || stAfter["acme/widgets#123"].DispatchedCommentIDs[0] != "c1" {
		t.Fatalf("comment dedupe state clobbered: %+v", stAfter["acme/widgets#123"])
	}
	// Verify ledger recorded the team-request dispatch.
	entries, err := lgr.Query(ledger.Filter{PR: "acme/widgets#123", Kind: ledger.KindTeamRequest})
	if err != nil || len(entries) != 1 || entries[0].HeadSHA != "head1" || entries[0].Outcome != ledger.OutcomeDispatched {
		t.Fatalf("ledger entries = %+v, err=%v", entries, err)
	}

	// Round 2: same head does not re-send.
	h2 := &scriptHerdr{lists: [][]herdr.Agent{{idleAgent("w2:pC", "w2:tC")}}}
	doc2, err := RunTeamRequests(context.Background(), h2, store, cfg, TeamRequestOptions{
		Doc:     scan.Document{PRs: []scan.PR{pr}},
		Ledger:  lgr,
		Clock:   clk,
		Sleeper: &fakeSleeper{clock: clk},
	}, fixtureNow.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("round 2 RunTeamRequests() error = %v", err)
	}
	if len(doc2.Decisions) != 1 || doc2.Decisions[0].Decision != TeamRequestDecisionSkip || doc2.Decisions[0].Reason != "already_sent_for_head" {
		t.Fatalf("round 2 decisions = %+v, want skip/already_sent_for_head", doc2.Decisions)
	}
	if h2.promptN != 0 {
		t.Fatalf("round 2 sent %d prompts, want 0", h2.promptN)
	}

	// Round 3: new head pushed while team request still pending -> dispatches again (once=head).
	prHead2 := fixtureTeamRequestPR(123, "head2", "Team:security")
	h3 := &scriptHerdr{
		lists:   [][]herdr.Agent{{idleAgent("w2:pC", "w2:tC")}},
		prompts: []herdr.PromptOutcome{{Status: herdr.PromptMatched}},
	}
	doc3, err := RunTeamRequests(context.Background(), h3, store, cfg, TeamRequestOptions{
		Doc:     scan.Document{PRs: []scan.PR{prHead2}},
		Ledger:  lgr,
		Clock:   clk,
		Sleeper: &fakeSleeper{clock: clk},
	}, fixtureNow.Add(10*time.Minute))
	if err != nil {
		t.Fatalf("round 3 RunTeamRequests() error = %v", err)
	}
	if len(doc3.Decisions) != 1 || doc3.Decisions[0].Decision != TeamRequestDecisionDispatch || h3.promptN != 1 {
		t.Fatalf("round 3 decisions = %+v (promptN=%d), want dispatch", doc3.Decisions, h3.promptN)
	}

	// Round 4: team request gone (a member reviewed) -> no dispatch, reason no_team_request.
	prGone := fixtureTeamRequestPR(123, "head3")
	h4 := &scriptHerdr{lists: [][]herdr.Agent{{idleAgent("w2:pC", "w2:tC")}}}
	doc4, err := RunTeamRequests(context.Background(), h4, store, cfg, TeamRequestOptions{
		Doc:     scan.Document{PRs: []scan.PR{prGone}},
		Ledger:  lgr,
		Clock:   clk,
		Sleeper: &fakeSleeper{clock: clk},
	}, fixtureNow.Add(15*time.Minute))
	if err != nil {
		t.Fatalf("round 4 RunTeamRequests() error = %v", err)
	}
	if len(doc4.Decisions) != 1 || doc4.Decisions[0].Decision != TeamRequestDecisionSkip || doc4.Decisions[0].Reason != "no_team_request" || h4.promptN != 0 {
		t.Fatalf("round 4 decisions = %+v (promptN=%d), want skip/no_team_request", doc4.Decisions, h4.promptN)
	}
}

func TestRunTeamRequestsOncePR(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfg := config.Defaults()
	cfg.DryRun = false
	cfg.StateFile = filepath.Join(dir, "state.json")
	cfg.Policy.LedgerFile = filepath.Join(dir, "ledger.jsonl")
	cfg.GatePoll = time.Millisecond
	cfg.TeamRequestDispatch = config.PolicyAuto
	cfg.TeamRequestTeams = []string{"acme/security"}
	cfg.TeamRequestPromptTemplate = "Pre-review {{.Team}} on #{{.Number}}"
	cfg.TeamRequestOnce = config.TeamRequestOncePR

	store := FileStore{Path: cfg.StateFile}
	lgr := &ledger.Store{Path: cfg.Policy.LedgerFile}
	clk := &fakeClock{now: fixtureNow}

	// Round 1: dispatches on head1.
	h1 := &scriptHerdr{
		lists:   [][]herdr.Agent{{idleAgent("w2:pC", "w2:tC")}},
		prompts: []herdr.PromptOutcome{{Status: herdr.PromptMatched}},
	}
	doc1, err := RunTeamRequests(context.Background(), h1, store, cfg, TeamRequestOptions{
		Doc:     scan.Document{PRs: []scan.PR{fixtureTeamRequestPR(123, "head1", "Team:security")}},
		Ledger:  lgr,
		Clock:   clk,
		Sleeper: &fakeSleeper{clock: clk},
	}, fixtureNow)
	if err != nil {
		t.Fatalf("round 1 error = %v", err)
	}
	if len(doc1.Decisions) != 1 || doc1.Decisions[0].Decision != TeamRequestDecisionDispatch {
		t.Fatalf("round 1 decisions = %+v", doc1.Decisions)
	}

	// Round 2: new head pushed, but once=pr skips with already_sent_for_pr.
	h2 := &scriptHerdr{lists: [][]herdr.Agent{{idleAgent("w2:pC", "w2:tC")}}}
	doc2, err := RunTeamRequests(context.Background(), h2, store, cfg, TeamRequestOptions{
		Doc:     scan.Document{PRs: []scan.PR{fixtureTeamRequestPR(123, "head2", "Team:security")}},
		Ledger:  lgr,
		Clock:   clk,
		Sleeper: &fakeSleeper{clock: clk},
	}, fixtureNow.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("round 2 error = %v", err)
	}
	if len(doc2.Decisions) != 1 || doc2.Decisions[0].Decision != TeamRequestDecisionSkip || doc2.Decisions[0].Reason != "already_sent_for_pr" || h2.promptN != 0 {
		t.Fatalf("round 2 decisions = %+v (promptN=%d), want skip/already_sent_for_pr", doc2.Decisions, h2.promptN)
	}
}

func TestRunTeamRequestsDryRunAndOff(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfg := config.Defaults()
	cfg.DryRun = false
	cfg.StateFile = filepath.Join(dir, "state.json")
	cfg.Policy.LedgerFile = filepath.Join(dir, "ledger.jsonl")
	cfg.TeamRequestTeams = []string{"acme/security"}
	cfg.TeamRequestPromptTemplate = "Pre-review {{.Team}} on #{{.Number}}"

	store := FileStore{Path: cfg.StateFile}
	lgr := &ledger.Store{Path: cfg.Policy.LedgerFile}
	pr := fixtureTeamRequestPR(123, "head1", "Team:security")

	// off -> nothing returned.
	cfg.TeamRequestDispatch = config.PolicyOff
	docOff, err := RunTeamRequests(context.Background(), &scriptHerdr{}, store, cfg, TeamRequestOptions{
		Doc:    scan.Document{PRs: []scan.PR{pr}},
		Ledger: lgr,
	}, fixtureNow)
	if err != nil || len(docOff.Decisions) != 0 {
		t.Fatalf("off: decisions=%+v err=%v, want empty", docOff.Decisions, err)
	}

	// dry-run -> records decision, sends nothing, writes no ledger.
	cfg.TeamRequestDispatch = config.PolicyDryRun
	h := &scriptHerdr{lists: [][]herdr.Agent{{idleAgent("w2:pC", "w2:tC")}}}
	docDry, err := RunTeamRequests(context.Background(), h, store, cfg, TeamRequestOptions{
		Doc:    scan.Document{PRs: []scan.PR{pr}},
		Ledger: lgr,
	}, fixtureNow)
	if err != nil {
		t.Fatalf("dry-run error = %v", err)
	}
	if len(docDry.Decisions) != 1 {
		t.Fatalf("dry-run decisions = %+v, want 1", docDry.Decisions)
	}
	d := docDry.Decisions[0]
	if d.Decision != TeamRequestDecisionDryRun || d.Mode != config.PolicyDryRun || d.Outcome != ledger.OutcomeDryRun || d.Team != "acme/security" {
		t.Fatalf("dry-run decision = %+v", d)
	}
	if d.Prompt != "Pre-review acme/security on #123" {
		t.Errorf("dry-run prompt = %q", d.Prompt)
	}
	if h.promptN != 0 {
		t.Fatalf("dry-run sent %d prompts, want 0", h.promptN)
	}
	entries, err := lgr.Load()
	if err != nil || len(entries) != 0 {
		t.Fatalf("dry-run wrote ledger entries = %+v, err=%v", entries, err)
	}
}

func TestRunTeamRequestsGuards(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	holdPath := filepath.Join(dir, "holds.tsv")
	writeTestFile(t, holdPath, "acme/widgets#1\tmanual hold\n")

	cfg := config.Defaults()
	cfg.DryRun = false
	cfg.StateFile = filepath.Join(dir, "state.json")
	cfg.Policy.LedgerFile = filepath.Join(dir, "ledger.jsonl")
	cfg.DispatchHoldFile = holdPath
	cfg.Policy.HoldLabels = []string{"hold"}
	cfg.Policy.SkipDrafts = true
	cfg.Policy.SkipStacked = true
	cfg.Policy.SkipOtherMachine = true
	cfg.Policy.DailyCap = 1
	cfg.Policy.GuardCommand = "check-guard"
	cfg.GatePoll = time.Millisecond
	cfg.TeamRequestDispatch = config.PolicyAuto
	cfg.TeamRequestTeams = []string{"acme/security"}
	cfg.TeamRequestPromptTemplate = "Pre-review {{.Team}} on #{{.Number}}"

	prHeldFile := fixtureTeamRequestPR(1, "h1", "Team:security")
	prHeldLabel := fixtureTeamRequestPR(2, "h2", "Team:security")
	prHeldLabel.Labels = []string{"hold"}
	prDraft := fixtureTeamRequestPR(3, "h3", "Team:security")
	prDraft.IsDraft = true
	prStacked := fixtureTeamRequestPR(4, "h4", "Team:security")
	prStacked.Base = "feat-parent"
	prOtherMachine := fixtureTeamRequestPR(5, "h5", "Team:security")
	prOtherMachine.Tab = &scan.Tab{TabID: "t5", PaneID: strPtr("p5"), AgentStatus: "idle", Machine: "mac2"}
	prOutOfScope := fixtureTeamRequestPR(6, "h6", "Team:security")
	prOutOfScope.OutOfScope = "tab on mac2"
	prAlreadyRound := fixtureTeamRequestPR(7, "h7", "Team:security")
	prGuardDenied := fixtureTeamRequestPR(8, "h8", "Team:security")
	prNoTab := fixtureTeamRequestPR(9, "h9", "Team:security")
	prNoTab.Tab = nil
	prAllowed := fixtureTeamRequestPR(10, "h10", "Team:security")
	prDailyCap := fixtureTeamRequestPR(11, "h11", "Team:security")
	prNoTeam := fixtureTeamRequestPR(12, "h12", "User:bob")

	guard := &fakeGuardRunner{
		allowFn: func(gctx GuardContext) (bool, string, error) {
			if gctx.PR == "acme/widgets#8" {
				return false, "blocked by custom guard", nil
			}
			return true, "", nil
		},
	}

	h := &scriptHerdr{
		lists:   [][]herdr.Agent{{idleAgent("w2:pC", "w2:tC")}},
		prompts: []herdr.PromptOutcome{{Status: herdr.PromptMatched}},
	}
	clk := &fakeClock{now: fixtureNow}
	store := FileStore{Path: cfg.StateFile}
	lgr := &ledger.Store{Path: cfg.Policy.LedgerFile}

	doc, err := RunTeamRequests(context.Background(), h, store, cfg, TeamRequestOptions{
		Doc: scan.Document{PRs: []scan.PR{
			prHeldFile, prHeldLabel, prDraft, prStacked, prOtherMachine,
			prOutOfScope, prAlreadyRound, prGuardDenied, prNoTab, prAllowed, prDailyCap, prNoTeam,
		}},
		SkipPRs: map[string]bool{"acme/widgets#7": true},
		Ledger:  lgr,
		Guard:   guard,
		Clock:   clk,
		Sleeper: &fakeSleeper{clock: clk},
	}, fixtureNow)
	if err != nil {
		t.Fatalf("RunTeamRequests() error = %v", err)
	}
	if len(doc.Decisions) != 12 {
		t.Fatalf("len(decisions) = %d, want 12: %+v", len(doc.Decisions), doc.Decisions)
	}

	want := map[int]struct {
		decision string
		reason   string
	}{
		1:  {TeamRequestDecisionSkip, "held"},
		2:  {TeamRequestDecisionSkip, "held"},
		3:  {TeamRequestDecisionSkip, "draft"},
		4:  {TeamRequestDecisionSkip, "stacked_pr"},
		5:  {TeamRequestDecisionSkip, "other_machine:mac2"},
		6:  {TeamRequestDecisionSkip, "out_of_scope"},
		7:  {TeamRequestDecisionSkip, "already_dispatched_this_round"},
		8:  {TeamRequestDecisionSkip, "guard_command_failed"},
		9:  {TeamRequestDecisionSkip, "no_tab"},
		10: {TeamRequestDecisionDispatch, ""},
		11: {TeamRequestDecisionSkip, "daily_cap"},
		12: {TeamRequestDecisionSkip, "no_team_request"},
	}
	for _, d := range doc.Decisions {
		w := want[d.Number]
		if d.Decision != w.decision || d.Reason != w.reason {
			t.Errorf("PR #%d = (%q, %q, detail=%q), want (%q, %q)", d.Number, d.Decision, d.Reason, d.Detail, w.decision, w.reason)
		}
	}
	if h.promptN != 1 {
		t.Fatalf("prompts sent = %d, want 1 (only PR #10)", h.promptN)
	}
}

func TestRunTeamRequestsParallelWithLease(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	checkout := gitRepo(t)
	cfg := config.Defaults()
	cfg.DryRun = false
	cfg.StateFile = filepath.Join(dir, "state.json")
	cfg.Policy.LedgerFile = filepath.Join(dir, "ledger.jsonl")
	cfg.GatePoll = time.Millisecond
	cfg.DispatchMaxParallel = 2
	cfg.GateLease = "required"
	cfg.Checkout = checkout
	cfg.TeamRequestDispatch = config.PolicyAuto
	cfg.TeamRequestTeams = []string{"acme/security"}
	cfg.TeamRequestPromptTemplate = "Pre-review {{.Team}} on #{{.Number}}"

	pr1 := fixtureTeamRequestPR(1, "h1", "Team:security")
	pr1.Tab = &scan.Tab{TabID: "t1", PaneID: strPtr("p1"), AgentStatus: "idle"}
	pr2 := fixtureTeamRequestPR(2, "h2", "Team:security")
	pr2.Tab = &scan.Tab{TabID: "t2", PaneID: strPtr("p2"), AgentStatus: "idle"}

	store := FileStore{Path: cfg.StateFile}
	lgr := &ledger.Store{Path: cfg.Policy.LedgerFile}
	clk := &fakeClock{now: fixtureNow}

	// Missing gate_lease=required must fail with ErrLeaseRequired.
	badCfg := cfg
	badCfg.GateLease = "auto"
	_, err := RunTeamRequests(context.Background(), &scriptHerdr{}, store, badCfg, TeamRequestOptions{
		Doc:     scan.Document{PRs: []scan.PR{pr1, pr2}},
		Ledger:  lgr,
		Clock:   clk,
		Sleeper: &fakeSleeper{clock: clk},
	}, fixtureNow)
	if !errors.Is(err, ErrLeaseRequired) {
		t.Fatalf("parallel without gate_lease=required error = %v, want ErrLeaseRequired", err)
	}

	// With guarded lease probe, both PRs dispatch in parallel with lease instruction prepended.
	ctx := WithProbes(context.Background(), Probes{
		Lease: &fakeLease{guarded: true, status: LeaseStatus{State: "free"}},
	})
	h := newConcurrentHerdr()
	h.postStatuses["p1"] = "idle"
	h.postStatuses["p2"] = "idle"
	h.onPrompt = func(_ context.Context, _, _ string) herdr.PromptOutcome {
		return herdr.PromptOutcome{Status: herdr.PromptMatched}
	}
	doc, err := RunTeamRequests(ctx, h, store, cfg, TeamRequestOptions{
		Doc:     scan.Document{PRs: []scan.PR{pr1, pr2}},
		Ledger:  lgr,
		Clock:   clk,
		Sleeper: &fakeSleeper{clock: clk},
	}, fixtureNow)
	if err != nil {
		t.Fatalf("parallel RunTeamRequests() error = %v", err)
	}
	if len(doc.Decisions) != 2 {
		t.Fatalf("decisions = %+v, want 2", doc.Decisions)
	}
	for _, d := range doc.Decisions {
		if d.Decision != TeamRequestDecisionDispatch {
			t.Errorf("PR #%d decision = %+v, want dispatch", d.Number, d)
		}
		if !strings.HasPrefix(d.Prompt, "Shared checkout:") {
			t.Errorf("PR #%d non-slash prompt should lead with lease instruction:\n%s", d.Number, d.Prompt)
		}
		if !strings.Contains(d.Prompt, "agentbus lease claim") {
			t.Errorf("PR #%d prompt missing lease instruction:\n%s", d.Number, d.Prompt)
		}
		if !strings.Contains(d.Prompt, "Pre-review acme/security on #") {
			t.Errorf("PR #%d prompt missing rendered template:\n%s", d.Number, d.Prompt)
		}
	}
}

func TestRenderCandidatePromptTeamRequestSlashCommand(t *testing.T) {
	t.Parallel()

	pr := fixtureTeamRequestPR(123, "head1", "Team:security")
	baseCfg := config.Defaults()
	baseCfg.DispatchLeaseInstruction = "Claim PR #{number} before editing; release after."

	tests := []struct {
		name        string
		maxParallel int
		prompt      string
		suffix      string
		want        string
	}{
		{
			name:        "slash command in parallel mode with suffix",
			maxParallel: 2,
			prompt:      "/pre-review acme/security #123",
			suffix:      "Extra suffix.",
			want:        "/pre-review acme/security #123\n\nClaim PR #123 before editing; release after.\n\nExtra suffix.",
		},
		{
			name:        "slash command in parallel mode without suffix",
			maxParallel: 2,
			prompt:      "/pre-review acme/security #123",
			suffix:      "",
			want:        "/pre-review acme/security #123\n\nClaim PR #123 before editing; release after.",
		},
		{
			name:        "slash command in serial mode with suffix",
			maxParallel: 1,
			prompt:      "/pre-review acme/security #123",
			suffix:      "Extra suffix.",
			want:        "/pre-review acme/security #123\n\nExtra suffix.",
		},
		{
			name:        "non-slash template in parallel mode with suffix",
			maxParallel: 2,
			prompt:      "Pre-review acme/security on #123",
			suffix:      "Extra suffix.",
			want:        "Claim PR #123 before editing; release after.\n\nPre-review acme/security on #123\n\nExtra suffix.",
		},
		{
			name:        "mid-string slash in parallel mode with suffix",
			maxParallel: 2,
			prompt:      "Run /pre-review for acme/security on #123",
			suffix:      "Extra suffix.",
			want:        "Claim PR #123 before editing; release after.\n\nRun /pre-review for acme/security on #123\n\nExtra suffix.",
		},
		{
			name:        "non-slash template in serial mode with suffix",
			maxParallel: 1,
			prompt:      "Pre-review acme/security on #123",
			suffix:      "Extra suffix.",
			want:        "Pre-review acme/security on #123\n\nExtra suffix.",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := baseCfg
			cfg.DispatchMaxParallel = tc.maxParallel
			cfg.PromptSuffix = tc.suffix
			prCopy := pr
			cand := Candidate{
				Repo:        pr.Repo,
				Number:      pr.Number,
				PR:          &prCopy,
				TeamRequest: &TeamRequestTarget{Team: "acme/security", Prompt: tc.prompt},
			}
			got := renderCandidatePrompt(cfg, Request{}, cand, "")
			if got != tc.want {
				t.Fatalf("renderCandidatePrompt() =\n%q\nwant:\n%q", got, tc.want)
			}
		})
	}
}

func TestRunTeamRequestsParallelSlashCommand(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	checkout := gitRepo(t)
	cfg := config.Defaults()
	cfg.DryRun = false
	cfg.StateFile = filepath.Join(dir, "state.json")
	cfg.Policy.LedgerFile = filepath.Join(dir, "ledger.jsonl")
	cfg.GatePoll = time.Millisecond
	cfg.DispatchMaxParallel = 2
	cfg.GateLease = "required"
	cfg.Checkout = checkout
	cfg.DispatchLeaseInstruction = "Claim PR #{number} before editing; release after."
	cfg.PromptSuffix = "Follow repo rules."
	cfg.TeamRequestDispatch = config.PolicyAuto
	cfg.TeamRequestTeams = []string{"acme/security"}
	cfg.TeamRequestPromptTemplate = "/pre-review {{.Team}} #{{.Number}}"

	pr := fixtureTeamRequestPR(123, "h1", "Team:security")
	pr.Tab = &scan.Tab{TabID: "t1", PaneID: strPtr("p1"), AgentStatus: "idle"}

	store := FileStore{Path: cfg.StateFile}
	lgr := &ledger.Store{Path: cfg.Policy.LedgerFile}
	clk := &fakeClock{now: fixtureNow}

	ctx := WithProbes(context.Background(), Probes{
		Lease: &fakeLease{guarded: true, status: LeaseStatus{State: "free"}},
	})
	var sentPrompt string
	h := newConcurrentHerdr()
	h.postStatuses["p1"] = "idle"
	h.onPrompt = func(_ context.Context, _, prompt string) herdr.PromptOutcome {
		sentPrompt = prompt
		return herdr.PromptOutcome{Status: herdr.PromptMatched}
	}

	doc, err := RunTeamRequests(ctx, h, store, cfg, TeamRequestOptions{
		Doc:     scan.Document{PRs: []scan.PR{pr}},
		Ledger:  lgr,
		Clock:   clk,
		Sleeper: &fakeSleeper{clock: clk},
	}, fixtureNow)
	if err != nil {
		t.Fatalf("RunTeamRequests() error = %v", err)
	}
	wantPrompt := "/pre-review acme/security #123\n\nClaim PR #123 before editing; release after.\n\nFollow repo rules."
	if len(doc.Decisions) != 1 || doc.Decisions[0].Decision != TeamRequestDecisionDispatch {
		t.Fatalf("decisions = %+v, want 1 dispatch", doc.Decisions)
	}
	if doc.Decisions[0].Prompt != wantPrompt {
		t.Fatalf("decision prompt =\n%q\nwant:\n%q", doc.Decisions[0].Prompt, wantPrompt)
	}
	if sentPrompt != wantPrompt {
		t.Fatalf("herdr received prompt =\n%q\nwant:\n%q", sentPrompt, wantPrompt)
	}
}
