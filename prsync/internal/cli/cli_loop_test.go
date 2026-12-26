package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/pkg/toolcli"
	"github.com/chorong-sh/chorong/prsync/internal/config"
	"github.com/chorong-sh/chorong/prsync/internal/dispatch"
	"github.com/chorong-sh/chorong/prsync/internal/ledger"
	"github.com/chorong-sh/chorong/prsync/internal/loop"
	"github.com/chorong-sh/chorong/prsync/internal/policy"
	"github.com/chorong-sh/chorong/prsync/internal/runlog"
	"github.com/fsnotify/fsnotify"
	executor "github.com/jaeyeom/go-cmdexec"
	"golang.org/x/sys/unix"
)

func TestCLILoopRunsMaxRoundsAndDoctorReportsState(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ghBin, herdrBin := fixtureBins(t)
	stateDir := t.TempDir()
	statePath := filepath.Join(stateDir, "state.json")
	cfgPath := writeLiveConfig(t, ghBin, herdrBin, statePath)

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{
		"loop", "--config", cfgPath, "--max-rounds", "2", "--dry-run",
	}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("loop exit = %d, want 0, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("round lines = %d, want 2:\n%s", len(lines), stdout.String())
	}
	var r1, r2 loop.RoundResult
	if err := json.Unmarshal([]byte(lines[0]), &r1); err != nil {
		t.Fatalf("decode round 1: %v", err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &r2); err != nil {
		t.Fatalf("decode round 2: %v", err)
	}
	if r1.Round != 1 || r2.Round != 2 || !r2.Dispatch.DryRun {
		t.Fatalf("rounds = %+v / %+v", r1, r2)
	}

	// After clean exit, doctor must report loop not running.
	docOut := runDoctorJSON(t, cfgPath)
	loopChk := findDoctorCheck(t, docOut, "loop")
	if loopChk.Status != toolcli.StatusOK || loopChk.Detail != loop.StateNotRunning {
		t.Fatalf("doctor after stop = %+v, want not running", loopChk)
	}
}

func TestCLIDoctorRunningAndStaleLoopStates(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	_, herdrBin := fixtureBins(t)
	stateDir := t.TempDir()
	cfgPath := writeScanConfig(t, "herdr_bin="+herdrBin+"\nstate_file="+filepath.Join(stateDir, "state.json")+"\n")
	hbPath := loop.HeartbeatPath(stateDir, cfgPath)

	// Write a fresh heartbeat for a live PID.
	if err := loop.WriteHeartbeat(hbPath, loop.Heartbeat{
		PID:        1, // init/launchd PID 1 is alive
		ConfigPath: cfgPath,
		Round:      5,
		State:      "running",
		StartedAt:  time.Now().UTC().Add(-10 * time.Minute),
		UpdatedAt:  time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	docOut := runDoctorJSON(t, cfgPath)
	loopChk := findDoctorCheck(t, docOut, "loop")
	// Note: under restricted macOS sandbox Kill(1, 0) returns EPERM -> ProcessAlive returns true!
	if loopChk.Status != toolcli.StatusOK || !strings.HasPrefix(loopChk.Detail, loop.StateRunning) {
		t.Fatalf("doctor running = %+v, want running", loopChk)
	}

	// Now make the heartbeat stale (old timestamp).
	if err := loop.WriteHeartbeat(hbPath, loop.Heartbeat{
		PID:        1,
		ConfigPath: cfgPath,
		Round:      5,
		State:      "running",
		StartedAt:  time.Now().UTC().Add(-2 * time.Hour),
		UpdatedAt:  time.Now().UTC().Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	docOut = runDoctorJSON(t, cfgPath)
	loopChk = findDoctorCheck(t, docOut, "loop")
	if loopChk.Status != toolcli.StatusWarn || !strings.HasPrefix(loopChk.Detail, loop.StateStale) {
		t.Fatalf("doctor stale = %+v, want warn/stale heartbeat", loopChk)
	}
}

func TestCLILoopEnsureHealthyExitsFastAndStaleRestarts(t *testing.T) {
	stateDir := t.TempDir()
	cfgPath := writeScanConfig(t, "state_file="+filepath.Join(stateDir, "state.json")+"\n")
	hbPath := loop.HeartbeatPath(stateDir, cfgPath)

	origSpawner := ensureSpawner
	origAlive := ensureIsAlive
	t.Cleanup(func() {
		ensureSpawner = origSpawner
		ensureIsAlive = origAlive
	})

	spawned := 0
	var lastArgs []string
	ensureSpawner = func(args []string) (int, error) {
		spawned++
		lastArgs = append([]string(nil), args...)
		return 9876, nil
	}
	ensureIsAlive = func(pid int) bool { return pid == 4242 }

	// 1. Fresh heartbeat + alive PID -> exit 0, no spawn.
	if err := loop.WriteHeartbeat(hbPath, loop.Heartbeat{
		PID:       4242,
		Round:     2,
		State:     "running",
		StartedAt: time.Now().UTC().Add(-time.Minute),
		UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"loop", "--ensure", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK || spawned != 0 {
		t.Fatalf("healthy ensure code=%d spawned=%d stderr=%q", code, spawned, stderr.String())
	}

	// 2. Stale heartbeat -> restarts detached forwarding --config (without --ensure).
	if err := loop.WriteHeartbeat(hbPath, loop.Heartbeat{
		PID:       4242,
		Round:     2,
		State:     "running",
		StartedAt: time.Now().UTC().Add(-2 * time.Hour),
		UpdatedAt: time.Now().UTC().Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	code = Execute(context.Background(), []string{"loop", "--ensure", "--config", cfgPath, "--parallel", "3", "--pause", "5s"}, &stdout, &stderr, executor.NewBasicExecutor())
	// Note: cfg missing gate_lease=required with --parallel 3 must refuse!
	if code != ExitUsage {
		t.Fatalf("ensure with --parallel 3 without gate_lease=required code=%d, want %d", code, ExitUsage)
	}

	cfgRequired := writeScanConfig(t, "gate_lease=required\nstate_file="+filepath.Join(stateDir, "state.json")+"\n")
	hbRequired := loop.HeartbeatPath(stateDir, cfgRequired)
	if err := loop.WriteHeartbeat(hbRequired, loop.Heartbeat{
		PID:       4242,
		Round:     2,
		State:     "running",
		StartedAt: time.Now().UTC().Add(-2 * time.Hour),
		UpdatedAt: time.Now().UTC().Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	code = Execute(context.Background(), []string{"loop", "--ensure", "--config", cfgRequired, "--parallel", "3", "--pause", "5s"}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK || spawned != 1 {
		t.Fatalf("stale ensure code=%d spawned=%d stderr=%q", code, spawned, stderr.String())
	}
	joined := strings.Join(lastArgs, " ")
	if !strings.HasPrefix(joined, "loop ") || strings.Contains(joined, "--ensure") || !strings.Contains(joined, "--parallel 3") || !strings.Contains(joined, "--pause 5s") {
		t.Fatalf("forwarded args = %v", lastArgs)
	}
}

func TestCLILoopRefusesSecondInstance(t *testing.T) {
	stateDir := t.TempDir()
	cfgPath := writeScanConfig(t, "state_file="+filepath.Join(stateDir, "state.json")+"\n")
	lock, err := loop.AcquireLock(loop.LockPath(stateDir, cfgPath))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"loop", "--config", cfgPath, "--max-rounds", "1"}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitPrecondition {
		t.Fatalf("second loop code=%d, want %d, stderr=%q", code, ExitPrecondition, stderr.String())
	}
	if !strings.Contains(stderr.String(), "already running") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestCLILoopBotRereviewDryRunAndLiveDedupe(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ghBin, herdrBin := fixtureBins(t)
	stateDir := t.TempDir()
	statePath := filepath.Join(stateDir, "state.json")
	snapPath := filepath.Join(t.TempDir(), "bot-snap.json")
	commentSentinel := filepath.Join(t.TempDir(), "comment.txt")
	t.Setenv("GH_FAKE_BOT_REREVIEW_FILE", snapPath)
	t.Setenv("GH_FAKE_COMMENT_SENTINEL", commentSentinel)
	t.Setenv("GH_FAKE_COMMENT_URL", "https://github.com/acme/widgets/pull/123#issuecomment-777")

	snapJSON := `{
		"data":{"repository":{"pullRequest":{
			"commits":{"nodes":[{"commit":{"oid":"abc123def456","committedDate":"2026-06-01T10:00:00Z","pushedDate":"2026-06-01T10:05:00Z"}}]},
			"reviews":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[{"author":{"login":"coderabbitai"},"state":"COMMENTED","submittedAt":"2026-06-01T09:50:00Z"}]},
			"reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[{"id":"t1","isResolved":true,"comments":{"nodes":[{"author":{"login":"coderabbitai"}}]}}]},
			"comments":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[]}
		}}}
	}`
	if err := os.WriteFile(snapPath, []byte(snapJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	cfgPath := writeLiveConfig(t, ghBin, herdrBin, statePath,
		"bot_rereview=auto",
		"bot_rereview_login=coderabbitai[bot]",
		"bot_rereview_body=@coderabbitai review",
	)

	// 1. --dry-run must preview without posting or writing ledger.
	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{
		"loop", "--config", cfgPath, "--max-rounds", "1", "--dry-run",
	}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("dry-run loop exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	var dryRound loop.RoundResult
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &dryRound); err != nil {
		t.Fatalf("decode dry round: %v\n%s", err, stdout.String())
	}
	if len(dryRound.BotRereview) != 1 || dryRound.BotRereview[0].Decision != policy.DecisionDryRun {
		t.Fatalf("dryRound.BotRereview = %+v", dryRound.BotRereview)
	}
	if _, err := os.Stat(commentSentinel); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("dry-run loop posted comment")
	}

	// 2. Live 2-round loop posts on round 1 and dedupes on round 2.
	stdout.Reset()
	stderr.Reset()
	code = Execute(context.Background(), []string{
		"loop", "--config", cfgPath, "--max-rounds", "2",
	}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("live loop exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("round lines = %d, want 2:\n%s", len(lines), stdout.String())
	}
	var r1, r2 loop.RoundResult
	if err := json.Unmarshal([]byte(lines[0]), &r1); err != nil {
		t.Fatalf("decode round 1: %v", err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &r2); err != nil {
		t.Fatalf("decode round 2: %v", err)
	}
	if len(r1.BotRereview) != 1 || r1.BotRereview[0].Decision != policy.DecisionDispatch {
		t.Fatalf("r1.BotRereview = %+v, want dispatch", r1.BotRereview)
	}
	if len(r2.BotRereview) != 1 || r2.BotRereview[0].Decision != policy.DecisionSkip || r2.BotRereview[0].Reason != "already_dispatched" {
		t.Fatalf("r2.BotRereview = %+v, want skip/already_dispatched", r2.BotRereview)
	}
	rawComment, err := os.ReadFile(commentSentinel)
	if err != nil {
		t.Fatalf("read comment sentinel: %v", err)
	}
	if !strings.Contains(string(rawComment), "@coderabbitai review") {
		t.Fatalf("comment args = %q", string(rawComment))
	}
}

func runDoctorJSON(t *testing.T, cfgPath string) toolcli.DoctorOutput {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"doctor", "--offline", "--json", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
	var out toolcli.DoctorOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("decode doctor json (exit %d): %v\nstderr=%q\nstdout=%q", code, err, stderr.String(), stdout.String())
	}
	return out
}

func findDoctorCheck(t *testing.T, out toolcli.DoctorOutput, name string) toolcli.CheckResult {
	t.Helper()
	for _, c := range out.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("doctor output missing %q check: %+v", name, out.Checks)
	return toolcli.CheckResult{}
}

func runSingleLoopRound(t *testing.T, cfgPath string, extraArgs ...string) loop.RoundResult {
	t.Helper()
	args := append([]string{"loop", "--config", cfgPath, "--max-rounds", "1"}, extraArgs...)
	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), args, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("loop %v exit = %d, want 0, stderr=%q stdout=%q", args, code, stderr.String(), stdout.String())
	}
	var res loop.RoundResult
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &res); err != nil {
		t.Fatalf("decode round result: %v\nstdout=%q", err, stdout.String())
	}
	return res
}

func findJudgmentReason(res loop.RoundResult, repo string, pr int, reason string) (loop.JudgmentItem, bool) {
	for _, it := range res.NeedsJudgment {
		if it.Repo == repo && it.PR == pr && it.Reason == reason {
			return it, true
		}
	}
	return loop.JudgmentItem{}, false
}

func setLoopTestPRFixtures(t *testing.T, mergeable, reviewDecision, ciConclusion string, hasRequests bool) {
	t.Helper()
	reqNodes := `[]`
	if hasRequests {
		reqNodes = `[{"requestedReviewer":{"__typename":"User","login":"reviewer-login"}}]`
	}
	searchBody := fmt.Sprintf(`{
  "data": {
    "search": {
      "nodes": [
        {
          "number": 123,
          "title": "[PROJ-123] Fix the widget",
          "url": "https://github.com/acme/widgets/pull/123",
          "state": "OPEN",
          "baseRefName": "main",
          "headRefName": "fix-widget",
          "headRefOid": "abc123def456",
          "updatedAt": "2026-01-01T10:00:00Z",
          "mergeable": %q,
          "mergeStateStatus": "CLEAN",
          "isDraft": false,
          "reviewDecision": %q,
          "reviewRequests": {"nodes": %s}
        }
      ]
    }
  }
}`, mergeable, reviewDecision, reqNodes)
	prViewBody := fmt.Sprintf(`{
  "number": 123,
  "title": "[PROJ-123] Fix the widget",
  "url": "https://github.com/acme/widgets/pull/123",
  "state": "OPEN",
  "baseRefName": "main",
  "headRefName": "fix-widget",
  "headRefOid": "abc123def456",
  "mergeable": %q,
  "mergeStateStatus": "CLEAN",
  "isDraft": false,
  "reviewDecision": %q,
  "reviewRequests": %s,
  "latestReviews": [],
  "statusCheckRollup": [{"name": "ci", "status": "COMPLETED", "conclusion": %q}]
}`, mergeable, reviewDecision, reqNodes, ciConclusion)
	dir := t.TempDir()
	searchPath := filepath.Join(dir, "search.json")
	prViewPath := filepath.Join(dir, "pr-view.json")
	writeFile(t, searchPath, searchBody)
	writeFile(t, prViewPath, prViewBody)
	t.Setenv("GH_FAKE_OPEN_PR_SEARCH_FILE", searchPath)
	t.Setenv("GH_FAKE_PR_VIEW_FILE", prViewPath)
}

func TestCLILoopNeedsJudgmentAllReasons(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ghBin, herdrBin := fixtureBins(t)

	// 1. ci_failing_unclassified (present when failing with no inbox/ledger, absent with inbox or ledger).
	t.Run("ci_failing_unclassified", func(t *testing.T) {
		t.Setenv("GH_FAKE_REVIEW_THREADS_FILE", emptyReviewThreadsFile(t))
		setLoopTestPRFixtures(t, "MERGEABLE", "APPROVED", "FAILURE", false)
		stateDir := t.TempDir()
		statePath := filepath.Join(stateDir, "state.json")
		cfgPath := writeLiveConfig(t, ghBin, herdrBin, statePath)

		res := runSingleLoopRound(t, cfgPath, "--dry-run")
		if _, ok := findJudgmentReason(res, "acme/widgets", 123, loop.ReasonCIFailingUnclassified); !ok {
			t.Fatalf("missing ci_failing_unclassified: %+v", res.NeedsJudgment)
		}
		if res.NeedsJudgmentCount != len(res.NeedsJudgment) {
			t.Fatalf("needs_judgment_count = %d, len = %d", res.NeedsJudgmentCount, len(res.NeedsJudgment))
		}

		// Adding a matching ci_fix_inbox entry suppresses ci_failing_unclassified.
		inboxDir := filepath.Join(stateDir, "ci_fix_inbox")
		writeInboxFile(t, inboxDir, "123.json", `{"repo":"acme/widgets","pr":123,"head_sha":"abc123def456","hint":"test flake"}`+"\n")
		resWithInbox := runSingleLoopRound(t, cfgPath, "--dry-run")
		if _, ok := findJudgmentReason(resWithInbox, "acme/widgets", 123, loop.ReasonCIFailingUnclassified); ok {
			t.Fatalf("ci_failing_unclassified should be suppressed by inbox: %+v", resWithInbox.NeedsJudgment)
		}

		// Removing inbox and recording a ci-fix ledger entry also suppresses it.
		if err := os.Remove(filepath.Join(inboxDir, "123.json")); err != nil {
			t.Fatal(err)
		}
		lgr := &ledger.Store{Path: filepath.Join(stateDir, "ledger.jsonl")}
		if err := lgr.Append(ledger.Entry{
			PR: "acme/widgets#123", HeadSHA: "abc123def456", Kind: dispatch.KindCIFix, Outcome: ledger.OutcomeDispatched, Time: time.Now().UTC(),
		}); err != nil {
			t.Fatal(err)
		}
		resWithLedger := runSingleLoopRound(t, cfgPath, "--dry-run")
		if _, ok := findJudgmentReason(resWithLedger, "acme/widgets", 123, loop.ReasonCIFailingUnclassified); ok {
			t.Fatalf("ci_failing_unclassified should be suppressed by ledger: %+v", resWithLedger.NeedsJudgment)
		}
	})

	// 2. no_tab and ambiguous_tab.
	t.Run("no_tab_and_ambiguous_tab", func(t *testing.T) {
		t.Setenv("GH_FAKE_REVIEW_THREADS_FILE", emptyReviewThreadsFile(t))
		setLoopTestPRFixtures(t, "MERGEABLE", "REVIEW_REQUIRED", "SUCCESS", false)

		noTabFile := filepath.Join(t.TempDir(), "tabs-empty.json")
		writeFile(t, noTabFile, `{"result":{"tabs":[]}}`)
		t.Setenv("HERDR_FAKE_TAB_LIST", noTabFile)

		cfgPath := writeLiveConfig(t, ghBin, herdrBin, filepath.Join(t.TempDir(), "state.json"))
		resNoTab := runSingleLoopRound(t, cfgPath, "--dry-run")
		if _, ok := findJudgmentReason(resNoTab, "acme/widgets", 123, loop.ReasonNoTab); !ok {
			t.Fatalf("missing no_tab: %+v", resNoTab.NeedsJudgment)
		}
		if _, ok := findJudgmentReason(resNoTab, "acme/widgets", 123, loop.ReasonAmbiguousTab); ok {
			t.Fatalf("unexpected ambiguous_tab: %+v", resNoTab.NeedsJudgment)
		}

		ambTabFile := filepath.Join(t.TempDir(), "tabs-ambiguous.json")
		writeFile(t, ambTabFile, `{"result":{"tabs":[{"tab_id":"w2:t1","workspace_id":"w2","label":"PROJ-123","agent_status":"idle","pane_count":1},{"tab_id":"w3:t2","workspace_id":"w3","label":"PROJ-123","agent_status":"idle","pane_count":1}]}}`)
		t.Setenv("HERDR_FAKE_TAB_LIST", ambTabFile)

		resAmb := runSingleLoopRound(t, cfgPath, "--dry-run")
		if _, ok := findJudgmentReason(resAmb, "acme/widgets", 123, loop.ReasonAmbiguousTab); !ok {
			t.Fatalf("missing ambiguous_tab: %+v", resAmb.NeedsJudgment)
		}
		if _, ok := findJudgmentReason(resAmb, "acme/widgets", 123, loop.ReasonNoTab); ok {
			t.Fatalf("ambiguous_tab must not also emit no_tab: %+v", resAmb.NeedsJudgment)
		}
	})

	// 3. tab_blocked (with minutes).
	t.Run("tab_blocked_with_minutes", func(t *testing.T) {
		t.Setenv("GH_FAKE_REVIEW_THREADS_FILE", emptyReviewThreadsFile(t))
		setLoopTestPRFixtures(t, "MERGEABLE", "REVIEW_REQUIRED", "SUCCESS", false)
		t.Setenv("HERDR_FAKE_AGENT_STATUS", "blocked")

		stateDir := t.TempDir()
		cfgPath := writeLiveConfig(t, ghBin, herdrBin, filepath.Join(stateDir, "state.json"))
		// Seed blocked state 14 minutes ago to verify persisted minutes reporting.
		blockedPath := loop.BlockedStatePath(stateDir, cfgPath)
		writeFile(t, blockedPath, fmt.Sprintf(`{"w2:tC":%q}`+"\n", time.Now().UTC().Add(-14*time.Minute).Format(time.RFC3339)))

		res := runSingleLoopRound(t, cfgPath, "--dry-run")
		it, ok := findJudgmentReason(res, "acme/widgets", 123, loop.ReasonTabBlocked)
		if !ok || it.Minutes == nil || *it.Minutes < 14 {
			t.Fatalf("tab_blocked = %+v (ok=%v), want minutes >= 14", it, ok)
		}
	})

	// 4. lease_holder_blocked.
	t.Run("lease_holder_blocked", func(t *testing.T) {
		checkout := setupGitRepo(t, false)
		leaseStatus := filepath.Join(t.TempDir(), "lease.json")
		writeFile(t, leaseStatus, fmt.Sprintf(`{"checkout":"local:%s","state":"held","holder":{"handle":"herdr:local/s/w9:p9","name":"pm/other"}}`+"\n", checkout))
		installFakeAgentbus(t, true, leaseStatus)

		setLoopTestPRFixtures(t, "MERGEABLE", "REVIEW_REQUIRED", "SUCCESS", false)
		stateDir := t.TempDir()
		cfgPath := writeLiveConfig(t, ghBin, herdrBin, filepath.Join(stateDir, "state.json"),
			"gate_lease=required",
			"gate_timeout_ms=5",
			"gate_poll_ms=1",
		)

		res := runSingleLoopRound(t, cfgPath)
		it, ok := findJudgmentReason(res, "acme/widgets", 123, loop.ReasonLeaseHolderBlocked)
		if !ok || !strings.Contains(it.Detail, "pm/other") {
			t.Fatalf("lease_holder_blocked = %+v (ok=%v), want pm/other", it, ok)
		}
	})

	// 4b. Blocked lease holder reported in gate, round result, and doctor after threshold and not before.
	t.Run("blocked_lease_holder_threshold_gate_loop_doctor", func(t *testing.T) {
		t.Setenv("HERDR_FAKE_AGENT_STATUS", "blocked")
		checkout := setupGitRepo(t, false)
		leaseStatus := filepath.Join(t.TempDir(), "lease.json")
		writeFile(t, leaseStatus, fmt.Sprintf(`{"checkout":"local:%s","state":"held","holder":{"handle":"herdr:local/s/w2:pC","name":"pm/blocked"}}`+"\n", checkout))
		installFakeAgentbus(t, true, leaseStatus)

		setLoopTestPRFixtures(t, "MERGEABLE", "REVIEW_REQUIRED", "SUCCESS", false)
		stateDir := t.TempDir()
		cfgPath := writeLiveConfig(t, ghBin, herdrBin, filepath.Join(stateDir, "state.json"),
			"gate_lease=required",
			"lease_blocked_holder_after=10m",
			"gate_timeout_ms=5",
			"gate_poll_ms=1",
		)

		// Before threshold (first observation at t=0): gate, loop, and doctor do NOT report blocked holder.
		var gateOut, gateErr bytes.Buffer
		gateCode := Execute(context.Background(), []string{"gate", "--config", cfgPath}, &gateOut, &gateErr, executor.NewBasicExecutor())
		if gateCode != ExitUnsafe {
			t.Fatalf("gate before threshold exit = %d, want %d, stderr=%q", gateCode, ExitUnsafe, gateErr.String())
		}
		gateRes := decodeGate(t, gateOut.Bytes())
		if gateRes.BlockedLeaseHolder != nil {
			t.Fatalf("gate before threshold BlockedLeaseHolder = %+v, want nil", gateRes.BlockedLeaseHolder)
		}

		resBefore := runSingleLoopRound(t, cfgPath, "--dry-run")
		if resBefore.BlockedLeaseHolder != nil {
			t.Fatalf("loop before threshold BlockedLeaseHolder = %+v, want nil", resBefore.BlockedLeaseHolder)
		}
		docBefore := runDoctorJSON(t, cfgPath)
		for _, chk := range docBefore.Checks {
			if chk.Name == "lease-holder" {
				t.Fatalf("doctor before threshold unexpectedly reported lease-holder: %+v", chk)
			}
		}

		// Backdate persisted lease-blocked timestamp beyond the 10m threshold.
		blockedLeasePath := dispatch.LeaseBlockedStatePath(stateDir, cfgPath)
		writeFile(t, blockedLeasePath, fmt.Sprintf(`{"%s\u0000%s":%q}`+"\n",
			"local:"+checkout,
			"herdr:local/s/w2:pC",
			time.Now().UTC().Add(-15*time.Minute).Format(time.RFC3339),
		))

		// After threshold: gate, loop round result, and doctor all report it, and never take over the lease.
		gateOut.Reset()
		gateErr.Reset()
		gateCode = Execute(context.Background(), []string{"gate", "--config", cfgPath}, &gateOut, &gateErr, executor.NewBasicExecutor())
		if gateCode != ExitUnsafe {
			t.Fatalf("gate after threshold exit = %d, want %d, stderr=%q", gateCode, ExitUnsafe, gateErr.String())
		}
		gateRes = decodeGate(t, gateOut.Bytes())
		if gateRes.BlockedLeaseHolder == nil || gateRes.BlockedLeaseHolder.Name != "pm/blocked" || gateRes.BlockedLeaseHolder.Minutes < 15 {
			t.Fatalf("gate after threshold BlockedLeaseHolder = %+v, want pm/blocked >= 15m", gateRes.BlockedLeaseHolder)
		}

		resAfter := runSingleLoopRound(t, cfgPath, "--dry-run")
		if resAfter.BlockedLeaseHolder == nil || resAfter.BlockedLeaseHolder.Name != "pm/blocked" || resAfter.BlockedLeaseHolder.Minutes < 15 {
			t.Fatalf("loop after threshold BlockedLeaseHolder = %+v, want pm/blocked >= 15m", resAfter.BlockedLeaseHolder)
		}

		docAfter := runDoctorJSON(t, cfgPath)
		leaseChk := findDoctorCheck(t, docAfter, "lease-holder")
		if leaseChk.Status != toolcli.StatusWarn || !strings.Contains(leaseChk.Detail, "pm/blocked") || !strings.Contains(leaseChk.Detail, "not taking over") {
			t.Fatalf("doctor after threshold lease-holder = %+v, want warn naming pm/blocked and not taking over", leaseChk)
		}

		// Also confirm doctor reports BlockedLeaseHolder from a live loop heartbeat even outside a repo checkout.
		outsideDir := t.TempDir()
		t.Chdir(outsideDir)
		hbPath := loop.HeartbeatPath(stateDir, cfgPath)
		if err := loop.WriteHeartbeat(hbPath, loop.Heartbeat{
			PID:        1,
			ConfigPath: cfgPath,
			Round:      2,
			State:      "idle",
			StartedAt:  time.Now().UTC().Add(-15 * time.Minute),
			UpdatedAt:  time.Now().UTC(),
			BlockedLeaseHolder: &dispatch.BlockedLeaseHolder{
				Checkout:     "local:" + checkout,
				Handle:       "herdr:local/s/w2:pC",
				Name:         "pm/hb-blocked",
				PaneID:       "w2:pC",
				BlockedSince: time.Now().UTC().Add(-15 * time.Minute),
				BlockedFor:   "15m0s",
				Minutes:      15,
			},
		}); err != nil {
			t.Fatal(err)
		}
		docHB := runDoctorJSON(t, cfgPath)
		leaseHBChk := findDoctorCheck(t, docHB, "lease-holder")
		if leaseHBChk.Status != toolcli.StatusWarn || !strings.Contains(leaseHBChk.Detail, "pm/hb-blocked") {
			t.Fatalf("doctor heartbeat fallback lease-holder = %+v, want warn naming pm/hb-blocked", leaseHBChk)
		}
	})

	// 5. merge_ready.
	t.Run("merge_ready", func(t *testing.T) {
		t.Setenv("GH_FAKE_REVIEW_THREADS_FILE", emptyReviewThreadsFile(t))
		setLoopTestPRFixtures(t, "MERGEABLE", "APPROVED", "SUCCESS", false)

		cfgPath := writeLiveConfig(t, ghBin, herdrBin, filepath.Join(t.TempDir(), "state.json"))
		res := runSingleLoopRound(t, cfgPath, "--dry-run")
		if _, ok := findJudgmentReason(res, "acme/widgets", 123, loop.ReasonMergeReady); !ok {
			t.Fatalf("missing merge_ready: %+v", res.NeedsJudgment)
		}

		// Changes requested must not trigger merge_ready.
		setLoopTestPRFixtures(t, "MERGEABLE", "CHANGES_REQUESTED", "SUCCESS", false)
		resNotReady := runSingleLoopRound(t, cfgPath, "--dry-run")
		if _, ok := findJudgmentReason(resNotReady, "acme/widgets", 123, loop.ReasonMergeReady); ok {
			t.Fatalf("unexpected merge_ready when changes requested: %+v", resNotReady.NeedsJudgment)
		}
	})

	// 6. rereview_due when R5 (bot_rereview) is off, absent when R5 is auto.
	t.Run("rereview_due", func(t *testing.T) {
		t.Setenv("GH_FAKE_REVIEW_THREADS_FILE", emptyReviewThreadsFile(t))
		setLoopTestPRFixtures(t, "MERGEABLE", "REVIEW_REQUIRED", "SUCCESS", false)
		snapPath := filepath.Join(t.TempDir(), "bot-snap.json")
		writeFile(t, snapPath, `{
			"data":{"repository":{"pullRequest":{
				"commits":{"nodes":[{"commit":{"oid":"abc123def456","committedDate":"2026-06-01T10:00:00Z","pushedDate":"2026-06-01T10:05:00Z"}}]},
				"reviews":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[{"author":{"login":"coderabbitai"},"state":"COMMENTED","submittedAt":"2026-06-01T09:50:00Z"}]},
				"reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[{"id":"t1","isResolved":true,"comments":{"nodes":[{"author":{"login":"coderabbitai"}}]}}]},
				"comments":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[]}
			}}}
		}`)
		t.Setenv("GH_FAKE_BOT_REREVIEW_FILE", snapPath)
		commentSentinel := filepath.Join(t.TempDir(), "comment.txt")
		t.Setenv("GH_FAKE_COMMENT_SENTINEL", commentSentinel)

		cfgOff := writeLiveConfig(t, ghBin, herdrBin, filepath.Join(t.TempDir(), "state-off.json"),
			"bot_rereview=off",
			"bot_rereview_login=coderabbitai[bot]",
			"bot_rereview_body=@coderabbitai review",
		)
		resOff := runSingleLoopRound(t, cfgOff)
		if _, ok := findJudgmentReason(resOff, "acme/widgets", 123, loop.ReasonRereviewDue); !ok {
			t.Fatalf("missing rereview_due when R5 is off: %+v", resOff.NeedsJudgment)
		}
		if _, err := os.Stat(commentSentinel); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("rereview_due check posted a comment while bot_rereview=off")
		}

		cfgAuto := writeLiveConfig(t, ghBin, herdrBin, filepath.Join(t.TempDir(), "state-auto.json"),
			"bot_rereview=auto",
			"bot_rereview_login=coderabbitai[bot]",
			"bot_rereview_body=@coderabbitai review",
		)
		resAuto := runSingleLoopRound(t, cfgAuto)
		if _, ok := findJudgmentReason(resAuto, "acme/widgets", 123, loop.ReasonRereviewDue); ok {
			t.Fatalf("rereview_due must not appear when R5 is auto: %+v", resAuto.NeedsJudgment)
		}
	})
}

func TestCLILoopPreRoundGateBlocksDispatchAndExitZeroDispatches(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	ghBin, herdrBin := fixtureBins(t)

	snapPath := filepath.Join(t.TempDir(), "bot-snap.json")
	writeFile(t, snapPath, `{
		"data":{"repository":{"pullRequest":{
			"commits":{"nodes":[{"commit":{"oid":"abc123def456","committedDate":"2026-06-01T10:00:00Z","pushedDate":"2026-06-01T10:05:00Z"}}]},
			"reviews":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[{"author":{"login":"coderabbitai"},"state":"COMMENTED","submittedAt":"2026-06-01T09:50:00Z"}]},
			"reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[{"id":"t1","isResolved":true,"comments":{"nodes":[{"author":{"login":"coderabbitai"}}]}}]},
			"comments":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[]}
		}}}
	}`)
	t.Setenv("GH_FAKE_BOT_REREVIEW_FILE", snapPath)

	t.Run("non-zero gate emits scan+needs_judgment and dispatches nothing", func(t *testing.T) {
		stateDir := t.TempDir()
		statePath := filepath.Join(stateDir, "state.json")
		commentSentinel := filepath.Join(t.TempDir(), "comment.txt")
		t.Setenv("GH_FAKE_COMMENT_SENTINEL", commentSentinel)

		inboxDir := filepath.Join(stateDir, "ci_fix_inbox")
		writeInboxFile(t, inboxDir, "123.json", `{"repo":"acme/widgets","pr":123,"head_sha":"abc123def456","hint":"flake"}`+"\n")

		gateScript := filepath.Join(t.TempDir(), "gate-block.sh")
		writeExec(t, gateScript, "#!/bin/sh\nprintf 'usage quota low (3%%)\\nretry_after=20s\\n'\nexit 1\n")

		cfgPath := writeLiveConfig(t, ghBin, herdrBin, statePath,
			"policy_ci_fix=auto",
			"bot_rereview=auto",
			"bot_rereview_login=coderabbitai[bot]",
			"bot_rereview_body=@coderabbitai review",
			"loop_pre_round_cmd="+gateScript,
			"loop_gate_pause_max=20ms",
		)
		res := runSingleLoopRound(t, cfgPath)
		if !res.Gated || res.GateReason != "usage quota low (3%)" {
			t.Fatalf("res gated = %v reason=%q, want true / usage quota low (3%%)", res.Gated, res.GateReason)
		}
		if res.Scanned != 1 || len(res.Dispatch.Results) != 0 || len(res.CIFixInbox) != 0 || len(res.BotRereview) != 0 {
			t.Fatalf("gated round dispatched unexpected work: %+v", res)
		}
		if _, err := os.Stat(commentSentinel); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("gated round posted bot_rereview comment")
		}
		if _, err := os.Stat(filepath.Join(inboxDir, "123.json")); err != nil {
			t.Fatalf("gated round moved ci_fix_inbox file: %v", err)
		}
	})

	t.Run("missing gate command counts as gated and logs WARN", func(t *testing.T) {
		logDir := t.TempDir()
		t.Setenv("XDG_STATE_HOME", logDir)
		stateDir := t.TempDir()
		cfgPath := writeLiveConfig(t, ghBin, herdrBin, filepath.Join(stateDir, "state.json"),
			"loop_pre_round_cmd="+filepath.Join(t.TempDir(), "missing-gate-bin"),
			"loop_gate_pause=10ms",
		)
		res := runSingleLoopRound(t, cfgPath)
		if !res.Gated || res.GateReason == "" || len(res.Dispatch.Results) != 0 {
			t.Fatalf("missing gate result = %+v, want gated with no dispatches", res)
		}
		logRaw, err := os.ReadFile(filepath.Join(logDir, "prsync", "prsync.jsonl"))
		if err != nil {
			t.Fatalf("read runlog: %v", err)
		}
		if !strings.Contains(string(logRaw), `"level":"WARN"`) || !strings.Contains(string(logRaw), "loop_pre_round_gate_error") {
			t.Fatalf("runlog missing WARN for missing gate cmd:\n%s", string(logRaw))
		}
	})

	t.Run("exit 0 gate dispatches normally", func(t *testing.T) {
		stateDir := t.TempDir()
		gateScript := filepath.Join(t.TempDir(), "gate-ok.sh")
		writeExec(t, gateScript, "#!/bin/sh\necho ok\nexit 0\n")

		cfgPath := writeLiveConfig(t, ghBin, herdrBin, filepath.Join(stateDir, "state.json"),
			"loop_pre_round_cmd="+gateScript,
		)
		res := runSingleLoopRound(t, cfgPath, "--dry-run")
		if res.Gated || res.GateReason != "" {
			t.Fatalf("expected ungated round, got %+v", res)
		}
		if len(res.Dispatch.Results) == 0 {
			t.Fatalf("expected dispatch results when gate exits 0, got %+v", res)
		}
	})
}

func waitForPausedHeartbeat(t *testing.T, hbPath string) (loop.Heartbeat, bool) {
	t.Helper()
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer fsw.Close()

	if err := fsw.Add(filepath.Dir(hbPath)); err != nil {
		t.Fatal(err)
	}
	if hb, ok, err := loop.ReadHeartbeat(hbPath); err == nil && ok && hb.State == loop.StatePaused {
		return hb, true
	}
	timeout := time.NewTimer(4 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case _, ok := <-fsw.Events:
			if !ok {
				return loop.Heartbeat{}, false
			}
			if hb, ok, err := loop.ReadHeartbeat(hbPath); err == nil && ok && hb.State == loop.StatePaused {
				return hb, true
			}
		case _, ok := <-fsw.Errors:
			if !ok {
				return loop.Heartbeat{}, false
			}
		case <-timeout.C:
			return loop.Heartbeat{}, false
		}
	}
}

func TestCLILoopSIGUSR1WakesPausedLoopEarly(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ghBin, herdrBin := fixtureBins(t)
	stateDir := t.TempDir()
	statePath := filepath.Join(stateDir, "state.json")
	counterFile := filepath.Join(t.TempDir(), "count")

	gateScript := filepath.Join(t.TempDir(), "gate.sh")
	writeExec(t, gateScript, fmt.Sprintf(`#!/bin/sh
if [ ! -f %q ]; then
  touch %q
  printf 'budget exhausted\nretry_after=30s\n'
  exit 1
fi
echo ok
exit 0
`, counterFile, counterFile))

	cfgPath := writeLiveConfig(t, ghBin, herdrBin, statePath,
		"loop_pre_round_cmd="+gateScript,
		"loop_gate_pause_max=1m",
	)
	hbPath := loop.HeartbeatPath(stateDir, cfgPath)

	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, ok := waitForPausedHeartbeat(t, hbPath); ok {
			_ = unix.Kill(os.Getpid(), unix.SIGUSR1)
		}
	}()

	start := time.Now()
	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{
		"loop", "--config", cfgPath, "--max-rounds", "2", "--dry-run",
	}, &stdout, &stderr, executor.NewBasicExecutor())
	<-done
	elapsed := time.Since(start)
	if code != ExitOK {
		t.Fatalf("loop exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	if elapsed > 5*time.Second {
		t.Fatalf("SIGUSR1 wake took %s, want early wake from 30s pause", elapsed)
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("rounds = %d, want 2:\n%s", len(lines), stdout.String())
	}
	var r1, r2 loop.RoundResult
	_ = json.Unmarshal([]byte(lines[0]), &r1)
	_ = json.Unmarshal([]byte(lines[1]), &r2)
	if !r1.Gated || r2.Gated || len(r2.Dispatch.Results) == 0 {
		t.Fatalf("rounds = %+v / %+v", r1, r2)
	}
}

func TestCLILoopAgentbusWakeAndDoctorReportsGate(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ghBin, herdrBin := fixtureBins(t)
	stateDir := t.TempDir()
	statePath := filepath.Join(stateDir, "state.json")
	counterFile := filepath.Join(t.TempDir(), "count")
	wakeTrigger := filepath.Join(t.TempDir(), "send-wake")

	gateScript := filepath.Join(t.TempDir(), "gate.sh")
	writeExec(t, gateScript, fmt.Sprintf(`#!/bin/sh
if [ ! -f %q ]; then
  touch %q
  printf 'quota paused\nretry_after=30s\n'
  exit 1
fi
echo ok
exit 0
`, counterFile, counterFile))

	fakeBus := filepath.Join(t.TempDir(), "agentbus")
	writeExec(t, fakeBus, fmt.Sprintf(`#!/bin/sh
while [ ! -f %q ]; do
  sleep 0.01
done
printf '{"ts":"2026-11-27T12:00:01.000Z","event":"send","name":"prsync-wake","msg_id":"m-9"}\n'
sleep 5
`, wakeTrigger))

	cfgPath := writeLiveConfig(t, ghBin, herdrBin, statePath,
		"loop_pre_round_cmd="+gateScript,
		"loop_gate_pause_max=1m",
		"loop_wake_agentbus_name=prsync-wake",
		"agentbus_bin="+fakeBus,
	)
	hbPath := loop.HeartbeatPath(stateDir, cfgPath)

	var doctorDetail string
	doctorDone := make(chan struct{})
	go func() {
		defer close(doctorDone)
		if _, ok := waitForPausedHeartbeat(t, hbPath); ok {
			docOut := runDoctorJSON(t, cfgPath)
			chk := findDoctorCheck(t, docOut, "loop")
			if chk.Status == toolcli.StatusOK {
				doctorDetail = chk.Detail
			}
		}
		_ = os.WriteFile(wakeTrigger, []byte("wake\n"), 0o600)
	}()

	start := time.Now()
	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{
		"loop", "--config", cfgPath, "--max-rounds", "2", "--dry-run",
	}, &stdout, &stderr, executor.NewBasicExecutor())
	<-doctorDone
	elapsed := time.Since(start)
	if code != ExitOK {
		t.Fatalf("loop exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	if elapsed > 5*time.Second {
		t.Fatalf("agentbus wake took %s, want early wake from 30s pause", elapsed)
	}
	if !strings.Contains(doctorDetail, "last_gate=gated") || !strings.Contains(doctorDetail, `pause_reason="quota paused"`) {
		t.Fatalf("doctor detail while paused = %q, want last_gate=gated and pause_reason", doctorDetail)
	}
}

func TestCLIDoctorReportsEffectiveDispatchThreads(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	_, herdrBin := fixtureBins(t)

	for _, tc := range []struct {
		name       string
		configLine string
		wantDetail string
	}{
		{
			name:       "default reports unaddressed",
			configLine: "",
			wantDetail: "dispatch_threads=unaddressed",
		},
		{
			name:       "explicit unaddressed",
			configLine: "dispatch_threads=unaddressed\n",
			wantDetail: "dispatch_threads=unaddressed",
		},
		{
			name:       "explicit unresolved",
			configLine: "dispatch_threads=unresolved\n",
			wantDetail: "dispatch_threads=unresolved",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stateDir := t.TempDir()
			cfgPath := writeScanConfig(t, "herdr_bin="+herdrBin+"\nstate_file="+filepath.Join(stateDir, "state.json")+"\n"+tc.configLine)

			docOut := runDoctorJSON(t, cfgPath)
			chk := findDoctorCheck(t, docOut, "dispatch-threads")
			if chk.Status != toolcli.StatusOK || chk.Detail != tc.wantDetail {
				t.Fatalf("doctor json dispatch-threads = %+v, want ok / %q", chk, tc.wantDetail)
			}

			var stdout, stderr bytes.Buffer
			_ = Execute(context.Background(), []string{"doctor", "--offline", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
			if !strings.Contains(stdout.String(), tc.wantDetail) {
				t.Fatalf("doctor human output missing %q:\n%s", tc.wantDetail, stdout.String())
			}
		})
	}

	t.Run("invalid value reports fail", func(t *testing.T) {
		stateDir := t.TempDir()
		cfgPath := writeScanConfig(t, "herdr_bin="+herdrBin+"\nstate_file="+filepath.Join(stateDir, "state.json")+"\ndispatch_threads=bogus\n")

		var stdout, stderr bytes.Buffer
		code := Execute(context.Background(), []string{"doctor", "--offline", "--json", "--config", cfgPath}, &stdout, &stderr, executor.NewBasicExecutor())
		if code != 2 {
			t.Fatalf("doctor exit = %d, want 2; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
		}
		var out toolcli.DoctorOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("decode doctor json: %v\nstdout=%s", err, stdout.String())
		}
		chk := findDoctorCheck(t, out, "dispatch-threads")
		if chk.Status != toolcli.StatusFail || !strings.Contains(chk.Detail, "dispatch_threads") {
			t.Fatalf("doctor invalid dispatch-threads = %+v, want fail mentioning dispatch_threads", chk)
		}
	})
}

func TestCLILoopDedupeAcrossRoundsNewCommentAndNewHead(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	_, herdrBin := fixtureBins(t)
	stateDir := t.TempDir()
	statePath := filepath.Join(stateDir, "state.json")
	counterFile := filepath.Join(t.TempDir(), "round-counter")
	promptLog := filepath.Join(t.TempDir(), "prompts.log")
	t.Setenv("HERDR_FAKE_PROMPT_LOG", promptLog)

	// Fake gh emits:
	// - round 1: PR #123 at head sha1 with thread T1 / comment C1
	// - round 2: identical state (T1 / C1 / sha1) -> deduped across rounds
	// - round 3: new comment (T1 / C2 / sha1) -> re-sends
	// - round 4: new head (T1 / C2 / sha2) -> re-sends
	fakeGH := filepath.Join(t.TempDir(), "gh-rounds.sh")
	writeExec(t, fakeGH, fmt.Sprintf(`#!/bin/sh
set -eu
COUNTER=%q
cmd=${1-}
sub=${2-}
case "${cmd} ${sub}" in
  "auth status")
    exit 0
    ;;
  "api user")
    printf 'alice\n'
    exit 0
    ;;
  "pr view")
    printf '{"statusCheckRollup":[{"name":"ci","status":"COMPLETED","conclusion":"SUCCESS"}]}\n'
    exit 0
    ;;
  "api graphql")
    case "$*" in
      *requestedReviewer*)
        n=0
        if [ -f "$COUNTER" ]; then n=$(cat "$COUNTER"); fi
        n=$((n + 1))
        printf '%%s\n' "$n" > "$COUNTER"
        head="sha1"
        updated="2026-01-01T10:00:00Z"
        if [ "$n" -eq 3 ]; then updated="2026-01-01T10:01:00Z"; fi
        if [ "$n" -ge 4 ]; then head="sha2"; updated="2026-01-01T10:02:00Z"; fi
        printf '{"data":{"search":{"issueCount":1,"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[{"number":123,"title":"[PROJ-123] Fix widget","url":"https://github.com/acme/widgets/pull/123","state":"OPEN","baseRefName":"main","headRefName":"fix-widget","headRefOid":"%%s","createdAt":"2026-01-01T09:00:00Z","updatedAt":"%%s","mergeable":"MERGEABLE","mergeStateStatus":"CLEAN","isDraft":false,"reviewDecision":"REVIEW_REQUIRED","reviewRequests":{"pageInfo":{"hasNextPage":false},"nodes":[]}}]}}}\n' "$head" "$updated"
        exit 0
        ;;
      *)
        n=1
        if [ -f "$COUNTER" ]; then n=$(cat "$COUNTER"); fi
        cid="PRRC_1"
        if [ "$n" -ge 3 ]; then cid="PRRC_2"; fi
        printf '{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[{"id":"PRRT_1","isResolved":false,"comments":{"nodes":[{"id":"%%s","author":{"login":"reviewer"},"path":"a.go","line":1,"url":"https://github.com/acme/widgets/pull/123#r1","body":"please fix"}]}}]}}}}}\n' "$cid"
        exit 0
        ;;
    esac
    ;;
  *)
    printf 'unexpected gh: %%s\n' "$*" >&2
    exit 1
    ;;
esac
`, counterFile))

	cfgPath := writeLiveConfig(t, fakeGH, herdrBin, statePath,
		"dedupe_ttl=0s",
		"review_threads_ttl=0s",
		"status_checks_ttl=0s",
		"loop_quiet_pause=0s",
	)

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{
		"loop", "--config", cfgPath, "--max-rounds", "4",
	}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("loop exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("round lines = %d, want 4:\n%s", len(lines), stdout.String())
	}
	wantActions := []string{
		dispatch.ActionDispatched,
		dispatch.ActionSkippedDeduped,
		dispatch.ActionDispatched,
		dispatch.ActionDispatched,
	}
	for i, want := range wantActions {
		var r loop.RoundResult
		if err := json.Unmarshal([]byte(lines[i]), &r); err != nil {
			t.Fatalf("decode round %d: %v", i+1, err)
		}
		if len(r.Dispatch.Results) != 1 || r.Dispatch.Results[0].Action != want {
			t.Fatalf("round %d results = %+v, want action %q", i+1, r.Dispatch.Results, want)
		}
	}
}

func TestCLILoopQuietPauseAndDoctorReportsReason(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ghBin, herdrBin := fixtureBins(t)
	stateDir := t.TempDir()
	statePath := filepath.Join(stateDir, "state.json")
	t.Setenv("GH_FAKE_REVIEW_THREADS_FILE", emptyReviewThreadsFile(t))

	cfgPath := writeLiveConfig(t, ghBin, herdrBin, statePath,
		"loop_quiet_pause=30s",
	)
	hbPath := loop.HeartbeatPath(stateDir, cfgPath)

	var doctorDetail string
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, ok := waitForPausedHeartbeat(t, hbPath); ok {
			docOut := runDoctorJSON(t, cfgPath)
			chk := findDoctorCheck(t, docOut, "loop")
			if chk.Status == toolcli.StatusOK {
				doctorDetail = chk.Detail
			}
		}
		_ = unix.Kill(os.Getpid(), unix.SIGUSR1)
	}()

	start := time.Now()
	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{
		"loop", "--config", cfgPath, "--max-rounds", "2",
	}, &stdout, &stderr, executor.NewBasicExecutor())
	<-done
	if code != ExitOK {
		t.Fatalf("loop exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("quiet pause SIGUSR1 wake took %s, want early wake", elapsed)
	}
	for _, want := range []string{"paused", "pause=quiet", `pause_reason="quiet (no dispatches)"`, "paused_until="} {
		if !strings.Contains(doctorDetail, want) {
			t.Fatalf("doctor detail = %q, missing %q", doctorDetail, want)
		}
	}
}

func TestCLILoopRateLimitPauseAndDoctorReportsReason(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	_, herdrBin := fixtureBins(t)
	stateDir := t.TempDir()
	statePath := filepath.Join(stateDir, "state.json")
	flagFile := filepath.Join(t.TempDir(), "hit-once")

	resetEpoch := time.Now().UTC().Add(20 * time.Minute).Unix()
	fakeGH := filepath.Join(t.TempDir(), "gh-ratelimit.sh")
	writeExec(t, fakeGH, fmt.Sprintf(`#!/bin/sh
set -eu
FLAG=%q
if [ ! -f "$FLAG" ]; then
  touch "$FLAG"
  printf 'HTTP 403 API rate limit exceeded\nX-RateLimit-Reset: %d\n' >&2
  exit 1
fi
case "${1-} ${2-}" in
  "auth status") exit 0 ;;
  "api user") printf 'alice\n'; exit 0 ;;
  "api graphql")
    printf '{"data":{"search":{"issueCount":0,"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[]}}}\n'
    exit 0
    ;;
  *) exit 0 ;;
esac
`, flagFile, resetEpoch))

	cfgPath := writeLiveConfig(t, fakeGH, herdrBin, statePath,
		"loop_ratelimit_pause=5m",
		"loop_quiet_pause=0s",
	)
	hbPath := loop.HeartbeatPath(stateDir, cfgPath)

	var (
		pauseHB      loop.Heartbeat
		doctorDetail string
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if hb, ok := waitForPausedHeartbeat(t, hbPath); ok {
			pauseHB = hb
			docOut := runDoctorJSON(t, cfgPath)
			chk := findDoctorCheck(t, docOut, "loop")
			if chk.Status == toolcli.StatusOK {
				doctorDetail = chk.Detail
			}
		}
		_ = unix.Kill(os.Getpid(), unix.SIGUSR1)
	}()

	start := time.Now()
	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{
		"loop", "--config", cfgPath, "--max-rounds", "2",
	}, &stdout, &stderr, executor.NewBasicExecutor())
	<-done
	if code != ExitOK {
		t.Fatalf("loop exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("rate-limit pause SIGUSR1 wake took %s, want early wake", elapsed)
	}
	wantReset := time.Unix(resetEpoch, 0).UTC()
	if pauseHB.PauseKind != loop.PauseKindRateLimit || !pauseHB.PausedUntil.Equal(wantReset) {
		t.Fatalf("rate-limit heartbeat = %+v, want kind=%q paused_until=%s", pauseHB, loop.PauseKindRateLimit, wantReset.Format(time.RFC3339))
	}
	for _, want := range []string{"paused", "pause=ratelimit", "github rate limit", "paused_until=" + wantReset.Format(time.RFC3339)} {
		if !strings.Contains(doctorDetail, want) {
			t.Fatalf("doctor detail = %q, missing %q", doctorDetail, want)
		}
	}
}

func TestCLILoopDispatchCatchupWhenDispatchesAndDedupes(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ghBin, herdrBin := fixtureBins(t)
	t.Setenv("GH_FAKE_REVIEW_THREADS_FILE", emptyReviewThreadsFile(t))

	dir := t.TempDir()
	searchPath := filepath.Join(dir, "search.json")
	prViewPath := filepath.Join(dir, "pr-view.json")
	writeFile(t, searchPath, `{
  "data": {
    "search": {
      "nodes": [
        {
          "number": 123,
          "title": "[PROJ-123] Fix the widget",
          "url": "https://github.com/acme/widgets/pull/123",
          "state": "OPEN",
          "baseRefName": "main",
          "headRefName": "fix-widget",
          "headRefOid": "abc123def456",
          "updatedAt": "2026-01-01T10:00:00Z",
          "mergeable": "MERGEABLE",
          "mergeStateStatus": "BEHIND",
          "isDraft": false,
          "reviewDecision": "APPROVED",
          "reviewRequests": {"nodes": []}
        }
      ]
    }
  }
}`)
	writeFile(t, prViewPath, `{
  "number": 123,
  "title": "[PROJ-123] Fix the widget",
  "url": "https://github.com/acme/widgets/pull/123",
  "state": "OPEN",
  "baseRefName": "main",
  "headRefName": "fix-widget",
  "headRefOid": "abc123def456",
  "mergeable": "MERGEABLE",
  "mergeStateStatus": "BEHIND",
  "isDraft": false,
  "reviewDecision": "APPROVED",
  "reviewRequests": [],
  "latestReviews": [],
  "statusCheckRollup": [{"name": "ci", "status": "COMPLETED", "conclusion": "SUCCESS"}]
}`)
	t.Setenv("GH_FAKE_OPEN_PR_SEARCH_FILE", searchPath)
	t.Setenv("GH_FAKE_PR_VIEW_FILE", prViewPath)

	stateDir := t.TempDir()
	statePath := filepath.Join(stateDir, "state.json")
	cfgPath := writeLiveConfig(t, ghBin, herdrBin, statePath,
		"dispatch_catchup=merge",
		"dispatch_catchup_when=approved",
	)

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{
		"loop", "--config", cfgPath, "--max-rounds", "2", "--pause", "0s",
	}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("loop exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("round lines = %d, want 2:\n%s", len(lines), stdout.String())
	}
	var r1, r2 loop.RoundResult
	if err := json.Unmarshal([]byte(lines[0]), &r1); err != nil {
		t.Fatalf("decode round 1: %v", err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &r2); err != nil {
		t.Fatalf("decode round 2: %v", err)
	}
	if len(r1.Dispatch.Results) != 1 || r1.Dispatch.Results[0].Action != dispatch.ActionDispatched || r1.Dispatch.Results[0].Kind != dispatch.KindMerge {
		t.Fatalf("round 1 dispatch = %+v, want dispatched merge", r1.Dispatch.Results)
	}
	if len(r2.Dispatch.Results) != 1 || r2.Dispatch.Results[0].Action != dispatch.ActionSkippedDeduped || r2.Dispatch.Results[0].Kind != dispatch.KindMerge {
		t.Fatalf("round 2 dispatch = %+v, want skipped_deduped merge", r2.Dispatch.Results)
	}

	lgr := &ledger.Store{Path: filepath.Join(stateDir, "ledger.jsonl")}
	entries, err := lgr.Load()
	if err != nil {
		t.Fatalf("load ledger: %v", err)
	}
	if len(entries) != 1 || entries[0].Kind != dispatch.KindMerge || entries[0].HeadSHA != "abc123def456" {
		t.Fatalf("ledger entries = %+v, want 1 merge entry", entries)
	}
}

func TestCLILoopRoundHookAndRoundLog(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ghBin, herdrBin := fixtureBins(t)
	stateDir := t.TempDir()
	statePath := filepath.Join(stateDir, "state.json")
	hookOut := filepath.Join(t.TempDir(), "hook.jsonl")
	roundLog := filepath.Join(t.TempDir(), "rounds.log")
	hookScript := filepath.Join(t.TempDir(), "round-hook.sh")
	writeExec(t, hookScript, fmt.Sprintf("#!/bin/sh\ncat >> %q\n", hookOut))

	cfgPath := writeLiveConfig(t, ghBin, herdrBin, statePath,
		"loop_quiet_pause=2m",
		"loop_round_hook="+hookScript,
		"loop_round_log="+roundLog,
		`loop_round_format="round={{.Round}} scanned={{.Scanned}} disp={{.DispatchCount}} skips={{.SkipCount}} errors={{len .Errors}} next_pause={{.NextPause}}"`,
	)

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{
		"loop", "--config", cfgPath, "--max-rounds", "2", "--dry-run",
	}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("loop exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}

	hookRaw, err := os.ReadFile(hookOut)
	if err != nil {
		t.Fatal(err)
	}
	hookLines := strings.Split(strings.TrimSpace(string(hookRaw)), "\n")
	if len(hookLines) != 2 {
		t.Fatalf("hook lines = %d, want 2:\n%s", len(hookLines), string(hookRaw))
	}
	var r1, r2 loop.RoundResult
	if err := json.Unmarshal([]byte(hookLines[0]), &r1); err != nil {
		t.Fatalf("decode hook round 1: %v", err)
	}
	if err := json.Unmarshal([]byte(hookLines[1]), &r2); err != nil {
		t.Fatalf("decode hook round 2: %v", err)
	}
	if r1.Round != 1 || r1.DispatchCount() == 0 || r1.NextPause != "0s" {
		t.Fatalf("hook round 1 = %+v", r1)
	}
	if r2.Round != 2 || r2.NextPause != "0s" {
		t.Fatalf("hook round 2 = %+v", r2)
	}

	logRaw, err := os.ReadFile(roundLog)
	if err != nil {
		t.Fatal(err)
	}
	logLines := strings.Split(strings.TrimSpace(string(logRaw)), "\n")
	if len(logLines) != 2 {
		t.Fatalf("round log lines = %d, want 2:\n%s", len(logLines), string(logRaw))
	}
	if !strings.HasPrefix(logLines[0], "round=1 ") || !strings.HasPrefix(logLines[1], "round=2 ") {
		t.Fatalf("round log lines = %q", logLines)
	}
}

func TestCLILoopMergeStateUnknownRefetch(t *testing.T) {
	runCase := func(t *testing.T, searchMergeable, searchState, viewMergeable, viewState string) (loop.RoundResult, int) {
		t.Helper()
		t.Setenv("HOME", t.TempDir())
		ghBin, herdrBin := fixtureBins(t)
		t.Setenv("GH_FAKE_REVIEW_THREADS_FILE", emptyReviewThreadsFile(t))

		dir := t.TempDir()
		searchPath := filepath.Join(dir, "search.json")
		viewPath := filepath.Join(dir, "open-pr-view.json")
		viewLog := filepath.Join(dir, "view.log")
		writeFile(t, searchPath, fmt.Sprintf(`{
  "data": {
    "search": {
      "nodes": [
        {
          "number": 123,
          "title": "[PROJ-123] Fix the widget",
          "url": "https://github.com/acme/widgets/pull/123",
          "state": "OPEN",
          "baseRefName": "main",
          "headRefName": "fix-widget",
          "headRefOid": "abc123def456",
          "updatedAt": "2026-01-01T10:00:00Z",
          "mergeable": %q,
          "mergeStateStatus": %q,
          "isDraft": false,
          "reviewDecision": "APPROVED",
          "reviewRequests": {"nodes": []}
        }
      ]
    }
  }
}`, searchMergeable, searchState))
		writeFile(t, viewPath, fmt.Sprintf(`{
  "data": {
    "repository": {
      "pullRequest": {
        "number": 123,
        "title": "[PROJ-123] Fix the widget",
        "url": "https://github.com/acme/widgets/pull/123",
        "state": "OPEN",
        "baseRefName": "main",
        "headRefName": "fix-widget",
        "headRefOid": "abc123def456",
        "updatedAt": "2026-01-01T10:00:00Z",
        "mergeable": %q,
        "mergeStateStatus": %q,
        "isDraft": false,
        "reviewDecision": "APPROVED",
        "reviewRequests": {"nodes": []},
        "latestReviews": {"nodes": []},
        "statusCheckRollup": {"contexts": {"nodes": [
          {"name": "ci", "status": "COMPLETED", "conclusion": "SUCCESS"}
        ]}}
      }
    }
  }
}`, viewMergeable, viewState))
		t.Setenv("GH_FAKE_OPEN_PR_SEARCH_FILE", searchPath)
		t.Setenv("GH_FAKE_OPEN_PR_VIEW_FILE", viewPath)
		t.Setenv("GH_FAKE_VIEW_LOG", viewLog)

		stateDir := t.TempDir()
		statePath := filepath.Join(stateDir, "state.json")
		cfgPath := writeLiveConfig(t, ghBin, herdrBin, statePath,
			"dispatch_catchup=merge",
			"dispatch_catchup_when=approved",
			"merge_state_retry_delay=0s",
		)

		var stdout, stderr bytes.Buffer
		code := Execute(context.Background(), []string{
			"loop", "--config", cfgPath, "--max-rounds", "1", "--pause", "0s",
		}, &stdout, &stderr, executor.NewBasicExecutor())
		if code != ExitOK {
			t.Fatalf("loop exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
		}
		var res loop.RoundResult
		if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &res); err != nil {
			t.Fatalf("decode round result: %v\nstdout=%s", err, stdout.String())
		}
		viewCalls := 0
		if raw, err := os.ReadFile(viewLog); err == nil {
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				if strings.Contains(line, "pullRequest(number:$num)") {
					viewCalls++
				}
			}
		}
		return res, viewCalls
	}

	t.Run("search UNKNOWN and view BEHIND dispatches catch-up", func(t *testing.T) {
		res, viewCalls := runCase(t, "UNKNOWN", "UNKNOWN", "MERGEABLE", "BEHIND")
		if viewCalls != 1 {
			t.Fatalf("single-PR view calls = %d, want 1", viewCalls)
		}
		if len(res.Dispatch.Results) != 1 || res.Dispatch.Results[0].Action != dispatch.ActionDispatched || res.Dispatch.Results[0].Kind != dispatch.KindMerge {
			t.Fatalf("dispatch = %+v, want dispatched merge catch-up", res.Dispatch.Results)
		}
		if _, ok := findJudgmentReason(res, "acme/widgets", 123, loop.ReasonMergeStateUnknown); ok {
			t.Fatalf("unexpected merge_state_unknown in %+v", res.NeedsJudgment)
		}
	})

	t.Run("UNKNOWN in both emits merge_state_unknown with no catch-up", func(t *testing.T) {
		res, viewCalls := runCase(t, "UNKNOWN", "UNKNOWN", "UNKNOWN", "UNKNOWN")
		if viewCalls != 2 {
			t.Fatalf("single-PR view calls = %d, want 2 (initial + retry)", viewCalls)
		}
		if len(res.Dispatch.Results) != 1 || res.Dispatch.Results[0].Action != dispatch.ActionSkippedAddressed {
			t.Fatalf("dispatch = %+v, want no catch-up (skipped_addressed)", res.Dispatch.Results)
		}
		if _, ok := findJudgmentReason(res, "acme/widgets", 123, loop.ReasonMergeStateUnknown); !ok {
			t.Fatalf("missing merge_state_unknown in %+v", res.NeedsJudgment)
		}
		if _, ok := findJudgmentReason(res, "acme/widgets", 123, loop.ReasonMergeReady); ok {
			t.Fatalf("unexpected merge_ready while merge state is UNKNOWN: %+v", res.NeedsJudgment)
		}
	})

	t.Run("known search values cause no extra single-PR view query", func(t *testing.T) {
		res, viewCalls := runCase(t, "MERGEABLE", "CLEAN", "MERGEABLE", "CLEAN")
		if viewCalls != 0 {
			t.Fatalf("single-PR view calls = %d, want 0", viewCalls)
		}
		if _, ok := findJudgmentReason(res, "acme/widgets", 123, loop.ReasonMergeStateUnknown); ok {
			t.Fatalf("unexpected merge_state_unknown in %+v", res.NeedsJudgment)
		}
	})
}

func TestCLILoopHoldFileReloadsBetweenRoundsAndReportsSource(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	ghBin, herdrBin := fixtureBins(t)
	stateDir := t.TempDir()
	statePath := filepath.Join(stateDir, "state.json")
	holdPath := filepath.Join(stateDir, "holds.tsv")

	writeFile(t, holdPath, strings.Join([]string{
		"# held while owner handles manually",
		"bad-hold-line\tsome reason",
		"acme/widgets#123\tmanual fix\talice\t2026-12-01",
	}, "\n")+"\n")

	inboxDir := filepath.Join(stateDir, "ci_fix_inbox")
	if err := os.MkdirAll(inboxDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(inboxDir, "req.json"), `{"repo":"acme/widgets","pr":123,"head_sha":"abc123def456","hint":"flake"}`)

	cfgPath := writeLiveConfig(t, ghBin, herdrBin, statePath,
		"dispatch_hold_file="+holdPath,
		"policy_ci_fix=auto",
		"ci_fix_inbox="+inboxDir,
		"loop_quiet_pause=0s",
	)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("config.Load() error = %v", err)
	}
	cfg.DryRun = false

	var logBuf bytes.Buffer
	ctx := runlog.WithLogger(context.Background(), slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	var statusBuf bytes.Buffer
	ctx = dispatch.WithStatusWriter(ctx, &statusBuf)

	var rounds []loop.RoundResult
	var stdout, stderr bytes.Buffer
	err = loop.Run(ctx, cfg, cliLoopRunner(executor.NewBasicExecutor()), loop.Options{
		MaxRounds: 2,
		Pause:     0,
		Stdout:    &stdout,
		Stderr:    &stderr,
		OnRound: func(r loop.RoundResult) {
			rounds = append(rounds, r)
			if r.Round == 1 {
				// Edit hold file between rounds: lift the hold for round 2.
				writeFile(t, holdPath, "# cleared\n")
			}
		},
	})
	if err != nil {
		t.Fatalf("loop.Run() error = %v, stderr=%q", err, stderr.String())
	}
	if len(rounds) != 2 {
		t.Fatalf("rounds = %d, want 2", len(rounds))
	}

	// Round 1: held by file across threads and CI-fix inbox, malformed line logged at WARN.
	r1 := rounds[0]
	if len(r1.Dispatch.Results) != 1 || r1.Dispatch.Results[0].Action != dispatch.ActionSkippedHeld {
		t.Fatalf("round 1 dispatch = %+v, want skipped_held", r1.Dispatch.Results)
	}
	if len(r1.CIFixInbox) != 1 || r1.CIFixInbox[0].Action != dispatch.ActionSkippedHeld {
		t.Fatalf("round 1 ci_fix_inbox = %+v, want skipped_held", r1.CIFixInbox)
	}
	if len(r1.HeldPRs) != 1 || r1.HeldPRs[0].PR != "acme/widgets#123" || r1.HeldPRs[0].Source != dispatch.HoldSourceFile || r1.HeldPRs[0].File != holdPath {
		t.Fatalf("round 1 held_prs = %+v, want acme/widgets#123 from file", r1.HeldPRs)
	}
	if r1.Skips[dispatch.ActionSkippedHeld] != 2 {
		t.Fatalf("round 1 skips = %+v, want skipped_held=2", r1.Skips)
	}
	if !strings.Contains(logBuf.String(), `"level":"WARN"`) || !strings.Contains(logBuf.String(), "bad-hold-line") {
		t.Fatalf("warning log = %q, want WARN naming bad-hold-line", logBuf.String())
	}

	// Round 2: hold file edit took effect; PR is no longer held and gets dispatched.
	r2 := rounds[1]
	if len(r2.HeldPRs) != 0 {
		t.Fatalf("round 2 held_prs = %+v, want empty", r2.HeldPRs)
	}
	if len(r2.Dispatch.Results) != 1 || r2.Dispatch.Results[0].Action != dispatch.ActionDispatched {
		t.Fatalf("round 2 dispatch = %+v, want dispatched", r2.Dispatch.Results)
	}
}

func TestCLILoopHoldLabelsAndMissingHoldFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	ghBin, herdrBin := fixtureBins(t)

	t.Run("guard_hold_labels and dispatch_hold_file both skip and report sources in round JSON", func(t *testing.T) {
		searchPath := filepath.Join(t.TempDir(), "search.json")
		writeFile(t, searchPath, `{
  "data": {
    "search": {
      "issueCount": 2,
      "pageInfo": {"hasNextPage": false, "endCursor": null},
      "nodes": [
        {
          "number": 123,
          "title": "[PROJ-123] Fix the widget",
          "url": "https://github.com/acme/widgets/pull/123",
          "state": "OPEN",
          "baseRefName": "main",
          "headRefName": "fix-widget",
          "headRefOid": "abc123def456",
          "updatedAt": "2026-01-01T10:00:00Z",
          "mergeable": "MERGEABLE",
          "mergeStateStatus": "CLEAN",
          "isDraft": false,
          "reviewDecision": "CHANGES_REQUESTED",
          "reviewRequests": {"nodes": []},
          "labels": {"nodes": [{"name": "do-not-merge"}]}
        },
        {
          "number": 124,
          "title": "[PROJ-124] Second PR held by file",
          "url": "https://github.com/acme/widgets/pull/124",
          "state": "OPEN",
          "baseRefName": "main",
          "headRefName": "fix-widget-2",
          "headRefOid": "def456abc123",
          "updatedAt": "2026-01-01T10:00:00Z",
          "mergeable": "MERGEABLE",
          "mergeStateStatus": "CLEAN",
          "isDraft": false,
          "reviewDecision": "CHANGES_REQUESTED",
          "reviewRequests": {"nodes": []},
          "labels": {"nodes": []}
        }
      ]
    }
  }
}`)
		t.Setenv("GH_FAKE_OPEN_PR_SEARCH_FILE", searchPath)

		stateDir := t.TempDir()
		holdPath := filepath.Join(stateDir, "holds.tsv")
		writeFile(t, holdPath, "acme/widgets#124\treason\tperson\t2026-12-01\n")
		cfgPath := writeLiveConfig(t, ghBin, herdrBin, filepath.Join(stateDir, "state.json"),
			"dispatch_hold_file="+holdPath,
			"guard_hold_labels=hold,do-not-merge",
		)

		var stdout, stderr bytes.Buffer
		code := Execute(context.Background(), []string{
			"loop", "--config", cfgPath, "--max-rounds", "1", "--pause", "0s",
		}, &stdout, &stderr, executor.NewBasicExecutor())
		if code != ExitOK {
			t.Fatalf("loop exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
		}
		var raw map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &raw); err != nil {
			t.Fatalf("decode raw round JSON: %v\nstdout=%s", err, stdout.String())
		}
		if _, ok := raw["held_prs"]; !ok {
			t.Fatalf("round JSON missing held_prs key: %s", stdout.String())
		}
		var res loop.RoundResult
		if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &res); err != nil {
			t.Fatalf("decode RoundResult: %v", err)
		}
		if len(res.Dispatch.Results) != 2 {
			t.Fatalf("dispatch results = %+v, want 2", res.Dispatch.Results)
		}
		for _, item := range res.Dispatch.Results {
			if item.Action != dispatch.ActionSkippedHeld {
				t.Errorf("PR #%d action = %q, want skipped_held", item.Number, item.Action)
			}
		}
		if len(res.HeldPRs) != 2 {
			t.Fatalf("held_prs = %+v, want 2", res.HeldPRs)
		}
		if res.HeldPRs[0].PR != "acme/widgets#123" || res.HeldPRs[0].Source != dispatch.HoldSourceLabel || res.HeldPRs[0].Label != "do-not-merge" {
			t.Errorf("held_prs[0] = %+v, want label hold on #123", res.HeldPRs[0])
		}
		if res.HeldPRs[1].PR != "acme/widgets#124" || res.HeldPRs[1].Source != dispatch.HoldSourceFile || res.HeldPRs[1].File != holdPath {
			t.Errorf("held_prs[1] = %+v, want file hold on #124", res.HeldPRs[1])
		}
	})

	t.Run("missing hold file holds nothing", func(t *testing.T) {
		stateDir := t.TempDir()
		missingHold := filepath.Join(stateDir, "missing-holds.tsv")
		cfgPath := writeLiveConfig(t, ghBin, herdrBin, filepath.Join(stateDir, "state.json"),
			"dispatch_hold_file="+missingHold,
		)
		var stdout, stderr bytes.Buffer
		code := Execute(context.Background(), []string{
			"loop", "--config", cfgPath, "--max-rounds", "1", "--pause", "0s",
		}, &stdout, &stderr, executor.NewBasicExecutor())
		if code != ExitOK {
			t.Fatalf("loop exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
		}
		var res loop.RoundResult
		if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &res); err != nil {
			t.Fatalf("decode RoundResult: %v", err)
		}
		if len(res.HeldPRs) != 0 {
			t.Fatalf("held_prs = %+v, want empty", res.HeldPRs)
		}
		if len(res.Dispatch.Results) != 1 || res.Dispatch.Results[0].Action != dispatch.ActionDispatched {
			t.Fatalf("dispatch = %+v, want dispatched", res.Dispatch.Results)
		}
	})
}

func TestCLILoopMainReviews(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	ghBin, herdrBin := fixtureBins(t)

	emptyThreads := filepath.Join(t.TempDir(), "empty-threads.json")
	writeFile(t, emptyThreads, `{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[]}}}}}`)
	t.Setenv("GH_FAKE_REVIEW_THREADS_FILE", emptyThreads)

	runOneRound := func(t *testing.T, stateDir, timelineJSON string, extraCfg ...string) loop.RoundResult {
		t.Helper()
		tlPath := filepath.Join(t.TempDir(), "main-review.json")
		writeFile(t, tlPath, timelineJSON)
		t.Setenv("GH_FAKE_MAIN_REVIEW_FILE", tlPath)

		lines := append([]string{"dispatch_main_reviews=on", "loop_quiet_pause=0s"}, extraCfg...)
		cfgPath := writeLiveConfig(t, ghBin, herdrBin, filepath.Join(stateDir, "state.json"), lines...)
		var stdout, stderr bytes.Buffer
		code := Execute(context.Background(), []string{
			"loop", "--config", cfgPath, "--max-rounds", "1", "--pause", "0s",
		}, &stdout, &stderr, executor.NewBasicExecutor())
		if code != ExitOK {
			t.Fatalf("loop exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
		}
		var res loop.RoundResult
		if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &res); err != nil {
			t.Fatalf("decode RoundResult: %v\nstdout=%s", err, stdout.String())
		}
		return res
	}

	t.Run("COMMENTED review with body dispatches once and dedupes on round 2", func(t *testing.T) {
		stateDir := t.TempDir()
		tl := `{
			"data":{"repository":{"pullRequest":{
				"reviews":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[
					{"id":"PRR_1","author":{"__typename":"User","login":"bob"},"state":"COMMENTED","body":"Please add a nil check.","url":"https://github.com/acme/widgets/pull/123#pullrequestreview-1","submittedAt":"2026-06-01T10:00:00Z"}
				]},
				"comments":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[]}
			}}}
		}`
		r1 := runOneRound(t, stateDir, tl)
		if len(r1.Dispatch.Results) != 1 {
			t.Fatalf("round 1 results = %+v, want 1", r1.Dispatch.Results)
		}
		it := r1.Dispatch.Results[0]
		if it.Kind != dispatch.KindMainReview || it.Action != dispatch.ActionDispatched || it.ReviewID != "PRR_1" {
			t.Fatalf("round 1 item = %+v, want dispatched main_review PRR_1", it)
		}
		if r1.Dispatches[dispatch.KindMainReview][dispatch.ActionDispatched] != 1 {
			t.Errorf("round 1 dispatches = %+v, want main_review.dispatched=1", r1.Dispatches)
		}
		if !strings.Contains(it.RenderedPrompt, "https://github.com/acme/widgets/pull/123#pullrequestreview-1") ||
			!strings.Contains(it.RenderedPrompt, "bob") ||
			strings.Contains(it.RenderedPrompt, "--add-reviewer") {
			t.Errorf("unexpected rendered prompt:\n%s", it.RenderedPrompt)
		}

		// Second round within dedupe_ttl: skipped_deduped.
		r2 := runOneRound(t, stateDir, tl)
		if len(r2.Dispatch.Results) != 1 || r2.Dispatch.Results[0].Kind != dispatch.KindMainReview || r2.Dispatch.Results[0].Action != dispatch.ActionSkippedDeduped {
			t.Fatalf("round 2 results = %+v, want skipped_deduped main_review", r2.Dispatch.Results)
		}
		if r2.Skips[dispatch.ActionSkippedDeduped] != 1 {
			t.Errorf("round 2 skips = %+v, want skipped_deduped=1", r2.Skips)
		}
	})

	t.Run("later PR author comment marks addressed unless matching ignore pattern", func(t *testing.T) {
		// Ignored author comment (/retest) does NOT mark addressed -> dispatches.
		tlIgnored := `{
			"data":{"repository":{"pullRequest":{
				"reviews":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[
					{"id":"PRR_1","author":{"__typename":"User","login":"bob"},"state":"COMMENTED","body":"Fix this","url":"https://github.com/acme/widgets/pull/123#pullrequestreview-1","submittedAt":"2026-06-01T10:00:00Z"}
				]},
				"comments":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[
					{"id":"IC_1","author":{"__typename":"User","login":"alice"},"body":"/retest","url":"https://github.com/acme/widgets/pull/123#issuecomment-1","createdAt":"2026-06-01T10:05:00Z"}
				]}
			}}}
		}`
		rIgnored := runOneRound(t, t.TempDir(), tlIgnored, "main_review_ignore_patterns=^/retest$")
		if len(rIgnored.Dispatch.Results) != 1 || rIgnored.Dispatch.Results[0].Kind != dispatch.KindMainReview || rIgnored.Dispatch.Results[0].Action != dispatch.ActionDispatched {
			t.Fatalf("ignored author comment result = %+v, want dispatched main_review", rIgnored.Dispatch.Results)
		}

		// Non-ignored author comment marks addressed -> skipped_addressed.
		tlAnswered := `{
			"data":{"repository":{"pullRequest":{
				"reviews":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[
					{"id":"PRR_1","author":{"__typename":"User","login":"bob"},"state":"COMMENTED","body":"Fix this","url":"https://github.com/acme/widgets/pull/123#pullrequestreview-1","submittedAt":"2026-06-01T10:00:00Z"}
				]},
				"comments":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[
					{"id":"IC_2","author":{"__typename":"User","login":"alice"},"body":"Done in latest commit.","url":"https://github.com/acme/widgets/pull/123#issuecomment-2","createdAt":"2026-06-01T10:10:00Z"}
				]}
			}}}
		}`
		rAnswered := runOneRound(t, t.TempDir(), tlAnswered, "main_review_ignore_patterns=^/retest$")
		if len(rAnswered.Dispatch.Results) != 1 || rAnswered.Dispatch.Results[0].Kind != dispatch.KindMainReview || rAnswered.Dispatch.Results[0].Action != dispatch.ActionSkippedAddressed {
			t.Fatalf("answered result = %+v, want skipped_addressed main_review", rAnswered.Dispatch.Results)
		}
		if rAnswered.Skips[dispatch.ActionSkippedAddressed] != 1 {
			t.Errorf("skips = %+v, want skipped_addressed=1", rAnswered.Skips)
		}
	})

	t.Run("later APPROVED review by same reviewer marks addressed", func(t *testing.T) {
		tl := `{
			"data":{"repository":{"pullRequest":{
				"reviews":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[
					{"id":"PRR_1","author":{"__typename":"User","login":"bob"},"state":"CHANGES_REQUESTED","body":"Needs tests","url":"https://github.com/acme/widgets/pull/123#pullrequestreview-1","submittedAt":"2026-06-01T10:00:00Z"},
					{"id":"PRR_2","author":{"__typename":"User","login":"bob"},"state":"APPROVED","body":"","url":"https://github.com/acme/widgets/pull/123#pullrequestreview-2","submittedAt":"2026-06-01T11:00:00Z"}
				]},
				"comments":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[]}
			}}}
		}`
		res := runOneRound(t, t.TempDir(), tl)
		if len(res.Dispatch.Results) != 1 || res.Dispatch.Results[0].Kind != dispatch.KindMainReview || res.Dispatch.Results[0].Action != dispatch.ActionSkippedAddressed {
			t.Fatalf("approved result = %+v, want skipped_addressed main_review", res.Dispatch.Results)
		}
	})

	t.Run("review with empty body is ignored", func(t *testing.T) {
		tl := `{
			"data":{"repository":{"pullRequest":{
				"reviews":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[
					{"id":"PRR_empty","author":{"__typename":"User","login":"bob"},"state":"COMMENTED","body":"","url":"https://github.com/acme/widgets/pull/123#pullrequestreview-1","submittedAt":"2026-06-01T10:00:00Z"}
				]},
				"comments":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[]}
			}}}
		}`
		res := runOneRound(t, t.TempDir(), tl)
		for _, it := range res.Dispatch.Results {
			if it.Kind == dispatch.KindMainReview {
				t.Fatalf("empty-body review produced unexpected main_review result: %+v", it)
			}
		}
	})

	t.Run("held PR is skipped_held", func(t *testing.T) {
		stateDir := t.TempDir()
		holdPath := filepath.Join(stateDir, "holds.tsv")
		writeFile(t, holdPath, "acme/widgets#123\tmanual review\n")
		tl := `{
			"data":{"repository":{"pullRequest":{
				"reviews":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[
					{"id":"PRR_1","author":{"__typename":"User","login":"bob"},"state":"COMMENTED","body":"Please refactor","url":"https://github.com/acme/widgets/pull/123#pullrequestreview-1","submittedAt":"2026-06-01T10:00:00Z"}
				]},
				"comments":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[]}
			}}}
		}`
		res := runOneRound(t, stateDir, tl, "dispatch_hold_file="+holdPath)
		if len(res.Dispatch.Results) != 1 || res.Dispatch.Results[0].Kind != dispatch.KindMainReview || res.Dispatch.Results[0].Action != dispatch.ActionSkippedHeld {
			t.Fatalf("held result = %+v, want skipped_held main_review", res.Dispatch.Results)
		}
	})

	t.Run("team filtering matches only members of main_review_teams", func(t *testing.T) {
		teamFile := filepath.Join(t.TempDir(), "team-members.json")
		writeFile(t, teamFile, `[{"login":"bob","type":"User"}]`)
		t.Setenv("GH_FAKE_TEAM_MEMBERS_FILE", teamFile)

		// Outsider review is ignored.
		tlOutsider := `{
			"data":{"repository":{"pullRequest":{
				"reviews":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[
					{"id":"PRR_out","author":{"__typename":"User","login":"dave"},"state":"COMMENTED","body":"Outsider note","url":"https://github.com/acme/widgets/pull/123#pullrequestreview-1","submittedAt":"2026-06-01T10:00:00Z"}
				]},
				"comments":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[]}
			}}}
		}`
		rOut := runOneRound(t, t.TempDir(), tlOutsider, "main_review_teams=acme/core")
		for _, it := range rOut.Dispatch.Results {
			if it.Kind == dispatch.KindMainReview {
				t.Fatalf("outsider review should be ignored by main_review_teams: %+v", it)
			}
		}

		// Team member review dispatches.
		tlMember := `{
			"data":{"repository":{"pullRequest":{
				"reviews":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[
					{"id":"PRR_in","author":{"__typename":"User","login":"bob"},"state":"COMMENTED","body":"Core team feedback","url":"https://github.com/acme/widgets/pull/123#pullrequestreview-2","submittedAt":"2026-06-01T10:00:00Z"}
				]},
				"comments":{"pageInfo":{"hasNextPage":false,"endCursor":""},"nodes":[]}
			}}}
		}`
		rIn := runOneRound(t, t.TempDir(), tlMember, "main_review_teams=acme/core")
		if len(rIn.Dispatch.Results) != 1 || rIn.Dispatch.Results[0].Kind != dispatch.KindMainReview || rIn.Dispatch.Results[0].Action != dispatch.ActionDispatched || rIn.Dispatch.Results[0].ReviewID != "PRR_in" {
			t.Fatalf("team member result = %+v, want dispatched main_review PRR_in", rIn.Dispatch.Results)
		}
	})
}

func TestCLILoopDispatchCatchupRetrySkipsInRoundOutput(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ghBin, herdrBin := fixtureBins(t)
	t.Setenv("GH_FAKE_REVIEW_THREADS_FILE", emptyReviewThreadsFile(t))

	dir := t.TempDir()
	searchPath := filepath.Join(dir, "search.json")
	prViewPath := filepath.Join(dir, "pr-view.json")
	writeFile(t, searchPath, `{
  "data": {
    "search": {
      "nodes": [
        {
          "number": 123,
          "title": "[PROJ-123] Fix the widget",
          "url": "https://github.com/acme/widgets/pull/123",
          "state": "OPEN",
          "baseRefName": "main",
          "headRefName": "fix-widget",
          "headRefOid": "abc123def456",
          "updatedAt": "2026-01-01T10:00:00Z",
          "mergeable": "CONFLICTING",
          "mergeStateStatus": "DIRTY",
          "isDraft": false,
          "reviewDecision": "APPROVED",
          "reviewRequests": {"nodes": []}
        }
      ]
    }
  }
}`)
	writeFile(t, prViewPath, `{
  "number": 123,
  "title": "[PROJ-123] Fix the widget",
  "url": "https://github.com/acme/widgets/pull/123",
  "state": "OPEN",
  "baseRefName": "main",
  "headRefName": "fix-widget",
  "headRefOid": "abc123def456",
  "mergeable": "CONFLICTING",
  "mergeStateStatus": "DIRTY",
  "isDraft": false,
  "reviewDecision": "APPROVED",
  "reviewRequests": [],
  "latestReviews": [],
  "statusCheckRollup": [{"name": "ci", "status": "COMPLETED", "conclusion": "SUCCESS"}]
}`)
	t.Setenv("GH_FAKE_OPEN_PR_SEARCH_FILE", searchPath)
	t.Setenv("GH_FAKE_PR_VIEW_FILE", prViewPath)

	stateDir := t.TempDir()
	statePath := filepath.Join(stateDir, "state.json")
	cfgPath := writeLiveConfig(t, ghBin, herdrBin, statePath,
		"dispatch_catchup=merge",
		"dispatch_catchup_when=conflicts",
		"dispatch_catchup_retry=30m",
	)

	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{
		"loop", "--config", cfgPath, "--max-rounds", "2", "--pause", "0s",
	}, &stdout, &stderr, executor.NewBasicExecutor())
	if code != ExitOK {
		t.Fatalf("loop exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("round lines = %d, want 2:\n%s", len(lines), stdout.String())
	}
	var r1, r2 loop.RoundResult
	if err := json.Unmarshal([]byte(lines[0]), &r1); err != nil {
		t.Fatalf("decode round 1: %v", err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &r2); err != nil {
		t.Fatalf("decode round 2: %v", err)
	}
	if len(r1.Dispatch.Results) != 1 || r1.Dispatch.Results[0].Action != dispatch.ActionDispatched || r1.Dispatch.Results[0].Kind != dispatch.KindMerge {
		t.Fatalf("round 1 dispatch = %+v, want dispatched merge", r1.Dispatch.Results)
	}
	if len(r2.Dispatch.Results) != 1 || r2.Dispatch.Results[0].Action != dispatch.ActionSkippedDeduped || r2.Dispatch.Results[0].Kind != dispatch.KindMerge {
		t.Fatalf("round 2 dispatch = %+v, want skipped_deduped merge", r2.Dispatch.Results)
	}
	if !strings.Contains(r2.Dispatch.Results[0].Detail, "abc123def456") || !strings.Contains(r2.Dispatch.Results[0].Detail, "merge_state=DIRTY") {
		t.Fatalf("round 2 detail = %q, want SHA and merge_state=DIRTY", r2.Dispatch.Results[0].Detail)
	}
	if r2.Skips[dispatch.ActionSkippedDeduped] != 1 {
		t.Fatalf("round 2 skips = %+v, want skipped_deduped=1", r2.Skips)
	}
}

func TestCLILoopTeamRequestDispatch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ghBin, herdrBin := fixtureBins(t)

	writeSearchAndView := func(t *testing.T, dir, headSHA, baseRef string, isDraft bool, reviewRequestsJSON string) (string, string) {
		t.Helper()
		searchPath := filepath.Join(dir, "search.json")
		prViewPath := filepath.Join(dir, "pr-view.json")
		writeFile(t, searchPath, fmt.Sprintf(`{
  "data": {
    "search": {
      "nodes": [
        {
          "number": 123,
          "title": "[PROJ-123] Fix the widget",
          "url": "https://github.com/acme/widgets/pull/123",
          "state": "OPEN",
          "baseRefName": %q,
          "headRefName": "fix-widget",
          "headRefOid": %q,
          "updatedAt": "2026-01-01T10:00:00Z",
          "mergeable": "MERGEABLE",
          "mergeStateStatus": "CLEAN",
          "isDraft": %t,
          "reviewDecision": "REVIEW_REQUIRED",
          "reviewRequests": {"nodes": %s}
        }
      ]
    }
  }
}`, baseRef, headSHA, isDraft, reviewRequestsJSON))
		writeFile(t, prViewPath, fmt.Sprintf(`{
  "number": 123,
  "title": "[PROJ-123] Fix the widget",
  "url": "https://github.com/acme/widgets/pull/123",
  "state": "OPEN",
  "baseRefName": %q,
  "headRefName": "fix-widget",
  "headRefOid": %q,
  "mergeable": "MERGEABLE",
  "mergeStateStatus": "CLEAN",
  "isDraft": %t,
  "reviewDecision": "REVIEW_REQUIRED",
  "reviewRequests": [],
  "latestReviews": [],
  "statusCheckRollup": [{"name": "ci", "status": "COMPLETED", "conclusion": "SUCCESS"}]
}`, baseRef, headSHA, isDraft))
		return searchPath, prViewPath
	}

	teamReqNodes := `[{"requestedReviewer":{"__typename":"Team","name":"Security","slug":"security"}}]`
	emptyThreads := emptyReviewThreadsFile(t)

	t.Run("dry_run_records_decision_without_sending", func(t *testing.T) {
		dir := t.TempDir()
		searchPath, prViewPath := writeSearchAndView(t, dir, "sha1", "main", false, teamReqNodes)
		promptLog := filepath.Join(dir, "prompts.log")
		t.Setenv("GH_FAKE_OPEN_PR_SEARCH_FILE", searchPath)
		t.Setenv("GH_FAKE_PR_VIEW_FILE", prViewPath)
		t.Setenv("GH_FAKE_REVIEW_THREADS_FILE", emptyThreads)
		t.Setenv("HERDR_FAKE_PROMPT_LOG", promptLog)

		cfgPath := writeLiveConfig(t, ghBin, herdrBin, filepath.Join(dir, "state.json"),
			"team_request_dispatch=dry-run",
			"team_request_teams=acme/security",
			"team_request_prompt_template=Run /pre-review for {{.Team}} on {{.Repo}}#{{.Number}}",
			"loop_quiet_pause=0s",
		)
		var stdout, stderr bytes.Buffer
		code := Execute(context.Background(), []string{"loop", "--config", cfgPath, "--max-rounds", "1"}, &stdout, &stderr, executor.NewBasicExecutor())
		if code != ExitOK {
			t.Fatalf("dry-run exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
		}
		var rr loop.RoundResult
		if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &rr); err != nil {
			t.Fatalf("decode round: %v\n%s", err, stdout.String())
		}
		if len(rr.TeamRequest) != 1 || rr.TeamRequest[0].Decision != dispatch.TeamRequestDecisionDryRun || rr.TeamRequest[0].Team != "acme/security" {
			t.Fatalf("TeamRequest = %+v, want dry-run for acme/security", rr.TeamRequest)
		}
		if rr.TeamRequest[0].Prompt != "Run /pre-review for acme/security on acme/widgets#123" {
			t.Errorf("Prompt = %q", rr.TeamRequest[0].Prompt)
		}
		if _, err := os.Stat(promptLog); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("dry-run sent prompt to herdr")
		}
	})

	t.Run("auto_once_head_and_new_head_and_gone", func(t *testing.T) {
		dir := t.TempDir()
		searchPath, prViewPath := writeSearchAndView(t, dir, "sha1", "main", false, teamReqNodes)
		promptLog := filepath.Join(dir, "prompts.log")
		t.Setenv("GH_FAKE_OPEN_PR_SEARCH_FILE", searchPath)
		t.Setenv("GH_FAKE_PR_VIEW_FILE", prViewPath)
		t.Setenv("GH_FAKE_REVIEW_THREADS_FILE", emptyThreads)
		t.Setenv("HERDR_FAKE_PROMPT_LOG", promptLog)

		cfgPath := writeLiveConfig(t, ghBin, herdrBin, filepath.Join(dir, "state.json"),
			"team_request_dispatch=auto",
			"team_request_teams=acme/security",
			"team_request_prompt_template=Run /pre-review for {{.Team}} on {{.Repo}}#{{.Number}} ({{.URL}})",
			"team_request_once=head",
			"loop_quiet_pause=0s",
		)

		// Round 1 & 2 on sha1: sends once, skips second round with already_sent_for_head.
		var stdout, stderr bytes.Buffer
		code := Execute(context.Background(), []string{"loop", "--config", cfgPath, "--max-rounds", "2"}, &stdout, &stderr, executor.NewBasicExecutor())
		if code != ExitOK {
			t.Fatalf("rounds 1-2 exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
		}
		lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
		if len(lines) != 2 {
			t.Fatalf("lines = %d, want 2", len(lines))
		}
		var r1, r2 loop.RoundResult
		if err := json.Unmarshal([]byte(lines[0]), &r1); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(lines[1]), &r2); err != nil {
			t.Fatal(err)
		}
		if len(r1.TeamRequest) != 1 || r1.TeamRequest[0].Decision != dispatch.TeamRequestDecisionDispatch || r1.TeamRequest[0].Team != "acme/security" {
			t.Fatalf("round 1 TeamRequest = %+v, want dispatch", r1.TeamRequest)
		}
		if r1.Dispatches[dispatch.KindTeamRequest]["dispatched"] != 1 {
			t.Fatalf("round 1 dispatches = %+v", r1.Dispatches)
		}
		if len(r2.TeamRequest) != 1 || r2.TeamRequest[0].Decision != dispatch.TeamRequestDecisionSkip || r2.TeamRequest[0].Reason != "already_sent_for_head" {
			t.Fatalf("round 2 TeamRequest = %+v, want skip/already_sent_for_head", r2.TeamRequest)
		}
		rawPrompts, err := os.ReadFile(promptLog)
		if err != nil {
			t.Fatalf("read prompt log: %v", err)
		}
		if !strings.Contains(string(rawPrompts), "Run /pre-review for acme/security on acme/widgets#123") {
			t.Fatalf("prompt log = %q", string(rawPrompts))
		}

		// Round 3 with new head sha2 while team request still pending -> dispatches again.
		searchPath2, prViewPath2 := writeSearchAndView(t, dir, "sha2", "main", false, teamReqNodes)
		t.Setenv("GH_FAKE_OPEN_PR_SEARCH_FILE", searchPath2)
		t.Setenv("GH_FAKE_PR_VIEW_FILE", prViewPath2)
		stdout.Reset()
		stderr.Reset()
		code = Execute(context.Background(), []string{"loop", "--config", cfgPath, "--max-rounds", "1"}, &stdout, &stderr, executor.NewBasicExecutor())
		if code != ExitOK {
			t.Fatalf("round 3 exit = %d, stderr=%q", code, stderr.String())
		}
		var r3 loop.RoundResult
		if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &r3); err != nil {
			t.Fatal(err)
		}
		if len(r3.TeamRequest) != 1 || r3.TeamRequest[0].Decision != dispatch.TeamRequestDecisionDispatch {
			t.Fatalf("round 3 TeamRequest = %+v, want dispatch on new head", r3.TeamRequest)
		}

		// Round 4: team request gone (member reviewed) -> no_team_request.
		searchPath3, prViewPath3 := writeSearchAndView(t, dir, "sha3", "main", false, `[]`)
		t.Setenv("GH_FAKE_OPEN_PR_SEARCH_FILE", searchPath3)
		t.Setenv("GH_FAKE_PR_VIEW_FILE", prViewPath3)
		stdout.Reset()
		stderr.Reset()
		code = Execute(context.Background(), []string{"loop", "--config", cfgPath, "--max-rounds", "1"}, &stdout, &stderr, executor.NewBasicExecutor())
		if code != ExitOK {
			t.Fatalf("round 4 exit = %d, stderr=%q", code, stderr.String())
		}
		var r4 loop.RoundResult
		if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &r4); err != nil {
			t.Fatal(err)
		}
		if len(r4.TeamRequest) != 1 || r4.TeamRequest[0].Decision != dispatch.TeamRequestDecisionSkip || r4.TeamRequest[0].Reason != "no_team_request" {
			t.Fatalf("round 4 TeamRequest = %+v, want skip/no_team_request", r4.TeamRequest)
		}
	})

	t.Run("once_pr_does_not_resend_on_new_head", func(t *testing.T) {
		dir := t.TempDir()
		searchPath, prViewPath := writeSearchAndView(t, dir, "sha1", "main", false, teamReqNodes)
		t.Setenv("GH_FAKE_OPEN_PR_SEARCH_FILE", searchPath)
		t.Setenv("GH_FAKE_PR_VIEW_FILE", prViewPath)
		t.Setenv("GH_FAKE_REVIEW_THREADS_FILE", emptyThreads)

		cfgPath := writeLiveConfig(t, ghBin, herdrBin, filepath.Join(dir, "state.json"),
			"team_request_dispatch=auto",
			"team_request_teams=acme/security",
			"team_request_prompt_template=Pre-review {{.Team}} on #{{.Number}}",
			"team_request_once=pr",
			"loop_quiet_pause=0s",
		)

		var stdout, stderr bytes.Buffer
		if code := Execute(context.Background(), []string{"loop", "--config", cfgPath, "--max-rounds", "1"}, &stdout, &stderr, executor.NewBasicExecutor()); code != ExitOK {
			t.Fatalf("round 1 exit = %d, stderr=%q", code, stderr.String())
		}
		searchPath2, prViewPath2 := writeSearchAndView(t, dir, "sha2", "main", false, teamReqNodes)
		t.Setenv("GH_FAKE_OPEN_PR_SEARCH_FILE", searchPath2)
		t.Setenv("GH_FAKE_PR_VIEW_FILE", prViewPath2)
		stdout.Reset()
		stderr.Reset()
		if code := Execute(context.Background(), []string{"loop", "--config", cfgPath, "--max-rounds", "1"}, &stdout, &stderr, executor.NewBasicExecutor()); code != ExitOK {
			t.Fatalf("round 2 exit = %d, stderr=%q", code, stderr.String())
		}
		var r2 loop.RoundResult
		if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &r2); err != nil {
			t.Fatal(err)
		}
		if len(r2.TeamRequest) != 1 || r2.TeamRequest[0].Decision != dispatch.TeamRequestDecisionSkip || r2.TeamRequest[0].Reason != "already_sent_for_pr" {
			t.Fatalf("round 2 TeamRequest = %+v, want skip/already_sent_for_pr", r2.TeamRequest)
		}
	})

	t.Run("held_draft_stacked_and_already_dispatched_this_round", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			baseRef    string
			isDraft    bool
			holdLine   string
			wantReason string
		}{
			{name: "held", baseRef: "main", holdLine: "acme/widgets#123\thold reason\n", wantReason: "held"},
			{name: "draft", baseRef: "main", isDraft: true, wantReason: "draft"},
			{name: "stacked", baseRef: "feat-parent", wantReason: "stacked_pr"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				searchPath, prViewPath := writeSearchAndView(t, dir, "sha1", tc.baseRef, tc.isDraft, teamReqNodes)
				t.Setenv("GH_FAKE_OPEN_PR_SEARCH_FILE", searchPath)
				t.Setenv("GH_FAKE_PR_VIEW_FILE", prViewPath)
				t.Setenv("GH_FAKE_REVIEW_THREADS_FILE", emptyThreads)

				extra := []string{
					"team_request_dispatch=auto",
					"team_request_teams=acme/security",
					"team_request_prompt_template=Pre-review {{.Team}} on #{{.Number}}",
					"loop_quiet_pause=0s",
				}
				if tc.holdLine != "" {
					holdPath := filepath.Join(dir, "holds.tsv")
					writeFile(t, holdPath, tc.holdLine)
					extra = append(extra, "dispatch_hold_file="+holdPath)
				}
				cfgPath := writeLiveConfig(t, ghBin, herdrBin, filepath.Join(dir, "state.json"), extra...)
				var stdout, stderr bytes.Buffer
				if code := Execute(context.Background(), []string{"loop", "--config", cfgPath, "--max-rounds", "1"}, &stdout, &stderr, executor.NewBasicExecutor()); code != ExitOK {
					t.Fatalf("exit = %d, stderr=%q", code, stderr.String())
				}
				var rr loop.RoundResult
				if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &rr); err != nil {
					t.Fatal(err)
				}
				if len(rr.TeamRequest) != 1 || rr.TeamRequest[0].Decision != dispatch.TeamRequestDecisionSkip || rr.TeamRequest[0].Reason != tc.wantReason {
					t.Fatalf("TeamRequest = %+v, want skip/%s", rr.TeamRequest, tc.wantReason)
				}
			})
		}

		// PR with an unaddressed comment gets comment dispatch on round 1 ->
		// team-request skips with already_dispatched_this_round, then dispatches on round 2.
		t.Run("one_prompt_per_tab_per_round", func(t *testing.T) {
			dir := t.TempDir()
			searchPath, prViewPath := writeSearchAndView(t, dir, "sha1", "main", false, teamReqNodes)
			t.Setenv("GH_FAKE_OPEN_PR_SEARCH_FILE", searchPath)
			t.Setenv("GH_FAKE_PR_VIEW_FILE", prViewPath)
			// Leave GH_FAKE_REVIEW_THREADS_FILE unset so the default fixture unaddressed review thread triggers comment dispatch.
			t.Setenv("GH_FAKE_REVIEW_THREADS_FILE", "")

			cfgPath := writeLiveConfig(t, ghBin, herdrBin, filepath.Join(dir, "state.json"),
				"team_request_dispatch=auto",
				"team_request_teams=acme/security",
				"team_request_prompt_template=Pre-review {{.Team}} on #{{.Number}}",
				"loop_quiet_pause=0s",
			)
			var stdout, stderr bytes.Buffer
			if code := Execute(context.Background(), []string{"loop", "--config", cfgPath, "--max-rounds", "2"}, &stdout, &stderr, executor.NewBasicExecutor()); code != ExitOK {
				t.Fatalf("exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
			}
			lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
			if len(lines) != 2 {
				t.Fatalf("lines = %d, want 2", len(lines))
			}
			var r1, r2 loop.RoundResult
			if err := json.Unmarshal([]byte(lines[0]), &r1); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(lines[1]), &r2); err != nil {
				t.Fatal(err)
			}
			if len(r1.Dispatch.Results) != 1 || r1.Dispatch.Results[0].Action != dispatch.ActionDispatched {
				t.Fatalf("round 1 dispatch = %+v, want comment dispatched", r1.Dispatch.Results)
			}
			if len(r1.TeamRequest) != 1 || r1.TeamRequest[0].Decision != dispatch.TeamRequestDecisionSkip || r1.TeamRequest[0].Reason != "already_dispatched_this_round" {
				t.Fatalf("round 1 TeamRequest = %+v, want skip/already_dispatched_this_round", r1.TeamRequest)
			}
			if len(r2.TeamRequest) != 1 || r2.TeamRequest[0].Decision != dispatch.TeamRequestDecisionDispatch {
				t.Fatalf("round 2 TeamRequest = %+v, want dispatch on retry round", r2.TeamRequest)
			}
		})
	})

	t.Run("slash_command_typed_delivery_refusal_retry_and_normal_start", func(t *testing.T) {
		dir := t.TempDir()
		searchPath, prViewPath := writeSearchAndView(t, dir, "sha1", "main", false, teamReqNodes)
		promptLog := filepath.Join(dir, "prompts.log")
		runtimeDir := filepath.Join(dir, "herdr-runtime")
		readBefore := filepath.Join(dir, "read-before.txt")
		readAfter := filepath.Join(dir, "read-after.txt")
		writeFile(t, readBefore, "⏺ Ready.\n")
		writeFile(t, readAfter, "⏺ Ready.\n❯ /pre-review acme/security #123\n⏺ I cannot invoke /pre-review directly. Please type /pre-review yourself.\n")

		t.Setenv("GH_FAKE_OPEN_PR_SEARCH_FILE", searchPath)
		t.Setenv("GH_FAKE_PR_VIEW_FILE", prViewPath)
		t.Setenv("GH_FAKE_REVIEW_THREADS_FILE", emptyThreads)
		t.Setenv("HERDR_FAKE_PROMPT_LOG", promptLog)
		t.Setenv("HERDR_FAKE_RUNTIME", runtimeDir)
		t.Setenv("HERDR_FAKE_AGENT_READ", readBefore)
		t.Setenv("HERDR_FAKE_AGENT_READ_AFTER", readAfter)

		ledgerPath := filepath.Join(dir, "ledger.jsonl")
		cfgPath := writeLiveConfig(t, ghBin, herdrBin, filepath.Join(dir, "state.json"),
			"dispatch_ledger_file="+ledgerPath,
			"team_request_dispatch=auto",
			"team_request_teams=acme/security",
			"team_request_prompt_template=/pre-review {{.Team}} #{{.Number}}",
			"team_request_once=head",
			"loop_quiet_pause=0s",
		)

		// Round 1: leading slash command delivered via pane send-text + send-keys enter;
		// simulated refusal reply -> refused_typed_only, not marked dispatched in ledger.
		var stdout, stderr bytes.Buffer
		if code := Execute(context.Background(), []string{"loop", "--config", cfgPath, "--max-rounds", "1"}, &stdout, &stderr, executor.NewBasicExecutor()); code != ExitOK {
			t.Fatalf("round 1 exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
		}
		var r1 loop.RoundResult
		if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &r1); err != nil {
			t.Fatalf("decode round 1: %v\n%s", err, stdout.String())
		}
		if len(r1.TeamRequest) != 1 ||
			r1.TeamRequest[0].Decision != dispatch.TeamRequestDecisionError ||
			r1.TeamRequest[0].Reason != dispatch.ActionRefusedTypedOnly ||
			r1.TeamRequest[0].Outcome != dispatch.ActionRefusedTypedOnly {
			t.Fatalf("round 1 TeamRequest = %+v, want error/refused_typed_only", r1.TeamRequest)
		}
		if r1.Dispatches[dispatch.KindTeamRequest][dispatch.ActionRefusedTypedOnly] != 1 {
			t.Fatalf("round 1 dispatches = %+v, want refused_typed_only=1", r1.Dispatches)
		}
		rawLog, err := os.ReadFile(promptLog)
		if err != nil {
			t.Fatalf("read prompt log: %v", err)
		}
		logText := string(rawLog)
		if !strings.Contains(logText, "pane send-text w2:pC /pre-review acme/security #123") ||
			!strings.Contains(logText, "pane send-keys w2:pC enter") {
			t.Fatalf("expected typed-input delivery in log, got:\n%s", logText)
		}
		if strings.Contains(logText, "agent prompt") {
			t.Fatalf("leading slash command should not use agent prompt in auto mode:\n%s", logText)
		}

		// Round 2: retries the same head; now skill runs normally -> dispatched.
		_ = os.RemoveAll(runtimeDir)
		writeFile(t, readAfter, "⏺ Ready.\n❯ /pre-review acme/security #123\n⏺ Pre-review finished cleanly.\n")
		stdout.Reset()
		stderr.Reset()
		if code := Execute(context.Background(), []string{"loop", "--config", cfgPath, "--max-rounds", "1"}, &stdout, &stderr, executor.NewBasicExecutor()); code != ExitOK {
			t.Fatalf("round 2 exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
		}
		var r2 loop.RoundResult
		if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &r2); err != nil {
			t.Fatalf("decode round 2: %v\n%s", err, stdout.String())
		}
		if len(r2.TeamRequest) != 1 ||
			r2.TeamRequest[0].Decision != dispatch.TeamRequestDecisionDispatch ||
			r2.TeamRequest[0].Outcome != "dispatched" {
			t.Fatalf("round 2 TeamRequest = %+v, want dispatched", r2.TeamRequest)
		}

		// Round 3: same head is now deduped because round 2 succeeded.
		_ = os.RemoveAll(runtimeDir)
		stdout.Reset()
		stderr.Reset()
		if code := Execute(context.Background(), []string{"loop", "--config", cfgPath, "--max-rounds", "1"}, &stdout, &stderr, executor.NewBasicExecutor()); code != ExitOK {
			t.Fatalf("round 3 exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
		}
		var r3 loop.RoundResult
		if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &r3); err != nil {
			t.Fatalf("decode round 3: %v\n%s", err, stdout.String())
		}
		if len(r3.TeamRequest) != 1 ||
			r3.TeamRequest[0].Decision != dispatch.TeamRequestDecisionSkip ||
			r3.TeamRequest[0].Reason != "already_sent_for_head" {
			t.Fatalf("round 3 TeamRequest = %+v, want skip/already_sent_for_head", r3.TeamRequest)
		}
	})
}

