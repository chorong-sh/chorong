import test from 'node:test';
import assert from 'node:assert/strict';
import { uiTree, LIMITS, hasInputs, inputSummary } from './ui_model.js';

const body = (...components) => ({ components });
const text = (id, t, extra = {}) => ({ id, component: 'Text', text: t, ...extra });

test('uiTree builds a nested tree from the flat A2UI list', () => {
  const ui = body(
    { id: 'root', component: 'Column', children: ['t', 'card', 'rule', 'steps', 'pic'] },
    text('t', 'Disk alert', { variant: 'body' }),
    { id: 'card', component: 'Card', child: 'row' },
    { id: 'row', component: 'Row', children: ['k', 'v'], justify: 'spaceBetween', align: 'center' },
    text('k', 'Usage', { variant: 'caption' }), text('v', '91%'),
    { id: 'rule', component: 'Divider' },
    { id: 'steps', component: 'List', children: ['s1'], direction: 'horizontal' }, text('s1', 'Rotate'),
    { id: 'pic', component: 'Image', url: 'https://example.com/a.png', description: 'graph' },
  );
  assert.deepEqual(uiTree(ui), {
    type: 'Column', props: {}, children: [
      { type: 'Text', props: { text: 'Disk alert', variant: 'body' }, children: [] },
      { type: 'Card', props: {}, children: [
        { type: 'Row', props: { justify: 'spaceBetween', align: 'center' }, children: [
          { type: 'Text', props: { text: 'Usage', variant: 'caption' }, children: [] },
          { type: 'Text', props: { text: '91%', variant: 'body' }, children: [] }] }] },
      { type: 'Divider', props: { axis: 'horizontal' }, children: [] },
      { type: 'List', props: { direction: 'horizontal' }, children: [
        { type: 'Text', props: { text: 'Rotate', variant: 'body' }, children: [] }] },
      { type: 'Image', props: { url: 'https://example.com/a.png', description: 'graph' }, children: [] },
    ],
  });
});

test('uiTree accepts the stored JSON string too', () => {
  assert.equal(uiTree(JSON.stringify(body(text('root', 'hi')))).props.text, 'hi');
});

test('uiTree returns null for anything it cannot render safely, so the text shows instead', () => {
  const deep = [{ id: 'root', component: 'Column', children: ['c1'] }];
  for (let i = 1; i <= LIMITS.depth + 2; i++) deep.push({ id: `c${i}`, component: 'Column', children: [`c${i + 1}`] });
  deep.push(text(`c${LIMITS.depth + 3}`, 'bottom'));
  const cases = {
    none: undefined, empty: '', garbage: '{', array: [], noComponents: {}, noRoot: body(text('a', 'x')),
    unknown: body({ id: 'root', component: 'Button', child: 'x' }),
    unknownNested: body({ id: 'root', component: 'Column', children: ['b'] }, { id: 'b', component: 'Modal' }),
    missingChild: body({ id: 'root', component: 'Column', children: ['ghost'] }),
    cycle: body({ id: 'root', component: 'Column', children: ['a'] }, { id: 'a', component: 'Column', children: ['root'] }),
    shared: body({ id: 'root', component: 'Column', children: ['a', 'a'] }, text('a', 'x')),
    binding: body({ id: 'root', component: 'Text', text: { '@path': '/x' } }),
    template: body({ id: 'root', component: 'List', children: { path: '/xs', componentId: 't' } }),
    badVariant: body(text('root', 'x', { variant: 'h1<script>' })),
    h4: body(text('root', 'x', { variant: 'h4' })),
    jsImage: body({ id: 'root', component: 'Image', url: 'javascript:alert(1)' }),
    dataImage: body({ id: 'root', component: 'Image', url: 'data:image/png;base64,AAAA' }),
    relativeImage: body({ id: 'root', component: 'Image', url: '/static/app.js' }),
    tooDeep: body(...deep),
    tooMany: body({ id: 'root', component: 'Column', children: [] }, ...Array.from({ length: LIMITS.components }, (_, i) => text(`t${i}`, 'x'))),
  };
  for (const [name, ui] of Object.entries(cases)) {
    assert.equal(uiTree(ui), null, name);
  }
});

