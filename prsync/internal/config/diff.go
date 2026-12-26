package config

import (
	"maps"
	"regexp"
	"slices"
)

// DiffKeys returns the sorted canonical config file key names whose resolved
// values differ between prev and next.
func DiffKeys(prev, next Config) []string {
	var changed []string
	changed = diffCoreKeys(changed, prev, next)
	changed = diffDispatchKeys(changed, prev, next)
	changed = diffReviewAndTeamKeys(changed, prev, next)
	changed = diffCacheAndGateKeys(changed, prev, next)
	changed = diffLoopAndWaiveKeys(changed, prev, next)
	changed = diffPolicyKeys(changed, prev.Policy, next.Policy)
	slices.Sort(changed)
	return changed
}

func diffCoreKeys(out []string, a, b Config) []string {
	if !slices.Equal(a.Repos, b.Repos) {
		out = append(out, "repos")
	}
	if a.Author != b.Author {
		out = append(out, "author")
	}
	if regexpString(a.TitleIDPattern) != regexpString(b.TitleIDPattern) {
		out = append(out, "title_id_pattern")
	}
	if a.TabLabelTemplate != b.TabLabelTemplate {
		out = append(out, "tab_label_template")
	}
	if a.HerdrBin != b.HerdrBin {
		out = append(out, "herdr_bin")
	}
	if a.GHBin != b.GHBin {
		out = append(out, "gh_bin")
	}
	if a.JiraBin != b.JiraBin {
		out = append(out, "jira_bin")
	}
	if a.AgentbusBin != b.AgentbusBin {
		out = append(out, "agentbus_bin")
	}
	if !slices.Equal(a.Machines, b.Machines) {
		out = append(out, "machines")
	}
	if a.MachineTimeout != b.MachineTimeout {
		out = append(out, "machine_timeout_ms")
	}
	if a.TabMachine != b.TabMachine {
		out = append(out, "tab_machine")
	}
	if !maps.Equal(a.MachineCheckouts, b.MachineCheckouts) || !nestedStringMapEqual(a.MachineRepoCheckouts, b.MachineRepoCheckouts) {
		out = append(out, "machine_checkouts")
	}
	if !maps.Equal(a.JobMachines, b.JobMachines) {
		out = append(out, "job_machines")
	}
	if !maps.Equal(a.JobLanes, b.JobLanes) {
		out = append(out, "job_lanes")
	}
	if a.Untabbed != b.Untabbed {
		out = append(out, "untabbed")
	}
	if a.ScanInScopeOnly != b.ScanInScopeOnly {
		out = append(out, "scan_in_scope_only")
	}
	if !slices.Equal(a.SkipJobs, b.SkipJobs) {
		out = append(out, "skip_jobs")
	}
	if a.OpenMissingTabs != b.OpenMissingTabs {
		out = append(out, "open_missing_tabs")
	}
	if !maps.Equal(a.OpenTabsWorkspace, b.OpenTabsWorkspace) {
		out = append(out, "open_tabs_workspace")
	}
	if !maps.Equal(a.OpenTabsCwd, b.OpenTabsCwd) || !nestedStringMapEqual(a.OpenTabsRepoCwd, b.OpenTabsRepoCwd) {
		out = append(out, "open_tabs_cwd")
	}
	if !slices.Equal(a.OpenTabsAgent, b.OpenTabsAgent) {
		out = append(out, "open_tabs_agent")
	}
	if a.OpenTabsMaxPerRound != b.OpenTabsMaxPerRound {
		out = append(out, "open_tabs_max_per_round")
	}
	if a.OpenTabsReadyTimeout != b.OpenTabsReadyTimeout {
		out = append(out, "open_tabs_ready_timeout")
	}
	if a.StateFile != b.StateFile {
		out = append(out, "state_file")
	}
	if a.DryRun != b.DryRun {
		out = append(out, "dry_run")
	}
	return out
}

