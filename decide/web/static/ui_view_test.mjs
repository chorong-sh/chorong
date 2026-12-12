import test from 'node:test';
import assert from 'node:assert/strict';

class FakeEl {
  constructor(tag) { this.tagName = tag.toUpperCase(); this.attrs = {}; this.children = []; this.textContent = ''; }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  append(...nodes) { for (const n of nodes) if (n !== '' && n != null) this.children.push(n); }
  set innerHTML(_) { throw new Error('innerHTML must not be used'); }
  walk(fn) { fn(this); for (const c of this.children) (c.walk ? c.walk(fn) : fn(c)); }
}

async function render(ui) {
  const prev = globalThis.document;
  globalThis.document = {
    createElement: (t) => new FakeEl(t),
    createTextNode: (t) => ({ tagName: '#TEXT', textContent: String(t) }),
  };
  try {
    const { renderUI } = await import('./ui_view.js');
    return renderUI(ui);
  } finally { globalThis.document = prev; }
}
const all = (root) => { const out = []; root.walk((n) => out.push(n)); return out; };

test('renderUI maps the subset onto plain elements', async () => {
  const root = await render({ components: [
    { id: 'root', component: 'Column', children: ['t', 'c', 'd', 'l', 'i'] },
    { id: 't', component: 'Text', text: 'Disk <b>alert</b> https://example.com/x', variant: 'caption' },
    { id: 'c', component: 'Card', child: 'r' },
    { id: 'r', component: 'Row', children: ['a'], justify: 'spaceBetween' },
    { id: 'a', component: 'Text', text: 'A' },
    { id: 'd', component: 'Divider' },
    { id: 'l', component: 'List', children: ['x'] }, { id: 'x', component: 'Text', text: 'item' },
    { id: 'i', component: 'Image', url: 'https://example.com/disk.png', description: 'disk graph' },
  ] });
  assert.equal(root.attrs.class, 'ui-body');
  const nodes = all(root);
  const byClass = (c) => nodes.filter((n) => (n.attrs?.class ?? '').split(' ').includes(c));
  assert.equal(byClass('ui-col').length, 1);
  assert.equal(byClass('ui-card').length, 1);
  assert.equal(byClass('ui-row')[0].attrs['data-justify'], 'spaceBetween');
  assert.equal(byClass('ui-divider')[0].tagName, 'HR');
  assert.equal(byClass('ui-list')[0].tagName, 'UL');
  assert.equal(byClass('ui-list')[0].children[0].tagName, 'LI');
  const caption = byClass('ui-text').find((n) => n.attrs['data-variant'] === 'caption');
  assert.ok(byClass('ui-text').every((n) => !(n.attrs.class ?? '').includes('ui-body')), 'a Text never takes the body container class');
  assert.equal(caption.children[0].tagName, '#TEXT', 'text stays text');
  assert.equal(caption.children[0].textContent, 'Disk <b>alert</b> ');
  const link = caption.children.find((n) => n.tagName === 'A');
  assert.deepEqual([link.attrs.href, link.attrs.target, link.attrs.rel], ['https://example.com/x', '_blank', 'noopener noreferrer']);
  assert.equal(nodes.some((n) => n.tagName === 'IMG'), false, 'images are links: the page never fetches third-party URLs');
  const img = byClass('ui-image')[0];
  assert.deepEqual([img.tagName, img.attrs.href, img.attrs.rel], ['A', 'https://example.com/disk.png', 'noopener noreferrer']);
  assert.match(img.textContent, /disk graph/);
});

test('renderUI returns null for a body it cannot render', async () => {
  assert.equal(await render({ components: [{ id: 'root', component: 'Button' }] }), null);
  assert.equal(await render(undefined), null);
});

