package dispatch

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"time"

	"github.com/chorong-sh/chorong/prsync/internal/config"
	"github.com/chorong-sh/chorong/prsync/internal/gh"
	"github.com/chorong-sh/chorong/prsync/internal/herdr"
	"github.com/chorong-sh/chorong/prsync/internal/ledger"
	"github.com/chorong-sh/chorong/prsync/internal/runlog"
	"github.com/chorong-sh/chorong/prsync/internal/scan"
)

var prFlagPattern = regexp.MustCompile(`^([^/#]+/[^/#]+)#(\d+)$`)

// StateStore loads and saves dedupe state. Dry-run loads but never writes.
type StateStore interface {
	Load() (State, error)
	Save(State) error
}

// RoundDeduper prevents identical re-sends across back-to-back loop rounds.
type RoundDeduper interface {
	Deduped(pr scan.PR, kind string) (bool, string)
	Record(pr scan.PR, kind string)
}

// ThreadReader fetches a pull request's current review threads from the host
// right before a thread-driven dispatch.
type ThreadReader interface {
	ReviewThreads(ctx context.Context, owner, repo string, number int) ([]gh.Thread, error)
}

// ErrFailed is returned when a live prompt is PromptError (exit 3).
var ErrFailed = errors.New("dispatch failed")

// ErrSettleTimeout is returned when the per-send herdr wait expires.
var ErrSettleTimeout = errors.New("settle timeout")

// Request is the candidate-set input to Run.
type Request struct {
	Doc        scan.Document
	PRs        []string
	RunnerPane string
	Rebase     bool
	// Merge sends the merge catch-up prompt (--merge).
	Merge bool
	CIFix bool
	Hint  string
	Force bool
	// Remote returns the herdr client for a tab on another machine. The
	// prompt, wait, and settle polls for such a tab run there. Nil cannot
	// send to a remote tab.
	Remote func(machine string) Herdr
	// Waker wakes a hibernated agent before its prompt
	// (wake_before_prompt). Nil never wakes.
	Waker Waker
	// Opener returns the herdr client that opens a tab for an untabbed
	// PR (open_missing_tabs) on machine, empty for the local server. Nil
	// cannot open a tab.
	Opener func(machine string) TabOpener
	// Job is the agentbus job a dispatch --job runs. A review job's
	// prompt gets the park steps (dispatch_park_mode) or, resumed with
	// an answer, the resume steps. Nil is a plain dispatch.
	Job *Job
	// Ledger records per-PR dispatch outcomes when non-nil.
	Ledger *ledger.Store
	// RoundDedupe prevents identical re-sends across back-to-back loop rounds
	// on top of the existing dedupe_ttl / dedupe_scans state checks.
	RoundDedupe RoundDeduper
	// Clock and Sleeper override wall-clock time and sleeping when non-nil.
	Clock   Clock
	Sleeper Sleeper
	// ProcessName identifies the calling command (e.g. "prsync loop" or
	// "prsync dispatch") in cross-process in-flight registry entries.
	ProcessName string
	// InFlight overrides the default FileInFlightRegistry when non-nil.
	InFlight InFlightRegistry
	// ProcessAlive overrides PID liveness checks for stale in-flight reaping.
	ProcessAlive func(int) bool
	// Held is an optional pre-loaded hold set for this round. When nil and
	// cfg.DispatchHoldFile is set, Run loads the file at start of Run.
	Held *HoldSet
	// Threads re-reads a PR's review threads from the host right before a
	// thread-driven dispatch so PRs resolved since scan are skipped. Nil
	// skips the re-read and dispatches on scan data.
	Threads ThreadReader
}

// Candidate is one PR considered for dispatch.
type Candidate struct {
	Repo         string
	Number       int
	PR           *scan.PR
	MainReview   *scan.MainReview
	TeamRequest  *TeamRequestTarget
	forceCatchup bool
}

// ParsePR parses an owner/repo#N flag value.
func ParsePR(s string) (string, int, error) {
	m := prFlagPattern.FindStringSubmatch(s)
	if m == nil {
		return "", 0, fmt.Errorf("invalid --pr %q", s)
	}
	n, err := strconv.Atoi(m[2])
	if err != nil {
		return "", 0, fmt.Errorf("invalid --pr %q: %w", s, err)
	}
	return m[1], n, nil
}

// Candidates builds the sorted candidate set from a scan document and --pr flags.
// An empty PRs list means every PR in the document. A --pr absent from the
// document is still returned (PR == nil) so it is never silently dropped.
func Candidates(doc scan.Document, prs []string) ([]Candidate, error) {
	byKey := make(map[string]scan.PR, len(doc.PRs))
	for _, pr := range doc.PRs {
		byKey[prKey(pr.Repo, pr.Number)] = pr
	}
	var out []Candidate
	if len(prs) == 0 {
		out = make([]Candidate, 0, len(doc.PRs))
		for i := range doc.PRs {
			pr := doc.PRs[i]
			out = append(out, Candidate{Repo: pr.Repo, Number: pr.Number, PR: &pr})
		}
	} else {
		out = make([]Candidate, 0, len(prs))
		for _, raw := range prs {
			repo, n, err := ParsePR(raw)
			if err != nil {
				return nil, err
			}
			c := Candidate{Repo: repo, Number: n}
			if pr, ok := byKey[prKey(repo, n)]; ok {
				p := pr
				c.PR = &p
			}
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Repo != out[j].Repo {
			return out[i].Repo < out[j].Repo
		}
		return out[i].Number < out[j].Number
	})
	return out, nil
}

// promptKind is the prompt a candidate gets: --ci-fix, --rebase, and
// --merge first, then a scan merge-queue-fix action, then automatic
// catch-up when enabled for approved BEHIND/DIRTY PRs with no unaddressed
// threads, then comments.
func promptKind(pr scan.PR, cfg config.Config, req Request) string {
	switch {
	case req.CIFix:
		return KindCIFix
	case req.Rebase:
		return KindRebase
	case req.Merge:
		return KindMerge
	}
	if _, ok := mergeQueueAction(pr); ok {
		return KindMergeQueueFix
	}
	if req.Job == nil && !pr.Unaddressed && autoCatchupEnabled(cfg) && pr.ReviewDecision == "APPROVED" && needsAutoCatchup(pr, cfg) {
		return autoCatchupKind(cfg)
	}
	return KindComment
}

func autoCatchupEnabled(cfg config.Config) bool {
	switch cfg.DispatchCatchupWhen {
	case config.DispatchCatchupWhenApproved, config.DispatchCatchupWhenApprovedOrThreads, config.DispatchCatchupWhenConflicts:
		return true
	}
	return false
}

func isConflicting(pr scan.PR) bool {
	return pr.MergeStateStatus == "DIRTY" || pr.Mergeable == "CONFLICTING"
}

func needsAutoCatchup(pr scan.PR, cfg config.Config) bool {
	if isConflicting(pr) {
		return true
	}
	return cfg.DispatchCatchupWhen != config.DispatchCatchupWhenConflicts && pr.MergeStateStatus == "BEHIND"
}

