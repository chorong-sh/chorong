---
name: decide
description: "Use decide to ask the user for a decision, send a note, or post status."
---

# decide

## When to use it

Use decide to ask the user for a decision, send a note, or post status.

## Learn the installed CLI

Run `decide` with no arguments for the full usage. The flag list is in that text.

## Decision log

Before filing a decision or fact question, run `decide log search --human <words>` (or `decide log search <words>`) to see whether the user already decided it. With `--human`, it searches only human-written UI answers and messages across all classes and states, supports `--since`, `--owner`, `--topic`, and quoted phrases, and prints stable `<item>@<time>` cites (verifiable with `decide show <item>@<time>`). Without `--human`, it searches the user's answers, the owners' `done` outcomes, and manager decision records, newest first, and hides superseded items (`--all` shows them; `--class` changes the classes, default `decision,fact,record`). Use `decide ask --topic <t>` or `decide tag <id> <topic>` to tag items by topic. When a managing agent answers a routine question based on an earlier human UI answer, record it with `decide record --asker A --question ... --decision ... --cite <item>@<time> [--cite ...]` (or `decide record import --manager <name> <file>` for TSV logs). The log is read-only: searching changes nothing. `decide supersede <old> --by <new>` records that a newer decision replaces an older one.

To review framing quality, run `decide log --misfit --group-by-agent` (free-text replies over offered choices, flagged "options did not fit"), `decide log --flags` (inbox flags by sending agent), and `decide log --good` (thumbs-up records, optionally with `--group-by-agent`), or attach a post-RCA cause with `decide log cause <event> <reason>... [--note TEXT] [--earlier-item ID]`. `decide log reasons` prints valid reason ids.

## Pick a class

Pass `--class <name>` (or its prefix) on every `decide ask`. Options apply only to `decision`, `approval`, and `fact`; `note` takes no options.

- `decision` (`D`): a choice with a reason that guides later choices — e.g. `--class decision --option a:SQLite --option b:Postgres --rec a "Which store?"`
  - If an option means asking a person to do something, you may tag it with `--ask a="<person>: <what>"` and repeatable `--ask-link a=<url>` (tracked when `asks.enabled` is true; manage with `decide ask ls|show|add|done|drop`).
- `approval` (`A`): yes/no/edit on one exact action or text (`--verbatim` required, defaults to `yes`/`no`/`edit`) — e.g. `--class approval --verbatim "Ship v1.2" "Post this?"`
- `request` (`R`): a request from the user to an agent, tracked to `done` — e.g. `--class request "Investigate flaky test"`
- `fact` (`Q`): a question for a fact only the user knows — e.g. `--class fact "Which AWS account?"`
- `inbound` (`I`): someone else's ask relayed to the user (defaults to `handle`/`delegate`/`ignore`) — e.g. `--class inbound "Bob asks to review PR #42"`
- `task` (`T`): work only the user can do, tracked to `done` — e.g. `--class task --deadline ... "Approve billing access"`
- `note` (`N`): an FYI, report, or alert (takes no options; closed only by archiving) — e.g. `--class note "Build finished"`

## Items

Items with options (`decision`, `approval`, and optionally `fact`) include `--rec` and usually allow `--free-text`; `note` takes no options.

`--notify-pane` routes the answer to the owning agent's pane.

Use `decide reassign` when the owning tab is retired. Use `decide handoff <id> --to <agent>` to hand a thread off to a working agent (making them owner and notify target while storing the previous owner as manager) and `decide return <id> "<summary>"` to hand it back to the manager (`decide done` by the working agent on a handed-off thread is refused).

Inside herdr, `--owner` can be omitted: it defaults to this tab's label. An explicit `--owner` should match the tab label or one of your agentbus names, because the user finds you by tab.

Before acting on an answer or human message, verify it with `decide verify [--json] [--last-human] <id|item@time>` (exits 0 only for a human UI answer in `answered` or `done` state, or for a human UI message cited by `<item>@<time>` or selected with `--last-human`, printing the `<item>@<time>` cite key and text). To pass a verified answer or human message to another agent, run `decide forward [--last-human] <id|item@time> --to <agent>` (refuses unverified inputs and sends nothing). Answer notifications delivered to the owner carry `verified: human/ui` and `cite: <item>@<answer time>` in the thread header only when the answer passes verification.