test('heading variants render as h3 to h5 so a body never outranks the page headings', async () => {
  const root = await render({ components: [
    { id: 'root', component: 'Column', children: ['a', 'b', 'c'] },
    { id: 'a', component: 'Text', text: 'One', variant: 'h1' },
    { id: 'b', component: 'Text', text: 'Two', variant: 'h2' },
    { id: 'c', component: 'Text', text: 'Three', variant: 'h3' },
  ] });
  const col = root.children[0];
  assert.deepEqual(col.children.map((n) => [n.tagName, n.attrs['data-variant'], n.attrs.class]),
    [['H3', 'h1', 'ui-text'], ['H4', 'h2', 'ui-text'], ['H5', 'h3', 'ui-text']]);
});

test('renderUI draws a Table as a real table and a Chart as the panel sparkline with a summary', async () => {
  const prev = globalThis.document;
  globalThis.document = {
    createElement: (t) => new FakeEl(t),
    createElementNS: (_ns, t) => new FakeEl(t),
    createTextNode: (t) => ({ tagName: '#TEXT', textContent: String(t) }),
  };
  try {
    const { renderUI } = await import('./ui_view.js');
    const root = renderUI({ components: [
      { id: 'root', component: 'Column', children: ['t', 'c'] },
      { id: 't', component: 'Table', columns: ['PR', 'CI'], rows: [['<b>#1</b>', 'green'], ['#2', 'red']] },
      { id: 'c', component: 'Chart', series: [{ t: '2026-12-01T00:00:00Z', v: 41 }, { t: '2026-12-02T00:00:00Z', v: 47 }], unit: '%', limit: 80 },
    ] });
    const nodes = all(root);
    const wrap = nodes.find((n) => (n.attrs?.class ?? '').split(' ').includes('ui-table'));
    assert.ok(wrap, 'the table sits in a scrolling wrapper');
    const table = nodes.find((n) => n.tagName === 'TABLE');
    assert.deepEqual(all(table).filter((n) => n.tagName === 'TH' && n.attrs.scope === 'col').map((n) => n.textContent), ['PR', 'CI']);
    assert.equal(all(table).filter((n) => n.tagName === 'TR').length, 3, 'a header row and two data rows');
    assert.ok(all(table).some((n) => n.textContent === '<b>#1</b>'), 'cells stay text');
    assert.ok(nodes.some((n) => n.tagName === 'SVG' || n.tagName === 'svg'.toUpperCase()), 'the chart is an SVG');
    assert.ok(nodes.some((n) => /latest 47%/.test(n.textContent ?? '') && /limit 80%/.test(n.textContent)), 'with a summary line');
  } finally { globalThis.document = prev; }
});

test('renderUI draws a BarChart as one row per bar: label, filled track, value/max (pct%) and note', async () => {
  const prev = globalThis.document;
  globalThis.document = {
    createElement: (t) => new FakeEl(t),
    createElementNS: (_ns, t) => new FakeEl(t),
    createTextNode: (t) => ({ tagName: '#TEXT', textContent: String(t) }),
  };
  try {
    const { renderUI } = await import('./ui_view.js');
    const root = renderUI({ components: [{ id: 'root', component: 'BarChart', bars: [
      { label: 'funcs', value: 4, max: 4 },
      { label: '<b>branches</b>', value: 13, max: 15, note: '2 error paths' },
      { label: 'mem', value: 0, max: 8, note: '' },
    ], unit: ' GB' }] });
    const chart = root.children[0];
    assert.equal(chart.attrs.class, 'ui-bar-chart');
    assert.equal(chart.attrs.role, 'list');
    const rows = chart.children;
    assert.deepEqual(rows.map((r) => r.attrs.role), ['listitem', 'listitem', 'listitem']);
    const text = (r, cls) => all(r).find((n) => n.attrs?.class === cls)?.textContent;
    assert.deepEqual(rows.map((r) => text(r, 'bar-label')), ['funcs', '<b>branches</b>', 'mem'], 'labels stay text');
    assert.deepEqual(rows.map((r) => text(r, 'bar-num')), ['4/4 GB (100%)', '13/15 GB (87%)', '0/8 GB (0%)']);
    assert.deepEqual(rows.map((r) => text(r, 'bar-note')), [undefined, '2 error paths', undefined]);
    const fills = rows.map((r) => all(r).find((n) => n.attrs?.class === 'bar-fill').attrs.width);
    assert.deepEqual(fills, ['100.0%', '86.7%', '0.0%']);
    const svg = all(rows[1]).find((n) => n.attrs?.class === 'bar-svg');
    assert.equal(svg.attrs['aria-label'], '<b>branches</b>: 13/15 GB (87%)');
  } finally { globalThis.document = prev; }
});

