import test from 'node:test';
import assert from 'node:assert/strict';
import { uiTree, LIMITS } from './ui_model.js';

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
