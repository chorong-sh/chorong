// renderText turns message text into DOM: text, list and code blocks, with
// http(s) links as anchors. Nothing here can create an element from text.
import { el, linked } from './dom.js';
import { parseBlocks } from './text_render.js';

export function renderText(text) {
  const root = el('div', { class: 'text' });
  for (const b of parseBlocks(text)) {
    if (b.type === 'code') {
      root.append(el('pre', { class: 'code' }, el('code', { text: b.text })));
      continue;
    }
    if (b.type === 'list') {
      root.append(el('ul', { class: 'bullets' }, ...b.items.map((t) => el('li', {}, ...linked(t)))));
      continue;
    }
    root.append(el('p', { class: 'para' }, ...linked(b.text)));
  }
  return root;
}