const inputBody = { components: [
  { id: 'root', component: 'Column', children: ['prs', 'force', 'why', 'when', 'risk'] },
  { id: 'prs', component: 'ChoicePicker', label: 'PRs', variant: 'multipleSelection',
    options: [{ label: '<b>#1</b>', value: '1' }, { label: '#2', value: '2' }], value: ['1'] },
  { id: 'force', component: 'CheckBox', label: 'Skip optibot', value: false },
  { id: 'why', component: 'TextField', label: 'Note', value: '', variant: 'obscured' },
  { id: 'when', component: 'DateTimeInput', label: 'Day', value: '', enableDate: true },
  { id: 'risk', component: 'Slider', label: 'Risk', max: 10, value: 3 },
] };

test('renderUI draws inputs as labelled native controls and reads their values back', async () => {
  const prev = globalThis.document;
  globalThis.document = { createElement: (t) => new FakeEl(t), createTextNode: (t) => ({ tagName: '#TEXT', textContent: String(t) }) };
  try {
    const { renderUI } = await import('./ui_view.js');
    const root = renderUI(inputBody);
    const nodes = all(root);
    const controls = nodes.filter((n) => n.tagName === 'INPUT' || n.tagName === 'TEXTAREA');
    assert.deepEqual(controls.map((n) => n.attrs.type ?? n.tagName), ['checkbox', 'checkbox', 'checkbox', 'password', 'date', 'range']);
    assert.ok(nodes.some((n) => n.textContent === '<b>#1</b>'), 'option labels stay text');
    assert.ok(nodes.some((n) => n.tagName === 'FIELDSET'), 'a picker is a fieldset with a legend');
    assert.deepEqual(root.uiValues(), { prs: ['1'], force: false, why: '', when: '', risk: 3 });
    controls[1].checked = true; controls[2].checked = true; controls[3].value = 's3cret'; controls[5].value = '8';
    assert.deepEqual(root.uiValues(), { prs: ['1', '2'], force: true, why: 's3cret', when: '', risk: 8 });
  } finally { globalThis.document = prev; }
});

test('renderUI shows given values and can disable every control', async () => {
  const prev = globalThis.document;
  globalThis.document = { createElement: (t) => new FakeEl(t), createTextNode: (t) => ({ tagName: '#TEXT', textContent: String(t) }) };
  try {
    const { renderUI } = await import('./ui_view.js');
    const root = renderUI(inputBody, { values: { prs: ['2'], force: true, ghost: 'x', risk: 99 }, disabled: true });
    const controls = all(root).filter((n) => n.tagName === 'INPUT' || n.tagName === 'TEXTAREA');
    assert.ok(controls.every((n) => n.disabled === true));
    assert.deepEqual(root.uiValues(), { prs: ['2'], force: true, why: '', when: '', risk: 3 }, 'an out-of-range value keeps the initial one');
  } finally { globalThis.document = prev; }
});

