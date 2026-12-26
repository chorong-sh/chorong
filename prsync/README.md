# prsync

## Overview

`prsync` lists your open pull requests and matches each one to a
[herdr](https://herdr.dev/) tab. Herdr is a terminal multiplexer that runs coding agents.
Each PR title must carry a ticket ID (for example `PROJ-123`) that
equals that tab's label. A dry run prints JSON until you pass `--go`.

You need `gh` logged in (`gh auth login`), herdr 0.8 or later on
`PATH`, and those ticket IDs in the titles. `prsync` never reads a
GitHub token. Posting a comment does not need herdr.

## Quick start

```bash
go install github.com/chorong-sh/chorong/prsync/cmd/prsync@latest
cp prsync.config.example ./prsync.config
prsync scan --config ./prsync.config
```

A matched pull request looks like this. Other fields are in the
[reference](docs/reference.md).

```json
{
  "prs": [
    {
      "repo": "acme/widgets",
      "number": 123,
      "title": "[PROJ-123] Fix the widget",
      "identifier": "PROJ-123",
      "bucket": "needs_you",
      "tab": {"tab_id": "w2:tC", "pane_id": "w2:pC", "label": "PROJ-123"}
    }
  ]
}
```

`bucket` `needs_you` means reviewers still need a reply from you.
`pane_id` (`w2:pC`) is the agent pane and `tab_id` (`w2:tC`) is the
tab. A prompt is pasted into the pane. `rendered_prompt` is the text
a dry run would send.

```bash
prsync dispatch --config ./prsync.config --pr acme/widgets#123
prsync dispatch --config ./prsync.config --pr acme/widgets#123 --go
```

The first command changes nothing. `--go` sends that prompt.

## How matching works

The default `title_id_pattern` is `[A-Z]+-[0-9]+`. In
`[PROJ-123] Fix the widget` the identifier is `PROJ-123`. The default
`tab_label_template` is `{id}`, so the herdr tab label must be exactly
`PROJ-123`.

A label that is only `#42` matches pull request 42 in the GitHub
repository of that agent's checkout. `tab` is JSON `null` when nothing
matches. The usual cause is a title with no ticket ID, or a tab whose
label is not that ID.

## Concepts

- **bucket** — `needs_you` (your reply), `ready` (can merge), `waiting` (reviewers or CI), or `draft`.
- **gate** — whether another agent is busy in this checkout. A **busy signal** is why: working, a background job, a build tool, a decide question, or a workdir lease.
- **dedupe** — the same review comments are not sent again until `dedupe_ttl` (24h) or a new comment appears. `--force` sends anyway.
- **in-flight guard & ambiguous tabs** — live `dispatch --go` and `loop` share an `flock`-guarded in-flight registry (`in-flight.json`) in the state dir so concurrent processes skip already-active PRs or tabs (`skipped_in_flight`); when two or more open PRs match one tab label, none are dispatched (`skipped_ambiguous_tab`, listing the PRs).
- **dry run and --go** — the default prints the plan. `--go` sends, posts, or closes.
- **pane id and tab id** — `w2:pC` is the pane. `w2:tC` is the tab. Prompts go to the pane.
- **orphan tab** — a live agent whose pull request is gone, usually merged. `tabs --orphans` lists them.
- **round cache** — GitHub answers kept so the next scan can skip calls that cannot have changed. Deleting the file is safe.

[agentbus](../agentbus/README.md) holds the workdir lease and wakes a hibernated agent.
[decide](../decide/README.md) is the question list the gate reads.
[gh-nudge](../gh-nudge/README.md) reminds reviewers. prsync does not.

## Everyday workflows

Reply to review comments. Read the dry run, then send:

```bash
prsync dispatch --config ./prsync.config --pr acme/widgets#123
prsync dispatch --config ./prsync.config --pr acme/widgets#123 --go
```

Ask the agent to rebase (and force-push), to merge the base branch (and
push normally), or to fix red CI. `--hint` is a guess the agent must
check. `--rebase`, `--merge`, and `--ci-fix` do not combine:

```bash
prsync dispatch --config ./prsync.config --rebase --pr acme/widgets#123 --go
prsync dispatch --config ./prsync.config --merge --pr acme/widgets#123 --go
prsync dispatch --config ./prsync.config --ci-fix --hint 'job X failed: boom' --pr acme/widgets#123 --go
```

Post a conversation comment, or detect and re-post stale CI waives after
base merges (with `waive_comment_prefix` and `waive_repost=true`). No
herdr tab is required:

```bash
prsync comment --config ./prsync.config --pr acme/widgets#123 --body "please retry"
prsync comment --config ./prsync.config --pr acme/widgets#123 --body "please retry" --go
prsync comment --repost-waives --config ./prsync.config
prsync comment --repost-waives --config ./prsync.config --go
```

Close tabs for merged pull requests. Without `--go` this only prints.
`--go` closes the merged bucket, then reports Jira tickets that this
round unblocked:

```bash
prsync tabs --orphans --close-merged --config ./prsync.config
prsync tabs --orphans --close-merged --go --config ./prsync.config
```

Dispatch up to `N` PR tabs concurrently in one shared checkout (requires
`gate_lease=required` so agents serialize writes with `agentbus lease`),
or run continuously in rounds with `loop` (emitting `RoundResult` JSONL
with `needs_judgment` and `needs_judgment_count`) and an hourly
`--ensure` watchdog:

```bash
prsync dispatch --config ./prsync.config --go --parallel 3
prsync loop --config ./prsync.config --parallel 3
prsync loop --ensure --config ./prsync.config
prsync doctor --config ./prsync.config
```

## Commands

The global flag `--log-level` is `debug`, `info`, `warn`, or `error`
(default `info`, also `PRSYNC_LOG`). Every command except `logs` takes
it. Stdout stays JSON.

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
prsync service  <install|uninstall|start|stop|restart|status> [--backend auto|launchd|systemd|cron] [--mode daemon|schedule] [--interval D | --cron EXPR] [--config PATH] [--dry-run] [--no-load] [--json]
prsync version  [--json]
prsync update   [--check] [--ref REF] [--json]
prsync doctor   [--config PATH] [--json] [--offline]
prsync skill    [install|uninstall|status] [--agent A] [--scope S] [--dir D] [--dry-run] [--force] [--json]
```

| Flag                 | Effect                                                                          |
|----------------------|---------------------------------------------------------------------------------|
| `--go`               | Send, post, or close. Without it, the command only prints.                      |
| `--config PATH`      | Use this config file. It must exist.                                            |
| `--pr owner/repo#N`  | One pull request. Repeat the flag for more than one.                            |
| `--force`            | Send again even when dedupe would skip, or close when classification is unsure. |
| `--open-tabs`        | Open a herdr tab for an in-scope PR that does not have one.                     |
| `--parallel N`       | Run up to N PR dispatches in flight at once (needs `gate_lease=required`).      |
| `--ensure`           | Check the loop heartbeat and PID; exit 0 if healthy or start `loop` detached.   |
| `--log-level LEVEL`  | Global log verbosity. `logs` does not take it.                                  |

Common flags only. The full list is in the [reference](docs/reference.md).

## Configuration

Search order: `--config`, then `./prsync.config`, then
`~$HOME/.config/prsync/prsync.config`. Copy
[prsync.config.example](prsync.config.example) and edit it. Lines
are `KEY=VALUE`. A `#` starts a comment. Unknown keys are ignored.
`prsync loop` reloads the config file at the start of each round and on
`SIGHUP` without restarting (invalid edits keep the previous config with a
warning; `state_file` requires a restart and logs `restart needed: state_file`).

| Key                        | Default         | Notes                                                       |
|----------------------------|-----------------|-------------------------------------------------------------|
| `repos`                    | empty           | Space-separated `owner/repo`. Empty discovers open PRs.     |
| `author`                   | empty           | GitHub login. Empty asks `gh` for the current user.         |
| `title_id_pattern`         | `[A-Z]+-[0-9]+` | First match in the PR title is the ticket ID.               |
| `tab_label_template`       | `{id}`          | Tab label after substituting `{id}`. The match is exact.    |
| `dry_run`                  | `true`          | Without `--go`, commands only print. `false` is for cron.   |
| `dispatch_prompt_template` | built-in        | Review-comment prompt, or `@/path` to a file.               |
| `dispatch_ask_instruction` | route-neutral   | Text substituted for `{ask}` in the review-thread prompt.   |
| `dispatch_ask_to`          | empty           | Name substituted for `{ask_to}` in the ask instruction.    |
| `dispatch_park_mode`       | `off`           | `on`: a review job parks design threads and asks `dispatch_ask_to`. |
| `rebase_prompt_template`   | built-in        | Prompt used with `dispatch --rebase`.                       |
| `merge_prompt_template`    | built-in        | Prompt used with `dispatch --merge`.                        |
| `dispatch_catchup`         | `rebase`        | `merge`: built-in preambles and conflicts merge, never force-push. |
| `dispatch_catchup_when`    | `never`         | `approved`, `approved_or_threads`, or `conflicts`: auto-dispatch catch-up (`conflicts` skips `BEHIND`-only PRs and catches up only `DIRTY`/`CONFLICTING` approved PRs). |
| `dispatch_catchup_retry`   | `0`             | Go duration (`0` or empty disables): dedupe still-conflicting catch-ups on the same head inside this window before retrying. |
| `merge_state_retry_delay`  | `5s`            | Wait before retrying a single-PR view when `mergeable`/`mergeStateStatus` stays `UNKNOWN`. |
| `dispatch_rerequest`       | `on`            | `off`: built-in prompts omit reviewer re-requests.          |
| `dispatch_threads`         | `unaddressed`   | `unresolved`: dispatch every unresolved thread, including author-last threads. |
| `dispatch_hold_file`       | empty           | Tab-separated per-PR hold file (`owner/repo#N`, URL, or PR number in field 1) re-read each round; skips PRs as `skipped_held` alongside `guard_hold_labels`. |
| `dispatch_main_reviews`    | `off`           | `on`: dispatch PR-level review bodies (`main_review_states`) and optional top-level comments (`main_review_comments`) as `main_review` items. |
| `ci_fix_prompt_template`   | built-in        | Prompt used with `dispatch --ci-fix`.                       |
| `ci_fix_inbox`             | `<state_dir>/ci_fix_inbox` | Directory for CI-fix hint JSON requests (gated by `policy_ci_fix`). |
| `ci_ignore_checks`          | empty           | Check names left out of `ci_state`.                         |
| `ci_only_checks`            | empty           | When set, only these checks feed `ci_state`.                |
| `dispatch_max_parallel`     | `1`             | Concurrent PR tabs during `dispatch --go` (`>1` needs `gate_lease=required`, refuses `lease_provider!=off`). |
| `dispatch_lease_instruction` | agentbus lease  | Prepended to prompts when `dispatch_max_parallel > 1` (safe reads before claim; release before waiting). |
| `lease_blocked_holder_after` | `10m`           | Warn in `gate`, `loop`, and `doctor` when a lease holder stays `blocked` longer (`0` disables). |
| `dedupe_ttl`                | `24h`           | How long the same comments stay deduped.                    |
| `dedupe_scans`             | `0`             | Later scans that also expire dedupe. `0` ignores the count.        |
| `waive_comment_prefix`     | empty           | Exact first line marking a CI waive comment. Empty turns it off.   |
| `waive_authors`            | empty           | Space-separated logins whose waives count. Empty means any author. |
| `waive_checks`             | empty           | Comma-separated check names a waive covers (for re-posting).       |
| `waive_require_green`      | empty           | Comma-separated check names that must be green before re-posting.  |
| `waive_repost`             | `false`         | Allow `comment --repost-waives` for `base-only` stale waives.      |
| `waive_max_per_pr`         | `3`             | Cap on waive re-posts per PR.                                      |
| `bot_rereview`             | `off`           | `off` / `dry-run` / `auto` (`maintain` and `loop`) to request bot re-review once per head when its threads are resolved. |
| `bot_rereview_login`       | empty           | Bot GitHub login (required when `bot_rereview` is `dry-run` or `auto`). |
| `bot_rereview_body`        | empty           | Comment body posted to ask the bot to review again (required when `bot_rereview` is `dry-run` or `auto`). |
| `team_request_dispatch`    | `off`           | `off` / `dry-run` / `auto` (`loop`) to prompt a PR's tab when a configured reviewer team is requested. |
| `team_request_teams`       | empty           | Comma-separated `org/slug` teams that trigger `team-request` dispatches (required when on). |
| `team_request_prompt_template` | empty       | Inline or `@/path` Go `text/template` for `team-request` prompts (required when on). |
| `team_request_once`        | `head`          | `head` (once per head SHA) or `pr` (once per PR) ledger dedupe for `team-request`. |
| `team_request_delivery`    | `auto`          | `auto` (typed input for leading `/` commands), `typed`, `single-line`, or `prompt`. |
| `loop_pre_round_cmd`       | empty           | Optional argv gate command run before each `loop` round's dispatches; non-zero scans, dispatches nothing, and pauses. |
| `loop_pre_round_timeout`   | `30s`           | Timeout for `loop_pre_round_cmd` (timeouts and exec errors count as gated). |
| `loop_gate_pause`          | `5m`            | Default `loop` pause when gated without `retry_after=`; `SIGUSR1` or `loop_wake_agentbus_name` wakes early. |
| `loop_gate_pause_max`      | `1h`            | Cap on `retry_after=<RFC3339 or duration>` from `loop_pre_round_cmd`. |
| `loop_quiet_pause`         | `5m`            | Pause after a `loop` round that dispatched nothing (`0` disables). |
| `loop_ratelimit_pause`     | `5m`            | Minimum pause floor after a GitHub rate limit (pauses until reset when known). |
| `loop_wake_agentbus_name`  | empty           | Optional agentbus name monitored while paused to wake `loop` early. |
| `loop_round_hook`          | empty           | Optional argv command run after each `loop` round with `RoundResult` JSON on stdin (failures logged, never fatal). |
| `loop_round_hook_timeout`  | `30s`           | Timeout for `loop_round_hook`.                                     |
| `loop_round_log`           | empty           | Optional file path where `loop` appends one formatted line per round. |
| `loop_round_format`        | built-in        | Go `text/template` over `RoundResult` fields for `loop_round_log`. |

Every other key is in the [reference](docs/reference.md).

For example, a team using an agent manager can set
`dispatch_ask_to=review-manager` and
`dispatch_ask_instruction=send the question with a recommended option to {ask_to} over the message bus; never wait silently in your own screen`.
Custom dispatch prompt templates can use `{ask}` and `{ask_to}` too.

With `dispatch_park_mode=on` as well, a review job (`dispatch --job`)
does not wait in its tab for a design answer: the agent pushes the
mechanical threads, asks `review-manager` over the agent bus, and parks
the design threads until it replies. A manager's reply resumes the
work; it is never the user's approval. See
[Park mode](docs/jobs.md#park-mode).

## Exit codes

| Code | Meaning                                                                         |
|------|---------------------------------------------------------------------------------|
| 0    | Success.                                                                        |
| 1    | `gate` is busy or the checkout is dirty. `dispatch --go` reports `gate_unsafe`. |
| 2    | Usage, config, or flag error.                                                   |
| 3    | Missing tool, auth failure, herdr too old, or a dispatch failure.               |
| 4    | Live dispatch timed out waiting on the gate or on settle.                       |
| 5    | Transient GitHub failure: rate limit or network/upstream error (retry later).   |

## Security

- `prsync` never calls `gh auth token` and never prints the environment. Auth is the `gh` login you already have, plus the local herdr socket.
- `comment --go` posts the body as a GitHub comment. Dry-run first.
- `tabs --orphans --close-merged --go` closes tabs that are still in the merged bucket. `no_pr` and `unknown` tabs are not closed unless you also pass `--force` on an all-~no_pr~ or `unknown` result.
- After a live close, `jira issue view` runs read-only. A failed check does not change the close result, and it does not mark a ticket as free to start.
- Review text is pasted into the prompt. prsync does not run it. The agent might follow whatever the review says.
- The config file is not sourced as shell.
- JSON on stdout can contain review bodies and logins.
- Two live dispatches on one `state_file` over NFS are not supported.

## Further reading

- [Reference](docs/reference.md) — every flag, config key, and JSON field.
- [More than one machine](docs/multi-machine.md) — remote herdr servers, one watcher each, and opening tabs.
- [Gate](docs/gate.md) — busy signals, the workdir lease, and what `dispatch --go` waits for.
- [Jobs](docs/jobs.md) — `scan --emit-jobs`, `dispatch --job`, and the rebase on GitHub.
- [Team cover](docs/team-cover.md) — suggested reviewers. Off until `team_cover=true`.
- [Internals](docs/internals.md) — the round cache, lock files, the smoke test, and development.
- [Services and cron](contrib/README.md) — systemd user units, launchd plists, and crontab for `prsync loop` and `--ensure`.
