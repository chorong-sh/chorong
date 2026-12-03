// Inbox list view: folders, class chips, search, grouped rows, and
// Archive/Snooze by swipe, button or key. All text is set with
// textContent; item text is never parsed as HTML.
import { icon } from './icons.js';
import * as api from './api.js';
import { el } from './dom.js';
import { moreMenu } from './more_menu.js';
import {
  FOLDERS, CLASS_CHIPS, inboxView, badgeOf, classLabel, hasUnread, effectiveClass, snippet, undelivered,
  draftMark, relativeAge, deadlineLabel, lastStamp, isHandedOff, ownerDisplay, nextRow,
} from './inbox_model.js';
import { attachSwipe } from './swipe.js';
import { answerPlan } from './thread_model.js';
import { feedPosts } from './feed_model.js';
import { renderFeed, fyiGroup } from './feed_view.js';
import { openSnoozeSheet } from './snooze_sheet.js';
import { openFlagSheet, openGoodSheet } from './flag_sheet.js';
import { openHandoffSheet, openReturnSheet } from './handoff_sheet.js';

const folderOf = (route) => {
  const f = route.name === 'folder' ? route.arg : 'inbox';
  return FOLDERS.some(([id]) => id === f) ? f : 'inbox';
};
const closed = (it) => it.state === 'done' || it.state === 'withdrawn';
const wakeText = (t) => new Date(t).toLocaleString([], { weekday: 'short', hour: '2-digit', minute: '2-digit' });

