// The toast: one short message at a time, bottom left, gone after
// TOAST_MS. A bar along its bottom edge shrinks over the same time and
// both stop while the pointer or focus is on the toast.
import { el } from './dom.js';

export const TOAST_MS = 3000;

// createToastTimer counts TOAST_MS down to onExpire, with pause and
// resume keeping the time left. set, clear and now are injectable for tests.
export function createToastTimer({ onExpire, ms = TOAST_MS, now = Date.now, set = setTimeout, clear = clearTimeout }) {
  let id = 0;
  let left = 0;
  let since = 0;
  let running = false;
  const run = () => {
    since = now();
    running = true;
    id = set(() => { running = false; left = 0; onExpire(); }, left);
  };
  return {
    start() { clear(id); left = ms; run(); },
    pause() {
      if (!running) return;
      clear(id);
      running = false;
      left = Math.max(0, left - (now() - since));
    },
    resume() { if (!running && left > 0) run(); },
    remaining: () => (running ? Math.max(0, left - (now() - since)) : left),
  };
}

// createToast drives the #toast element: show(msg) replaces the message
// and restarts the timer and the bar.
export function createToast(node) {
  const timer = createToastTimer({ onExpire: () => { node.hidden = true; } });
  let hover = false;
  let focus = false;
  const sync = () => {
    const hold = hover || focus;
    node.classList.toggle('paused', hold);
    if (hold) timer.pause(); else timer.resume();
  };
  node.addEventListener('mouseenter', () => { hover = true; sync(); });
  node.addEventListener('mouseleave', () => { hover = false; sync(); });
  node.addEventListener('focusin', () => { focus = true; sync(); });
  node.addEventListener('focusout', () => { focus = false; sync(); });
  return function show(msg) {
    const bar = el('span', { class: 'toast-bar', 'aria-hidden': 'true' });
    bar.style.animationDuration = TOAST_MS + 'ms';
    node.replaceChildren(el('span', { class: 'toast-text', text: msg }), bar);
    node.hidden = false;
    timer.start();
    sync();
  };
}