test('attachment images render as same-origin <img> links; unknown names and other URLs stay links', async () => {
  const prev = globalThis.document;
  globalThis.document = { createElement: (t) => new FakeEl(t), createTextNode: (t) => ({ tagName: '#TEXT', textContent: String(t) }) };
  try {
    const { renderUI, attachmentGallery } = await import('./ui_view.js');
    const sha = 'a'.repeat(64);
    const atts = [{ name: 'shot.png', type: 'image/png', size: 9, sha256: sha }, { name: 'extra.webp', type: 'image/webp', size: 9, sha256: 'b'.repeat(64) }];
    const ui = { components: [
      { id: 'root', component: 'Column', children: ['a', 'b', 'c'] },
      { id: 'a', component: 'Image', url: 'attachment:shot.png', description: 'login <b>page</b>' },
      { id: 'b', component: 'Image', url: 'attachment:ghost.png' },
      { id: 'c', component: 'Image', url: 'https://example.com/x.png' },
    ] };
    const nodes = all(renderUI(ui, { attachments: atts }));
    const imgs = nodes.filter((n) => n.tagName === 'IMG');
    assert.deepEqual(imgs.map((n) => [n.attrs.src, n.attrs.alt]), [[`/api/v1/attachments/${sha}`, 'login <b>page</b>']]);
    assert.ok(nodes.some((n) => n.tagName === 'A' && n.attrs.href === `/api/v1/attachments/${sha}`), 'the image opens full size');
    assert.ok(nodes.some((n) => /ghost\.png/.test(n.textContent ?? '') && n.tagName !== 'IMG'), 'a missing attachment shows its name');
    assert.ok(nodes.some((n) => n.tagName === 'A' && n.attrs.href === 'https://example.com/x.png'), 'external stays a link');
    assert.equal(nodes.filter((n) => n.tagName === 'IMG' && /example\.com/.test(n.attrs.src)).length, 0, 'external never loads');

    const gallery = all(attachmentGallery(atts, ui)).filter((n) => n.tagName === 'IMG');
    assert.deepEqual(gallery.map((n) => n.attrs.alt), ['extra.webp'], 'the gallery shows only what the body does not');
    assert.equal(attachmentGallery([], ui), null);
    assert.equal(attachmentGallery([{ name: 'x.png', sha256: '../../etc' }], null), null, 'a bad sha is never put in a URL');
  } finally { globalThis.document = prev; }
});

test('Tabs render as a tablist with the first tab shown and the rest hidden', async () => {
  const prev = globalThis.document;
  globalThis.document = { createElement: (t) => new FakeEl(t), createTextNode: (t) => ({ tagName: '#TEXT', textContent: String(t) }) };
  try {
    const { renderUI } = await import('./ui_view.js');
    const root = renderUI({ components: [
      { id: 'root', component: 'Tabs', tabs: [{ title: '<b>Summary</b>', child: 'a' }, { title: 'Logs', child: 'b' }] },
      { id: 'a', component: 'Text', text: 'green' }, { id: 'b', component: 'Text', text: 'no errors' },
    ] });
    const nodes = all(root);
    const list = nodes.find((n) => n.attrs?.role === 'tablist');
    const tabs = nodes.filter((n) => n.attrs?.role === 'tab');
    const panels = nodes.filter((n) => n.attrs?.role === 'tabpanel');
    assert.ok(list);
    assert.deepEqual(tabs.map((t) => t.textContent), ['<b>Summary</b>', 'Logs'], 'titles stay text');
    assert.deepEqual(tabs.map((t) => t.attrs['aria-selected']), ['true', 'false']);
    assert.deepEqual(panels.map((p) => 'hidden' in p.attrs), [false, true]);
    assert.equal(tabs[0].attrs['aria-controls'], panels[0].attrs.id);
    assert.equal(panels[1].attrs['aria-labelledby'], tabs[1].attrs.id);
  } finally { globalThis.document = prev; }
});

test('selectTab shows one panel and moves focus with the arrow keys', async () => {
  const { selectTab, tabKey } = await import('./ui_view.js');
  const mk = () => ({ attrs: {}, setAttribute(k, v) { this.attrs[k] = String(v); }, removeAttribute(k) { delete this.attrs[k]; }, toggleAttribute(k, on) { if (on) this.attrs[k] = ''; else delete this.attrs[k]; } });
  const tabs = [mk(), mk(), mk()];
  const panels = [mk(), mk(), mk()];
  selectTab(tabs, panels, 2);
  assert.deepEqual(tabs.map((t) => t.attrs['aria-selected']), ['false', 'false', 'true']);
  assert.deepEqual(tabs.map((t) => t.attrs.tabindex), ['-1', '-1', '0']);
  assert.deepEqual(panels.map((p) => 'hidden' in p.attrs), [true, true, false]);
  assert.equal(tabKey('ArrowRight', 2, 3), 0);
  assert.equal(tabKey('ArrowLeft', 0, 3), 2);
  assert.equal(tabKey('Home', 1, 3), 0);
  assert.equal(tabKey('End', 0, 3), 2);
  assert.equal(tabKey('a', 1, 3), null);
});