func diffDispatchKeys(out []string, a, b Config) []string {
	if a.ConcurrencyWaitOn != b.ConcurrencyWaitOn {
		out = append(out, "concurrency_wait_on")
	}
	if a.ConcurrencyIgnoreBlocked != b.ConcurrencyIgnoreBlocked {
		out = append(out, "concurrency_ignore_blocked")
	}
	if a.ConcurrencyCwd != b.ConcurrencyCwd {
		out = append(out, "concurrency_cwd")
	}
	if a.GatePoll != b.GatePoll {
		out = append(out, "gate_poll_ms")
	}
	if a.GateTimeout != b.GateTimeout {
		out = append(out, "gate_timeout_ms")
	}
	if a.PromptTemplate != b.PromptTemplate {
		out = append(out, "dispatch_prompt_template")
	}
	if a.DispatchAskInstruction != b.DispatchAskInstruction {
		out = append(out, "dispatch_ask_instruction")
	}
	if a.DispatchAskTo != b.DispatchAskTo {
		out = append(out, "dispatch_ask_to")
	}
	if a.DispatchParkMode != b.DispatchParkMode {
		out = append(out, "dispatch_park_mode")
	}
	if a.RebasePromptTemplate != b.RebasePromptTemplate {
		out = append(out, "rebase_prompt_template")
	}
	if a.MergePromptTemplate != b.MergePromptTemplate {
		out = append(out, "merge_prompt_template")
	}
	if a.CIFixPromptTemplate != b.CIFixPromptTemplate {
		out = append(out, "ci_fix_prompt_template")
	}
	if a.CIFixInbox != b.CIFixInbox {
		out = append(out, "ci_fix_inbox")
	}
	if a.DispatchCatchup != b.DispatchCatchup {
		out = append(out, "dispatch_catchup")
	}
	if a.DispatchCatchupWhen != b.DispatchCatchupWhen {
		out = append(out, "dispatch_catchup_when")
	}
	if a.DispatchCatchupRetry != b.DispatchCatchupRetry {
		out = append(out, "dispatch_catchup_retry")
	}
	if a.DispatchRerequest != b.DispatchRerequest {
		out = append(out, "dispatch_rerequest")
	}
	if a.DispatchThreads != b.DispatchThreads {
		out = append(out, "dispatch_threads")
	}
	if a.DispatchHoldFile != b.DispatchHoldFile {
		out = append(out, "dispatch_hold_file")
	}
	if a.PromptSuffix != b.PromptSuffix {
		out = append(out, "dispatch_prompt_suffix")
	}
	if a.DispatchMaxParallel != b.DispatchMaxParallel {
		out = append(out, "dispatch_max_parallel")
	}
	if a.DispatchLeaseInstruction != b.DispatchLeaseInstruction {
		out = append(out, "dispatch_lease_instruction")
	}
	if a.WakeBeforePrompt != b.WakeBeforePrompt {
		out = append(out, "wake_before_prompt")
	}
	if a.IncludeDrafts != b.IncludeDrafts {
		out = append(out, "dispatch_include_drafts")
	}
	if !slices.Equal(a.WaitUntil, b.WaitUntil) {
		out = append(out, "dispatch_wait_until")
	}
	if a.DispatchTimeout != b.DispatchTimeout {
		out = append(out, "dispatch_timeout_ms")
	}
	if a.DedupeTTL != b.DedupeTTL {
		out = append(out, "dedupe_ttl")
	}
	if a.DedupeScans != b.DedupeScans {
		out = append(out, "dedupe_scans")
	}
	if a.CommentLinkMaxChars != b.CommentLinkMaxChars {
		out = append(out, "comment_link_max_chars")
	}
	if a.CommentBodyMaxChars != b.CommentBodyMaxChars {
		out = append(out, "comment_body_max_chars")
	}
	if !regexpsEqual(a.CommentStripPatterns, b.CommentStripPatterns) {
		out = append(out, "comment_strip_patterns")
	}
	if !slices.Equal(a.CIIgnoreChecks, b.CIIgnoreChecks) {
		out = append(out, "ci_ignore_checks")
	}
	if !slices.Equal(a.CIOnlyChecks, b.CIOnlyChecks) {
		out = append(out, "ci_only_checks")
	}
	return out
}

