# prsync reference

The short guide is [the prsync README](../README.md).

## Commands

```text
prsync scan     [--config PATH] [--repo owner/repo ...] [--json] [--in-scope] [--emit-jobs] [--tab-machine M] [--untabbed include|exclude] [--skip JOB ...]
prsync tabs     --orphans [--config PATH] [--json] [--stdin] [--close-merged] [--go] [--force] [--tab-machine M]
prsync dispatch [--config PATH] [--pr owner/repo#N ...] [--all] [--go] [--rebase] [--merge] [--ci-fix] [--hint TEXT] [--from-inbox] [--prompt-suffix TEXT] [--force] [--stdin] [--open-tabs] [--parallel N] [--job ID] [--runner NAME] [--tab-machine M] [--untabbed include|exclude] [--skip JOB ...]
prsync loop     [--config PATH] [--max-rounds N] [--pause D] [--parallel N] [--dry-run] [--ensure]
prsync maintain [--config PATH] [--pr owner/repo#N ...] [--json] [--force] [--stdin]
prsync ledger   [--config PATH] [--pr owner/repo#N] [--kind KIND] [--head SHA] [--limit N] [--json]
prsync comment  [--config PATH] [--pr owner/repo#N ...] [--all] [--go] [--stdin] [--allow-duplicate] [--repost-waives] [--body TEXT]
prsync gate     [--config PATH] [--tab-machine M]
prsync logs     [--path]
prsync version  [--json]
prsync update   [--check] [--ref REF] [--json]
prsync doctor   [--config PATH] [--json] [--offline]
prsync skill    [install|uninstall|status] [--agent A] [--scope S] [--dir D] [--dry-run] [--force] [--json]
```