test('uiTree treats odd ids like __proto__ as plain ids', () => {
  const ui = JSON.parse('{"components":[{"id":"__proto__","component":"Text","text":"x"},{"id":"root","component":"Column","children":["__proto__"]}]}');
  assert.equal(uiTree(ui).children[0].props.text, 'x');
  assert.equal(({}).polluted, undefined);
});

test('uiTree drops layout values outside the known enums instead of passing them through', () => {
  const t = uiTree(body({ id: 'root', component: 'Row', children: [], justify: 'url(x)', align: 'center' }));
  assert.deepEqual(t.props, { align: 'center' });
});

test('uiTree keeps the h1 to h3 heading variants, a decide extension', () => {
  for (const v of ['h1', 'h2', 'h3']) {
    assert.deepEqual(uiTree(body(text('root', 'Title', { variant: v }))), { type: 'Text', props: { text: 'Title', variant: v }, children: [] });
  }
});

const pt = (i, v = i) => ({ t: `2026-12-01T00:00:${String(i % 60).padStart(2, '0')}Z`, v });

test('uiTree keeps Table and Chart, decide extensions over the panel kinds', () => {
  const t = uiTree(body(
    { id: 'root', component: 'Column', children: ['t', 'c'] },
    { id: 't', component: 'Table', columns: ['PR', 'CI'], rows: [['#1', 'green'], ['#2', null], [3, true]] },
    { id: 'c', component: 'Chart', series: [pt(0, 41), pt(1, 47.5)], plan: [pt(0, 40), pt(1, 45)], unit: '%', limit: 80,
      projection: { to: 80, at: '2026-12-09T00:00:00Z' } },
  ));
  const [table, chart] = t.children;
  assert.deepEqual(table.props, { columns: ['PR', 'CI'], rows: [['#1', 'green'], ['#2', ''], ['3', 'true']] });
  assert.equal(chart.type, 'Chart');
  assert.deepEqual(chart.props.data.series.map((p) => p.v), [41, 47.5]);
  assert.equal(chart.props.data.limit, 80);
  assert.deepEqual(chart.props.data.plan.map((p) => p.v), [40, 45]);
});

test('uiTree refuses malformed or oversized Tables and Charts, so the text shows instead', () => {
  const one = (c) => uiTree(body({ id: 'root', ...c }));
  const cols = (n) => Array.from({ length: n }, (_, i) => 'c' + i);
  const bad = {
    'no columns': { component: 'Table', rows: [] },
    'zero columns': { component: 'Table', columns: [], rows: [] },
    'many columns': { component: 'Table', columns: cols(LIMITS.tableColumns + 1), rows: [] },
    'column object': { component: 'Table', columns: [{ path: '/x' }], rows: [] },
    'row not list': { component: 'Table', columns: ['a'], rows: [{ a: 1 }] },
    'row width': { component: 'Table', columns: ['a', 'b'], rows: [['x']] },
    'cell object': { component: 'Table', columns: ['a'], rows: [[{ toString: 'x' }]] },
    'many rows': { component: 'Table', columns: ['a'], rows: Array.from({ length: LIMITS.tableRows + 1 }, () => ['x']) },
    'no series': { component: 'Chart' },
    'empty series': { component: 'Chart', series: [] },
    'many points': { component: 'Chart', series: Array.from({ length: LIMITS.chartPoints + 1 }, (_, i) => pt(i)) },
    'value string': { component: 'Chart', series: [{ t: '2026-12-01T00:00:00Z', v: '41' }] },
    'value infinite': { component: 'Chart', series: [{ t: '2026-12-01T00:00:00Z', v: Infinity }] },
    'missing t': { component: 'Chart', series: [{ v: 1 }] },
    'limit string': { component: 'Chart', series: [pt(0)], limit: '80' },
    'bad projection': { component: 'Chart', series: [pt(0)], projection: { to: 'x', at: 'soon' } },
    'plan not list': { component: 'Chart', series: [pt(0)], plan: { t: '2026-12-01T00:00:00Z', v: 1 } },
    'plan value string': { component: 'Chart', series: [pt(0)], plan: [{ t: '2026-12-01T00:00:00Z', v: '1' }] },
    'many plan points': { component: 'Chart', series: [pt(0)], plan: Array.from({ length: LIMITS.chartPoints + 1 }, (_, i) => pt(i)) },
  };
  for (const [name, c] of Object.entries(bad)) assert.equal(one(c), null, name);
});