func diffReviewAndTeamKeys(out []string, a, b Config) []string {
	if a.DispatchMainReviews != b.DispatchMainReviews {
		out = append(out, "dispatch_main_reviews")
	}
	if !slices.Equal(a.MainReviewStates, b.MainReviewStates) {
		out = append(out, "main_review_states")
	}
	if a.MainReviewComments != b.MainReviewComments {
		out = append(out, "main_review_comments")
	}
	if !slices.Equal(a.MainReviewTeams, b.MainReviewTeams) {
		out = append(out, "main_review_teams")
	}
	if !slices.Equal(a.MainReviewLogins, b.MainReviewLogins) {
		out = append(out, "main_review_logins")
	}
	if !slices.Equal(a.MainReviewLabels, b.MainReviewLabels) {
		out = append(out, "main_review_labels")
	}
	if !regexpsEqual(a.MainReviewIgnorePatterns, b.MainReviewIgnorePatterns) {
		out = append(out, "main_review_ignore_patterns")
	}
	if a.MainReviewPromptTemplate != b.MainReviewPromptTemplate {
		out = append(out, "main_review_prompt_template")
	}
	if a.TeamRequestDispatch != b.TeamRequestDispatch {
		out = append(out, "team_request_dispatch")
	}
	if !slices.Equal(a.TeamRequestTeams, b.TeamRequestTeams) {
		out = append(out, "team_request_teams")
	}
	if a.TeamRequestPromptTemplate != b.TeamRequestPromptTemplate {
		out = append(out, "team_request_prompt_template")
	}
	if a.TeamRequestOnce != b.TeamRequestOnce {
		out = append(out, "team_request_once")
	}
	if a.TeamRequestDelivery != b.TeamRequestDelivery {
		out = append(out, "team_request_delivery")
	}
	if a.TeamCover != b.TeamCover {
		out = append(out, "team_cover")
	}
	if a.TeamCoverPerTeam != b.TeamCoverPerTeam {
		out = append(out, "team_cover_per_team")
	}
	if !slices.Equal(a.TeamCoverSkipTeams, b.TeamCoverSkipTeams) {
		out = append(out, "team_cover_skip_teams")
	}
	if !slices.Equal(a.TeamCoverExcludeLogins, b.TeamCoverExcludeLogins) {
		out = append(out, "team_cover_exclude_logins")
	}
	if !slices.Equal(a.TeamCoverSignals, b.TeamCoverSignals) {
		out = append(out, "team_cover_signals")
	}
	if a.TeamCoverHistoryDays != b.TeamCoverHistoryDays {
		out = append(out, "team_cover_history_days")
	}
	if a.TeamCoverActiveDays != b.TeamCoverActiveDays {
		out = append(out, "team_cover_active_days")
	}
	if a.TeamCoverEvery != b.TeamCoverEvery {
		out = append(out, "team_cover_every")
	}
	if a.TeamCoverBatchPaths != b.TeamCoverBatchPaths {
		out = append(out, "team_cover_batch_paths")
	}
	if a.TeamCoverHistoryTTL != b.TeamCoverHistoryTTL {
		out = append(out, "team_cover_history_ttl")
	}
	if a.TeamCoverHistoryMaxStale != b.TeamCoverHistoryMaxStale {
		out = append(out, "team_cover_history_max_stale")
	}
	if a.TeamCoverHistorySlackDays != b.TeamCoverHistorySlackDays {
		out = append(out, "team_cover_history_slack_days")
	}
	if a.TeamCoverMaxCalls != b.TeamCoverMaxCalls {
		out = append(out, "team_cover_max_calls")
	}
	if a.TeamCoverRefreshMaxCalls != b.TeamCoverRefreshMaxCalls {
		out = append(out, "team_cover_refresh_max_calls")
	}
	if a.TeamCoverLoadTTL != b.TeamCoverLoadTTL {
		out = append(out, "team_cover_load_ttl")
	}
	if a.TeamCoverMembersTTL != b.TeamCoverMembersTTL {
		out = append(out, "team_cover_members_ttl")
	}
	if a.TeamCoverCodeownersTTL != b.TeamCoverCodeownersTTL {
		out = append(out, "team_cover_codeowners_ttl")
	}
	return out
}

