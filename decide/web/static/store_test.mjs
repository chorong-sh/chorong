import test from 'node:test';
import assert from 'node:assert/strict';
import { createStore, emptyState, applyResync, applyDelta, parseRoute, freshness, busDown, streamStale, STREAM_STALE_MS } from './store.js';

const item = (id, o = {}) => ({ id, question: id, state: 'open', unread: true, createdAt: '2026-01-01T00:00:00Z', ...o });

test('resync replaces items and sets seq', () => {
  const s0 = { ...emptyState(), items: [item('D1')], seq: 3 };
  const s1 = applyResync(s0, { seq: 9, items: [item('D2')], status: { x: 1 } }, 5);
  assert.deepEqual(s1.items.map((i) => i.id), ['D2']);
  assert.equal(s1.seq, 9);
  assert.equal(s1.syncedAt, 5);
  assert.deepEqual(s1.status, { x: 1 });
  assert.equal(s0.items[0].id, 'D1', 'input is not mutated');
});

test('delta upserts and deletes in seq order', () => {
  const s0 = { ...emptyState(), items: [item('D1'), item('D2')], seq: 4 };
  const s1 = applyDelta(s0, { seq: 7, changes: [
    { seq: 7, id: 'D1', deleted: true },
    { seq: 5, id: 'D3', item: item('D3') },
    { seq: 6, id: 'D2', item: item('D2', { question: 'changed' }) },
  ] });
  assert.deepEqual(s1.items.map((i) => i.id).sort(), ['D2', 'D3']);
  assert.equal(s1.items.find((i) => i.id === 'D2').question, 'changed');
  assert.equal(s1.seq, 7);
  assert.equal(s0.items.length, 2);
});

test('stale delta is ignored', () => {
  const s0 = { ...emptyState(), items: [item('D1')], seq: 10 };
  assert.equal(applyDelta(s0, { seq: 9, changes: [{ seq: 9, id: 'D1', deleted: true }] }), s0);
});

test('delta carries status and bus health', () => {
  const s1 = applyDelta(emptyState(), { seq: 1, changes: [], status: { a: 1 }, busHealth: { daemon: 'down' } });
  assert.deepEqual(s1.status, { a: 1 });
  assert.ok(busDown(s1.busHealth));
  assert.ok(!busDown({ daemon: 'up', transport: 'up' }));
  assert.ok(!busDown(null));
});

test('parseRoute', () => {
  assert.deepEqual(parseRoute(''), { name: 'inbox', arg: '' });
  assert.deepEqual(parseRoute('#/item/D12'), { name: 'item', arg: 'D12' });
  assert.deepEqual(parseRoute('#/item/a%20b'), { name: 'item', arg: 'a b' });
  assert.deepEqual(parseRoute('#/folder/open'), { name: 'folder', arg: 'open' });
  assert.deepEqual(parseRoute('#/settings'), { name: 'settings', arg: '' });
  assert.deepEqual(parseRoute('#/item'), { name: 'inbox', arg: '' });
  assert.deepEqual(parseRoute('#/nope'), { name: 'inbox', arg: '' });
  assert.deepEqual(parseRoute('#/item/%E0'), { name: 'inbox', arg: '' });
});

test('freshness', () => {
  assert.equal(freshness('connected', 1), 'connected');
  assert.equal(freshness('reconnecting', 1), 'reconnecting');
  assert.equal(freshness('offline', null), 'offline');
  assert.equal(freshness('connecting', null), 'connecting');
  assert.equal(freshness('connecting', 1), 'connecting', 'a cached copy is not offline before the first try');
  const t = new Date(2026, 0, 1, 9, 5).getTime();
  assert.equal(freshness('offline', t), 'offline · copy from 09:05');
});

test('storedSkin keeps known styles, reads the old glass name as air, else nothing', async () => {
  const { storedSkin, SKINS } = await import('./store.js');
  assert.deepEqual(SKINS, ['classic', 'air']);
  assert.equal(storedSkin('air'), 'air');
  assert.equal(storedSkin('classic'), 'classic');
  assert.equal(storedSkin('glass'), 'air', 'Glass was renamed to Air');
  assert.equal(storedSkin('bogus'), null);
  assert.equal(storedSkin(null), null);
});

test('start draws the cached snapshot, then resyncs from 0, so a stale cached item cannot outlive a reload', async () => {
  const saved = { EventSource: globalThis.EventSource, document: globalThis.document, window: globalThis.window, setInterval: globalThis.setInterval };
  const urls = [];
  const sources = [];
  class FakeES {
    static CLOSED = 2;
    constructor(url) { urls.push(url); this.on = {}; this.readyState = 1; sources.push(this); }
    addEventListener(type, fn) { this.on[type] = fn; }
    close() {}
  }
  Object.assign(globalThis, { EventSource: FakeES, document: { addEventListener() {}, visibilityState: 'visible' }, window: { addEventListener() {} }, setInterval: () => 0 });
  try {
    // A snapshot whose seq is past the change that archived D-043 but whose
    // item predates it: resuming from its seq would never resend that change.
    const stale = item('D-043', { state: 'done' });
    const store = createStore({ loadCached: async () => ({ seq: 1500, items: [stale] }) });
    const drawn = [];
    store.subscribe((s) => drawn.push(s.items.length));
    await store.start();
    assert.ok(drawn.includes(1), 'the cached items show before the stream answers');
    assert.deepEqual(urls, ['/api/v1/events?since=0']);

    sources[0].on.resync({ data: JSON.stringify({ seq: 1600, items: [{ ...stale, archivedAt: '2026-12-03T02:34:55Z' }] }) });
    assert.equal(store.state.items[0].archivedAt, '2026-12-03T02:34:55Z');

    store.reconnect();
    assert.equal(urls[1], '/api/v1/events?since=1600', 'a later reconnect resumes from where the stream got to');
  } finally {
    Object.assign(globalThis, saved);
  }
});

test('a stream with no frame for longer than STREAM_STALE_MS is stale', () => {
  assert.ok(!streamStale(1000, 1000 + STREAM_STALE_MS), 'at the limit it is still live');
  assert.ok(streamStale(1000, 1001 + STREAM_STALE_MS));
  assert.ok(STREAM_STALE_MS > 25000, 'longer than the server ping interval');
});

test('a new store is connecting, not offline, until its first stream event', () => {
  let seen = '';
  createStore().subscribe((_, conn) => { seen = conn; });
  assert.equal(seen, 'connecting');
});

test('resync keeps the quiet archive minutes, so the inbox knows whether to keep answered threads', () => {
  const s1 = applyResync(emptyState(), { seq: 1, items: [], quietArchiveMinutes: 10 });
  assert.equal(s1.quietArchiveMinutes, 10);
  assert.equal(applyResync(s1, { seq: 2, items: [] }).quietArchiveMinutes, 10, 'kept when the event has none');
  assert.equal(emptyState().quietArchiveMinutes, 0);
});

test('storedSize keeps one of the Size choices and drops anything else', async () => {
  const { SIZES, storedSize } = await import('./store.js');
  assert.deepEqual(SIZES, ['80%', '90%', '100%', '110%', '120%']);
  for (const v of SIZES) assert.equal(storedSize(v), v);
  for (const v of [null, '', '75%', '100', 'big']) assert.equal(storedSize(v), null);
});
