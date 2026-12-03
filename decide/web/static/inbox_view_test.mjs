import test from 'node:test';
import assert from 'node:assert/strict';
import * as api from './api.js';
import * as inboxModel from './inbox_model.js';

class FakeEl {
  constructor(tag) {
    this.tagName = tag.toUpperCase();
    this.children = [];
    this.attrs = {};
    this.dataset = {};
    this.className = '';
    this.textContent = '';
    this.value = '';
  }
  setAttribute(k, v) {
    this.attrs[k] = String(v);
    if (k === 'class') this.className = String(v);
    if (k === 'hidden') this.hidden = true;
    if (k.startsWith('data-')) {
      const key = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
      this.dataset[key] = String(v);
    }
  }
  addEventListener(type, fn) { (this.listeners ??= {})[type] = fn; }
  contains(node) {
    if (node === this) return true;
    return this.children.some((c) => c.contains?.(node));
  }
  append(...nodes) {
    for (const n of nodes) {
      if (n === '' || n == null) continue;
      this.children.push(typeof n === 'string' ? { textContent: n, children: [], className: '', tagName: '#TEXT' } : n);
    }
  }
  replaceChildren(...nodes) {
    this.children = [];
    this.append(...nodes);
  }
  walk(fn) {
    fn(this);
    for (const c of this.children) if (c.walk) c.walk(fn);
  }
  querySelectorAll(sel) {
    const out = [];
    this.walk((n) => {
      if (sel === 'button' && n.tagName === 'BUTTON') out.push(n);
      if (sel === '.group-head' && n.className?.split(/\s+/).includes('group-head')) out.push(n);
    });
    return out;
  }
  querySelector() { return null; }
  get lastElementChild() { return [...this.children].reverse().find((c) => c.tagName && c.tagName !== '#TEXT') ?? null; }
  get style() { return (this._style ??= {}); }
  get offsetHeight() { return globalThis.__fakeHeight?.(this) ?? 0; }
  getBoundingClientRect() { return globalThis.__fakeRect?.(this) ?? { top: 0, bottom: 0 }; }
  scrollIntoView(opts) { (globalThis.__scrolls ??= []).push({ el: this, opts, margin: this.style.scrollMarginBottom }); }
  allText() {
    const parts = [];
    this.walk((n) => { if (n.textContent) parts.push(n.textContent); });
    return parts.join(' ');
  }
}

test('web inbox renders no archive-all control and removes bulk archive helpers', async () => {
  assert.equal('archiveAllNotes' in api, false);
  assert.equal('noteSeen' in inboxModel, false);

  const prevDoc = globalThis.document;
  globalThis.document = {
    createElement: (tag) => new FakeEl(tag),
    createElementNS: (ns, tag) => new FakeEl(tag),
    activeElement: null,
  };
  try {
    const { createInboxView } = await import('./inbox_view.js');
    const root = new FakeEl('div');
    const view = createInboxView({ root, toast: () => {} });
    const now = new Date().toISOString();
    view.render({
      items: [
        { id: 'N-001', class: 'note', question: 'Note one', owner: 'ada', state: 'open', createdAt: now },
        { id: 'N-002', class: 'note', question: 'Note two', owner: 'ada', state: 'open', createdAt: now },
        { id: 'D-001', class: 'decision', question: 'Pick one?', owner: 'ada', state: 'open', createdAt: now },
      ],
      drafts: [],
    }, { name: 'inbox', arg: '' });

    const heads = root.querySelectorAll('.group-head');
    assert.equal(heads.length, 2);
    for (const head of heads) {
      assert.equal(head.querySelectorAll('button').length, 0, 'group header must not contain buttons');
    }
    const buttons = root.querySelectorAll('button');
    assert.equal(buttons.some((b) => /archive all/i.test(b.allText())), false);
    assert.equal(/archive all notes/i.test(root.allText()), false);
  } finally {
    globalThis.document = prevDoc;
  }
});

