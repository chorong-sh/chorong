// Desktop pane layout: topbar toggles hide the sidebar and the list, and a
// handle on each pane's right edge resizes it (drag, arrow keys, double-click
// resets). Saved per browser.
import { el, btn } from './dom.js';
import { normalizeLayout, clampWidth, LIMITS } from './layout_model.js';

const KEY = 'layout';
const STEP = 16;
const PANES = { nav: 'sidebar', list: 'list' };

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
      layout[hideKey(name)] = !layout[hideKey(name)];
      apply();
      save();
    }, 'icon-btn pane-toggle', { 'aria-label': `Show ${label}`, title: `Show or hide the ${label}` });
    handles[name] = handle(name, label);
  }
  bar.prepend(toggles.nav, toggles.list);
  app.append(handles.nav, handles.list);

  function setWidth(name, px) {
    layout[name + 'W'] = clampWidth(name, px);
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
    h.addEventListener('dblclick', () => { layout[name + 'W'] = 0; apply(); save(); });
    return h;
  }

  function apply() {
    for (const name of Object.keys(PANES)) {
      const hidden = layout[hideKey(name)];
      const w = layout[name + 'W'];
      const v = hidden ? '0px' : w ? w + 'px' : '';
      if (v) app.style.setProperty(`--${name}-w`, v); else app.style.removeProperty(`--${name}-w`);
      app.toggleAttribute('data-hide-' + name, hidden);
      toggles[name].setAttribute('aria-pressed', String(!hidden));
      if (!hidden) handles[name].setAttribute('aria-valuenow', String(Math.round(w || pane(name).getBoundingClientRect().width)));
    }
  }
  apply();
}
