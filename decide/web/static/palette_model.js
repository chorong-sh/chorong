// Pure model for the Cmd+K / Ctrl+K command palette: which commands exist
// for the current view, and which match what was typed. No DOM here.

// isPaletteKey says whether a keydown opens the palette.
export const isPaletteKey = (e) => !!e && !e.isComposing && (e.metaKey || e.ctrlKey) && !e.altKey && !e.shiftKey
  && String(e.key).toLowerCase() === 'k';

// buildCommands lists { id, label, group, hint, index? } in display order:
// answers to the open thread, its actions, tabs, folders, views, channels.
// ctx: { tabs, folders, channels, item: { id, open, options } | null,
// asks, hint(name) }.
export function buildCommands({ tabs = [], folders = [], channels = [], item = null, asks = false, hint = () => '' }) {
  const out = [];
  if (item) {
    if (item.open) {
      (item.options ?? []).forEach((o, i) => out.push({ id: 'answer:' + o.key, label: `Answer ${o.key}: ${o.label}`, group: item.id, hint: o.key, index: i + 1 }));
      out.push({ id: 'item:archive', label: 'Archive', group: item.id, hint: hint('detail.archive') },
        { id: 'item:snooze', label: 'Snooze', group: item.id, hint: hint('detail.snooze') });
    }
    out.push({ id: 'item:flag', label: 'Flag', group: item.id, hint: hint('detail.flag') },
      { id: 'item:reply', label: 'Reply', group: item.id, hint: hint('detail.reply') });
  }
  for (const t of tabs) out.push({ id: 'tab:' + t.id, label: `${t.label} (${t.count})`, group: 'Tabs', hint: '' });
  for (const [id, label] of folders) out.push({ id: 'folder:' + id, label, group: 'Folders', hint: hint('goto.' + id) });
  const views = [['compose', 'Compose', 'list.compose'], ['status', 'Status', 'goto.status'], ['contacts', 'Contacts', 'goto.contacts'],
    ...(asks ? [['asks', 'Asks', 'goto.asks']] : []), ['settings', 'Settings', '']];
  for (const [id, label, name] of views) out.push({ id: 'view:' + id, label, group: 'Views', hint: name ? hint(name) : '' });
  for (const name of channels) out.push({ id: 'channel:' + name, label: 'Channel: ' + name, group: 'Channels', hint: '' });
  return out;
}

// filterCommands keeps commands whose label holds every typed word, those
// starting with the first word first; otherwise in their own order.
export function filterCommands(cmds, query) {
  const words = String(query ?? '').toLowerCase().split(/\s+/).filter(Boolean);
  if (!words.length) return cmds;
  const hits = cmds.filter((c) => words.every((w) => c.label.toLowerCase().includes(w)));
  const starts = (c) => c.label.toLowerCase().startsWith(words[0]);
  return [...hits.filter(starts), ...hits.filter((c) => !starts(c))];
}