func autoCatchupKind(cfg config.Config) string {
	if cfg.DispatchCatchup == "merge" {
		return KindMerge
	}
	return KindRebase
}

func autoCatchupRequest(req Request, cfg config.Config) Request {
	out := req
	if cfg.DispatchCatchup == "merge" {
		out.Merge = true
	} else {
		out.Rebase = true
	}
	return out
}

func shouldFollowUpCatchup(c Candidate, cfg config.Config, req Request, item Item, dry bool) bool {
	if req.CIFix || req.Rebase || req.Merge || req.Job != nil || c.forceCatchup || c.MainReview != nil || c.TeamRequest != nil {
		return false
	}
	if c.PR == nil || !c.PR.Unaddressed || !needsAutoCatchup(*c.PR, cfg) || !autoCatchupEnabled(cfg) {
		return false
	}
	if _, ok := mergeQueueAction(*c.PR); ok {
		return false
	}
	var threadDispatched bool
	if dry {
		threadDispatched = item.Action == ActionWouldDispatch || item.Action == ActionWouldOpenTab
	} else {
		threadDispatched = recordsDispatch(item.Action)
	}
	if cfg.DispatchCatchupWhen == config.DispatchCatchupWhenApprovedOrThreads && threadDispatched {
		return true
	}
	if c.PR.ReviewDecision == "APPROVED" {
		return threadDispatched || item.Action == ActionDispatchedUnresolved || item.Action == ActionSkippedDeduped
	}
	return false
}

// Evaluate returns the skip action for a candidate, or a zero Action if eligible.
// Rebase, merge, CI-fix, and a scan merge-queue-fix action skip the
// unaddressed-comment gate. --rebase, --merge, and --ci-fix keep their own
// prompts when that action is also present. A rebase is deduped when
// dispatched_head_sha equals the current head and the PR is not behind
// (unless dispatch_catchup_when is conflicts), dirty, unknown, or mergeable
// CONFLICTING; when dispatch_catchup_retry is positive, a conflicting PR on
// the same recorded head is also deduped inside that retry window with Detail
// showing the recorded SHA and dispatch time. A merge follows the same rule
// with dispatched_merge_sha. A
// CI-fix is deduped only when dispatched_ci_fix_sha equals the current head and
// CI is not failing. A merge-queue-fix is deduped when
// dispatched_merge_queue_fix_sha equals the current head, and is not prompted
// again until the head changes. A skipped rebase or CI-fix sets Detail to the
// recorded SHA and status. A skipped merge-queue-fix sets Detail to the
// recorded SHA. Comment dedupe holds while the same unaddressed ids are
// inside dedupe_ttl and, when dedupe_scans is non-zero, under that many
// later evaluations. That hold is dispatched_unresolved, does not send, and
// sets Detail to the recorded time. force skips comment, rebase, merge, CI-fix, and
// merge-queue-fix dedupe. A PR out of the run's tab_machine scope is
// skipped_out_of_scope before any other check.
func Evaluate(c Candidate, cfg config.Config, st State, req Request, now time.Time) Item {
	var item Item
	if c.PR != nil && c.PR.OutOfScope != "" {
		item = Item{Action: ActionSkippedOutOfScope, Detail: c.PR.OutOfScope}
	} else {
		item = skipReason(c, cfg, st, req, now)
	}
	item.Repo = c.Repo
	item.Number = c.Number
	item.Kind = candidateKind(c, cfg, req)
	item.ReviewID = candidateReviewID(c)
	return item
}

func candidateKind(c Candidate, cfg config.Config, req Request) string {
	if c.TeamRequest != nil {
		return KindTeamRequest
	}
	if c.MainReview != nil {
		return KindMainReview
	}
	if c.PR == nil {
		return promptKind(scan.PR{}, cfg, req)
	}
	return promptKind(*c.PR, cfg, req)
}

func skipReason(c Candidate, cfg config.Config, st State, req Request, now time.Time) Item {
	if c.PR == nil {
		return Item{Action: ActionSkippedNotFound}
	}
	pr := *c.PR
	key := prKey(c.Repo, c.Number)
	kind := candidateKind(c, cfg, req)
	if match, ok := MatchHold(pr, cfg, req.Held); ok {
		return Item{Action: ActionSkippedHeld, Detail: match.Detail()}
	}
	switch {
	case pr.TabAmbiguous:
		return Item{Action: ActionSkippedAmbiguousTab, Detail: ambiguousTabDetail(pr, req.Doc.Warnings)}
	case kind == KindComment && !pr.Unaddressed:
		return Item{Action: ActionSkippedAddressed}
	case kind == KindMainReview && c.MainReview != nil && c.MainReview.Addressed:
		return Item{Action: ActionSkippedAddressed, Detail: mainReviewAddressedDetail(*c.MainReview)}
	case pr.IsDraft && !cfg.IncludeDrafts:
		return Item{Action: ActionSkippedDraft}
	case pr.Tab == nil && pr.TabUnknown != "":
		return Item{Action: ActionSkippedTabUnknown, Detail: "unknown tab (" + pr.TabUnknown + ")"}
	case pr.Tab == nil:
		return Item{Action: ActionSkippedNoTab}
	case pr.Tab.PaneID == nil:
		return Item{Action: ActionSkippedNoAgent}
	case !readyStatus(pr.Tab.AgentStatus):
		return Item{Action: ActionSkippedBusy}
	default:
		if action, detail := dedupeAction(st, key, pr, kind, candidateReviewID(c), req.Force, now, cfg, req.RoundDedupe); action != "" {
			return Item{Action: action, Detail: detail}
		}
		return Item{}
	}
}

func ambiguousTabDetail(pr scan.PR, warnings []string) string {
	if pr.TabAmbiguousReason != "" {
		return pr.TabAmbiguousReason
	}
	if pr.Identifier != nil && *pr.Identifier != "" {
		prefix := *pr.Identifier + ": ambiguous herdr tab label "
		for _, w := range warnings {
			if len(w) >= len(prefix) && w[:len(prefix)] == prefix {
				return w
			}
		}
	}
	return "ambiguous herdr tab"
}

// commentWindowOpen reports whether these unaddressed ids are still inside
// the dedupe window. A dedupe_scans of 0 does not expire by scan count.
// The returned time is dispatched_at.
func commentWindowOpen(st State, key string, commentIDs []string, now time.Time, ttl time.Duration, scanLimit int) (bool, string) {
	if !st.Deduped(key, commentIDs) {
		return false, ""
	}
	entry := st[key]
	at, err := time.Parse(time.RFC3339, entry.DispatchedAt)
	if err != nil {
		return false, ""
	}
	if !now.Before(at.Add(ttl)) {
		return false, ""
	}
	if scanLimit > 0 && entry.DedupeScanCount >= scanLimit {
		return false, ""
	}
	return true, entry.DispatchedAt
}