`answer.via` is `ui` for an answer the user gave in the inbox or Emacs, and `cli` for `decide answer` or `decide send --id`. Agents never pass `--via ui` to `decide answer` or `decide send`.

A follow-up is a reply in the existing thread, not a new item. A human reply notifies the owner. `decide reply` posts the agent's progress or result. A reply with options asks a follow-up question and replaces the pending options. A plain reply on an open question keeps those options and free text, so the user can still answer with an option key. A plain reply that reopens an answered or done item is a notification the user can archive.

`decide ask --owner-replies-only` is for a tool that owns the thread and parses the user's answer, such as an outbox approval. Do not set it on every ask. `decide reply` and `decide send --id` from anyone but that owner are refused: `item <id> accepts replies only from its owner <owner>; message the owner instead`. A human reply in the inbox, and an answer, are still allowed. `decide show --json` includes `ownerRepliesOnly` when it is set. The tool's own reply is accepted only when the recorded sender is that owner.

Reply in the same thread when the user picks "draft a message for me", with the full draft text and options such as `send`, `edit`, and `don't send`. The user answers or requests edits inside decide.

## Close an item only after the user has read the last reply

Close an item with `decide done` and an outcome only when the user's last answer settled everything
and nothing new is waiting for them.

If your last step is information for the user (a result, an explanation, a question),
post it with `decide reply` and leave the item open. The user archives it after reading.

Never close in the same step as a reply the user has not seen.

When unsure, leave it open.
An open, read item costs the user one archive; a wrongly closed one hides information.

An agent's `decide done` on an item with an unread message keeps it in the inbox as `done-unread`.
Closing early does not hide it, but it is still wrong.

## Item IDs are private

An item ID such as D-123 exists only in this user's inbox. No one else can open it.

Use item IDs only in decide itself and in messages to other local agents. Never put one in a shared place: issue trackers, GitHub issues or comments, PR titles or descriptions, commit messages, code, or chat posts. Write what was decided there instead, in plain words.

## Write for the inbox

Short lines. A one-line summary first.

Every author message (questions, replies, option labels, `done` outcomes, and status text) must follow inbox shape rules: verdict on the first line (max 100 chars, followed by a blank line or bullet), no paragraph over 3 lines, max 160 chars per line, and max 1200 chars total. Pass `--verbatim-file <path>` (or `--verbatim <text>`) on `ask`, `reply`, or `send` for an exact post draft or forwarded user text (stored byte for byte as a quote block without shape checks).

