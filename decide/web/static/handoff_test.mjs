import test from 'node:test';
import assert from 'node:assert/strict';
import { isHandedOff, ownerDisplay, inboxView } from './inbox_model.js';
import { busAgentsForHandoff } from './handoff_sheet.js';

test('ownerDisplay shows "with <agent> (manager <agent>)" when handed off', () => {
  const plain = { id: 'D-001', owner: 'ada', state: 'open' };
  assert.equal(isHandedOff(plain), false);
  assert.equal(ownerDisplay(plain), 'ada');

  const handed = { id: 'D-001', owner: 'bea', manager: 'ada', state: 'open' };
  assert.equal(isHandedOff(handed), true);
  assert.equal(ownerDisplay(handed), 'with bea (manager ada)');
});

test('inboxView filters handed-off items by either working agent or manager', () => {
  const now = new Date().toISOString();
  const items = [
    { id: 'D-001', class: 'decision', owner: 'bea', manager: 'ada', question: 'Check migration', state: 'open', createdAt: now },
  ];
  assert.equal(inboxView(items, { folder: 'inbox', agent: 'bea' }).entries.length, 1);
  assert.equal(inboxView(items, { folder: 'inbox', agent: 'ada' }).entries.length, 1);
  assert.equal(inboxView(items, { folder: 'inbox', query: 'ada' }).entries.length, 1);
});

test('busAgentsForHandoff picks agentbus names excluding owner and manager, live first', () => {
  const contacts = [
    { name: 'ada', bus: true, liveness: 'live' },
    { name: 'cid', bus: true, liveness: 'dead', when: 'offline' },
    { name: 'bea', bus: true, liveness: 'live', when: 'backend' },
    { name: 'nonbus', bus: false, liveness: 'live' },
    { name: 'zed', bus: true, liveness: 'live' },
  ];
  const list = busAgentsForHandoff(contacts, { owner: 'ada' });
  assert.deepEqual(list.map((a) => a.name), ['bea', 'zed', 'cid']);
  assert.equal(list[0].dead, false);
  assert.equal(list[2].dead, true);

  const reHandoff = busAgentsForHandoff(contacts, { owner: 'bea', manager: 'ada' });
  assert.deepEqual(reHandoff.map((a) => a.name), ['zed', 'cid']);
});

test('web thread header renders Hand off button, Return button, and manager label', async () => {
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
  const prevDoc = globalThis.document;
  const prevWin = globalThis.window;
  const prevRaf = globalThis.requestAnimationFrame;
  const prevLoc = globalThis.location;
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
  globalThis.location = { origin: 'http://localhost', hash: '#/item/D-1' };
  try {
    const { createThreadView } = await import('./thread_view.js');
    const now = new Date().toISOString();
    const render = (item) => {
      const root = new FakeEl('div');
      const tv = createThreadView({ root, toast: () => {}, hint: (k) => ({ 'detail.handoff': 'h', 'detail.return': 'H' }[k] ?? '') });
      tv.render({ items: [item], drafts: [], display: {}, busHealth: null }, { name: 'item', arg: item.id });
      return root;
    };

    const openRoot = render({ id: 'D-1', kind: 'relay', state: 'open', owner: 'ada', question: 'Check?', createdAt: now, messages: [{ author: 'ada', time: now, text: 'Check?' }] });
    const openBtns = openRoot.querySelectorAll('button').map((b) => b.allText());
    assert.ok(openBtns.some((t) => t.includes('Hand off')), `expected Hand off button in ${JSON.stringify(openBtns)}`);
    assert.ok(!openBtns.some((t) => t.includes('Return')), `did not expect Return button before handoff in ${JSON.stringify(openBtns)}`);

    const handedRoot = render({ id: 'D-1', kind: 'relay', state: 'open', owner: 'bea', manager: 'ada', question: 'Check?', createdAt: now, messages: [{ author: 'ada', time: now, text: 'Check?' }] });
    assert.ok(handedRoot.allText().includes('with bea (manager ada)'));
    const handedBtns = handedRoot.querySelectorAll('button').map((b) => b.allText());
    assert.ok(handedBtns.some((t) => t.includes('Hand off')), `expected Hand off button in ${JSON.stringify(handedBtns)}`);
    assert.ok(handedBtns.some((t) => t.includes('Return')), `expected Return button in ${JSON.stringify(handedBtns)}`);
  } finally {
    globalThis.document = prevDoc;
    globalThis.window = prevWin;
    globalThis.requestAnimationFrame = prevRaf;
    globalThis.location = prevLoc;
  }
});
