import test from 'node:test';
import assert from 'node:assert/strict';
import {
  channelList, normalizeConfig, layoutSections, addSection, renameSection, removeSection,
  toggleCollapsed, moveChannel, initials, hue, OTHER, hideChannel, unhideChannel, splitHidden, reorderSection,
} from './sections_model.js';

const now = Date.parse('2026-01-01T12:00:00Z');
const ago = (s) => new Date(now - s * 1000).toISOString();
const item = (id, owner, s, extra = {}) => ({ id, owner, class: 'decision', question: 'q', state: 'open', createdAt: ago(s), ...extra });

test('channelList: one channel per owner of any item, counting inbox threads that need me and FYI threads, latest activity first', () => {
  const said = (author, secs, extra = {}) => ({ author, time: ago(secs), text: 'x', ...extra });
  const items = [
    item('D-1', 'ruff', 300, { readAt: ago(0) }), item('D-2', 'ruff', 60, { unread: true }),
    item('D-7', 'ruff', 400, { answer: { key: 'a' }, messages: [
      said('ruff', 400, { options: [{ key: 'a', label: 'A' }] }), said('human', 390, { optionKey: 'a' }), said('ruff', 380)] }),
    item('D-3', 'pm', 120, { readAt: ago(0) }), item('D-4', 'quiet', 10, { state: 'done' }),
    item('D-5', 'quiet', 500, { state: 'withdrawn' }), item('D-6', 'old', 900, { state: 'answered' }),
  ];
  assert.deepEqual(channelList(items, now), [
    { name: 'quiet', needs: 0, fyi: 0, latest: ago(10) },
    { name: 'ruff', needs: 2, fyi: 1, latest: ago(60) },
    { name: 'pm', needs: 1, fyi: 0, latest: ago(120) },
    { name: 'old', needs: 0, fyi: 0, latest: ago(900) },
  ]);
});

test('channelList: a note I have read counts as the quiet number; unread notes and waiting questions keep the badge', () => {
  const items = [
    item('N-1', 'ip', 100, { class: 'note', readAt: ago(0) }),
    item('N-2', 'bot', 100, { class: 'note', unread: true }),
    item('D-1', 'pm', 100, { readAt: ago(0) }),
  ];
  const counts = Object.fromEntries(channelList(items, now).map((c) => [c.name, [c.needs, c.fyi]]));
  assert.deepEqual(counts, { ip: [0, 1], bot: [1, 0], pm: [1, 0] });
});

test('normalizeConfig drops malformed sections and fields', () => {
  assert.deepEqual(normalizeConfig(null), { sections: [] });
  assert.deepEqual(normalizeConfig({ sections: 'x' }), { sections: [] });
  assert.deepEqual(normalizeConfig({ sections: [
    { id: 'vvq', name: ' VVQ ', channels: ['a', 3], collapsed: 1 },
    { id: 'vvq', name: 'dup' }, { id: OTHER, name: 'x' }, { id: 'n', name: '  ' }, null,
    { id: 'w', name: 'Workers', prefix: '[W]' },
  ] }), { sections: [
    { id: 'vvq', name: 'VVQ', channels: ['a'], collapsed: true },
    { id: 'w', name: 'Workers', channels: [], prefix: '[W]' },
  ] });
});

test('layoutSections: explicit channel wins over prefix, the rest go to Other', () => {
  const ch = ['[W] AP-1', '[W] AP-2', 'pm', 'ruff'].map((name) => ({ name }));
  const cfg = { sections: [
    { id: 'etc', name: 'etc.', channels: ['ruff', '[W] AP-2'] },
    { id: 'w', name: 'Workers', channels: [], prefix: '[W]' },
    { id: 'empty', name: 'Empty', channels: [] },
  ] };
  const out = layoutSections(ch, cfg);
  assert.deepEqual(out.map((s) => [s.id, s.channels.map((c) => c.name)]), [
    ['etc', ['[W] AP-2', 'ruff']], ['w', ['[W] AP-1']], ['empty', []], [OTHER, ['pm']],
  ]);
});

test('layoutSections: no sections means everything is in Other; an empty Other is hidden', () => {
  assert.deepEqual(layoutSections([{ name: 'a' }], {}).map((s) => s.id), [OTHER]);
  assert.deepEqual(layoutSections([], {}).map((s) => s.id), [OTHER]);
  const cfg = { sections: [{ id: 's', name: 'S', channels: ['a'] }] };
  assert.deepEqual(layoutSections([{ name: 'a' }], cfg).map((s) => s.id), ['s']);
});

