Only needed if several agents share one git checkout.
The lease says which agent may change that checkout right now; everyday commands are in [the agentbus guide](../README.md).

# Workdir lease

Several agents can share one checkout. The lease says who may change
it right now. Each machine lists its guarded checkouts, the git
top-levels that need the lease, in its config:

```toml
lease_checkouts = ["/home/u/src/repo"]
```

Every `lease` subcommand but `hook` and `install-hook` takes `--path` (default: the current
directory, resolved to its git top-level) and `--json`. The checkout
key is `<machine>:<git top-level>`, such as `local:/home/u/src/repo`.
`--path` must exist for every subcommand except `check` (which resolves through
ancestors for files not created yet). A `<machine>:<abs path>` key uses the path
when `<machine>` is this machine (`local` on the hub) and is refused otherwise.
A path outside every guarded checkout, or in a separate repository or
worktree nested inside one, is not guarded.

```bash
agentbus lease claim --for 40m --why "issue 623"
agentbus lease extend --for 20m
agentbus lease leave
agentbus lease status --all
agentbus lease check --path src/main.go
agentbus lease in-use /home/u/src/repo
agentbus lease release
agentbus lease adopt
agentbus lease takeover
agentbus lease pause --with w1:p2
agentbus lease unshare w1:p2
agentbus lease resume --as-is
agentbus lease install-hook
```