export function createInboxView({ root, toast, hint = () => '' }) {
  const filter = { classes: new Set(), query: '', agent: '' };
  let state = null;
  let route = { name: 'inbox', arg: '' };
  let items = new Map();

  // Header is built once so typing in search keeps focus across updates.
  const search = el('input', { type: 'search', id: 'search', placeholder: 'Search', 'aria-label': 'Search items', autocomplete: 'off' });
  const folderBar = el('nav', { class: 'folders', 'aria-label': 'Folders' });
  const chipBar = el('div', { class: 'chips', role: 'group', 'aria-label': 'Filter by class' });
  const agentBar = el('div', { class: 'chips' });
  const body = el('div', { class: 'rows' });
  root.replaceChildren(folderBar, el('div', { class: 'search-row' }, search), chipBar, agentBar, body);

  const chip = (label, onClick, text = label) => {
    const b = el('button', { type: 'button', class: 'chip', text, 'aria-pressed': 'false', 'data-chip': label });
    b.addEventListener('click', onClick);
    return b;
  };
  const allChip = chip('All', () => { filter.classes.clear(); render(); });
  chipBar.append(allChip, ...CLASS_CHIPS.map(([p, cls, label]) => {
    const b = chip(p, () => {
      if (filter.classes.has(cls)) filter.classes.delete(cls); else filter.classes.add(cls);
      render();
    }, label);
    b.setAttribute('aria-label', `Class ${cls}`);
    b.setAttribute('title', cls);
    return b;
  }));

  search.addEventListener('input', () => { filter.query = search.value; render(); });

  // --- actions ---
  async function archive(it) {
    try {
      await api.archive(it.id, lastStamp(it));
      toast(`Archived ${it.id}`);
    } catch (e) {
      toast(api.newerMessage(e) ? 'New message arrived — open thread before archiving' : 'Could not archive. Try again.');
    }
  }

  async function snooze(it, body) {
    try {
      await api.snooze(it.id, body);
      toast(`Snoozed ${it.id}`);
    } catch (e) {
      toast(e?.data?.error ?? 'Could not snooze. Try again.');
    }
  }

  function snoozeSheet(it, focusKey) {
    openSnoozeSheet({
      title: `Snooze ${it.id}`,
      pick: (b) => snooze(it, b),
      unsnooze: it.snoozedUntil ? async () => {
        try { await api.unsnooze(it.id); toast(`Unsnoozed ${it.id}`); } catch { toast('Could not unsnooze. Try again.'); }
      } : null,
      restoreFocus: () => root.querySelector(`[data-k="${CSS.escape(focusKey)}"]`)?.focus(),
    });
  }

  async function flagSheet(it, focusKey) {
    let list = state?.reasons ?? [];
    if (!list.length) {
      try { list = (await api.reasons())?.reasons ?? []; } catch { list = []; }
    }
    openFlagSheet({
      item: it,
      reasons: list,
      onSubmit: async (body) => {
        await api.flag(it.id, body);
        toast(`Flagged ${it.id}`);
      },
      restoreFocus: () => root.querySelector(`[data-k="${CSS.escape(focusKey)}"]`)?.focus(),
    });
  }

  function goodSheet(it, focusKey) {
    openGoodSheet({
      item: it,
      onSubmit: async (body) => {
        await api.good(it.id, body);
        toast(`Recorded thumbs-up for ${it.id}`);
      },
      restoreFocus: () => root.querySelector(`[data-k="${CSS.escape(focusKey)}"]`)?.focus(),
    });
  }

  async function handoffSheet(it, focusKey) {
    if (!it || closed(it)) return;
    let contacts = [];
    try { contacts = (await api.get('/contacts'))?.contacts ?? []; } catch { contacts = []; }
    openHandoffSheet({
      item: it,
      contacts,
      onSubmit: async (body) => {
        const res = await api.handoff(it.id, body);
        toast(res.notifyError ? `Handed off ${it.id} to ${body.to} (notify failed: ${res.notifyError})` : `Handed off ${it.id} to ${body.to}`);
      },
      restoreFocus: () => root.querySelector(`[data-k="${CSS.escape(focusKey)}"]`)?.focus(),
    });
  }

  function returnSheet(it, focusKey) {
    if (!it || closed(it)) return;
    if (!isHandedOff(it)) {
      toast(`${it.id} is not handed off.`);
      return;
    }
    openReturnSheet({
      item: it,
      onSubmit: async (body) => {
        const res = await api.returnItem(it.id, body);
        toast(res.notifyError ? `Returned ${it.id} to ${it.manager} (notify failed: ${res.notifyError})` : `Returned ${it.id} to ${it.manager}`);
      },
      restoreFocus: () => root.querySelector(`[data-k="${CSS.escape(focusKey)}"]`)?.focus(),
    });
  }

  // --- rendering ---
  const pill = (text, cls) => el('span', { class: 'pill ' + cls, text });

  function rowFor(entry, folder, drafts) {
    const it = entry.item;
    const now = Date.now();
    const cls = badgeOf(it);
    const unread = effectiveClass(it) !== 'note' && hasUnread(it);
    let when = deadlineLabel(it.deadline, now) || relativeAge(lastStamp(it), now);
    if (folder === 'snoozed' && it.snoozedUntil) when = 'wakes ' + wakeText(it.snoozedUntil);
    const pills = [];
    if (entry.approvalWaiting) pills.push(pill('approval waiting', 'warn'));
    if (undelivered(it)) pills.push(pill('undelivered', 'bad'));
    const dm = draftMark(it.id, drafts);
    if (dm) pills.push(pill(dm, dm === 'draft!' ? 'bad' : ''));
    const link = el('a', {
      class: 'row' + (unread ? ' unread' : ''), href: '#/item/' + encodeURIComponent(it.id),
      'aria-current': route.name === 'item' && route.arg === it.id ? 'true' : false,
      'data-k': it.id + ':row',
    },
    el('span', { class: 'row-top' },
      el('span', { class: 'cls-slot' }, el('span', { class: 'cls cls-' + cls, text: classLabel(it), title: effectiveClass(it) })),
      ...(unread ? [el('span', { class: 'dot', role: 'img', 'aria-label': 'unread' })] : []),
      el('span', { class: 'owner', text: ownerDisplay(it) }),
      el('span', { class: 'mono id', text: it.id }),
      el('span', { class: 'when' + (it.deadline && when.startsWith('overdue') ? ' overdue' : ''), text: when })),
    el('span', { class: 'row-bottom' }, el('span', { class: 'q', text: snippet(it) }), ...pills));
    const li = el('li', { class: 'row-wrap', 'data-id': it.id });
    li.append(link);
    // Row actions live in one menu behind a ⋮ button, so they never take
    // row width.
    const moreKey = `${it.id}:More`;
    const actions = [];
    if (!closed(it)) {
      actions.push(
        { text: 'Archive', label: `Archive ${it.id}`, hint: hint('list.archive'), run: () => archive(it) },
        { text: 'Snooze', label: `Snooze ${it.id}`, hint: hint('list.snooze'), run: () => snoozeSheet(it, moreKey) });
      attachSwipe(li, { onArchive: () => archive(it), onSnooze: () => snoozeSheet(it, `${it.id}:row`) });
    }
    actions.push(
      { text: el('span', { class: 'act-icon' }, icon('good'), 'Good'), label: `Thumbs up ${it.id}`, hint: hint('list.good'), run: () => goodSheet(it, moreKey) },
      { text: 'Flag', label: `Flag ${it.id}`, hint: hint('list.flag'), run: () => flagSheet(it, moreKey) });
    const [more, menu] = moreMenu({ id: 'row-menu-' + it.id, label: `More actions ${it.id}`, dataK: moreKey, actions });
    li.append(el('span', { class: 'row-actions' }, more, menu));
    return li;
  }

  let feedAgent = '';
  async function answerFromFeed(it, key) {
    try {
      const res = await api.answer(it.id, answerPlan(it, key).body);
      toast(res.notifyError ? `Answered ${it.id}, but notifying the agent failed: ${res.notifyError}` : `Answered ${it.id}: ${key}`);
    } catch (e) {
      const msg = e?.data?.error;
      toast(api.conflict(e) ? `Not sent: ${msg}. Review and try again.` : (msg || 'Could not send. Try again.'));
      render();
    }
  }
  // The row ids as shown now and before the last change, for nextAfter.
  let order = [];
  let prevOrder = [];
  const track = (ids) => { if (ids.join() !== order.join()) { prevOrder = order; order = ids; } };

  function render() {
    if (!state) return;
    const folder = folderOf(route);
    const view = inboxView(state.items, { folder, classes: [...filter.classes], query: filter.query, agent: filter.agent });
    const drafts = state.drafts;
    items = new Map(state.items.map((it) => [it.id, it]));

    // Remember focus: the body is rebuilt on every change.
    const focused = document.activeElement?.closest?.('[data-k]');
    const focusKey = root.contains(focused) ? focused.dataset.k : null;

    folderBar.replaceChildren(...FOLDERS.map(([id, label]) => el('a', {
      href: id === 'inbox' ? '#/inbox' : '#/folder/' + id, text: label, 'aria-current': id === folder ? 'page' : false,
    })));
    for (const b of chipBar.querySelectorAll('button')) {
      const cls = CLASS_CHIPS.find(([p]) => p === b.dataset.chip)?.[1];
      b.setAttribute('aria-pressed', String(cls ? filter.classes.has(cls) : filter.classes.size === 0));
    }
    agentBar.replaceChildren();
    if (filter.agent) {
      const x = el('button', { type: 'button', class: 'chip', 'aria-label': `Clear filter ${filter.agent}` }, `Filtered: ${filter.agent} `, icon('x'));
      x.addEventListener('click', () => { filter.agent = ''; render(); });
      agentBar.append(x);
    }

    const folderName = FOLDERS.find(([id]) => id === folder)?.[1] ?? folder;
    // A picked channel reads as a chat feed instead of grouped rows.
    if (filter.agent && !filter.classes.size && !filter.query.trim()) {
      const posts = feedPosts(state.items, filter.agent, folder);
      track(posts.filter((p) => !p.fyi).map((p) => p.item.id));
      body.replaceChildren(posts.length
        ? renderFeed(posts, { onAnswer: answerFromFeed, current: route.name === 'item' ? route.arg : '' })
        : el('p', { class: 'empty', text: `Nothing from ${filter.agent} in ${folderName}.` }));
      if (feedAgent !== filter.agent) {
        feedAgent = filter.agent;
        body.lastElementChild?.lastElementChild?.scrollIntoView?.({ block: 'end' });
      }
      return;
    }
    feedAgent = '';
    track(view.grouped ? view.groups.flatMap((g) => g.entries.map((e) => e.item.id)) : view.rows.map((it) => it.id));

    const sections = [];
    if (view.grouped) {
      for (const g of view.groups) {
        const rows = el('ul', {}, ...g.entries.map((e) => rowFor(e, folder, drafts)));
        if (g.group === 'fyi') {
          // Threads I answered whose agent only reported back, grouped at the end.
          sections.push(fyiGroup(g.entries.length, rows, 'group-head'));
          continue;
        }
        const head = el('div', { class: 'group-head' }, el('h2', {}, g.label, el('span', { class: 'count', text: String(g.entries.length) })));
        sections.push(el('section', {}, head, rows));
      }
    } else if (view.rows.length) {
      sections.push(el('ul', {}, ...view.rows.map((it) => rowFor({ item: it, approvals: [], approvalWaiting: false }, folder, drafts))));
    }
    if (!sections.length) {
      const narrowed = filter.classes.size || filter.query.trim();
      const text = narrowed ? 'No matches.'
        : filter.agent ? `Nothing from ${filter.agent} in ${folderName}.` : 'Nothing here.';
      sections.push(el('p', { class: 'empty', text }));
    }
    body.replaceChildren(...sections);
    if (focusKey) root.querySelector(`[data-k="${CSS.escape(focusKey)}"]`)?.focus({ preventScroll: true });
  }

  // --- keyboard actions (invoked by the central keymap dispatcher) ---
  const listRows = () => [...root.querySelectorAll('a.row')];
  const focusedItem = () => items.get(document.activeElement?.closest?.('li[data-id]')?.dataset.id);

  function move(delta) {
    const rows = listRows();
    if (!rows.length) return;
    const cur = rows.indexOf(document.activeElement);
    const next = cur < 0 ? (delta > 0 ? 0 : rows.length - 1) : Math.max(0, Math.min(rows.length - 1, cur + delta));
    rows[next].focus();
  }

  function jump(where) {
    const rows = listRows();
    if (!rows.length) return;
    rows[where === 'bottom' ? rows.length - 1 : 0].focus();
  }

  function openSelected() {
    const rows = listRows();
    if (!rows.length) return;
    const cur = rows.indexOf(document.activeElement);
    rows[cur < 0 ? 0 : cur].click();
  }

  function archiveSelected() {
    const it = focusedItem();
    if (it && !closed(it)) archive(it);
  }

  function snoozeSelected() {
    const it = focusedItem();
    if (it && !closed(it)) snoozeSheet(it, `${it.id}:row`);
  }

  function flagSelected() {
    const it = focusedItem() ?? items.get(listRows()[0]?.closest?.('li[data-id]')?.dataset.id);
    if (it) flagSheet(it, `${it.id}:row`);
  }

  function goodSelected() {
    const it = focusedItem() ?? items.get(listRows()[0]?.closest?.('li[data-id]')?.dataset.id);
    if (it) goodSheet(it, `${it.id}:row`);
  }

  function handoffSelected() {
    const it = focusedItem() ?? items.get(listRows()[0]?.closest?.('li[data-id]')?.dataset.id);
    if (it && !closed(it)) handoffSheet(it, `${it.id}:row`);
  }

  function returnSelected() {
    const it = focusedItem() ?? items.get(listRows()[0]?.closest?.('li[data-id]')?.dataset.id);
    if (it && !closed(it)) returnSheet(it, `${it.id}:row`);
  }

  function clearFilters() {
    filter.classes.clear();
    filter.agent = '';
    filter.query = '';
    search.value = '';
    render();
  }

  return {
    render(s, r) { state = s; route = r; render(); },
    shownIds() { return [...order]; },
    // nextAfter is the row to open after acting on id, null when none is
    // left, or undefined when id was not in the list (opened from elsewhere).
    nextAfter(id) { return order.includes(id) || prevOrder.includes(id) ? nextRow(order, prevOrder, id) : undefined; },
    // setAgent narrows the list to one contact, for navigation from Contacts.
    setAgent(name) { filter.agent = name ?? ''; render(); },
    agent() { return filter.agent; },
    focusSearch() { search.focus(); search.select?.(); },
    isSearchTarget(target) { return target === search; },
    clearSearch() { search.value = ''; filter.query = ''; search.blur(); render(); },
    move,
    jump,
    openSelected,
    archiveSelected,
    snoozeSelected,
    flagSelected,
    goodSelected,
    handoffSelected,
    returnSelected,
    clearFilters,
  };
}
