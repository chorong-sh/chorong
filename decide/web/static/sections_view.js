// Sidebar channels: one per sending agent, grouped into sections the user
// names. The layout is kept per browser. Picking a channel narrows the
// inbox list to that agent. All text is set with textContent.
import { el, btn } from './dom.js';
import {
  OTHER, channelList, layoutSections, normalizeConfig, addSection, renameSection, removeSection,
  toggleCollapsed, moveChannel, initials, hue, hideChannel, unhideChannel, splitHidden, setPrefix, inlineOutcome,
} from './sections_model.js';

const KEY = 'sections';
function loadConfig() {
  try { return normalizeConfig(JSON.parse(localStorage.getItem(KEY) ?? 'null')); } catch { return normalizeConfig(null); }
}
function saveConfig(cfg) {
  try { localStorage.setItem(KEY, JSON.stringify(cfg)); } catch { /* private mode: layout lasts this tab only */ }
}

// channelCounts is the need-you badge, then the FYI count in gray; a zero
// shows nothing.
export const channelCounts = (c) => [
  c.needs && el('span', { class: 'channel-count', text: String(c.needs), 'aria-label': `${c.needs} need you` }),
  c.fyi && el('span', { class: 'channel-fyi muted', text: String(c.fyi), 'aria-label': `${c.fyi} FYI` }),
].filter(Boolean);

let menuSeq = 0;
// menuButton builds a ⋮ button with a popover menu of [{label, run}].
function menuButton(label, entries) {
  const id = `side-menu-${++menuSeq}`;
  const menu = el('div', { class: 'side-menu', id, popover: 'auto', role: 'menu' },
    ...entries.map((e) => btn(e.label, () => { menu.hidePopover?.(); e.run(); }, 'act', { role: 'menuitem' })));
  const b = el('button', { type: 'button', class: 'side-more', 'aria-label': label, 'aria-haspopup': 'menu', popovertarget: id }, '⋮');
  menu.addEventListener('toggle', (e) => { if (e.newState === 'open') placeNear(menu, b); });
  return el('span', { class: 'side-more-wrap' }, b, menu);
}

// placeNear puts a fixed popover under anchor, inside the window.
function placeNear(pop, anchor) {
  const r = anchor.getBoundingClientRect();
  pop.style.top = `${r.bottom + 4}px`;
  pop.style.left = `${Math.max(8, Math.min(r.left, window.innerWidth - pop.offsetWidth - 8))}px`;
}