test('each row shows one more-actions button that opens a menu of its actions', async () => {
  const prevDoc = globalThis.document;
  globalThis.document = { createElement: (tag) => new FakeEl(tag), createElementNS: (ns, tag) => new FakeEl(tag), activeElement: null };
  try {
    const { createInboxView } = await import('./inbox_view.js');
    const root = new FakeEl('div');
    const view = createInboxView({ root, toast: () => {} });
    const now = new Date().toISOString();
    view.render({
      items: [{ id: 'D-001', class: 'decision', question: 'Pick one?', owner: 'ada', state: 'open', createdAt: now }],
      drafts: [],
    }, { name: 'inbox', arg: '' });

    const rowNodes = [];
    root.walk((n) => { if (n.className === 'row-actions') rowNodes.push(n); });
    assert.equal(rowNodes.length, 1);
    const [more, menu] = rowNodes[0].children;
    assert.equal(more.tagName, 'BUTTON');
    assert.equal(more.attrs['aria-label'], 'More actions D-001');
    assert.equal(more.attrs.popovertarget, menu.attrs.id);
    assert.equal(menu.attrs.popover, 'auto');
    assert.deepEqual(menu.querySelectorAll('button').map((b) => b.attrs['aria-label']),
      ['Archive D-001', 'Snooze D-001', 'Thumbs up D-001', 'Flag D-001']);
  } finally {
    globalThis.document = prevDoc;
  }
});

test('class chips and row badges read as words, with the full class name for screen readers', async () => {
  const prevDoc = globalThis.document;
  globalThis.document = { createElement: (tag) => new FakeEl(tag), createElementNS: (ns, tag) => new FakeEl(tag), activeElement: null };
  try {
    const { createInboxView } = await import('./inbox_view.js');
    const root = new FakeEl('div');
    const view = createInboxView({ root, toast: () => {} });
    const now = new Date().toISOString();
    view.render({ items: [{ id: 'A-001', class: 'approval', question: 'Ship?', owner: 'ada', state: 'open', createdAt: now }], drafts: [] },
      { name: 'inbox', arg: '' });
    const chips = root.querySelectorAll('button').filter((b) => b.className === 'chip');
    assert.deepEqual(chips.map((b) => b.textContent), ['All', 'Approval', 'Decision', 'Fact', 'Task', 'Request', 'Inbound', 'Note']);
    assert.equal(chips[1].attrs['aria-label'], 'Class approval');
    assert.equal(chips[1].attrs.title, 'approval');
    const badges = [];
    root.walk((n) => { if (n.className?.split?.(/\s+/).includes('cls')) badges.push(n); });
    assert.equal(badges[0].textContent, 'Approval');
    assert.ok(badges[0].className.includes('cls-A'), 'the color class keeps the letter');
  } finally {
    globalThis.document = prevDoc;
  }
});

test('a picked channel with nothing in the folder says so by name', async () => {
  const prevDoc = globalThis.document;
  globalThis.document = {
    createElement: (tag) => new FakeEl(tag), createElementNS: (ns, tag) => new FakeEl(tag),
    createTextNode: (t) => ({ textContent: String(t), children: [], className: '', tagName: '#TEXT' }),
    activeElement: null,
  };
  try {
    const { createInboxView } = await import('./inbox_view.js');
    const root = new FakeEl('div');
    const view = createInboxView({ root, toast: () => {} });
    const now = new Date().toISOString();
    const state = { items: [{ id: 'D-001', question: 'Old', owner: 'bob', state: 'done', createdAt: now }], drafts: [] };
    view.render(state, { name: 'inbox', arg: '' });
    view.setAgent('bob');
    assert.match(root.allText(), /Nothing from bob in Inbox\./);
    view.render(state, { name: 'folder', arg: 'done' });
    assert.doesNotMatch(root.allText(), /Nothing from bob/);
  } finally {
    globalThis.document = prevDoc;
  }
});