// MarkUnresolved sets Dispatch to dispatched_unresolved on pull requests
// whose unaddressed comment ids are still inside the dedupe window.
func MarkUnresolved(doc *scan.Document, st State, cfg config.Config, now time.Time) {
	if doc == nil {
		return
	}
	for i := range doc.PRs {
		pr := &doc.PRs[i]
		if !pr.Unaddressed {
			continue
		}
		open, _ := commentWindowOpen(st, prKey(pr.Repo, pr.Number), commentIDs(*pr), now, cfg.DedupeTTL, cfg.DedupeScans)
		if !open {
			continue
		}
		pr.Dispatch = ActionDispatchedUnresolved
	}
}

func dedupeDetail(st State, key string, pr scan.PR, kind string) string {
	if st == nil {
		return ""
	}
	entry := st[key]
	switch kind {
	case KindRebase:
		return fmt.Sprintf("recorded at %s, merge_state=%s", entry.DispatchedHeadSHA, pr.MergeStateStatus)
	case KindMerge:
		return fmt.Sprintf("recorded at %s, merge_state=%s", entry.DispatchedMergeSHA, pr.MergeStateStatus)
	case KindCIFix:
		return fmt.Sprintf("recorded at %s, ci_state=%s", entry.DispatchedCIFixSHA, pr.CIState)
	case KindMergeQueueFix:
		return fmt.Sprintf("recorded at %s", entry.DispatchedMergeQueueFixSHA)
	}
	return ""
}

// mergeQueueAction returns the scan merge-queue-fix action, if the PR has one.
func mergeQueueAction(pr scan.PR) (scan.Action, bool) {
	for _, action := range pr.Actions {
		if action.Name == scan.ActionMergeQueueFix {
			return action, true
		}
	}
	return scan.Action{}, false
}

func dedupeAction(st State, key string, pr scan.PR, kind, reviewID string, force bool, now time.Time, cfg config.Config, roundDedupe RoundDeduper) (string, string) {
	if force {
		return "", ""
	}
	var deduped bool
	switch kind {
	case KindMainReview:
		if dup, at := st.DedupedMainReview(key, reviewID, now, cfg.DedupeTTL); dup {
			return ActionSkippedDeduped, fmt.Sprintf("main_review %s recorded at %s", reviewID, at)
		}
		return "", ""
	case KindTeamRequest:
		return "", ""
	case KindRebase, KindMerge:
		if action, detail, bypassRound := catchupDedupe(st, key, pr, kind, now, cfg); action != "" || bypassRound {
			return action, detail
		}
	case KindCIFix:
		deduped = ciFixDeduped(st, key, pr)
	case KindMergeQueueFix:
		deduped = st.DedupedMergeQueueFix(key, pr.HeadSHA)
	default:
		if action, detail := commentDedupe(st, key, pr, now, cfg); action != "" {
			return action, detail
		}
	}
	if deduped {
		return ActionSkippedDeduped, dedupeDetail(st, key, pr, kind)
	}
	if roundDedupe != nil {
		if dup, detail := roundDedupe.Deduped(pr, kind); dup {
			return ActionSkippedDeduped, detail
		}
	}
	return "", ""
}

func catchupDedupe(st State, key string, pr scan.PR, kind string, now time.Time, cfg config.Config) (string, string, bool) {
	var shaMatched bool
	var sha string
	switch kind {
	case KindRebase:
		shaMatched = st.DedupedHead(key, pr.HeadSHA)
		sha = st[key].DispatchedHeadSHA
	case KindMerge:
		shaMatched = st.DedupedMerge(key, pr.HeadSHA)
		sha = st[key].DispatchedMergeSHA
	default:
		return "", "", false
	}
	if !rebaseIncomplete(pr, cfg) {
		if shaMatched {
			return ActionSkippedDeduped, dedupeDetail(st, key, pr, kind), false
		}
		return "", "", false
	}
	if cfg.DispatchCatchupRetry <= 0 || !isConflicting(pr) {
		return "", "", false
	}
	if !shaMatched {
		return "", "", true
	}
	atStr := st[key].catchupDispatchedAt(kind)
	at, err := time.Parse(time.RFC3339, atStr)
	if err != nil {
		return "", "", true
	}
	if now.Before(at.Add(cfg.DispatchCatchupRetry)) {
		return ActionSkippedDeduped, conflictRetryDetail(sha, atStr, pr), true
	}
	return "", "", true
}

func conflictRetryDetail(sha, at string, pr scan.PR) string {
	detail := fmt.Sprintf("recorded %s at %s, merge_state=%s", sha, at, pr.MergeStateStatus)
	if pr.MergeStateStatus != "DIRTY" && pr.Mergeable == "CONFLICTING" {
		detail += ", mergeable=" + pr.Mergeable
	}
	return detail
}

func commentDedupe(st State, key string, pr scan.PR, now time.Time, cfg config.Config) (string, string) {
	if open, at := commentWindowOpen(st, key, commentIDs(pr), now, cfg.DedupeTTL, cfg.DedupeScans); open {
		return ActionDispatchedUnresolved, fmt.Sprintf("recorded at %s", at)
	}
	return "", ""
}

// rebaseIncomplete reports whether a rebase or merge catch-up on this head
// still needs to run. DIRTY, UNKNOWN, and mergeable CONFLICTING always retry,
// and BEHIND also retries unless dispatch_catchup_when is conflicts. Any other
// merge state, including empty, is satisfied only when the recorded SHA equals
// the current head.
func rebaseIncomplete(pr scan.PR, cfg config.Config) bool {
	switch pr.MergeStateStatus {
	case "BEHIND":
		if cfg.DispatchCatchupWhen != config.DispatchCatchupWhenConflicts {
			return true
		}
		return pr.Mergeable == "CONFLICTING"
	case "DIRTY", "UNKNOWN":
		return true
	default:
		return pr.Mergeable == "CONFLICTING"
	}
}

// ciFixDeduped reports whether a prior CI-fix dispatch on this head is
// already satisfied. failing always retries. Any other CI state, including
// empty, is satisfied only when dispatched_ci_fix_sha equals the current head.
func ciFixDeduped(st State, key string, pr scan.PR) bool {
	if ciFixIncomplete(pr.CIState) {
		return false
	}
	return st.DedupedCIFix(key, pr.HeadSHA)
}

func ciFixIncomplete(status string) bool {
	return status == "failing"
}

