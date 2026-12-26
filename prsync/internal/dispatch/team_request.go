package dispatch

import (
	"bytes"
	"context"
	"fmt"
	"sort"
	"strings"
	"text/template"
	"time"

	"github.com/chorong-sh/chorong/prsync/internal/config"
	"github.com/chorong-sh/chorong/prsync/internal/gh"
	"github.com/chorong-sh/chorong/prsync/internal/ledger"
	"github.com/chorong-sh/chorong/prsync/internal/scan"
	executor "github.com/jaeyeom/go-cmdexec"
)

// TeamRequestDecision action values emitted in TeamRequestDecision.Decision.
const (
	TeamRequestDecisionDispatch = "dispatch"
	TeamRequestDecisionDryRun   = "dry-run"
	TeamRequestDecisionSkip     = "skip"
	TeamRequestDecisionError    = "error"
)

// TeamRequestTarget carries the matched team and rendered prompt body for a
// KindTeamRequest candidate executed through Run.
type TeamRequestTarget struct {
	Team   string
	Prompt string
}

// TeamRequestTemplateData is passed to team_request_prompt_template.
type TeamRequestTemplateData struct {
	Repo       string
	Number     int
	URL        string
	Head       string
	HeadSHA    string
	Base       string
	Title      string
	State      string
	Identifier string
	Team       string
	TeamOrg    string
	TeamSlug   string
}

// GuardContext is passed to GuardRunner before dispatching a team-request prompt.
type GuardContext struct {
	PR      string
	HeadSHA string
	Kind    string
	Team    string
}

// GuardRunner runs the optional user-configured guard_command (exit 0 = allowed).
type GuardRunner interface {
	Check(ctx context.Context, command string, gctx GuardContext) (allowed bool, detail string, err error)
}

// ExecGuardRunner executes guard_command via sh -c with PRSYNC_* env vars.
type ExecGuardRunner struct {
	Exec executor.Executor
}

// Check runs command via sh -c. Exit 0 means allowed.
func (r ExecGuardRunner) Check(ctx context.Context, command string, gctx GuardContext) (bool, string, error) {
	if strings.TrimSpace(command) == "" {
		return true, "", nil
	}
	exec := r.Exec
	if exec == nil {
		exec = executor.NewBasicExecutor()
	}
	res, err := exec.Execute(ctx, executor.ToolConfig{
		Command: "sh",
		Args:    []string{"-c", command},
		Env: map[string]string{
			"PRSYNC_PR":       gctx.PR,
			"PRSYNC_HEAD_SHA": gctx.HeadSHA,
			"PRSYNC_KIND":     gctx.Kind,
			"PRSYNC_TEAM":     gctx.Team,
		},
		Timeout: 30 * time.Second,
	})
	if err != nil {
		return false, "", fmt.Errorf("guard command: %w", err)
	}
	if res.ExitCode == 0 {
		return true, "", nil
	}
	detail := strings.TrimSpace(res.Stderr)
	if detail == "" {
		detail = strings.TrimSpace(res.Output)
	}
	if detail == "" {
		detail = fmt.Sprintf("exit %d", res.ExitCode)
	}
	return false, detail, nil
}

// TeamRequestOptions configures RunTeamRequests.
type TeamRequestOptions struct {
	Doc         scan.Document
	SkipPRs     map[string]bool
	RunnerPane  string
	Force       bool
	Remote      func(machine string) Herdr
	Waker       Waker
	Opener      func(machine string) TabOpener
	Ledger      *ledger.Store
	Guard       GuardRunner
	RoundDedupe RoundDeduper
	ProcessName string
	Clock       Clock
	Sleeper     Sleeper
	Held        *HoldSet
}

