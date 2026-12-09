# decide items, classes, and decision log

This document covers the CLI details for `decide ask`, `decide answer`,
`decide reply`, `decide send`, `decide snooze`, and `decide assign`,
along with message shape rules, item classes, inbox groups, backfill,
and the decision log.

## Asking and answering

`--owner` names the agent. Inside herdr it defaults to the tab.
`--kind relay` needs at least two `--option key:label` values and
`--rec`. `--kind type-in` needs `--type-text` and `--where`.
`--free-text` allows an answer that is not an option. `--options-only`
rejects one, and for relay `--free-text` wins over that flag and over
`optionsOnly`. `--deadline` is RFC3339. `--link` repeats. `--topic <t>`
repeats to add topic tags (stored separately from internal tags). `--ask key="<person>: <what>"`
and `--ask-link [key=]<url>` tag options that represent asking another
person (recorded when `asks.enabled` is true). `--notify-pane`
is a pane id or `agentbus:<name>`. `--json` prints the new item.
`decide tag <id> <topic>` adds a topic tag to an existing item later.

`--owner-replies-only` refuses `decide reply` and `decide send --id`
from anyone but that owner. The sentence is ~item D-123 accepts replies
only from its owner slackwatch; message the owner instead~. A human
reply in the inbox, and any answer, still work. Set it when a tool owns
the thread and parses the answer. Leave it off on an ordinary ask.

`decide list` prints the id, the deadline or `-`, the owner, and the
question, tab-separated. `decide answer` stores an option key or free
text. `--via` is `ui` or `cli`, and the default is `cli`. `decide reply`
appends the agent's message and does not deliver it to a pane. On an
open question it keeps the options. `--option` replaces them. A plain
reply reopens an answered or done item as a notification you can
archive. A withdrawn item is refused. `decide send --to` prints ~sent
to <name> as <id>~. An unknown name exits 2. An empty note sends
nothing. `decide reassign` points the item at a new owner or pane when
the owning tab is retired.

## Shape rules and verbatim text

Author text stored in the ledger or status board (questions, replies,
option labels, `done` outcomes, and status text) must follow inbox shape
rules. The first line is the verdict (at most `ui.maxFirstLineLength`
characters, 100 by default) and stands alone (followed by a blank line, a
bullet, or the end of the text). No prose paragraph exceeds
`ui.maxParagraphLines` consecutive non-bullet lines (3 by default), no line
exceeds `ui.maxLineLength` characters (160 by default), and the message is
at most `ui.maxMessageChars` characters (1200 by default). When measuring
lines for the first-line and line-length limits, single-backquote inline
code spans (on one line, including their backquotes) and any
whitespace-free token longer than 40 characters (such as a URL, file path,
identifier, or hash) count as 0, while the rest of the line is still
checked. A line that is
only a URL, a quoted line starting with `> `, and a line in a fenced code
block do not count toward line length. Nothing is stored and the exit is 2
when a check fails; the error names each failed check and explains the
expected shape. `--long-lines` was removed and no flag skips the checks.
Answers and messages a person gives in the inbox UI are not checked.