// Run evaluates the candidate set. Dry-run does a one-shot gate.Check, never
// polls, never emits queued, and never writes state. Live send polls the gate
// one PR at a time (empty busy set must hold for settleDebouncePolls samples),
// then blocks on herdr agent prompt --wait, debounce-confirms idle/done, and
// agent-waits leftover time if the tab resumes working.
// It writes state on dispatched / dispatched_timeout, and returns ErrTimeout,
// ErrDirtyTree, ErrSettleTimeout, or ErrFailed after emitting partial
// results. A dirty dispatch checkout emits gate_unsafe for the current PR,
// without polling, and queued for the rest. A gate
// timeout emits gate_timeout for the current PR (naming the tab being
// waited on) and queued for the rest. A blocked settlement does not write
// dedupe state and stops the batch so a re-run can retry the same comment
// after the user answers.
func Run(ctx context.Context, h Herdr, store StateStore, cfg config.Config, req Request, now time.Time) (Document, error) {
	cands, err := Candidates(req.Doc, req.PRs)
	if err != nil {
		return Document{
			GeneratedAt: now.UTC().Format(time.RFC3339),
			DryRun:      cfg.DryRun,
			Results:     []Item{},
		}, err
	}
	cands = expandMainReviewCandidates(cands, cfg, req)
	return runWithCandidates(ctx, h, store, cfg, req, cands, now)
}

func runWithCandidates(ctx context.Context, h Herdr, store StateStore, cfg config.Config, req Request, cands []Candidate, now time.Time) (Document, error) {
	doc := Document{
		GeneratedAt: now.UTC().Format(time.RFC3339),
		DryRun:      cfg.DryRun,
		Results:     []Item{},
	}
	if cfg.DispatchMaxParallel > 1 {
		if cfg.GateLease != "required" {
			return doc, fmt.Errorf("%w: parallel dispatch (--parallel %d) requires gate_lease=required", ErrLeaseRequired, cfg.DispatchMaxParallel)
		}
		if key, reason := config.PrsyncLeaseHookConflict(cfg); key != "" {
			return doc, fmt.Errorf("%w: %s: %s", ErrLeaseRequired, key, reason)
		}
	}
	if req.Held == nil && cfg.DispatchHoldFile != "" {
		req.Held = LoadHoldFile(ctx, cfg.DispatchHoldFile)
	}
	if cfg.DryRun {
		doc, err := runDry(ctx, h, store, cfg, req, cands, doc, now)
		labelKinds(&doc, cands, cfg, req)
		return doc, err
	}
	doc, err := runLive(ctx, h, store, cfg, req, now, cands, doc)
	labelKinds(&doc, cands, cfg, req)
	return doc, err
}

// labelKinds sets Kind on results built outside Evaluate, such as queued,
// gate_timeout, and sent results.
func labelKinds(doc *Document, cands []Candidate, cfg config.Config, req Request) {
	kinds := make(map[string]string, len(cands))
	for _, c := range cands {
		kinds[prKey(c.Repo, c.Number)] = candidateKind(c, cfg, req)
	}
	for i := range doc.Results {
		item := &doc.Results[i]
		if item.Kind == "" {
			item.Kind = kinds[prKey(item.Repo, item.Number)]
		}
	}
}

func runDry(ctx context.Context, h Herdr, store StateStore, cfg config.Config, req Request, cands []Candidate, doc Document, now time.Time) (Document, error) {
	st, err := loadState(store)
	if err != nil {
		return doc, err
	}
	clock, _ := reqClockSleeper(req)
	reg := resolveInFlightRegistry(store, cfg, req, clock)
	budget := newTabBudget(cfg)
	for _, c := range cands {
		item := evaluateDryCandidate(ctx, reg, c, cfg, st, req, now, budget)
		doc.Results = append(doc.Results, item)
		if shouldFollowUpCatchup(c, cfg, req, item, true) {
			catchupReq := autoCatchupRequest(req, cfg)
			var follow Item
			if item.Action == ActionWouldOpenTab {
				follow = evaluateDryFollowupOpenedTab(c, cfg, st, catchupReq, now, item.Machine)
			} else {
				follow = evaluateDryCandidate(ctx, reg, c, cfg, st, catchupReq, now, budget)
			}
			doc.Results = append(doc.Results, follow)
		}
	}
	if err := annotateGate(ctx, h, cfg, req, &doc); err != nil {
		return doc, err
	}
	for _, item := range doc.Results {
		logResult(ctx, item)
	}
	return doc, nil
}

func evaluateDryCandidate(ctx context.Context, reg InFlightRegistry, c Candidate, cfg config.Config, st State, req Request, now time.Time, budget *tabBudget) Item {
	item := evaluateDry(c, cfg, st, req, now, budget)
	if item.Kind == "" {
		item.Kind = candidateKind(c, cfg, req)
	}
	if reg != nil && !nonCompetingSkip(item.Action) && item.Action != ActionSkippedNoTab {
		tabKey, paneKey := candidateTargetKeys(c)
		key := prKey(c.Repo, c.Number)
		if busy, holder, chkErr := reg.Check(ctx, key, tabKey, paneKey); chkErr == nil && busy {
			item = inFlightItem(c, key, tabKey, holder)
			item.Kind = candidateKind(c, cfg, req)
			item.ReviewID = candidateReviewID(c)
		}
	}
	return item
}

func evaluateDryFollowupOpenedTab(c Candidate, cfg config.Config, st State, catchupReq Request, now time.Time, machine string) Item {
	kind := autoCatchupKind(cfg)
	key := prKey(c.Repo, c.Number)
	if action, detail := dedupeAction(st, key, *c.PR, kind, "", catchupReq.Force, now, cfg, catchupReq.RoundDedupe); action != "" {
		return Item{Repo: c.Repo, Number: c.Number, Action: action, Kind: kind, Detail: detail}
	}
	return Item{
		Repo:           c.Repo,
		Number:         c.Number,
		Action:         ActionWouldDispatch,
		Kind:           kind,
		Machine:        machine,
		RenderedPrompt: renderPrompt(cfg, catchupReq, *c.PR),
	}
}

func runLive(ctx context.Context, h Herdr, store StateStore, cfg config.Config, req Request, now time.Time, cands []Candidate, doc Document) (Document, error) {
	runFn := dispatchLive
	if cfg.DispatchMaxParallel > 1 {
		runFn = dispatchLiveParallel
	}
	return runFn(ctx, h, store, cfg, req, now, cands, doc)
}

func dispatchLive(ctx context.Context, h Herdr, store StateStore, cfg config.Config, req Request, now time.Time, cands []Candidate, doc Document) (Document, error) {
	st, err := loadState(store)
	if err != nil {
		return doc, err
	}
	matched := MatchedTabs(req.Doc)
	ctx = WithRoundStart(ctx, now)
	clock, sleeper := reqClockSleeper(req)
	reg := resolveInFlightRegistry(store, cfg, req, clock)
	if reg != nil {
		defer func() { _ = reg.ReleaseAll(ctx) }()
	}
	timedOut := false
	budget := newTabBudget(cfg)
	for i, c := range cands {
		var step liveStep
		doc, step = dispatchCandidate(ctx, h, store, cfg, req, now, st, matched, clock, sleeper, reg, budget, cands, i, c, doc)
		timedOut = timedOut || step.timedOut
		if step.done {
			return doc, step.err
		}
		if step.item.TabID != "" && step.cand.PR != nil && step.cand.PR.Tab != nil {
			propagateOpenedTab(cands[i+1:], step.cand.Repo, step.cand.Number, *step.cand.PR.Tab)
		}
		if shouldFollowUpCatchup(step.cand, cfg, req, step.item, false) {
			catchupCand := step.cand
			catchupCand.forceCatchup = true
			catchupReq := autoCatchupRequest(req, cfg)
			var followStep liveStep
			doc, followStep = dispatchCandidate(ctx, h, store, cfg, catchupReq, now, st, matched, clock, sleeper, reg, budget, cands, i, catchupCand, doc)
			timedOut = timedOut || followStep.timedOut
			if followStep.done {
				return doc, followStep.err
			}
		}
	}
	if timedOut {
		return doc, ErrSettleTimeout
	}
	return doc, nil
}

