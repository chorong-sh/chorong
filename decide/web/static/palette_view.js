// Cmd+K / Ctrl+K command palette: a search field over a list of commands
// (see palette_model.js). Arrow keys move, Enter or a click runs, Esc
// closes. Text is set with textContent only.
import { el, keyHint } from './dom.js';
import { filterCommands } from './palette_model.js';

// openPalette shows commands and calls run(command) after closing.
export function openPalette({ commands, run }) {
  const input = el('input', { type: 'search', class: 'palette-input', placeholder: 'Type a command', 'aria-label': 'Command',
    autocomplete: 'off', 'aria-controls': 'palette-list' });
  const list = el('ul', { class: 'palette-list', id: 'palette-list', role: 'listbox', 'aria-label': 'Commands' });
  const dlg = el('dialog', { class: 'sheet palette', 'aria-label': 'Command palette' }, input, list);
  let shown = commands;
  let active = 0;
  const pick = (c) => { dlg.close(); run(c); };
  const draw = () => {
    list.replaceChildren(...shown.map((c, i) => {
      const li = el('li', { role: 'option', class: 'palette-item', 'data-id': c.id, 'aria-selected': String(i === active) },
        el('span', { class: 'palette-label', text: c.label }), el('span', { class: 'palette-group', text: c.group }), keyHint(c.hint));
      li.addEventListener('click', () => pick(c));
      if (i === active) li.scrollIntoView?.({ block: 'nearest' });
      return li;
    }));
    if (!shown.length) list.append(el('li', { class: 'palette-empty muted', text: 'No matching command' }));
  };
  input.addEventListener('input', () => { shown = filterCommands(commands, input.value); active = 0; draw(); });
  input.addEventListener('keydown', (e) => {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      if (shown.length) active = (active + (e.key === 'ArrowDown' ? 1 : shown.length - 1)) % shown.length;
      draw();
    } else if (e.key === 'Enter') {
      e.preventDefault();
      if (shown[active]) pick(shown[active]);
    }
  });
  dlg.addEventListener('close', () => dlg.remove());
  draw();
  document.body.append(dlg);
  dlg.showModal();
  input.focus();
  return dlg;
}