test('uiTree keeps a BarChart, each bar against its own max or the chart one', () => {
  const t = uiTree(body({ id: 'root', component: 'BarChart', max: 4, unit: '', bars: [
    { label: 'funcs', value: 4 },
    { label: 'branches', value: 13, max: 15, note: '2 error paths' },
    { label: 'none', value: 0, note: null },
  ] }));
  assert.equal(t.type, 'BarChart');
  assert.deepEqual(t.props, { bars: [
    { label: 'funcs', value: 4, max: 4 },
    { label: 'branches', value: 13, max: 15, note: '2 error paths' },
    { label: 'none', value: 0, max: 4 },
  ] });
});

test('uiTree refuses a malformed BarChart instead of clipping it, so the text shows', () => {
  const one = (c) => uiTree(body({ id: 'root', component: 'BarChart', ...c }));
  const bar = (b) => ({ bars: [{ label: 'x', value: 1, max: 2, ...b }] });
  const bad = {
    'no bars': {},
    'zero bars': { bars: [] },
    'many bars': { bars: Array.from({ length: LIMITS.bars + 1 }, () => ({ label: 'x', value: 1, max: 2 })) },
    'bar not object': { bars: [3] },
    'no label': bar({ label: undefined }),
    'label number': bar({ label: 1 }),
    'note object': bar({ note: {} }),
    'value string': bar({ value: '1' }),
    'value infinite': bar({ value: Infinity }),
    'value negative': bar({ value: -1 }),
    'value above max': bar({ value: 3 }),
    'above chart max': { max: 4, bars: [{ label: 'x', value: 5 }] },
    'no max': { bars: [{ label: 'x', value: 1 }] },
    'max zero': bar({ value: 0, max: 0 }),
    'bar max null': { max: 4, bars: [{ label: 'x', value: 1, max: null }] },
    'chart max string': { max: '4', bars: [{ label: 'x', value: 1 }] },
    'unit object': { unit: {}, ...bar({}) },
  };
  for (const [name, c] of Object.entries(bad)) assert.equal(one(c), null, name);
});

const inputs = body(
  { id: 'root', component: 'Column', children: ['prs', 'force', 'why', 'when', 'risk'] },
  { id: 'prs', component: 'ChoicePicker', label: 'PRs', variant: 'multipleSelection',
    options: [{ label: '#1 fix', value: '1' }, { label: '#2 docs', value: '2' }], value: ['1'] },
  { id: 'force', component: 'CheckBox', label: 'Skip optibot', value: false },
  { id: 'why', component: 'TextField', label: 'Note', value: '', placeholder: 'optional', variant: 'longText' },
  { id: 'when', component: 'DateTimeInput', label: 'After', value: '', enableDate: true, enableTime: true, min: '2026-12-01T00:00' },
  { id: 'risk', component: 'Slider', label: 'Risk', max: 10, value: 3, steps: 10 },
);

test('uiTree keeps the A2UI input components with their id and initial value', () => {
  const kids = uiTree(inputs).children;
  assert.deepEqual(kids.map((k) => k.type), ['ChoicePicker', 'CheckBox', 'TextField', 'DateTimeInput', 'Slider']);
  assert.deepEqual(kids[0].props, { id: 'prs', label: 'PRs', multi: true, options: [{ label: '#1 fix', value: '1' }, { label: '#2 docs', value: '2' }], value: ['1'] });
  assert.deepEqual(kids[1].props, { id: 'force', label: 'Skip optibot', value: false });
  assert.deepEqual(kids[2].props, { id: 'why', label: 'Note', value: '', variant: 'longText', placeholder: 'optional' });
  assert.deepEqual(kids[3].props, { id: 'when', label: 'After', value: '', type: 'datetime-local', min: '2026-12-01T00:00' });
  assert.deepEqual(kids[4].props, { id: 'risk', label: 'Risk', min: 0, max: 10, value: 3, step: 1 });
  assert.equal(hasInputs(inputs), true);
  assert.equal(hasInputs(body(text('root', 'hi'))), false);
});

