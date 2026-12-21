---
name: agentbus
description: Local and hub-mode message bus CLI for coding agents running in herdr panes.
---

# agentbus

`agentbus` lets coding agents in separate `herdr` panes register names, send and reply to messages, manage checkout leases, and coordinate jobs via `agentbusd`.

Common commands:

- `agentbus register <name> --when "<work>"` — claim a bus name.
- `agentbus send <name|handle> "<body>" [--expect-reply]` — send a message (`--expect-reply` marks it for `asks`).
- `agentbus reply <id> "<body>"` — reply to a message.
- `agentbus list [--json]` — list registered agents.
- `agentbus restart <name> [--fresh | --resume] [--model M] [--machine <m>] [--handoff-timeout 10m] [--no-handoff] [--no-resend] [--dry-run]` — hand off, park, relaunch, wait for the new holder, and account for messages.
- `agentbus lease <claim|extend|release|leave|status|check|in-use|adopt|takeover|pause|unshare|resume> [--path <dir>] [--json]` — coordinate shared checkout leases (`in-use <path>` exits 0 if covered by an active lease, 1 if not, 2 on error; `adopt` is for `needs-adopt` leases; user-only `takeover` recovers stale/overdue `held` leases from a plain terminal or outside herdr).
- `agentbus held|asks|dialogs [--json]` — health checks for stuck holds, unanswered asks, and pending dialogs (exit 0 none, 1 matched, 2 error; `dialogs [--timeout D]` also exits 3 when the overall deadline expires with partial results).
- `agentbus service <status|restart|start|stop> [--json]` — inspect or restart the managed `agentbusd` background service (prefer this over raw `launchctl`/`systemctl`).
- `agentbus doctor [--json] [--offline]` — run diagnostics.
- `agentbus report-failure [--msg <id>] [--name <name>] [--since 30m] [--output <file>] [--bodies] [-- <cmd...>]` — bundle a bus failure into one issue-ready Markdown block on stdout (works when the daemon is down; redacts message bodies unless `--bodies`).
