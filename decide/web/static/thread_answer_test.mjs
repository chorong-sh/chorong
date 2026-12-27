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
  addEventListener(type, fn) { (this.on ??= {})[type] = [...(this.on?.[type] ?? []), fn]; }
  click() { if (!this.disabled) for (const fn of this.on?.click ?? []) fn({ preventDefault() {}, target: this }); }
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
      const last = sel.trim().split(/\s+/).pop();
      const [tag, cls] = last.includes('.') ? last.split('.') : [last, ''];
      const tagOk = !tag || n.tagName === tag.toUpperCase();
      const clsOk = !cls || (n.className ?? '').split(/\s+/).includes(cls);
      if (n.tagName !== '#TEXT' && tagOk && clsOk) out.push(n);
    });
    return out;
  }
  allText() {
    const parts = [];
    this.walk((n) => { if (n.textContent) parts.push(n.textContent); });
    return parts.join(' ');
  }
}

// openThread renders one open relay item and returns its root and the API
// calls it made: [path, body].
async function openThread(item) {
  const keys = ['document', 'window', 'requestAnimationFrame', 'location', 'fetch'];
  const saved = Object.fromEntries(keys.map((k) => [k, globalThis[k]]));
  const calls = [];
  globalThis.document = {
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
  globalThis.fetch = async (url, init) => {
    if (init?.method === 'POST' && !url.endsWith('/read')) calls.push([url, JSON.parse(init.body ?? '{}')]);
    return { ok: true, status: 200, json: async () => ({}) };
  };
  const { createThreadView } = await import('./thread_view.js');
  const root = new FakeEl('div');
  const view = createThreadView({ root, toast: () => {}, hint: () => '' });
  view.render({ items: [item], drafts: [], display: {}, busHealth: null }, { name: 'item', arg: item.id });
  const restore = () => { for (const k of keys) globalThis[k] = saved[k]; };
  return { root, view, calls, restore };
}

const now = new Date().toISOString();
const ask = () => ({ id: 'D-1', kind: 'relay', state: 'open', class: 'decision', owner: 'ada', question: 'Ship?', createdAt: now,
  messages: [{ author: 'ada', time: now, text: 'Ship?' }],
  options: [{ key: 'q', label: 'Queue it', recommended: true }, { key: 'h', label: 'Hold' }] });
const flush = () => new Promise((r) => setTimeout(r, 0));

test('options show as a pending answer bubble at the end of the thread', async () => {
  const t = await openThread(ask());
  try {
    const [form] = t.root.querySelectorAll('form.reply');
    assert.equal(form.querySelectorAll('button.option').length, 0, 'no options in the composer');
    assert.equal(t.root.querySelectorAll('button.note-btn').length, 0, 'no per-option note buttons');
    const [list] = t.root.querySelectorAll('ol.messages');
    const last = list.children.at(-1);
    assert.ok(last.className.split(' ').includes('mine') && last.className.split(' ').includes('pending-answer'),
      'the last message is my pending answer');
    assert.match(last.allText(), /Your answer/);
    const rows = last.querySelectorAll('button.option');
    assert.deepEqual(rows.map((b) => b.attrs['aria-label']), ['Answer q: Queue it (recommended)', 'Answer h: Hold']);
    assert.match(rows[0].allText(), /Recommended/);
    assert.doesNotMatch(rows[1].allText(), /Recommended/);
  } finally { t.restore(); }
});

test('an answered question shows no pending answer', async () => {
  const t = await openThread({ ...ask(), state: 'answered', answer: { key: 'q', label: 'Queue it' } });
  try {
    assert.equal(t.root.querySelectorAll('li.pending-answer').length, 0);
    assert.equal(t.root.querySelectorAll('button.option').length, 0);
  } finally { t.restore(); }
});

test('a row answers at once with an empty composer', async () => {
  const t = await openThread(ask());
  try {
    t.root.querySelectorAll('button.option')[1].click();
    await flush();
    assert.equal(t.calls.length, 1);
    assert.equal(t.calls[0][0], '/api/v1/items/D-1/answer');
    assert.equal(t.calls[0][1].value, 'h');
    assert.equal('note' in t.calls[0][1], false);
  } finally { t.restore(); }
});

test('a row sends the composer text as the answer note', async () => {
  const t = await openThread(ask());
  try {
    t.root.querySelectorAll('textarea.reply-text')[0].value = 'after CI is green';
    t.root.querySelectorAll('button.option')[0].click();
    await flush();
    assert.equal(t.calls.length, 1);
    assert.equal(t.calls[0][0], '/api/v1/items/D-1/answer');
    assert.equal(t.calls[0][1].value, 'q');
    assert.equal(t.calls[0][1].note, 'after CI is green');
  } finally { t.restore(); }
});

test('option keys still answer through the rows', async () => {
  const t = await openThread(ask());
  try {
    t.view.answerOption(2);
    await flush();
    assert.equal(t.calls[0]?.[1].value, 'h');
  } finally { t.restore(); }
});

const approval = () => ({ id: 'A-1', kind: 'relay', state: 'open', class: 'approval', owner: 'ada', question: 'Deploy?', createdAt: now,
  verbatim: 'kubectl rollout restart deploy/api', messages: [{ author: 'ada', time: now, text: 'Deploy?' }],
  options: [{ key: 'yes', label: 'Approve' }, { key: 'no', label: 'Decline' }] });
const bubble = (t) => t.root.querySelectorAll('li.pending-answer')[0];
const byText = (node, text) => node.querySelectorAll('button').find((b) => b.allText().trim() === text);

test('an approval asks in my pending answer bubble, not in a card above the thread', async () => {
  const t = await openThread(approval());
  try {
    assert.equal(t.root.querySelectorAll('section.approval-card').length, 0, 'no approval card');
    const [list] = t.root.querySelectorAll('ol.messages');
    assert.equal(list.children.at(-1), bubble(t), 'the bubble ends the thread');
    assert.equal(bubble(t).querySelectorAll('figure.verbatim').length, 1, 'the exact text is in the bubble');
    assert.match(bubble(t).allText(), /kubectl rollout restart deploy\/api/);
    assert.deepEqual(bubble(t).querySelectorAll('button').map((b) => b.allText().trim()), ['Copy', 'Approve', 'Edit', 'Decline']);
    assert.equal(t.root.allText().split('Deploy?').length - 1, 1, 'the question shows once, as the agent message');
  } finally { t.restore(); }
});

test('approve confirms in place; cancel goes back and sends nothing', async () => {
  const t = await openThread(approval());
  const realNow = Date.now;
  let clock = realNow();
  Date.now = () => clock;
  try {
    byText(bubble(t), 'Approve').click();
    assert.deepEqual(bubble(t).querySelectorAll('button').map((b) => b.allText().trim()), ['Copy', 'Confirm Approve', 'Cancel']);
    assert.match(bubble(t).allText(), /authorizes the exact text/);
    byText(bubble(t), 'Cancel').click();
    assert.deepEqual(bubble(t).querySelectorAll('button').map((b) => b.allText().trim()), ['Copy', 'Approve', 'Edit', 'Decline']);
    byText(bubble(t), 'Approve').click();
    byText(bubble(t), 'Confirm Approve').click();
    await flush();
    assert.equal(t.calls.length, 0, 'a click right after Approve (a double click) is ignored');
    clock += 1000;
    byText(bubble(t), 'Confirm Approve').click();
    await flush();
    assert.equal(t.calls.length, 1);
    assert.equal(t.calls[0][0], '/api/v1/items/A-1/answer');
    assert.equal(t.calls[0][1].value, 'yes');
  } finally { Date.now = realNow; t.restore(); }
});

test('decline confirms in place too, and Escape cancels', async () => {
  const t = await openThread(approval());
  const realNow = Date.now;
  let clock = realNow();
  Date.now = () => clock;
  try {
    byText(bubble(t), 'Decline').click();
    for (const fn of bubble(t).on?.keydown ?? []) fn({ key: 'Escape', preventDefault() {}, stopPropagation() {} });
    assert.ok(byText(bubble(t), 'Decline'), 'Escape went back');
    byText(bubble(t), 'Decline').click();
    clock += 1000;
    byText(bubble(t), 'Confirm Decline').click();
    await flush();
    assert.equal(t.calls[0]?.[1].value, 'no');
  } finally { Date.now = realNow; t.restore(); }
});

test('approval keys act on the bubble buttons', async () => {
  const t = await openThread(approval());
  try {
    t.view.answerOption(1);
    assert.ok(byText(bubble(t), 'Confirm Approve'));
  } finally { t.restore(); }
});

const ok = () => ({ ok: true, status: 200, json: async () => ({}) });
const rowState = (t) => t.root.querySelectorAll('button.option')
  .map((b) => [b.disabled, (b.className ?? '').split(/\s+/).includes('chosen')]);

test('a row shows my choice at once and keeps it while the answer saves', async () => {
  const t = await openThread(ask());
  let release;
  globalThis.fetch = (url, init) => (init?.method === 'POST' && url.endsWith('/answer')
    ? new Promise((r) => { release = () => r(ok()); })
    : Promise.resolve(ok()));
  try {
    t.root.querySelectorAll('button.option')[1].click();
    assert.deepEqual(rowState(t), [[true, false], [true, true]]);
    assert.match(bubble(t).allText(), /Sending/);
    t.view.render({ items: [ask()], drafts: [], display: {}, busHealth: null }, { name: 'item', arg: 'D-1' });
    assert.deepEqual(rowState(t), [[true, false], [true, true]], 'a re-render while saving keeps my choice');
    release();
    await flush();
  } finally { t.restore(); }
});

test('a failed answer gives the rows back', async () => {
  const t = await openThread(ask());
  globalThis.fetch = (url, init) => Promise.resolve(init?.method === 'POST' && url.endsWith('/answer')
    ? { ok: false, status: 500, json: async () => ({ error: 'disk full' }) }
    : ok());
  try {
    t.root.querySelectorAll('button.option')[0].click();
    await flush(); await flush();
    assert.deepEqual(rowState(t), [[false, false], [false, false]]);
  } finally { t.restore(); }
});

test('a new question after my answer shows its rows ready', async () => {
  const t = await openThread(ask());
  try {
    t.root.querySelectorAll('button.option')[0].click();
    await flush();
    const later = new Date(Date.now() + 1000).toISOString();
    const again = { ...ask(), lastMessageAt: later, messages: [...ask().messages, { author: 'ada', time: later, text: 'And now?', options: ask().options }] };
    t.view.render({ items: [again], drafts: [], display: {}, busHealth: null }, { name: 'item', arg: 'D-1' });
    assert.deepEqual(rowState(t), [[false, false], [false, false]]);
  } finally { t.restore(); }
});
