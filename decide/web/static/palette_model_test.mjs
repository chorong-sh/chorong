import test from 'node:test';
import assert from 'node:assert/strict';
import { buildCommands, filterCommands, isPaletteKey } from './palette_model.js';

const ctx = {
  tabs: [{ id: 'needs', label: 'Needs you', count: 3 }, { id: 'fyi', label: 'FYI', count: 1 }],
  folders: [['inbox', 'Inbox'], ['snoozed', 'Snoozed']],
  channels: ['ruff', 'pm'],
  item: { id: 'D-7', open: true, options: [{ key: 'y', label: 'Yes' }, { key: 'n', label: 'No' }] },
  asks: false,
  hint: (name) => ({ 'goto.inbox': 'g i', 'detail.archive': 'e' }[name] ?? ''),
};

test('buildCommands lists tabs, folders, views, channels and the open thread', () => {
  const cmds = buildCommands(ctx);
  const ids = cmds.map((c) => c.id);
  assert.deepEqual(ids.slice(0, 2), ['answer:y', 'answer:n'], 'answers to the open thread come first');
  for (const id of ['tab:needs', 'tab:fyi', 'folder:inbox', 'folder:snoozed', 'view:compose', 'view:status', 'view:contacts', 'view:settings',
    'channel:ruff', 'channel:pm', 'item:archive', 'item:snooze', 'item:flag', 'item:reply']) assert.ok(ids.includes(id), id);
  assert.equal(ids.includes('view:asks'), false);
  assert.deepEqual(cmds.find((c) => c.id === 'answer:y'), { id: 'answer:y', label: 'Answer y: Yes', group: 'D-7', hint: 'y', index: 1 });
  assert.equal(cmds.find((c) => c.id === 'tab:needs').label, 'Needs you (3)');
  assert.equal(cmds.find((c) => c.id === 'folder:inbox').hint, 'g i');
  assert.equal(cmds.find((c) => c.id === 'item:archive').hint, 'e');
});

test('buildCommands leaves out thread actions without an open thread, and answers on a closed one', () => {
  assert.equal(buildCommands({ ...ctx, item: null }).some((c) => c.id.startsWith('item:') || c.id.startsWith('answer:')), false);
  const closed = buildCommands({ ...ctx, item: { id: 'D-7', open: false, options: ctx.item.options } }).map((c) => c.id);
  assert.equal(closed.some((id) => id.startsWith('answer:') || id === 'item:archive' || id === 'item:snooze'), false);
  assert.ok(closed.includes('item:flag'));
});

test('filterCommands matches every word, prefix matches first', () => {
  const cmds = buildCommands(ctx);
  assert.equal(filterCommands(cmds, '').length, cmds.length);
  assert.deepEqual(filterCommands(cmds, 'arch').map((c) => c.id), ['item:archive']);
  assert.deepEqual(filterCommands(cmds, 'chan ruff').map((c) => c.id), ['channel:ruff']);
  assert.deepEqual(filterCommands(cmds, 'SNOOZ').map((c) => c.id), ['item:snooze', 'folder:snoozed']);
  assert.deepEqual(filterCommands(cmds, 'zzz'), []);
});

test('isPaletteKey is Cmd+K or Ctrl+K and nothing else', () => {
  const ev = (o) => ({ key: 'k', metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, ...o });
  assert.equal(isPaletteKey(ev({ metaKey: true })), true);
  assert.equal(isPaletteKey(ev({ ctrlKey: true })), true);
  assert.equal(isPaletteKey(ev({ ctrlKey: true, key: 'K' })), true);
  assert.equal(isPaletteKey(ev({})), false);
  assert.equal(isPaletteKey(ev({ ctrlKey: true, shiftKey: true })), false);
  assert.equal(isPaletteKey(ev({ ctrlKey: true, altKey: true })), false);
  assert.equal(isPaletteKey(ev({ ctrlKey: true, isComposing: true })), false);
});
