// An in-page viewer for attached images: a modal <dialog> over the
// window, Esc, a backdrop click or × to close, arrows to step through the
// thread's images. "Open original" is the only way to a new tab.
import { el } from './dom.js';

const ATTACHMENT_SRC = /^\/api\/v1\/attachments\/[0-9a-f]{64}$/;

// lightboxItems turns attachment links into {src, alt}, once each, in page
// order. Anything but decide's own attachment URL is skipped.
export function lightboxItems(anchors) {
  const seen = new Set();
  const out = [];
  for (const a of anchors) {
    const src = a.getAttribute('href');
    if (!ATTACHMENT_SRC.test(src ?? '') || seen.has(src)) continue;
    seen.add(src);
    out.push({ src, alt: a.querySelector('img')?.getAttribute('alt') ?? '' });
  }
  return out;
}

const STEP = { ArrowRight: 1, ArrowLeft: -1 };
export function stepIndex(key, i, n) {
  return n > 1 && key in STEP ? (i + STEP[key] + n) % n : null;
}

export const counterText = (i, n) => (n > 1 ? `${i + 1} / ${n}` : '');

// openLightbox shows items[index]; focus returns to opener on close.
export function openLightbox(items, index, opener) {
  let i = index;
  const img = el('img', { class: 'lightbox-img', alt: '' });
  const count = el('span', { class: 'lightbox-count' });
  const orig = el('a', { class: 'lightbox-orig', target: '_blank', rel: 'noopener', text: 'Open original' });
  const close = el('button', { type: 'button', class: 'lightbox-close', 'aria-label': 'Close image', text: '×' });
  const dlg = el('dialog', { class: 'lightbox', 'aria-label': 'Attached image' },
    el('figure', { class: 'lightbox-fig' }, img, el('figcaption', { class: 'lightbox-bar' }, count, orig)), close);
  const show = () => {
    img.src = items[i].src;
    img.alt = items[i].alt;
    orig.href = items[i].src;
    count.textContent = counterText(i, items.length);
  };
  close.addEventListener('click', () => dlg.close());
  // The dialog fills the window, so a click that lands on it, not on its
  // content, is a backdrop click.
  dlg.addEventListener('click', (e) => { if (e.target === dlg) dlg.close(); });
  dlg.addEventListener('keydown', (e) => {
    const j = stepIndex(e.key, i, items.length);
    if (j === null) return;
    e.preventDefault();
    i = j;
    show();
  });
  dlg.addEventListener('close', () => { dlg.remove(); opener?.focus?.(); });
  show();
  document.body.append(dlg);
  dlg.showModal();
  close.focus();
  return dlg;
}
