import test from 'node:test';
import assert from 'node:assert/strict';
import { normalizeLayout, clampWidth, LIMITS } from './layout_model.js';

test('normalizeLayout keeps valid widths and flags, drops the rest', () => {
  assert.deepEqual(normalizeLayout(null), { navW: 0, listW: 0, hideNav: false, hideList: false });
  assert.deepEqual(normalizeLayout({ navW: 300, listW: 'x', hideNav: 1, hideList: true, extra: 1 }),
    { navW: 300, listW: 0, hideNav: true, hideList: true });
  assert.deepEqual(normalizeLayout({ navW: 5, listW: 99999 }),
    { navW: LIMITS.nav[0], listW: LIMITS.list[1], hideNav: false, hideList: false });
});

test('clampWidth keeps each pane inside its limits and rounds', () => {
  assert.equal(clampWidth('nav', 100), LIMITS.nav[0]);
  assert.equal(clampWidth('nav', 260.6), 261);
  assert.equal(clampWidth('list', 5000), LIMITS.list[1]);
  assert.equal(clampWidth('list', NaN), 0);
});
