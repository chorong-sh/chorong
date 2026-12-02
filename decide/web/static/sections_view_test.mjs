import test from 'node:test';
import assert from 'node:assert/strict';

class FakeEl {
  constructor(tag) { this.tagName = tag.toUpperCase(); this.attrs = {}; this.children = []; this.textContent = ''; }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  append(...nodes) { for (const n of nodes) if (n !== '' && n != null) this.children.push(n); }
  addEventListener() {}
}

async function counts(c) {
  const prev = globalThis.document;
  globalThis.document = { createElement: (t) => new FakeEl(t), createTextNode: (t) => ({ textContent: String(t) }) };
  try {
    const { channelCounts } = await import('./sections_view.js');
    return channelCounts(c).map((n) => [n.attrs.class, n.textContent, n.attrs['aria-label']]);
  } finally { globalThis.document = prev; }
}

test('a channel shows its need-you badge first, then its FYI count in gray', async () => {
  assert.deepEqual(await counts({ needs: 2, fyi: 3 }), [
    ['channel-count', '2', '2 need you'], ['channel-fyi muted', '3', '3 FYI']]);
  assert.deepEqual(await counts({ needs: 0, fyi: 3 }), [['channel-fyi muted', '3', '3 FYI']]);
  assert.deepEqual(await counts({ needs: 1, fyi: 0 }), [['channel-count', '1', '1 need you']]);
  assert.deepEqual(await counts({ needs: 0, fyi: 0 }), []);
});