// TeamRequestDecision is one open PR's evaluated team-request outcome in a round.
type TeamRequestDecision struct {
	PR       string `json:"pr"`
	Repo     string `json:"repo"`
	Number   int    `json:"number"`
	HeadSHA  string `json:"head_sha"` //nolint:tagliatelle // outbound contract
	Kind     string `json:"kind"`
	Mode     string `json:"mode"`
	Team     string `json:"team,omitempty"`
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
	PaneID   string `json:"pane_id,omitempty"` //nolint:tagliatelle // outbound contract
	Machine  string `json:"machine,omitempty"`
	TabID    string `json:"tab_id,omitempty"` //nolint:tagliatelle // outbound contract
	Outcome  string `json:"outcome,omitempty"`
	Detail   string `json:"detail,omitempty"`
	Prompt   string `json:"prompt,omitempty"`
}

// TeamRequestDocument holds the per-candidate decisions for a round.
type TeamRequestDocument struct {
	Decisions          []TeamRequestDecision
	BlockedLeaseHolder *BlockedLeaseHolder
}

// MatchTeamRequest returns the first configured org/slug team present in pr's
// pending ReviewRequests (case-insensitive). Bare slugs in ReviewRequests
// ("Team:slug") inherit the PR repository's organization.
func MatchTeamRequest(pr scan.PR, configuredTeams []string) (string, bool) {
	if len(configuredTeams) == 0 || len(pr.ReviewRequests) == 0 {
		return "", false
	}
	repoOrg, _, _ := strings.Cut(pr.Repo, "/")
	pending := make(map[string]struct{}, len(pr.ReviewRequests))
	for _, req := range pr.ReviewRequests {
		kind, value, ok := strings.Cut(req, ":")
		if !ok || kind != "Team" || value == "" {
			continue
		}
		team := value
		if !strings.Contains(value, "/") {
			if repoOrg == "" {
				continue
			}
			team = repoOrg + "/" + value
		}
		pending[strings.ToLower(team)] = struct{}{}
	}
	for _, want := range configuredTeams {
		if _, ok := pending[strings.ToLower(want)]; ok {
			return want, true
		}
	}
	return "", false
}

// RenderTeamRequestPrompt renders tmpl as a Go text/template with PR fields
// and the matched team.
func RenderTeamRequestPrompt(tmpl string, pr scan.PR, team string) (string, error) {
	parsed, err := template.New("team_request_prompt_template").Option("missingkey=error").Parse(tmpl)
	if err != nil {
		return "", fmt.Errorf("parse team_request_prompt_template: %w", err)
	}
	id := ""
	if pr.Identifier != nil {
		id = *pr.Identifier
	}
	teamOrg, teamSlug, _ := strings.Cut(team, "/")
	data := TeamRequestTemplateData{
		Repo:       pr.Repo,
		Number:     pr.Number,
		URL:        pr.URL,
		Head:       pr.Head,
		HeadSHA:    pr.HeadSHA,
		Base:       pr.Base,
		Title:      pr.Title,
		State:      gh.NormalizePRState(pr.State),
		Identifier: id,
		Team:       team,
		TeamOrg:    teamOrg,
		TeamSlug:   teamSlug,
	}
	var buf bytes.Buffer
	if err := parsed.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("execute team_request_prompt_template: %w", err)
	}
	return buf.String(), nil
}

type eligibleTeamRequest struct {
	idx    int
	pr     scan.PR
	team   string
	prompt string
}