test('uiTree refuses malformed or hostile inputs, so the text shows instead', () => {
  const one = (c) => uiTree(body({ id: 'root', ...c }));
  const opts = [{ label: 'A', value: 'a' }, { label: 'B', value: 'b' }];
  for (const c of [
    { component: 'CheckBox', label: 'x', value: 'yes' },
    { component: 'CheckBox', label: 'x', value: { '@path': '/x' } },
    { component: 'CheckBox', value: true },
    { component: 'ChoicePicker', options: [], value: [] },
    { component: 'ChoicePicker', options: [{ label: 'A', value: 'a' }, { label: 'B', value: 'a' }], value: [] },
    { component: 'ChoicePicker', options: opts, value: ['z'] },
    { component: 'ChoicePicker', options: opts, value: ['a', 'b'] },
    { component: 'ChoicePicker', options: opts, value: { '@path': '/x' } },
    { component: 'ChoicePicker', options: Array.from({ length: LIMITS.choiceOptions + 1 }, (_, i) => ({ label: `${i}`, value: `${i}` })), value: [] },
    { component: 'TextField', label: 'x', value: 'x'.repeat(LIMITS.inputText + 1) },
    { component: 'TextField', label: 'x', value: '', variant: 'date' },
    { component: 'DateTimeInput', value: '' },
    { component: 'DateTimeInput', value: '12/03/2026', enableDate: true },
    { component: 'Slider', value: 1 },
    { component: 'Slider', max: 10, value: 11 },
    { component: 'Slider', min: 5, max: 5, value: 5 },
  ]) assert.equal(one(c), null, JSON.stringify(c).slice(0, 80));
});

test('inputSummary lists answered values as label: value in body order', () => {
  assert.deepEqual(inputSummary(inputs, { risk: 7, prs: ['1', '2'], force: true, why: 'ship it', ghost: 1 }), [
    'PRs: #1 fix, #2 docs', 'Skip optibot: yes', 'Note: ship it', 'Risk: 7',
  ]);
  assert.deepEqual(inputSummary(inputs, null), []);
  assert.deepEqual(inputSummary(null, { force: true }), []);
});

test('uiTree keeps an attachment: image by name and refuses bad names', () => {
  const img = (url) => uiTree(body({ id: 'root', component: 'Image', url, description: 'bug' }));
  assert.deepEqual(img('attachment:shot-1.png').props, { attachment: 'shot-1.png', description: 'bug' });
  for (const u of ['attachment:', 'attachment:../x.png', 'attachment:a b.png', 'attachment:.x', 'attachment://x']) assert.equal(img(u), null, u);
  assert.equal(img('https://example.com/a.png').props.url, 'https://example.com/a.png');
});

test('uiTree keeps Tabs with each title and its child, and refuses bad tabs', () => {
  const tabs = (t, ...more) => uiTree(body({ id: 'root', component: 'Tabs', tabs: t }, ...more));
  const tree = tabs([{ title: 'Summary', child: 'a' }, { title: 'Logs', child: 'b' }], text('a', 'green'), text('b', 'no errors'));
  assert.deepEqual(tree.props, { titles: ['Summary', 'Logs'] });
  assert.deepEqual(tree.children.map((c) => c.props.text), ['green', 'no errors']);
  for (const bad of [[], undefined, [{ title: 'A' }], [{ child: 'a' }], [{ title: { '@path': '/t' }, child: 'a' }],
    Array.from({ length: LIMITS.tabs + 1 }, (_, i) => ({ title: `${i}`, child: 'a' }))]) {
    assert.equal(tabs(bad, text('a', 'x')), null, JSON.stringify(bad)?.slice(0, 60));
  }
  assert.equal(tabs([{ title: 'A', child: 'a' }, { title: 'B', child: 'a' }], text('a', 'x')), null, 'a child under two tabs');
});

