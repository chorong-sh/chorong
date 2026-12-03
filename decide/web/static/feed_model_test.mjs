import test from 'node:test';
import assert from 'node:assert/strict';
import { feedPosts, feedFollows, endMargin } from './feed_model.js';

const now = Date.parse('2026-01-01T12:00:00Z');
const ago = (s) => new Date(now - s * 1000).toISOString();
const base = { kind: 'relay', state: 'open', class: 'decision', owner: 'infra' };

test('feedPosts: one agent, current folder, oldest first like a chat', () => {
  const items = [
    { ...base, id: 'D-2', question: 'second', createdAt: ago(60) },
    { ...base, id: 'D-1', question: 'first', createdAt: ago(600) },
    { ...base, id: 'D-3', owner: 'other', question: 'not mine', createdAt: ago(30) },
    { ...base, id: 'D-4', state: 'done', question: 'closed', createdAt: ago(10) },
  ];
  assert.deepEqual(feedPosts(items, 'infra', 'inbox', now).map((p) => p.item.id), ['D-1', 'D-2']);
});

test('feedPosts: inline choices only for open relay decisions, never approvals', () => {
  const opts = [{ key: 'a', label: 'A' }, { key: 'b', label: 'B', recommended: true }];
  const items = [
    { ...base, id: 'D-1', options: opts, createdAt: ago(5) },
    { ...base, id: 'A-1', class: 'approval', options: [{ key: 'yes', label: 'Ship' }], createdAt: ago(4) },
    { ...base, id: 'N-1', class: 'note', kind: '', createdAt: ago(3) },
    { ...base, id: 'Q-1', class: 'fact', freeText: true, createdAt: ago(2) },
  ];
  const byId = Object.fromEntries(feedPosts(items, 'infra', 'inbox', now).map((p) => [p.item.id, p]));
  assert.deepEqual(byId['D-1'].choices, opts);
  assert.equal(byId['A-1'].choices.length, 0);
  assert.equal(byId['A-1'].approval, true);
  assert.equal(byId['N-1'].choices.length, 0);
  assert.equal(byId['Q-1'].choices.length, 0);
  assert.equal(byId['Q-1'].freeText, true);
});

test('feedPosts: replies count messages after the question', () => {
  const items = [{ ...base, id: 'D-1', createdAt: ago(9), messages: [
    { author: 'infra', time: ago(9), text: 'q' }, { author: 'infra', time: ago(8), text: 'more' }, { author: 'human', time: ago(7), text: 'ok' },
  ] }];
  const [p] = feedPosts(items, 'infra', 'inbox', now);
  assert.equal(p.replies, 2);
  assert.equal(p.last, ago(7));
});

test('feedPosts: no agent means no feed', () => {
  assert.deepEqual(feedPosts([{ ...base, id: 'D-1', createdAt: ago(1) }], '', 'inbox', now), []);
});

test('bubbleClickOpens: a plain click opens the thread; controls and text selection do not', async () => {
  const { bubbleClickOpens } = await import('./feed_model.js');
  const target = (inside) => ({ closest: (sel) => (inside && sel.split(',').map((s) => s.trim()).includes(inside) ? {} : null) });
  assert.equal(bubbleClickOpens(target(null), ''), true);
  for (const tag of ['a', 'button', 'input', 'textarea', 'select', 'summary', 'label']) {
    assert.equal(bubbleClickOpens(target(tag), ''), false, `${tag} keeps its own click`);
  }
  assert.equal(bubbleClickOpens(target(null), 'selected words'), false, 'ending a selection must not open the thread');
  assert.equal(bubbleClickOpens({}, ''), true, 'a text node target has no closest');
});

test('feedPosts marks threads I answered whose agent only reported back as FYI', () => {
  const items = [
    { ...base, id: 'D-1', createdAt: ago(9), answer: { key: 'a' }, messages: [
      { author: 'infra', time: ago(9), text: 'q', options: [{ key: 'a', label: 'A' }] },
      { author: 'human', time: ago(8), text: 'a: A', optionKey: 'a' }, { author: 'infra', time: ago(7), text: 'done' }] },
    { ...base, id: 'D-2', createdAt: ago(5) },
  ];
  assert.deepEqual(feedPosts(items, 'infra', 'inbox', now).map((p) => [p.item.id, p.fyi]), [['D-1', true], ['D-2', false]]);
});

test('with the quiet archive on, an answered post stays in the feed until hidden, like the inbox', () => {
  const answered = { ...base, id: 'D-9', state: 'answered', createdAt: ago(60), lastMessageAt: ago(60) };
  const ids = (keep) => feedPosts([answered], 'infra', 'inbox', now, keep).map((p) => p.item.id);
  assert.deepEqual(ids(false), [], 'off: it leaves at once');
  assert.deepEqual(ids(true), ['D-9'], 'on: it stays until quiet');
  answered.archivedAt = ago(1);
  assert.deepEqual(ids(true), [], 'gone once hidden');
});

test('feedFollows: open at the end, then follow new posts only from the end or after my send', () => {
  assert.equal(feedFollows({ opened: true, wasAtEnd: false, added: 0 }), true, 'opening a channel shows its newest post');
  assert.equal(feedFollows({ opened: false, wasAtEnd: true, added: 1 }), true, 'a new post while I read the end');
  assert.equal(feedFollows({ opened: false, wasAtEnd: false, added: 1 }), false, 'a new post while I read further up');
  assert.equal(feedFollows({ opened: false, wasAtEnd: false, added: 1, sentByMe: true }), true, 'my own message from the box');
  assert.equal(feedFollows({ opened: false, wasAtEnd: true, added: 0 }), false, 'a re-render with nothing new keeps the place');
});

test('endMargin keeps the newest post clear of the message box', () => {
  assert.equal(endMargin({ hidden: true, height: 70, bottom: 56 }), 0);
  assert.equal(endMargin({ hidden: false, height: 70, bottom: 0 }), 70);
  assert.equal(endMargin({ hidden: false, height: 70, bottom: 56 }), 126, 'on a phone the box rides above the tab bar');
});
