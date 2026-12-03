import test from 'node:test';
import assert from 'node:assert/strict';
import { normalizeLayout, clampWidth, LIMITS, layoutMode, railed, backSwipe, keyboardInset, drawerMode, widthKey } from './layout_model.js';

test('normalizeLayout keeps valid widths and flags, drops the rest', () => {
  assert.deepEqual(normalizeLayout(null), { navW: 0, listW: 0, splitListW: 0, hideNav: false, hideList: false });
  assert.deepEqual(normalizeLayout({ navW: 300, listW: 'x', splitListW: 320, hideNav: 1, hideList: true, extra: 1 }),
    { navW: 300, listW: 0, splitListW: 320, hideNav: true, hideList: true });
  assert.deepEqual(normalizeLayout({ navW: 5, listW: 99999, splitListW: -3 }),
    { navW: LIMITS.nav[0], listW: LIMITS.list[1], splitListW: 0, hideNav: false, hideList: false });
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

test('the middle tiers show the slim rail, and the full layout does while its sidebar is hidden', () => {
  assert.deepEqual(['phone', 'single', 'split', 'full'].filter((m) => railed(m)), ['single', 'split']);
  assert.deepEqual(['phone', 'single', 'split', 'full'].filter((m) => railed(m, true)), ['single', 'split', 'full']);
});

test('backSwipe wants a mostly horizontal rightward drag from the left edge', () => {
  assert.equal(backSwipe(10, 120, 20), true);
  assert.equal(backSwipe(60, 120, 20), false, 'started away from the edge');
  assert.equal(backSwipe(10, 40, 0), false, 'too short');
  assert.equal(backSwipe(10, 120, 90), false, 'too vertical');
  assert.equal(backSwipe(10, -120, 0), false, 'leftward');
});

test('keyboardInset is the height the on-screen keyboard covers, 0 when it is closed', () => {
  assert.equal(keyboardInset(844, 844, 0), 0);
  assert.equal(keyboardInset(844, 508, 0), 336);
  assert.equal(keyboardInset(844, 508, 20), 316, 'a scrolled visual viewport covers less');
  assert.equal(keyboardInset(844, 800, 0), 0, 'a small change is the URL bar, not a keyboard');
  assert.equal(keyboardInset(844, NaN, 0), 0);
});

test('the sidebar toggle opens a drawer on the phone and the rail on the middle tiers', () => {
  assert.deepEqual(['phone', 'single', 'split', 'full'].filter(drawerMode), ['phone', 'single', 'split']);
});

test('widthKey keeps the split tier list width apart from the full layout', () => {
  assert.equal(widthKey('list', 'split'), 'splitListW');
  assert.equal(widthKey('list', 'full'), 'listW');
  assert.equal(widthKey('nav', 'full'), 'navW');
  assert.equal(widthKey('nav', 'split'), 'navW');
});