For an exact draft or forwarded user text that should be kept as written,
pass `--verbatim-file <path>` (or `--verbatim <text>`) on `ask`, `reply`,
or `send`. It is stored byte for byte in `verbatim` without shape checks
and shown in the inbox as a marked quote block ("will be posted as
written"), while the author's own question, reply, or note text around it
is still checked. In `--json`, verbatim text is in `messages[].verbatim`
(and the item's `verbatim`), not in `text`.

### Rich bodies (A2UI)

`ask` and `reply` take `--ui-file <path>`: an optional rich body in the
[A2UI](https://a2ui.org/specification/v1.0-a2ui/) v1.0 component format,
which decide web renders in place of the text. The question or reply text
is still required and shape checked; it is the fallback every other client
(TUI, push, `--json` readers) shows, and the web shows it too when it
cannot render the body.

```json
{"components": [
  {"id": "root", "component": "Column", "children": ["title", "card", "steps"]},
  {"id": "title", "component": "Text", "text": "Disk alert on node-7", "variant": "h2"},
  {"id": "card", "component": "Card", "child": "row"},
  {"id": "row", "component": "Row", "children": ["k", "v"], "justify": "spaceBetween"},
  {"id": "k", "component": "Text", "text": "Usage", "variant": "caption"},
  {"id": "v", "component": "Text", "text": "91%"},
  {"id": "steps", "component": "List", "children": ["s1", "s2"]},
  {"id": "s1", "component": "Text", "text": "Rotate logs"},
  {"id": "s2", "component": "Text", "text": "Re-run compaction"}
]}
```

```sh
decide ask --ui-file disk.json "Clean up node-7?"
```

The body is a flat list; children are referenced by id, and one component
has id `root`. `--ui-file` also takes a tree: a single component with its
`children`, `child` or `tabs[].child` written inline as objects. decide
flattens it before checking (the root gets id `root`, an inline component
without an id gets a generated one), so these two are the same body:

```json
{"component": "Column", "children": [
  {"component": "Text", "text": "Disk alert on node-7", "variant": "h2"},
  {"component": "Badge", "text": "91% used", "state": "warn"}
]}
```

```json
{"components": [
  {"id": "root", "component": "Column", "children": ["_1", "_2"]},
  {"id": "_1", "component": "Text", "text": "Disk alert on node-7", "variant": "h2"},
  {"id": "_2", "component": "Badge", "text": "91% used", "state": "warn"}
]}
```

Only this subset of the basic catalog is accepted:

| Component | Properties decide reads |
| --------- | ----------------------- |
| `Text`    | `text` (required), `variant` `body`, `caption`, or `h1`/`h2`/`h3` (decide extension, see below) |
| `Column`, `Row` | `children` (a list of ids), `justify`, `align` |
| `List`    | `children`, `direction` `vertical` or `horizontal` |
| `Card`    | `child` (one id) |
| `Tabs`    | `tabs` (1 to 12 `{"title", "child"}`, each child one id); decide web shows the first tab |
| `Divider` | `axis` `horizontal` or `vertical` |
| `Image`   | `url` (absolute http or https, or `attachment:<name>`, a decide extension), `description` |
| `Table`   | decide extension: `columns` (1 to 12 strings), `rows` (up to 100 rows, each one string, number, boolean, null or `{"text", "state"}` per column) |
| `Chart`   | decide extension: `series` (1 to 500 `{"t": time, "v": finite number}` points), `plan` (up to 500 such points, drawn dotted on the same axes), `unit`, `limit`, `projection` `{"to", "at"}` (`at` in RFC 3339) |
| `BarChart` | decide extension: `bars` (1 to 100 `{"label", "value", "max", "note"}`; `value` from 0 to `max`), `max` (the default for every bar, above 0), `unit` |
| `Badge`   | decide extension: `text` (required), `state` `ok`, `warn`, `fail` or `info` (default) |
| `PullRequest` | decide extension: `url` (required, http or https), `title` (required), `state` `open`/`draft`/`merged`/`closed`, `checks` `pass`/`pending`/`fail`, `review` `approved`/`changes`/`pending`, `note` |
| `Details` | decide extension: `summary` (required), `child` (one id), `open` (a boolean, default false) |
| `Code`    | decide extension: `text` (required), `variant` `plain` (default) or `diff` |
| `CheckBox` | `label` (required), `value` (a boolean) |
| `ChoicePicker` | `label`, `options` (1 to 50 `{"label", "value"}` with distinct values), `value` (a list of option values), `variant` `mutuallyExclusive` (default, at most one) or `multipleSelection`, `displayStyle` `checkbox` or `chips`, `filterable` |
| `TextField` | `label` (required), `value` (a string, at most 4096 bytes), `placeholder`, `variant` `shortText`, `longText`, `number` or `obscured` |
| `DateTimeInput` | `value` (`""` or the form below), `enableDate`, `enableTime` (at least one true), `min`, `max`, `label`. Dates are `2006-01-02`, times `15:04`, both `2006-01-02T15:04` |
| `Slider` | `max` (required), `min` (default 0, below `max`), `value` (in range), `steps` (a whole number of steps, at least 1), `label` |

The `h1`, `h2` and `h3` Text variants are a decide extension: the A2UI
basic catalog has no heading variant, and another A2UI renderer shows an
unknown variant as `body`, so a heading still reads as plain text there.
decide web renders them as small headings below the page's own.

`Table` and `Chart` are decide extensions too: the dashboard panel kinds of
the same names ([panels](panels.md)) as components, checked by the same
rules plus the bounds above. decide web draws a `Table` as a table that
scrolls sideways when wide, and a `Chart` as the panel sparkline with a
summary line (latest, min, max, limit, projection). `BarChart` is a decide
extension with no panel kind behind it: one row per bar with the label, a
track filled to `value`/`max`, then `value/max (pct%)` and the note. A value
above its max is refused, not drawn as a full bar. `Badge` is a decide
extension too: a short label in a pill colored by `state` (green, amber,
red, gray). A `Table` cell written as `{"text": "red", "state": "fail"}`
draws the same pill inside the table. `PullRequest` is a PR chip: `#number`
(read from a `/pull/N` or `/merge_requests/N` link) and the title as one
link, then a pill each for state, checks and review, and the note below.
decide does not ask the forge: the states are what the author read, so post
a fresh chip (or `decide edit` it) when they change. Another A2UI renderer
shows these as unknown components, and the TUI, push and `--json` readers
show only the text, so the text must carry what they hold: name the rows
that matter (`#44152 green, #44125 red`) or the headline numbers (`47%
now, limit 80%, crossing it around Dec 9`), not just "see the table".

```json
{"components": [
  {"id": "root", "component": "Column", "children": ["prs", "disk"]},
  {"id": "prs", "component": "Table", "columns": ["PR", "CI", "Age (d)"],
   "rows": [["#44152", "green", 2], ["#44125", "red", 5]]},
  {"id": "disk", "component": "Chart", "unit": "%", "limit": 80,
   "series": [{"t": "2026-12-01T00:00:00Z", "v": 41}, {"t": "2026-12-02T00:00:00Z", "v": 47}]}
]}
```

#### Inputs as answers

`CheckBox`, `ChoicePicker`, `TextField`, `DateTimeInput` and `Slider` are
A2UI's input components. On a question's own body (`ask --ui-file`) they
let the human fill values in before picking an option or sending a free
text answer; `value` is the initial value. There is no A2UI `Button` and no
data model: the answer itself submits, carrying the values as an object
keyed by component id. The server checks each value against its component
(type, option values, range, date form) and refuses the whole answer on a
bad one. Inputs left untouched still arrive with their initial value from
decide web. Inputs in a reply body are shown, locked, and take no values.

The answer keeps them as `answer.values` (and on the answer message as
`messages[].values`), so read them with `decide show <id> --json`:

```json
"answer": {"value": "go", "key": "go", "label": "Enqueue",
           "values": {"prs": ["44152", "44125"], "skip": false, "note": "after lunch"}}
```

`decide show` and the TUI print one `label: value` line per input under the
answer (option labels for a picker, `yes`/`no` for a check box, `(hidden)`
for an `obscured` field). Push and the agentbus notice carry only the
option, so an agent that asked with inputs reads `answer.values`. Keep the
question text answerable on its own (the TUI and push have no inputs): say
what the default means, e.g. "Enqueue the checked PRs (default: all green)".

```json
{"components": [
  {"id": "root", "component": "Column", "children": ["prs", "skip", "note"]},
  {"id": "prs", "component": "ChoicePicker", "label": "PRs to enqueue", "variant": "multipleSelection",
   "options": [{"label": "#44152 fix login", "value": "44152"}, {"label": "#44125 docs", "value": "44125"}],
   "value": ["44152", "44125"]},
  {"id": "skip", "component": "CheckBox", "label": "Skip the optibot wait", "value": false},
  {"id": "note", "component": "TextField", "label": "Note", "value": "", "placeholder": "optional"}
]}
```

Values are literals: data bindings (an object in place of a value) and child templates
are refused, since an item has no data model. Every component must be
reachable from `root` exactly once. A body is at most 32 KiB, 200
components and 8 levels deep. Anything else (an unknown component such as
`Button`, a bad enum, a `javascript:` URL) exits 2 with what was expected
and what was found, and nothing is stored. Answer options stay decide's
own (`--option`), not A2UI buttons.

The web never loads a body's external image: an `Image` with an http(s)
URL shows as a link with its description, so a body cannot make the page
fetch a third-party URL. Text is plain text with http(s) URLs as links; it
is never parsed as HTML or Markdown. In `--json` the body is in the item's
`ui` and `messages[].ui`.

`Tabs` puts long detail (logs, a table, a diff summary) behind a tab so
the first tab carries what to decide on. decide web draws a tab list (the
arrow keys move between tabs) and shows the first tab; inputs on hidden
tabs still send their values. The TUI and push show only the text.

#### Live updates

`decide edit <id> [--ui-file path] [<text>]` replaces the text, the body,
or both of your latest message on an item in place, for a progress card
that changes while a job runs. Leave either out to keep it; at least one
is required, and both are checked like a reply. It edits the latest
message you sent (any agent message when the caller is unknown), even
after the human answered or replied below it. If it is the question
itself, the item's question and body change with it.

An edit adds no message, does not mark the item unread and does not
change its state. decide web shows it live and marks the message
"updated 3m ago" (the edit time and the number of earlier versions on
hover); the TUI shows "updated" with the time. The message keeps
`updatedAt` and up to 50 earlier versions in `revisions` (`time`, `text`,
`ui`), oldest first. Attachments stay as they were; an `attachment:` image
in the new body must name one of them. `decide update` is a different
command: it updates the decide binary.

```bash
decide reply D-12 --ui-file deploy.json "Deploy: 2 of 8 hosts done."
decide edit D-12 --ui-file deploy.json "Deploy: 5 of 8 hosts done."
```

#### Attachments

`decide ask` and `decide reply` take `--attach <image>` (repeatable, at
most 6): a png, jpeg or webp of up to 5 MiB, recognized by its content,
not its name. The bytes are kept in the ledger directory under
`attachments/`, named by their SHA-256, and the message lists them as
`attachments` (`name`, `type`, `size`, `sha256`; the item's own question
has them on the item too). The name is the file's base name and must be
letters, digits, `.`, `_` and `-`.

A body `Image` shows one with `"url": "attachment:<name>"`, a decide
extension: decide web loads it from itself (`/api/v1/attachments/<sha256>`,
behind the same login) as an image that opens full size. An
`attachment:` name that the message did not attach exits 2 and stores
nothing. Attachments the body does not place show as thumbnails under the
message. The TUI lists them by name and size. `decide show` adds each
stored file's path (`attachment: <name> (<type>, <size> bytes) <path>`, and
`path` in `--json`), so an agent can read the image with its file tools.
Another A2UI renderer cannot load them, so say in the text what the image
shows.

In decide web, a reply or a new message takes images too: paste
(Cmd/Ctrl+V) or drop them, or, on a touch screen, use the image button.
Each one uploads at once (`POST /api/v1/attachments?name=`, the raw image
as the body), and the reply or `/api/v1/send` names the uploads
(`"attachments": [{"name", "sha256"}]`); an image alone is a message. A
failed upload stays marked in the tray and is not sent. The note to the
agent ends with one `[image <name>: <path>]` line per image.

```bash
decide ask --owner ada --kind relay --option fix:Fix --option skip:Skip --rec fix \
  --attach login.png --ui-file body.json "Login page shows a blank form after the redirect. Fix it?"
```

```json
{"components": [
  {"id": "root", "component": "Column", "children": ["h", "shot"]},
  {"id": "h", "component": "Text", "text": "Blank form after the redirect", "variant": "h2"},
  {"id": "shot", "component": "Image", "url": "attachment:login.png", "description": "login page, blank form"}
]}
```

## Item classes

`decide ask` takes `--class <name|prefix>`. A single shared counter
numbers every item, and the prefix reflects its class. Every command
accepts any prefix or a bare number (so `860`, `D-860`, and `A-860`
resolve to the same item).

| Prefix | Class      | Meaning                                           | Filing & closing rules                                                                                    |
|--------|------------|---------------------------------------------------|-----------------------------------------------------------------------------------------------------------|
| `D`    | `decision` | A choice with a reason that guides later choices  | Options + `--rec`; `decide done` requires a 1-2 line outcome                                              |
| `A`    | `approval` | Yes/no/edit on one exact action or text           | Requires `--verbatim` (or `--verbatim-file`); keys `yes`/~no~/~edit~; kept forever; optional `--parent <id>` |
| `R`    | `request`  | The user asks an agent for something              | Tracked to `done`                                                                                         |
| `Q`    | `fact`     | An agent lacks a fact only the user knows         | Answer stored as a plain statement                                                                        |
| `I`    | `inbound`  | Someone else wants the user, relayed              | Defaults to `handle`/~delegate~/~ignore~                                                                  |
| `T`    | `task`     | Work only the user can do                         | Tracked to `done`, with optional `--deadline`                                                             |
| `N`    | `note`     | FYI, report, or alert                             | No options or answer; closed only with archive                                                            |
| `M`    | `record`   | Manager decision made on human's behalf           | Created via `decide record` with human UI cite(s); stays out of inbox unless flagged `wrong-call`         |

Omitting `--class` on `decide ask` files a `decision` and prints a
deprecation warning on stderr. Setting `"requireClass": true` in
config makes a missing `--class` an error (exit 2).

`decide retag <id> <class>` changes an item's class, updates its
display prefix, and records a system event in the thread with the old
and new class.

## Inbox groups, approval cards and backfill

The inbox library arranges open items into four groups, in this order:
approvals (with their parents), other items that need the user
(decisions, facts, tasks; soonest deadline first), requests and inbound,
and notes. An open approval filed with `--parent` is nested under that
thread: the parent moves to the approvals group and shows ~approval
waiting~, and the approval has no row of its own. Approvals without a
parent are their own entries. The parent's thread shows the approval
card (the exact text, with yes, no and edit); answering the card answers
the approval, and the parent gets one line, such as ~A-870 approved,
posted 11:40~ or `A-870 declined`.

Each row has a class badge (the prefix letter) and entries can be
filtered by class (`f` in the list). `y`, `n` and `e` answer an
approval's `yes`, `no` and `edit` right from the list, and notes are not
counted as unread.

`decide backfill [--yes]` is the one-time class backfill. It proposes a
class for every item that is still a decision, by pattern: threads the
user started become requests, "post as written?" items (or items with a
verbatim block) become approvals, and reports with no options and
install reports become notes. Anything uncertain stays a decision. It
prints the batch and applies it only after you answer `y` (or pass
`--yes`), retagging each item and recording a retag event on it.

## Decision log

`decide log search [--human] [--class decision,fact,...] [--since <dur|date|RFC3339>] [--owner <label>] [--topic <t>] [--all] [--json] <words>`
looks up what the user already decided. Without `--human`, it searches items that have a
user answer or an owner's `done` outcome, matching every word against
the question, answer and outcome (case-insensitive). The default classes
are decision and fact; `--class` widens or narrows them. Results are
newest first and show id, date, question, answer and outcome. Superseded
items are hidden unless `--all` is given. Search never changes anything:
only the user's answers and the owner's `done` outcomes make entries.

With `--human`, `decide log search` searches only human-written answers and
messages (answered via the UI) across every class and state (open or
closed). All words must match within the same human message, and quoted
phrases match exact contiguous text. Results are newest first, one line
per hit with a stable cite (`<item>@<time>`), date, trimmed human words,
and the item's first line (`--json` returns structured hits). Pass any
`<item>@<time>` cite to `decide show <item>@<time>` to inspect that
exact human message; cites to non-existent or non-human messages fail.

`decide supersede <old> --by <new>` marks a newer item as replacing an
older one. Both threads record the link in a system message, and search
shows only the newest item of a chain, with a "supersedes" note.

Agents search the log before filing a decision or fact question, and
cite the id of any precedent they act on.

## Manager decision records and daily digest

When a managing agent answers a routine question itself based on an earlier human UI answer, it records the call with `decide record`:

```sh
decide record --asker worker-a --question "Which DB?" --decision "Use Postgres" --cite D-001@2026-11-27T10:00:00Z
```

- The manager defaults to the caller (or `--manager <name>`).
- Each `--cite` must resolve to a real human answer or message given in the UI, never to another record.
- Records get the `record` class (`M-` prefix), stay out of the inbox, send no notification, and are searchable with `decide log search`.
- One-time import from tab-separated logs (`<UTC time>\t<asker>\t<question>\t<decision>\t<cite>`) runs via `decide record import --manager <name> <file>`. Bare item IDs resolve to that item's human UI answer; lines whose cite has no human UI answer are reported and skipped.
- Once a day after `digest.time` (default `09:00` local), decide creates one inbox note titled `"Decided for you yesterday: N"` listing each record and its cite (skipped when `N` is 0).
- In the digest note, each record line can be thumbs-upped (`+`) or flagged (`!`). Flagging with `wrong-call` reopens that record as an open item for the human (with the manager's decision as the recommended default choice) and notifies the manager.
- A human reply in the digest note's thread is delivered to every manager named in the digest. All answers, flags, and thumbs-ups on records and digest lines are written to `events.jsonl`.

## Choice event log, flags, and asks

`events.jsonl` in the state directory is an always-on, append-only log:

- Answering an item with options (or replying with free text via `0` /
  plain reply on one) writes one `choice` event in the same locked write
  as the answer, recording the choice or reply text, a snapshot of the
  offered options, and the asking agent.
- Free-text replies on items with choices are flagged `options did not fit`
  (`misfit: true`).
- `decide log [--misfit] [--flags] [--good] [--agent A] [--cause R] [--group-by-agent] [--json]`
  lists and groups events; `decide log cause <event> <reason>... [--note TEXT] [--earlier-item ID]`
  appends a separate `cause` annotation event without rewriting earlier events.
- Press `!` in the inbox (or click `Flag` in the web UI) to record a
  `flag` event on an agent message or item using reasons from config
  (`reasons`, starting with `format`, `main-text`, `choices`,
  `escalation` with an optional earlier item ID, and `other` which
  requires a note). Press `+` in the inbox (or click `👍` in the web UI)
  to append a `good` thumbs-up record with an optional note.

When `"asks": {"enabled": true}` is configured, picking an option tagged
with `--ask key="<person>: <what>"` (or running `decide ask add` after a
free-text answer) opens an ask record (`ASK-001` up). Open asks are closed
by the owning agent or human with `decide ask done <id> --reason "..."` or
`decide ask drop <id> --reason "..."` (or `d`/~x~ in the TUI Asks view `g k`
and `Done`/~Drop~ in the web UI), which appends a close event and adds a
system note to the original thread. With `asks.enabled` off (default), no
ask records are created while choice events continue recording.

## Owner, worker, and snooze

The owner is the agent that filed the item, and it stays the owner
until the item is closed. When another agent takes over the work,
`decide assign <id> <agent>` records that agent as the item's worker.
The worker is notified at `agentbus:<agent>` unless `--notify-pane`
names another pane. `decide assign <id> --clear` removes it. Each change
adds a system message to the thread. A done or withdrawn item is
refused. `decide show` prints `working on it: <agent>` under the owner,
the inbox header shows `Working on it`, and `show --json` and ~list
--json~ carry `worker`, `workerNotifyPane`, and `workerNotifyMachine`.

A human reply still goes to the owner. On an item whose worker is not
the owner, `decide send --id` warns on stderr, for example ~This reply
goes to ada (owner); bea is working on it.~, and notifies the owner as
before. `--to worker` notifies only the worker, `--to both` notifies
both, and `--to owner` notifies the owner without the warning. ~--to
worker~ or `--to both` on an item without such a worker is refused.
The inbox shows the same warning when you send a reply there and asks:
`w` sends to the worker, `b` to both, `o` to the owner only, and `Esc`
keeps the draft. An item without a worker behaves as before.

`decide snooze` takes `2h30m`, `HH:MM` (today, or tomorrow once that
time has passed), `YYYY-MM-DD HH:MM`, or `mon 9:00`, in local time. A
clock time may be the next argument, as in ~decide snooze D-001 mon
9:00~. A done or withdrawn item is refused. `show` prints ~snoozed
until:~.

An answer's `via` is `ui` when a person answered in the inbox or Emacs,
and `cli` when `decide answer` or `decide send --id` recorded it. `by`
on a message is who ran `decide reply` or `decide send --id`: their
agentbus name, else their herdr tab, else their pane. The rules are in
[provenance.md](provenance.md).
