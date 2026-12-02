import test from 'node:test';
import assert from 'node:assert/strict';

class FakeEl {
  constructor(tag) { this.tagName = tag.toUpperCase(); this.attrs = {}; this.children = []; this.on = {}; this.checked = false; }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  append(...nodes) { for (const n of nodes) if (n !== '' && n != null) this.children.push(n); }
  addEventListener(type, fn) { this.on[type] = fn; }
}

test('the shortcut hints checkbox shows the setting and saves a change', async () => {
  const prev = globalThis.document;
  globalThis.document = { createElement: (t) => new FakeEl(t), createTextNode: (t) => ({ textContent: String(t) }) };
  try {
    const { checkRow } = await import('./settings_view.js');
    let saved = null;
    const row = checkRow('key-hints', 'Show shortcut hints', () => true, (on) => { saved = on; });
    const [box] = row.children;
    assert.deepEqual([row.tagName, row.attrs.for, box.attrs.type, box.attrs.id], ['LABEL', 'key-hints', 'checkbox', 'key-hints']);
    assert.equal(box.checked, true);
    box.checked = false;
    box.on.change();
    assert.equal(saved, false);
  } finally { globalThis.document = prev; }
});