test('section edits are pure and keep ids unique', () => {
  const base = { sections: [] };
  let cfg = addSection(base, 'VVQ');
  cfg = addSection(cfg, 'vvq');
  cfg = addSection(cfg, 'Other');
  cfg = addSection(cfg, '   ');
  assert.deepEqual(base, { sections: [] });
  assert.deepEqual(cfg.sections.map((s) => s.id), ['vvq', 'vvq-2', 'other-2']);
  cfg = renameSection(cfg, 'vvq-2', 'Data');
  assert.equal(cfg.sections[1].name, 'Data');
  cfg = toggleCollapsed(cfg, 'vvq');
  assert.equal(cfg.sections[0].collapsed, true);
  cfg = moveChannel(cfg, 'ruff', 'vvq');
  cfg = moveChannel(cfg, 'ruff', 'vvq-2');
  assert.deepEqual(cfg.sections.map((s) => s.channels), [[], ['ruff'], []]);
  cfg = moveChannel(cfg, 'ruff', OTHER);
  assert.deepEqual(cfg.sections.map((s) => s.channels), [[], [], []]);
  cfg = removeSection(cfg, 'vvq');
  assert.deepEqual(cfg.sections.map((s) => s.id), ['vvq-2', 'other-2']);
});

test('initials and hue are stable', () => {
  assert.equal(initials('Review Handler'), 'RH');
  assert.equal(initials('ruff'), 'RU');
  assert.equal(initials('[W] AP-3405 reject NaN'), 'AP');
  assert.equal(initials(''), '?');
  assert.equal(hue('pm'), hue('pm'));
  assert.ok(hue('pm') >= 0 && hue('pm') < 8);
});

test('normalizeConfig keeps valid hidden channels, one per name', () => {
  assert.deepEqual(normalizeConfig({ hidden: [{ name: 'old', at: ago(60) }] }), { sections: [], hidden: [{ name: 'old', at: ago(60) }] });
  assert.deepEqual(normalizeConfig({ sections: [], hidden: [
    { name: 'a', at: ago(5) }, { name: 'a', at: ago(1) }, { name: '', at: ago(1) }, { name: 'b', at: 'nope' },
    { name: 'c' }, null, 'd', { name: 3, at: ago(1) },
  ] }), { sections: [], hidden: [{ name: 'a', at: ago(1) }] });
  assert.deepEqual(normalizeConfig({ sections: [], hidden: 'x' }), { sections: [] });
});

test('hideChannel records the latest activity; unhideChannel drops it', () => {
  let cfg = hideChannel(null, 'old', ago(60));
  assert.deepEqual(cfg.hidden, [{ name: 'old', at: ago(60) }]);
  cfg = hideChannel(cfg, 'old', ago(30));
  assert.deepEqual(cfg.hidden, [{ name: 'old', at: ago(30) }]);
  cfg = hideChannel(cfg, 'stale', ago(90));
  assert.deepEqual(unhideChannel(cfg, 'old').hidden, [{ name: 'stale', at: ago(90) }]);
  assert.deepEqual(unhideChannel(unhideChannel(cfg, 'old'), 'stale'), { sections: [] });
});

test('splitHidden hides a channel until it has activity newer than when it was hidden', () => {
  const ch = [{ name: 'quiet', latest: ago(100) }, { name: 'back', latest: ago(10) }, { name: 'live', latest: ago(5) }];
  const cfg = { sections: [], hidden: [{ name: 'quiet', at: ago(100) }, { name: 'back', at: ago(50) }, { name: 'gone', at: ago(1) }] };
  const { visible, hidden } = splitHidden(ch, cfg);
  assert.deepEqual(visible.map((c) => c.name), ['back', 'live']);
  assert.deepEqual(hidden.map((c) => c.name), ['quiet']);
});

test('setPrefix sets, changes or clears a section auto-add rule', async () => {
  const { setPrefix, addSection } = await import('./sections_model.js');
  const cfg = addSection({ sections: [] }, 'Workers');
  const id = cfg.sections[0].id;
  assert.equal(setPrefix(cfg, id, ' [W] ').sections[0].prefix, '[W]');
  assert.equal('prefix' in setPrefix(setPrefix(cfg, id, '[W]'), id, '  ').sections[0], false, 'blank clears the rule');
  assert.deepEqual(setPrefix(cfg, 'nope', 'x'), cfg, 'unknown section: unchanged');
  assert.equal(cfg.sections[0].prefix, undefined, 'the input is not mutated');
});