// RunTeamRequests evaluates open PRs in opts.Doc against cfg.TeamRequest*
// settings, enforces guards and ledger dedupe, and dispatches eligible prompts
// through the standard dispatch pipeline (gate, lease, wake, parallel, ledger).
func RunTeamRequests(ctx context.Context, h Herdr, store StateStore, cfg config.Config, opts TeamRequestOptions, now time.Time) (TeamRequestDocument, error) {
	mode := cfg.TeamRequestDispatch
	if mode == "" || mode == config.PolicyOff {
		return TeamRequestDocument{}, nil
	}
	if cfg.DryRun && mode == config.PolicyAuto {
		mode = config.PolicyDryRun
	}
	dryRun := mode == config.PolicyDryRun

	if opts.Held == nil && cfg.DispatchHoldFile != "" {
		opts.Held = LoadHoldFile(ctx, cfg.DispatchHoldFile)
	}

	openPRs := sortedOpenPRs(opts.Doc.PRs)
	if len(openPRs) == 0 {
		return TeamRequestDocument{Decisions: []TeamRequestDecision{}}, nil
	}

	todayCount := 0
	if opts.Ledger != nil && cfg.Policy.DailyCap > 0 {
		var err error
		todayCount, err = opts.Ledger.CountToday(now)
		if err != nil {
			return TeamRequestDocument{}, fmt.Errorf("count daily dispatches: %w", err)
		}
	}

	skipDrafts := cfg.Policy.SkipDrafts && !cfg.IncludeDrafts
	decisions := make([]TeamRequestDecision, len(openPRs))
	var eligible []eligibleTeamRequest

	for i, pr := range openPRs {
		dec, cand, err := evaluateTeamRequestCandidate(ctx, cfg, opts, pr, mode, dryRun, skipDrafts, todayCount, len(eligible))
		if err != nil {
			return TeamRequestDocument{Decisions: decisions}, err
		}
		decisions[i] = dec
		if cand != nil {
			cand.idx = i
			eligible = append(eligible, *cand)
		}
	}

	out := TeamRequestDocument{Decisions: decisions}
	if len(eligible) == 0 {
		return out, nil
	}

	subCfg := cfg
	subCfg.DryRun = dryRun
	subCfg.IncludeDrafts = !skipDrafts

	cands := make([]Candidate, len(eligible))
	for i, e := range eligible {
		prCopy := e.pr
		cands[i] = Candidate{
			Repo:        e.pr.Repo,
			Number:      e.pr.Number,
			PR:          &prCopy,
			TeamRequest: &TeamRequestTarget{Team: e.team, Prompt: e.prompt},
		}
	}
	subReq := Request{
		Doc:         opts.Doc,
		RunnerPane:  opts.RunnerPane,
		Force:       opts.Force,
		Remote:      opts.Remote,
		Waker:       opts.Waker,
		Opener:      opts.Opener,
		Ledger:      opts.Ledger,
		RoundDedupe: opts.RoundDedupe,
		ProcessName: opts.ProcessName,
		Clock:       opts.Clock,
		Sleeper:     opts.Sleeper,
		Held:        opts.Held,
	}
	subDoc, runErr := runWithCandidates(ctx, h, store, subCfg, subReq, cands, now)
	out.BlockedLeaseHolder = subDoc.BlockedLeaseHolder
	applyTeamRequestDispatchResults(out.Decisions, eligible, subDoc.Results)
	return out, runErr
}

func sortedOpenPRs(prs []scan.PR) []scan.PR {
	out := make([]scan.PR, 0, len(prs))
	for _, pr := range prs {
		if pr.State != "" && pr.State != "open" {
			continue
		}
		out = append(out, pr)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Repo != out[j].Repo {
			return out[i].Repo < out[j].Repo
		}
		return out[i].Number < out[j].Number
	})
	return out
}

