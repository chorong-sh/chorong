// Pure model for the sidebar: one channel per sending agent (item owner),
// grouped into sections the user names. No DOM here: it runs under node.
//
// A config is { sections: [{ id, name, channels: [owner...], prefix?, collapsed?, ordered? }] }.
// A channel belongs to the first section that lists it, else the first
// section whose prefix it starts with, else to the trailing "Other".
// Channels show latest activity first; once a section is ordered by hand,
// its listed channels come first in list order and the rest follow.
import { selectFolder, needsMe, isFyi, lastStamp, hasUnread, effectiveClass } from './inbox_model.js';

export const OTHER = 'other';
export const emptyConfig = () => ({ sections: [] });

const ms = (t) => Date.parse(t) || 0;

// channelList returns one entry per owner of any item, latest activity first;
// needs counts inbox threads waiting on me, fyi the ones that only report
// back: { name, needs, fyi, latest }.
export function channelList(items, now = Date.now()) {
  const byName = new Map();
  const channel = (it) => {
    const name = it.owner || '(unknown)';
    if (!byName.has(name)) byName.set(name, { name, needs: 0, fyi: 0, latest: '' });
    return byName.get(name);
  };
  for (const it of items) {
    const c = channel(it);
    const t = lastStamp(it);
    if (ms(t) > ms(c.latest)) c.latest = t;
  }
  for (const it of selectFolder(items, 'inbox', now)) {
    const c = channel(it);
    // A note I have read waits on no one, so it counts quietly like FYI.
    const quietNote = effectiveClass(it) === 'note' && !hasUnread(it);
    if (needsMe(it, now) && !quietNote) c.needs++;
    else if (needsMe(it, now) || isFyi(it, now)) c.fyi++;
  }
  return [...byName.values()].sort((a, b) => ms(b.latest) - ms(a.latest) || a.name.localeCompare(b.name));
}

// normalizeConfig drops anything malformed from a stored config, so a
// hand-edited or older value can never break the sidebar.
export function normalizeConfig(raw) {
  const out = emptyConfig();
  const hidden = new Map();
  for (const h of Array.isArray(raw?.hidden) ? raw.hidden : []) {
    if (!h || typeof h.name !== 'string' || !h.name || !ms(h.at)) continue;
    if (ms(h.at) > ms(hidden.get(h.name)?.at)) hidden.set(h.name, { name: h.name, at: h.at });
  }
  if (hidden.size) out.hidden = [...hidden.values()];
  if (!raw || !Array.isArray(raw.sections)) return out;
  const seen = new Set();
  for (const s of raw.sections) {
    if (!s || typeof s.id !== 'string' || !s.id || s.id === OTHER || seen.has(s.id)) continue;
    if (typeof s.name !== 'string' || !s.name.trim()) continue;
    seen.add(s.id);
    out.sections.push({
      id: s.id,
      name: s.name.trim(),
      channels: [...new Set(Array.isArray(s.channels) ? s.channels.filter((c) => typeof c === 'string' && c) : [])],
      ...(typeof s.prefix === 'string' && s.prefix ? { prefix: s.prefix } : {}),
      ...(s.collapsed ? { collapsed: true } : {}),
      ...(s.ordered ? { ordered: true } : {}),
    });
  }
  return out;
}

// layoutSections places channels into the configured sections plus
// "Other". Empty user sections are kept so a new section shows up.
export function layoutSections(channels, config) {
  const cfg = normalizeConfig(config);
  const home = (name) => cfg.sections.find((s) => s.channels.includes(name))
    ?? cfg.sections.find((s) => s.prefix && name.startsWith(s.prefix));
  const out = cfg.sections.map((s) => ({ id: s.id, name: s.name, collapsed: !!s.collapsed, channels: [] }));
  const other = { id: OTHER, name: 'Other', collapsed: false, channels: [] };
  for (const c of channels) {
    const s = home(c.name);
    (s ? out.find((x) => x.id === s.id) : other).channels.push(c);
  }
  for (const s of cfg.sections) {
    if (!s.ordered) continue;
    const rank = (c) => { const i = s.channels.indexOf(c.name); return i < 0 ? Infinity : i; };
    out.find((x) => x.id === s.id).channels.sort((a, b) => rank(a) - rank(b));
  }
  return other.channels.length || !out.length ? [...out, other] : out;
}

const slug = (name) => name.trim().toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '') || 'section';

// addSection appends a section with a unique id derived from its name.
export function addSection(config, name, prefix = '') {
  const cfg = normalizeConfig(config);
  if (!String(name ?? '').trim()) return cfg;
  let id = slug(name);
  for (let n = 2; id === OTHER || cfg.sections.some((s) => s.id === id); n++) id = `${slug(name)}-${n}`;
  cfg.sections.push({ id, name: name.trim(), channels: [], ...(prefix ? { prefix } : {}) });
  return cfg;
}

