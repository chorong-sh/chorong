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
    if (k.startsWith('data-')) {
      const key = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
      this.dataset[key] = String(v);
    }
  }
  addEventListener() {}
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

test('nextAfter follows the list as shown, also after the row left it', async () => {
  const prevDoc = globalThis.document;
  globalThis.document = { createElement: (tag) => new FakeEl(tag), createElementNS: (_, tag) => new FakeEl(tag), activeElement: null };
  try {
    const { createInboxView } = await import('./inbox_view.js');
    const view = createInboxView({ root: new FakeEl('div'), toast: () => {} });
    const now = new Date().toISOString();
    const q = (id) => ({ id, class: 'decision', kind: 'relay', question: id, owner: 'ada', state: 'open', createdAt: now, options: [{ key: 'y', label: 'Yes' }] });
    const items = [q('D-1'), q('D-2'), q('D-3')];
    view.render({ items, drafts: [] }, { name: 'inbox', arg: '' });
    const shown = view.shownIds();
    assert.equal(shown.length, 3);
    assert.equal(view.nextAfter(shown[0]), shown[1]);
    assert.equal(view.nextAfter(shown[2]), shown[1], 'the last row steps back');
    view.render({ items: items.filter((it) => it.id !== shown[1]), drafts: [] }, { name: 'inbox', arg: '' });
    assert.equal(view.nextAfter(shown[1]), shown[2], 'an archived row still knows what came after it');
    assert.equal(view.nextAfter('X-9'), undefined, 'a thread opened from elsewhere does not move');
  } finally {
    globalThis.document = prevDoc;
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
