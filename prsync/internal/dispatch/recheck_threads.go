package dispatch

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/prsync/internal/config"
	"github.com/chorong-sh/chorong/prsync/internal/runlog"
	"github.com/chorong-sh/chorong/prsync/internal/scan"
)

// recheckThreads re-reads the PR's review threads from the host right before a
// thread-driven dispatch. If no blocking review threads remain, it returns
// skipped=true with ActionSkippedThreadsResolved. If some remain, it refreshes
// c.PR's BlockingComments on a copy and re-checks dedupe so already-dispatched
// remaining threads are not re-sent. If the host read fails, it logs a warning
// and falls back to scan data.
func recheckThreads(ctx context.Context, c Candidate, cfg config.Config, st State, req Request, now time.Time) (Candidate, Item, bool) {
	if req.Threads == nil || c.PR == nil || candidateKind(c, cfg, req) != KindComment {
		return c, Item{}, false
	}
	owner, name, ok := strings.Cut(c.Repo, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		runlog.FromContext(ctx).Warn("dispatch_threads_reread_failed",
			"repo", c.Repo,
			"number", c.Number,
			"error", fmt.Sprintf("invalid repo %q", c.Repo),
		)
		return c, Item{}, false
	}
	threads, err := req.Threads.ReviewThreads(ctx, owner, name, c.Number)
	if err != nil {
		runlog.FromContext(ctx).Warn("dispatch_threads_reread_failed",
			"repo", c.Repo,
			"number", c.Number,
			"error", err.Error(),
		)
		return c, Item{}, false
	}
	author := cfg.Author
	if author == "" {
		author = req.Doc.Author
	}
	fresh := scan.BlockingComments(threads, author, cfg.DispatchThreads)
	if len(fresh) == 0 {
		return c, Item{
			Repo:   c.Repo,
			Number: c.Number,
			Action: ActionSkippedThreadsResolved,
			Kind:   KindComment,
			Detail: "threads_resolved_since_scan",
		}, true
	}
	pr := *c.PR
	pr.BlockingComments = fresh
	pr.Unaddressed = true
	c.PR = &pr
	if action, detail := dedupeAction(st, prKey(c.Repo, c.Number), pr, KindComment, "", req.Force, now, cfg, req.RoundDedupe); action != "" {
		return c, Item{
			Repo:   c.Repo,
			Number: c.Number,
			Action: action,
			Kind:   KindComment,
			Detail: detail,
		}, true
	}
	return c, Item{}, false
}
