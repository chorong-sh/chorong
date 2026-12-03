// A ⋮ button and the popover menu of actions it opens, placed under the
// button and right-aligned to it, or above it when there is no room below.
// Picking an action closes the menu first, so a sheet it opens returns
// focus to the ⋮ button.
import { el, keyHint } from './dom.js';
import { icon } from './icons.js';

// SEP in an action list draws a separator between groups.
export const SEP = '-';

// menuPosition places a menu of size w×h for a button at rect r in a
// vw×vh window: below and right-aligned, flipped above when it does not
// fit below, and kept 8px inside the window.
export function menuPosition(r, w, h, vw, vh) {
  const left = Math.max(8, Math.min(r.right - w, vw - 8 - w));
  let top = r.bottom + 4;
  if (top + h > vh - 8) top = r.top - 4 - h >= 8 ? r.top - 4 - h : 8;
  return { top, left };
}

// moreMenu returns [button, menu]; actions are { text, label, hint, run } or SEP.
export function moreMenu({ id, label, dataK, actions }) {
  const menu = el('div', { class: 'row-menu', id, popover: 'auto', role: 'menu' });
  for (const a of actions) {
    if (a === SEP) { menu.append(el('hr', { class: 'menu-sep', role: 'separator' })); continue; }
    const b = el('button', { type: 'button', class: 'act', role: 'menuitem', 'aria-label': a.label }, a.text, keyHint(a.hint));
    b.addEventListener('click', () => { menu.hidePopover?.(); a.run(); });
    menu.append(b);
  }
  const more = el('button', {
    type: 'button', class: 'act row-more', 'aria-label': label, 'aria-haspopup': 'menu', popovertarget: id, 'data-k': dataK,
  }, icon('more'));
  menu.addEventListener('toggle', (e) => {
    if (e.newState !== 'open') return;
    const { top, left } = menuPosition(more.getBoundingClientRect(), menu.offsetWidth, menu.offsetHeight, window.innerWidth, window.innerHeight);
    menu.style.top = `${top}px`;
    menu.style.left = `${left}px`;
  });
  return [more, menu];
}
