import test from 'node:test';
import assert from 'node:assert/strict';

class FakeEl {
  constructor(tag) {
    Object.assign(this, { tagName: tag.toUpperCase(), children: [], attrs: {}, dataset: {}, className: '', textContent: '', value: '', hidden: false, style: {}, scrollHeight: 40 });
    const self = this;
    this.classList = { toggle(c, on) { const s = new Set(self.className.split(/\s+/).filter(Boolean)); if (on ?? !s.has(c)) s.add(c); else s.delete(c); self.className = [...s].join(' '); }, contains: (c) => self.className.split(/\s+/).includes(c) };
  }
  setAttribute(k, v) { this.attrs[k] = String(v); if (k === 'class') this.className = String(v); }
  addEventListener(type, fn) { (this.on ??= {})[type] = [...(this.on?.[type] ?? []), fn]; }
  click() { if (!this.disabled) for (const fn of this.on?.click ?? []) fn({ preventDefault() {}, target: this }); }
  focus() {}
  scrollIntoView() {}
  contains(node) { return node === this || this.children.some((c) => c.contains?.(node)); }
  get childNodes() { return this.children; }
  append(...nodes) { for (const n of nodes) if (n !== '' && n != null) this.children.push(typeof n === 'string' ? { textContent: n, children: [], className: '', tagName: '#TEXT' } : n); }
  replaceChildren(...nodes) { this.children = []; this.append(...nodes); }
  walk(fn) { fn(this); for (const c of this.children) { if (c.walk) c.walk(fn); else fn(c); } }
  querySelectorAll(sel) {
    const out = [];
    const last = sel.trim().split(/\s+/).pop();
    const [tag, cls] = last.includes('.') ? last.split('.') : [last, ''];
    this.walk((n) => { if (n.tagName !== '#TEXT' && (!tag || n.tagName === tag.toUpperCase()) && (!cls || (n.className ?? '').split(/\s+/).includes(cls))) out.push(n); });
    return out;
  }
  querySelector(sel) { return this.querySelectorAll(sel)[0] ?? null; }
}

// openThread renders one open question; fail() makes the API answer 500.
// posts records each POST path.
async function openThread() {
  const keys = ['document', 'window', 'requestAnimationFrame', 'location', 'fetch'];
  const saved = Object.fromEntries(keys.map((k) => [k, globalThis[k]]));
  let ok = true;
  globalThis.document = {
    createElement: (tag) => new FakeEl(tag),
    createElementNS: (_, tag) => new FakeEl(tag),
    createTextNode: (t) => ({ textContent: String(t), children: [], className: '', tagName: '#TEXT' }),
    addEventListener: () => {}, activeElement: null, visibilityState: 'visible',
  };
  globalThis.window = { addEventListener: () => {}, innerHeight: 800 };
  globalThis.requestAnimationFrame = () => {};
  globalThis.location = { origin: 'http://localhost', hash: '#/item/D-1' };
  const posts = [];
  globalThis.fetch = async (url, init) => { if (init?.method === 'POST') posts.push(new URL(url, 'http://x').pathname); return { ok, status: ok ? 200 : 500, json: async () => ({}) }; };
  const { createThreadView } = await import('./thread_view.js');
  const root = new FakeEl('main');
  const view = createThreadView({ root, toast: () => {}, hint: () => '' });
  const now = new Date().toISOString();
  view.render({ items: [{ id: 'D-1', kind: 'relay', state: 'open', owner: 'ada', question: 'q', createdAt: now, options: [{ key: 'y', label: 'Yes' }] }],
    drafts: [], display: {}, busHealth: null }, { name: 'item', arg: 'D-1' });
  const stays = () => globalThis.location.hash === '#/item/D-1' && root.children.length > 0;
  return { view, posts, stays, fail: () => { ok = false; }, restore: () => { for (const k of keys) globalThis[k] = saved[k]; } };
}
const flush = () => new Promise((r) => setTimeout(r, 0));

test('archiving the open thread keeps it open, also when the archive fails', async () => {
  const t = await openThread();
  try {
    await t.view.archive();
    assert.ok(t.posts.some((p) => p.endsWith('/archive')));
    assert.ok(t.stays(), 'the thread stays on screen');
    t.fail();
    await t.view.archive();
    assert.ok(t.stays());
  } finally { t.restore(); }
});

test('answering an option keeps the thread open', async () => {
  const t = await openThread();
  try {
    t.view.answerOption(1);
    await flush(); await flush();
    assert.ok(t.posts.some((p) => p.endsWith('/answer')));
    assert.ok(t.stays(), 'the thread stays on screen');
  } finally { t.restore(); }
});