func diffCacheAndGateKeys(out []string, a, b Config) []string {
	if a.ReviewThreadsTTL != b.ReviewThreadsTTL {
		out = append(out, "review_threads_ttl")
	}
	if a.StatusChecksTTL != b.StatusChecksTTL {
		out = append(out, "status_checks_ttl")
	}
	if a.PRViewClosedTTL != b.PRViewClosedTTL {
		out = append(out, "pr_view_closed_ttl")
	}
	if a.MergeStateRetryDelay != b.MergeStateRetryDelay {
		out = append(out, "merge_state_retry_delay")
	}
	if !slices.Equal(a.GateIgnoreProcs, b.GateIgnoreProcs) {
		out = append(out, "gate_ignore_procs")
	}
	if a.GateJobMinAge != b.GateJobMinAge {
		out = append(out, "gate_job_min_age")
	}
	if !slices.Equal(a.GateBuildTools, b.GateBuildTools) {
		out = append(out, "gate_build_tools")
	}
	if !slices.Equal(a.GateBuildToolIgnore, b.GateBuildToolIgnore) {
		out = append(out, "gate_build_tool_ignore")
	}
	if a.GatePendingQuestion != b.GatePendingQuestion {
		out = append(out, "gate_pending_question")
	}
	if a.GateLease != b.GateLease {
		out = append(out, "gate_lease")
	}
	if a.LeaseBlockedHolderAfter != b.LeaseBlockedHolderAfter {
		out = append(out, "lease_blocked_holder_after")
	}
	if !slices.Equal(a.GateExemptPanes, b.GateExemptPanes) {
		out = append(out, "gate_exempt_panes")
	}
	if !slices.Equal(a.GateExemptTabs, b.GateExemptTabs) {
		out = append(out, "gate_exempt_tabs")
	}
	return out
}

func diffLoopAndWaiveKeys(out []string, a, b Config) []string {
	if a.WaiveCommentPrefix != b.WaiveCommentPrefix {
		out = append(out, "waive_comment_prefix")
	}
	if !slices.Equal(a.WaiveAuthors, b.WaiveAuthors) {
		out = append(out, "waive_authors")
	}
	if !slices.Equal(a.WaiveChecks, b.WaiveChecks) {
		out = append(out, "waive_checks")
	}
	if !slices.Equal(a.WaiveRequireGreen, b.WaiveRequireGreen) {
		out = append(out, "waive_require_green")
	}
	if a.WaiveRepost != b.WaiveRepost {
		out = append(out, "waive_repost")
	}
	if a.WaiveMaxPerPR != b.WaiveMaxPerPR {
		out = append(out, "waive_max_per_pr")
	}
	if !slices.Equal(a.LoopPreRoundCmd, b.LoopPreRoundCmd) {
		out = append(out, "loop_pre_round_cmd")
	}
	if a.LoopPreRoundTimeout != b.LoopPreRoundTimeout {
		out = append(out, "loop_pre_round_timeout")
	}
	if a.LoopGatePause != b.LoopGatePause {
		out = append(out, "loop_gate_pause")
	}
	if a.LoopGatePauseMax != b.LoopGatePauseMax {
		out = append(out, "loop_gate_pause_max")
	}
	if a.LoopQuietPause != b.LoopQuietPause {
		out = append(out, "loop_quiet_pause")
	}
	if a.LoopRateLimitPause != b.LoopRateLimitPause {
		out = append(out, "loop_ratelimit_pause")
	}
	if a.LoopWakeAgentbusName != b.LoopWakeAgentbusName {
		out = append(out, "loop_wake_agentbus_name")
	}
	if !slices.Equal(a.LoopRoundHook, b.LoopRoundHook) {
		out = append(out, "loop_round_hook")
	}
	if a.LoopRoundHookTimeout != b.LoopRoundHookTimeout {
		out = append(out, "loop_round_hook_timeout")
	}
	if a.LoopRoundLog != b.LoopRoundLog {
		out = append(out, "loop_round_log")
	}
	if a.LoopRoundFormat != b.LoopRoundFormat {
		out = append(out, "loop_round_format")
	}
	return out
}

