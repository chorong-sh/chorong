import test from 'node:test';
import assert from 'node:assert/strict';
import {
  badgeOf, effectiveClass, hasUnread, unreadCount, sortItems, inboxEntries, selectFolder,
  matchesQuery, filterEntries, snippet, undelivered, draftMark, lastStamp, relativeAge,
  deadlineLabel, inboxView,
} from './inbox_model.js';

const T = (m) => new Date(Date.UTC(2026, 0, 1, 0, m)).toISOString();
const item = (id, o = {}) => ({
  id, question: 'q ' + id, owner: 'agent-a', state: 'open', unread: false, createdAt: T(0), ...o,
});
const ids = (xs) => xs.map((e) => (e.item ? e.item.id : e.id));

test('badge and effective class', () => {
  assert.equal(effectiveClass(item('D-001')), 'decision');
  const want = { decision: 'D', approval: 'A', request: 'R', fact: 'Q', inbound: 'I', task: 'T', note: 'N' };
  for (const [c, b] of Object.entries(want)) assert.equal(badgeOf(item('x', { class: c })), b);
  assert.equal(badgeOf(item('x')), 'D');
  assert.equal(badgeOf(item('x', { class: 'bogus' })), 'D');
});

test('groups come in order approvals, needs you, requests, notes', () => {
  const items = [
    item('N-001', { class: 'note', createdAt: T(9) }),
    item('R-001', { class: 'request', createdAt: T(8) }),
    item('I-001', { class: 'inbound', createdAt: T(7) }),
    item('T-001', { class: 'task', createdAt: T(6) }),
    item('Q-001', { class: 'fact', createdAt: T(5) }),
    item('D-001', { createdAt: T(4) }),
    item('A-001', { class: 'approval', createdAt: T(3) }),
  ];
  const out = inboxEntries(items);
  assert.deepEqual(out.map((e) => e.group), ['approvals', 'needs-you', 'needs-you', 'needs-you', 'requests', 'requests', 'notes']);
  assert.deepEqual(ids(out), ['A-001', 'T-001', 'Q-001', 'D-001', 'R-001', 'I-001', 'N-001']);
});

test('nested open approval rolls under its parent', () => {
  const items = [
    item('D-001', { createdAt: T(1) }),
    item('A-001', { class: 'approval', parent: 'D-001', createdAt: T(2) }),
    item('A-002', { class: 'approval', parent: 'D-001', createdAt: T(3) }),
    item('A-003', { class: 'approval', parent: 'D-001', state: 'answered', createdAt: T(4) }),
    item('A-004', { class: 'approval', parent: 'GONE', createdAt: T(5) }),
  ];
  const out = inboxEntries(items);
  // A-003 is not open, so it is not nested; A-004's parent is absent.
  assert.deepEqual(ids(out), ['A-004', 'A-003', 'D-001']);
  const parent = out.find((e) => e.item.id === 'D-001');
  assert.equal(parent.group, 'approvals');
  assert.equal(parent.approvalWaiting, true);
  assert.deepEqual(parent.approvals.map((a) => a.id), ['A-002', 'A-001']);
  assert.equal(out.some((e) => e.item.id === 'A-002'), false);
});

test('rows keep sort order: deadline soonest, then newest, then higher id', () => {
  const items = [
    item('D-001', { createdAt: T(1) }),
    item('D-002', { createdAt: T(5) }),
    item('D-003', { createdAt: T(2), deadline: T(90) }),
    item('D-004', { createdAt: T(2), deadline: T(30) }),
    item('D-005', { createdAt: T(5) }),
    item('D-006', { createdAt: T(0), messages: [{ author: 'agent-a', time: T(50), text: 'x' }] }),
  ];
  assert.deepEqual(ids(sortItems(items)), ['D-004', 'D-003', 'D-006', 'D-005', 'D-002', 'D-001']);
  assert.deepEqual(ids(inboxEntries(items)), ids(sortItems(items)));
  assert.equal(items[0].id, 'D-001', 'input not mutated');
});