test('answered-and-reported threads sit in an FYI group, open unless I closed it', async () => {
  const prevDoc = globalThis.document;
  globalThis.document = {
    createElement: (tag) => new FakeEl(tag), createElementNS: (ns, tag) => new FakeEl(tag),
    createTextNode: (t) => ({ textContent: String(t), children: [], className: '', tagName: '#TEXT' }),
    activeElement: null,
  };
  try {
    const { createInboxView } = await import('./inbox_view.js');
    const root = new FakeEl('div');
    const view = createInboxView({ root, toast: () => {} });
    const t = (s) => new Date(Date.now() - s * 1000).toISOString();
    view.render({ items: [
      { id: 'D-001', class: 'decision', question: 'Done it?', owner: 'ada', state: 'open', createdAt: t(60), answer: { key: 'a' },
        messages: [{ author: 'ada', time: t(60), text: 'q', options: [{ key: 'a', label: 'A' }] },
          { author: 'human', time: t(50), text: 'a: A', optionKey: 'a' }, { author: 'ada', time: t(40), text: 'PR opened' }] },
      { id: 'D-002', class: 'decision', question: 'Pick?', owner: 'ada', state: 'open', createdAt: t(30) },
    ], drafts: [] }, { name: 'inbox', arg: '' });
    const groups = [];
    root.walk((n) => { if (n.tagName === 'DETAILS') groups.push(n); });
    assert.equal(groups.length, 1);
    assert.equal(groups[0].attrs.open, '', 'open by default');
    assert.match(groups[0].allText(), /FYI · 1/);
    assert.match(groups[0].allText(), /D-001/);
    assert.doesNotMatch(groups[0].allText(), /D-002/);

    globalThis.localStorage = { getItem: (k) => (k === 'fyiOpen' ? '0' : null), setItem() {} };
    view.render({ items: [
      { id: 'D-001', class: 'decision', question: 'Done it?', owner: 'ada', state: 'open', createdAt: t(60), answer: { key: 'a' },
        messages: [{ author: 'ada', time: t(60), text: 'q', options: [{ key: 'a', label: 'A' }] },
          { author: 'human', time: t(50), text: 'a: A', optionKey: 'a' }, { author: 'ada', time: t(40), text: 'PR opened' }] },
    ], drafts: [] }, { name: 'inbox', arg: '' });
    const closed = [];
    root.walk((n) => { if (n.tagName === 'DETAILS') closed.push(n); });
    assert.equal(closed[0].attrs.open, undefined, 'a closed choice is remembered');
  } finally {
    globalThis.document = prevDoc;
    delete globalThis.localStorage;
  }
});

test('group heads carry their count in its own label', async () => {
  const prevDoc = globalThis.document;
  globalThis.document = { createElement: (tag) => new FakeEl(tag), createElementNS: (ns, tag) => new FakeEl(tag), activeElement: null };
  try {
    const { createInboxView } = await import('./inbox_view.js');
    const root = new FakeEl('div');
    const view = createInboxView({ root, toast: () => {} });
    const now = new Date().toISOString();
    view.render({
      items: [
        { id: 'N-001', class: 'note', question: 'Note one', owner: 'ada', state: 'open', createdAt: now },
        { id: 'N-002', class: 'note', question: 'Note two', owner: 'ada', state: 'open', createdAt: now },
      ],
      drafts: [],
    }, { name: 'inbox', arg: '' });
    const [title] = root.querySelectorAll('.group-head')[0].children;
    const count = title.children.find((c) => c.className === 'count');
    assert.ok(count, 'the count is its own element');
    assert.equal(count.textContent, '2');
    assert.equal(title.allText().includes('('), false, 'parentheses come from CSS, not the text');
  } finally {
    globalThis.document = prevDoc;
  }
});

test('a row keeps its class badge in a slot of its own', async () => {
  const prevDoc = globalThis.document;
  globalThis.document = { createElement: (tag) => new FakeEl(tag), createElementNS: (ns, tag) => new FakeEl(tag), activeElement: null };
  try {
    const { createInboxView } = await import('./inbox_view.js');
    const root = new FakeEl('div');
    createInboxView({ root, toast: () => {} }).render({
      items: [{ id: 'F-001', class: 'fact', question: 'Q?', owner: 'ada', state: 'open', createdAt: new Date().toISOString() }], drafts: [],
    }, { name: 'inbox', arg: '' });
    const slots = [];
    root.walk((n) => { if (n.className === 'cls-slot') slots.push(n); });
    assert.equal(slots.length, 1);
    assert.match(slots[0].children[0].className, /^cls cls-/);
  } finally {
    globalThis.document = prevDoc;
  }
});

