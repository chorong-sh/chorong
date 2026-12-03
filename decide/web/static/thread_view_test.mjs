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
    this.scrollTop = 0;
    this.scrollHeight = 40;
    this.scrolledIntoView = 0;
    const self = this;
    this.classList = {
      toggle(c, on) {
        const set = new Set(self.className.split(/\s+/).filter(Boolean));
        if (on === undefined ? !set.has(c) : on) set.add(c); else set.delete(c);
        self.className = [...set].join(' ');
      },
      contains(c) {
        return self.className.split(/\s+/).filter(Boolean).includes(c);
      },
    };
  }
  setAttribute(k, v) {
    this.attrs[k] = String(v);
    if (k === 'class') this.className = String(v);
  }
  addEventListener(type, fn) { (this.listeners ??= {})[type] = fn; }
  focus() {}
  showModal() {}
  close() {}
  remove() {}
  scrollIntoView() { this.scrolledIntoView++; }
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
      if (sel === 'li.msg' && n.tagName === 'LI' && n.className.split(/\s+/).includes('msg')) out.push(n);
    });
    return out;
  }
  allText() {
    const parts = [];
    this.walk((n) => { if (n.textContent) parts.push(n.textContent); });
    return parts.join(' ');
  }
}

async function mountThread(item, extra = {}) {
  const saved = { document: globalThis.document, window: globalThis.window, raf: globalThis.requestAnimationFrame, location: globalThis.location };
  const body = new FakeEl('body');
  globalThis.document = {
    body,
    createElement: (tag) => new FakeEl(tag),
    createElementNS: (ns, tag) => new FakeEl(tag),
    createTextNode: (t) => ({ textContent: String(t), children: [], className: '', tagName: '#TEXT' }),
    addEventListener: () => {},
    activeElement: null,
    visibilityState: 'visible',
  };
  globalThis.window = { addEventListener: () => {}, innerHeight: 800 };
  globalThis.requestAnimationFrame = () => {};
  globalThis.location = { origin: 'http://localhost', hash: '#/item/' + item.id };
  const cleanup = () => {
    globalThis.document = saved.document;
    globalThis.window = saved.window;
    globalThis.requestAnimationFrame = saved.raf;
    globalThis.location = saved.location;
  };
  try {
    const { createThreadView } = await import('./thread_view.js');
    const root = new FakeEl('div');
    root.scrollHeight = 500;
    const view = createThreadView({ root, toast: () => {}, hint: () => '' });
    view.render({ items: [item], drafts: [], display: {}, busHealth: null, ...extra }, { name: 'item', arg: item.id });
    return { root, body, view, cleanup };
  } catch (e) {
    cleanup();
    throw e;
  }
}