func waitForRunlogSubstring(t *testing.T, logPath, substr string) bool {
	t.Helper()
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer fsw.Close()

	dir := filepath.Dir(logPath)
	_ = os.MkdirAll(dir, 0o700)
	if err := fsw.Add(dir); err != nil {
		t.Fatal(err)
	}
	check := func() bool {
		data, err := os.ReadFile(logPath)
		return err == nil && strings.Contains(string(data), substr)
	}
	if check() {
		return true
	}
	timeout := time.NewTimer(4 * time.Second)
	defer timeout.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case _, ok := <-fsw.Events:
			if !ok {
				return false
			}
			if check() {
				return true
			}
		case <-ticker.C:
			if check() {
				return true
			}
		case <-timeout.C:
			return check()
		}
	}
}

func TestCLILoopConfigReloadBetweenRounds(t *testing.T) {
	t.Run("valid_edit_takes_effect_next_round", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
		ghBin, herdrBin := fixtureBins(t)
		stateDir := t.TempDir()
		statePath := filepath.Join(stateDir, "state.json")
		inboxDir := filepath.Join(stateDir, "ci_fix_inbox")
		if err := os.MkdirAll(inboxDir, 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(inboxDir, "req.json"), `{"repo":"acme/widgets","pr":123,"head_sha":"abc123def456","hint":"flake"}`)

		hookMarker := filepath.Join(t.TempDir(), "edited")
		hookScript := filepath.Join(t.TempDir(), "edit-cfg.sh")
		cfgPath := writeLiveConfig(t, ghBin, herdrBin, statePath,
			"policy_ci_fix=off",
			"loop_quiet_pause=0s",
			"loop_round_hook="+hookScript,
		)
		writeExec(t, hookScript, fmt.Sprintf(`#!/bin/sh
if [ ! -f %q ]; then
  touch %q
  printf 'policy_ci_fix=dry-run\n' >> %q
fi
`, hookMarker, hookMarker, cfgPath))

		var stdout, stderr bytes.Buffer
		code := Execute(context.Background(), []string{
			"loop", "--config", cfgPath, "--max-rounds", "2", "--dry-run",
		}, &stdout, &stderr, executor.NewBasicExecutor())
		if code != ExitOK {
			t.Fatalf("loop exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
		}

		lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
		if len(lines) != 2 {
			t.Fatalf("rounds = %d, want 2:\n%s", len(lines), stdout.String())
		}
		var r1, r2 loop.RoundResult
		if err := json.Unmarshal([]byte(lines[0]), &r1); err != nil {
			t.Fatalf("decode round 1: %v", err)
		}
		if err := json.Unmarshal([]byte(lines[1]), &r2); err != nil {
			t.Fatalf("decode round 2: %v", err)
		}
		if len(r1.CIFixInbox) != 0 {
			t.Fatalf("round 1 ci_fix_inbox = %+v, want empty while policy_ci_fix=off", r1.CIFixInbox)
		}
		if len(r2.CIFixInbox) != 1 || r2.CIFixInbox[0].Action != dispatch.ActionWouldDispatch {
			t.Fatalf("round 2 ci_fix_inbox = %+v, want would_dispatch after reload", r2.CIFixInbox)
		}

		logPath, err := runlog.FilePath()
		if err != nil {
			t.Fatal(err)
		}
		logRaw, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		logText := string(logRaw)
		if !strings.Contains(logText, `"msg":"loop_config_reload"`) || !strings.Contains(logText, `"policy_ci_fix"`) {
			t.Fatalf("runlog missing loop_config_reload with policy_ci_fix:\n%s", logText)
		}
	})

	t.Run("invalid_edit_keeps_old_config_and_logs_warning", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
		ghBin, herdrBin := fixtureBins(t)
		stateDir := t.TempDir()
		statePath := filepath.Join(stateDir, "state.json")
		inboxDir := filepath.Join(stateDir, "ci_fix_inbox")
		if err := os.MkdirAll(inboxDir, 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(inboxDir, "req.json"), `{"repo":"acme/widgets","pr":123,"head_sha":"abc123def456","hint":"flake"}`)

		hookMarker := filepath.Join(t.TempDir(), "edited")
		hookScript := filepath.Join(t.TempDir(), "break-cfg.sh")
		cfgPath := writeLiveConfig(t, ghBin, herdrBin, statePath,
			"policy_ci_fix=dry-run",
			"loop_quiet_pause=0s",
			"loop_round_hook="+hookScript,
		)
		writeExec(t, hookScript, fmt.Sprintf(`#!/bin/sh
if [ ! -f %q ]; then
  touch %q
  printf 'policy_ci_fix=not-a-valid-mode\n' >> %q
fi
`, hookMarker, hookMarker, cfgPath))

		var stdout, stderr bytes.Buffer
		code := Execute(context.Background(), []string{
			"loop", "--config", cfgPath, "--max-rounds", "2", "--dry-run",
		}, &stdout, &stderr, executor.NewBasicExecutor())
		if code != ExitOK {
			t.Fatalf("loop exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
		}

		lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
		if len(lines) != 2 {
			t.Fatalf("rounds = %d, want 2:\n%s", len(lines), stdout.String())
		}
		var r2 loop.RoundResult
		if err := json.Unmarshal([]byte(lines[1]), &r2); err != nil {
			t.Fatalf("decode round 2: %v", err)
		}
		if len(r2.CIFixInbox) != 1 || r2.CIFixInbox[0].Action != dispatch.ActionWouldDispatch {
			t.Fatalf("round 2 ci_fix_inbox = %+v, want old policy_ci_fix=dry-run preserved", r2.CIFixInbox)
		}

		logPath, err := runlog.FilePath()
		if err != nil {
			t.Fatal(err)
		}
		logRaw, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		logText := string(logRaw)
		if !strings.Contains(logText, `"level":"WARN"`) || !strings.Contains(logText, `"msg":"loop_config_reload_error"`) || !strings.Contains(logText, "policy_ci_fix") {
			t.Fatalf("runlog missing WARN loop_config_reload_error naming policy_ci_fix:\n%s", logText)
		}
		if !strings.Contains(stderr.String(), "policy_ci_fix") {
			t.Fatalf("stderr = %q, want warning naming policy_ci_fix", stderr.String())
		}
	})

	t.Run("restart_only_key_keeps_old_state_file_and_logs_restart_needed", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
		ghBin, herdrBin := fixtureBins(t)
		stateDir := t.TempDir()
		statePath := filepath.Join(stateDir, "state.json")
		otherStateDir := t.TempDir()
		otherStatePath := filepath.Join(otherStateDir, "state.json")
		inboxDir := filepath.Join(stateDir, "ci_fix_inbox")
		if err := os.MkdirAll(inboxDir, 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(inboxDir, "req.json"), `{"repo":"acme/widgets","pr":123,"head_sha":"abc123def456","hint":"flake"}`)

		hookMarker := filepath.Join(t.TempDir(), "edited")
		hookScript := filepath.Join(t.TempDir(), "edit-state-file.sh")
		cfgPath := writeLiveConfig(t, ghBin, herdrBin, statePath,
			"policy_ci_fix=off",
			"loop_quiet_pause=0s",
			"loop_round_hook="+hookScript,
		)
		writeExec(t, hookScript, fmt.Sprintf(`#!/bin/sh
if [ ! -f %q ]; then
  touch %q
  printf 'state_file=%s\npolicy_ci_fix=dry-run\n' >> %q
fi
`, hookMarker, hookMarker, otherStatePath, cfgPath))

		var stdout, stderr bytes.Buffer
		code := Execute(context.Background(), []string{
			"loop", "--config", cfgPath, "--max-rounds", "2", "--dry-run",
		}, &stdout, &stderr, executor.NewBasicExecutor())
		if code != ExitOK {
			t.Fatalf("loop exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
		}

		lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
		if len(lines) != 2 {
			t.Fatalf("rounds = %d, want 2:\n%s", len(lines), stdout.String())
		}
		var r2 loop.RoundResult
		if err := json.Unmarshal([]byte(lines[1]), &r2); err != nil {
			t.Fatalf("decode round 2: %v", err)
		}
		// Original state_file (and its default ci_fix_inbox) was kept while policy_ci_fix took effect.
		if len(r2.CIFixInbox) != 1 || r2.CIFixInbox[0].Action != dispatch.ActionWouldDispatch {
			t.Fatalf("round 2 ci_fix_inbox = %+v, want would_dispatch from original stateDir", r2.CIFixInbox)
		}
		if _, err := os.Stat(otherStatePath); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("other state_file %q should not be created, stat err = %v", otherStatePath, err)
		}

		logPath, err := runlog.FilePath()
		if err != nil {
			t.Fatal(err)
		}
		logRaw, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatal(err)
		}
		logText := string(logRaw)
		if !strings.Contains(logText, "restart needed: state_file") {
			t.Fatalf("runlog missing restart needed: state_file:\n%s", logText)
		}
		if !strings.Contains(stderr.String(), "restart needed: state_file") {
			t.Fatalf("stderr = %q, want restart needed: state_file", stderr.String())
		}
	})
}

