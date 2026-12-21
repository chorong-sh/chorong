import test from 'node:test';
import assert from 'node:assert/strict';
import {
  badgeOf, effectiveClass, hasUnread, unreadCount, sortItems, inboxEntries, selectFolder,
  matchesQuery, filterEntries, snippet, undelivered, draftMark, lastStamp, relativeAge,
  deadlineLabel, inboxView, waitingCount, subjectOf,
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
  // A-003 is not open, so it is not nested and, being answered, sits in
  // the last group; A-004's parent is absent.
  assert.deepEqual(ids(out), ['A-004', 'D-001', 'A-003']);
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
  const held = item('D-001', { state: 'answered', answeredAt: T(5), delivery: [{ at: T(6), outcome: 'held', reason: 'owner pane changed: owner ada, found bob' }] });
  assert.deepEqual(undelivered(held), { error: 'owner pane changed: owner ada, found bob' });
  assert.match(snippet(held), /^not delivered: owner pane changed: owner ada, found bob /);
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

test('classLabel: the class name as a word, the same list the chips use', async () => {
  const { classLabel, CLASS_CHIPS } = await import('./inbox_model.js');
  const want = { approval: 'Approval', decision: 'Decision', fact: 'Fact', task: 'Task', request: 'Request', inbound: 'Inbound', note: 'Note', record: 'Record' };
  for (const [c, label] of Object.entries(want)) assert.equal(classLabel(item('x', { class: c })), label, c);
  assert.equal(classLabel(item('x')), 'Decision', 'no class is a decision');
  assert.deepEqual(CLASS_CHIPS.map(([, cls, label]) => [cls, label]),
    [['approval', 'Approval'], ['decision', 'Decision'], ['fact', 'Fact'], ['task', 'Task'], ['request', 'Request'], ['inbound', 'Inbound'], ['note', 'Note']]);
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

test('noReplyLabel: my answer or reply with no word from the agent for 10 minutes', async () => {
  const { noReplyLabel, NO_REPLY_AFTER_MS } = await import('./inbox_model.js');
  const now = Date.parse('2026-12-02T12:30:00Z');
  const at = (m) => new Date(now - m * 60e3).toISOString();
  const ask = (m) => ({ author: 'ruff', time: at(m), text: 'Which?', options: [{ key: 'a', label: 'A' }] });
  const mine = (m) => ({ author: 'human', time: at(m), text: 'a: A', optionKey: 'a' });
  const it = (state, messages) => ({ id: 'D-1', owner: 'ruff', state, createdAt: at(60), messages });
  assert.equal(NO_REPLY_AFTER_MS, 10 * 60e3);
  assert.equal(noReplyLabel(it('answered', [ask(30), mine(14)]), now), 'no reply from ruff for 14m');
  assert.equal(noReplyLabel(it('open', [ask(30), mine(25)]), now), 'no reply from ruff for 25m', 'a plain reply counts too');
  assert.equal(noReplyLabel(it('answered', [ask(30), mine(9)]), now), '', 'not before 10 minutes');
  assert.equal(noReplyLabel(it('answered', [ask(30), mine(20), { author: 'system', time: at(5), text: 'delivered' }]), now),
    'no reply from ruff for 20m', 'a system note is not a reply');
  assert.equal(noReplyLabel(it('open', [ask(30), mine(20), { author: 'ruff', time: at(5), text: 'on it' }]), now), '', 'the agent spoke');
  assert.equal(noReplyLabel(it('done', [ask(30), mine(20)]), now), '', 'done clears it');
  assert.equal(noReplyLabel(it('done-unread', [ask(30), mine(20)]), now), '');
  assert.equal(noReplyLabel(it('withdrawn', [ask(30), mine(20)]), now), '', 'withdrawn clears it');
  assert.equal(noReplyLabel(it('open', [ask(30)]), now), '', 'still waiting on me');
  assert.equal(noReplyLabel(it('answered', [ask(30), mine(125)]), now), 'no reply from ruff for 2h');
});

test('waitingCount counts threads waiting on me, not unread ones', () => {
  const agent = (m, o = {}) => ({ author: 'agent-a', time: T(m), text: 'x', ...o });
  const waiting = item('D-1', { messages: [agent(1)], readAt: T(5) });
  const unreadFyi = item('F-2', { state: 'answered', answeredAt: T(2), messages: [agent(1), { author: 'human', time: T(2), text: 'a' }, agent(3)] });
  const readNote = item('N-3', { class: 'note', messages: [agent(1)], readAt: T(5) });
  const unreadNote = item('N-4', { class: 'note', messages: [agent(1)] });
  const now = Date.parse(T(10));
  assert.equal(waitingCount([waiting, unreadFyi, readNote, unreadNote], now), 2);
  assert.equal(waitingCount([], now), 0);
});

test('a quiet-archived thread leaves the inbox for Done until its next message', () => {
  const t = (m) => new Date(Date.UTC(2026, 11, 2, 12, m)).toISOString();
  const hidden = { id: 'D-001', state: 'open', createdAt: t(0), lastMessageAt: t(0), archivedAt: t(20) };
  const back = { id: 'D-002', state: 'open', createdAt: t(0), lastMessageAt: t(30), archivedAt: t(20) };
  const answered = { id: 'D-003', state: 'answered', createdAt: t(0), lastMessageAt: t(0), archivedAt: t(20) };
  const items = [hidden, back, answered];
  assert.deepEqual(selectFolder(items, 'inbox').map((it) => it.id), ['D-002']);
  assert.deepEqual(selectFolder(items, 'done').map((it) => it.id).sort(), ['D-001', 'D-003']);
  assert.deepEqual(selectFolder(items, 'answered').map((it) => it.id), ['D-003']);
});

test('with the quiet archive on, answered and done threads stay in the inbox until hidden', () => {
  const t = (m) => new Date(Date.UTC(2026, 11, 2, 12, m)).toISOString();
  const answered = { id: 'D-001', state: 'answered', createdAt: t(0), lastMessageAt: t(10) };
  const done = { id: 'D-002', state: 'done', createdAt: t(0), lastMessageAt: t(10), readAt: t(11) };
  const open = { id: 'D-003', state: 'open', createdAt: t(0), lastMessageAt: t(10) };
  const gone = { id: 'D-004', state: 'withdrawn', createdAt: t(0), lastMessageAt: t(10) };
  const items = [answered, done, open, gone];
  const ids = (f, keep) => selectFolder(items, f, Date.now(), keep).map((it) => it.id).sort();
  assert.deepEqual(ids('inbox', true), ['D-001', 'D-002', 'D-003'], 'kept until quiet');
  assert.deepEqual(ids('inbox', false), ['D-003'], 'off: answered and done leave at once');
  assert.deepEqual(ids('answered', true), ['D-001'], 'Answered stays a view');
  assert.deepEqual(ids('done', true), ['D-002'], 'Done stays a view');
  answered.archivedAt = t(20);
  done.archivedAt = t(20);
  assert.deepEqual(ids('inbox', true), ['D-003'], 'hidden once quiet');
  assert.deepEqual(ids('done', true), ['D-001', 'D-002'], 'Done is done or hidden');
});

test('answered and done threads sit in their own last group, newest first, not under Needs you', () => {
  const t = (m) => new Date(Date.UTC(2026, 11, 2, 12, m)).toISOString();
  const items = [
    { id: 'D-001', class: 'decision', state: 'open', createdAt: t(0), lastMessageAt: t(1) },
    { id: 'D-002', class: 'decision', state: 'answered', createdAt: t(0), lastMessageAt: t(5) },
    { id: 'A-003', class: 'approval', state: 'done', createdAt: t(0), lastMessageAt: t(9), readAt: t(9) },
    { id: 'D-004', class: 'decision', state: 'done-unread', createdAt: t(0), lastMessageAt: t(7), unread: true },
  ];
  const v = inboxView(items, { keepSettled: true });
  const groups = Object.fromEntries(v.groups.map((g) => [g.group, g.entries.map((e) => e.item.id)]));
  assert.deepEqual(groups['needs-you'], ['D-001']);
  assert.equal(groups.approvals, undefined);
  assert.deepEqual(groups.settled, ['A-003', 'D-004', 'D-002'], 'newest first');
  assert.equal(v.groups.at(-1).group, 'settled');
  assert.equal(v.groups.at(-1).label, 'Answered & done');
  items[1].archivedAt = t(20);
  const after = inboxView(items, { keepSettled: true });
  assert.deepEqual(after.groups.at(-1).entries.map((e) => e.item.id), ['A-003', 'D-004'], 'leaves the group when hidden');
});

test('keepsSettled: answered and done threads stay in the inbox unless the setting is Immediately', async () => {
  const { keepsSettled } = await import('./inbox_model.js');
  assert.equal(keepsSettled({ quietArchiveMinutes: -1 }), true, 'Off: they stay until archived by hand');
  assert.equal(keepsSettled({ quietArchiveMinutes: 10 }), true, 'a wait: they stay until quiet');
  assert.equal(keepsSettled({ quietArchiveMinutes: 0 }), false, 'Immediately: they leave at once');
  assert.equal(keepsSettled({}), false, 'unknown is the default, Immediately');
});

test('subjectOf is the question on one line, never the latest reply', () => {
  const it = item('D-1', { question: 'Ship it?\n\n- canary green', messages: [{ author: 'agent-a', text: 'done' }] });
  assert.equal(subjectOf(it), 'Ship it? - canary green');
  assert.equal(subjectOf(item('N-2', { question: '', verbatim: '  a  note ' })), 'a note');
  assert.equal(subjectOf(item('X-3', { question: '' })), '');
  assert.equal(subjectOf(null), '');
});

const quietNote = (archived) => ({
  id: 'N-204', class: 'note', owner: 'ip', state: 'open', question: 'Built',
  createdAt: '2026-12-03T02:04:07.047457808Z',
  messages: [{ author: 'agent', text: 'Built', time: '2026-12-03T02:04:07.047457808Z' }],
  ...(archived ? { archivedAt: '2026-12-03T02:14:15.44267659Z' } : {}),
});

test('archivedLabel marks a thread that sits in Done and not in the inbox', async () => {
  const { archivedLabel } = await import('./inbox_model.js');
  const A = 'Archived · in Done';
  assert.equal(archivedLabel(quietNote(true)), A, 'quiet-hidden');
  assert.equal(archivedLabel(quietNote(true), true), A, 'quiet-hidden while the inbox keeps settled threads');
  assert.equal(archivedLabel(quietNote(false)), '', 'still in the inbox');
  const done = { ...quietNote(false), state: 'done' };
  assert.equal(archivedLabel(done), A, 'done leaves the inbox when it keeps nothing settled');
  assert.equal(archivedLabel(done, true), '', 'done stays in an inbox that keeps settled threads');
  assert.equal(archivedLabel({ ...quietNote(true), state: 'withdrawn' }), '', 'withdrawn is not in Done');
  const replied = { ...quietNote(true), messages: [...quietNote(true).messages, { author: 'agent', text: 'more', time: '2026-12-03T02:20:00Z' }] };
  assert.equal(archivedLabel(replied), '', 'a message after the archive brings it back');
});
