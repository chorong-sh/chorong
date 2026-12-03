import test from 'node:test';
import assert from 'node:assert/strict';
import { menuPosition } from './more_menu.js';

const rect = (left, top, w = 24, h = 24) => ({ left, top, right: left + w, bottom: top + h });

test('menuPosition opens below the button, right-aligned to it', () => {
  assert.deepEqual(menuPosition(rect(500, 100), 200, 300, 1280, 800), { top: 128, left: 324 });
});

test('menuPosition flips above when there is no room below, and stays inside the window', () => {
  assert.deepEqual(menuPosition(rect(500, 700), 200, 300, 1280, 800), { top: 396, left: 324 });
  assert.deepEqual(menuPosition(rect(10, 100), 200, 300, 1280, 800).left, 8, 'clamped to the left edge');
  assert.deepEqual(menuPosition(rect(500, 300), 200, 700, 1280, 800), { top: 8, left: 324 }, 'too tall either way: pinned to the top');
});