// liveStep is the control result of one candidate. done stops the batch.
type liveStep struct {
	done     bool
	err      error
	timedOut bool
	cand     Candidate
	item     Item
}

func dispatchCandidate(ctx context.Context, h Herdr, store StateStore, cfg config.Config, req Request, now time.Time, st State, matched map[string]struct{}, clock Clock, sleeper Sleeper, reg InFlightRegistry, budget *tabBudget, cands []Candidate, i int, c Candidate, doc Document) (Document, liveStep) {
	kind := candidateKind(c, cfg, req)
	reviewID := candidateReviewID(c)
	if err := ctx.Err(); err != nil {
		failed := failItem(c, err)
		failed.Kind = kind
		failed.ReviewID = reviewID
		doc.Results = append(doc.Results, failed)
		return doc, liveStep{done: true, err: fmt.Errorf("dispatch: %w", err)}
	}
	key := prKey(c.Repo, c.Number)
	item := Evaluate(c, cfg, st, req, now)
	if nonCompetingSkip(item.Action) {
		logResult(ctx, item)
		doc.Results = append(doc.Results, item)
		if item.Action == ActionDispatchedUnresolved {
			st.NoteUnresolvedScan(key)
			if err := saveEntry(store, st, key); err != nil {
				return doc, liveStep{done: true, err: err}
			}
		}
		return doc, liveStep{cand: c, item: item}
	}
	if reg != nil {
		tabKey, paneKey := candidateTargetKeys(c)
		acquired, holder, err := reg.TryAcquire(ctx, key, tabKey, paneKey)
		if err != nil {
			failed := failItem(c, err)
			failed.Kind = kind
			failed.ReviewID = reviewID
			logResult(ctx, failed)
			doc.Results = append(doc.Results, failed)
			return doc, liveStep{done: true, err: err}
		}
		if !acquired {
			skipped := inFlightItem(c, key, tabKey, holder)
			skipped.Kind = kind
			skipped.ReviewID = reviewID
			logResult(ctx, skipped)
			doc.Results = append(doc.Results, skipped)
			return doc, liveStep{cand: c, item: skipped}
		}
		defer func() { _ = reg.Release(ctx, key) }()
		if store != nil {
			fresh, err := loadState(store)
			if err != nil {
				failed := failItem(c, err)
				failed.Kind = kind
				failed.ReviewID = reviewID
				logResult(ctx, failed)
				doc.Results = append(doc.Results, failed)
				return doc, liveStep{done: true, err: err}
			}
			st = fresh
			item = Evaluate(c, cfg, st, req, now)
		}
	}
	shouldDispatch := item.Action == ""
	if item.Action == ActionSkippedNoTab {
		if _, alt, ok := planOpen(c, cfg, st, req, now, item, budget); ok {
			shouldDispatch = true
		} else {
			item = alt
		}
	}
	if shouldDispatch {
		if refreshed, skipItem, skipped := recheckThreads(ctx, c, cfg, st, req, now); skipped {
			item = skipItem
		} else {
			c = refreshed
		}
	}
	var openedTab string
	if item.Action == ActionSkippedNoTab && shouldDispatch {
		c, item, openedTab = openIfUntabbed(ctx, cfg, st, req, now, c, item, budget)
		if openedTab != "" && reg != nil && c.PR != nil && c.PR.Tab != nil {
			_ = reg.UpdateTab(ctx, key, scan.TabKey(c.PR.Tab.Machine, c.PR.Tab.TabID), tabPaneKey(c.PR.Tab))
		}
	}
	if item.Action != "" {
		if item.Kind == "" {
			item.Kind = kind
		}
		if item.ReviewID == "" {
			item.ReviewID = reviewID
		}
		logResult(ctx, item)
		doc.Results = append(doc.Results, item)
		if item.Action == ActionDispatchedUnresolved {
			st.NoteUnresolvedScan(key)
			if err := saveEntry(store, st, key); err != nil {
				return doc, liveStep{done: true, err: err}
			}
		}
		return doc, liveStep{cand: c, item: item}
	}
	res, err := Wait(ctx, h, exemptNewPane(gateConfigForTab(cfg, c.Repo, c.PR.Tab), c.PR.Tab, openedTab), req.RunnerPane, matched, clock, sleeper)
	if res.BlockedLeaseHolder != nil {
		doc.BlockedLeaseHolder = res.BlockedLeaseHolder
	}
	if errors.Is(err, ErrTimeout) {
		item = gateTimeoutItem(c, res.Busy, req.Doc)
		item.Kind = kind
		item.ReviewID = reviewID
		logResult(ctx, item)
		doc.Results = append(doc.Results, item)
		queueRest(ctx, &doc, cands, i+1, cfg, req)
		return doc, liveStep{done: true, err: fmt.Errorf("%w: %s", ErrTimeout, item.Detail)}
	}
	if errors.Is(err, ErrDirtyTree) {
		item = Item{Repo: c.Repo, Number: c.Number, Action: ActionGateUnsafe, Kind: kind, ReviewID: reviewID, Detail: res.Reason}
		logResult(ctx, item)
		doc.Results = append(doc.Results, item)
		queueRest(ctx, &doc, cands, i+1, cfg, req)
		return doc, liveStep{done: true, err: fmt.Errorf("%w: %s", ErrDirtyTree, res.Reason)}
	}
	if err != nil {
		failed := failItem(c, err)
		failed.Kind = kind
		failed.ReviewID = reviewID
		logResult(ctx, failed)
		doc.Results = append(doc.Results, failed)
		return doc, liveStep{done: true, err: err}
	}
	sendArgs := []any{"repo", c.Repo, "number", c.Number, "pane_id", *c.PR.Tab.PaneID}
	if c.PR.Tab.Machine != "" {
		sendArgs = append(sendArgs, "machine", c.PR.Tab.Machine)
	}
	runlog.FromContext(ctx).Info("dispatch_send", sendArgs...)
	item = markOpenedTab(sendPrompt(ctx, h, cfg, c, req, clock, sleeper), openedTab)
	item.Kind = kind
	item.ReviewID = reviewID
	logResult(ctx, item)
	doc.Results = append(doc.Results, item)
	if recordsDispatch(item.Action) {
		recordDispatch(st, c, cfg, req, now)
		if err := saveEntry(store, st, prKey(c.Repo, c.Number)); err != nil {
			return doc, liveStep{done: true, err: err}
		}
	}
	if err := appendLedgerEntry(req.Ledger, c, cfg, req, item, now); err != nil {
		return doc, liveStep{done: true, err: err}
	}
	step := liveStep{timedOut: item.Action == ActionDispatchedTimeout, cand: c, item: item}
	if item.Action == ActionDispatchedBlocked {
		queueRest(ctx, &doc, cands, i+1, cfg, req)
		return doc, liveStep{done: true}
	}
	if item.Action == ActionFailed {
		if err := ctx.Err(); err != nil {
			return doc, liveStep{done: true, err: fmt.Errorf("dispatch: %w", err)}
		}
		return doc, liveStep{done: true, err: fmt.Errorf("%w: %s", ErrFailed, item.Detail)}
	}
	return doc, step
}