func TestCLILoopSIGHUPReloadsConfigWhilePaused(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))
	ghBin, herdrBin := fixtureBins(t)
	stateDir := t.TempDir()
	statePath := filepath.Join(stateDir, "state.json")
	inboxDir := filepath.Join(stateDir, "ci_fix_inbox")
	if err := os.MkdirAll(inboxDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(inboxDir, "req.json"), `{"repo":"acme/widgets","pr":123,"head_sha":"abc123def456","hint":"flake"}`)

	counterFile := filepath.Join(t.TempDir(), "count")
	gateScript := filepath.Join(t.TempDir(), "gate.sh")
	writeExec(t, gateScript, fmt.Sprintf(`#!/bin/sh
if [ ! -f %q ]; then
  touch %q
  printf 'paused for reload test\nretry_after=30s\n'
  exit 1
fi
echo ok
exit 0
`, counterFile, counterFile))

	cfgPath := writeLiveConfig(t, ghBin, herdrBin, statePath,
		"policy_ci_fix=off",
		"loop_pre_round_cmd="+gateScript,
		"loop_gate_pause_max=1m",
	)
	hbPath := loop.HeartbeatPath(stateDir, cfgPath)
	logPath, err := runlog.FilePath()
	if err != nil {
		t.Fatal(err)
	}

	sighupReloaded := make(chan bool, 1)
	go func() {
		if _, ok := waitForPausedHeartbeat(t, hbPath); !ok {
			sighupReloaded <- false
			return
		}
		f, err := os.OpenFile(cfgPath, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			sighupReloaded <- false
			return
		}
		_, _ = f.WriteString("policy_ci_fix=dry-run\n")
		_ = f.Close()

		_ = unix.Kill(os.Getpid(), unix.SIGHUP)
		ok := waitForRunlogSubstring(t, logPath, `"trigger":"sighup"`)
		sighupReloaded <- ok
		_ = unix.Kill(os.Getpid(), unix.SIGUSR1)
	}()

	start := time.Now()
	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{
		"loop", "--config", cfgPath, "--max-rounds", "2", "--dry-run",
	}, &stdout, &stderr, executor.NewBasicExecutor())
	gotSIGHUP := <-sighupReloaded
	elapsed := time.Since(start)

	if code != ExitOK {
		t.Fatalf("loop exit = %d, stderr=%q stdout=%q", code, stderr.String(), stdout.String())
	}
	if !gotSIGHUP {
		logRaw, _ := os.ReadFile(logPath)
		t.Fatalf("SIGHUP did not trigger immediate reload while paused; runlog:\n%s", string(logRaw))
	}
	if elapsed > 5*time.Second {
		t.Fatalf("SIGHUP + SIGUSR1 flow took %s, want < 5s", elapsed)
	}

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("rounds = %d, want 2:\n%s", len(lines), stdout.String())
	}
	var r1, r2 loop.RoundResult
	if err := json.Unmarshal([]byte(lines[0]), &r1); err != nil {
		t.Fatalf("decode round 1: %v", err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &r2); err != nil {
		t.Fatalf("decode round 2: %v", err)
	}
	if !r1.Gated || r2.Gated {
		t.Fatalf("gated states = r1:%v r2:%v, want true/false", r1.Gated, r2.Gated)
	}
	if len(r2.CIFixInbox) != 1 || r2.CIFixInbox[0].Action != dispatch.ActionWouldDispatch {
		t.Fatalf("round 2 ci_fix_inbox = %+v, want would_dispatch after SIGHUP reload", r2.CIFixInbox)
	}
}
