// Inbox list view: folders, class chips, search, grouped rows, and
// Archive/Snooze by swipe, button or key. All text is set with
// textContent; item text is never parsed as HTML.
import { icon, sendButton } from './icons.js';
import * as api from './api.js';
import { el, autosize } from './dom.js';
import { moreMenu } from './more_menu.js';
import {
  FOLDERS, CLASS_CHIPS, inboxView, badgeOf, classLabel, hasUnread, effectiveClass, snippet, undelivered,
  draftMark, relativeAge, deadlineLabel, lastStamp, isHandedOff, ownerDisplay, noReplyLabel, keepsSettled,
} from './inbox_model.js';
import { attachSwipe } from './swipe.js';
import { answerPlan } from './thread_model.js';
import { feedPosts, feedFollows, endMargin } from './feed_model.js';
import { renderFeed, fyiGroup } from './feed_view.js';
import { openSnoozeSheet } from './snooze_sheet.js';
import { openFlagSheet, openGoodSheet } from './flag_sheet.js';
import { openHandoffSheet, openReturnSheet } from './handoff_sheet.js';
import { recipientsFrom, channelRecipient, sendBody } from './compose_model.js';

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
  const composer = createFeedComposer({ onShown: () => { if (feedPinned) scrollFeedEnd(); } });
  root.replaceChildren(folderBar, el('div', { class: 'search-row' }, search), chipBar, agentBar, body, composer.root);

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

  // A channel whose name is a compose recipient gets a message box under its
  // feed; Enter sends a new thread to it through the Compose send path.
  function createFeedComposer({ onShown }) {
    const ta = el('textarea', { class: 'reply-text', rows: '1', 'aria-label': 'Message' });
    const send = sendButton();
    const error = el('p', { class: 'error', role: 'alert', hidden: true });
    const form = el('form', { class: 'feed-compose-form', autocomplete: 'off' }, el('div', { class: 'reply-field' }, ta, send));
    const none = el('p', { class: 'muted', hidden: true });
    const box = el('div', { class: 'reply feed-compose', hidden: true }, error, form, none);
    const c = { agent: '', rec: null, ready: false, sending: false, wantFocus: false };
    form.addEventListener('submit', (e) => { e.preventDefault(); sendNow(); });
    const syncSend = () => { send.disabled = c.sending || !ta.value.trim(); };
    ta.addEventListener('input', () => { autosize(ta); syncSend(); });
    const draw = () => {
      const wasHidden = box.hidden;
      box.hidden = !c.agent || !c.ready;
      form.hidden = !c.rec;
      none.hidden = !!c.rec;
      none.textContent = c.rec ? '' : `You can't message ${c.agent} from here.`;
      ta.setAttribute('placeholder', `Message ${c.agent}…`);
      ta.setAttribute('aria-label', `Message ${c.agent}`);
      syncSend();
      if (c.rec && c.wantFocus) { c.wantFocus = false; ta.focus?.(); }
      if (wasHidden && !box.hidden) onShown();
    };
    function show(agent) {
      if (agent === c.agent) { draw(); return; }
      Object.assign(c, { agent, rec: null, ready: false });
      ta.value = '';
      autosize(ta);
      error.hidden = true;
      draw();
      if (!agent) return;
      const done = (r) => { if (c.agent !== agent) return; c.rec = channelRecipient(recipientsFrom(r, state?.targets), agent); c.ready = true; draw(); };
      api.get('/contacts').then(done, () => done(null));
    }
    async function sendNow() {
      const text = ta.value;
      if (!c.rec || c.sending || !text.trim()) return;
      c.sending = true; draw();
      try {
        const res = await api.post('/send', sendBody(c.rec, text));
        ta.value = '';
        autosize(ta);
        error.hidden = true;
        feedSentByMe = true;
        toast(res?.notifyError ? `Sent, but notifying failed: ${res.notifyError}` : `Sent to ${c.rec.name}`);
      } catch (e) {
        error.textContent = e?.data?.error ? `Not sent: ${e.data.error}` : 'Could not send. Try again.';
        error.hidden = false;
      } finally {
        c.sending = false; draw();
      }
    }
    return { root: box, show, send: sendNow, isTarget: (t) => t === ta, focus() { c.wantFocus = true; draw(); } };
  }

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
    const noReply = noReplyLabel(it, now);
    if (noReply) pills.push(pill(noReply, 'no-reply'));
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
      ...(it.flaggedAt ? [el('span', { class: 'flag-mark', role: 'img', 'aria-label': 'flagged', title: 'Flagged', text: '⚑' })] : []),
      el('span', { class: 'when' + (it.deadline && when.startsWith('overdue') ? ' overdue' : ''), text: when })),
    el('span', { class: 'row-bottom' }, el('span', { class: 'q', text: snippet(it) }), ...pills));
    const li = el('li', { class: 'row-wrap', 'data-id': it.id });
    li.append(link);
    // Row actions live in one menu behind a ⋮ button, so they never take
    // row width.
    if (!closed(it)) attachSwipe(li, { onArchive: () => archive(it), onSnooze: () => snoozeSheet(it, `${it.id}:row`) });
    li.append(el('span', { class: 'row-actions' }, ...rowMenu(it, 'row-menu-')));
    return li;
  }

  // rowMenu is a row's ⋮ button and its menu; feed posts reuse it.
  function rowMenu(it, idPrefix) {
    const moreKey = `${it.id}:More`;
    const actions = [];
    if (!closed(it)) {
      actions.push(
        { text: 'Archive', label: `Archive ${it.id}`, hint: hint('list.archive'), run: () => archive(it) },
        { text: 'Snooze', label: `Snooze ${it.id}`, hint: hint('list.snooze'), run: () => snoozeSheet(it, moreKey) });
    }
    actions.push(
      { text: el('span', { class: 'act-icon' }, ...(it.goodAt ? ['✓'] : []), icon('good'), 'Good'), label: `Thumbs up ${it.id}${it.goodAt ? ' (given)' : ''}`, hint: hint('list.good'), run: () => goodSheet(it, moreKey) },
      { text: it.flaggedAt ? '✓ Flag' : 'Flag', label: `Flag ${it.id}${it.flaggedAt ? ' (flagged)' : ''}`, hint: hint('list.flag'), run: () => flagSheet(it, moreKey) });
    return moreMenu({ id: idPrefix + it.id, label: `More actions ${it.id}`, dataK: moreKey, actions });
  }

  let feedAgent = '';
  let feedCount = 0;
  let feedPinned = false;
  let feedSentByMe = false;
  // The feed's newest post, the last item of its list.
  const lastPost = () => { const ol = body.lastElementChild; return ol?.tagName === 'OL' ? ol.lastElementChild : null; };
  // feedAtEnd: the newest post is in view above the message box.
  function feedAtEnd() {
    const p = lastPost();
    if (!p?.getBoundingClientRect) return false;
    const limit = composer.root.hidden ? globalThis.innerHeight : composer.root.getBoundingClientRect().top;
    return p.getBoundingClientRect().bottom <= limit + 8;
  }
  function scrollFeedEnd() {
    const p = lastPost();
    if (!p?.scrollIntoView) return;
    const box = composer.root;
    const bottom = parseFloat(globalThis.getComputedStyle?.(box)?.bottom) || 0;
    p.style.scrollMarginBottom = endMargin({ hidden: box.hidden, height: box.offsetHeight ?? 0, bottom }) + 'px';
    p.scrollIntoView({ block: 'end' });
  }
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

  function render() {
    if (!state) return;
    const folder = folderOf(route);
    const view = inboxView(state.items, { folder, classes: [...filter.classes], query: filter.query, agent: filter.agent, keepSettled: keepsSettled(state) });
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
      const posts = feedPosts(state.items, filter.agent, folder, Date.now(), keepsSettled(state));
      const opened = feedAgent !== filter.agent;
      const wasAtEnd = !opened && feedAtEnd();
      body.replaceChildren(posts.length
        ? renderFeed(posts, { onAnswer: answerFromFeed, menu: (it) => rowMenu(it, 'post-menu-'), current: route.name === 'item' ? route.arg : '' })
        : el('p', { class: 'empty', text: `Nothing from ${filter.agent} in ${folderName}.` }));
      const added = opened ? 0 : posts.length - feedCount;
      feedAgent = filter.agent;
      feedCount = posts.length;
      const follow = feedFollows({ opened, wasAtEnd, added, sentByMe: feedSentByMe });
      if (added > 0) feedSentByMe = false;
      feedPinned = follow || wasAtEnd;
      if (follow) scrollFeedEnd();
      composer.show(filter.agent);
      return;
    }
    feedAgent = '';
    feedPinned = false;
    composer.show('');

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
    // setAgent narrows the list to one contact, for navigation from Contacts.
    setAgent(name) { filter.agent = name ?? ''; render(); },
    agent() { return filter.agent; },
    focusSearch() { search.focus(); search.select?.(); },
    isSearchTarget(target) { return target === search; },
    isComposerTarget: (target) => composer.isTarget(target),
    sendComposer: () => composer.send(),
    // focusComposer opens with the channel's message box focused.
    focusComposer() { composer.focus(); },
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