test('inlineOutcome: Enter saves, Esc cancels, blur saves only with text', async () => {
  const { inlineOutcome } = await import('./sections_model.js');
  assert.equal(inlineOutcome('Enter', 'Ops'), 'save');
  assert.equal(inlineOutcome('Enter', '   '), 'cancel');
  assert.equal(inlineOutcome('Escape', 'Ops'), 'cancel');
  assert.equal(inlineOutcome('blur', 'Ops'), 'save');
  assert.equal(inlineOutcome('blur', ''), 'cancel');
  assert.equal(inlineOutcome('a', 'Ops'), null);
});

test('reorderSection moves a section to a final index, clamped; Other and unknown ids are no-ops', () => {
  const base = { sections: ['a', 'b', 'c'].map((id) => ({ id, name: id.toUpperCase(), channels: [] })) };
  const ids = (cfg) => cfg.sections.map((s) => s.id);
  assert.deepEqual(ids(reorderSection(base, 'c', 0)), ['c', 'a', 'b']);
  assert.deepEqual(ids(reorderSection(base, 'a', 2)), ['b', 'c', 'a']);
  assert.deepEqual(ids(reorderSection(base, 'a', 99)), ['b', 'c', 'a']);
  assert.deepEqual(ids(reorderSection(base, 'b', -3)), ['b', 'a', 'c']);
  assert.deepEqual(ids(reorderSection(base, OTHER, 0)), ['a', 'b', 'c']);
  assert.deepEqual(ids(reorderSection(base, 'nope', 0)), ['a', 'b', 'c']);
  assert.deepEqual(ids(base), ['a', 'b', 'c']);
});

test('moveChannel with an index keeps a manual order; unplaced channels follow by activity', () => {
  // Activity order: p2, ruff, p1, pm.
  const ch = ['[W] p2', 'ruff', '[W] p1', 'pm'].map((name) => ({ name }));
  const base = { sections: [{ id: 'w', name: 'W', channels: ['ruff'], prefix: '[W]' }, { id: 'x', name: 'X', channels: [] }] };
  const names = (cfg, id) => layoutSections(ch, cfg).find((s) => s.id === id).channels.map((c) => c.name);
  assert.deepEqual(names(base, 'w'), ['[W] p2', 'ruff', '[W] p1']);

  const shown = names(base, 'w');
  let cfg = moveChannel(base, '[W] p1', 'w', 0, shown);
  assert.deepEqual(names(cfg, 'w'), ['[W] p1', '[W] p2', 'ruff']);
  assert.equal(cfg.sections[0].ordered, true);

  cfg = moveChannel(cfg, 'pm', 'w', 1, names(cfg, 'w'));
  assert.deepEqual(names(cfg, 'w'), ['[W] p1', 'pm', '[W] p2', 'ruff']);
  assert.equal(layoutSections(ch, cfg).some((s) => s.id === OTHER), false);

  cfg = moveChannel(cfg, 'pm', 'w', 99, names(cfg, 'w'));
  assert.deepEqual(names(cfg, 'w'), ['[W] p1', '[W] p2', 'ruff', 'pm']);

  cfg = moveChannel(cfg, 'ruff', 'x', 0, names(cfg, 'x'));
  assert.deepEqual(names(cfg, 'w'), ['[W] p1', '[W] p2', 'pm']);
  assert.deepEqual(names(cfg, 'x'), ['ruff']);
  assert.deepEqual(base.sections[0], { id: 'w', name: 'W', channels: ['ruff'], prefix: '[W]' });
});

test('moveChannel keeps a hidden channel placed in a section it reorders', () => {
  const base = { sections: [{ id: 's', name: 'S', channels: ['gone', 'a', 'b'] }] };
  const cfg = moveChannel(base, 'b', 's', 0, ['a', 'b']);
  assert.deepEqual(cfg.sections[0].channels, ['b', 'a', 'gone']);
});

test('moveChannel without an index appends; on an unordered section the layout stays by activity', () => {
  const ch = ['b', 'a'].map((name) => ({ name }));
  const cfg = moveChannel(moveChannel({ sections: [{ id: 's', name: 'S', channels: [] }] }, 'a', 's'), 'b', 's');
  assert.deepEqual(cfg.sections[0].channels, ['a', 'b']);
  assert.equal(cfg.sections[0].ordered, undefined);
  assert.deepEqual(layoutSections(ch, cfg)[0].channels.map((c) => c.name), ['b', 'a']);
});

test('normalizeConfig keeps ordered, drops duplicate and non-string channels', () => {
  const cfg = normalizeConfig({ sections: [{ id: 's', name: 'S', channels: ['a', 'b', 'a', 7, ''], ordered: true }] });
  assert.deepEqual(cfg.sections[0], { id: 's', name: 'S', channels: ['a', 'b'], ordered: true });
});