// tabHerdr is the herdr client for tab's machine: h for the local server,
// or req.Remote for another machine.
func tabHerdr(h Herdr, req Request, tab scan.Tab) (Herdr, error) {
	if tab.Machine == "" {
		return h, nil
	}
	if req.Remote == nil {
		return nil, fmt.Errorf("no herdr client for machine %s", tab.Machine)
	}
	return req.Remote(tab.Machine), nil
}

// gateConfig resolves the checkout of repo for the gate. The dirty-tree
// check uses it in every concurrency_cwd mode. Parallel mode also falls back
// to open_tabs_cwd for local runs outside the repo directory.
func gateConfig(cfg config.Config, repo string) config.Config {
	cfg.TargetRepo = repo
	if cfg.GateMachine() != "" {
		return cfg
	}
	if cfg.Checkout == "" {
		if dir, ok := cfg.RepoCheckout(config.LocalMachine, repo); ok {
			cfg.Checkout = dir
			return cfg
		}
		cfg.Checkout = checkoutOfRepo(repo)
	}
	if cfg.Checkout == "" && cfg.DispatchMaxParallel > 1 {
		cfg.Checkout = cfg.OpenTabCwdForRepo(config.LocalMachine, repo)
	}
	return cfg
}

func gateConfigForTab(cfg config.Config, repo string, tab *scan.Tab) config.Config {
	cfg = gateConfig(cfg, repo)
	if tab != nil && tab.PaneID != nil {
		cfg.TargetPane = *tab.PaneID
	}
	return cfg
}

func reqClockSleeper(req Request) (Clock, Sleeper) {
	clock := req.Clock
	if clock == nil {
		clock = realClock{}
	}
	sleeper := req.Sleeper
	if sleeper == nil {
		sleeper = realSleeper{}
	}
	return clock, sleeper
}

// recordsDispatch reports whether a live result writes dedupe state.
func recordsDispatch(action string) bool {
	switch action {
	case ActionDispatched, ActionDispatchedTimeout, ActionOpenedTabAndDispatched:
		return true
	}
	return false
}

func recordDispatch(st State, c Candidate, cfg config.Config, req Request, now time.Time) {
	key := prKey(c.Repo, c.Number)
	kind := candidateKind(c, cfg, req)
	switch kind {
	case KindMainReview:
		st.RecordMainReview(key, candidateReviewID(c), now)
		return
	case KindTeamRequest:
		st.RecordTeamRequest(key, c.PR.HeadSHA, now)
		return
	case KindCIFix:
		st.RecordCIFix(key, c.PR.HeadSHA, now)
	case KindRebase:
		st.RecordHead(key, c.PR.HeadSHA, now)
	case KindMerge:
		st.RecordMerge(key, c.PR.HeadSHA, now)
	case KindMergeQueueFix:
		st.RecordMergeQueueFix(key, c.PR.HeadSHA, now)
	default:
		st.Record(key, commentIDs(*c.PR), now)
	}
	if req.RoundDedupe != nil && c.PR != nil {
		req.RoundDedupe.Record(*c.PR, kind)
	}
}

func sendPrompt(ctx context.Context, h Herdr, cfg config.Config, c Candidate, req Request, clock Clock, sleeper Sleeper) Item {
	pr := *c.PR
	pane := *pr.Tab.PaneID
	item := Item{Repo: c.Repo, Number: c.Number, Machine: pr.Tab.Machine, ReviewID: candidateReviewID(c)}
	var rendered string
	switch {
	case c.MainReview != nil:
		bodyPath, err := writeMainReviewBodyFile(cfg, pr, *c.MainReview)
		if err != nil {
			item.Action = ActionFailed
			item.Detail = err.Error()
			return item
		}
		rendered = renderCandidatePrompt(cfg, req, c, bodyPath)
	case c.TeamRequest != nil:
		rendered = renderCandidatePrompt(cfg, req, c, "")
	default:
		rendered = renderPrompt(cfg, req, pr)
	}
	h, err := tabHerdr(h, req, *pr.Tab)
	if err != nil {
		item.Action = ActionFailed
		item.Detail = err.Error()
		return item
	}
	woke, err := wakeBeforePrompt(ctx, req, pr.Tab.Machine, pane)
	if err != nil {
		item.Action = ActionFailed
		item.PaneID = pane
		item.Detail = err.Error()
		return item
	}
	if woke {
		item.Woke = true
		runlog.FromContext(ctx).Info("wake", "pane_id", pane, "machine", pr.Tab.Machine)
	}
	deadline := clock.Now().Add(cfg.DispatchTimeout)
	if c.TeamRequest != nil {
		return sendTeamRequestPrompt(ctx, h, cfg, clock, sleeper, item, pane, rendered, deadline)
	}
	out := h.Prompt(ctx, pane, rendered, cfg.WaitUntil, cfg.DispatchTimeout)
	return finishAgentOutcome(ctx, h, cfg, clock, sleeper, item, pane, rendered, out, deadline)
}

