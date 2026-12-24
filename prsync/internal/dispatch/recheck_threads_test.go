package dispatch

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/chorong-sh/chorong/prsync/internal/config"
	"github.com/chorong-sh/chorong/prsync/internal/gh"
	"github.com/chorong-sh/chorong/prsync/internal/herdr"
	"github.com/chorong-sh/chorong/prsync/internal/scan"
)

type fakeThreadReader struct {
	mu    sync.Mutex
	calls []string
	fn    func(ctx context.Context, owner, repo string, number int) ([]gh.Thread, error)
}

func (f *fakeThreadReader) ReviewThreads(ctx context.Context, owner, repo string, number int) ([]gh.Thread, error) {
	f.mu.Lock()
	f.calls = append(f.calls, prKey(owner+"/"+repo, number))
	fn := f.fn
	f.mu.Unlock()
	if fn == nil {
		return nil, nil
	}
	return fn(ctx, owner, repo, number)
}

func (f *fakeThreadReader) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func makeGHThread(threadID, commentID, author, body string, resolved bool) gh.Thread {
	line := 42
	return gh.Thread{
		ID:         threadID,
		IsResolved: resolved,
		Comments: []gh.ThreadComment{{
			ID:     commentID,
			Author: &gh.ThreadAuthor{Login: author},
			Path:   "src/widget.go",
			Line:   &line,
			URL:    "https://github.com/acme/widgets/pull/123#discussion_" + commentID,
			Body:   body,
		}},
	}
}

