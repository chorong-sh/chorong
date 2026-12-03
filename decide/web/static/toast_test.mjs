import test from 'node:test';
import assert from 'node:assert/strict';
import { TOAST_MS, createToastTimer } from './toast.js';

function clock() {
  let t = 0;
  const timers = new Map();
  let id = 0;
  return {
    now: () => t,
    set: (fn, ms) => { timers.set(++id, { fn, at: t + ms }); return id; },
    clear: (i) => timers.delete(i),
    advance(ms) {
      t += ms;
      for (const [i, x] of [...timers]) if (x.at <= t) { timers.delete(i); x.fn(); }
    },
    pending: () => timers.size,
  };
}

test('every toast lasts TOAST_MS, three seconds', () => {
  assert.equal(TOAST_MS, 3000);
  const c = clock();
  let gone = 0;
  const t = createToastTimer({ onExpire: () => gone++, ...c });
  t.start();
  c.advance(TOAST_MS - 1);
  assert.equal(gone, 0);
  c.advance(1);
  assert.equal(gone, 1);
});

test('pause keeps the time left; resume runs only that', () => {
  const c = clock();
  let gone = 0;
  const t = createToastTimer({ onExpire: () => gone++, ...c });
  t.start();
  c.advance(1000);
  t.pause();
  c.advance(60000);
  assert.equal(gone, 0, 'paused: never expires');
  assert.equal(t.remaining(), TOAST_MS - 1000);
  t.pause();
  assert.equal(t.remaining(), TOAST_MS - 1000, 'a second pause changes nothing');
  t.resume();
  c.advance(TOAST_MS - 1001);
  assert.equal(gone, 0);
  c.advance(1);
  assert.equal(gone, 1);
  t.resume();
  c.advance(10000);
  assert.equal(gone, 1, 'resume after expiry does not fire again');
});

test('a new toast restarts the full time and drops the old timer', () => {
  const c = clock();
  let gone = 0;
  const t = createToastTimer({ onExpire: () => gone++, ...c });
  t.start();
  c.advance(TOAST_MS - 500);
  t.pause();
  t.start();
  assert.equal(c.pending(), 1);
  c.advance(TOAST_MS - 1);
  assert.equal(gone, 0);
  c.advance(1);
  assert.equal(gone, 1);
});