test('deadline ties break toward newer', () => {
  const items = [
    item('D-001', { createdAt: T(1), deadline: T(10) }),
    item('D-002', { createdAt: T(2), deadline: T(10) }),
  ];
  assert.deepEqual(ids(sortItems(items)), ['D-002', 'D-001']);
});

test('class filter keeps those classes; parent with approval matches approval', () => {
  const items = [
    item('D-001', { createdAt: T(1) }),
    item('D-002', { createdAt: T(2) }),
    item('A-001', { class: 'approval', parent: 'D-001', createdAt: T(3) }),
    item('A-002', { class: 'approval', createdAt: T(4) }),
    item('N-001', { class: 'note', createdAt: T(5) }),
  ];
  assert.deepEqual(ids(inboxEntries(items, ['approval'])), ['A-002', 'D-001']);
  assert.deepEqual(ids(inboxEntries(items, ['decision'])), ['D-001', 'D-002']);
  assert.deepEqual(ids(inboxEntries(items, ['note'])), ['N-001']);
  assert.deepEqual(ids(inboxEntries(items, ['task'])), []);
  assert.deepEqual(ids(inboxEntries(items, [])), ['A-002', 'D-001', 'D-002', 'N-001']);
});

test('unread: flag, agent message after last read, excluding notes', () => {
  assert.equal(hasUnread(item('D-001', { unread: true })), true);
  // No messages: the ask itself is the owner message, unread until read.
  assert.equal(hasUnread(item('D-001')), true);
  assert.equal(hasUnread(item('D-001', { readAt: T(5) })), false);
  assert.equal(hasUnread(item('D-001', { readAt: T(5), messages: [{ author: 'agent-a', time: T(6), text: 'x' }] })), true);
  // A human message moves the seen mark; system messages are never unread.
  assert.equal(hasUnread(item('D-001', { messages: [
    { author: 'agent-a', time: T(1), text: 'x' }, { author: 'human', time: T(2), text: 'y' }] })), false);
  assert.equal(hasUnread(item('D-001', { readAt: T(1), messages: [{ author: 'system', time: T(6), text: 'x' }] })), false);
  const items = [item('D-001', { unread: true }), item('N-001', { class: 'note', unread: true }),
    item('D-002', { readAt: T(9) })];
  assert.equal(unreadCount(items), 1);
});

test('folders: inbox holds open and done-unread, hides snoozed; snoozed lists any state by wake time', () => {
  const now = Date.parse(T(60));
  const items = [
    item('D-001'), item('D-002', { state: 'done-unread' }), item('D-003', { state: 'answered' }),
    item('D-004', { state: 'done' }), item('D-005', { state: 'withdrawn' }),
    item('D-006', { snoozedUntil: T(200) }), item('D-007', { state: 'answered', snoozedUntil: T(100) }),
    item('D-008', { snoozedUntil: T(10) }), // wake time passed: back in the inbox
  ];
  assert.deepEqual(ids(selectFolder(items, 'inbox', now)).sort(), ['D-001', 'D-002', 'D-008']);
  assert.deepEqual(ids(selectFolder(items, 'snoozed', now)), ['D-007', 'D-006']);
  assert.deepEqual(ids(selectFolder(items, 'answered', now)), ['D-003']);
  assert.deepEqual(ids(selectFolder(items, 'done', now)), ['D-004']);
  assert.deepEqual(ids(selectFolder(items, 'withdrawn', now)), ['D-005']);
});