test('renderUI draws Badges and stated Table cells as state-colored chips, as text', async () => {
  const root = await render({ components: [
    { id: 'root', component: 'Column', children: ['b', 't'] },
    { id: 'b', component: 'Badge', text: '<i>ok</i>', state: 'ok' },
    { id: 't', component: 'Table', columns: ['PR', 'CI'], rows: [['#1', { text: 'red', state: 'fail' }], ['#2', 'plain']] },
  ] });
  const chips = all(root).filter((n) => (n.attrs?.class ?? '').startsWith('ui-badge'));
  assert.deepEqual(chips.map((n) => [n.attrs.class, n.textContent]),
    [['ui-badge state-ok', '<i>ok</i>'], ['ui-badge state-fail', 'red']]);
  const tds = all(root).filter((n) => n.tagName === 'TD');
  assert.equal(tds[0].children[0], chips[1], 'the stated cell holds the chip');
  assert.equal(tds[1].textContent, 'plain');
});

test('renderUI draws a PullRequest as a linked #number and title with state chips', async () => {
  const root = await render({ components: [{ id: 'root', component: 'PullRequest', url: 'https://github.com/o/r/pull/7',
    title: '<b>fix</b>', state: 'merged', checks: 'pending', review: 'changes', note: 'n' }] });
  const pr = root.children[0];
  assert.equal(pr.attrs.class, 'ui-pr');
  const a = pr.children[0];
  assert.deepEqual([a.tagName, a.attrs.href, a.attrs.rel], ['A', 'https://github.com/o/r/pull/7', 'noopener noreferrer']);
  assert.deepEqual(a.children.map((n) => n.textContent), ['#7', '<b>fix</b>']);
  assert.deepEqual(pr.children.slice(1).map((n) => [n.attrs.class, n.textContent]), [
    ['ui-badge state-info', 'merged'], ['ui-badge state-warn', 'CI pending'], ['ui-badge state-fail', 'changes requested'], ['ui-pr-note', 'n']]);
});

test('renderUI draws Code as pre text and colors a diff line by line', async () => {
  const plain = (await render({ components: [{ id: 'root', component: 'Code', text: '<b>x</b>' }] })).children[0];
  assert.deepEqual([plain.tagName, plain.attrs.class, plain.children[0].textContent], ['PRE', 'ui-code', '<b>x</b>']);
  const diff = (await render({ components: [{ id: 'root', component: 'Code', variant: 'diff',
    text: '--- a/x.go\n+++ b/x.go\n@@ -1,2 +1,2 @@\n ctx\n-old\n+new' }] })).children[0];
  assert.deepEqual(diff.children[0].children.map((s) => [s.attrs.class, s.textContent]), [
    ['diff-meta', '--- a/x.go\n'], ['diff-meta', '+++ b/x.go\n'], ['diff-meta', '@@ -1,2 +1,2 @@\n'],
    ['diff-ctx', ' ctx\n'], ['diff-del', '-old\n'], ['diff-add', '+new\n']]);
});

test('renderUI draws Details as a native details element with its summary as text', async () => {
  const d = (await render({ components: [
    { id: 'root', component: 'Details', summary: '<b>Evidence</b>', open: true, child: 'c' }, { id: 'c', component: 'Text', text: 'x' }] })).children[0];
  assert.deepEqual([d.tagName, d.attrs.class, d.attrs.open], ['DETAILS', 'ui-details', '']);
  assert.deepEqual([d.children[0].tagName, d.children[0].textContent], ['SUMMARY', '<b>Evidence</b>']);
  assert.equal(d.children[1].tagName, 'P');
  const closed = (await render({ components: [
    { id: 'root', component: 'Details', summary: 's', child: 'c' }, { id: 'c', component: 'Divider' }] })).children[0];
  assert.equal(closed.attrs.open, undefined);
});