| Subcommand | What it does |
|------------|--------------|
| `claim --for <d> [--urgent] [--why <text>]` | Take a free checkout, or join its queue. Never blocks. Prints `granted <checkout> until HH:MM; checkout on <branch>` (or `checkout at <sha> (detached)`) or `queued for <checkout>, position N (holder X, bid ends HH:MM, ...)` followed by the same `holder:` line `status` prints (showing pane state and overdue time). Re-claimed by the same holder within 1 hour of a release that switched branches, it adds `(you were on <branch> when you released at HH:MM)`; `--json` adds `branch` and `previous_branch`. |
| `extend --for <d>` | Holder only. Move the soft deadline to now plus `--for`. |
| `leave` | Leave the queue, or hand a `needs-adopt` lease on without adopting. |
| `status [--all]`, `status --guarded` | Holder (with live pane state `busy`, `idle`, `gone`, or `unknown` with adapter error detail, bid end, and `overdue by X`), state, `takeover blocked:` reason when overdue/dead, and queue. `--all` lists every checkout the daemon has seen. `--guarded` only tells whether `--path` is in a guarded checkout, from this machine's `lease_checkouts`, without contacting the daemon or hub; it exits 0 either way, and `--json` prints `{"guarded": true, "checkout": "<key>"}` or `{"guarded": false}`. Tools such as prsync use it to skip unguarded checkouts. |
| `check` | Exit 0 when you hold the lease or the path is not guarded, 1 with a one-line reason when you do not, 3 when it cannot tell. |
| `in-use <path>` | Read-only workspace check (never starts the daemon). Canonicalizes `<path>` and each lease checkout on this machine (`local` or `machine` in hub mode) and matches on whole path components (`/a/b` covers `/a/b` and `/a/b/c`, not `/a/bc`). Prints one short line and exits `0` (`in use: lease`) when a `held`, `paused`, `releasing`, or `needs-adopt` lease covers `<path>`, `1` (`not in use`) when none does, or `2` on any doubt (missing path, unreachable daemon/hub, parse failure, unknown state, or 5s timeout). |
| `release` | Holder only. Leave the checkout clean on the default branch and hand it to the next waiter, or hand a `needs-adopt` lease on without adopting. See [Release](#release). |
| `adopt [--force]` | `needs-adopt` leases only (refuses `held`, `releasing`, and `paused`): the needs-adopt holder, or the user from a plain terminal pane or outside herdr. Save leftovers to a backup ref, then reset the checkout. See [Takeover and adopt](#takeover-and-adopt). |
| `takeover [--force]` | The user only (plain terminal pane or outside herdr). Escape hatch to move a stale/overdue, session-mismatched, or gone-pane `held`, `releasing`, or assigned `needs-adopt` lease to `needs-adopt` with a backup ref (evicting the holder without requeuing it), regardless of `lease_takeover`, queue length, or `pane unknown` (`--force` also takes over a live non-overdue holder). See [Takeover and adopt](#takeover-and-adopt). |
| `pause [--with <pane or name>]...` | The user only. Take the checkout, or go to the front of the queue and ask the holder to release. See [User pause and resume](#user-pause-and-resume). |
| `unshare <pane or name>...` | The user only. Take panes off the pause's `--with` list. |
| `resume [--as-is]` | The user only. Release for the user. |
| `hook` | The `PreToolUse` hook (Claude Code and Antigravity). See [Enforcement hook](#enforcement-hook). |
| `install-hook [--write] [--agent <claude\|antigravity\|all>]` | Print the hook and its settings entry; `--write` installs them. |

The queue puts the user first, then `--urgent` claims, then the rest,
each in arrival order. Claiming again as the holder or a waiter keeps
the place and updates `--for` and `--why`. A free checkout whose tree
is dirty, or has a rebase, merge, cherry-pick, or revert in progress,
is granted in state `needs-adopt`; `check` refuses it until it is
adopted. `check` on an unguarded path reads only the local config and
never contacts the daemon.

When a claim joins the queue of a `held` lease, the daemon tells the
holder once, from `agentbus`, with the queue length after the claim and
the waiter's name (or handle), `--why`, and `--for`:

```text
[lease] 1 waiting for local:/home/u/src/repo: ops/bob (issue 624, for 30m). Release when you can: agentbus lease release
```

Without `--why` the parentheses hold only `for 30m`. Claiming again
while queued tells nobody, and a holder granted later is not told about
waiters already queued. The user's hold is never told, a holder past
its bid gets the check-in instead (see [Soft deadline and check-in](#soft-deadline-and-check-in)),
and the user's own queued `pause` sends only its ask. Each notice is a
`lease_notify_waiting` event naming the holder, the waiter, and the
queue length.

A notice not sent is a `lease_notify_skipped` event, with the waiter as
its actor and `holder <holder>; reason <reason>; queue <n>` as its
detail. The reason is `user-holder` (the user holds or paused the
checkout), `job-holder` (a job holds it; see below), `past-deadline`
(the holder is past its bid), or `repeat` (the waiter claimed again
while queued). Each holder, waiter, and
reason is logged once while that holder keeps the lease, so ten repeat
claims leave one line; a new holder starts afresh, and a daemon restart
may log one more. The user's own queued claim logs nothing. ~agentbus
log --event lease_notify_skipped~ answers why a holder was not told.

`status --json` prints this shape, which other tools read and which
stays stable. `--all` prints an array of them. `state` is `free`,
`held`, `paused`, `releasing`, or `needs-adopt`. `holder` is absent
when the checkout is free. `name` is the registered name, or empty.

```json
{"checkout": "local:/home/u/src/repo", "state": "held",
 "holder": {"handle": "...", "name": "...", "since": "RFC3339",
            "deadline": "RFC3339", "why": "...",
            "pane": "busy|idle|gone|unknown (agent holders only)",
            "pane_detail": "... (when pane is unknown)"},
 "queue": [{"handle": "...", "name": "...", "urgent": false,
            "for": "40m", "since": "RFC3339"}],
 "backup_ref": "... (only when there is one)",
 "with": ["... (panes the user's pause is shared with, when any)"],
 "takeover": "log|on",
 "takeover_blocked": "... (only when overdue/dead and auto-takeover is blocked)"}
```

The daemon keeps lease state in `leases.json` in its state directory,
so a restart keeps holders, queues, and deadlines. Every claim, grant,
extend, leave, release, and skip is a `lease_claim`, `lease_grant`,
`lease_extend`, `lease_leave`, `lease_release`, or `lease_skip` event
in the event log, with the checkout key as its name, and so are the
`lease_notify_waiting` and `lease_notify_skipped` notice events above.
A tool call the [enforcement hook](#enforcement-hook) denies is a
`lease_hook_deny` event.

## Lease in hub mode

On a second machine in hub mode, `lease` does not run on the hub. It
runs here, on the checkout's machine: `lease_checkouts` is read from
this machine's config, so an unguarded path costs no hub call, and the
git top-level, the clean/mid-operation check, release's and adopt's git
steps, and adopt's process check all run here. The checkout key is
`<machine>:<top-level>`, such as `linux2:/home/u/src/repo`. Only the
lease request and what the CLI found (the tree state, a failed pull,
the backup refs, the processes `--force` went past) go to the hub. The
hub's daemon never runs git or looks at processes for a checkout on
another machine.

The request goes over the tunnel socket when the hub answers there,
with the caller's handle, as for the other tunnelled commands.
Otherwise it goes over ssh to `agentbus lease forward` on the hub, a
hidden subcommand that reads the request as JSON on stdin, hands it to
the hub's daemon with `AGENTBUS_AS_HANDLE` (from a herdr pane) as the
caller, and prints the daemon's reply as JSON. The holder is the
caller's handle as `agentbus whoami` resolves it in hub mode. ~pause
--with~ and `unshare` turn a pane id on this machine into its
`herdr:<machine>/...` handle first; names and handles go as they are.

A hub that cannot be reached fails a lease command with ~hub <target>
unreachable: host unreachable~ or ~authentication locked (unlock your
SSH/gpg agent)~. `lease check` and the lease hook give up within 3
seconds and allow, with that cause and `allowing` on stderr. The
hook's cache is on this machine; `release`, `resume` and `unshare`
drop it here, and a takeover on the hub leaves it to expire.

## Job holder

A job that needs a checkout holds its lease while it runs (see
[the job queue](jobs.md#checkout-lease)). The holder is
`job:<id>`, with `why` naming the runner and its machine:

```text
local:/home/u/src/repo: held
holder: job:j-42, since 10:02, why: runner tiger-runner on local
```

A job has no pane and no bid: it is never checked in on, taken over, or
told of waiters, and the user's `pause` queues without an ask. Agents
queue behind it as usual; when the job ends, the next waiter is granted
and woken. Only the job queue releases it.

## Release

`lease release` runs its git steps in the CLI, on the checkout's
machine:

1. Refuse when the tree is dirty (modified, staged, or untracked and
   not ignored), listing the files. Unpushed commits on a branch are
   fine.
2. Refuse when a rebase, merge, cherry-pick, or revert is in progress.
3. `git switch` to the default branch, the one `origin/HEAD` points at
   (set it with `git remote set-head origin --auto`), then ~git pull
   --rebase --prune~. A failed pull is reported and the release goes
   ahead; a pull that stops mid-rebase is aborted so the tree stays
   clean. A failed switch keeps the lease with you. In a linked
   worktree whose default branch another worktree has checked out, or
   is stopped in a rebase of, git refuses the switch. Release detaches
   at `origin/<branch>` instead (`switched <from> -> origin/<branch>
   (detached)`), and the pull step fetches and detaches at the fetched
   tip. A failed fetch is reported as a failed pull and the release
   goes ahead. Neither detach overwrites an ignored file that the
   other commit tracks: the switch or the pull fails and the file stays.
4. Tell the daemon, which grants the next waiter. While the git steps
   run, the state is `releasing`.

Known limits of the detach in a linked worktree:

- A `remote.origin.fetch` that leaves out the default branch leaves the
  cached `origin/<branch>` as it was. The checkout is handed over at that
  commit, and the pull reports `already up to date`.
- A branch that another worktree is bisecting is not recognised, nor is
  a sibling worktree whose path contains a newline. The switch fails and
  the lease stays with you, as before the detach existed.
- A force-pushed default branch is reported as `pulled: rebased`,
  although the detach only moved HEAD.

The daemon grants the first waiter whose pane is not `gone` and drops
the gone ones from the queue. The new holder gets an agentbus message
from `agentbus`:

```text
[lease] granted local:/home/u/src/repo until 10:40 (for: issue 624). Release with: agentbus lease release
```

With nobody waiting, the checkout becomes `free`. A failed pull is
the `lease_release` event's reason.

If the holder's lease is `needs-adopt`, `release` (or `leave`) skips the
clean check and runs no git commands. Because the leftovers do not belong
to this holder, they stay untouched on disk and the lease passes on still
`needs-adopt` with the same `backup_ref` — granted to the first live
waiter (with a wake message telling it to run `agentbus lease adopt`), or
left `needs-adopt` with no holder if nobody is waiting. The hand-on is
logged as a `lease_release` or `lease_leave` event.

## Soft deadline and check-in

The `--for` bid is soft: it never cuts anyone off by itself. When a
holder's bid ends, the daemon sends it a check-in from `agentbus`:

```text
[lease] your bid on local:/home/u/src/repo ended. Run 'agentbus lease extend --for <d>' or 'agentbus lease release'.
```

Then, every check interval, it reads the holder's herdr state:

- `working` or `blocked`: extend the bid silently by one interval. The
  check-in is sent again at most every `lease_checkin_repeat`.
- `idle`, `done`, or `no-agent`, with no `extend` or `release` since
  the check-in: start a silence timer. After `lease_idle_grace` of
  continued idle and silence, take over.
- `unknown` (the machine cannot be reached): never take over; keep
  waiting. The silence timer starts over.

With nobody queued, a live overrun holder is checked in on once and then
left alone; an overdue holder whose pane is `gone` is reclaimed
automatically as unassigned `needs-adopt` (with `lease_takeover = "on"`)
so a dead pane does not stall `factory gate` or wait for a manual waiter.
A holder whose pane is `gone` while a waiter is queued is taken over at
once, without waiting for the bid to end. The
user's hold and a job's are never checked in on. `extend` or claiming again resets
the check-in. A lease left `releasing` by a release that died midway
gets the same rules as `held`, so it never blocks the queue; the holder
can still run `release` again.
When an overdue or dead-pane lease has not been reclaimed, `lease status`
(and `agentbus report-failure`) prints a `takeover blocked:` diagnostic
naming why (such as `pane unknown (<adapter error>)`, `0 queued`, or
`lease_takeover=log`).

Each check-in and silent extend is a `lease_checkin` or
`lease_auto_extend` event. The timers are kept in `leases.json`, so
they survive a daemon restart; a takeover decided but not carried out
before a restart is carried out on the next check. All of this
takeover runs only with `lease_takeover = "on"`; see below.

The daemon reads the timing from its config:

```toml
lease_check_interval = "2m"   # how often, and how far a working holder is extended
lease_checkin_repeat = "15m"  # least time between check-ins
lease_idle_grace = "5m"       # idle and silent this long: take over
lease_takeover = "log"        # "on" carries out takeovers; "log" (default) only logs them
lease_notify = ["ops/coord"]  # bus names told on would-take-over or real takeover (default: none)
lease_notify_repeat = "1h"    # least time between repeat lease_notify alerts
```

## Staged rollout: `lease_takeover`

agentbusd has no config reload, so turning on `lease_checkouts` needs a
restart. `lease_takeover` keeps that restart from also turning on
takeover. It is `"log"` by default, and takeover runs only when it is
exactly `"on"`. A missing key is `"log"`; any other value is `"log"`
too, with a warning at start naming the key and the value, and the
daemon still starts.

With `"log"`, a takeover the daemon would carry out is not: the state,
the holder, and the queue stay as they are, no backup ref is named, and
nobody gets a takeover message or a decide note. Instead the daemon logs one
`lease_would_take_over` event with the checkout, the holder, the reason,
and the first waiter. It logs it once per holder: again only after the
holder claims or extends, the holder changes, or the lease is released.
When `lease_notify` lists bus names (or handles), the daemon sends one
bus message to each name whenever it decides a would-take-over in `"log"`
mode or carries out a real takeover in `"on"` mode. Each notice includes
the checkout, holder handle and name, reason (`pane gone`, `adopter pane gone`,
or idle past the bid), how far past the bid (`overdue by X`), the first
waiter, and the exact command to act (`agentbus lease pause --path ...` or
`agentbus lease adopt --path ...`). Notices are deduplicated per holder
and reason and repeat at most once per `lease_notify_repeat` (default `1h`).
With `lease_notify` empty or unset, no bus notice is sent.
A takeover that a run with `"on"` decided but did not carry out is not
carried out either. Everything else stays on: check-ins, silent
auto-extend, granting a dirty free checkout as `needs-adopt`, and ~lease
adopt~ for any `needs-adopt` lease, including one left by an earlier run
with `"on"`.

The effective mode is visible: agentbusd prints `lease_takeover=<mode>`
to stderr at start and records it in the `start` event, `lease status`
prints `takeover: log` or `takeover: on`, and `lease status --json` has
a top-level `"takeover"` field (with `--all`, on each element).

## Takeover and adopt

A takeover never loses uncommitted work. The daemon runs no git: it
names a backup ref, ~refs/lease-backup/<UTC time>-<old holder name or
pane>~, tells the old holder

```text
[lease] taken over from you: local:/home/u/src/repo; your uncommitted work will be saved to refs/lease-backup/20261110T094500Z-ops-alice
```

and grants the first waiter whose pane is not `gone` in state
`needs-adopt`, with a wake message that says to run ~agentbus lease
adopt~ first. `check` refuses everyone, the adopter included, until
the adopt is done. `status --json` carries `backup_ref` while the state
is `needs-adopt`. When `decide` is on the daemon's `PATH`, the user
also gets a relay item in the decide inbox (~decide ask --long-lines
--owner agentbus~) naming the checkout. A decide without
`--long-lines` gets the same ask without it.

If the adopter's pane goes `gone` before it adopts, the lease passes to
the next waiter, still `needs-adopt` with the same backup ref. With
nobody waiting it stays `needs-adopt` with no holder, and the next
`claim` gets it. An overdue `needs-adopt` lease is also reclaimed
automatically (with `lease_takeover = "on"`) when the adopter's pane is
`gone`, its session UUID no longer matches the live pane, or it stays
idle and silent past `lease_idle_grace`.

`lease adopt` runs on the checkout's machine:

1. **Process check.** Refuse, keeping the lease `needs-adopt` with you,
   while a process still has its working directory inside the checkout
   (Linux: `/proc/*/cwd`; macOS: `lsof`), naming each one, such as
   `make (pid 4242)`. Ignored: interactive shells (`sh`, `bash`, `zsh`,
   `fish`), agent CLIs (`claude`, `codex`, `gemini`, `agy`, `opencode`, and `node` or `bun`
   running one), editors and pagers (`emacs`, `vim`, `nvim`, `less`),
   `agentbus`, and the adopt's own chain of parent processes.
   `lease_ignore_procs` replaces that list, and a refusal prints a
   ready-to-copy `lease_ignore_procs = [...]` line with the blocking
   programs added. Programs in `lease_warn_procs` are printed as a
   warning on stderr without blocking adopt. `adopt --force` prints the
   blockers and goes on.
2. **Save leftovers.** When the tree is dirty or a rebase, merge,
   cherry-pick, or revert is in progress, commit the whole working tree,
   untracked files included, through a temporary index, to the backup
   ref. Its parents are `HEAD` and the index as it was, and its message
   records the branch, the operation's state, and the changed files.
   Then abort the operation; if the abort brings back changes (a
   rebase's autostash), save those too, as `<ref>-2`. Ignored files are
   neither saved nor removed. A ref is never overwritten, never a
   branch, and `git stash` is never used.
3. **Reset.** `git reset --hard`, `git clean -d`, switch to the default
   branch, and `git pull --rebase --prune`. A failed pull is reported
   and the adopt goes ahead; any earlier failure leaves the lease
   `needs-adopt` with you.
4. The lease becomes `held` by you.

The user may always run `adopt` from a plain terminal pane (with no
running agent) or from outside herdr; the checkout is then held by
`user`, and a live non-overdue agent that was to adopt goes back to the
front of the queue (an overdue or gone/session-mismatched adopter is
dropped instead so `resume` does not re-grant a stuck `needs-adopt`
holder). `adopt` only applies to `needs-adopt` leases (it refuses `held`,
`releasing`, and `paused` leases).

To recover a stale or wedged `held`, `releasing`, or assigned
`needs-adopt` lease manually — even when `lease_takeover = "log"`, `0`
waiters are queued, or the holder's pane reports `unknown` — run
`agentbus lease takeover` from a plain terminal pane or outside herdr
(pass `--force` if the holder is still live and before its bid end, or
is a job). That moves the lease to `needs-adopt` with a backup ref
(evicting the current holder without requeuing it and granting the first
live waiter if any, else unassigned). Then run `agentbus lease adopt` to
save leftovers and reset the checkout, followed by `agentbus lease
resume` to free it.

`lease status` lists the checkout's backup refs; the tool never deletes
them. Look at one with `git show <ref>` or `git log -p <ref>`, and get
the files back with `git restore --source <ref> -- <path>`. Takeovers
and adopts are `lease_takeover` and `lease_adopt` events.

```toml
lease_ignore_procs = ["sh", "bash", "zsh", "fish", "claude", "codex", "gemini", "agy", "opencode", "emacs", "vim", "nvim", "less", "agentbus"]
lease_warn_procs = ["python3", "tail"]  # optional: print as warning without blocking adopt
```

### When adopt refuses

When `agentbus lease adopt` refuses because processes still have their
working directory inside the checkout:

1. **Read the blockers.** Check each listed program and PID. A running
   build, test suite, or git command can corrupt the tree if `adopt`
   resets underneath it — wait for it to finish or stop it first.
2. **When `--force` is safe.** If none of the listed processes is writing
   to the working tree (for example an idle browser renderer, a background
   daemon, or a `sleep`/`tail` that merely inherited the checkout as its
   cwd), `agentbus lease adopt --force` is safe. Leftovers are always
   committed to the backup ref before anything is cleaned, whether or not
   `--force` is used.
3. **Stop repeat refusals.** To ignore harmless programs permanently, copy
   the `lease_ignore_procs = [...]` line printed in the refusal into your
   config (or list them in `lease_warn_procs` to keep seeing a warning
   without blocking).
4. **Hand the lease on instead.** If you do not want to adopt (or are not
   sure whether a blocker is still writing), run `agentbus lease release`
   (or `agentbus lease leave`). That runs no git or clean check and hands
   the lease on still `needs-adopt` with the same backup ref so you are
   never stuck holding it.

## User pause and resume

The user takes the checkout with `agentbus lease pause` and gives it
back with `agentbus lease resume`. Both, and `unshare`, are refused from
a herdr pane that runs an agent (any state but `no-agent`) and allowed
from a plain terminal pane or from outside herdr. This guards against
mistakes; it is not security.

- `pause` on a free checkout makes it `paused`, held by `user` with no
  deadline.
- `pause` while an agent holds it puts `user` at the front of the queue
  and sends the holder, at once:

  ```text
  [lease] the user asked for local:/home/u/src/repo; please finish up and release
  ```

  The ask counts as the holder's check-in and its bid ends then, so the
  check-in rules above follow: a working holder is extended, an idle
  and silent one is taken over (with `lease_takeover = "on"`). When the
  checkout is later granted to the user, the user gets a decide note
  when decide is on the daemon's `PATH`.
- The user's hold is never checked in on and never taken over, with
  either `lease_takeover` mode.
- `pause --with <pane or name>` (repeatable; a herdr pane id, a
  registered name, or a handle) lets those agent panes edit under the
  pause: `check` passes for them, but they cannot `release`, `extend`,
  or `resume`. `pause --with X` while already paused or queued adds X;
  `unshare X` removes it. `status` shows the list as `with`.
- `resume` is `release` for the user: the same clean check, switch to
  the default branch, and pull, so the next holder starts clean. The
  `with` list clears and the next waiter is granted and woken.
  `resume --as-is` skips the switch and pull, for a checkout the user
  leaves on a branch on purpose; a dirty tree is still refused.
  `resume` also works after the user adopted. While the user is still
  queued, `resume` withdraws the pause without touching the tree.

Pauses, resumes, `--with`, and unshares are `lease_pause`,
`lease_resume`, `lease_with`, and `lease_unshare` events. The `with`
list is kept in `leases.json`.

## Enforcement hook

`agentbus lease hook` is a `PreToolUse` hook for Claude Code and
Antigravity (`agy`) that refuses changes to a guarded checkout from a
pane that does not hold its lease. You install it; no command edits your
settings on its own. `agentbus lease install-hook [--agent
<claude|antigravity|all>]` prints the script and the settings entry and
writes nothing (default `--agent claude`). `agentbus lease install-hook
--write` saves the script and adds the entry once:

- **Claude Code** (`--agent claude`, default): saves
  `~/.claude/hooks/agentbus-lease.sh` and adds this entry to
  `hooks.PreToolUse` in `~/.claude/settings.json`:

```json
{"matcher": "Edit|Write|MultiEdit|NotebookEdit|Bash",
 "hooks": [{"type": "command", "command": "/home/u/.claude/hooks/agentbus-lease.sh"}]}
```

- **Antigravity** (`--agent antigravity`): saves
  `~/.gemini/config/hooks/agentbus-lease.sh` and merges an
  `"agentbus-lease"` entry into `~/.gemini/config/hooks.json` with a
  `PreToolUse` matcher covering `write_file`, `edit_file`,
  `write_to_file`, `replace_file_content`, `multi_replace_file_content`,
  and `run_command`. When blocked, `agentbus lease hook` emits
  `{"decision":"deny","reason":"..."}`.

What it checks:

- Claude Code `Edit`, `Write`, `MultiEdit`, and `NotebookEdit`, and
  Antigravity `write_file`, `edit_file`, `write_to_file`,
  `replace_file_content`, and `multi_replace_file_content`, on a file
  inside a guarded checkout.
- Claude Code `Bash` and Antigravity `run_command` that run a git command
  that changes a checkout: `checkout`,
  `switch`, `commit`, `merge`, `rebase`, `reset`, `stash` (not ~stash
  list~ or `show`), `pull`, `cherry-pick`, `revert`, `am`, `apply`,
  `clean`, `restore`, `rm`, `mv`, `add`, `tag` (not a bare or `-l`
  listing), `branch -d/-D/-m` (and `-M`, `-c`, `-C`, `-f`), and
  `worktree` (not `worktree list`, not `worktree prune`, not
  `worktree add` to a path outside every guarded checkout without `-B`,
  `-f`, or `--force`, and not `worktree remove` targeting a single
  resolvable path outside every guarded checkout, including with `-f` or
  `--force`), in
  the tool's working directory, a
  `cd` or `pushd` target, or a `git -C`, `--work-tree`, or `--git-dir`
  target. The reading is conservative: it splits at `;`, `&&`, `||`,
  `|`, `&`, parentheses, backticks, and newlines, skips heredoc bodies
  (`<<WORD`, `<<'WORD'`, `<<-WORD`) as data, skips `NAME=value`,
  `env`, `command`, `exec`, `nohup`, and `time`, and reads `sh -c` and
  `bash -c` scripts. A git command joined to a `cd` purely by top-level
  `&&` (no `|`, `||`, `;`, newline, `&`, or `(...)` in between, including
  inside `(cd ... && git ...)`) counts only in the `cd` target; after
  `;`, newlines, `||`, pipes, or a subshell boundary it counts in both
  the `cd` target and the starting directory. Literal `~`, `$HOME`, and
  `${HOME}` prefixes on `cd`/`pushd` targets resolve against `HOME`;
  when a `cd`/`pushd` target cannot be resolved statically (such as a
  shell variable or `cd -`), the command falls back to the prior
  directory and the deny reason names the unresolved target and suggests
  a literal path. Read-only git (`status`,
  `log`, `diff`, `show`, `fetch`, `clone`, ...) and any other program
  pass.

A matched call runs the `lease check` logic. When the caller does not
hold the lease (and is not on the user's `--with` list), the call is
denied with the reason and the hint ~agentbus lease claim --for
<duration>~. A `needs-adopt` checkout is denied to everyone, the
adopter too, until `agentbus lease adopt` succeeds.

Each denial is a `lease_hook_deny` event, so ~agentbus log --event
lease_hook_deny~ shows what the hook stopped. Its name is the checkout
key, its actor the caller's pane handle, and its detail the holder, the
lease state, the tool, and the target: the file path relative to the
checkout root, or the git command, such as `git switch`. In hub mode
the hub logs it and adds the caller's machine. The event is written
while answering the same check; a log that cannot be written does not
change the answer. Allows, answers from the cache, and a plain ~lease
check~ are not logged.

It is fast and fails open:

- A path outside every guarded checkout is decided from the local
  config, with no daemon call.
- "You hold it" is cached for 30 seconds per pane and checkout in
  `$XDG_RUNTIME_DIR/agentbus/lease-cache`. The daemon drops a
  checkout's cache on `release`, `resume`, `unshare`, and takeover. A
  denial is never cached.
- When agentbusd does not answer within 3 seconds, the call is allowed
  with `agentbus lease hook: ...; allowing` on stderr. The hook never
  starts the daemon. In hub mode the 3 seconds cover reaching the hub,
  over the tunnel or ssh, and the warning names the cause, such as
  `host unreachable` or `authentication locked`.

Not covered, by design: `sed -i` and other in-place edits by programs,
shell redirects (`>`, `>>`, `tee`), and editors you run yourself. The
hook guards the agent's edit tools and git, not every write.