For a body that reads better as structure (a card of key/value rows, a short list of steps), add `--ui-file <path>` on `ask` or `reply` with an A2UI body: `{"components": [{"id": "root", "component": "Column", "children": [...]}, ...]}` using only `Text` (`variant` `body`/`caption`, or `h1`–`h3`, a decide extension), `Column`, `Row`, `List`, `Card`, `Tabs` (`tabs` of `{"title", "child"}`; the first tab shows), `Divider`, `Image` (an http(s) link, or `attachment:<file name>` for an image filed with `--attach`), and seven decide extensions, `Table` (`columns`, `rows` of scalars, one cell per column; a cell may be `{"text", "state"}` to color it), `Chart` (`series` of `{"t", "v"}`, optional `plan` (a second `{"t", "v"}` line to read it against, such as a pace), `unit`, `limit`, `projection`) and `BarChart` (`bars` of `{"label", "value", "max", "note"}`, optional chart-wide `max` and `unit`; each value from 0 to its max, e.g. coverage funcs 4/4, lines 59/59, branches 13/15) and `Badge` (`text`, `state` `ok`/`warn`/`fail`/`info`; use it instead of status emoji) and `PullRequest` (`url`, `title`, `state` `open`/`draft`/`merged`/`closed`, `checks` `pass`/`pending`/`fail`, `review` `approved`/`changes`/`pending`, `note`; one per PR you report, instead of a bare `#45343`) and `Code` (`text`, `variant` `plain` or `diff`; for a nit, a log excerpt or a suggested change) and `Details` (`summary`, `child`, `open`; folds long evidence under one line), with literal values. To have the human fill something in with the answer, add input components to the ask body: `CheckBox` (`label`, `value` bool), `ChoicePicker` (`options` of `{"label", "value"}`, `value` list, `variant` `multipleSelection` or the default `mutuallyExclusive`), `TextField` (`label`, `value` string), `DateTimeInput` (`enableDate`/`enableTime`, `value`), `Slider` (`max`, `value`); `value` is the initial value. The answer's option or free text submits them, and you read them from `answer.values` (keyed by component id) in `decide show <id> --json`. Other clients show only the text, so when a body has a Table, Chart or BarChart, put its key rows or numbers in the text too, and keep a question with inputs answerable without them. To show a screenshot, pass `--attach shot.png` on ask or reply (png, jpeg or webp, up to 5 MiB, at most 6) and, in a body, `{"component": "Image", "url": "attachment:shot.png"}`; say in the text what it shows. For a progress card, post it once with `decide reply <id> --ui-file card.json "<status>"`, then `decide edit <id> --ui-file card.json "<new status>"` updates that message in place (no new message, no unread mark); keep the text current too, since the TUI and push show only the text. The question or reply text is still required and checked: it is the plain fallback. A bad body exits 2 and says what was expected. See `docs/items.md` for an example.

An A2UI body may also be written as a tree: one component whose `children`, `child` or `tabs[].child` are inline objects, ids optional. decide flattens it before checking. Recipes:

```
PR report:    {"component": "Column", "children": [
                {"component": "PullRequest", "url": "https://github.com/o/r/pull/12", "title": "Fix retry", "state": "open", "checks": "pass", "review": "pending"},
                {"component": "Badge", "text": "waiting on review", "state": "warn"}]}
Review nit:   {"component": "Column", "children": [
                {"component": "Text", "text": "Nit: name the timeout"},
                {"component": "Code", "variant": "diff", "text": "-sleep(30)\n+sleep(RETRY_TIMEOUT_S)"},
                {"component": "Details", "summary": "Why", "child": {"component": "Text", "text": "30 is used in three places."}}]}
Cost card:    {"component": "Card", "child": {"component": "Column", "children": [
                {"component": "BarChart", "unit": "$", "bars": [{"label": "CI", "value": 4100, "max": 6000}, {"label": "Storage", "value": 900, "max": 2000}]},
                {"component": "Badge", "text": "under budget", "state": "ok"}]}}
```

Numbered steps or bullets for details.

The exact command run and the exact error, each on its own indented lines.

End an `ask` with a `Your action:` block listing each option key on its own line, with what it does.

Pass multi-line text from a file or from stdin. `"$(cat file)"` also works.

```
decide reply D-123 --text-file /path/to/msg.txt
decide send --to me - <<'EOF'
...
EOF
```

```
Ship the inbox fix

1. The pane redraws on each answer.
2. The list keeps its place.

    decide reply D-1 --text-file msg.txt
    decide: text is empty

Your action:
a: ship it
b: wait
```

## Status

`decide status set` posts the agent state, and posts a shared resource as free or busy. `decide status derive [--agent A] [--write <dir>] [--json]` derives per-agent state, doing text, last-seen time, open item count, oldest waiting blocker (with age), and newest answered-not-done next step from the messaging backend and open items.

`decide panel set <id> --title T --kind K (--data JSON | --file F) [--stale-after D] [--source S]`, `decide panel rm <id>`, and `decide panel ls [--json]` manage dashboard panels on the hub.

## Deadlines

Deadlines are RFC3339.

## Approval

An inbox answer may not count as approval for an outward action, such as posting to chat, writing to a tracker, or merging, when that agent's own check requires a typed approval. File that item as a "type this in tab X" step and include the exact text.

## Setup

When the user asks to set up, install, or configure `decide` (e.g. `/decide setup`), read `references/setup.md` next to this file and follow it.