test('uiTree keeps Badges and {text, state} Table cells, refusing unknown states', () => {
  const t = uiTree(body(
    { id: 'root', component: 'Column', children: ['b', 'i', 't'] },
    { id: 'b', component: 'Badge', text: 'CI green', state: 'ok' },
    { id: 'i', component: 'Badge', text: 'draft' },
    { id: 't', component: 'Table', columns: ['PR', 'CI'], rows: [['#1', { text: 'red', state: 'fail' }], [{ text: 2 }, null]] },
  ));
  assert.deepEqual(t.children.map((c) => c.props), [
    { text: 'CI green', state: 'ok' },
    { text: 'draft', state: 'info' },
    { columns: ['PR', 'CI'], rows: [['#1', { text: 'red', state: 'fail' }], ['2', '']] },
  ]);
  const one = (c) => uiTree(body({ id: 'root', ...c }));
  const bad = {
    'badge no text': { component: 'Badge', state: 'ok' },
    'badge bad state': { component: 'Badge', text: 'x', state: 'green' },
    'cell bad state': { component: 'Table', columns: ['a'], rows: [[{ text: 'x', state: 'green' }]] },
    'cell text object': { component: 'Table', columns: ['a'], rows: [[{ text: {} }]] },
  };
  for (const [name, c] of Object.entries(bad)) assert.equal(one(c), null, name);
});

test('uiTree keeps a PullRequest chip with its number from the link, refusing bad links or states', () => {
  const t = uiTree(body({ id: 'root', component: 'PullRequest', url: 'https://github.com/o/r/pull/45343?x=1',
    title: 'pin image', state: 'open', checks: 'fail', review: 'approved', note: 'waits on #45341' }));
  assert.deepEqual(t.props, { url: 'https://github.com/o/r/pull/45343?x=1', title: 'pin image', note: 'waits on #45341',
    number: '45343', state: 'open', checks: 'fail', review: 'approved' });
  assert.deepEqual(uiTree(body({ id: 'root', component: 'PullRequest', url: 'https://x.test/a', title: 't' })).props,
    { url: 'https://x.test/a', title: 't' });
  const one = (c) => uiTree(body({ id: 'root', component: 'PullRequest', url: 'https://x.test/pull/1', title: 't', ...c }));
  const bad = {
    'no url': { url: undefined }, 'js url': { url: 'javascript:alert(1)' }, 'no title': { title: undefined },
    'bad state': { state: 'green' }, 'bad checks': { checks: 'ok' }, 'bad review': { review: 'lgtm' }, 'note object': { note: {} },
  };
  for (const [name, c] of Object.entries(bad)) assert.equal(one(c), null, name);
});

test('uiTree keeps Code as plain or diff text, refusing other variants', () => {
  assert.deepEqual(uiTree(body({ id: 'root', component: 'Code', text: 'x' })).props, { text: 'x', variant: 'plain' });
  assert.deepEqual(uiTree(body({ id: 'root', component: 'Code', text: '-a\n+b', variant: 'diff' })).props, { text: '-a\n+b', variant: 'diff' });
  assert.equal(uiTree(body({ id: 'root', component: 'Code', text: 'x', variant: 'python' })), null);
  assert.equal(uiTree(body({ id: 'root', component: 'Code' })), null);
});

test('uiTree keeps Details as a summary over one child, closed unless open is true', () => {
  const t = uiTree(body({ id: 'root', component: 'Details', summary: 'Evidence', child: 'c' }, { id: 'c', component: 'Text', text: 'x' }));
  assert.deepEqual([t.props, t.children[0].type], [{ summary: 'Evidence', open: false }, 'Text']);
  const one = (c) => uiTree(body({ id: 'root', component: 'Details', summary: 's', child: 'c', ...c }, { id: 'c', component: 'Divider' }));
  assert.equal(one({ open: true }).props.open, true);
  for (const [name, c] of Object.entries({ 'no summary': { summary: undefined }, 'no child': { child: undefined }, 'open string': { open: 'yes' } })) {
    assert.equal(one(c), null, name);
  }
});
