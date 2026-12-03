import { linkify } from './text_render.js';

// Tiny DOM builder. Text always goes through textContent, never HTML.
export const el = (tag, attrs = {}, ...kids) => {
  const n = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (k === 'text') n.textContent = v;
    else if (v === true) n.setAttribute(k, '');
    else if (v !== false && v != null) n.setAttribute(k, v);
  }
  n.append(...kids);
  return n;
};

// btn builds a type=button button with a click handler.
export const btn = (text, fn, cls = '', attrs = {}) => {
  const b = el('button', { type: 'button', text, class: cls, ...attrs });
  b.addEventListener('click', fn);
  return b;
};

// keyHint builds a desktop-only key hint badge, or '' when unbound.
// autosize fits a textarea to its text, up to 40% of the window. A hidden
// box measures 0, so it drops back to its CSS height instead.
export function autosize(ta) {
  ta.style.height = 'auto';
  if (!ta.scrollHeight) { ta.style.height = ''; return; }
  const border = (ta.offsetHeight - ta.clientHeight) || 0;
  ta.style.height = Math.min(ta.scrollHeight + border, (globalThis.innerHeight ?? Infinity) * 0.4) + 'px';
}

export const keyHint = (text) => (text ? el('kbd', { class: 'key-hint', text, 'aria-hidden': 'true' }) : '');

// linked turns text into text nodes with http(s) links as anchors.
export const linked = (text) => linkify(text).map((s) => (s.type === 'link'
  ? el('a', { href: s.href, target: '_blank', rel: 'noopener noreferrer', text: s.text })
  : document.createTextNode(s.text)));

// syncThemeColor sets the browser's title bar color to the page's own
// background, so a theme or style picked in Settings wins over the OS
// scheme the static metas follow.
export function syncThemeColor(doc = document, view = globalThis) {
  const bg = view.getComputedStyle?.(doc.body ?? doc.documentElement)?.backgroundColor;
  if (!bg || bg === 'transparent' || bg === 'rgba(0, 0, 0, 0)') return;
  for (const m of doc.querySelectorAll('meta[name="theme-color"]')) m.setAttribute('content', bg);
}
