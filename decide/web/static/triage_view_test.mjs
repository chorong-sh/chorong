import test from 'node:test';
import assert from 'node:assert/strict';

class FakeEl {
  constructor(tag) { this.tagName = tag.toUpperCase(); this.children = []; this.attrs = {}; this.dataset = {}; this.textContent = ''; this.on = {}; this.style = {}; }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  addEventListener(t, fn) { this.on[t] = fn; }
  contains(n) { return n === this || this.children.some((c) => c.contains?.(n)); }
  append(...nodes) { for (const n of nodes) if (n !== '' && n != null) this.children.push(typeof n === 'string' ? { textContent: n, tagName: '#TEXT' } : n); }
  replaceChildren(...nodes) { this.children = []; this.append(...nodes); }
  walk(fn) { fn(this); for (const c of this.children) if (c.walk) c.walk(fn); else fn(c); }
  querySelectorAll() { return []; }
  querySelector() { return null; }
  allText() { const p = []; this.walk((n) => { if (n.textContent) p.push(n.textContent); }); return p.join(' '); }
}
const has = (n, c) => (n.attrs?.class ?? '').split(' ').includes(c);
const find = (root, c) => { const out = []; root.walk((n) => { if (has(n, c)) out.push(n); }); return out; };

async function triage(items) {
  globalThis.document = {
    createElement: (t) => new FakeEl(t),
    createTextNode: (t) => ({ textContent: String(t), tagName: '#TEXT' }),
    activeElement: null,
  };
  const { createInboxView } = await import('./inbox_view.js');
  const root = new FakeEl('div');
  const view = createInboxView({ root, toast: () => {}, triage: () => true });
  view.render({ items, drafts: [] }, { name: 'inbox', arg: '' });
  return { root, view, rerender: () => view.render({ items, drafts: [] }, { name: 'inbox', arg: '' }) };
}

test('triage: tabs with counts over one-line rows, no class chips', async () => {
  const prev = globalThis.document;
  try {
    const t = (s) => new Date(Date.now() - s * 1000).toISOString();
    const { root } = await triage([
      { id: 'D-001', question: 'Ship v2?\nmore', owner: 'ruff', state: 'open', createdAt: t(60), messages: [{ author: 'ruff', time: t(60), text: 'Ship v2?' }, { author: 'ruff', time: t(30), text: 'CI is green' }] },
      { id: 'D-002', question: 'Done?', owner: 'pm', state: 'open', createdAt: t(90), answer: { key: 'a' },
        messages: [{ author: 'pm', time: t(90), text: 'Done?' }, { author: 'human', time: t(80), text: 'a', optionKey: 'a' }, { author: 'pm', time: t(70), text: 'Merged' }] },
    ]);
    const tabs = find(root, 'triage-tab');
    assert.deepEqual(tabs.map((b) => [b.allText(), b.attrs['aria-selected']]), [['Needs you 1', 'true'], ['FYI 1', 'false'], ['Other 0', 'false']]);
    assert.ok(find(root, 'chips').filter((bar) => find(bar, 'chip').length).every((bar) => bar.hidden), 'the class chips give way to the tabs');
    const [row] = find(root, 'trow');
    assert.equal(row.tagName, 'A');
    assert.equal(row.attrs.href, '#/item/D-001');
    assert.deepEqual(['t-name', 't-subj', 't-prev'].map((c) => find(row, c)[0]?.textContent), ['ruff', 'Ship v2?', 'CI is green']);
    assert.equal(find(root, 'cls').length, 0, 'no class badge on a decision');
  } finally { delete globalThis.document; globalThis.document = prev; }
});

test('triage: picking a tab shows its rows, and the menu reaches the folders', async () => {
  const prev = globalThis.document;
  try {
    const t = (s) => new Date(Date.now() - s * 1000).toISOString();
    const { root } = await triage([
      { id: 'D-001', question: 'Ship?', owner: 'ruff', state: 'open', createdAt: t(60) },
      { id: 'D-002', question: 'Done?', owner: 'pm', state: 'open', createdAt: t(90), answer: { key: 'a' },
        messages: [{ author: 'pm', time: t(90), text: 'Done?' }, { author: 'human', time: t(80), text: 'a', optionKey: 'a' }, { author: 'pm', time: t(70), text: 'Merged' }] },
      { id: 'A-003', class: 'approval', verbatim: 'Post this', question: 'Post?', owner: 'pm', state: 'open', createdAt: t(20) },
    ]);
    find(root, 'triage-tab')[1].on.click();
    assert.deepEqual(find(root, 'trow').map((r) => r.attrs.href), ['#/item/D-002']);
    find(root, 'triage-tab')[0].on.click();
    const rows = find(root, 'trow');
    assert.deepEqual(rows.map((r) => r.attrs.href), ['#/item/A-003', '#/item/D-001']);
    assert.equal(find(rows[0], 'cls')[0]?.textContent, 'A', 'other classes keep their badge');
    const menu = find(root, 'triage-menu')[0];
    assert.match(menu.allText(), /Snoozed.*Answered.*Done.*Withdrawn/);
  } finally { globalThis.document = prev; }
});

test('triage: nextAfter follows the tab order I saw, even after the row left', async () => {
  const prev = globalThis.document;
  try {
    const t = (s) => new Date(Date.now() - s * 1000).toISOString();
    const items = [
      { id: 'D-001', question: 'One?', owner: 'ruff', state: 'open', createdAt: t(10) },
      { id: 'D-002', question: 'Two?', owner: 'ruff', state: 'open', createdAt: t(20) },
      { id: 'D-003', question: 'Three?', owner: 'ruff', state: 'open', createdAt: t(30) },
    ];
    const { view } = await triage(items);
    assert.equal(view.nextAfter('D-002'), 'D-003');
    view.render({ items: items.filter((it) => it.id !== 'D-002'), drafts: [] }, { name: 'item', arg: 'D-002' });
    assert.equal(view.nextAfter('D-002'), 'D-003');
    assert.equal(view.nextAfter('D-003'), 'D-001');
  } finally { globalThis.document = prev; }
});

test('triage: the menu filters by class, and a chip shows and clears the filter', async () => {
  const prev = globalThis.document;
  try {
    const t = (s) => new Date(Date.now() - s * 1000).toISOString();
    const { root } = await triage([
      { id: 'D-001', question: 'Ship?', owner: 'ruff', state: 'open', createdAt: t(60) },
      { id: 'A-002', class: 'approval', question: 'Post?', owner: 'pm', state: 'open', createdAt: t(20) },
    ]);
    const act = (label) => find(root, 'act').find((b) => b.attrs['aria-label'] === label);
    act('Only Approval').on.click();
    assert.deepEqual(find(root, 'trow').map((r) => r.attrs.href), ['#/item/A-002']);
    const [chip] = find(root, 'class-filter');
    assert.match(chip.allText(), /Approval/);
    chip.on.click();
    assert.deepEqual(find(root, 'trow').map((r) => r.attrs.href), ['#/item/A-002', '#/item/D-001']);
    assert.equal(find(root, 'class-filter').length, 0);
  } finally { globalThis.document = prev; }
});
