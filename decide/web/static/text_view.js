import { el } from './dom.js';
import { parseBlocks, inline } from './text_render.js';

// renderText turns message text into DOM for a small Markdown subset:
// paragraphs, small headings, lists, quotes, code, bold, italic and http(s)
// links. Text only ever becomes text nodes; nothing is parsed as HTML.
const INLINE_TAG = { strong: 'strong', em: 'em' };
const inlineDom = (nodes) => nodes.map((n) => {
  if (n.type === 'link') return el('a', { href: n.href, target: '_blank', rel: 'noopener noreferrer', text: n.text });
  if (n.type === 'code') return el('code', { class: 'inline-code', text: n.text });
  if (INLINE_TAG[n.type]) return el(INLINE_TAG[n.type], {}, ...inlineDom(n.children));
  return document.createTextNode(n.text);
});
const rich = (text) => inlineDom(inline(text));

function block(b) {
  if (b.type === 'code') return el('pre', { class: 'code' }, el('code', { text: b.text }));
  if (b.type === 'list') return el(b.ordered ? 'ol' : 'ul', { class: 'bullets' }, ...b.items.map((t) => el('li', {}, ...rich(t))));
  if (b.type === 'heading') return el('p', { class: `md-h md-h${b.level}`, role: 'heading', 'aria-level': String(b.level + 2) }, ...rich(b.text));
  if (b.type === 'quote') return el('blockquote', { class: 'md-quote' }, ...rich(b.text));
  return el('p', { class: 'para' }, ...rich(b.text));
}

export function renderText(text) {
  const root = el('div', { class: 'text' });
  try {
    root.append(...parseBlocks(text).map(block));
  } catch {
    root.replaceChildren(el('p', { class: 'para', text: String(text ?? '') }));
  }
  return root;
}