func finishAgentOutcome(ctx context.Context, h Herdr, cfg config.Config, clock Clock, sleeper Sleeper, item Item, pane, rendered string, out herdr.PromptOutcome, deadline time.Time) Item {
	for {
		switch out.Status {
		case herdr.PromptStalled:
			runlog.FromContext(ctx).Info("settle",
				"pane_id", pane,
				"decision", ActionDispatchedTimeout,
				"reason", "herdr prompt stalled",
			)
			return timeoutItem(item, pane, rendered)
		case herdr.PromptMatched, herdr.PromptTimeout:
			snap, stable, err := confirmSettled(ctx, h, cfg, clock, sleeper, pane, deadline)
			if err != nil {
				item.Action = ActionFailed
				item.Detail = err.Error()
				return item
			}
			if stable {
				return dispatchedFromAgent(ctx, item, pane, rendered, snap)
			}
			remaining := deadline.Sub(clock.Now())
			if remaining <= 0 || !holdsTurn(snap.AgentStatus) {
				runlog.FromContext(ctx).Info("settle",
					"pane_id", pane,
					"decision", ActionDispatchedTimeout,
					"agent_status", snap.AgentStatus,
					"reason", "settle not stable",
				)
				return timeoutItem(item, pane, rendered)
			}
			out = h.Wait(ctx, pane, cfg.WaitUntil, remaining)
			if out.Status == herdr.PromptTimeout {
				snap, stable, err = confirmSettled(ctx, h, cfg, clock, sleeper, pane, deadline)
				if err != nil {
					item.Action = ActionFailed
					item.Detail = err.Error()
					return item
				}
				if stable {
					return dispatchedFromAgent(ctx, item, pane, rendered, snap)
				}
				runlog.FromContext(ctx).Info("settle",
					"pane_id", pane,
					"decision", ActionDispatchedTimeout,
					"agent_status", snap.AgentStatus,
					"reason", "herdr wait timeout",
				)
				return timeoutItem(item, pane, rendered)
			}
		default:
			item.Action = ActionFailed
			if out.Err != nil {
				item.Detail = out.Err.Error()
			} else {
				item.Detail = "herdr prompt failed"
			}
			return item
		}
	}
}

// confirmSettled polls agent list until a terminal status holds for
// settleDebouncePolls samples. A single idle/done from herdr --wait is
// not completion: idle between answering a blocked question and the
// agent resuming is transient.
func confirmSettled(ctx context.Context, h Herdr, cfg config.Config, clock Clock, sleeper Sleeper, pane string, deadline time.Time) (herdr.Agent, bool, error) {
	held := 0
	var last herdr.Agent
	for {
		snap, err := snapshotPane(ctx, h, pane)
		if err != nil {
			return herdr.Agent{}, false, err
		}
		last = snap
		if settleTerminal(snap.AgentStatus, cfg.WaitUntil) {
			held++
			if held >= settleDebouncePolls {
				return snap, true, nil
			}
		} else {
			return snap, false, nil
		}
		if deadline.Sub(clock.Now()) <= 0 {
			return last, false, nil
		}
		if err := sleeper.Sleep(ctx, cfg.GatePoll); err != nil {
			return last, false, fmt.Errorf("settle sleep: %w", err)
		}
	}
}

func settleTerminal(status string, until []string) bool {
	if readyStatus(status) {
		return true
	}
	return status == "blocked" && matchesUntil("blocked", until)
}

func dispatchedFromAgent(ctx context.Context, item Item, pane, rendered string, agent herdr.Agent) Item {
	status := agent.AgentStatus
	if status == "" {
		status = "idle"
	}
	item.Action = ActionDispatched
	if status == "blocked" {
		item.Action = ActionDispatchedBlocked
	}
	item.PaneID = pane
	item.RenderedPrompt = rendered
	runlog.FromContext(ctx).Info("settle",
		"pane_id", pane,
		"decision", item.Action,
		"agent_status", status,
	)
	return item
}

func timeoutItem(item Item, pane, rendered string) Item {
	item.Action = ActionDispatchedTimeout
	item.PaneID = pane
	item.RenderedPrompt = rendered
	return item
}

func holdsTurn(status string) bool {
	return status == "working" || status == "blocked"
}

func snapshotPane(ctx context.Context, h Herdr, paneID string) (herdr.Agent, error) {
	agents, err := h.AgentList(ctx)
	if err != nil {
		return herdr.Agent{}, fmt.Errorf("baseline agent list: %w", err)
	}
	if a, ok := findAgent(agents, paneID); ok {
		return a, nil
	}
	return herdr.Agent{PaneID: paneID}, nil
}

func gateTimeoutItem(c Candidate, busy []Busy, doc scan.Document) Item {
	var signal string
	if len(busy) > 0 {
		signal = busy[0].Signal
	}
	return Item{
		Repo:       c.Repo,
		Number:     c.Number,
		Action:     ActionGateTimeout,
		GateSignal: signal,
		Detail:     gateTimeoutDetail(busy, tabLabels(doc), c),
	}
}

func tabLabels(doc scan.Document) map[string]string {
	out := make(map[string]string)
	for _, pr := range doc.PRs {
		if pr.Tab != nil && pr.Tab.TabID != "" && pr.Tab.Label != "" {
			out[scan.TabKey(pr.Tab.Machine, pr.Tab.TabID)] = pr.Tab.Label
		}
	}
	return out
}

func gateTimeoutDetail(busy []Busy, labels map[string]string, c Candidate) string {
	target := prKey(c.Repo, c.Number)
	if len(busy) == 0 {
		return fmt.Sprintf("gate timeout; not dispatching %s", target)
	}
	b := busy[0]
	name := holdName(b)
	if label := labels[scan.TabKey(b.Machine, b.TabID)]; label != "" {
		name = fmt.Sprintf("%s [%s]", name, label)
	}
	if extraSignal(b) {
		return fmt.Sprintf("waiting on %s — %s %s; not dispatching %s until it clears", name, b.Signal, b.Detail, target)
	}
	if b.Status == "blocked" {
		return fmt.Sprintf("waiting on %s — blocked awaiting your input; not dispatching %s until it clears", name, target)
	}
	if b.Status != "" {
		return fmt.Sprintf("waiting on %s — %s; not dispatching %s until it clears", name, b.Status, target)
	}
	return fmt.Sprintf("waiting on %s; not dispatching %s until it clears", name, target)
}

func queueRest(ctx context.Context, doc *Document, cands []Candidate, from int, cfg config.Config, req Request) {
	for _, c := range cands[from:] {
		item := Item{
			Repo:     c.Repo,
			Number:   c.Number,
			Action:   ActionQueued,
			Kind:     candidateKind(c, cfg, req),
			ReviewID: candidateReviewID(c),
		}
		logResult(ctx, item)
		doc.Results = append(doc.Results, item)
	}
}

func propagateOpenedTab(cands []Candidate, repo string, number int, tab scan.Tab) {
	for i := range cands {
		if cands[i].Repo == repo && cands[i].Number == number && cands[i].PR != nil && cands[i].PR.Tab == nil {
			cands[i] = withTab(cands[i], tab)
		}
	}
}

func failItem(c Candidate, err error) Item {
	item := Item{Repo: c.Repo, Number: c.Number, Action: ActionFailed}
	if err != nil {
		item.Detail = err.Error()
	}
	return item
}

