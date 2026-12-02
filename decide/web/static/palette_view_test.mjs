import test from 'node:test';
import assert from 'node:assert/strict';

class FakeEl {
  constructor(tag) { this.tagName = tag.toUpperCase(); this.children = []; this.attrs = {}; this.textContent = ''; this.on = {}; this.value = ''; }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  removeAttribute(k) { delete this.attrs[k]; }
  addEventListener(t, fn) { this.on[t] = fn; }
  append(...nodes) { for (const n of nodes) if (n !== '' && n != null) this.children.push(typeof n === 'string' ? { textContent: n, tagName: '#TEXT' } : n); }
  replaceChildren(...nodes) { this.children = []; this.append(...nodes); }
  walk(fn) { fn(this); for (const c of this.children) if (c.walk) c.walk(fn); else fn(c); }
  showModal() { this.open = true; }
  close() { this.open = false; }
  remove() {}
  focus() {}
  scrollIntoView() {}
}
const find = (root, pred) => { const out = []; root.walk((n) => { if (n.attrs && pred(n)) out.push(n); }); return out; };

test('the palette filters as I type and runs the picked command', async () => {
  const prev = globalThis.document;
  const body = new FakeEl('body');
  globalThis.document = { createElement: (t) => new FakeEl(t), createTextNode: (t) => ({ textContent: String(t), tagName: '#TEXT' }), body };
  try {
    const { openPalette } = await import('./palette_view.js');
    const ran = [];
    const cmds = [
      { id: 'item:archive', label: 'Archive', group: 'D-1', hint: 'e' },
      { id: 'item:snooze', label: 'Snooze', group: 'D-1', hint: 's' },
      { id: 'view:settings', label: 'Settings', group: 'Views', hint: '' },
    ];
    const dlg = openPalette({ commands: cmds, run: (c) => ran.push(c.id) });
    assert.equal(dlg.open, true);
    const options = () => find(dlg, (n) => n.attrs.role === 'option');
    assert.equal(options().length, 3);
    assert.equal(options()[0].attrs['aria-selected'], 'true');
    assert.equal(find(options()[0], (n) => (n.attrs.class ?? '').includes('key-hint')).length, 1, 'hints use the shared hint chip, which the setting hides');
    const [input] = find(dlg, (n) => n.tagName === 'INPUT');
    input.value = 'set';
    input.on.input();
    assert.deepEqual(options().map((o) => o.attrs['data-id']), ['view:settings']);
    input.value = '';
    input.on.input();
    input.on.keydown({ key: 'ArrowDown', preventDefault() {} });
    assert.equal(options()[1].attrs['aria-selected'], 'true');
    input.on.keydown({ key: 'Enter', preventDefault() {} });
    assert.deepEqual(ran, ['item:snooze']);
    assert.equal(dlg.open, false);
  } finally { globalThis.document = prev; }
});