test('a row whose answer the agent never picked up says so in a quiet pill', async () => {
  const prevDoc = globalThis.document;
  globalThis.document = {
    createElement: (tag) => new FakeEl(tag),
    createElementNS: (ns, tag) => new FakeEl(tag),
    createTextNode: (t) => ({ textContent: String(t), children: [], className: '', tagName: '#TEXT' }),
    activeElement: null,
  };
  try {
    const { createInboxView } = await import('./inbox_view.js');
    const root = new FakeEl('div');
    const view = createInboxView({ root, toast: () => {} });
    const ago = (m) => new Date(Date.now() - m * 60e3).toISOString();
    const ask = { author: 'ruff', time: ago(40), text: 'Which?', options: [{ key: 'a', label: 'A' }] };
    view.render({ items: [
      { id: 'D-001', class: 'decision', question: 'Stuck?', owner: 'ruff', state: 'answered', createdAt: ago(40),
        messages: [ask, { author: 'human', time: ago(14), text: 'a: A', optionKey: 'a' }] },
      { id: 'D-002', class: 'decision', question: 'Fresh?', owner: 'ruff', state: 'answered', createdAt: ago(40),
        messages: [ask, { author: 'human', time: ago(2), text: 'a: A', optionKey: 'a' }] },
    ], drafts: [] }, { name: 'folder', arg: 'answered' });
    const pills = {};
    root.walk((n) => {
      if (n.className === 'row-wrap') pills[n.dataset.id] = [];
    });
    for (const id of Object.keys(pills)) {
      root.walk((n) => {
        if (n.className === 'row-wrap' && n.dataset.id === id) n.walk((c) => { if (c.className?.startsWith?.('pill')) pills[id].push([c.className, c.textContent]); });
      });
    }
    assert.deepEqual(pills['D-001'], [['pill no-reply', 'no reply from ruff for 14m']]);
    assert.deepEqual(pills['D-002'], []);
  } finally {
    globalThis.document = prevDoc;
  }
});

test('each channel feed post has the same more-actions menu as its row', async () => {
  const prevDoc = globalThis.document;
  globalThis.document = {
    createElement: (tag) => new FakeEl(tag), createElementNS: (ns, tag) => new FakeEl(tag),
    createTextNode: (t) => ({ textContent: String(t), children: [], className: '', tagName: '#TEXT' }),
    activeElement: null,
  };
  try {
    const { createInboxView } = await import('./inbox_view.js');
    const root = new FakeEl('div');
    const view = createInboxView({ root, toast: () => {} });
    const now = new Date().toISOString();
    const state = { items: [{ id: 'N-001', class: 'note', question: 'Built', owner: 'bob', state: 'open', createdAt: now }], drafts: [] };
    view.render(state, { name: 'inbox', arg: '' });
    view.setAgent('bob');
    const menus = [];
    root.walk((n) => { if (n.className === 'post-menu') menus.push(n); });
    assert.equal(menus.length, 1);
    const bubbles = [];
    root.walk((n) => { if (n.className === 'post-bubble') bubbles.push(n); });
    assert.equal(bubbles[0].children[0], menus[0], 'the ⋮ sits first inside the bubble');
    const [more, menu] = menus[0].children;
    assert.equal(more.attrs['aria-label'], 'More actions N-001');
    assert.deepEqual(menu.querySelectorAll('button').map((b) => b.attrs['aria-label']),
      ['Archive N-001', 'Snooze N-001', 'Thumbs up N-001', 'Flag N-001']);
  } finally {
    globalThis.document = prevDoc;
  }
});

test('a flagged or thumbs-upped row shows it: a check in the menu and a flag by the id', async () => {
  const prevDoc = globalThis.document;
  globalThis.document = { createElement: (tag) => new FakeEl(tag), createElementNS: (ns, tag) => new FakeEl(tag), activeElement: null };
  try {
    const { createInboxView } = await import('./inbox_view.js');
    const root = new FakeEl('div');
    const view = createInboxView({ root, toast: () => {} });
    const now = new Date().toISOString();
    view.render({
      items: [
        { id: 'D-001', class: 'decision', question: 'Plain?', owner: 'ada', state: 'open', createdAt: now },
        { id: 'D-002', class: 'decision', question: 'Marked?', owner: 'ada', state: 'open', createdAt: now, flaggedAt: now, goodAt: now },
      ],
      drafts: [],
    }, { name: 'inbox', arg: '' });

    const rows = new Map();
    root.walk((n) => { if (n.className === 'row-wrap') rows.set(n.dataset.id, n); });
    const text = (n) => n.children.length ? n.children.map(text).join('') : n.textContent;
    const menuOf = (id) => {
      let m; rows.get(id).walk((n) => { if (n.className === 'row-menu') m = n; });
      return m.querySelectorAll('button').map((b) => [b.attrs['aria-label'], text(b).trim()]);
    };
    const flagMarks = (id) => { let k = 0; rows.get(id).walk((n) => { if (n.className === 'flag-mark') k++; }); return k; };

    assert.deepEqual(menuOf('D-001').slice(2), [['Thumbs up D-001', 'Good'], ['Flag D-001', 'Flag']]);
    assert.deepEqual(menuOf('D-002').slice(2), [['Thumbs up D-002 (given)', '✓Good'], ['Flag D-002 (flagged)', '✓ Flag']]);
    assert.equal(flagMarks('D-001'), 0);
    assert.equal(flagMarks('D-002'), 1);
  } finally {
    globalThis.document = prevDoc;
  }
});