export function createSectionsView({ onOpen, current = () => '' }) {
  const root = el('div', { class: 'channels', 'aria-label': 'Channels' });
  let cfg = loadConfig();
  let state = null;
  let showHidden = false;
  // editing is the inline name field shown in place of a control:
  // {kind: 'new'}, {kind: 'rename', id} or {kind: 'new-for', channel}.
  let editing = null;
  const update = (next) => { cfg = next; saveConfig(cfg); render(); };
  const edit = (e) => { editing = e; render(); };

  // inlineField is a name field that Enter or leaving saves and Esc or
  // leaving it empty cancels; either way it goes back to the control.
  function inlineField({ value = '', label, onSave }) {
    const input = el('input', { type: 'text', class: 'section-input', 'aria-label': label, placeholder: 'Section name', maxlength: '60', value });
    let done = false;
    const finish = (how) => {
      if (done || !how) return;
      done = true;
      editing = null;
      if (how === 'save') onSave(input.value.trim()); else render();
    };
    input.addEventListener('keydown', (e) => {
      const how = inlineOutcome(e.key, input.value);
      if (!how) return;
      e.preventDefault();
      finish(how);
    });
    input.addEventListener('blur', () => finish(inlineOutcome('blur', input.value)));
    return input;
  }

  // openRule edits a section's auto-add prefix in a small popover.
  function openRule(anchor, sec) {
    const input = el('input', { type: 'text', class: 'section-input', 'aria-label': `Auto-add channels to ${sec.name} that start with`,
      placeholder: 'e.g. [W]', maxlength: '60', value: sec.prefix ?? '' });
    const pop = el('div', { class: 'side-menu side-pop', popover: 'auto', role: 'dialog', 'aria-label': `Auto-add rule for ${sec.name}` },
      el('span', { class: 'side-pop-label', text: 'Auto-add channels starting with' }), input,
      el('span', { class: 'side-pop-hint muted', text: 'Enter saves · Esc cancels · empty clears' }));
    input.addEventListener('keydown', (e) => {
      if (e.key !== 'Enter') return;
      e.preventDefault();
      pop.hidePopover();
      update(setPrefix(cfg, sec.id, input.value));
    });
    pop.addEventListener('toggle', (e) => { if (e.newState !== 'open') { pop.remove(); anchor.focus(); } });
    document.body.append(pop);
    pop.showPopover();
    placeNear(pop, anchor);
    input.focus();
  }

  function channelButton(c) {
    const open = btn('', () => onOpen(c.name), 'channel', {
      'aria-current': current() === c.name ? 'true' : false, title: c.name,
    });
    open.append(
      el('span', { class: 'avatar', 'data-hue': String(hue(c.name)), 'aria-hidden': 'true', text: initials(c.name) }),
      el('span', { class: 'channel-name', text: c.name }),
      ...channelCounts(c));
    return open;
  }

  function channelRow(c, sections) {
    const targets = [...cfg.sections.map((s) => ({ id: s.id, name: s.name })), { id: OTHER, name: 'Other' }];
    const here = sections.find((s) => s.channels.some((x) => x.name === c.name))?.id;
    const moves = targets.filter((t) => t.id !== here)
      .map((t) => ({ label: `Move to ${t.name}`, run: () => update(moveChannel(cfg, c.name, t.id)) }));
    moves.push({ label: 'Move to a new section…', run: () => edit({ kind: 'new-for', channel: c.name }) });
    moves.push({ label: 'Hide channel', run: () => update(hideChannel(cfg, c.name, c.latest)) });
    return el('li', { class: 'channel-row' }, channelButton(c), menuButton(`Channel ${c.name} actions`, moves));
  }

  function hiddenBlock(hidden) {
    if (!hidden.length) return [];
    const toggle = btn(`${showHidden ? '▾' : '▸'} ${hidden.length} hidden`, () => { showHidden = !showHidden; render(); }, 'section-toggle hidden-toggle', {
      'aria-expanded': String(showHidden),
    });
    const rows = showHidden ? [el('ul', {}, ...hidden.map((c) => el('li', { class: 'channel-row hidden-channel' }, channelButton(c),
      menuButton(`Channel ${c.name} actions`, [{ label: 'Unhide', run: () => update(unhideChannel(cfg, c.name)) }]))))] : [];
    return [el('section', { class: 'side-section', 'aria-label': 'Hidden channels' }, el('div', { class: 'section-head' }, toggle), ...rows)];
  }

  function sectionBlock(s, sections) {
    const renaming = editing?.kind === 'rename' && editing.id === s.id;
    const head = el('div', { class: 'section-head' }, renaming
      ? inlineField({ value: s.name, label: `Rename section ${s.name}`, onSave: (n) => update(renameSection(cfg, s.id, n)) })
      : btn(`${s.collapsed ? '▸' : '▾'} ${s.name}${s.collapsed && s.channels.length ? ` · ${s.channels.length}` : ''}`, () => update(toggleCollapsed(cfg, s.id)), 'section-toggle', {
        'aria-expanded': String(!s.collapsed),
      }));
    if (s.id !== OTHER && !renaming) {
      const more = menuButton(`Edit section ${s.name}`, [
        { label: 'Rename', run: () => edit({ kind: 'rename', id: s.id }) },
        { label: 'Auto-add rule…', run: () => openRule(more.querySelector('.side-more'), s) },
        { label: 'Delete section', run: () => update(removeSection(cfg, s.id)) },
      ]);
      head.append(more);
    }
    const list = s.collapsed ? [] : [el('ul', {}, ...s.channels.map((c) => channelRow(c, sections)))];
    return el('section', { class: 'side-section', 'aria-label': s.name }, head, ...list);
  }

  function render() {
    if (!state) return;
    const { visible, hidden } = splitHidden(channelList(state.items), cfg);
    const sections = layoutSections(visible, cfg);
    root.replaceChildren(...sections.map((s) => sectionBlock(s, sections)),
      newSectionControl(),
      ...hiddenBlock(hidden));
    root.querySelector('.section-input')?.focus();
  }

  // newSectionControl is "+ New section", or its inline name field.
  function newSectionControl() {
    if (editing?.kind !== 'new' && editing?.kind !== 'new-for') return btn('+ New section', () => edit({ kind: 'new' }), 'add-section');
    const channel = editing.channel;
    return inlineField({ label: channel ? `New section for ${channel}` : 'New section name', onSave: (n) => {
      const next = addSection(cfg, n);
      update(channel ? moveChannel(next, channel, next.sections.at(-1).id) : next);
    } });
  }

  return {
    root,
    render(s) { state = s; render(); },
  };
}