func diffPolicyKeys(out []string, a, b PolicyConfig) []string {
	if a.CatchUp != b.CatchUp {
		out = append(out, "policy_catch_up")
	}
	if a.Rebase != b.Rebase {
		out = append(out, "policy_rebase")
	}
	if a.NitReply != b.NitReply {
		out = append(out, "policy_nit_reply")
	}
	if a.CIFix != b.CIFix {
		out = append(out, "policy_ci_fix")
	}
	if a.QueueFix != b.QueueFix {
		out = append(out, "policy_queue_fix")
	}
	if a.BotRereview != b.BotRereview {
		out = append(out, "bot_rereview")
	}
	if a.BotRereviewLogin != b.BotRereviewLogin {
		out = append(out, "bot_rereview_login")
	}
	if a.BotRereviewBody != b.BotRereviewBody {
		out = append(out, "bot_rereview_body")
	}
	if a.DispatchConflicting != b.DispatchConflicting {
		out = append(out, "policy_dispatch_conflicting")
	}
	if a.RequireIdle != b.RequireIdle {
		out = append(out, "guard_require_idle")
	}
	if a.MaxPerRun != b.MaxPerRun {
		out = append(out, "guard_max_per_run")
	}
	if a.DailyCap != b.DailyCap {
		out = append(out, "guard_daily_cap")
	}
	if a.SkipDrafts != b.SkipDrafts {
		out = append(out, "guard_skip_drafts")
	}
	if !slices.Equal(a.HoldLabels, b.HoldLabels) {
		out = append(out, "guard_hold_labels")
	}
	if a.SkipStacked != b.SkipStacked {
		out = append(out, "guard_skip_stacked")
	}
	if !slices.Equal(a.DefaultBranches, b.DefaultBranches) {
		out = append(out, "guard_default_branches")
	}
	if a.SkipOtherMachine != b.SkipOtherMachine {
		out = append(out, "guard_skip_other_machine")
	}
	if a.GuardCommand != b.GuardCommand {
		out = append(out, "guard_command")
	}
	if !slices.Equal(a.NitReplyBots, b.NitReplyBots) {
		out = append(out, "nit_reply_bots")
	}
	if !regexpsEqual(a.NitReplyPatterns, b.NitReplyPatterns) {
		out = append(out, "nit_reply_patterns")
	}
	if a.NitReplyPromptTemplate != b.NitReplyPromptTemplate {
		out = append(out, "nit_reply_prompt_template")
	}
	if a.LedgerFile != b.LedgerFile || a.LedgerFileConfigured != b.LedgerFileConfigured {
		out = append(out, "dispatch_ledger_file")
	}
	if a.AgentBackend != b.AgentBackend {
		out = append(out, "agent_backend")
	}
	if a.AgentBackendCmd != b.AgentBackendCmd {
		out = append(out, "agent_backend_cmd")
	}
	if a.LeaseProvider != b.LeaseProvider {
		out = append(out, "lease_provider")
	}
	if a.LeaseName != b.LeaseName {
		out = append(out, "lease_name")
	}
	if a.LeaseTimeout != b.LeaseTimeout {
		out = append(out, "lease_timeout")
	}
	if a.LeaseDir != b.LeaseDir {
		out = append(out, "lease_dir")
	}
	if a.LeaseClaimCmd != b.LeaseClaimCmd {
		out = append(out, "lease_claim_cmd")
	}
	if a.LeaseReleaseCmd != b.LeaseReleaseCmd {
		out = append(out, "lease_release_cmd")
	}
	if a.FailureMarkerTemplate != b.FailureMarkerTemplate {
		out = append(out, "failure_marker_template")
	}
	return out
}

func regexpString(re *regexp.Regexp) string {
	if re == nil {
		return ""
	}
	return re.String()
}

func regexpsEqual(a, b []*regexp.Regexp) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if regexpString(a[i]) != regexpString(b[i]) {
			return false
		}
	}
	return true
}

func nestedStringMapEqual(a, b map[string]map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, av := range a {
		bv, ok := b[k]
		if !ok || !maps.Equal(av, bv) {
			return false
		}
	}
	return true
}
