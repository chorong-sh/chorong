// A ⋮ button and the popover menu of actions it opens, placed under the
// button and right-aligned to it. Picking an action closes the menu first,
// so a sheet it opens returns focus to the ⋮ button.
import { icon } from './icons.js';
import { el, keyHint } from './dom.js';

// moreMenu returns [button, menu]; actions are { text, label, hint, run }.
export function moreMenu({ id, label, dataK, actions }) {
  const menu = el('div', { class: 'row-menu', id, popover: 'auto', role: 'menu' });
  for (const a of actions) {
    const b = el('button', { type: 'button', class: 'act', role: 'menuitem', 'aria-label': a.label }, a.text, keyHint(a.hint));
    b.addEventListener('click', () => { menu.hidePopover?.(); a.run(); });
    menu.append(b);
  }
  const more = el('button', {
    type: 'button', class: 'act row-more', 'aria-label': label, 'aria-haspopup': 'menu', popovertarget: id, 'data-k': dataK,
  }, icon('more'));
  menu.addEventListener('toggle', (e) => {
    if (e.newState !== 'open') return;
    const r = more.getBoundingClientRect();
    menu.style.top = `${r.bottom + 4}px`;
    menu.style.left = `${Math.max(8, r.right - menu.offsetWidth)}px`;
  });
  return [more, menu];
}