func evaluateTeamRequestCandidate(
	ctx context.Context,
	cfg config.Config,
	opts TeamRequestOptions,
	pr scan.PR,
	mode string,
	dryRun bool,
	skipDrafts bool,
	todayCount int,
	eligibleCount int,
) (TeamRequestDecision, *eligibleTeamRequest, error) {
	prID := prKey(pr.Repo, pr.Number)
	dec := TeamRequestDecision{
		PR:      prID,
		Repo:    pr.Repo,
		Number:  pr.Number,
		HeadSHA: pr.HeadSHA,
		Kind:    KindTeamRequest,
		Mode:    mode,
	}

	team, matched := MatchTeamRequest(pr, cfg.TeamRequestTeams)
	if !matched {
		dec.Decision = TeamRequestDecisionSkip
		dec.Reason = "no_team_request"
		return dec, nil, nil
	}
	dec.Team = team

	if reason, detail, skip := checkTeamRequestStaticGuards(cfg, opts, pr, prID, skipDrafts); skip {
		dec.Decision = TeamRequestDecisionSkip
		dec.Reason = reason
		dec.Detail = detail
		return dec, nil, nil
	}
	if reason, detail, skip, err := checkTeamRequestDedupe(cfg, opts, pr, prID); err != nil || skip {
		dec.Decision = TeamRequestDecisionSkip
		dec.Reason = reason
		dec.Detail = detail
		return dec, nil, err
	}
	if reason, detail, skip := checkTeamRequestTabReady(cfg, opts.Doc.Warnings, pr); skip {
		dec.Decision = TeamRequestDecisionSkip
		dec.Reason = reason
		dec.Detail = detail
		return dec, nil, nil
	}
	if cfg.Policy.DailyCap > 0 {
		projected := todayCount
		if !dryRun {
			projected += eligibleCount
		}
		if projected >= cfg.Policy.DailyCap {
			dec.Decision = TeamRequestDecisionSkip
			dec.Reason = "daily_cap"
			return dec, nil, nil
		}
	}

	prompt, err := RenderTeamRequestPrompt(cfg.TeamRequestPromptTemplate, pr, team)
	if err != nil {
		dec.Decision = TeamRequestDecisionError
		dec.Reason = "render_failed"
		dec.Outcome = ledger.OutcomeFailed
		dec.Detail = err.Error()
		return dec, nil, nil
	}
	if cfg.Policy.GuardCommand != "" && opts.Guard != nil {
		allowed, detail, gerr := opts.Guard.Check(ctx, cfg.Policy.GuardCommand, GuardContext{
			PR:      prID,
			HeadSHA: pr.HeadSHA,
			Kind:    KindTeamRequest,
			Team:    team,
		})
		if gerr != nil {
			return dec, nil, gerr
		}
		if !allowed {
			dec.Decision = TeamRequestDecisionSkip
			dec.Reason = "guard_command_failed"
			dec.Detail = detail
			return dec, nil, nil
		}
	}

	return dec, &eligibleTeamRequest{pr: pr, team: team, prompt: prompt}, nil
}

func checkTeamRequestStaticGuards(cfg config.Config, opts TeamRequestOptions, pr scan.PR, prID string, skipDrafts bool) (string, string, bool) {
	if pr.OutOfScope != "" {
		return "out_of_scope", pr.OutOfScope, true
	}
	if match, held := MatchHold(pr, cfg, opts.Held); held {
		return "held", match.Detail(), true
	}
	if pr.IsDraft && skipDrafts {
		return "draft", "", true
	}
	if cfg.Policy.SkipStacked && scan.IsStacked(pr, cfg.Policy.DefaultBranches) {
		return "stacked_pr", "", true
	}
	if cfg.Policy.SkipOtherMachine && cfg.TabMachine == "" && pr.Tab != nil && pr.Tab.Machine != "" && pr.Tab.Machine != config.LocalMachine {
		return "other_machine:" + pr.Tab.Machine, "", true
	}
	if opts.SkipPRs[prID] {
		return "already_dispatched_this_round", "dispatched earlier this round", true
	}
	return "", "", false
}

func checkTeamRequestDedupe(cfg config.Config, opts TeamRequestOptions, pr scan.PR, prID string) (string, string, bool, error) {
	if opts.Force {
		return "", "", false, nil
	}
	if cfg.TeamRequestOnce == config.TeamRequestOncePR {
		if opts.Ledger == nil {
			return "", "", false, nil
		}
		already, err := opts.Ledger.HasDispatchedPR(prID, KindTeamRequest)
		if err != nil {
			return "", "", false, fmt.Errorf("check ledger: %w", err)
		}
		if already {
			return "already_sent_for_pr", "", true, nil
		}
		return "", "", false, nil
	}
	if pr.HeadSHA == "" {
		return "missing_head_sha", "", true, nil
	}
	if opts.Ledger == nil {
		return "", "", false, nil
	}
	already, err := opts.Ledger.HasDispatched(prID, pr.HeadSHA, KindTeamRequest)
	if err != nil {
		return "", "", false, fmt.Errorf("check ledger: %w", err)
	}
	if already {
		return "already_sent_for_head", "head=" + pr.HeadSHA, true, nil
	}
	return "", "", false, nil
}

