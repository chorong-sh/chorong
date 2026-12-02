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

async function renderThread(item) {
  const saved = { document: globalThis.document, window: globalThis.window, raf: globalThis.requestAnimationFrame, location: globalThis.location };
  globalThis.document = {
    createElement: (tag) => new FakeEl(tag),
    createTextNode: (t) => ({ textContent: String(t), children: [], className: '', tagName: '#TEXT' }),
    addEventListener: () => {},
    activeElement: null,
    visibilityState: 'visible',
  };
  globalThis.window = { addEventListener: () => {}, innerHeight: 800 };
  globalThis.requestAnimationFrame = () => {};
  globalThis.location = { origin: 'http://localhost', hash: '#/item/' + item.id };
  try {
    const { createThreadView } = await import('./thread_view.js');
    const root = new FakeEl('div');
    createThreadView({ root, toast: () => {}, hint: () => '' })
      .render({ items: [item], drafts: [], display: {}, busHealth: null }, { name: 'item', arg: item.id });
    return root;
  } finally {
    globalThis.document = saved.document;
    globalThis.window = saved.window;
    globalThis.requestAnimationFrame = saved.raf;
    globalThis.location = saved.location;
  }
}

const find = (root, pred) => { const out = []; root.walk((n) => { if (n.attrs && pred(n)) out.push(n); }); return out; };
const label = (n) => n.attrs['aria-label'];

test('agent message actions sit behind a ⋮ menu, not in the message head', async () => {
  const now = new Date().toISOString();
  const root = await renderThread({ id: 'D-1', kind: 'relay', state: 'open', owner: 'ada', question: 'Check?', createdAt: now,
    messages: [{ author: 'ada', time: now, text: 'Check?' }, { author: 'human', time: now, text: 'ok' }] });

  const [more] = find(root, (n) => label(n) === 'More actions for message 1');
  assert.ok(more, 'expected a ⋮ button for the agent message');
  assert.equal(more.tagName, 'BUTTON');
  assert.equal(more.attrs['aria-haspopup'], 'menu');

  const [menu] = find(root, (n) => n.attrs.id === more.attrs.popovertarget);
  assert.ok(menu, 'the ⋮ button must target its menu');
  assert.equal(menu.attrs.popover, 'auto');
  assert.equal(menu.attrs.role, 'menu');
  assert.deepEqual(menu.children.map(label), ['Thumbs up message 1', 'Flag message 1']);
  assert.ok(menu.children.every((b) => b.attrs.role === 'menuitem'));

  assert.equal(find(root, (n) => /^(Thumbs up|Flag) message/.test(label(n) ?? '') && n.attrs.role !== 'menuitem').length, 0,
    'no message action may show outside the menu');
  assert.equal(find(root, (n) => label(n) === 'More actions for message 2').length, 0, 'my own messages get no menu');
});

test('a message with a rich body shows it, and a bad body falls back to the text', async () => {
  const now = new Date().toISOString();
  const good = { components: [{ id: 'root', component: 'Text', text: 'Rich hello', variant: 'caption' }] };
  const bad = { components: [{ id: 'root', component: 'Button', child: 'x' }] };
  const root = await renderThread({ id: 'D-1', kind: 'relay', state: 'open', owner: 'ada', question: 'Plain hello', createdAt: now,
    messages: [{ author: 'ada', time: now, text: 'Plain hello', ui: good }, { author: 'ada', time: now, text: 'Plain fallback', ui: bad }] });
  const [first, second] = find(root, (n) => (n.attrs.class ?? '').split(' ').includes('msg'));
  const cls = (n, c) => find(n, (x) => (x.attrs.class ?? '').split(' ').includes(c));
  assert.equal(cls(first, 'ui-body').length, 1);
  assert.match(first.allText(), /Rich hello/);
  assert.doesNotMatch(first.allText(), /Plain hello/, 'the rich body replaces the text');
  assert.equal(cls(second, 'ui-body').length, 0);
  assert.match(second.allText(), /Plain fallback/);
});