test('search matches id, owner, question, messages, delivery markers', () => {
  const it = item('D-042', {
    owner: 'Builder', question: 'Ship the Thing?', verbatim: 'verbatim body',
    messages: [{ author: 'Builder', time: T(1), text: 'see attached', verbatim: 'raw dump' }],
    deliveryNotice: 'late message',
    state: 'answered', answeredAt: T(5), delivery: [{ at: T(6), outcome: 'failed', error: 'bus down' }],
  });
  for (const q of ['d-042', 'builder', 'ship the', 'see attached', 'raw dump', 'verbatim body', 'late message', 'NOT DELIVERED']) {
    assert.equal(matchesQuery(it, q), true, q);
  }
  assert.equal(matchesQuery(it, 'nope'), false);
  assert.equal(matchesQuery(it, ''), true);
  assert.equal(matchesQuery(it, '  '), true);
  // Matches stay inside one field.
  assert.equal(matchesQuery(item('D-001', { owner: 'ab', question: 'cd' }), 'abcd'), false);
});

test('filterEntries searches nested approvals and filters by agent', () => {
  const items = [
    item('D-001', { owner: 'x', createdAt: T(1) }),
    item('A-001', { class: 'approval', parent: 'D-001', owner: 'x', question: 'deploy prod', createdAt: T(2) }),
    item('D-002', { owner: 'y', createdAt: T(3) }),
  ];
  const entries = inboxEntries(items);
  assert.deepEqual(ids(filterEntries(entries, { query: 'deploy' })), ['D-001']);
  assert.deepEqual(ids(filterEntries(entries, { agent: 'y' })), ['D-002']);
  assert.deepEqual(ids(filterEntries(entries, { agent: 'x', query: 'zzz' })), []);
  assert.equal(filterEntries(entries, {}), entries);
});

test('snippet, undelivered, draft marks', () => {
  assert.equal(snippet(item('D-001', { question: '  a\n  b ' })), 'a b');
  assert.equal(snippet(item('D-001', { question: 'q', messages: [{ author: 'a', time: T(1), text: 'latest one' }] })), 'latest one');
  assert.equal(snippet(item('N-005', { class: 'note', digestDate: '2026-11-27', question: 'Decided for you yesterday: 2', messages: [{ author: 'mgr', time: T(1), text: 'M-001 ...' }] })), 'Decided for you yesterday: 2');
  assert.equal(badgeOf(item('M-001', { class: 'record' })), 'M');
  assert.equal(snippet(item('D-001', { question: '', verbatim: 'vb' })), 'vb');
  assert.equal(snippet(item('D-001', { deliveryNotice: 'late' })), 'late');
  const failed = item('D-001', { state: 'answered', answeredAt: T(5), delivery: [{ at: T(6), outcome: 'failed', error: 'boom' }] });
  assert.deepEqual(undelivered(failed), { error: 'boom' });
  assert.match(snippet(failed), /^not delivered: boom /);
  assert.equal(undelivered(item('D-001', { state: 'answered', answeredAt: T(5), delivery: [
    { at: T(6), outcome: 'failed', error: 'x' }, { at: T(7), outcome: 'delivered' }] })), null);
  // A failure before the answer, or a compose attempt, does not count.
  assert.equal(undelivered(item('D-001', { state: 'answered', answeredAt: T(5), delivery: [{ at: T(1), outcome: 'failed' }] })), null);
  assert.equal(undelivered(item('D-001', { delivery: [{ at: T(1), outcome: 'failed', compose: true }] })), null);
  assert.deepEqual(undelivered(item('D-001', { delivery: [{ at: T(1), outcome: 'failed' }] })), { error: '' });
  assert.match(snippet(item('D-001', { delivery: [{ at: T(1), outcome: 'failed' }], question: 'q' })), /^not delivered q/);

  const drafts = [{ key: 'reply:D-001', itemId: 'D-001', text: 'hi' },
    { key: 'reply:D-002', itemId: 'D-002', text: 'hi', conflicts: [{}] },
    { key: 'reply:D-004', itemId: 'D-004', text: '' }];
  assert.equal(draftMark('D-001', drafts), 'draft');
  assert.equal(draftMark('D-002', drafts), 'draft!');
  assert.equal(draftMark('D-003', drafts), '');
  assert.equal(draftMark('D-004', drafts), '');
  assert.equal(draftMark('D-003', drafts, new Set(['D-003'])), 'draft');
  assert.equal(draftMark('D-003', null), '');
});