func checkTeamRequestTabReady(cfg config.Config, warnings []string, pr scan.PR) (string, string, bool) {
	switch {
	case pr.TabAmbiguous:
		return "ambiguous_tab", ambiguousTabDetail(pr, warnings), true
	case pr.Tab == nil && pr.TabUnknown != "":
		return "tab_unknown", "unknown tab (" + pr.TabUnknown + ")", true
	case pr.Tab == nil && !cfg.OpenMissingTabs:
		return "no_tab", "", true
	case pr.Tab != nil && pr.Tab.PaneID == nil:
		return "no_agent", "", true
	case pr.Tab != nil && !readyStatus(pr.Tab.AgentStatus):
		return "busy", "", true
	default:
		return "", "", false
	}
}

func applyTeamRequestDispatchResults(decisions []TeamRequestDecision, eligible []eligibleTeamRequest, results []Item) {
	for i, e := range eligible {
		if i < len(results) {
			decisions[e.idx] = teamRequestDecisionFromItem(decisions[e.idx], results[i])
			continue
		}
		d := decisions[e.idx]
		d.Decision = TeamRequestDecisionSkip
		d.Reason = ActionQueued
		decisions[e.idx] = d
	}
}

func teamRequestDecisionFromItem(base TeamRequestDecision, item Item) TeamRequestDecision {
	base.PaneID = item.PaneID
	base.Machine = item.Machine
	base.TabID = item.TabID
	base.Detail = item.Detail
	base.Prompt = item.RenderedPrompt

	switch item.Action {
	case ActionDispatched, ActionOpenedTabAndDispatched:
		base.Decision = TeamRequestDecisionDispatch
		base.Outcome = ledger.OutcomeDispatched
	case ActionDispatchedTimeout:
		base.Decision = TeamRequestDecisionDispatch
		base.Outcome = ledger.OutcomeTimeout
	case ActionDispatchedBlocked:
		base.Decision = TeamRequestDecisionDispatch
		base.Outcome = ledger.OutcomeBlocked
	case ActionWouldDispatch, ActionWouldOpenTab:
		base.Decision = TeamRequestDecisionDryRun
		base.Outcome = ledger.OutcomeDryRun
	case ActionFailed:
		base.Decision = TeamRequestDecisionError
		base.Reason = "send_failed"
		base.Outcome = ledger.OutcomeFailed
	case ActionOpenTabFailed:
		base.Decision = TeamRequestDecisionError
		base.Reason = "open_tab_failed"
		base.Outcome = ledger.OutcomeFailed
	case ActionRefusedTypedOnly:
		base.Decision = TeamRequestDecisionError
		base.Reason = ActionRefusedTypedOnly
		base.Outcome = ledger.OutcomeRefusedTypedOnly
	case ActionNoSkillStart:
		base.Decision = TeamRequestDecisionError
		base.Reason = ActionNoSkillStart
		base.Outcome = ledger.OutcomeNoSkillStart
	default:
		base.Decision = TeamRequestDecisionSkip
		base.Reason = teamRequestSkipReason(item.Action)
	}
	return base
}

func teamRequestSkipReason(action string) string {
	switch action {
	case ActionSkippedNoTab:
		return "no_tab"
	case ActionSkippedTabUnknown:
		return "tab_unknown"
	case ActionSkippedAmbiguousTab:
		return "ambiguous_tab"
	case ActionSkippedNoAgent:
		return "no_agent"
	case ActionSkippedBusy:
		return "busy"
	case ActionSkippedInFlight:
		return "in_flight"
	case ActionSkippedOpenTabCap:
		return "open_tab_cap"
	case ActionSkippedHeld:
		return "held"
	case ActionSkippedDraft:
		return "draft"
	case ActionSkippedOutOfScope:
		return "out_of_scope"
	case ActionGateTimeout:
		return "gate_timeout"
	case ActionGateUnsafe:
		return "gate_unsafe"
	case ActionQueued:
		return "queued"
	default:
		return strings.TrimPrefix(action, "skipped_")
	}
}
