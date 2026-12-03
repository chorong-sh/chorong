// Desktop pane layout: topbar toggles hide the sidebar and the list, and a
// handle on each pane's right edge resizes it (drag, arrow keys, double-click
// resets). Saved per browser. The split tier resizes only the list, from its
// own saved width. Below the full layout the sidebar toggle opens
// the sidebar over the content instead: a drawer on the phone, the slim rail
// at full width on the middle tiers.
import { el, btn } from './dom.js';
import { normalizeLayout, clampWidth, LIMITS, layoutMode, drawerMode, backSwipe, keyboardInset, widthKey, railed, TIERS } from './layout_model.js';

const KEY = 'layout';
const STEP = 16;
const PANES = { nav: 'sidebar', list: 'list' };
// A hidden sidebar on the full layout keeps the middle tiers' rail width.
const RAIL_W = '4rem';

function load() {
  try { return normalizeLayout(JSON.parse(localStorage.getItem(KEY))); } catch { return normalizeLayout(null); }
}

export function createLayout(app, bar) {
  const layout = load();
  const save = () => { try { localStorage.setItem(KEY, JSON.stringify(layout)); } catch { /* private mode */ } };
  const hideKey = (pane) => (pane === 'nav' ? 'hideNav' : 'hideList');
  const pane = (name) => app.querySelector('.' + name);

  const toggles = {};
  const handles = {};
  for (const [name, label] of Object.entries(PANES)) {
    toggles[name] = btn(name === 'nav' ? '◧' : '◫', () => {
      if (name === 'nav' && drawerMode(layoutMode(innerWidth))) { setRail(!app.hasAttribute('data-rail-open')); return; }
      layout[hideKey(name)] = !layout[hideKey(name)];
      apply();
      save();
    }, 'icon-btn pane-toggle', { 'data-pane': name, 'aria-label': `Show ${label}`, title: `Show or hide the ${label}` });
    handles[name] = handle(name, label);
  }
  bar.prepend(toggles.nav, toggles.list);
  app.append(handles.nav, handles.list);

  const setRail = (open) => {
    app.toggleAttribute('data-rail-open', open);
    toggles.nav.setAttribute('aria-expanded', String(open));
  };
  // The open rail closes once something in it is picked, on Escape, and on a
  // press anywhere else.
  pane('nav').addEventListener('click', (e) => { if (e.target.closest('a, .channel')) setRail(false); });
  document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && app.hasAttribute('data-rail-open')) setRail(false); });
  document.addEventListener('pointerdown', (e) => {
    if (app.hasAttribute('data-rail-open') && !e.target.closest('.nav, .pane-toggle, [popover]')) setRail(false);
  });

  // While the on-screen keyboard is up, the bottom tab bar steps aside and
  // the reply box sits on the keyboard.
  const vv = globalThis.visualViewport;
  const onViewport = () => app.toggleAttribute('data-kb', keyboardInset(innerHeight, vv.height, vv.offsetTop) > 0);
  vv?.addEventListener('resize', onViewport);
  vv?.addEventListener('scroll', onViewport);

  // A home-screen app has no browser edge swipe, so a one-pane thread takes
  // its own: swiping in from the left edge presses the thread's back link.
  const main = pane('detail');
  const standalone = () => navigator.standalone === true || matchMedia('(display-mode: standalone)').matches;
  let swipe = null;
  main.addEventListener('touchstart', (e) => {
    const t = e.touches[0];
    swipe = e.touches.length === 1 && standalone() ? { x0: t.clientX - main.getBoundingClientRect().left, x: t.clientX, y: t.clientY } : null;
  }, { passive: true });
  main.addEventListener('touchend', (e) => {
    const t = e.changedTouches[0];
    const mode = layoutMode(innerWidth);
    if (swipe && (mode === 'phone' || mode === 'single') && backSwipe(swipe.x0, t.clientX - swipe.x, t.clientY - swipe.y)) {
      main.querySelector('.thread-head .back')?.click();
    }
    swipe = null;
  });

  const key = (name) => widthKey(name, layoutMode(innerWidth));
  function setWidth(name, px) {
    layout[key(name)] = clampWidth(name, px);
    apply();
  }

  function handle(name, label) {
    const [min, max] = LIMITS[name];
    const h = el('div', { class: 'pane-handle', 'data-pane': name, role: 'separator', tabindex: '0',
      'aria-orientation': 'vertical', 'aria-label': `Resize ${label}`, 'aria-valuemin': String(min), 'aria-valuemax': String(max) });
    h.addEventListener('pointerdown', (e) => {
      if (e.button !== 0) return;
      e.preventDefault();
      h.setPointerCapture(e.pointerId);
      const left = pane(name).getBoundingClientRect().left;
      const move = (ev) => setWidth(name, ev.clientX - left);
      h.addEventListener('pointermove', move);
      h.addEventListener('lostpointercapture', () => {
        h.removeEventListener('pointermove', move);
        app.removeAttribute('data-resizing');
        save();
      }, { once: true });
      app.setAttribute('data-resizing', '');
    });
    h.addEventListener('keydown', (e) => {
      const d = { ArrowLeft: -STEP, ArrowRight: STEP }[e.key];
      if (!d) return;
      e.preventDefault();
      setWidth(name, pane(name).getBoundingClientRect().width + d);
      save();
    });
    h.addEventListener('dblclick', () => { layout[key(name)] = 0; apply(); save(); });
    return h;
  }

  function apply() {
    const mode = layoutMode(innerWidth);
    app.toggleAttribute('data-rail', railed(mode, layout.hideNav));
    if (layout.splitListW) app.style.setProperty('--split-list-w', layout.splitListW + 'px'); else app.style.removeProperty('--split-list-w');
    for (const name of Object.keys(PANES)) {
      const hidden = layout[hideKey(name)];
      const w = layout[name + 'W'];
      const v = hidden ? (name === 'nav' ? RAIL_W : '0px') : w ? w + 'px' : '';
      if (v) app.style.setProperty(`--${name}-w`, v); else app.style.removeProperty(`--${name}-w`);
      app.toggleAttribute('data-hide-' + name, hidden);
      toggles[name].setAttribute('aria-pressed', String(!hidden));
      if (!hidden) handles[name].setAttribute('aria-valuenow', String(Math.round(layout[key(name)] || pane(name).getBoundingClientRect().width)));
    }
  }
  for (const [min] of TIERS) matchMedia(`(min-width: ${min}px)`).addEventListener('change', apply);
  apply();
}