test('seen stamps for archive', () => {
  const a = item('D-001', { createdAt: T(1), messages: [{ time: T(5) }, { time: T(3) }] });
  assert.equal(lastStamp(a), T(5));
  assert.equal(lastStamp(item('D-001', { createdAt: T(1) })), T(1));
  assert.equal(lastStamp(item('D-001', { lastMessageAt: '2026-01-01T00:07:00.123456789Z' })), '2026-01-01T00:07:00.123456789Z');
});

test('relative age and deadline labels', () => {
  const now = Date.parse(T(0)) + 3 * 3600e3;
  assert.equal(relativeAge(T(0), now), '3h');
  assert.equal(relativeAge(new Date(now - 30e3).toISOString(), now), 'now');
  assert.equal(relativeAge(new Date(now - 5 * 60e3).toISOString(), now), '5m');
  assert.equal(relativeAge(new Date(now - 50 * 3600e3).toISOString(), now), '2d');
  assert.equal(relativeAge('garbage', now), '');
  assert.equal(deadlineLabel(new Date(now + 2 * 3600e3).toISOString(), now), 'due in 2h');
  assert.equal(deadlineLabel(new Date(now - 2 * 3600e3).toISOString(), now), 'overdue 2h');
  assert.equal(deadlineLabel(undefined, now), '');
});

test('inboxView combines folder, grouping, filters and counts', () => {
  const now = Date.parse(T(60));
  const items = [
    item('D-001', { unread: true, createdAt: T(1) }),
    item('N-001', { class: 'note', unread: true, createdAt: T(2) }),
    item('D-002', { state: 'answered' }),
    item('D-003', { snoozedUntil: T(500) }),
  ];
  const v = inboxView(items, { folder: 'inbox', classes: [], query: '', agent: '' }, now);
  assert.equal(v.grouped, true);
  assert.equal(v.unread, 1);
  assert.deepEqual(v.groups.map((g) => [g.group, ids(g.entries)]), [['needs-you', ['D-001']], ['notes', ['N-001']]]);
  const s = inboxView(items, { folder: 'snoozed', classes: ['note'], query: '', agent: '' }, now);
  assert.equal(s.grouped, false);
  assert.deepEqual(ids(s.rows), []);
  const a = inboxView(items, { folder: 'answered', classes: [], query: 'D-002', agent: '' }, now);
  assert.deepEqual(ids(a.rows), ['D-002']);
});

test('autoArchivable: closed items read at or after their last message', async () => {
  const { autoArchivable, readCovers } = await import('./inbox_model.js');
  const msgs = (...ts) => ts.map((m, i) => ({ author: i % 2 ? 'human' : 'agent-a', time: T(m), text: 'x' }));
  const items = [
    item('D-1', { state: 'done-unread', readAt: T(5), messages: msgs(1, 3) }),
    item('D-2', { state: 'done-unread', readAt: T(3), messages: msgs(1, 3) }),
    item('D-3', { state: 'done-unread', readAt: T(2), messages: msgs(1, 4) }),
    item('D-4', { state: 'done-unread', messages: msgs(1) }),
    item('D-5', { state: 'done-unread', readAt: T(9), unread: true, messages: msgs(1) }),
    item('D-6', { state: 'open', readAt: T(9), messages: msgs(1) }),
    item('D-7', { state: 'done', readAt: T(9), messages: msgs(1) }),
    item('D-8', { state: 'done-unread', readAt: '0001-01-01T00:00:00Z', messages: msgs(1) }),
    item('D-9', { state: 'done-unread', readAt: T(5), lastMessageAt: T(7), messages: msgs(1) }),
  ];
  assert.deepEqual(autoArchivable(items).map((it) => it.id), ['D-1', 'D-2']);
  assert.equal(readCovers(items[2]), false, 'a closing note newer than the read keeps it');
  assert.equal(readCovers(items[0]), true);
});