func TestRecheckThreadsSerial(t *testing.T) {
	t.Parallel()

	t.Run("all resolved since scan skips with threads_resolved_since_scan", func(t *testing.T) {
		t.Parallel()

		cfg, store := liveCfg(t)
		h := &scriptHerdr{lists: [][]herdr.Agent{{idleAgent("w2:pC", "w2:tC")}}}
		reader := &fakeThreadReader{
			fn: func(context.Context, string, string, int) ([]gh.Thread, error) {
				return []gh.Thread{
					makeGHThread("PRRT_1", "PRRC_1", "reviewer-login", "fix nil", true),
				}, nil
			},
		}
		buf, ctx := withLog(t)
		got, err := Run(ctx, h, store, cfg, Request{
			Doc:     scan.Document{Author: "alice", PRs: []scan.PR{fixtureEligiblePR()}},
			Threads: reader,
		}, fixtureNow)
		if err != nil {
			t.Fatalf("Run() unexpected error: %v", err)
		}
		if reader.callCount() != 1 {
			t.Fatalf("ReviewThreads calls = %d, want 1", reader.callCount())
		}
		if h.promptN != 0 {
			t.Fatalf("promptN = %d, want 0", h.promptN)
		}
		if len(got.Results) != 1 {
			t.Fatalf("results = %+v, want 1 result", got.Results)
		}
		res := got.Results[0]
		if res.Action != ActionSkippedThreadsResolved {
			t.Fatalf("action = %q, want %q", res.Action, ActionSkippedThreadsResolved)
		}
		if !strings.Contains(res.Action, "threads_resolved_since_scan") {
			t.Fatalf("action = %q, want threads_resolved_since_scan", res.Action)
		}
		if res.Kind != KindComment {
			t.Fatalf("kind = %q, want %q", res.Kind, KindComment)
		}
		recs := logRecords(t, buf)
		if hasLog(recs, "dispatch_send") {
			t.Fatalf("resolved skip logged dispatch_send: %v", logMsgs(recs))
		}
		rec, ok := logByMsg(recs, "result")
		if !ok {
			t.Fatalf("missing result log in %v", logMsgs(recs))
		}
		if rec["action"] != ActionSkippedThreadsResolved {
			t.Fatalf("result log action = %v, want %q", rec["action"], ActionSkippedThreadsResolved)
		}
	})

	t.Run("threads still unresolved at re-read dispatches as today", func(t *testing.T) {
		t.Parallel()

		cfg, store := liveCfg(t)
		h := &scriptHerdr{lists: [][]herdr.Agent{{idleAgent("w2:pC", "w2:tC")}}}
		reader := &fakeThreadReader{
			fn: func(context.Context, string, string, int) ([]gh.Thread, error) {
				return []gh.Thread{
					makeGHThread("PRRT_1", "PRRC_1", "reviewer-login", "still open", false),
				}, nil
			},
		}
		got, err := Run(context.Background(), h, store, cfg, Request{
			Doc:     scan.Document{Author: "alice", PRs: []scan.PR{fixtureEligiblePR()}},
			Threads: reader,
		}, fixtureNow)
		if err != nil {
			t.Fatalf("Run() unexpected error: %v", err)
		}
		if reader.callCount() != 1 {
			t.Fatalf("ReviewThreads calls = %d, want 1", reader.callCount())
		}
		if len(got.Results) != 1 || got.Results[0].Action != ActionDispatched {
			t.Fatalf("results = %+v, want dispatched", got.Results)
		}
		if h.promptN != 1 {
			t.Fatalf("promptN = %d, want 1", h.promptN)
		}
	})

	t.Run("some resolved some still open dispatches with open threads", func(t *testing.T) {
		t.Parallel()

		cfg, store := liveCfg(t)
		h := &scriptHerdr{lists: [][]herdr.Agent{{idleAgent("w2:pC", "w2:tC")}}}
		pr := fixtureEligiblePR()
		pr.BlockingComments = []scan.Comment{
			{ThreadID: "PRRT_1", CommentID: "PRRC_1", Author: "reviewer-login", Path: "a.go", URL: pr.URL + "#r1", Body: "resolved one"},
			{ThreadID: "PRRT_2", CommentID: "PRRC_2", Author: "reviewer-login", Path: "b.go", URL: pr.URL + "#r2", Body: "still open one"},
		}
		reader := &fakeThreadReader{
			fn: func(context.Context, string, string, int) ([]gh.Thread, error) {
				return []gh.Thread{
					makeGHThread("PRRT_1", "PRRC_1", "reviewer-login", "resolved one", true),
					makeGHThread("PRRT_2", "PRRC_2", "reviewer-login", "still open one", false),
				}, nil
			},
		}
		got, err := Run(context.Background(), h, store, cfg, Request{
			Doc:     scan.Document{Author: "alice", PRs: []scan.PR{pr}},
			Threads: reader,
		}, fixtureNow)
		if err != nil {
			t.Fatalf("Run() unexpected error: %v", err)
		}
		if len(got.Results) != 1 || got.Results[0].Action != ActionDispatched {
			t.Fatalf("results = %+v, want dispatched", got.Results)
		}
		if !strings.Contains(got.Results[0].RenderedPrompt, "still open one") {
			t.Fatalf("prompt missing open thread: %q", got.Results[0].RenderedPrompt)
		}
		if strings.Contains(got.Results[0].RenderedPrompt, "resolved one") {
			t.Fatalf("prompt still includes resolved thread: %q", got.Results[0].RenderedPrompt)
		}
	})

	t.Run("re-read fails dispatches on scan data and logs warning", func(t *testing.T) {
		t.Parallel()

		cfg, store := liveCfg(t)
		h := &scriptHerdr{lists: [][]herdr.Agent{{idleAgent("w2:pC", "w2:tC")}}}
		reader := &fakeThreadReader{
			fn: func(context.Context, string, string, int) ([]gh.Thread, error) {
				return nil, errors.New("github 502 bad gateway")
			},
		}
		buf, ctx := withLog(t)
		got, err := Run(ctx, h, store, cfg, Request{
			Doc:     scan.Document{Author: "alice", PRs: []scan.PR{fixtureEligiblePR()}},
			Threads: reader,
		}, fixtureNow)
		if err != nil {
			t.Fatalf("Run() unexpected error: %v", err)
		}
		if len(got.Results) != 1 || got.Results[0].Action != ActionDispatched {
			t.Fatalf("results = %+v, want dispatched", got.Results)
		}
		if h.promptN != 1 {
			t.Fatalf("promptN = %d, want 1", h.promptN)
		}
		recs := logRecords(t, buf)
		warnRec, ok := logByMsg(recs, "dispatch_threads_reread_failed")
		if !ok {
			t.Fatalf("missing warning log dispatch_threads_reread_failed in %v", logMsgs(recs))
		}
		if warnRec["level"] != "WARN" {
			t.Fatalf("warning level = %v, want WARN", warnRec["level"])
		}
		if errStr, _ := warnRec["error"].(string); !strings.Contains(errStr, "502 bad gateway") {
			t.Fatalf("warning error = %v, want 502 bad gateway", warnRec["error"])
		}
	})

	t.Run("untabbed PR resolved since scan skips without opening a tab", func(t *testing.T) {
		t.Parallel()

		cfg, store := liveCfg(t)
		cfg.OpenMissingTabs = true
		cfg.OpenTabsCwd = map[string]string{config.LocalMachine: "/tmp/repo"}
		cfg.OpenTabsAgent = []string{"codex"}
		cfg.OpenTabsMaxPerRound = 2
		h := &scriptHerdr{lists: [][]herdr.Agent{{}}}
		opener := &countingOpener{}
		pr := fixtureEligiblePR()
		pr.Tab = nil
		reader := &fakeThreadReader{
			fn: func(context.Context, string, string, int) ([]gh.Thread, error) {
				return []gh.Thread{makeGHThread("PRRT_1", "PRRC_1", "reviewer-login", "done", true)}, nil
			},
		}
		got, err := Run(context.Background(), h, store, cfg, Request{
			Doc:     scan.Document{Author: "alice", PRs: []scan.PR{pr}},
			Opener:  func(string) TabOpener { return opener },
			Threads: reader,
		}, fixtureNow)
		if err != nil {
			t.Fatalf("Run() unexpected error: %v", err)
		}
		if opener.created != 0 {
			t.Fatalf("tabs opened = %d, want 0", opener.created)
		}
		if len(got.Results) != 1 || got.Results[0].Action != ActionSkippedThreadsResolved {
			t.Fatalf("results = %+v, want %q", got.Results, ActionSkippedThreadsResolved)
		}
	})

	t.Run("triggering thread resolved leaving already-dispatched thread skips as dispatched_unresolved", func(t *testing.T) {
		t.Parallel()

		cfg, store := liveCfg(t)
		pre := State{}
		pre.Record("acme/widgets#123", []string{"PRRC_old"}, fixtureNow)
		if err := SaveFile(store.Path, pre); err != nil {
			t.Fatal(err)
		}
		h := &scriptHerdr{lists: [][]herdr.Agent{{idleAgent("w2:pC", "w2:tC")}}}
		pr := fixtureEligiblePR()
		pr.BlockingComments = []scan.Comment{
			{ThreadID: "PRRT_old", CommentID: "PRRC_old", Author: "reviewer-login", Path: "a.go", URL: pr.URL + "#r1", Body: "old"},
			{ThreadID: "PRRT_new", CommentID: "PRRC_new", Author: "reviewer-login", Path: "b.go", URL: pr.URL + "#r2", Body: "new"},
		}
		reader := &fakeThreadReader{
			fn: func(context.Context, string, string, int) ([]gh.Thread, error) {
				return []gh.Thread{
					makeGHThread("PRRT_old", "PRRC_old", "reviewer-login", "old", false),
					makeGHThread("PRRT_new", "PRRC_new", "reviewer-login", "new", true),
				}, nil
			},
		}
		got, err := Run(context.Background(), h, store, cfg, Request{
			Doc:     scan.Document{Author: "alice", PRs: []scan.PR{pr}},
			Threads: reader,
		}, fixtureNow)
		if err != nil {
			t.Fatalf("Run() unexpected error: %v", err)
		}
		if h.promptN != 0 {
			t.Fatalf("promptN = %d, want 0", h.promptN)
		}
		if len(got.Results) != 1 || got.Results[0].Action != ActionDispatchedUnresolved {
			t.Fatalf("results = %+v, want dispatched_unresolved", got.Results)
		}
	})

	t.Run("non-thread dispatches do not re-read threads", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name string
			edit func(*config.Config, *scan.PR, *Request)
		}{
			{
				name: "approved catchup",
				edit: func(cfg *config.Config, pr *scan.PR, _ *Request) {
					cfg.DispatchCatchupWhen = config.DispatchCatchupWhenApproved
					cfg.DispatchCatchup = "merge"
					pr.Unaddressed = false
					pr.BlockingComments = nil
					pr.ReviewDecision = "APPROVED"
					pr.MergeStateStatus = "BEHIND"
				},
			},
			{
				name: "conflicts catchup",
				edit: func(cfg *config.Config, pr *scan.PR, _ *Request) {
					cfg.DispatchCatchupWhen = config.DispatchCatchupWhenConflicts
					cfg.DispatchCatchup = "merge"
					pr.Unaddressed = false
					pr.BlockingComments = nil
					pr.ReviewDecision = "APPROVED"
					pr.MergeStateStatus = "DIRTY"
					pr.Mergeable = "CONFLICTING"
				},
			},
			{
				name: "explicit rebase",
				edit: func(_ *config.Config, pr *scan.PR, req *Request) {
					pr.Unaddressed = false
					pr.BlockingComments = nil
					req.Rebase = true
				},
			},
			{
				name: "ci-fix",
				edit: func(_ *config.Config, pr *scan.PR, req *Request) {
					pr.Unaddressed = false
					pr.BlockingComments = nil
					req.CIFix = true
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				cfg, store := liveCfg(t)
				h := &scriptHerdr{lists: [][]herdr.Agent{{idleAgent("w2:pC", "w2:tC")}}}
				pr := fixtureEligiblePR()
				reader := &fakeThreadReader{
					fn: func(context.Context, string, string, int) ([]gh.Thread, error) {
						return nil, nil // would skip if called
					},
				}
				req := Request{Threads: reader}
				tc.edit(&cfg, &pr, &req)
				req.Doc = scan.Document{Author: "alice", PRs: []scan.PR{pr}}

				got, err := Run(context.Background(), h, store, cfg, req, fixtureNow)
				if err != nil {
					t.Fatalf("Run() unexpected error: %v", err)
				}
				if reader.callCount() != 0 {
					t.Fatalf("ReviewThreads calls = %d, want 0 for %s", reader.callCount(), tc.name)
				}
				if len(got.Results) != 1 || got.Results[0].Action != ActionDispatched {
					t.Fatalf("results = %+v, want dispatched", got.Results)
				}
			})
		}
	})
}

