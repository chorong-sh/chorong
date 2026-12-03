import test from 'node:test';
import assert from 'node:assert/strict';
import { ICONS, icon } from './icons.js';

test('every icon is a list of plain SVG path data', () => {
  assert.ok(Object.keys(ICONS).length >= 6);
  for (const [name, paths] of Object.entries(ICONS)) {
    assert.ok(Array.isArray(paths) && paths.length, name);
    for (const d of paths) assert.match(d, /^M[MmLlHhVvCcSsQqAaZz0-9 .,-]+$/, name);
  }
});

test('icon builds an aria-hidden stroke SVG with one path per entry', () => {
  const made = [];
  const node = (tag) => { const n = { tag, attrs: {}, kids: [], setAttribute(k, v) { this.attrs[k] = v; }, append(...k) { this.kids.push(...k); } }; made.push(n); return n; };
  globalThis.document = { createElementNS: (ns, tag) => { assert.equal(ns, 'http://www.w3.org/2000/svg'); return node(tag); } };
  const svg = icon('gear');
  assert.equal(svg.tag, 'svg');
  assert.equal(svg.attrs['aria-hidden'], 'true');
  assert.equal(svg.attrs.stroke, 'currentColor');
  assert.equal(svg.attrs.fill, 'none');
  assert.equal(svg.attrs.class, 'icon icon-gear');
  assert.equal(svg.kids.length, ICONS.gear.length);
  assert.deepEqual(svg.kids.map((p) => p.attrs.d), ICONS.gear);
  assert.throws(() => icon('nope'), /unknown icon "nope"/);
  delete globalThis.document;
});
