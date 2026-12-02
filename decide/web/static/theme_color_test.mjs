import test from 'node:test';
import assert from 'node:assert/strict';
import { syncThemeColor } from './dom.js';

const meta = () => ({ attrs: {}, setAttribute(k, v) { this.attrs[k] = v; } });

test('syncThemeColor paints every theme-color meta with the page background', () => {
  const metas = [meta(), meta()];
  const doc = { body: {}, querySelectorAll: (sel) => (sel === 'meta[name="theme-color"]' ? metas : []) };
  syncThemeColor(doc, { getComputedStyle: () => ({ backgroundColor: 'rgb(28, 28, 31)' }) });
  assert.deepEqual(metas.map((m) => m.attrs.content), ['rgb(28, 28, 31)', 'rgb(28, 28, 31)']);
});

test('syncThemeColor leaves the metas alone when the background is unknown or transparent', () => {
  const metas = [meta()];
  const doc = { body: {}, querySelectorAll: () => metas };
  syncThemeColor(doc, { getComputedStyle: () => ({ backgroundColor: 'rgba(0, 0, 0, 0)' }) });
  syncThemeColor(doc, {});
  assert.equal(metas[0].attrs.content, undefined);
});
