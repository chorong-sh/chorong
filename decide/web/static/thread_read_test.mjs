import test from 'node:test';
import assert from 'node:assert/strict';

class FakeEl {
  constructor(tag) {
    this.tagName = tag.toUpperCase();
    this.children = [];
    this.attrs = {};
    this.dataset = {};
    this.className = '';
    this.textContent = '';
    this.value = '';
    this.hidden = false;
    this.style = {};
    this.scrollHeight = 40;
    const self = this;
    this.classList = {
      toggle(c, on) {
        const set = new Set(self.className.split(/\s+/).filter(Boolean));
        if (on === undefined ? !set.has(c) : on) set.add(c); else set.delete(c);
        self.className = [...set].join(' ');
      },
    };
  }
  setAttribute(k, v) {
    this.attrs[k] = String(v);
    if (k === 'class') this.className = String(v);
  }
  addEventListener() {}
  focus() {}
  scrollIntoView() {}
  contains(node) { return node === this || this.children.some((c) => c.contains?.(node)); }
  get childNodes() { return this.children; }
  append(...nodes) {
    for (const n of nodes) {
      if (n === '' || n == null) continue;
      this.children.push(typeof n === 'string' ? { textContent: n, children: [], className: '', tagName: '#TEXT' } : n);
    }
  }
  replaceChildren(...nodes) { this.children = []; this.append(...nodes); }
  walk(fn) { fn(this); for (const c of this.children) { if (c.walk) c.walk(fn); else fn(c); } }
  querySelectorAll(sel) {
    const out = [];
    this.walk((n) => {
      if (sel === 'button' && n.tagName === 'BUTTON') out.push(n);
    });
    return out;
  }
  allText() {
    const parts = [];
    this.walk((n) => { if (n.textContent) parts.push(n.textContent); });
    return parts.join(' ');
  }
}

// renderThread renders one item in a fresh thread view and returns the API
// paths it posted to.
async function renderThread(item) {
  const keys = ['document', 'window', 'requestAnimationFrame', 'location', 'fetch'];
  const saved = Object.fromEntries(keys.map((k) => [k, globalThis[k]]));
  const posts = [];
  globalThis.document = {
    createElement: (tag) => new FakeEl(tag), createElementNS: (ns, tag) => new FakeEl(tag),
    createTextNode: (t) => ({ textContent: String(t), children: [], className: '', tagName: '#TEXT' }),
    addEventListener: () => {},
    activeElement: null,
    visibilityState: 'visible',
  };
  globalThis.window = { addEventListener: () => {}, innerHeight: 800 };
  globalThis.requestAnimationFrame = () => {};
  globalThis.location = { origin: 'http://localhost', hash: '#/item/' + item.id };
  globalThis.fetch = async (url, init) => {
    if (init?.method === 'POST') posts.push(url);
    return { ok: true, status: 200, json: async () => ({}) };
  };
  try {
    const { createThreadView } = await import('./thread_view.js');
    const view = createThreadView({ root: new FakeEl('div'), toast: () => {}, hint: () => '' });
    const state = { items: [item], drafts: [], display: {}, busHealth: null };
    view.render(state, { name: 'item', arg: item.id });
    view.render(state, { name: 'item', arg: item.id });
    await new Promise((r) => setTimeout(r, 0));
    return posts;
  } finally {
    for (const k of keys) globalThis[k] = saved[k];
  }
}

const T = (m) => new Date(Date.UTC(2026, 0, 1, 0, m)).toISOString();

test('opening a closed item marks it read once, even with no unread agent message', async () => {
  const posts = await renderThread({ id: 'D-1', kind: 'relay', state: 'done-unread', owner: 'ada', question: 'Q?', createdAt: T(0),
    readAt: T(1), messages: [{ author: 'ada', time: T(0), text: 'Q?' }, { author: 'human', time: T(2), text: 'thanks' }] });
  assert.deepEqual(posts, ['/api/v1/items/D-1/read']);
});

test('a closed item already read after its last message is not marked again', async () => {
  const posts = await renderThread({ id: 'D-2', kind: 'relay', state: 'done-unread', owner: 'ada', question: 'Q?', createdAt: T(0),
    readAt: T(5), messages: [{ author: 'ada', time: T(0), text: 'Q?' }] });
  assert.deepEqual(posts, []);
});