test('an open channel that is a compose recipient gets a message box at the bottom of its feed', async () => {
  const prevDoc = globalThis.document;
  const savedFetch = globalThis.fetch;
  const sent = [];
  let sendReply = { ok: true, status: 200, body: { ok: true } };
  globalThis.fetch = async (url, init) => {
    if (url.endsWith('/contacts')) return { ok: true, status: 200, json: async () => ({ contacts: [], targets: [{ name: 'PR Reviewer', pane: 'ccd:PR Reviewer' }] }) };
    if (url.endsWith('/send')) { sent.push(JSON.parse(init.body)); return { ok: sendReply.ok, status: sendReply.status, json: async () => sendReply.body }; }
    return { ok: true, status: 200, json: async () => ({}) };
  };
  globalThis.document = { createElement: (tag) => new FakeEl(tag), createElementNS: (ns, tag) => new FakeEl(tag),
    createTextNode: (x) => ({ textContent: String(x), children: [], className: '', tagName: '#TEXT' }), activeElement: null };
  const flush = () => new Promise((r) => setTimeout(r, 0));
  const find = (root, pred) => { const out = []; root.walk((n) => { if (pred(n)) out.push(n); }); return out; };
  try {
    const { createInboxView } = await import('./inbox_view.js');
    const root = new FakeEl('div');
    const toasts = [];
    const view = createInboxView({ root, toast: (m) => toasts.push(m) });
    const now = new Date().toISOString();
    const state = { items: [{ id: 'D-1', question: 'q', owner: 'PR Reviewer', state: 'open', createdAt: now }], drafts: [], targets: [] };
    view.setAgent('PR Reviewer');
    view.render(state, { name: 'inbox', arg: '' });
    await flush(); await flush();
    const [ta] = find(root, (n) => n.tagName === 'TEXTAREA');
    assert.ok(ta, 'the box shows although the snapshot had no targets');
    assert.equal(ta.attrs.placeholder, 'Message PR Reviewer…');
    assert.ok(view.isComposerTarget(ta));
    const [field] = find(root, (n) => n.className === 'reply-field');
    const [send] = find(field, (n) => n.tagName === 'BUTTON');
    assert.ok(field.contains(ta), 'the send icon sits inside the box');
    assert.equal(send.attrs['aria-label'], 'Send');
    assert.equal(send.disabled, true, 'an empty box cannot send');
    ta.value = 'x';
    ta.listeners.input();
    assert.equal(send.disabled, false);
    ta.value = 'one\ntwo\nthree';
    ta.scrollHeight = 96;
    ta.listeners.input();
    assert.equal(ta.style.height, '96px', 'the box grows with its lines');
    ta.scrollHeight = 0;

    ta.value = 'please rerun';
    await view.sendComposer();
    assert.deepEqual(sent, [{ to: 'PR Reviewer', bus: false, text: 'please rerun' }]);
    assert.equal(ta.value, '', 'the box clears after a send');
    assert.equal(ta.style.height, '', 'and drops back to one line');

    sendReply = { ok: false, status: 500, body: { error: 'relay session is not running' } };
    ta.value = 'again';
    await view.sendComposer();
    assert.equal(ta.value, 'again', 'a failed send keeps the text');
    assert.match(root.allText(), /relay session is not running/);

    view.setAgent('ada');
    view.render({ ...state, items: [{ id: 'D-2', question: 'q', owner: 'ada', state: 'open', createdAt: now }] }, { name: 'inbox', arg: '' });
    await flush(); await flush();
    assert.equal(find(root, (n) => n.tagName === 'TEXTAREA' && !n.hidden && !find(root, (p) => p.hidden && p.contains(n)).length).length, 0, 'no box for a channel that is not a recipient');
    assert.match(root.allText(), /can't message ada from here/i);

    view.setAgent('');
    view.render(state, { name: 'inbox', arg: '' });
    assert.equal(find(root, (n) => n.className === 'reply feed-compose' && !n.hidden).length, 0, 'no box outside a channel');
  } finally {
    globalThis.document = prevDoc;
    globalThis.fetch = savedFetch;
  }
});

test('the newest feed post scrolls clear of the message box, on open and as posts arrive', async () => {
  const saved = { doc: globalThis.document, fetch: globalThis.fetch, gcs: globalThis.getComputedStyle, ih: globalThis.innerHeight };
  globalThis.fetch = async (url) => (url.endsWith('/contacts')
    ? { ok: true, status: 200, json: async () => ({ contacts: [], targets: [{ name: 'bob', pane: 'pull' }] }) }
    : { ok: true, status: 200, json: async () => ({}) });
  globalThis.document = { createElement: (tag) => new FakeEl(tag), createElementNS: (ns, tag) => new FakeEl(tag),
    createTextNode: (x) => ({ textContent: String(x), children: [], className: '', tagName: '#TEXT' }), activeElement: null };
  globalThis.getComputedStyle = () => ({ bottom: '0px' });
  globalThis.innerHeight = 800;
  const isBox = (n) => (n.className ?? '').split(' ').includes('feed-compose');
  globalThis.__fakeHeight = (n) => (isBox(n) ? 70 : 0);
  let lastBottom = 700;
  globalThis.__fakeRect = (n) => (isBox(n) ? { top: 730, bottom: 800 } : { top: lastBottom - 50, bottom: lastBottom });
  globalThis.__scrolls = [];
  const flush = () => new Promise((r) => setTimeout(r, 0));
  const t0 = Date.now() - 3600e3;
  const post = (id) => ({ id, question: id, owner: 'bob', state: 'open', class: 'note', createdAt: new Date(t0 + Number(id.slice(2)) * 60e3).toISOString() });
  const scrolled = () => globalThis.__scrolls.splice(0).map((x) => [x.el.attrs['data-id'], x.margin]);
  try {
    const { createInboxView } = await import('./inbox_view.js');
    const view = createInboxView({ root: new FakeEl('div'), toast: () => {} });
    const state = { items: [post('N-1'), post('N-2')], drafts: [], targets: [] };
    view.setAgent('bob');
    view.render(state, { name: 'inbox', arg: '' });
    assert.deepEqual(scrolled(), [['N-2', '0px']], 'opening the channel shows its newest post');
    await flush(); await flush();
    assert.deepEqual(scrolled(), [['N-2', '70px']], 'when the box appears, the newest post moves above it');

    view.render({ ...state, items: [...state.items, post('N-3')] }, { name: 'inbox', arg: '' });
    assert.deepEqual(scrolled(), [['N-3', '70px']], 'a new post while I read the end follows it');

    lastBottom = 2000;
    view.render({ ...state, items: [...state.items, post('N-3'), post('N-4')] }, { name: 'inbox', arg: '' });
    assert.deepEqual(scrolled(), [], 'a new post while I read further up keeps my place');
  } finally {
    globalThis.document = saved.doc; globalThis.fetch = saved.fetch; globalThis.getComputedStyle = saved.gcs; globalThis.innerHeight = saved.ih;
    delete globalThis.__fakeHeight; delete globalThis.__fakeRect; delete globalThis.__scrolls;
  }
});

test('a channel feed post of an archived thread says it is in Done', async () => {
  const prevDoc = globalThis.document;
  globalThis.document = {
    createElement: (tag) => new FakeEl(tag), createElementNS: (ns, tag) => new FakeEl(tag),
    createTextNode: (t) => ({ textContent: String(t), children: [], className: '', tagName: '#TEXT' }),
    activeElement: null,
  };
  try {
    const { createInboxView } = await import('./inbox_view.js');
    const root = new FakeEl('div');
    const view = createInboxView({ root, toast: () => {} });
    const t = new Date(Date.now() - 3600e3).toISOString();
    const item = (id, extra) => ({ id, class: 'note', question: 'Built', owner: 'bob', state: 'open', createdAt: t,
      messages: [{ author: 'bob', text: 'Built', time: t }], ...extra });
    const state = { items: [item('N-1', { archivedAt: new Date().toISOString() }), item('N-2', { state: 'done' })], drafts: [], quietArchiveMinutes: 10 };
    view.render(state, { name: 'folder', arg: 'done' });
    view.setAgent('bob');
    const marks = {};
    root.walk((n) => { if (n.className === 'post') marks[n.attrs['data-id']] = /Archived · in Done/.test(n.allText()); });
    assert.deepEqual(marks, { 'N-1': true, 'N-2': false });
  } finally {
    globalThis.document = prevDoc;
  }
});
