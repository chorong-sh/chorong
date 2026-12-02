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