| Flag | Commands | Effect |
|------|----------|--------|
| `--log-level LEVEL` | all except `logs` | `debug` / `info` / `warn` / `error`. Default `info`. Also `PRSYNC_LOG`. JSONL under `$XDG_STATE_HOME/prsync/`; stdout is unchanged |
| `--config PATH` | scan, tabs, dispatch, loop, maintain, ledger, comment, gate, doctor | Use this file (must exist) |
| `--repo owner/repo` | scan | Repeatable; replaces `repos` entirely |
| `--json` | scan, tabs | Accepted no-op (stdout is always JSON) |
| `--in-scope` | scan | Leave PRs marked `out_of_scope` out of the output. Overrides `scan_in_scope_only`. See [One watcher per machine](multi-machine.md#one-watcher-per-machine) |
| `--orphans` | tabs | Required; report live-agent tabs with no open/draft PR |
| `--close-merged` | tabs | Close ~merged~-bucket orphan tabs (default is dry-run) |
| `--pr owner/repo#N` | dispatch, comment | Repeatable. `dispatch` fetches only these PRs; `comment` limits candidates in the scan |
| `--all` | dispatch, comment | Every PR in the scan document (default when no `--pr`) |
| `--go` | dispatch, comment, tabs | Live send / close (default is dry-run) |
| `--rebase` | dispatch | Rebase-in-place prompt (push with `--force-with-lease`); skips the unaddressed-comment gate. Refused when the prompt suffix asks for a merge or no force-push (see [dispatch](#dispatch)) |
| `--merge` | dispatch | Merge catch-up prompt: merge `origin/{base}` and push normally; skips the unaddressed-comment gate. Mutually exclusive with `--rebase` |
| `--ci-fix` | dispatch | CI-fix prompt; skips the unaddressed-comment gate. Mutually exclusive with `--rebase` and `--merge` |
| `--hint TEXT` | dispatch | Non-authoritative CI failure hint (requires `--ci-fix`). The agent must verify it |
| `--from-inbox` | dispatch | Process CI-fix hint JSON requests from `ci_fix_inbox` (requires `--ci-fix`); gated by `policy_ci_fix` and ledger dedupe |
| `--prompt-suffix TEXT` | dispatch | Append TEXT after a blank line to every prompt. Overrides `dispatch_prompt_suffix` for this run |
| `--force` | dispatch, tabs | dispatch: re-dispatch even if dedupe would skip. tabs: allow `--close-merged` when every orphan is `no_pr` or `unknown` |
| `--stdin` | tabs, dispatch, comment | Read a scan document from a pipe or redirected file. Absent a document: tabs self-resolve; comment and bare dispatch self-scan; `dispatch --pr` fetches those PRs |
| `--body TEXT` | comment | Comment body to post (required unless `--repost-waives` is set) |
| `--allow-duplicate` | comment | Post even if the same `(repo, number, head_sha, body)` was already recorded |
| `--repost-waives` | comment | Re-post byte-identical waive comments for `base-only` stale waives when waived checks fail (requires `waive_repost=true` and non-empty `waive_checks`) |
| `--path` | logs | Print the run-log file path as JSON instead of dumping the file |
| `--tab-machine M` | scan, dispatch, tabs, gate | Scope the run to PRs whose tab is on `M`: `local` or one of `machines`. `gate` (and dispatch's gate) then checks ~M~'s checkout and agents. Overrides `tab_machine`. See [One watcher per machine](multi-machine.md#one-watcher-per-machine) |
| `--untabbed include` / `exclude` | scan, dispatch | Whether PRs with no tab belong to this run. Overrides `untabbed` |
| `--skip JOB` | scan, dispatch | Repeatable. Skip a machine-wide job this run (`team-cover`). Overrides `skip_jobs` |
| `--emit-jobs` | scan | Write agentbus job specs instead of the scan document. See [scan --emit-jobs](jobs.md#scan---emit-jobs) |
| `--job ID` | dispatch | Run one agentbus job, live, and report it with `agentbus jobs done` or `fail`. See [dispatch --job](jobs.md#dispatch---job) |
| `--runner NAME` | dispatch | The job's runner for the report (requires `--job`). Default `$JOB_RUNNER` |
| `--open-tabs` | dispatch | Open a herdr tab and start an agent for an in-scope PR with no tab. Overrides `open_missing_tabs`. See [Opening tabs for untabbed PRs](multi-machine.md#opening-tabs-for-untabbed-prs) |
| `--parallel N` | dispatch, loop | Run up to `N` PR dispatches concurrently (`>= 1`). Values `> 1` require `gate_lease=required`. Overrides `dispatch_max_parallel` |
| `--max-rounds N` | loop | Stop cleanly after `N` scan+dispatch rounds (`0` runs until `SIGTERM`/~SIGINT~) |
| `--pause D` | loop | Go duration to wait between rounds (default `0` starts the next scan immediately) |
| `--dry-run` | loop | Run rounds in dry-run mode without sending prompts (by default `loop` runs live) |
| `--ensure` | loop | Idempotent watchdog check: exit 0 if heartbeat is fresh (`<= 10m`) and PID alive, else start `loop` detached |

Usage errors (exit 2): `--pr` with `--all`; any two of `--rebase`,
`--merge`, and `--ci-fix`; `--rebase` with a prompt suffix that asks for
a merge or no force-push (`--force` does not bypass it);
`--hint` without `--ci-fix`; `--from-inbox` without `--ci-fix` or with `--hint`; `--go` on `tabs` without `--close-merged`;
a `--tab-machine` that is neither `local` nor in `machines`; an
`--untabbed` other than `include` or `exclude`; an unknown `--skip` job;
`--job` with `--pr`, `--all`, a prompt-mode flag, `--hint`, `--from-inbox`, `--force`,
`--stdin`, or `--parallel`; `--runner` without `--job`; `--parallel < 1`;
`--parallel > 1` without `gate_lease=required`; negative `--max-rounds` or
`--pause`; neither `--body` nor
`--repost-waives` on `comment`; `--repost-waives` with `--body` or
`--allow-duplicate`.

`--go` always sends (or, with `--close-merged`, closes). `dry_run=false`
in the config also sends / closes without `--go` (for cron); `tabs`
still needs `--close-merged` to close anything.

`--stdin` reads a scan document only from a FIFO or regular file (a
pipe or redirected file). Sockets, TTYs, and other non-file stdin are
ignored so they cannot hang. Decode errors are fatal. Without a
stdin document, `comment` always self-scans. `dispatch` self-scans for
`--all` and when no `--pr` is given. A scan lists open PRs without
`statusCheckRollup` or `latestReviews`, then loads each rollup with its
own `gh pr view`. The list request also asks for `state`, a scalar on
each pull request already loaded, so that adds no GraphQL node.
`dispatch --pr` fetches each named PR with one `gh pr view` that
includes `state` and the rollup fields, loads review threads for
those PRs only, and matches herdr tabs as a full scan does.

```bash
prsync scan --config ./prsync.config | prsync dispatch --stdin --config ./prsync.config
prsync scan --config ./prsync.config | prsync comment --stdin --body "please retry" --config ./prsync.config
```

## Configuration

Search order (first existing file wins):

1. `--config PATH` (missing file → exit 2)
2. `./prsync.config` (cwd; honors `BUILD_WORKING_DIRECTORY` under `bazel run`)
3. `$HOME/.config/prsync/prsync.config`

If none exist, built-in defaults are used. That is not an error.

The file is `KEY=VALUE`, one assignment per line. Blank lines and `#`
comment lines are ignored. Inline comments (`key=value # comment`) are
not supported. Unknown keys are ignored. The parser does not `source`
the file.

`*_ms` keys are integers in milliseconds (`2000` is 2s, not 2µs).
`true` / `false` / `1` / `0` are accepted for booleans. `state_file`,
`gh_bin`, `herdr_bin`, `jira_bin`, and `@/path` values (prompt templates,
`comment_strip_patterns`, and `team_cover_exclude_logins`) expand a leading tilde.
Environment variables are not expanded.

### Keys

| Key                             | Default                                                                                                                                                                                                                                      | Notes                                                                                                                                                           |
|---------------------------------|----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|-----------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `repos`                         | empty                                                                                                                                                                                                                                        | Space-separated `owner/repo`. Empty = auto-discover from open PRs.                                                                                              |
| `author`                        | empty                                                                                                                                                                                                                                        | GitHub login. Empty = `gh api user --jq .login`.                                                                                                                |
| `title_id_pattern`              | `[A-Z]+-[0-9]+`                                                                                                                                                                                                                              | First match in the PR title is the identifier.                                                                                                                  |
| `tab_label_template`            | `{id}`                                                                                                                                                                                                                                       | Herdr tab label after substituting `{id}`. Exact, case-sensitive.                                                                                               |
| `herdr_bin`                     | `herdr`                                                                                                                                                                                                                                      | herdr executable.                                                                                                                                               |
| `machines`                      | empty                                                                                                                                                                                                                                        | Saved herdr machines to search besides this one; empty means local only. See [details](multi-machine.md#machines).                                    |
| `machine_timeout_ms`            | `5000`                                                                                                                                                                                                                                       | Bound for each herdr call to one of `machines`, except `agent prompt` and `agent wait`, which use `dispatch_timeout_ms`.                                        |
| `tab_machine`                   | empty                                                                                                                                                                                                                                        | Limit scan, dispatch, and tabs to PRs whose tab is on this machine. See [details](multi-machine.md#tabmachine).                                      |
| `machine_checkouts`             | empty                                                                                                                                                                                                                                        | Each other machine's checkout, as `machine=/path` (default) or `machine:owner/repo=/path` (per-repository), for the remote gate and `open_missing_tabs`. See [details](multi-machine.md#machinecheckouts).                            |
| `job_machines`                  | empty                                                                                                                                                                                                                                        | Queue names for `scan --emit-jobs`, as `machine=name`; a plain value names `local`. See [details](jobs.md#affinity).                                  |
| `job_lanes`                     | empty                                                                                                                                                                                                                                        | Lane labels for `scan --emit-jobs`, as `label=machine`. See [details](jobs.md#affinity).                                                              |
| `untabbed`                      | empty                                                                                                                                                                                                                                        | Whether a scoped run includes PRs that have no tab. See [details](multi-machine.md#untabbed).                                                         |
| `scan_in_scope_only`            | `false`                                                                                                                                                                                                                                      | When `true`, `scan` leaves PRs marked `out_of_scope` out of its output, as `--in-scope` does. `--in-scope=false` overrides it.                                  |
| `review_threads_ttl`            | `6h`                                                                                                                                                                                                                                         | How long review threads are reused while the PR head is unchanged. See [details](internals.md#reviewthreadsttl).                                    |
| `status_checks_ttl`             | `6h`                                                                                                                                                                                                                                         | How long a settled status-check rollup is reused while the PR head is unchanged. See [details](internals.md#statuschecksttl).                       |
| `merge_state_retry_delay`       | `5s`                                                                                                                                                                                                                                         | Wait before retrying a single-PR view once when `mergeable` or `mergeStateStatus` is still `UNKNOWN` after re-fetching a search result (`0s` retries without waiting). |
| `pr_view_closed_ttl`            | `24h`                                                                                                                                                                                                                                        | How long a closed PR's state is reused for a `#N` tab. See [details](internals.md#prviewclosedttl).                                                |
| `skip_jobs`                     | empty                                                                                                                                                                                                                                        | Comma-separated jobs this run skips; the only name is `team-cover`. See [details](internals.md#skipjobs).                                            |
| `open_missing_tabs`             | `false`                                                                                                                                                                                                                                      | When true, dispatch opens a tab for an in-scope PR that has none. See [details](multi-machine.md#openmissingtabs).                                  |
| `open_tabs_workspace`           | empty                                                                                                                                                                                                                                        | Workspace label or id for a tab this run opens. See [details](multi-machine.md#opentabsworkspace).                                                  |
| `open_tabs_cwd`                 | empty                                                                                                                                                                                                                                        | Comma-separated absolute paths: `/path` (local default), `machine=/path`, `owner/repo=/path` (local per-repository), or `machine:owner/repo=/path`. Used by `open_missing_tabs` and the gate; falls back to `machine_checkouts`, then (locally) the checkout of the PR's repo.            |
| `open_tabs_agent`               | `claude`                                                                                                                                                                                                                                     | The herdr agent kind to start, then its arguments, space-separated.                                                                                             |
| `open_tabs_max_per_round`       | `2`                                                                                                                                                                                                                                          | Most tabs one dispatch run opens. `0` opens none.                                                                                                               |
| `open_tabs_ready_timeout`       | `90s`                                                                                                                                                                                                                                        | Go duration for starting the agent and waiting until herdr reports it `idle`.                                                                                   |
| `gh_bin`                        | `$GH_BIN`, else `gh`                                                                                                                                                                                                                         | gh executable. Set it (or `GH_BIN`) to a rate limiter such as `gh-throttle`; see [Running gh through a rate limiter](#running-gh-through-a-rate-limiter).     |
| `jira_bin`                      | `jira`                                                                                                                                                                                                                                       | jira executable. Used only for `jira issue view` after a live close.                                                                                            |
| `concurrency_wait_on`           | `any`                                                                                                                                                                                                                                        | `any` ` every `working` or `blocked` agent; `managed` ` those on tabs matched in this scan (`managed` runs a scan).                                             |
| `concurrency_ignore_blocked`    | `false`                                                                                                                                                                                                                                      | When `true`, a `blocked` status alone does not hold the gate. By default a `blocked` agent holds it, with signal `blocked` and detail `blocked awaiting input`. |
| `concurrency_cwd`               | `any`                                                                                                                                                                                                                                        | `checkout` counts an agent only inside the repo being dispatched. See [details](gate.md#concurrencycwd).                                             |
| `gate_poll_ms`                  | `2000`                                                                                                                                                                                                                                       | Poll interval for the concurrency gate and post-send settle.                                                                                                    |
| `gate_timeout_ms`               | `1800000`                                                                                                                                                                                                                                    | Live dispatch gives up waiting on the gate after this many ms (`gate_timeout`, exit 4).                                                                         |
| `gate_ignore_procs`             | MCP and language servers, `caffeinate`, status-line commands (`statusline`, `status-line`, `claude-hud`), Claude Code sandbox bridges (`claude-http-`, `*UNIX-LISTEN:**claude-**.sock*`); full list in [Process patterns](gate.md#process-patterns) | Helper processes that are not a background job; setting this replaces the defaults. See [details](gate.md#gateignoreprocs).                         |
| `gate_job_min_age`              | `10s`                                                                                                                                                                                                                                        | A child younger than this (a Go duration such as `30s` or `2m`) is not a `background-job`.                                                                      |
| `gate_build_tools`              | `bazel,bazelisk,make,go,cargo,gradle,npm,pnpm`                                                                                                                                                                                               | Build-tool names that hold the checkout while they run there. See [details](gate.md#gatebuildtools).                                                |
| `gate_build_tool_ignore`        | `*--workspace_directory=*,**A-server.jar**,*--server*`                                                                                                                                                                                         | Patterns, matched like `gate_ignore_procs`, for build processes that never count: long-lived build servers that keep the workspace path in `argv` while idle.   |
| `gate_pending_question`         | `decide`                                                                                                                                                                                                                                     | `decide` holds a tab while one of its items is answered or newly open. See [details](gate.md#gatependingquestion).                                  |
| `gate_lease`                    | `auto`                                                                                                                                                                                                                                       | How the gate reads the agentbus workdir lease: `auto`, `required`, or `off`. See [details](gate.md#gatelease).                                       |
| `lease_blocked_holder_after`    | `10m`                                                                                                                                                                                                                                        | Duration a lease holder's agent may remain `blocked` before `gate`, `loop`, and `doctor` report it (`0` disables). Never takes the lease over.       |
| `gate_exempt_panes`             | empty                                                                                                                                                                                                                                        | Comma-separated pane-id globs (`w3:p2`) the gate never waits on.                                                                                                |
| `gate_exempt_tabs`              | empty                                                                                                                                                                                                                                        | Comma-separated tab-label globs (`pm*,merger`) the gate never waits on: coordinator tabs that never touch the checkout.                                         |
| `dispatch_timeout_ms`           | `1800000`                                                                                                                                                                                                                                    | Bound for `herdr agent prompt --wait` (and leftover `herdr agent wait`). Still `working`/~blocked~ → `dispatched_timeout` (exit 4).                             |
| `dispatch_max_parallel`         | `1`                                                                                                                                                                                                                                          | Concurrent PR tabs during `dispatch --go` (and `loop`). Values `> 1` require `gate_lease=required` and refuse when `lease_provider != off` (or `lease_claim_cmd`/`lease_release_cmd` is set). See [Parallel dispatch](gate.md#parallel-dispatch). |
| `dispatch_lease_instruction`    | agentbus lease claim/release                                                                                                                                                                                                                 | Instruction prepended to every prompt when `dispatch_max_parallel > 1` (`{number}`, `{head}`, `{base}` etc. substituted): safe read-only branch inspection before claim, claim before checkout/edit/build/test, and release before waiting for an answer. Must be non-empty when parallel > 1. |
| `wake_before_prompt`            | `auto`                                                                                                                                                                                                                                       | `auto` wakes a hibernated agent before sending the prompt. See [details](gate.md#wakebeforeprompt).                                                 |
| `dispatch_prompt_template`      | built-in                                                                                                                                                                                                                                     | Review-comment prompt text, or `@/path` to load a file. See [details](internals.md#dispatchprompttemplate).                                         |
| `dispatch_ask_instruction`      | route-neutral                                                                                                                                                                                                                                | Ask route inserted as `{ask}`; may contain `{ask_to}`. See [details](internals.md#dispatchprompttemplate).                                               |
| `dispatch_ask_to`               | empty                                                                                                                                                                                                                                       | Name available to the ask instruction as `{ask_to}`. See [details](internals.md#dispatchprompttemplate).                                                 |
| `dispatch_park_mode`            | `off`                                                                                                                                                                                                                                       | `on` adds park steps to a review job's prompt: ask `dispatch_ask_to` over the agent bus and park the design threads. Needs `dispatch_ask_to`. See [Park mode](jobs.md#park-mode). |
| `rebase_prompt_template`        | built-in                                                                                                                                                                                                                              | Same substitution. Used only with `dispatch --rebase`.                                                                                                          |
| `merge_prompt_template`         | built-in                                                                                                                                                                                                                                     | Same substitution. Used only with `dispatch --merge`. The built-in text merges `origin/{base}` into `{head}` and pushes without force.                          |
| `dispatch_catchup`              | `rebase`                                                                                                                                                                                                                                     | `rebase` or `merge`. How every built-in catch-up preamble (comment, CI-fix, resume, and merge-queue-fix conflict) brings a branch up to date; `merge` merges `origin/{base}` and pushes normally without force-pushing. `--rebase` and `--merge` choose explicitly. |
| `dispatch_catchup_when`         | `never`                                                                                                                                                                                                                                      | `never`, `approved`, `approved_or_threads`, or `conflicts`. When `approved`, `dispatch` and `loop` also dispatch a catch-up (`dispatch_catchup` method: merge or rebase) to `BEHIND` or `DIRTY` approved PRs; `approved_or_threads` also dispatches catch-up to `BEHIND` or `DIRTY` PRs that received a thread dispatch in the same run; `conflicts` catches up approved PRs only when `DIRTY` or mergeable `CONFLICTING` (leaving `BEHIND`-only PRs alone, including during rebase/merge dedupe). Goes through normal dedupe and ledger. |
| `dispatch_catchup_retry`        | `0`                                                                                                                                                                                                                                          | Go duration (`0` or empty disables). Within this window after a rebase or merge catch-up dispatch, a still-conflicting PR (`DIRTY` or mergeable `CONFLICTING`) on the same recorded head (`dispatched_head_sha` / `dispatched_merge_sha`) is skipped as `skipped_deduped` with `detail` naming the recorded SHA and dispatch time. Eligible again once the window expires or the head changes. `--force` bypasses the window. |
| `dispatch_rerequest`            | `on`                                                                                                                                                                                                                                         | `on` or `off`. When `off`, built-in review and resume prompts do not ask the agent to request or re-request reviewers and instead note that another tool handles reviewer requests.                                                                          |
| `dispatch_threads`              | `unaddressed`                                                                                                                                                                                                                                | `unaddressed` or `unresolved`. `unaddressed` skips unresolved review threads whose last comment is by the PR author (`skipped_addressed`). `unresolved` dispatches every unresolved thread, including author-last threads. `prsync doctor` prints the effective value. |
| `dispatch_hold_file`            | empty                                                                                                                                                                                                                                        | Optional path (tilde expanded) to a tab-separated per-PR hold file re-read at the start of each round. Blank lines and `#` comments are skipped; field 1 is `owner/repo#N` (a GitHub PR URL or positive PR number is also accepted) and later tab-separated fields are ignored free text. A missing file holds nothing; malformed lines log at `WARN` and are skipped. Listed PRs (and PRs matching `guard_hold_labels`) are skipped as `skipped_held` for threads, `main_review`, catch-up, CI fix, waive re-send, and open-tab. |
| `dispatch_main_reviews`         | `off`                                                                                                                                                                                                                                        | `off` or `on`. When `on`, dispatches PR-level review bodies (and top-level comments when `main_review_comments=true`) as the `main_review` kind, deduped per `(PR, review/comment id)` with `dedupe_ttl`. |
| `main_review_states`            | `COMMENTED,CHANGES_REQUESTED`                                                                                                                                                                                                                | Comma-separated submitted review states whose non-empty bodies qualify for `main_review`. Empty-body reviews are ignored. |
| `main_review_comments`          | `false`                                                                                                                                                                                                                                      | When `true`, top-level PR comments by qualifying human reviewers also count as `main_review` items. |
| `main_review_teams`             | empty                                                                                                                                                                                                                                        | Comma- or space-separated `org/team` slugs whose human members count for `main_review` (unioned with `main_review_logins`; bots and the PR author are always excluded). |
| `main_review_logins`            | empty                                                                                                                                                                                                                                        | Comma- or space-separated logins (or `@/path`) whose items count for `main_review`. When both `main_review_teams` and `main_review_logins` are empty, any human reviewer except the PR author counts. |
| `main_review_labels`            | empty                                                                                                                                                                                                                                        | Optional comma-separated PR labels; only PRs with at least one matching label qualify for `main_review` (empty = all PRs). |
| `main_review_ignore_patterns`   | empty                                                                                                                                                                                                                                        | Comma-separated RE2 patterns (or `@/path`, one per line) for PR-author top-level comments (such as CI re-run commands) that do not mark a `main_review` item as addressed. |
| `main_review_prompt_template`   | built-in                                                                                                                                                                                                                                     | Inline or `@/path` prompt for `main_review` with `{url}` (review/comment URL), `{body_path}` (saved body file), `{author}`, and `{number}`. Has no reviewer re-request paragraph; receives the lease instruction in parallel mode. |
| `ci_fix_prompt_template`        | built-in                                                                                                                                                                                                                                     | Same substitution, plus `{hint}`. Used only with `dispatch --ci-fix`.                                                                                           |
| `ci_fix_inbox`                  | `<state_dir>/ci_fix_inbox`                                                                                                                                                                                                                   | Directory scanned for CI-fix hint JSON requests (`repo`, `pr`, `head_sha`, `hint`, `writer`, `time`). Leading tilde expanded.                                   |
| `dispatch_prompt_suffix`        | empty                                                                                                                                                                                                                                        | Text appended to every dispatch prompt; it is not part of the dedupe key. See [details](internals.md#dispatchpromptsuffix).                         |
| `ci_ignore_checks`              | empty                                                                                                                                                                                                                                        | Check-name globs dropped from `ci_state` when `ci_only_checks` is empty. See [details](internals.md#ciignorechecks).                                |
| `ci_only_checks`                | empty                                                                                                                                                                                                                                        | When set, this list wins: only matching checks feed `ci_state`. Same glob rules as `ci_ignore_checks`.                                                          |
| `dispatch_include_drafts`       | `false`                                                                                                                                                                                                                                      | When true, `dispatch` may send to draft PRs. `scan` always includes drafts.                                                                                     |
| `dispatch_wait_until`           | `idle done`                                                                                                                                                                                                                                  | Whitespace-separated settle tokens, passed as `herdr agent prompt --until`. At least one required.                                                              |
| `state_file`                    | `$HOME/.config/prsync/state.json`                                                                                                                                                                                                            | Dispatch audit / dedupe log. Written on live `dispatched` / `dispatched_timeout`, and when a later live evaluation records an unresolved scan count.            |
| `dedupe_ttl`                    | `24h`                                                                                                                                                                                                                                        | How long the same unaddressed comments stay deduped. See [details](internals.md#dedupettl).                                                          |
| `dedupe_scans`                  | `0`                                                                                                                                                                                                                                          | Later evaluations of those ids that expire dedupe, whichever comes first with `dedupe_ttl`. `0` means the count does not expire it.                             |
| `dry_run`                       | `true`                                                                                                                                                                                                                                       | `--go` overrides to live.                                                                                                                                       |
| `comment_strip_patterns`        | empty                                                                                                                                                                                                                                        | RE2 patterns removed from each comment body before it is shown. See [details](internals.md#commentstrippatterns).                                   |
| `comment_link_max_chars`        | `500`                                                                                                                                                                                                                                        | Replace a markdown link with its label when the URL is longer than this. See [details](internals.md#commentlinkmaxchars).                          |
| `comment_body_max_chars`        | `4000`                                                                                                                                                                                                                                       | Maximum characters kept from each comment body; `0` disables the cap. See [details](internals.md#commentbodymaxchars).                             |
| `team_cover`                    | `false`                                                                                                                                                                                                                                      | When true, scan suggests people for teams no member already covers. See [details](team-cover.md#teamcover).                                          |
| `team_cover_per_team`           | `1`                                                                                                                                                                                                                                          | How many people to suggest per uncovered team. Must be >= 1.                                                                                                    |
| `team_cover_skip_teams`         | empty                                                                                                                                                                                                                                        | Comma-separated `org/slug` teams to omit from the report.                                                                                                       |
| `team_cover_exclude_logins`     | empty                                                                                                                                                                                                                                        | Comma-separated logins, or `@/path` (one login per line; blank lines and `#` comments ignored). Those logins are never suggested.                               |
| `team_cover_signals`            | `codeowners,history,load`                                                                                                                                                                                                                    | Ranking signals in priority order; empty leaves login order. See [details](team-cover.md#teamcoversignals).                                         |
| `team_cover_history_days`       | `90`                                                                                                                                                                                                                                         | How many days of commits and reviews to read for touched paths. See [details](team-cover.md#teamcoverhistorydays).                                 |
| `team_cover_active_days`        | `0`                                                                                                                                                                                                                                          | Drop members with no org event in this many days; `0` disables it. See [details](team-cover.md#teamcoveractivedays).                               |
| `team_cover_every`              | `1`                                                                                                                                                                                                                                          | Run team-cover on every Nth round. See [details](team-cover.md#teamcoverevery).                                                                     |
| `team_cover_batch_paths`        | `5`                                                                                                                                                                                                                                          | How many paths one history request asks for. See [details](team-cover.md#teamcoverbatchpaths).                                                     |
| `team_cover_history_ttl`        | `6h`                                                                                                                                                                                                                                         | How long a path's commit and review history is reused. See [details](team-cover.md#teamcoverhistoryttl).                                           |
| `team_cover_history_slack_days` | `2`                                                                                                                                                                                                                                          | How many days earlier than today a stored history entry still counts. See [details](team-cover.md#teamcoverhistoryslackdays).                     |
| `team_cover_history_max_stale`  | `72h`                                                                                                                                                                                                                                        | How old expired history may be and still be used when the call cap stops its refetch. See [details](team-cover.md#teamcoverhistorymaxstale).      |
| `team_cover_refresh_max_calls`  | `10`                                                                                                                                                                                                                                         | How many calls an unscoped scan may spend refreshing old history. See [details](team-cover.md#teamcoverrefreshmaxcalls).                          |
| `team_cover_max_calls`          | `40`                                                                                                                                                                                                                                         | Most GitHub calls team-cover makes in one round. See [details](team-cover.md#teamcovermaxcalls).                                                   |
| `team_cover_load_ttl`           | `1h`                                                                                                                                                                                                                                         | How long a person's open-review count is reused. See [details](team-cover.md#teamcoverloadttl).                                                    |
| `team_cover_members_ttl`        | `24h`                                                                                                                                                                                                                                        | How long a team's member list is reused. See [details](team-cover.md#teamcovermembersttl).                                                         |
| `team_cover_codeowners_ttl`     | `6h`                                                                                                                                                                                                                                         | How long a repository CODEOWNERS file is reused. See [details](team-cover.md#teamcovercodeownersttl).                                              |
| `waive_comment_prefix`          | empty                                                                                                                                                                                                                                        | Exact first line (`\r` trimmed) that marks a CI waive comment. Empty turns stale-waive detection and re-posting off.                                             |
| `waive_authors`                 | empty                                                                                                                                                                                                                                        | Space-separated GitHub logins (matched case-insensitively) whose waive comments count. Empty means any author.                                                   |
| `waive_checks`                  | empty                                                                                                                                                                                                                                        | Comma-separated CheckRun names or StatusContext contexts a waive may cover. Re-posting requires a non-empty list.                                                |
| `waive_require_green`           | empty                                                                                                                                                                                                                                        | Comma-separated CheckRun names or StatusContext contexts that must all complete with success at the new head before `prsync comment --repost-waives` re-posts. Missing checks count as pending. Empty turns this check off. |
| `waive_repost`                  | `false`                                                                                                                                                                                                                                      | Allow `prsync comment --repost-waives` to re-post for `base-only` heads. `author changes` is never re-posted.                                                    |
| `waive_max_per_pr`              | `3`                                                                                                                                                                                                                                          | Maximum automated waive re-posts per PR (counted from `waive-repost` ledger entries; `0` disables re-posting).                                                   |
| `bot_rereview`                  | `off`                                                                                                                                                                                                                                        | `off`, `dry-run`, or `auto` (also accepted as `policy_bot_rereview`). In `maintain` and `loop`, posts `bot_rereview_body` once per head when the bot has reviewed, its latest review is not `APPROVED`, every review thread it started is resolved, and no comment with the same trimmed body is newer than the PR's last commit. |
| `bot_rereview_login`            | empty                                                                                                                                                                                                                                        | GitHub login of the review bot (matched case-insensitively with optional `[bot]` suffix). Required when `bot_rereview` is `dry-run` or `auto`.                    |
| `bot_rereview_body`             | empty                                                                                                                                                                                                                                        | Literal PR comment body posted by `bot_rereview` (leading `@` is kept literal, e.g. `@coderabbitai review`). Required when `bot_rereview` is `dry-run` or `auto`. |
| `team_request_dispatch`         | `off`                                                                                                                                                                                                                                        | `off`, `dry-run`, or `auto`. In `loop`, prompts the PR's tab when a team listed in `team_request_teams` has a pending review request on the PR (`dry-run` records decisions in `RoundResult.team_request` without sending). |
| `team_request_teams`            | empty                                                                                                                                                                                                                                        | Comma- or space-separated `org/slug` teams (same form as `team_cover_skip_teams`, matched case-insensitively against pending `reviewRequests`). Required when `team_request_dispatch` is `dry-run` or `auto`. |
| `team_request_prompt_template`  | empty                                                                                                                                                                                                                                        | Inline or `@/path` Go `text/template` rendered for `team-request` dispatches with `.Repo`, `.Number`, `.URL`, `.Head`, `.HeadSHA`, `.Base`, `.Title`, `.State`, `.Identifier`, `.Team`, `.TeamOrg`, and `.TeamSlug`. Required when `team_request_dispatch` is `dry-run` or `auto`. When the rendered prompt starts with `/`, it leads the message with `dispatch_lease_instruction` (in parallel mode) and `dispatch_prompt_suffix` appended after it, flattened to a single line under `auto`, `typed`, or `single-line` delivery. |
| `team_request_once`             | `head`                                                                                                                                                                                                                                       | `head` or `pr`. Deduplication scope in `dispatch_ledger_file` for `team-request` dispatches: once per head SHA (`head`, so a new push re-triggers while the team request is still pending) or once per PR (`pr`). |
| `team_request_delivery`         | `auto`                                                                                                                                                                                                                                       | `auto`, `typed`, `single-line`, or `prompt`. Controls how `team-request` prompts are sent: `auto` delivers prompts starting with `/` as flattened single-line typed input (`herdr pane send-text` + `herdr pane send-keys enter`) and other prompts via `herdr agent prompt`; `typed` always uses typed single-line input; `single-line` sends a flattened prompt via `herdr agent prompt`; `prompt` uses legacy multi-line `herdr agent prompt`. |
| `guard_skip_stacked`            | `true`                                                                                                                                                                                                                                       | When `true`, policy-engine decisions (`maintain` and `loop`) skip stacked PRs (`stacked_pr`) whose base branch differs from the repository's default branch (`default_branch`, falling back to `guard_default_branches` when unavailable). |
| `guard_default_branches`        | `main,master`                                                                                                                                                                                                                                | Comma-separated fallback default branch names used by `guard_skip_stacked` when a PR's `default_branch` could not be fetched from GitHub.                        |
| `agentbus_bin`                  | `agentbus`                                                                                                                                                                                                                                   | agentbus executable path or name.                                                                                                                               |
| `loop_pre_round_cmd`            | empty                                                                                                                                                                                                                                        | Optional direct-argv command (never `sh -c`) run before each `loop` round's dispatches. Non-zero or error emits `gated: true`, dispatches nothing, and pauses. |
| `loop_pre_round_timeout`        | `30s`                                                                                                                                                                                                                                        | Go duration bounding `loop_pre_round_cmd` execution. Missing commands and timeouts are logged at `WARN` and treated as gated.                                   |
| `loop_gate_pause`               | `5m`                                                                                                                                                                                                                                         | Default pause duration when `loop_pre_round_cmd` gates without a valid `retry_after=` line.                                                                     |
| `loop_gate_pause_max`           | `1h`                                                                                                                                                                                                                                         | Maximum pause duration allowed for a `retry_after=<RFC3339 or duration>` line from `loop_pre_round_cmd` stdout.                                                 |
| `loop_quiet_pause`              | `5m`                                                                                                                                                                                                                                         | Go duration to pause after a `loop` round that dispatched nothing (`0` disables).                                                                               |
| `loop_ratelimit_pause`          | `5m`                                                                                                                                                                                                                                         | Minimum pause floor after a GitHub rate limit in `loop` mode; pauses until the reset time when known, or this floor when sooner or unknown.                     |
| `loop_wake_agentbus_name`       | empty                                                                                                                                                                                                                                        | Optional agentbus name watched via `agentbus log --follow` while paused to wake `loop` early on an incoming message.                                            |
| `loop_round_hook`               | empty                                                                                                                                                                                                                                        | Optional direct-argv command (never `sh -c`) run after each `loop` round with `RoundResult` JSON on stdin. Failures (non-zero, missing binary, timeout) are logged at `WARN` and never fatal. |
| `loop_round_hook_timeout`       | `30s`                                                                                                                                                                                                                                        | Go duration bounding `loop_round_hook` execution.                                                                                                               |
| `loop_round_log`                | empty                                                                                                                                                                                                                                        | Optional file path where `loop` appends one formatted line per completed round.                                                                                 |
| `loop_round_format`             | built-in summary                                                                                                                                                                                                                             | Go `text/template` over `RoundResult` fields used to format each line appended to `loop_round_log`.                                                             |

Default prompt text (checkout `{head}`, mechanical vs judgment-call
triage, reply on every thread and resolve unless that reply asks the
reviewer a follow-up, re-request reviewers unless `dispatch_rerequest=off`, catch-up / rebase / CI-fix wording) is
commented in [prsync.config.example](../prsync.config.example).

### Running gh through a rate limiter

prsync runs every GitHub call through the `gh_bin` executable. To send
them through the client-side limiter `gh-throttle` (or any wrapper that
accepts ~gh~'s arguments), set either:

- `gh_bin=gh-throttle` in the config file, or
- `GH_BIN=gh-throttle` in the environment. The `gh-nudge` tools read the
  same variable, so one export covers both.

`gh_bin` wins over `GH_BIN`, which wins over the default `gh`.

prsync makes no GitHub writes in parallel. `team_cover` only reports
suggested reviewers (and the `gh pr edit --add-reviewer` line to run);
it never adds them. The only parallel calls are reads: up to 4
per-PR status-check views at a time during a scan.

## Worked examples

### version

```bash
prsync version --json
```

```json
{"tool":"prsync","modulePath":"github.com/jaeyeom/experimental","version":"0.1.0","vcsRevision":"...","vcsModified":false,"buildTime":"..."}
```

`prsync` also implements `update [--check] [--ref <ref>] [--json]`,
`doctor [--json] [--offline]`, and `skill [install|uninstall|status ...]`.

### scan

```bash
prsync scan --config ./prsync.config
```

```json
{
  "generated_at": "2026-01-01T09:00:00Z",
  "author": "alice",
  "repos": ["acme/widgets"],
  "prs": [
    {
      "repo": "acme/widgets",
      "number": 123,
      "title": "[PROJ-123] Fix the widget",
      "url": "https://github.com/acme/widgets/pull/123",
      "state": "open",
      "identifier": "PROJ-123",
      "base": "main",
      "head": "fix-widget",
      "head_sha": "abc123def456",
      "merge_state_status": "CLEAN",
      "mergeable": "MERGEABLE",
      "is_draft": false,
      "review_decision": "APPROVED",
      "review_requests": ["User:reviewer-login", "Team:platform-reviewers"],
      "ci_state": "green",
      "bucket": "needs_you",
      "unaddressed": true,
      "blocking_comments": [
        {
          "thread_id": "PRRT_widget",
          "comment_id": "PRRC_widget",
          "author": "reviewer-login",
          "path": "src/widget.go",
          "line": 42,
          "url": "https://github.com/acme/widgets/pull/123#discussion_r1",
          "body": "This should handle the nil case."
        }
      ],
      "tab": {
        "tab_id": "w2:tC",
        "pane_id": "w2:pC",
        "workspace_id": "w2",
        "label": "PROJ-123",
        "agent_status": "idle"
      },
      "default_branch": "main"
    }
  ],
  "inaccessible_repos": [],
  "warnings": [],
  "summary": {
    "total": 1,
    "tab_here": 1,
    "off_machine": 0,
    "no_identifier": 0,
    "drafts": 0
  }
}
```

| Field | Meaning |
|-------|---------|
| `state` | `open` / `closed` / `merged`, from the `state` scalar on the `gh pr list` or `gh pr view` that already loads the pull request. Empty when an older scan document omitted it. `dispatch --pr` can name a closed or merged pull request; a full scan lists open ones. |
| `ci_state` | `none` / `failing` / `pending` / `green` / `unknown` over the rollup entries selected by `ci_only_checks` or `ci_ignore_checks`. Both empty counts every check. If none remain, the state is `none`. `unknown` means that pull request's rollup view failed. The PR stays in the document, the failure is a `warnings` entry, and the command still succeeds. `unknown` is not ready and is not a CI failure. |
| `bucket` | `needs_you` / `ready` / `waiting` / `draft`. `APPROVED` with leftover `review_requests` is `needs_you`, not ready to merge |
| `is_draft` | `scan` always includes drafts. `dispatch` skips them unless `dispatch_include_drafts` is true |
| `tab` | `null` when no unique herdr tab matches. `machine` is present only for a tab on one of `machines` |
| `default_branch` | Repository default branch name (`repository.defaultBranchRef.name`), fetched once per repository and cached in the round cache. Omitted when unavailable, in which case `guard_skip_stacked` falls back to `guard_default_branches` |
| `tab_unknown` | Present only as `machine unreachable`, when `tab` is `null` because a configured machine could not be searched. See [Other herdr machines](multi-machine.md#other-herdr-machines) |
| `out_of_scope` | Present only with `--tab-machine`, when the PR belongs to another machine's run: `tab on <m>`, `no tab`, or `tab may be on <m> (unreachable)`. See [One watcher per machine](multi-machine.md#one-watcher-per-machine) |
| `stale_waive` | Present only on in-scope open PRs when `waive_comment_prefix` is set and the current head is newer than the head covered by the latest qualifying waive comment. Object with `old_head`, `new_head`, `class` (`base-only` or `author changes`), `failing_checks`, optional `status_checks`, `comment_id`, `comment_author`, `comment_url`, `comment_body` (exact bytes), and optional `error`. On `scan`, a one-line summary per PR also goes to stderr; nothing is written |
| `summary` | Rollup of `prs`. Cross-check a "nothing is local" conclusion against `summary.tab_here`. `uncovered_teams` is present only when `team_cover` produced suggestion entries. It counts entries whose `covered_by` is null, including teams that failed to list members. `0` is included. |
| `team_review_suggestions` | Omitted when `team_cover` is off, on a round `team_cover_every` skips, or when every requested team was skipped. Each entry is `team` (`org/slug`), `covered_by` (one login, or null), `suggest` (logins and reasons; `[]` when covered or failed), `error` when members could not be listed, and `uncovered_reason` when an uncovered team has no suggestion: `no members`, `all N members excluded (...)` with a count per filter (author, bot, excluded login, approved, inactive), `no candidate chosen`, or, on a PR the round stopped before ranking, `skipped: call cap` or `skipped: rate limited` (see [team_cover_max_calls](team-cover.md#teamcovermaxcalls)). Every requested team not in `team_cover_skip_teams` gets exactly one entry with `covered_by`, a non-empty `suggest`, `error` or `uncovered_reason`; a team the round left without one gets `not evaluated this round` and a warning. On a PR ranked while some of its path history was deferred, each suggestion's reasons end with `history partial (N of M paths deferred)`. When the `load` step hits a rate limit or the call cap, the PR still ranks without `load` and each suggestion's reasons include `load skipped (rate limited)` or `load skipped (call cap)`. |

With `team_cover` on, suggestions and a ready-to-run `gh pr edit`
line go to stderr. Ranking, batching, and the call cap are in
[team cover](team-cover.md).

When `waive_comment_prefix` is set, `scan` also checks each in-scope
open PR for stale CI waives. A PR head transition from `old_head` to
`new_head` classifies as `base-only` only when `old_head` is an
ancestor of `new_head`, no force-push happened after the waive comment,
every commit on the first-parent chain `old_head..new_head` is a
two-parent merge whose second parent is an ancestor of the base branch,
and `git diff <old merge-base>..<old_head>` equals
`git diff <new merge-base>..<new_head>` byte-for-byte. Conflict edits,
author commits after a base merge, non-base merges, and rebases /
force-pushes classify as `author changes`. Classification runs in a
local checkout when available (matched local agent cwd, current
working directory, or `open_tabs_cwd`) and falls back to GitHub's
compare API. `scan` prints one line per stale waive on stderr
(`<repo>#<number> stale waive: old=<old_head> new=<new_head> class=<class> failing=<checks>`)
in addition to `stale_waive` in JSON. Nothing is posted or written to
state or ledger.

### tabs --orphans

Inverse of `scan`: walk **this machine's** herdr tabs and flag those with
a live agent (`working` / `idle` / `blocked`) but no open or draft PR.
Usually the PR already merged — the tab, worktree, and gate slot can
be reclaimed.

Tabs whose labels yield tickets via `title_id_pattern` are resolved to
the author's PRs (any state) and bucketed. A label that is exactly
`#` plus a pull request number (`#42`, not `#1#2` or `#42 extra`)
is resolved instead to that number in the github.com repository of the
live agent's cwd (`git remote get-url origin`, then `foreground_cwd` if
the shell cwd is not a GitHub checkout). That lookup is not limited to
`author`, so a review tab for someone else's PR is included. `--close-merged`
closes it when the pull request is merged or closed, and re-checks with
`gh pr view` immediately before the close.

| Bucket | Meaning |
|--------|---------|
| `merged` | Matching PR (ticket, or `#N`) is merged or closed → **safe to close**. `pr` has number, repo, `state`, `merged_at` (null if closed but unmerged) |
| `no_pr` | No matching PR, agent is `idle` or `blocked` → **verify** (may be unpushed WIP, or `#N` is not a pull request in that repo). A `working` agent with no PR is omitted, not an orphan |
| `unknown` | No chunk in the sweep matched a ticket, and more than one ticket was searched (broken or throttled sweep, not N genuine `no_pr`). An empty chunk is `no_pr` when another chunk mapped a PR. A `warnings` entry is emitted; `working` agents are still surfaced |

Skipped: tabs with an open/draft PR, agent-less scratch tabs, unparseable / non-ticket labels. A `#N` tab whose cwd is not a github.com checkout is skipped with a warning, not closed. A `gh pr view` error for one `#N` tab warns and skips that tab; it does not mark the sweep `unknown`.

```bash
prsync tabs --orphans --config ./prsync.config
```

```json
{
  "generated_at": "2026-01-01T09:00:00Z",
  "author": "alice",
  "orphan_tabs": [
    {
      "tab_id": "w2:tA",
      "workspace_id": "w2",
      "label": "AP-1306",
      "ticket": "AP-1306",
      "agent_status": "idle",
      "bucket": "merged",
      "pr": {
        "repo": "acme/widgets",
        "number": 32347,
        "url": "https://github.com/acme/widgets/pull/32347",
        "state": "merged",
        "merged_at": "2026-08-18T22:19:28Z"
      }
    },
    {
      "tab_id": "w2:tB",
      "workspace_id": "w2",
      "label": "AP-1287",
      "ticket": "AP-1287",
      "agent_status": "idle",
      "bucket": "no_pr",
      "pr": null
    }
  ],
  "warnings": []
}
```

`--close-merged` closes only the `merged` bucket (dry-run by default;
`--go` actually closes). `no_pr` and `unknown` are never touched. If
every orphan is `no_pr`, or any is `unknown`, the close refuses
(exit 3) instead of a silent "nothing to close"; `--force` overrides.
Each candidate is re-verified at close time so a race cannot close a
tab that grew a new open PR. Only the local herdr socket is visible.

```bash
prsync tabs --orphans --close-merged --config ./prsync.config
prsync tabs --orphans --close-merged --go --config ./prsync.config
```

```json
{
  "generated_at": "2026-01-01T09:00:00Z",
  "dry_run": true,
  "results": [
    {
      "tab_id": "w2:tA",
      "workspace_id": "w2",
      "ticket": "AP-1306",
      "action": "would_close",
      "pr": {
        "repo": "acme/widgets",
        "number": 32347,
        "url": "https://github.com/acme/widgets/pull/32347",
        "state": "merged",
        "merged_at": "2026-08-18T22:19:28Z"
      }
    }
  ],
  "warnings": [],
  "unblock": {
    "status": "not_run",
    "text": "",
    "lines": []
  }
}
```

Live `action` values: `closed`, `skipped_not_merged`,
`skipped_not_found`. Dry-run emits `would_close`. A row counts as
delivered only when `action` is `closed`, `ticket` is set, and
`pr.merged_at` is set.

Every close document includes `unblock`, including a refused close.
Dry-run, a refused close, and a `--go` round with no `closed` row set
`status` to `not_run` (`text` and `lines` empty) and do not call Jira.
After `--go` closes at least one tab, `status` is `ok` or `failed`.
`ok` with no lines has text `nothing newly unblocked`. With lines, `text`
starts with `Newly unblocked by this round` and then one line per
ticket: a ticket clear to start, or a ticket still blocked by an open
issue. `failed` text is `unblock check could not run: …`, `lines` stays
empty, and the close exit code is unchanged.

Pipe a `scan` document with `--stdin` to reuse its open-PR↔tab matches
(tabs that already have an open PR are skipped without a `gh search`):

```bash
prsync scan --config ./prsync.config | prsync tabs --orphans --stdin --config ./prsync.config
```

Missing / unreachable / too-old herdr is a precondition failure
(exit 3), since tabs are the whole input — unlike `scan`, which
degrades.

### dispatch

Dry-run (default). `--pr` fetches only those PRs instead of scanning
every open PR. `--all` and a bare `dispatch` still self-scan. When a
stdin document is present, it is used as given. Review `rendered_prompt`
and confirm `pane_id` is a pane (`w2:pC`), not a tab id (`w2:tC`):

```bash
prsync dispatch --config ./prsync.config
prsync dispatch --config ./prsync.config --pr acme/widgets#123
```

```json
{
  "generated_at": "2026-01-01T09:00:00Z",
  "dry_run": true,
  "results": [
    {
      "repo": "acme/widgets",
      "number": 123,
      "action": "would_dispatch",
      "kind": "comment",
      "pane_id": "w2:pC",
      "rendered_prompt": "Get onto this PR's branch before editing: ... Address the unresolved review comments on PR #123 ... State: open."
    }
  ]
}
```

Live send (`--go`) writes `state_file` on `dispatched` /
`dispatched_timeout`, and when a later evaluation of the same
unaddressed comment ids is still inside the dedupe window. That later
run does not send. Its action is `dispatched_unresolved` and `detail`
includes the recorded time. `prsync scan` sets `dispatch` to that same
marker. The window is `dedupe_ttl` (default 24h) or `dedupe_scans`
later evaluations, whichever comes first. `dedupe_scans` of 0 does not
expire by count. A new unaddressed comment id is a fresh dispatch.
`--force` re-dispatches immediately. When the window expires, dispatch
sends again and refreshes `dispatched_at` and the scan count. Gate /
serial / parallel / wait: [Live dispatch](gate.md#live-dispatch) and [Parallel dispatch](gate.md#parallel-dispatch). When `dispatch_max_parallel > 1`,
the JSON document also includes `summary` (`max_in_flight`, `in_flight`,
`finished`, `timed_out`, `blocked`, plus non-zero `failed`, `queued`,
`skipped`); with `--parallel 1` (the default), output and behavior are
unchanged and `summary` is omitted. The prompt always goes to the PR's existing herdr
tab (no new worktree). Live dispatches (`dispatch --go` and `loop`) also
share `<state_dir>/in-flight.json` (`flock`-guarded via `in-flight.lock`)
so two processes never send to the same PR or tab simultaneously: an
already-active PR or tab is skipped with `skipped_in_flight` (naming the
holder process and start time), and stale entries (dead PID or older than
`dispatch_timeout`) are cleared and logged. When multiple herdr tabs match
a PR's label, or two or more open PRs match one tab label, `scan` leaves
`tab` as `null` (`tab_ambiguous: true`) and `dispatch` skips every
conflicting PR with `skipped_ambiguous_tab` (listing the conflicting PRs or
tabs in `detail`). A scan `merge-queue-fix` action, with none of
`--rebase`, `--merge`, or `--ci-fix`, sends that prompt instead and skips the
unaddressed-comment gate. The prompt points at the RCA comment URL and
asks the tab to fix the cause. When the ejection is a merge conflict,
it asks for a rebase, regenerated lockfiles, and a push; with
`dispatch_catchup = "merge"` it asks to merge `origin/{base}` and push
normally instead. The same head is not prompted again until the head
changes.

Each result has a `kind`: `comment`, `rebase`, `merge`, `ci-fix`,
`merge-queue-fix`, `main_review`, or `team-request`, the prompt the pull request gets.

| Mode | Flag | Done when | Notes |
|------|------|-----------|-------|
| comments (default) | (none) | listed threads addressed | Dedupe on unaddressed comment ids until `dedupe_ttl` or `dedupe_scans`, whichever comes first. While the window holds the action is `dispatched_unresolved` (not `skipped_deduped`) and `detail` includes the recorded time. `scan` shows that marker on the pull request. Live dispatches re-read the PR's review threads from GitHub right before dispatching (in both serial and parallel modes); if all blocking threads were resolved or addressed since scan, the PR is skipped with `skipped_threads_resolved_since_scan`, and if the re-read fails, dispatch logs a warning and falls back to scan data. |
| rebase | `--rebase` | recorded `dispatched_head_sha` equals the current head, and merge state is not `BEHIND` (unless `dispatch_catchup_when=conflicts`), `DIRTY`, or `UNKNOWN`, and `mergeable` is not `CONFLICTING` (or the PR is conflicting on the same head inside `dispatch_catchup_retry`) | A new head is a fresh decision. `DIRTY`, `UNKNOWN`, and `mergeable` `CONFLICTING` retry even when the recorded sha matches, and `BEHIND` also retries unless `dispatch_catchup_when=conflicts`. When `dispatch_catchup_retry` is positive, a conflicting PR (`DIRTY` or `CONFLICTING`) on the same recorded head is skipped as `skipped_deduped` inside that window with `detail` showing the recorded SHA, dispatch time, and merge state, then retries after the window (or immediately on a new head). `--all` sends to every PR with a ready tab (auto-picking behind PRs is a follow-up). Missing `merge_state_status` keeps head-SHA dedupe. Outside the retry window, `skipped_deduped` sets `detail` to `recorded at <sha>, merge_state=<status>` |
| merge | `--merge` | recorded `dispatched_merge_sha` equals the current head, and merge state is not `BEHIND` (unless `dispatch_catchup_when=conflicts`), `DIRTY`, or `UNKNOWN`, and `mergeable` is not `CONFLICTING` (or the PR is conflicting on the same head inside `dispatch_catchup_retry`) | Same rule as rebase, with its own recorded field (`dispatched_merge_sha` / `dispatched_merge_at`), so a rebase on the same head does not dedupe a merge. Also the conflict-only use: catch up or fix conflicts without the comment gate. Outside the retry window, `skipped_deduped` sets `detail` to `recorded at <sha>, merge_state=<status>` |
| CI-fix | `--ci-fix` | recorded `dispatched_ci_fix_sha` equals the current head, and `ci_state` is not `failing` | A new head is a fresh decision, including `pending`, `none`, and `green`. A still-red check retries on the same head. `--hint` is a starting point the agent must verify; omit it to investigate from scratch. Caller chooses `--ci-fix` — `prsync` does not triage. Missing `ci_state` keeps head-SHA dedupe. `skipped_deduped` sets `detail` to `recorded at <sha>, ci_state=<status>` |
| merge-queue-fix | (none; scan action `merge-queue-fix`) | recorded `dispatched_merge_queue_fix_sha` equals the current head | Same draft, tab, agent, and busy gate as the other modes. Skips the unaddressed-comment gate. Not prompted again until the head changes, including when the pull request is still conflicting. `--rebase`, `--merge`, and `--ci-fix` keep their own prompts. `--force` re-dispatches. `skipped_deduped` sets `detail` to `recorded at <sha>` |

Cannot combine `--rebase`, `--merge`, and `--ci-fix`; catch up first,
then CI-fix. If
you also re-trigger CI, do that last (a new commit invalidates it).
`--force` re-dispatches even when dedupe would skip. A rebase or CI-fix
recorded for this head, once the PR is no longer in a needs-work state,
is `skipped_deduped` and `detail` says which sha and status were recorded.

With `--rebase`, `dispatch` refuses (exit 2) a prompt suffix
(`--prompt-suffix` or `dispatch_prompt_suffix`) that contradicts the
rebase prompt, rather than send two conflicting instructions. The
phrases, matched case-insensitively as whole words, are `merge`, ~push
normally~, `no force`, `do not force-push`, `do not force push`, ~don't
force-push~, and `don't force push`. Use `--merge` (or
`dispatch_catchup = "merge"` for built-in catch-up preambles and merge-queue-fix conflicts) instead.
`--force` does not bypass this check. The list is `rebaseSuffixPhrases`
in `internal/dispatch/prompt.go`.

```bash
prsync dispatch --config ./prsync.config --rebase --pr acme/widgets#123 --go
prsync dispatch --config ./prsync.config --ci-fix --pr acme/widgets#123 \
  --hint 'job X failed at step/target Y; key error: boom; looks real (not flake)'
prsync dispatch --config ./prsync.config --ci-fix --pr acme/widgets#123 --go --force
prsync dispatch --config ./prsync.config --ci-fix --from-inbox --go
```

With `--from-inbox` (and in each `prsync loop` round when `policy_ci_fix`
is not `off`), prsync scans `ci_fix_inbox` (default `<state_dir>/ci_fix_inbox`)
for non-dotfile `.json` requests (`repo`, `pr`, `head_sha`, `hint`,
optional `writer` and `time`), ignoring dotfiles (such as `.tmp-*`) and
subdirectories (`done/`, `stale/`, `bad/`):

- Malformed JSON or missing required fields (`repo`, `pr > 0`, `head_sha`, `hint`) are reported and moved to `bad/`.
- A changed `head_sha` or non-open / missing PR is moved to `stale/` unsent.
- When `policy_ci_fix=auto` (and live) and the PR's head matches, its tab and gate are free, and the dispatch ledger has no prior `ci-fix` dispatch for that `(pr, head_sha)`, prsync sends the CI-fix prompt with `hint`, records state and ledger, and moves the file to `done/` with the outcome (`skipped_deduped` if already in the ledger).
- Busy tabs and busy gates leave the file in `ci_fix_inbox` for the next round.
- `policy_ci_fix=off`, `policy_ci_fix=dry-run`, and dry-run mode (`--dry-run` or missing `--go`) never send prompts and never move inbox files.

### comment

Posts a PR comment through `gh pr comment`. No herdr tab, no agent, no
gate — a `tab` of `null` is not a skip, so this works for off-machine
PRs. Dry-run by default. `--body` is posted as-is. JSON matches the
`dispatch` result shape (`would_dispatch` / `dispatched` /
`skipped_not_found` / `skipped_deduped`), with the body in
`rendered_prompt`.

Live send (`--go`) records `state_file` on `dispatched`, keyed on
`(repo, number, head_sha, body)`. The same tuple is `skipped_deduped`
(including dry-run). A new `head_sha` allows the same body again.
`--allow-duplicate` posts anyway. Comment state does not clobber
dispatch comment-id / rebase / CI-fix fields.

```bash
prsync comment --config ./prsync.config --pr acme/widgets#123 --body "please retry"
prsync comment --config ./prsync.config --pr acme/widgets#123 --body "please retry" --go
# same head SHA + body: skipped_deduped
prsync comment --config ./prsync.config --pr acme/widgets#123 --body "please retry" --go
prsync comment --config ./prsync.config --pr acme/widgets#123 --body "please retry" --go --allow-duplicate
prsync comment --config ./prsync.config --all --body "please retry"
```

```json
{
  "generated_at": "2026-01-01T09:00:00Z",
  "dry_run": true,
  "results": [
    {
      "repo": "acme/widgets",
      "number": 123,
      "action": "would_dispatch",
      "rendered_prompt": "please retry"
    }
  ]
}
```

With `--repost-waives`, `comment` inspects `stale_waive` on each
in-scope candidate PR (self-scanning unless `--stdin` supplies a scan
document):

- Re-posting is off by default (`waive_repost=false`) and also requires
  non-empty `waive_comment_prefix` and `waive_checks`. Otherwise each
  candidate becomes `skipped_waive_disabled`.
- `author changes` is never re-posted (`skipped_author_changes`), so a
  human decides.
- Only `base-only` stale waives where at least one check in
  `waive_checks` is currently failing are eligible
  (`skipped_no_failing_waived_checks` otherwise).
- When `waive_require_green` is non-empty, every listed check must have
  completed with success at the new head before re-posting: a failing
  check skips with `skipped_waive_checks_failing` (naming the check),
  and a still-running or missing check skips with
  `skipped_waive_checks_pending` (noting missing checks as missing).
  Neither skip counts toward `waive_max_per_pr`.
- Dry-run (default) writes what would be posted and where to stderr
  (`would post to <repo>#<number> (...):` followed by the body) and
  keeps the byte-for-byte `comment_body` in `rendered_prompt` without
  calling `gh` or writing state or ledger files.
- Live send (`--go`, or `dry_run=false`) posts a byte-for-byte copy of
  `comment_body` through `gh pr comment`, deduplicates per head via both
  `dispatch_ledger_file` and `state_file` so restarts never repost on
  the same head (`skipped_deduped`), caps re-posts per PR at
  `waive_max_per_pr` (`skipped_waive_cap`), and appends a
  `waive-repost` entry to `dispatch_ledger_file` with the PR,
  `old_head_sha`, `new_head_sha`, and `comment_id`. Query recorded
  re-posts with `prsync ledger --kind waive-repost`.

### logs

Each run (except `logs` itself) appends JSON lines to
`$XDG_STATE_HOME/prsync/prsync.jsonl` (or
`~/.local/state/prsync/prsync.jsonl`). Rotates by size (`10 MiB`) and
age (`14 days`). Default level `info`; stdout JSON is unchanged.
`--log-level` overrides `PRSYNC_LOG`.

A dispatch line of investigation includes the target pane, send, each
`agent_status` transition, gate wait, settle decision, skip/dedupe
outcome, and process exit. Startup records the resolved config path
and `concurrency_wait_on`.

```bash
prsync logs --path
prsync logs
```

`--path` prints `{"path":"…"}`. Without it, `logs` dumps the JSONL file
(empty stdout if no log exists yet).

### loop

Runs `scan` followed by `dispatch` (plus `ci_fix_inbox` when `policy_ci_fix` is enabled, `team-request` when `team_request_dispatch` is enabled, and `bot_rereview` when `bot_rereview` is enabled) round after round (`--pause`,
default `0`, starts the next round right after the previous finishes).
Unless `--dry-run` is passed, rounds dispatch live.

```bash
prsync loop --config ./prsync.config --parallel 3
prsync loop --config ./prsync.config --max-rounds 5 --pause 10s
prsync loop --ensure --config ./prsync.config
```

Each completed round writes one JSON line (`RoundResult`) to stdout:

```json
{"round":1,"started_at":"2026-01-01T09:00:00Z","ended_at":"2026-01-01T09:00:02Z","scanned":2,"dispatch":{"generated_at":"2026-01-01T09:00:02Z","dry_run":false,"results":[...]},"needs_judgment":[],"needs_judgment_count":0,"dispatches":{"comment":{"dispatched":1}},"skips":{"skipped_deduped":1},"errors":[],"next_pause":"0s"}
```

Each `RoundResult` always includes `round`, `started_at`, `ended_at`,
`scanned`, `dispatches` (counts grouped by kind and outcome), `skips`
(counts grouped by skip reason), `errors`, `next_pause` (plus
`next_pause_kind`, `next_pause_reason`, and `next_pause_until` when a
pause is scheduled), `needs_judgment` (a sorted list of
`{repo, pr, head_sha, reason, minutes?, detail?}`), and
`needs_judgment_count` so downstream schedulers, hooks, and round-log
format templates can inspect round outcomes or wake a judging agent only
when rules could not decide:

- `ci_failing_unclassified` — open PR with `ci_state=failing` at `head_sha` and neither a pending/handled `ci_fix_inbox` file nor a `ci-fix` dispatch ledger entry for that head.
- `no_tab` — open in-scope PR with no matched herdr tab (unless `tab_unknown` is set or a tab was opened during the round).
- `ambiguous_tab` — open in-scope PR matching multiple herdr tabs, or sharing one tab label with another open PR.
- `tab_blocked` — open in-scope PR whose matched herdr tab is `blocked` (includes `minutes` since first observed blocked, persisted in `loop.blocked.json` / `loop-<hash>.blocked.json`).
- `lease_holder_blocked` — dispatch or gate timed out on an external agentbus workdir lease holder.
- `merge_ready` — open, non-draft, in-scope PR that is `MERGEABLE` (not `DIRTY` or `UNKNOWN`), `APPROVED`, checks `green`, with no unaddressed threads or pending review requests.
- `merge_state_unknown` — open in-scope PR whose `mergeable` or `mergeStateStatus` stayed `UNKNOWN` after single-PR re-fetch and retry (classified as `unknown`, never as up to date, with no catch-up dispatch).
- `rereview_due` — bot re-review is eligible while `bot_rereview=off` (with `bot_rereview_login` and `bot_rereview_body` configured).

- **Per-PR holds (`dispatch_hold_file` and `guard_hold_labels`)** — at the start of each round, `loop` re-reads `dispatch_hold_file` (ignoring blank/`#` lines and fields after the first tab; logging malformed keys at `WARN` without aborting). Held PRs from either the file or `guard_hold_labels` are skipped as `skipped_held` across threads, `main_review`, catch-up, CI fix, waive re-send, and open-tab (and `held` in `team_request`), and listed in `RoundResult.held_prs` (`[{pr, repo, number, source, file?, label?}]`) with `source` set to `"file"` or `"label"`.
- **Team-request dispatch (`team_request_dispatch`)** — when `dry-run` or `auto`, evaluates every open PR in the round after regular `dispatch` and `ci_fix_inbox` and emits one entry per open PR in `RoundResult.team_request` (`{pr, repo, number, head_sha, kind, mode, team?, decision, reason?, pane_id?, machine?, tab_id?, outcome?, detail?, prompt?}`). Enforces holds (`held`), drafts (`draft`), stacked PRs (`stacked_pr`), other-machine / scope (`other_machine:<machine>`, `out_of_scope`), one prompt per tab per round (`already_dispatched_this_round`, retrying on the next round), ledger dedupe (`already_sent_for_head` when `team_request_once=head`, `already_sent_for_pr` when `team_request_once=pr`), `guard_daily_cap` (`daily_cap`), `guard_command` (`guard_command_failed`, with `PRSYNC_PR`, `PRSYNC_HEAD_SHA`, `PRSYNC_KIND`, and `PRSYNC_TEAM`), gate/lease, and `dispatch_max_parallel`. PRs without a matching pending team request record `no_team_request`. Prompts starting with `/` default (`team_request_delivery=auto`) to flattened single-line typed input (`herdr pane send-text` + `herdr pane send-keys enter`) and inspect post-send output for typed-only refusals (`refused_typed_only`) or failed starts (`no_skill_start`); refused or unstarted sends are recorded with those outcomes in the round entry and `dispatch_ledger_file` without marking the PR/head dispatched, so later rounds can retry or surface them. Live dispatches record a `team-request` entry in `dispatch_ledger_file`.
- **Dedupe across rounds** — sits on top of `dedupe_ttl` / `dedupe_scans` so back-to-back rounds never re-send the identical state for a `(PR, job kind)` (`threads`, `merge`, `ci-fix`), keyed by thread id + last comment id + head SHA. A new comment or a new head re-sends.
- **Quiet and rate-limit pauses** — after a round that dispatched nothing, the loop pauses for `loop_quiet_pause` (default `5m`; `0` disables). After a GitHub rate limit, the loop pauses until the reset time when known (from headers, cooldown output, or `gh api rate_limit`), with `loop_ratelimit_pause` (default `5m`) as the floor. Both pauses record `state: "paused"`, `pause_kind` (`quiet` or `ratelimit`), `pause_reason`, and `paused_until` in the heartbeat and `prsync doctor`, and honor early wake via `SIGUSR1` or `loop_wake_agentbus_name`.
- **Pre-round gate and early wake** — when `loop_pre_round_cmd` is set, it runs via direct argv (never `sh -c`) bounded by `loop_pre_round_timeout` before each round's dispatches. Exit `0` dispatches normally. Any non-zero exit, missing binary, start failure, or timeout logs at `WARN` (for execution errors), still scans and emits `RoundResult` with `gated: true` and `gate_reason` set to the first non-empty stdout line (or error summary), skips all dispatches (`dispatch`, `ci_fix_inbox`, and `bot_rereview`), and pauses for `retry_after=<RFC3339 or duration>` from stdout (clamped `>= 0` and capped by `loop_gate_pause_max`) or `loop_gate_pause`. While paused, `SIGUSR1` or an incoming message on `loop_wake_agentbus_name` (via `agentbus log --follow`) wakes the loop early, keeping the pause timer as fallback.
- **Config reload** — `loop` re-reads its config file at the start of each
  round (from round 2 onward) and immediately on `SIGHUP` (including while
  paused, without breaking the pause). Every reload parses and validates the
  file first, keeping CLI overrides (`--parallel`, `--dry-run`). On a parse
  or validation error, `loop` keeps the previous config and logs a `WARN`
  (`loop_config_reload_error`) naming the error. On success, changed keys are
  logged (`loop_config_reload`).
  - **Restart-only keys** (cannot change live): `state_file` (its directory
    holds the process-lifetime `loop.lock` and `loop.heartbeat.json` files).
    When `state_file` changes in the config file, `loop` keeps the previous
    value and logs `restart needed: state_file` (`loop_config_restart_needed`)
    while still applying other live key changes.
- **Locking** — holds an exclusive advisory `flock` on `loop.lock` (or
  `loop-<hash>.lock` when scoped to a config file) in the state
  directory (`filepath.Dir(state_file)`). A second loop for the same
  config refuses to start (`exit 3`).
- **Shutdown** — on `SIGTERM` or `SIGINT`, the active round runs to
  completion, the heartbeat file is removed, the lock is released, and
  `prsync loop` exits `0`.
- **Heartbeat** — writes `loop.heartbeat.json` (or
  `loop-<hash>.heartbeat.json`) atomically every `30s` and on round
  boundaries with `pid`, `config_path`, `round`, `state` (`starting`,
  `running`, `idle`, `sleeping`, `paused`), `started_at`, `updated_at`,
  `last_round_start`, `last_round_end`, and (when gated/paused)
  `last_gate_result`, `last_gate_reason`, `pause_kind`, `pause_reason`, and
  `paused_until`. A `paused` heartbeat with a live `pid` remains healthy
  until `paused_until` plus `10m`.
- **Watchdog (`--ensure`)** — cheap, idempotent check intended for an
  hourly timer or cron. When the heartbeat is fresh (at most `10m` old,
  or intentionally `paused` before `paused_until + 10m`) and its
  `pid` is alive, `--ensure` exits `0` immediately. Otherwise it launches
  `prsync loop` detached in a new session, forwarding `--config`,
  `--max-rounds`, `--pause`, `--parallel`, `--dry-run`, and `--log-level`.

Example systemd, launchd, and crontab definitions live in
[contrib/](../contrib/README.md).

### doctor

Runs built-in environment diagnostics (`gh`, `git`, `herdr`, plus
`loop`):

```bash
prsync doctor --config ./prsync.config
prsync doctor --config ./prsync.config --json --offline
```

The `loop` check inspects the heartbeat for `--config` (or any
`loop*.heartbeat.json` in the state directory when `--config` is omitted)
and reports one of three states: `running` (`ok`, including `paused`,
`last_gate`, `pause`, `pause_reason`, `paused_until`, and
`blocked_lease_holder` when present),
`stale heartbeat` (`warn` with hint to run `prsync loop --ensure`), or
`not running` (`ok`). When a workdir lease holder's agent has been
`blocked` longer than `lease_blocked_holder_after`, `doctor` also emits
a `lease-holder` warning naming the holder and checkout without taking
the lease over.

## Exit codes

| Code | Meaning |
|------|---------|
| 0 | Success. |
| 1 | `gate` is busy or the checkout is dirty (`dispatch --go` reports `gate_unsafe`). |
| 2 | Usage, config, or flag error. |
| 3 | Precondition or permanent failure: missing tool, `gh` not logged in or token invalid (`gh auth login`), herdr too old, lock failure, or dispatch failure. |
| 4 | Live dispatch timed out waiting on the gate or on settle. |
| 5 | Transient GitHub failure: rate limit (`GitHub rate limit; retry later`) or transient network/upstream error. Safe to retry later. |