// Shaped like the ledger: the agent's ask carries options, my answer is a
// human message with optionKey, and the agent may report back afterwards.
const ask = (m, extra = {}) => ({ author: 'Ruff', time: T(m), text: 'ask', options: [{ key: 'a', label: 'A' }], ...extra });
const mine = (m) => ({ author: 'human', time: T(m), text: 'a: A', optionKey: 'a', optionLabel: 'A', via: 'ui' });
const report = (m, extra = {}) => ({ author: 'Ruff', time: T(m), text: 'PR opened', ...extra });
const sys = (m) => ({ author: 'system', time: T(m), text: 'delivered' });

test('needsMe: open asks I have not answered, or a follow-up with options after my answer', async () => {
  const { needsMe, isFyi } = await import('./inbox_model.js');
  const now = Date.parse(T(100));
  const cases = {
    unanswered: [item('D-1', { messages: [ask(1)] }), true, false],
    unansweredApproval: [item('A-1', { class: 'approval', messages: [ask(1)] }), true, false],
    answeredThenReport: [item('D-2', { answer: { key: 'a' }, messages: [ask(1), mine(2), report(3)] }), false, true],
    reportThenSystem: [item('D-3', { answer: { key: 'a' }, messages: [ask(1), mine(2), report(3), sys(4)] }), false, true],
    followUpWithOptions: [item('D-4', { answer: { key: 'a' }, messages: [ask(1), mine(2), ask(3)] }), true, false],
    waitingOnAgent: [item('D-5', { answer: { key: 'a' }, messages: [ask(1), mine(2)] }), false, false],
    answerOnlyInMessages: [item('D-6', { messages: [ask(1), mine(2), report(3)] }), false, true],
    snoozed: [item('D-7', { snoozedUntil: T(200), messages: [ask(1)] }), false, false],
    closed: [item('D-8', { state: 'done-unread', messages: [ask(1)] }), false, false],
    noMessages: [item('D-9', { options: [{ key: 'a', label: 'A' }] }), true, false],
  };
  for (const [name, [it, need, fyi]] of Object.entries(cases)) {
    assert.equal(needsMe(it, now), need, `${name}: needsMe`);
    assert.equal(isFyi(it, now), fyi, `${name}: isFyi`);
  }
});

test('inbox groups answered-and-reported threads under FYI, last', async () => {
  const items = [
    item('D-1', { answer: { key: 'a' }, messages: [ask(1), mine(2), report(3)] }),
    item('D-2', { messages: [ask(4)] }),
  ];
  const v = inboxView(items, { folder: 'inbox' }, Date.parse(T(100)));
  assert.deepEqual(v.groups.map((g) => [g.group, g.entries.map((e) => e.item.id)]), [['needs-you', ['D-2']], ['fyi', ['D-1']]]);
});

test('autoArchivable also takes FYI threads read after their last message', async () => {
  const { autoArchivable } = await import('./inbox_model.js');
  const fyi = (id, readAt) => item(id, { answer: { key: 'a' }, readAt, messages: [ask(1), mine(2), report(3)] });
  const items = [fyi('D-1', T(3)), fyi('D-2', T(2)), item('D-3', { readAt: T(9), messages: [ask(1)] }),
    item('D-4', { answer: { key: 'a' }, readAt: T(9), messages: [ask(1), mine(2), ask(3)] })];
  assert.deepEqual(autoArchivable(items, Date.parse(T(100))).map((it) => it.id), ['D-1']);
});