test('the thread follows new messages like a chat, and shows a pill when I have scrolled up', async () => {
  const saved = { document: globalThis.document, window: globalThis.window, raf: globalThis.requestAnimationFrame, location: globalThis.location, gcs: globalThis.getComputedStyle };
  globalThis.document = {
    createElement: (tag) => new FakeEl(tag),
    createTextNode: (t) => ({ textContent: String(t), children: [], className: '', tagName: '#TEXT' }),
    addEventListener: () => {}, activeElement: null, visibilityState: 'visible',
  };
  globalThis.window = { addEventListener: () => {}, innerHeight: 800 };
  globalThis.requestAnimationFrame = (fn) => fn();
  globalThis.location = { origin: 'http://localhost', hash: '#/item/D-1' };
  globalThis.getComputedStyle = () => ({ overflowY: 'auto' });
  try {
    const { createThreadView } = await import('./thread_view.js');
    const root = new FakeEl('main');
    Object.assign(root, { scrollTop: 0, scrollHeight: 2000, clientHeight: 500 });
    const view = createThreadView({ root, toast: () => {}, hint: () => '' });
    const now = Date.now();
    const msg = (i) => ({ author: 'ada', time: new Date(now - (10 - i) * 60e3).toISOString(), text: 'm' + i });
    const item = (n) => ({ id: 'D-1', kind: 'relay', state: 'open', owner: 'ada', question: 'q', createdAt: new Date(now - 3600e3).toISOString(),
      readAt: new Date(now).toISOString(), messages: Array.from({ length: n }, (_, i) => msg(i)) });
    const show = (n) => view.render({ items: [item(n)], drafts: [], display: {}, busHealth: null }, { name: 'item', arg: 'D-1' });
    const pill = () => find(root, (n) => (n.attrs.class ?? '').split(' ').includes('new-pill'))[0];

    show(2);
    assert.equal(root.scrollTop, 2000, 'a read thread opens at the bottom');

    root.scrollTop = 100;
    show(3);
    assert.equal(root.scrollTop, 100, 'reading further up is not yanked down');
    assert.equal(pill().hidden, false);

    root.scrollTop = 1450;
    show(4);
    assert.equal(root.scrollTop, 2000, 'following the end sticks to the bottom');
    assert.equal(pill().hidden, true);
  } finally {
    Object.assign(globalThis, { document: saved.document, window: saved.window, requestAnimationFrame: saved.raf, location: saved.location, getComputedStyle: saved.gcs });
  }
});

test('archiving or answering the open thread asks to advance; a failed one does not', async () => {
  const saved = { document: globalThis.document, window: globalThis.window, raf: globalThis.requestAnimationFrame, location: globalThis.location, fetch: globalThis.fetch };
  globalThis.document = {
    createElement: (tag) => new FakeEl(tag),
    createTextNode: (t) => ({ textContent: String(t), children: [], className: '', tagName: '#TEXT' }),
    addEventListener: () => {}, activeElement: null, visibilityState: 'visible',
  };
  globalThis.window = { addEventListener: () => {}, innerHeight: 800 };
  globalThis.requestAnimationFrame = () => {};
  globalThis.location = { origin: 'http://localhost', hash: '#/item/D-1' };
  let ok = true;
  globalThis.fetch = async () => ({ ok, status: ok ? 200 : 500, json: async () => ({}) });
  try {
    const { createThreadView } = await import('./thread_view.js');
    const advanced = [];
    const view = createThreadView({ root: new FakeEl('main'), toast: () => {}, hint: () => '', advance: (id) => advanced.push(id) });
    const now = new Date().toISOString();
    view.render({ items: [{ id: 'D-1', kind: 'relay', state: 'open', owner: 'ada', question: 'q', createdAt: now, options: [{ key: 'y', label: 'Yes' }] }],
      drafts: [], display: {}, busHealth: null }, { name: 'item', arg: 'D-1' });
    await view.archive();
    assert.deepEqual(advanced, ['D-1']);
    ok = false;
    await view.archive();
    assert.deepEqual(advanced, ['D-1'], 'a failed archive stays on the thread');
  } finally {
    Object.assign(globalThis, { document: saved.document, window: saved.window, requestAnimationFrame: saved.raf, location: saved.location, fetch: saved.fetch });
  }
});

test('the empty reading pane says what to do, with the palette key as a hint', async () => {
  const prev = globalThis.document;
  globalThis.document = { createElement: (tag) => new FakeEl(tag), createTextNode: (t) => ({ textContent: String(t), children: [], className: '', tagName: '#TEXT' }) };
  try {
    const { emptyPane } = await import('./thread_view.js');
    const pane = emptyPane();
    assert.match(pane.allText(), /Pick a thread/);
    assert.equal(find(pane, (n) => (n.attrs.class ?? '').split(' ').includes('key-hint-text')).length, 1, 'the palette line hides with the shortcut hints');
  } finally { globalThis.document = prev; }
});