async function renderThread(item) {
  const { root, cleanup } = await mountThread(item);
  cleanup();
  return root;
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

test('the thread follows new messages like a chat, and shows a pill when I have scrolled up', async () => {
  const saved = { document: globalThis.document, window: globalThis.window, raf: globalThis.requestAnimationFrame, location: globalThis.location, gcs: globalThis.getComputedStyle };
  globalThis.document = {
    createElement: (tag) => new FakeEl(tag), createElementNS: (ns, tag) => new FakeEl(tag),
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

test('scrollTo bottom and top move message selection on multi-message threads', async () => {
  const now = new Date().toISOString();
  const { root, body, view, cleanup } = await mountThread({
    id: 'D-2', kind: 'relay', state: 'open', owner: 'ada', question: 'first agent msg', createdAt: now,
    messages: [
      { author: 'ada', time: now, text: 'first agent msg' },
      { author: 'human', time: now, text: 'human reply' },
      { author: 'ada', time: now, text: 'last agent msg' },
    ],
  });
  try {
    const msgs = root.querySelectorAll('li.msg');
    assert.equal(msgs.length, 3);

    view.scrollTo('bottom');
    assert.equal(root.scrollTop, root.scrollHeight);
    assert.deepEqual(msgs.map((m) => m.classList.contains('msg-active')), [false, false, true]);
    assert.ok(msgs[2].scrolledIntoView > 0, 'last message scrolled into view');
    body.replaceChildren();
    view.good();
    assert.ok(body.allText().includes('last agent msg'), 'good() after scrollTo bottom targets last message');

    view.scrollTo('top');
    assert.equal(root.scrollTop, 0);
    assert.deepEqual(msgs.map((m) => m.classList.contains('msg-active')), [true, false, false]);
    assert.ok(msgs[0].scrolledIntoView > 0, 'first message scrolled into view');
    body.replaceChildren();
    view.good();
    assert.ok(body.allText().includes('first agent msg'), 'good() after scrollTo top targets first message');
  } finally {
    cleanup();
  }
});

test('scrollTo on a single-message thread keeps existing scroll-only behavior', async () => {
  const now = new Date().toISOString();
  const { root, view, cleanup } = await mountThread({
    id: 'D-3', kind: 'relay', state: 'open', owner: 'ada', question: 'only msg', createdAt: now,
    messages: [{ author: 'ada', time: now, text: 'only msg' }],
  });
  try {
    const msgs = root.querySelectorAll('li.msg');
    assert.equal(msgs.length, 1);

    view.scrollTo('bottom');
    assert.equal(root.scrollTop, root.scrollHeight);
    assert.equal(msgs[0].classList.contains('msg-active'), false);

    view.scrollTo('top');
    assert.equal(root.scrollTop, 0);
    assert.equal(msgs[0].classList.contains('msg-active'), false);
  } finally {
    cleanup();
  }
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

test('an option answer shows once, as its key and label', async () => {
  const now = new Date().toISOString();
  const root = await renderThread({ id: 'D-1', kind: 'relay', state: 'answered', owner: 'ada', question: 'Which?', createdAt: now,
    messages: [{ author: 'ada', time: now, text: 'Which?' },
      { author: 'human', time: now, text: 'a: 전수조사', optionKey: 'a', optionLabel: '전수조사' }] });
  const [mine] = find(root, (n) => (n.attrs.class ?? '').split(' ').includes('mine'));
  const text = mine.allText();
  assert.doesNotMatch(text, /answered:/);
  assert.doesNotMatch(text, /a: 전수조사/);
  const [line] = find(mine, (n) => (n.attrs.class ?? '').split(' ').includes('answer-line'));
  assert.ok(line, 'expected one answer line');
  assert.match(line.allText(), /a\s+전수조사/);
});

test('thread actions sit in one grouped ⋮ menu in the header, with no Close row', async () => {
  const now = new Date().toISOString();
  const item = { id: 'D-1', kind: 'relay', state: 'open', owner: 'bea', manager: 'ada', question: 'Check?', createdAt: now,
    messages: [{ author: 'ada', time: now, text: 'Check?' }] };
  const root = await renderThread(item);
  const [head] = find(root, (n) => n.tagName === 'HEADER');
  const [more] = find(head, (n) => label(n) === 'More actions D-1');
  assert.ok(more, 'expected a ⋮ button in the header');
  assert.equal(more.attrs['aria-haspopup'], 'menu');
  const [menu] = find(head, (n) => n.attrs.id === more.attrs.popovertarget);
  assert.equal(menu.attrs.popover, 'auto');
  assert.deepEqual(menu.children.map((n) => (n.attrs.role === 'separator' ? '-' : label(n))), [
    'Hand off D-1', 'Return D-1 to ada', 'Thumbs up D-1', 'Flag D-1', '-',
    'Archive D-1 with a note', 'Snooze D-1', 'Forward D-1', '-',
    'Copy ID of D-1', 'Copy link to D-1', 'Copy thread D-1',
  ]);
  assert.equal(find(head, (n) => n.tagName === 'BUTTON' && n.attrs.role !== 'menuitem').length, 1, 'the ⋮ is the only header button');

  const closed = await renderThread({ ...item, state: 'done', manager: undefined });
  const [cmenu] = find(closed, (n) => n.attrs.role === 'menu' && /^thread-menu-/.test(n.attrs.id ?? ''));
  assert.deepEqual(cmenu.children.map((n) => (n.attrs.role === 'separator' ? '-' : label(n))), [
    'Thumbs up D-1', 'Flag D-1', '-', 'Forward D-1', '-', 'Copy ID of D-1', 'Copy link to D-1', 'Copy thread D-1',
  ]);
});

test('a reply on a closed thread no agent pulls from asks to be sent twice', async () => {
  const savedFetch = globalThis.fetch;
  const posts = [];
  globalThis.fetch = async (url, init) => {
    if (init?.method === 'POST') posts.push(url);
    return { ok: true, status: 200, json: async () => ({}) };
  };
  const now = new Date().toISOString();
  const { root, cleanup } = await mountThread({ id: 'D-1', kind: 'relay', state: 'done', owner: 'ada', question: 'Ship?', createdAt: now,
    messages: [{ author: 'ada', time: now, text: 'Ship?' }] });
  try {
    const [form] = find(root, (n) => n.tagName === 'FORM');
    const [ta] = find(root, (n) => n.tagName === 'TEXTAREA');
    const sendBtn = () => find(form, (n) => n.tagName === 'BUTTON' && n.attrs.type === 'submit')[0];
    assert.match(form.allText(), /This thread is closed\. ada may not see a reply\./, 'the hint shows before typing');
    ta.value = 'one more thing';
    await form.listeners.submit({ preventDefault() {} });
    assert.equal(posts.filter((u) => u.endsWith('/reply')).length, 0, 'the first Enter only arms');
    assert.equal(label(sendBtn()), 'Send anyway');
    await form.listeners.submit({ preventDefault() {} });
    await new Promise((r) => setTimeout(r, 0));
    assert.equal(posts.filter((u) => u.endsWith('/reply')).length, 1, 'the second Enter sends');
  } finally {
    cleanup();
    globalThis.fetch = savedFetch;
  }
});

test('a closed thread whose agent has a pane sends on the first Enter', async () => {
  const savedFetch = globalThis.fetch;
  const posts = [];
  globalThis.fetch = async (url, init) => {
    if (init?.method === 'POST') posts.push(url);
    return { ok: true, status: 200, json: async () => ({}) };
  };
  const now = new Date().toISOString();
  const { root, cleanup } = await mountThread({ id: 'D-2', kind: 'relay', state: 'done', owner: 'ada', notifyPane: 'agentbus:ada', question: 'Ship?', createdAt: now,
    messages: [{ author: 'ada', time: now, text: 'Ship?' }] });
  try {
    const [form] = find(root, (n) => n.tagName === 'FORM');
    const [ta] = find(root, (n) => n.tagName === 'TEXTAREA');
    assert.doesNotMatch(form.allText(), /may not see a reply/);
    ta.value = 'one more thing';
    await form.listeners.submit({ preventDefault() {} });
    await new Promise((r) => setTimeout(r, 0));
    assert.equal(posts.filter((u) => u.endsWith('/reply')).length, 1);
  } finally {
    cleanup();
    globalThis.fetch = savedFetch;
  }
});

test('the reply box sends from a round icon inside it, off while the box is empty; no Discard button', async () => {
  const now = new Date().toISOString();
  const { root, cleanup } = await mountThread({ id: 'D-1', kind: 'relay', state: 'open', owner: 'ada', question: 'Ship?', createdAt: now,
    messages: [{ author: 'ada', time: now, text: 'Ship?' }] });
  try {
    const [form] = find(root, (n) => n.tagName === 'FORM');
    const buttons = find(form, (n) => n.tagName === 'BUTTON' && !n.hidden && !('hidden' in n.attrs));
    assert.ok(!buttons.some((b) => /Discard|^Send/.test(b.allText())), 'no text Send or Discard button');
    const [field] = find(form, (n) => (n.attrs.class ?? '').split(' ').includes('reply-field'));
    const [ta] = find(field, (n) => n.tagName === 'TEXTAREA');
    const [send] = find(field, (n) => n.tagName === 'BUTTON');
    assert.equal(send.attrs['aria-label'], 'Send');
    assert.equal(send.attrs.type, 'submit');
    assert.equal(send.disabled, true, 'an empty box cannot send');
    const savedTimer = globalThis.setTimeout;
    globalThis.setTimeout = () => 0; // the draft autosave would outlive the fake document
    try {
      ta.value = 'ok';
      ta.listeners.input();
    } finally {
      globalThis.setTimeout = savedTimer;
    }
    assert.equal(send.disabled, false);
    const [row] = find(form, (n) => (n.attrs.class ?? '').split(' ').includes('reply-row'));
    assert.ok(row.contains(field), 'the box sits in a row');
    const archive = row.children.find((c) => c.attrs?.['aria-label'] === 'Send & Archive');
    assert.ok(archive, 'Send & Archive sits beside the box, not under it');
    assert.equal(archive.allText().trim(), '', 'an icon, no text');
    assert.equal(archive.children[0].tagName, 'SVG');
    assert.equal(archive.disabled, false, 'it sends the text there is');
    ta.value = '';
    globalThis.setTimeout = () => 0;
    try { ta.listeners.input(); } finally { globalThis.setTimeout = savedTimer; }
    assert.equal(archive.disabled, true, 'an empty box cannot send and archive');
  } finally {
    cleanup();
  }
});

test('the head of an archived thread says it is in Done; an inbox thread says nothing', async () => {
  const t = new Date(Date.now() - 3600e3).toISOString();
  const base = { id: 'N-9', class: 'note', owner: 'ada', state: 'open', question: 'Built', createdAt: t,
    messages: [{ author: 'ada', time: t, text: 'Built' }] };
  for (const [item, want] of [[{ ...base, archivedAt: new Date().toISOString() }, true], [base, false]]) {
    const { root, cleanup } = await mountThread(item, { quietArchiveMinutes: 10 });
    try {
      const [head] = find(root, (n) => n.tagName === 'HEADER');
      assert.equal(/Archived · in Done/.test(head.allText()), want);
    } finally {
      cleanup();
    }
  }
});