func TestRecheckThreadsParallel(t *testing.T) {
	t.Parallel()

	t.Run("resolved PR skipped while open and error PRs dispatch", func(t *testing.T) {
		t.Parallel()

		checkout := gitRepo(t)
		cfg, store := parallelCfg(t, 2, checkout)
		lease := &fakeLease{guarded: true, status: LeaseStatus{State: "free"}}

		h := newConcurrentHerdr()
		for i := 1; i <= 4; i++ {
			h.setStatus("w2:p"+itoa(i), "idle")
		}
		prs := []scan.PR{
			numberedEligiblePR(1), // all resolved -> skip
			numberedEligiblePR(2), // still open -> dispatch
			numberedEligiblePR(3), // partial resolved -> dispatch
			numberedEligiblePR(4), // re-read fails -> dispatch with warning
		}
		prs[2].BlockingComments = []scan.Comment{
			{ThreadID: "PRRT_3a", CommentID: "PRRC_3a", Author: "reviewer", Path: "a.go", URL: prs[2].URL + "#r1", Body: "already fixed"},
			{ThreadID: "PRRT_3b", CommentID: "PRRC_3b", Author: "reviewer", Path: "b.go", URL: prs[2].URL + "#r2", Body: "still needs fix"},
		}
		reader := &fakeThreadReader{
			fn: func(_ context.Context, _, _ string, number int) ([]gh.Thread, error) {
				switch number {
				case 1:
					return []gh.Thread{makeGHThread("PRRT_1", "PRRC_1", "reviewer", "fixed", true)}, nil
				case 2:
					return []gh.Thread{makeGHThread("PRRT_2", "PRRC_2", "reviewer", "open", false)}, nil
				case 3:
					return []gh.Thread{
						makeGHThread("PRRT_3a", "PRRC_3a", "reviewer", "already fixed", true),
						makeGHThread("PRRT_3b", "PRRC_3b", "reviewer", "still needs fix", false),
					}, nil
				case 4:
					return nil, errors.New("host timeout")
				default:
					return nil, nil
				}
			},
		}

		buf, logCtx := withLog(t)
		ctx := WithProbes(logCtx, Probes{Lease: lease})
		got, err := Run(ctx, h, store, cfg, Request{
			Doc:     scan.Document{Author: "alice", PRs: prs},
			Threads: reader,
		}, fixtureNow)
		if err != nil {
			t.Fatalf("Run() unexpected error: %v", err)
		}
		if len(got.Results) != 4 {
			t.Fatalf("results len = %d, want 4: %+v", len(got.Results), got.Results)
		}
		if got.Results[0].Action != ActionSkippedThreadsResolved {
			t.Fatalf("PR #1 action = %q, want %q", got.Results[0].Action, ActionSkippedThreadsResolved)
		}
		if got.Results[1].Action != ActionDispatched {
			t.Fatalf("PR #2 action = %q, want dispatched", got.Results[1].Action)
		}
		if got.Results[2].Action != ActionDispatched {
			t.Fatalf("PR #3 action = %q, want dispatched", got.Results[2].Action)
		}
		if !strings.Contains(got.Results[2].RenderedPrompt, "still needs fix") || strings.Contains(got.Results[2].RenderedPrompt, "already fixed") {
			t.Fatalf("PR #3 prompt = %q, want only still-open thread", got.Results[2].RenderedPrompt)
		}
		if got.Results[3].Action != ActionDispatched {
			t.Fatalf("PR #4 action = %q, want dispatched", got.Results[3].Action)
		}
		if h.promptCalls["w2:p1"] != 0 {
			t.Fatalf("PR #1 promptCalls = %d, want 0", h.promptCalls["w2:p1"])
		}
		if got.Summary == nil || got.Summary.Skipped != 1 || got.Summary.Finished != 3 {
			t.Fatalf("summary = %+v, want skipped=1 finished=3", got.Summary)
		}

		recs := logRecords(t, buf)
		warnRec, ok := logByMsg(recs, "dispatch_threads_reread_failed")
		if !ok {
			t.Fatalf("missing dispatch_threads_reread_failed in %v", logMsgs(recs))
		}
		if warnRec["number"] != float64(4) {
			t.Fatalf("warning number = %v, want 4", warnRec["number"])
		}
		var foundResolvedResult bool
		for _, r := range recs {
			if r["msg"] == "result" && r["number"] == float64(1) && r["action"] == ActionSkippedThreadsResolved {
				foundResolvedResult = true
				break
			}
		}
		if !foundResolvedResult {
			t.Fatalf("missing result log for resolved PR #1 in %v", recs)
		}
	})
}