test('triageView splits the inbox into Needs you, FYI and Other tabs with counts', async () => {
  const { triageView } = await import('./inbox_model.js');
  const now = Date.parse(T(100));
  const items = [
    item('D-1', { messages: [ask(1)] }),
    item('D-2', { messages: [ask(5)] }),
    item('D-3', { answer: { key: 'a' }, messages: [ask(1), mine(2), report(3)] }),
    item('D-4', { answer: { key: 'a' }, messages: [ask(1), mine(2)] }),
    item('D-5', { state: 'done', messages: [ask(1)] }),
    item('D-6', { snoozedUntil: T(200), messages: [ask(1)] }),
    item('D-7', { owner: 'pm', messages: [{ ...ask(6), author: 'pm' }] }),
  ];
  const v = triageView(items, { tab: 'needs' }, now);
  assert.deepEqual(v.tabs, [
    { id: 'needs', label: 'Needs you', count: 3 },
    { id: 'fyi', label: 'FYI', count: 1 },
    { id: 'other', label: 'Other', count: 1 },
  ]);
  assert.deepEqual(v.rows.map((it) => it.id), ['D-7', 'D-2', 'D-1'], 'newest first, like the inbox');
  assert.deepEqual(triageView(items, { tab: 'fyi' }, now).rows.map((it) => it.id), ['D-3']);
  assert.deepEqual(triageView(items, { tab: 'other' }, now).rows.map((it) => it.id), ['D-4']);
  const pm = triageView(items, { tab: 'needs', agent: 'pm' }, now);
  assert.deepEqual([pm.tabs[0].count, pm.rows.map((it) => it.id)], [1, ['D-7']], 'a channel filters the tabs and their counts');
  assert.deepEqual(triageView(items, { tab: 'bogus' }, now).tab, 'needs');
});

test('triageRow is one line: sender, the question as subject, the newest message as preview', async () => {
  const { triageRow } = await import('./inbox_model.js');
  assert.deepEqual(triageRow(item('D-1', { owner: 'Ruff', question: 'Ship it?\n\n- details', messages: [ask(1, { text: 'Ship it?' }), report(2, { text: 'PR opened\nlink' })] })),
    { name: 'Ruff', subject: 'Ship it?', preview: 'PR opened' });
  assert.deepEqual(triageRow(item('D-2', { owner: 'Ruff', question: 'Ship it?', messages: [ask(1, { text: 'Ship it?' })] })),
    { name: 'Ruff', subject: 'Ship it?', preview: '' }, 'no preview that repeats the subject');
  assert.equal(triageRow(item('D-3', { question: '', verbatim: 'Post this', messages: [] })).subject, 'Post this');
});

test('nextRow: the row after the one I acted on, else the one before, in the order I saw', async () => {
  const { nextRow } = await import('./inbox_model.js');
  assert.equal(nextRow(['a', 'b', 'c'], [], 'b'), 'c');
  assert.equal(nextRow(['a', 'b', 'c'], [], 'c'), 'b', 'the last row steps back');
  assert.equal(nextRow(['b'], [], 'b'), null, 'nothing left');
  assert.equal(nextRow(['a', 'c'], ['a', 'b', 'c'], 'b'), 'c', 'already gone from the list: use the order before');
  assert.equal(nextRow(['a'], ['a', 'b', 'c'], 'b'), 'a', 'skip rows that left meanwhile');
  assert.equal(nextRow(['a', 'c'], ['a', 'c'], 'x'), 'a', 'unknown: the top row');
  assert.equal(nextRow([], [], 'x'), null);
});

test('triageView narrows by class, and the tab counts follow', async () => {
  const { triageView } = await import('./inbox_model.js');
  const now = Date.parse(T(100));
  const items = [
    item('D-1', { messages: [ask(1)] }),
    item('A-2', { class: 'approval', messages: [ask(2)] }),
  ];
  const v = triageView(items, { tab: 'needs', classes: ['approval'] }, now);
  assert.deepEqual([v.tabs[0].count, v.rows.map((it) => it.id)], [1, ['A-2']]);
});
