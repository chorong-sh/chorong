// Sidebar channels: one per sending agent, grouped into sections the user
// names. The layout is kept per browser. Picking a channel narrows the
// inbox list to that agent. All text is set with textContent.
import { el, btn } from './dom.js';
import { openSheet } from './sheet.js';
import {
  OTHER, channelList, layoutSections, normalizeConfig, addSection, renameSection, removeSection,
  toggleCollapsed, moveChannel, initials, hue, hideChannel, unhideChannel, splitHidden,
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
  menu.addEventListener('toggle', (e) => {
    if (e.newState !== 'open') return;
    const r = b.getBoundingClientRect();
    menu.style.top = `${r.bottom + 4}px`;
    menu.style.left = `${Math.min(r.left, window.innerWidth - menu.offsetWidth - 8)}px`;
  });
  return el('span', { class: 'side-more-wrap' }, b, menu);
}

function nameSheet({ title, value = '', withPrefix = false, onSave }) {
  const name = el('input', { type: 'text', 'aria-label': 'Section name', placeholder: 'Section name', maxlength: '60', value });
  const prefix = el('input', { type: 'text', 'aria-label': 'Auto-add prefix', placeholder: 'Auto-add channels starting with… (optional)', maxlength: '60' });
  openSheet({
    title,
    body: withPrefix ? [name, prefix] : [name],
    actions: [{ label: 'Save', primary: true, run: () => onSave(name.value, prefix.value.trim()) }],
  });
  name.focus();
}

export function createSectionsView({ onOpen, current = () => '' }) {
  const root = el('div', { class: 'channels', 'aria-label': 'Channels' });
  let cfg = loadConfig();
  let state = null;
  let showHidden = false;
  const update = (next) => { cfg = next; saveConfig(cfg); render(); };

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
    moves.push({ label: 'Move to a new section…', run: () => nameSheet({
      title: 'New section', onSave: (name) => {
        const next = addSection(cfg, name);
        update(moveChannel(next, c.name, next.sections.at(-1).id));
      } }) });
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
    const head = el('div', { class: 'section-head' },
      btn(`${s.collapsed ? '▸' : '▾'} ${s.name}${s.collapsed && s.channels.length ? ` · ${s.channels.length}` : ''}`, () => update(toggleCollapsed(cfg, s.id)), 'section-toggle', {
        'aria-expanded': String(!s.collapsed),
      }));
    if (s.id !== OTHER) {
      head.append(menuButton(`Edit section ${s.name}`, [
        { label: 'Rename', run: () => nameSheet({ title: 'Rename section', value: s.name, onSave: (n) => update(renameSection(cfg, s.id, n)) }) },
        { label: 'Delete section', run: () => update(removeSection(cfg, s.id)) },
      ]));
    }
    const list = s.collapsed ? [] : [el('ul', {}, ...s.channels.map((c) => channelRow(c, sections)))];
    return el('section', { class: 'side-section', 'aria-label': s.name }, head, ...list);
  }

  function render() {
    if (!state) return;
    const { visible, hidden } = splitHidden(channelList(state.items), cfg);
    const sections = layoutSections(visible, cfg);
    root.replaceChildren(...sections.map((s) => sectionBlock(s, sections)),
      btn('+ New section', () => nameSheet({ title: 'New section', withPrefix: true, onSave: (n, p) => update(addSection(cfg, n, p)) }), 'add-section'),
      ...hiddenBlock(hidden));
  }

  return {
    root,
    render(s) { state = s; render(); },
  };
}