export function renameSection(config, id, name) {
  const cfg = normalizeConfig(config);
  if (!String(name ?? '').trim()) return cfg;
  for (const s of cfg.sections) if (s.id === id) s.name = name.trim();
  return cfg;
}

// setPrefix sets section id's auto-add rule; blank clears it.
export function setPrefix(config, id, prefix) {
  const cfg = normalizeConfig(config);
  const p = String(prefix ?? '').trim();
  for (const s of cfg.sections) {
    if (s.id !== id) continue;
    if (p) s.prefix = p; else delete s.prefix;
  }
  return cfg;
}

// inlineOutcome is what a key or a blur does to an inline name field:
// Enter or leaving it saves text, Esc or an empty field cancels.
export function inlineOutcome(key, value) {
  if (key === 'Escape') return 'cancel';
  if (key !== 'Enter' && key !== 'blur') return null;
  return String(value ?? '').trim() ? 'save' : 'cancel';
}

export function removeSection(config, id) {
  const cfg = normalizeConfig(config);
  cfg.sections = cfg.sections.filter((s) => s.id !== id);
  return cfg;
}

export function toggleCollapsed(config, id) {
  const cfg = normalizeConfig(config);
  for (const s of cfg.sections) if (s.id === id) s.collapsed = !s.collapsed;
  return cfg;
}

const clamp = (i, n) => Math.max(0, Math.min(Number(i) || 0, n));

// reorderSection moves section id to final position index.
export function reorderSection(config, id, index) {
  const cfg = normalizeConfig(config);
  const i = cfg.sections.findIndex((s) => s.id === id);
  if (i < 0) return cfg;
  const [s] = cfg.sections.splice(i, 1);
  cfg.sections.splice(clamp(index, cfg.sections.length), 0, s);
  return cfg;
}

// moveChannel puts a channel in section id (or back to Other) and takes it
// out of every other section's explicit list. With an index, shown is the
// section's channels as displayed; the channel lands at that final
// position and the section keeps this order from then on. Listed channels
// not shown (hidden ones) stay listed.
export function moveChannel(config, channel, id, index, shown) {
  const cfg = normalizeConfig(config);
  for (const s of cfg.sections) {
    const rest = s.channels.filter((c) => c !== channel);
    if (s.id !== id) { s.channels = rest; continue; }
    if (index === undefined) { s.channels = [...rest, channel]; continue; }
    const order = (shown ?? rest).filter((c) => c !== channel);
    order.splice(clamp(index, order.length), 0, channel);
    s.channels = [...order, ...rest.filter((c) => !order.includes(c))];
    s.ordered = true;
  }
  return cfg;
}

// hideChannel hides a channel until it has activity newer than at, its
// latest activity when hidden, so a new ask from it is never buried.
export function hideChannel(config, name, at) {
  const cfg = normalizeConfig(config);
  return normalizeConfig({ ...cfg, hidden: [...(cfg.hidden ?? []).filter((h) => h.name !== name), { name, at }] });
}

export function unhideChannel(config, name) {
  const cfg = normalizeConfig(config);
  return normalizeConfig({ ...cfg, hidden: (cfg.hidden ?? []).filter((h) => h.name !== name) });
}

// splitHidden separates channels still hidden from the ones to show.
export function splitHidden(channels, config) {
  const at = new Map((normalizeConfig(config).hidden ?? []).map((h) => [h.name, ms(h.at)]));
  const visible = [];
  const hidden = [];
  for (const c of channels) (at.has(c.name) && ms(c.latest) <= at.get(c.name) ? hidden : visible).push(c);
  return { visible, hidden };
}

// initials gives a channel avatar its two letters, ignoring a leading
// "[W]"-style tag: "Review Handler" -> "RH", "ruff" -> "RU".
export function initials(name) {
  const words = String(name ?? '').replace(/^\[[^\]]*\]\s*/, '').split(/[^\p{L}\p{N}]+/u).filter(Boolean);
  if (!words.length) return '?';
  if (words.length === 1 || /^\p{N}/u.test(words[1])) return words[0].slice(0, 2).toUpperCase();
  return (words[0][0] + words[1][0]).toUpperCase();
}

// hue picks a stable avatar color index for a name.
export function hue(name, n = 8) {
  let h = 0;
  for (const ch of String(name ?? '')) h = (h * 31 + ch.codePointAt(0)) >>> 0;
  return h % n;
}