func logResult(ctx context.Context, item Item) {
	args := []any{"repo", item.Repo, "number", item.Number, "action", item.Action}
	if item.PaneID != "" {
		args = append(args, "pane_id", item.PaneID)
	}
	if item.Machine != "" {
		args = append(args, "machine", item.Machine)
	}
	if item.TabID != "" {
		args = append(args, "tab_id", item.TabID)
	}
	if item.Detail != "" {
		args = append(args, "detail", item.Detail)
	}
	if item.Woke {
		args = append(args, "woke", true)
	}
	runlog.FromContext(ctx).Info("result", args...)
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

type realSleeper struct{}

func (realSleeper) Sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("sleep: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}

// entryMerger saves one entry over the store's current state, so runs
// that do not share a run lock keep each other's entries.
type entryMerger interface {
	MergeEntry(key string, entry Entry) error
}

// saveEntry saves st after a change to key alone.
func saveEntry(store StateStore, st State, key string) error {
	if m, ok := store.(entryMerger); ok {
		if err := m.MergeEntry(key, st[key]); err != nil {
			return fmt.Errorf("save state: %w", err)
		}
		return nil
	}
	return saveState(store, st)
}

func saveState(store StateStore, st State) error {
	if store == nil {
		return errors.New("save state: nil store")
	}
	if err := store.Save(st); err != nil {
		return fmt.Errorf("save state: %w", err)
	}
	return nil
}

func evaluateDry(c Candidate, cfg config.Config, st State, req Request, now time.Time, budget *tabBudget) Item {
	r := Evaluate(c, cfg, st, req, now)
	if r.Action == ActionSkippedNoTab {
		return wouldOpenTab(c, cfg, st, req, now, r, budget)
	}
	if r.Action != "" {
		return r
	}
	pr := *c.PR
	r.Action = ActionWouldDispatch
	r.PaneID = *pr.Tab.PaneID
	r.Machine = pr.Tab.Machine
	r.ReviewID = candidateReviewID(c)
	bodyPath := ""
	if c.MainReview != nil {
		bodyPath = mainReviewBodyPath(cfg, pr, *c.MainReview)
	}
	r.RenderedPrompt = renderCandidatePrompt(cfg, req, c, bodyPath)
	return r
}

func renderCandidatePrompt(cfg config.Config, req Request, c Candidate, bodyPath string) string {
	pr := *c.PR
	if c.TeamRequest != nil {
		body := applyTeamRequestLeaseInstruction(c.TeamRequest.Prompt, pr, cfg)
		if cfg.PromptSuffix != "" {
			body += "\n\n" + cfg.PromptSuffix
		}
		if shouldFlattenTeamRequest(body, cfg) {
			return flattenSingleLine(body)
		}
		return body
	}
	if c.MainReview == nil {
		return renderPrompt(cfg, req, pr)
	}
	body := applyLeaseInstruction(RenderMainReview(cfg.MainReviewPromptTemplate, pr, *c.MainReview, bodyPath, cfg), pr, cfg)
	if cfg.PromptSuffix == "" {
		return body
	}
	return body + "\n\n" + cfg.PromptSuffix
}

// renderPrompt renders the prompt body, prepends dispatch_lease_instruction in
// parallel mode, and appends dispatch_prompt_suffix after a blank line when it
// is set.
func renderPrompt(cfg config.Config, req Request, pr scan.PR) string {
	body := applyLeaseInstruction(renderJobPrompt(renderPromptBody(cfg, req, pr), cfg, req, pr), pr, cfg)
	if cfg.PromptSuffix == "" {
		return body
	}
	return body + "\n\n" + cfg.PromptSuffix
}

func renderPromptBody(cfg config.Config, req Request, pr scan.PR) string {
	switch promptKind(pr, cfg, req) {
	case KindCIFix:
		return RenderHint(cfg.CIFixPromptTemplate, pr, cfg, req.Hint)
	case KindRebase:
		return RenderHint(cfg.RebasePromptTemplate, pr, cfg, req.Hint)
	case KindMerge:
		return RenderHint(cfg.MergePromptTemplate, pr, cfg, req.Hint)
	case KindMergeQueueFix:
		return renderMergeQueueFix(pr, cfg)
	}
	return RenderHint(cfg.PromptTemplate, pr, cfg, req.Hint)
}

func annotateGate(ctx context.Context, h Herdr, cfg config.Config, req Request, doc *Document) error {
	matched := MatchedTabs(req.Doc)
	type gateEntry struct {
		res        Result
		busy       string
		busySignal string
	}
	cache := make(map[string]gateEntry)
	check := func(repo, pane string) (gateEntry, error) {
		gCfg := gateConfig(cfg, repo)
		if pane != "" {
			gCfg.TargetPane = pane
		}
		key := gCfg.GateMachine() + "\x00" + repo + "\x00" + gCfg.Checkout
		if entry, ok := cache[key]; ok {
			return entry, nil
		}
		res, err := GateCheck(ctx, h, gCfg, req.RunnerPane, matched)
		if err != nil {
			return gateEntry{}, fmt.Errorf("gate: %w", err)
		}
		if res.BlockedLeaseHolder != nil && doc.BlockedLeaseHolder == nil {
			doc.BlockedLeaseHolder = res.BlockedLeaseHolder
		}
		busy, busySignal := gateBusyDetail(res.Busy)
		entry := gateEntry{res: res, busy: busy, busySignal: busySignal}
		cache[key] = entry
		return entry, nil
	}

	checked := false
	for i := range doc.Results {
		item := &doc.Results[i]
		if item.Action != ActionWouldDispatch {
			continue
		}
		checked = true
		entry, err := check(item.Repo, item.PaneID)
		if err != nil {
			return err
		}
		if entry.res.Reason != "" {
			item.Detail = entry.res.Reason
		} else if entry.busy != "" {
			item.Detail = entry.busy
			item.GateSignal = entry.busySignal
		}
	}
	if !checked {
		repo := ""
		if len(doc.Results) > 0 {
			repo = doc.Results[0].Repo
		}
		if _, err := check(repo, ""); err != nil {
			return err
		}
	}
	return nil
}

func gateBusyDetail(busy []Busy) (string, string) {
	if len(busy) == 0 {
		return "", ""
	}
	b := busy[0]
	detail := "gate currently busy: pane " + scan.TabKey(b.Machine, b.PaneID)
	if b.PaneID == "" {
		detail = "gate currently busy: " + holdName(b)
	}
	if extraSignal(b) {
		detail += fmt.Sprintf(" (%s %s)", b.Signal, b.Detail)
	}
	return detail, b.Signal
}

func loadState(store StateStore) (State, error) {
	if store == nil {
		return State{}, nil
	}
	st, err := store.Load()
	if err != nil {
		return nil, fmt.Errorf("load state: %w", err)
	}
	if st == nil {
		st = State{}
	}
	return st, nil
}

func readyStatus(status string) bool {
	return status == "idle" || status == "done"
}

func findAgent(agents []herdr.Agent, paneID string) (herdr.Agent, bool) {
	for _, a := range agents {
		if a.PaneID == paneID {
			return a, true
		}
	}
	return herdr.Agent{}, false
}

func matchesUntil(status string, until []string) bool {
	for _, tok := range until {
		if status == tok {
			return true
		}
	}
	return false
}

func commentIDs(pr scan.PR) []string {
	ids := make([]string, 0, len(pr.BlockingComments))
	for _, c := range pr.BlockingComments {
		ids = append(ids, c.CommentID)
	}
	return ids
}

func prKey(repo string, number int) string {
	return fmt.Sprintf("%s#%d", repo, number)
}
