// Sidebar channels: one per sending agent, grouped into sections the user
// names. The layout is kept per browser. Picking a channel narrows the
// inbox list to that agent. Sections and channels reorder by native drag
// and drop, or by Move up/down in their ⋮ menu. All text is set with
// textContent.
import { el, btn } from './dom.js';
import {
  OTHER, channelList, layoutSections, normalizeConfig, addSection, renameSection, removeSection,
  toggleCollapsed, moveChannel, reorderSection, initials, hue, hideChannel, unhideChannel, splitHidden, setPrefix, inlineOutcome,
} from './sections_model.js';
import { keepsSettled } from './inbox_model.js';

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

export function createSectionsView({ onOpen, onMessage, current = () => '' }) {
  const root = el('div', { class: 'channels', 'aria-label': 'Channels' });
  let cfg = loadConfig();
  let state = null;
  let showHidden = false;
  // editing is the inline name field shown in place of a control:
  // {kind: 'new'}, {kind: 'rename', id} or {kind: 'new-for', channel}.
  let editing = null;
  // drag is {kind: 'section', id} or {kind: 'channel', name} while a drag
  // is in flight; a render then waits for dragend so the source survives.
  let drag = null;
  let stale = false;
  let laid = [];
  // refocus is a selector to focus after the next render.
  let refocus = '';
  const update = (next) => { cfg = next; saveConfig(cfg); render(); };
  const names = (id) => laid.find((s) => s.id === id)?.channels.map((c) => c.name) ?? [];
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

  // stepper gives Move up / Move down entries that put item at i±1 of n.
  function stepper(i, n, move) {
    return [
      ...(i > 0 ? [{ label: 'Move up', run: () => move(i - 1) }] : []),
      ...(i >= 0 && i < n - 1 ? [{ label: 'Move down', run: () => move(i + 1) }] : []),
    ];
  }

  const clearMarks = () => root.querySelectorAll('.drop-before, .drop-after, .drop-into')
    .forEach((n) => n.classList.remove('drop-before', 'drop-after', 'drop-into'));

  function draggable(handle, what, dim) {
    handle.draggable = true;
    handle.addEventListener('dragstart', (e) => {
      drag = what;
      e.dataTransfer.effectAllowed = 'move';
      e.dataTransfer.setData('text/plain', what.id ?? what.name);
      dim.classList.add('dragging');
    });
    handle.addEventListener('dragend', () => {
      drag = null;
      clearMarks();
      dim.classList.remove('dragging');
      if (stale) { stale = false; render(); }
    });
  }

  const below = (e, node) => { const r = node.getBoundingClientRect(); return e.clientY > r.top + r.height / 2; };

  // dropAt is where the drag over e would land: the node to mark, its
  // mark, and the config it makes; null where a drop changes nothing.
  function dropAt(e) {
    const sec = e.target.closest?.('.side-section[data-id]');
    if (!drag || !sec) return null;
    const id = sec.dataset.id;
    if (drag.kind === 'section') {
      if (id === drag.id) return null;
      const ids = cfg.sections.map((s) => s.id).filter((x) => x !== drag.id);
      const after = id !== OTHER && below(e, sec);
      const index = id === OTHER ? ids.length : ids.indexOf(id) + (after ? 1 : 0);
      if (index === cfg.sections.findIndex((s) => s.id === drag.id)) return null;
      return { node: sec, mark: after ? 'drop-after' : 'drop-before', next: () => reorderSection(cfg, drag.id, index) };
    }
    const shown = names(id);
    const row = e.target.closest('.channel-row[data-name]');
    if (row && id !== OTHER) {
      if (row.dataset.name === drag.name) return null;
      const after = below(e, row);
      const index = shown.filter((n) => n !== drag.name).indexOf(row.dataset.name) + (after ? 1 : 0);
      if (shown.indexOf(drag.name) === index) return null;
      return { node: row, mark: after ? 'drop-after' : 'drop-before', next: () => moveChannel(cfg, drag.name, id, index, shown) };
    }
    if (shown.includes(drag.name)) return null;
    return { node: sec, mark: 'drop-into', next: () => moveChannel(cfg, drag.name, id) };
  }

  root.addEventListener('dragover', (e) => {
    const at = dropAt(e);
    clearMarks();
    if (!at) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'move';
    at.node.classList.add(at.mark);
  });
  root.addEventListener('dragleave', (e) => { if (!root.contains(e.relatedTarget)) clearMarks(); });
  root.addEventListener('drop', (e) => {
    const at = dropAt(e);
    if (!at) return;
    e.preventDefault();
    const next = at.next();
    drag = null;
    update(next);
  });

  function channelRow(c, s) {
    const targets = [...cfg.sections.map((t) => ({ id: t.id, name: t.name })), { id: OTHER, name: 'Other' }];
    const here = s.id;
    const shown = s.channels.map((x) => x.name);
    const moves = here === OTHER ? [] : stepper(shown.indexOf(c.name), shown.length, (i) => {
      refocus = `.channel-row[data-name="${CSS.escape(c.name)}"] .side-more`;
      update(moveChannel(cfg, c.name, here, i, shown));
    });
    moves.push(...targets.filter((t) => t.id !== here)
      .map((t) => ({ label: `Move to ${t.name}`, run: () => update(moveChannel(cfg, c.name, t.id)) })));
    moves.push({ label: 'Move to a new section…', run: () => edit({ kind: 'new-for', channel: c.name }) });
    moves.unshift({ label: 'Message…', run: () => onMessage?.(c.name) });
    moves.push({ label: 'Hide channel', run: () => update(hideChannel(cfg, c.name, c.latest)) });
    const row = el('li', { class: 'channel-row', 'data-name': c.name }, channelButton(c), menuButton(`Channel ${c.name} actions`, moves));
    draggable(row, { kind: 'channel', name: c.name }, row);
    return row;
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

  function sectionBlock(s) {
    const renaming = editing?.kind === 'rename' && editing.id === s.id;
    const head = el('div', { class: 'section-head' }, renaming
      ? inlineField({ value: s.name, label: `Rename section ${s.name}`, onSave: (n) => update(renameSection(cfg, s.id, n)) })
      : btn(`${s.collapsed ? '▸' : '▾'} ${s.name}${s.collapsed && s.channels.length ? ` · ${s.channels.length}` : ''}`, () => update(toggleCollapsed(cfg, s.id)), 'section-toggle', {
        'aria-expanded': String(!s.collapsed),
      }));
    const block = el('section', { class: 'side-section', 'aria-label': s.name, 'data-id': s.id }, head);
    if (s.id !== OTHER && !renaming) {
      const at = cfg.sections.findIndex((x) => x.id === s.id);
      const more = menuButton(`Edit section ${s.name}`, [
        ...stepper(at, cfg.sections.length, (i) => {
          refocus = `.side-section[data-id="${CSS.escape(s.id)}"] .section-head .side-more`;
          update(reorderSection(cfg, s.id, i));
        }),
        { label: 'Rename', run: () => edit({ kind: 'rename', id: s.id }) },
        { label: 'Auto-add rule…', run: () => openRule(more.querySelector('.side-more'), s) },
        { label: 'Delete section', run: () => update(removeSection(cfg, s.id)) },
      ]);
      head.append(more);
      draggable(head, { kind: 'section', id: s.id }, block);
    }
    if (!s.collapsed) block.append(el('ul', {}, ...s.channels.map((c) => channelRow(c, s))));
    return block;
  }

  function render() {
    if (!state) return;
    if (drag) { stale = true; return; }
    const { visible, hidden } = splitHidden(channelList(state.items, Date.now(), keepsSettled(state)), cfg);
    laid = layoutSections(visible, cfg);
    root.replaceChildren(...laid.map(sectionBlock),
      newSectionControl(),
      ...hiddenBlock(hidden));
    (root.querySelector('.section-input') ?? (refocus ? root.querySelector(refocus) : null))?.focus();
    refocus = '';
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
