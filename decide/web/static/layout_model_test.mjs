import test from 'node:test';
import assert from 'node:assert/strict';
import { normalizeLayout, clampWidth, LIMITS, layoutMode, railed, backSwipe } from './layout_model.js';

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

test('layoutMode picks a tier from the CSS width', () => {
  for (const [w, mode] of [[320, 'phone'], [639, 'phone'], [640, 'single'], [899, 'single'],
    [900, 'split'], [1099, 'split'], [1100, 'full'], [2560, 'full'], [NaN, 'phone']]) {
    assert.equal(layoutMode(w), mode, `width ${w}`);
  }
});

test('only the middle tiers show the slim rail', () => {
  assert.deepEqual(['phone', 'single', 'split', 'full'].filter(railed), ['single', 'split']);
});

test('backSwipe wants a mostly horizontal rightward drag from the left edge', () => {
  assert.equal(backSwipe(10, 120, 20), true);
  assert.equal(backSwipe(60, 120, 20), false, 'started away from the edge');
  assert.equal(backSwipe(10, 40, 0), false, 'too short');
  assert.equal(backSwipe(10, 120, 90), false, 'too vertical');
  assert.equal(backSwipe(10, -120, 0), false, 'leftward');
});
