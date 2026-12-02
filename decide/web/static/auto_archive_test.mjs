import test from 'node:test';
import assert from 'node:assert/strict';
import { createAutoArchiver } from './auto_archive.js';

const T = (m) => new Date(Date.UTC(2026, 0, 1, 0, m)).toISOString();
const read = (id, m = 1) => ({ id, owner: 'a', state: 'done-unread', createdAt: T(0), readAt: T(m + 1), messages: [{ author: 'a', time: T(m), text: 'x' }] });

function harness({ enabled = true, fail = () => null } = {}) {
  const calls = [];
  const toasts = [];
  const archiver = createAutoArchiver({
    enabled: () => enabled,
    archive: async (id, seen) => { calls.push([id, seen]); const e = fail(id); if (e) throw e; },
    toast: (m) => toasts.push(m),
  });
  return { archiver, calls, toasts };
}

test('sweep archives every read closed item once, guarded by its last message time', async () => {
  const { archiver, calls, toasts } = harness();
  await archiver.sweep([read('D-1'), read('D-2', 3), { id: 'D-3', state: 'open', createdAt: T(0) }]);
  assert.deepEqual(calls, [['D-1', T(1)], ['D-2', T(3)]]);
  assert.deepEqual(toasts, ['Archived 2 closed items you had read']);
  await archiver.sweep([read('D-1'), read('D-2', 3)]);
  assert.equal(calls.length, 2, 'an item already sent is not archived again');
});

test('sweep does nothing while the setting is off', async () => {
  const { archiver, calls, toasts } = harness({ enabled: false });
  await archiver.sweep([read('D-1')]);
  assert.deepEqual(calls, []);
  assert.deepEqual(toasts, []);
});

test('a refused archive is not retried until the item has a newer message', async () => {
  const { archiver, calls, toasts } = harness({ fail: (id) => (id === 'D-1' ? new Error('newer') : null) });
  await archiver.sweep([read('D-1')]);
  await archiver.sweep([read('D-1')]);
  assert.equal(calls.length, 1);
  assert.deepEqual(toasts, []);
  await archiver.sweep([read('D-1', 4)]);
  assert.equal(calls.length, 2, 'a newer message makes it a new attempt');
});

test('overlapping sweeps send each item once', async () => {
  const { archiver, calls } = harness();
  await Promise.all([archiver.sweep([read('D-1')]), archiver.sweep([read('D-1')])]);
  assert.equal(calls.length, 1);
});
