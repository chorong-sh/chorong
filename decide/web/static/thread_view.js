// Thread detail view: header, safe message rendering, approval cards,
// decision options, and the pinned reply box with draft sync. All text is
// set with textContent or text nodes; item text is never parsed as HTML.
import { icon, withIcon, sendButton } from './icons.js';
import { createAttachTray } from './attach_view.js';
import * as api from './api.js';
import { el, btn, keyHint, autosize as fitText } from './dom.js';
import { renderText } from './text_view.js';
import { badgeOf, classLabel, effectiveClass, hasUnread, readCovers, deadlineLabel, lastStamp, isHandedOff, ownerDisplay, noReplyLabel, archivedLabel, keepsSettled } from './inbox_model.js';
import { renderUI, attachmentGallery } from './ui_view.js';
import { lightboxItems, openLightbox } from './lightbox.js';
import { inputSummary } from './ui_model.js';
import {
  openAtIndex, newDividerLabel, deliveryMark, approvalCardFor, approvalStep, canSendAndArchive, hasOtherWorker,
  routeWarning, replyOnBus, answerPlan, replyPlan, messagesOf, threadText, hhmm, isOpenQuestion, editedLabel,
  closedCard, nearBottom, scrollAfterUpdate, answerLine, closedReplyHint,
} from './thread_model.js';
import { createDraftSync } from './draft_sync.js';
import { loadLocalDraft, saveLocalDraft, busDown } from './store.js';
import { openSheet } from './sheet.js';
import { openSnoozeSheet } from './snooze_sheet.js';
import { openFlagSheet, openGoodSheet } from './flag_sheet.js';
import { moreMenu, SEP } from './more_menu.js';
import { openHandoffSheet, openReturnSheet } from './handoff_sheet.js';

// verbatimCard shows exact text, with a Copy button when onCopy is given.
export const verbatimCard = (text, onCopy) => el('figure', { class: 'verbatim' },
  el('figcaption', {}, el('span', { text: 'Will be posted as written' }),
    ...(onCopy ? [btn('Copy', onCopy, 'verbatim-copy', { 'aria-label': 'Copy quoted text' })] : [])),
  el('pre', { text }));

const pill = (text, cls = '') => el('span', { class: 'pill ' + cls, text });
async function copy(text, toast, what) {
  try { await navigator.clipboard.writeText(text); toast(`Copied ${what}`); } catch { toast('Could not copy'); }
}

export function createThreadView({ root, toast, hint = () => '' }) {
  // A plain click on an attached image opens it in-page; modified clicks
  // keep the link's new tab.
  root.addEventListener?.('click', (e) => {
    const a = e.target?.closest?.('a.ui-attachment');
    if (!a || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    const items = lightboxItems(root.querySelectorAll('a.ui-attachment'));
    const at = items.findIndex((x) => x.src === a.getAttribute('href'));
    if (at < 0) return;
    e.preventDefault();
    openLightbox(items, at, a);
  });
  const tick = setInterval(() => {
    for (const n of root.querySelectorAll?.('.edited[data-updated-at]') ?? []) n.textContent = editedLabel({ updatedAt: n.dataset.updatedAt }).text;
  }, 30000);
  tick?.unref?.(); // node tests: never keep the process alive
  let cur = null; // the open thread
  let state = null;

  const draftOf = (id) => (state?.drafts ?? []).find((d) => d.key === 'reply:' + id) ?? null;
  const itemOf = (id) => state?.items.find((x) => x.id === id) ?? null;

  // The pane scrolls on desktop; on phones the page does.
  const scroller = () => {
    const y = typeof getComputedStyle === 'function' ? getComputedStyle(root).overflowY : '';
    return y === 'auto' || y === 'scroll' ? root : (document.scrollingElement ?? root);
  };
  const toBottom = () => { const s = scroller(); s.scrollTop = s.scrollHeight; };
  const hidePillAtBottom = () => { if (cur && !cur.refs.pill.hidden && nearBottom(scroller())) cur.refs.pill.hidden = true; };
  root.addEventListener('scroll', hidePillAtBottom);
  window.addEventListener('scroll', hidePillAtBottom);

  // ---- answering ----
  // valuesFor reads the open question's input components, if it has any.
  const valuesFor = (target) => (cur && target?.id === cur.id && cur.uiValues ? cur.uiValues() : null);

  async function submitAnswer(target, value) {
    try {
      const res = await api.answer(target.id, answerPlan(target, value, '', valuesFor(target)).body);
      cur.notice = res.notifyError ? `Answer saved, but notifying the agent failed: ${res.notifyError}` : '';
      toast(`Answered ${target.id}: ${value}`);
      if (cur) { cur.sentByMe = true; update(); }
      return;
    } catch (e) {
      const msg = e?.data?.error;
      toast(api.conflict(e) ? `Not sent: ${msg}. Review and try again.` : (msg || 'Could not send. Try again.'));
      if (cur?.approval?.id === target.id) cur.approval = { id: target.id, mode: 'idle' };
      if (cur?.sending?.id === target.id) cur.sending = null;
    }
    if (cur) update();
  }

  function startPending(target, value) {
    cur.pending = { item: target, value };
    cur.refs.ta.focus();
    updateReplyChrome();
  }

  // A confirm button ignores clicks this soon after it appears, so a double
  // click on Approve cannot also confirm.
  const CONFIRM_ARM_MS = 600;

  // approvalBubble is an open approval as my pending answer at the end of the
  // thread: the exact text, then Approve, Edit and Decline. Approve and
  // Decline turn the bubble into a confirm step in place.
  function approvalBubble(card, it) {
    if (cur.approval?.id !== card.id) cur.approval = { id: card.id, mode: 'idle' };
    const step = (ev) => {
      const next = approvalStep(cur.approval, ev);
      cur.approval = { ...next, id: card.id, armedAt: Date.now() + CONFIRM_ARM_MS };
      if (next.mode === 'sent') submitAnswer(card, next.value);
      else update();
      if (next.mode !== 'idle') cur.refs.body.querySelectorAll('.approval-confirm')[0]?.focus();
    };
    const { mode } = cur.approval;
    const confirming = mode === 'approve' || mode === 'decline';
    const actions = confirming
      ? [btn(mode === 'approve' ? 'Confirm Approve' : 'Confirm Decline', () => {
          if (Date.now() >= cur.approval.armedAt) step('confirm');
        }, 'option approval-confirm' + (mode === 'approve' ? ' primary' : ' danger')),
        btn('Cancel', () => step('cancel'), 'option')]
      : [btn('Approve', () => step('approve'), 'option primary'),
        btn('Edit', () => startPending(card, 'edit'), 'option'),
        btn('Decline', () => step('decline'), 'option')];
    for (const b of actions) b.disabled = mode === 'sent';
    const li = el('li', { class: 'msg mine pending-answer approval-answer', 'aria-label': `Approval ${card.id}` },
      el('div', { class: 'msg-head' }, el('span', { class: 'who', text: confirming ? `${mode === 'approve' ? 'Approve' : 'Decline'} ${card.id}?` : 'Your answer' })),
      ...(card.id !== it.id && card.question ? [renderText(card.question)] : []),
      ...(confirming && mode === 'approve' ? [el('p', { class: 'option-hint', text: 'This authorizes the exact text below.' })] : []),
      card.verbatim ? quoteCard(card.verbatim) : verbatimCard('(no exact text attached)'),
      el('div', { class: 'approval-actions', role: 'group', 'aria-label': 'Approval' }, ...actions));
    li.addEventListener('keydown', (e) => {
      if (e.key !== 'Escape' || !confirming) return;
      e.preventDefault(); e.stopPropagation();
      step('cancel');
    });
    return li;
  }

  // answerBubble shows an open question's options as my pending answer at
  // the end of the thread, one row per option. With text in the composer a
  // row answers with that text as its note.
  function answerBubble(it) {
    const rows = el('div', { class: 'answer-options', role: 'group', 'aria-label': 'Options' });
    // The save can take seconds on a busy disk, so the choice shows at once
    // and survives re-renders until the item changes.
    const sending = cur.sending?.id === it.id && cur.sending.at === it.lastMessageAt ? cur.sending.key : null;
    for (const o of it.options) {
      const row = btn('', () => {
        if (cur.refs.ta.value.trim()) { cur.pending = { item: it, value: o.key }; send(false); return; }
        cur.sending = { id: it.id, key: o.key, at: it.lastMessageAt };
        update();
        submitAnswer(it, o.key);
      }, 'option', { 'aria-label': `Answer ${o.key}: ${o.label}${o.recommended ? ' (recommended)' : ''}` });
      row.disabled = sending !== null;
      row.classList.toggle('chosen', o.key === sending);
      row.append(el('kbd', { class: 'key mono', text: o.key }), el('span', { class: 'label', text: o.label }),
        ...(o.recommended ? [el('span', { class: 'rec', text: 'Recommended' })] : []));
      rows.append(row);
    }
    return el('li', { class: 'msg mine pending-answer' },
      el('div', { class: 'msg-head' }, el('span', { class: 'who', text: 'Your answer' })),
      rows, el('p', { class: 'muted option-hint', text: sending ? 'Sending…' : 'Type in the reply box first to add a note' }));
  }

  function closedOutcomeCard(card) {
    const head = el('div', { class: 'closed-card-head' },
      el('span', { class: 'closed-card-icon', 'aria-hidden': 'true', text: card.icon }),
      el('span', { class: 'closed-card-title', text: card.title }),
      ...(card.time ? [el('span', { class: 'closed-card-sep', 'aria-hidden': 'true', text: '·' }), el('time', { text: card.time })] : []));
    const body = card.body ? [el('div', { class: 'closed-card-body', text: card.body })] : [];
    return el('section', {
      class: `closed-card closed-card-${card.kind}`,
      'aria-label': card.time ? `${card.title} · ${card.time}` : card.title,
    }, head, ...body);
  }

  function typeInPanel(it) {
    return el('section', { class: 'type-in', 'aria-label': 'Type in' },
      el('p', {}, 'Type this where: ', el('strong', { text: it.where || '(unspecified)' })),
      el('pre', { class: 'type-text', text: it.typeText }),
      btn('Copy exact text', () => copy(it.typeText, toast, 'text'), 'primary'));
  }

  const quoteCard = (text) => verbatimCard(text, () => copy(text, toast, 'quoted text'));

  // ---- header and overflow ----
  // threadActions is the header's ⋮ menu: act on the thread, file it,
  // then copy it out. Closed threads can't be handed off, archived or snoozed.
  function threadActions(it) {
    const id = it.id;
    const isClosed = it.state === 'done' || it.state === 'done-unread' || it.state === 'withdrawn';
    const act = [];
    if (!isClosed) {
      act.push({ text: 'Hand off', label: `Hand off ${id}`, hint: hint('detail.handoff'), run: () => handoffTarget(it) });
      if (isHandedOff(it)) act.push({ text: 'Return', label: `Return ${id} to ${it.manager}`, hint: hint('detail.return'), run: () => returnTarget(it) });
    }
    act.push({ text: el('span', { class: 'act-icon' }, icon('good'), 'Good'), label: `Thumbs up ${id}`, hint: hint('detail.good'), run: () => goodTarget(it, null) },
      { text: 'Flag', label: `Flag ${id}`, hint: hint('detail.flag'), run: () => flagTarget(it, null) });
    const file = it.state === 'done' || it.state === 'withdrawn' ? [] : [
      { text: 'Archive with note', label: `Archive ${id} with a note`, run: () => doneSheet(it) },
      { text: it.snoozedUntil ? 'Snooze / Unsnooze' : 'Snooze', label: `Snooze ${id}`, run: () => snoozeSheet(it) },
    ];
    file.push({ text: 'Forward', label: `Forward ${id}`, run: () => { location.hash = '#/compose/' + encodeURIComponent(id); } });
    return [...act, SEP, ...file, SEP,
      { text: 'Copy ID', label: `Copy ID of ${id}`, run: () => copy(id, toast, 'ID') },
      { text: 'Copy Link', label: `Copy link to ${id}`, run: () => copy(`${location.origin}/#/item/${encodeURIComponent(id)}`, toast, 'link') },
      { text: 'Copy Thread', label: `Copy thread ${id}`, run: () => copy(threadText(it), toast, 'thread') }];
  }
  function doneSheet(it) {
    const input = el('input', { type: 'text', id: 'outcome', 'aria-label': 'Outcome', placeholder: 'Outcome (optional)', maxlength: '2000' });
    openSheet({ title: `Done with ${it.id}`, body: [input], actions: [{
      label: 'Mark done', primary: true,
      run: async () => {
        try { await api.done(it.id, input.value.trim()); toast(`Done ${it.id}`); } catch { toast('Could not mark done. Try again.'); }
      } }] });
  }
  async function archiveItem(it) {
    if (!it || it.state === 'done' || it.state === 'withdrawn') return;
    try {
      await api.archive(it.id, lastStamp(it));
      toast(`Archived ${it.id}`);
    } catch (e) {
      toast(api.newerMessage(e) ? 'New message arrived — review before archiving' : 'Could not archive. Try again.');
    }
  }

  function snoozeSheet(it) {
    openSnoozeSheet({
      title: `Snooze ${it.id}`,
      pick: async (b) => { try { await api.snooze(it.id, b); toast(`Snoozed ${it.id}`); } catch (e) { toast(e?.data?.error ?? 'Could not snooze.'); } },
      unsnooze: it.snoozedUntil ? async () => { try { await api.unsnooze(it.id); toast(`Unsnoozed ${it.id}`); } catch { toast('Could not unsnooze.'); } } : null,
    });
  }

  async function flagTarget(it, msgIndex = null) {
    let list = state?.reasons ?? [];
    if (!list.length) {
      try { list = (await api.reasons())?.reasons ?? []; } catch { list = []; }
    }
    openFlagSheet({
      item: it,
      messageIndex: msgIndex,
      reasons: list,
      onSubmit: async (body) => {
        const res = await api.flag(it.id, body);
        const reopened = res?.event?.reopenedItemId;
        if (reopened) {
          toast(res.notifyError
            ? `Reopened ${reopened} (notifying manager failed: ${res.notifyError})`
            : `Flagged ${it.id} — reopened ${reopened}`);
        } else {
          toast(`Flagged ${it.id}`);
        }
      },
    });
  }

  function goodTarget(it, msgIndex = null) {
    openGoodSheet({
      item: it,
      messageIndex: msgIndex,
      onSubmit: async (body) => {
        await api.good(it.id, body);
        toast(`Recorded thumbs-up for ${it.id}`);
      },
    });
  }

  async function handoffTarget(it) {
    if (!it || it.state === 'done' || it.state === 'done-unread' || it.state === 'withdrawn') return;
    let contacts = [];
    try { contacts = (await api.get('/contacts'))?.contacts ?? []; } catch { contacts = []; }
    openHandoffSheet({
      item: it,
      contacts,
      onSubmit: async (body) => {
        const res = await api.handoff(it.id, body);
        if (cur) cur.notice = res.notifyError ? `Handed off, but notifying failed: ${res.notifyError}` : '';
        toast(`Handed off ${it.id} to ${body.to}`);
        if (cur) update();
      },
    });
  }

  function returnTarget(it) {
    if (!it || it.state === 'done' || it.state === 'done-unread' || it.state === 'withdrawn') return;
    if (!isHandedOff(it)) {
      toast(`${it.id} is not handed off.`);
      return;
    }
    openReturnSheet({
      item: it,
      onSubmit: async (body) => {
        const res = await api.returnItem(it.id, body);
        if (cur) cur.notice = res.notifyError ? `Returned, but notifying manager failed: ${res.notifyError}` : '';
        toast(`Returned ${it.id} to ${it.manager}`);
        if (cur) update();
      },
    });
  }

  function header(it) {
    const cls = badgeOf(it);
    const pills = [pill(it.state)];
    const dl = it.deadline ? deadlineLabel(it.deadline, Date.now()) : '';
    if (dl) pills.push(pill(dl, dl.startsWith('overdue') ? 'bad' : ''));
    const archived = archivedLabel(it, keepsSettled(state ?? {}));
    if (archived) pills.push(pill(archived, 'archived'));
    if (it.snoozedUntil && Date.parse(it.snoozedUntil) > Date.now()) {
      pills.push(pill('snoozed until ' + new Date(it.snoozedUntil).toLocaleString([], { weekday: 'short', hour: '2-digit', minute: '2-digit' }), 'warn'));
    }
    const noReply = noReplyLabel(it, Date.now());
    if (noReply) pills.push(pill(noReply, 'no-reply'));
    return el('header', { class: 'thread-head' },
      el('a', { class: 'back', href: '#/inbox', 'aria-label': 'Back to inbox', text: '←' }),
      el('span', { class: 'cls cls-' + cls, text: classLabel(it), title: effectiveClass(it) }),
      el('span', { class: 'mono id', text: it.id }),
      el('span', { class: 'owner', text: ownerDisplay(it) }),
      ...(it.worker ? [pill(`Working on it: ${it.worker}`, 'warn')] : []),
      ...pills,
      el('span', { class: 'thread-menu' }, ...moreMenu({ id: `thread-menu-${it.id}`, label: `More actions ${it.id}`, actions: threadActions(it) })));
  }

  // ---- messages ----
  // editedMark shows when a message was last edited in place; the text
  // ages with the clock between updates.
  function editedMark(m) {
    const l = editedLabel(m);
    return l ? [el('span', { class: 'edited', 'data-updated-at': m.updatedAt, title: l.title, text: l.text })] : [];
  }

  function messageItem(it, m, idx) {
    const mark = deliveryMark(it, m);
    const agentMsg = m.author !== 'human' && m.author !== 'system';
    const n = idx + 1;
    const msgActions = agentMsg ? [el('span', { class: 'msg-actions' }, ...moreMenu({
      id: `msg-menu-${it.id}-${n}`, label: `More actions for message ${n}`, actions: [
        { text: el('span', { class: 'act-icon' }, icon('good'), 'Good'), label: `Thumbs up message ${n}`, run: () => goodTarget(it, idx) },
        { text: 'Flag', label: `Flag message ${n}`, run: () => flagTarget(it, idx) },
      ] }))] : [];
    const head = el('div', { class: 'msg-head' },
      el('span', { class: 'who', text: m.by || m.author }),
      el('time', { text: hhmm(m.time) }),
      ...editedMark(m),
      ...(mark ? [el('span', { class: 'mark' + (mark.startsWith('failed') ? ' bad' : ''), text: mark })] : []),
      ...msgActions);
    const li = el('li', { class: 'msg' + (m.author === 'human' ? ' mine' : '') }, head);
    const ans = answerLine(m);
    if (ans) li.append(el('p', { class: 'answer-line' }, el('kbd', { class: 'key mono', text: ans.key }), ...(ans.label ? [' ', ans.label] : [])));
    for (const line of m.values ? inputSummary(it.ui, m.values) : []) li.append(el('p', { class: 'muted ui-answer-value', text: line }));
    const rich = m.ui ? renderUI(m.ui, { ...(idx === 0 ? askInputs(it) : { disabled: true }), attachments: m.attachments }) : null;
    if (rich && idx === 0 && isOpenQuestion(it)) cur.uiValues = rich.uiValues;
    const text = ans ? ans.rest : m.text;
    if (rich) li.append(rich);
    else if (text) li.append(renderText(text));
    const gallery = attachmentGallery(m.attachments, rich ? m.ui : null);
    if (gallery) li.append(gallery);
    if (m.verbatim) li.append(quoteCard(m.verbatim));
    return li;
  }

  // askInputs fills the question body's inputs: the draft while the
  // question is open, what was sent once it is answered.
  function askInputs(it) {
    if (isOpenQuestion(it)) return { values: cur.uiDraft };
    return { values: it.answer?.values ?? null, disabled: true };
  }

  function messages(it) {
    const list = el('ol', { class: 'messages' });
    messagesOf(it).forEach((m, i) => {
      if (i === cur.dividerIdx) {
        const d = el('li', { class: 'divider', role: 'separator', text: cur.dividerLabel });
        cur.dividerEl = d;
        list.append(d);
      }
      list.append(messageItem(it, m, i));
    });
    return list;
  }

  // ---- updating ----
  function update() {
    const it = itemOf(cur.id);
    if (!it) return;
    cur.item = it;
    if (cur.uiValues) cur.uiDraft = cur.uiValues();
    cur.uiValues = null;
    const card = approvalCardFor(state.items, it);
    cur.dividerEl = null;
    const atBottom = nearBottom(scroller());
    const count = it.messages?.length ?? 0;
    const parts = [];
    if (cur.notice) parts.push(el('p', { class: 'notice error', role: 'alert', text: cur.notice }));
    const closed = closedCard(it);
    if (closed) parts.push(closedOutcomeCard(closed));
    if (it.kind === 'type-in' && it.state === 'open' && it.typeText) parts.push(typeInPanel(it));
    const w = routeWarning(it);
    if (w) parts.push(el('p', { class: 'muted', text: w }));
    if (it.digestDate && it.question) parts.push(el('h2', { class: 'digest-title', text: it.question }));
    const thread = messages(it);
    if (card) thread.append(approvalBubble(card, it));
    else if (it.kind === 'relay' && it.state === 'open' && it.options?.length && effectiveClass(it) !== 'approval') thread.append(answerBubble(it));
    parts.push(thread);
    cur.refs.head.replaceChildren(...header(it).childNodes);
    cur.refs.body.replaceChildren(...parts);
    if (cur.shown >= 0) {
      const newMessages = count - cur.shown;
      const act = scrollAfterUpdate({ sentByMe: cur.sentByMe, atBottom, newMessages });
      if (newMessages > 0) cur.sentByMe = false;
      if (act === 'bottom') { toBottom(); cur.refs.pill.hidden = true; } else if (act === 'pill') cur.refs.pill.hidden = false;
    }
    cur.shown = count;
    // A closed item counts as read once opened, even when its last message
    // is mine, so the auto-archive sweep can take it out of the inbox.
    const closedUnread = it.state === 'done-unread' && !readCovers(it) && !cur.markedClosed;
    if (closedUnread || (hasUnread(it) && (it.messages?.length ?? 0) > cur.markedCount)) {
      cur.markedCount = it.messages?.length ?? 0;
      cur.markedClosed = it.state === 'done-unread';
      api.markRead(it.id).catch(() => {});
    }
    syncRemoteDraft();
    updateReplyChrome();
  }

  // A draft saved by another client shows up through the event stream.
  function syncRemoteDraft() {
    const d = draftOf(cur.id);
    const s = cur.sync.state();
    if (!d || d.rev <= s.baseRev || s.dirty) {
      if (d && s.dirty && d.rev > s.baseRev) cur.sync.flush(); // surfaces a conflict
      return;
    }
    cur.sync.adopt(d);
    if (document.activeElement !== cur.refs.ta || cur.refs.ta.value === '') {
      cur.refs.ta.value = d.text;
      autosize();
    }
  }

  // ---- reply box ----
  const autosize = () => fitText(cur.refs.ta);

  function updateReplyChrome() {
    const { ta, form, archiveBtn, chip, banner } = cur.refs;
    const empty = ta.value.trim() === '' && !cur.refs.attach.count();
    const focused = form.contains(document.activeElement);
    form.classList.toggle('collapsed', empty && !focused && !cur.pending);
    archiveBtn.hidden = !canSendAndArchive(cur.item, cur.pending);
    chip.hidden = !cur.pending;
    chip.replaceChildren();
    if (cur.pending) {
      chip.append(el('span', { text: `Answering ${cur.pending.item.id} with: ${cur.pending.value}` }),
        withIcon(btn('', () => { cur.pending = null; updateReplyChrome(); }, 'x', { 'aria-label': 'Cancel pending answer' }), 'x'));
    }
    const s = cur.sync.state();
    const notes = [];
    if (s.status === 'conflict' && s.conflicts.length) {
      const c = s.conflicts[0];
      notes.push(el('div', { class: 'draft-banner', role: 'alert' },
        el('p', { text: `Another client saved a different draft${c.updatedBy ? ' (' + c.updatedBy + ')' : ''}.` }),
        el('pre', { class: 'conflict-text', text: c.text }),
        el('div', { class: 'row-btns' },
          btn('Keep current', () => resolve('keep')), btn('Use other', () => resolve('other')),
          btn('Merge both', () => resolve('merge')))));
    }
    if (s.status === 'error') {
      notes.push(el('div', { class: 'draft-banner', role: 'alert' },
        el('p', { text: 'Could not save the draft. Your text is kept on this device.' }),
        btn('Retry', () => cur.sync.retry())));
    }
    if (cur.sendError) {
      notes.push(el('div', { class: 'draft-banner', role: 'alert' },
        el('p', { text: cur.sendError.text }), btn('Retry', () => send(cur.sendError.archive))));
    }
    const closedHint = closedReplyHint(cur.item);
    if (closedHint) {
      notes.push(el('p', { class: 'muted reply-hint', role: cur.closedArmed ? 'alert' : null,
        text: closedHint.text + (cur.closedArmed ? ' Press Enter again or click Send anyway.' : '') }));
    }
    cur.refs.send.disabled = !!cur.sending || (empty && !cur.pending);
    archiveBtn.disabled = !!cur.sending || empty;
    labelSend();
    banner.replaceChildren(...notes);
  }

  function labelSend() {
    const archiveKey = hint('compose.sendAndArchive');
    cur.refs.archiveBtn.setAttribute('title', archiveKey ? `Send & Archive (${archiveKey})` : 'Send & Archive');
    const text = cur.closedArmed ? 'Send anyway' : 'Send';
    const key = hint('compose.send');
    cur.refs.send.setAttribute('aria-label', text);
    cur.refs.send.setAttribute('title', key ? `${text} (${key})` : text);
  }

  async function resolve(action) {
    try {
      const next = await cur.sync.resolve(action, cur.refs.ta.value);
      cur.refs.ta.value = next;
      saveLocalDraft('reply:' + cur.id, next).catch(() => {});
      autosize();
    } catch { toast('Could not resolve the draft conflict. Try again.'); }
    updateReplyChrome();
  }

  // send walks the checks the TUI makes, in order: owner/worker route, then
  // bus down, then the write.
  function send(andArchive) {
    const it = cur.item;
    const text = cur.refs.ta.value;
    const { attach } = cur.refs;
    if (text.trim() === '' && !cur.pending && !attach.count()) return;
    if (attach.busy()) { toast('Wait for the images to finish uploading.'); return; }
    if (cur.pending && attach.count()) { toast('Send the answer first; images go with a reply.'); return; }
    // A reply nobody may read waits for a second Enter or Send anyway.
    if (!cur.pending && closedReplyHint(it)?.confirm && !cur.closedArmed) {
      cur.closedArmed = true;
      updateReplyChrome();
      return;
    }
    cur.sendError = null;
    const plain = !cur.pending && !(isOpenQuestion(it) && it.freeText);
    const go = (route) => {
      const ask = () => deliver(andArchive, route);
      if (replyOnBus(it, route) && busDown(state.busHealth)) {
        openSheet({
          title: "The bus is down. This message will wait until it's fixed.",
          actions: [{ label: 'Send anyway', primary: true, run: ask }],
        });
      } else ask();
    };
    if (plain && hasOtherWorker(it) && !cur.route) {
      openSheet({
        title: routeWarning(it),
        actions: [
          { label: `Send to ${it.worker} (worker)`, primary: true, run: () => go('worker') },
          { label: 'Send to both', run: () => go('both') },
          { label: `Send to ${it.owner} (owner only)`, run: () => go('owner') },
        ],
      });
      return;
    }
    go(plain ? cur.route : '');
  }

  async function deliver(andArchive, route) {
    const it = cur.item;
    const plan = replyPlan(it, cur.refs.ta.value, { route, pending: cur.pending, values: valuesFor(cur.pending?.item ?? it), attachments: cur.refs.attach.refs() });
    cur.sending = true;
    updateReplyChrome();
    try {
      const res = await (plan.op === 'answer' ? api.answer(plan.id, plan.body) : api.reply(plan.id, plan.body));
      cur.notice = res.notifyError ? `Sent, but notifying the agent failed: ${res.notifyError}` : '';
      cur.refs.ta.value = '';
      cur.refs.attach.clear();
      cur.pending = null;
      cur.route = '';
      cur.sentByMe = true;
      cur.closedArmed = false;
      autosize();
      await cur.sync.discard();
      if (andArchive) {
        try { await api.archive(it.id, lastStamp(res.item ?? it)); toast(`Sent and archived ${it.id}`); } catch { toast('Sent, but could not archive.'); }
      }
    } catch (e) {
      const msg = e?.data?.error;
      cur.sendError = { text: api.conflict(e) ? `Not sent: ${msg}. Your text is kept.` : (msg ? `Not sent: ${msg}. Your text is kept.` : 'Could not send. Your text is kept.'), archive: andArchive };
    } finally {
      if (cur) { cur.sending = false; update(); }
    }
  }

  function discard() {
    const run = async () => {
      cur.refs.ta.value = '';
      cur.refs.attach.clear();
      cur.pending = null;
      autosize();
      await cur.sync.discard();
      updateReplyChrome();
    };
    if (cur.refs.ta.value.split('\n').length > 3) {
      openSheet({ title: 'Discard this draft?', actions: [{ label: 'Discard', danger: true, run }] });
    } else run();
  }

  function buildReply() {
    const ta = el('textarea', { class: 'reply-text', rows: '1', placeholder: 'Reply…', 'aria-label': 'Reply', maxlength: '60000' });
    const send_ = sendButton();
    const archiveBtn = el('button', { type: 'button', class: 'reply-archive', hidden: true, 'aria-label': 'Send & Archive', title: 'Send & Archive' }, icon('archive'));
    archiveBtn.addEventListener('click', () => send(true));
    const chip = el('div', { class: 'pending-chip', hidden: true });
    const banner = el('div', { class: 'reply-banners' });
    const attach = createAttachTray({ toast, onChange: () => { if (cur?.refs.attach === attach) updateReplyChrome(); } });
    const pill = btn('New message ↓', () => { toBottom(); pill.hidden = true; }, 'new-pill');
    pill.hidden = true;
    const row = el('div', { class: 'reply-row' }, ...(attach.button ? [attach.button] : []), el('div', { class: 'reply-field' }, ta, send_), archiveBtn);
    const form = el('form', { class: 'reply collapsed', autocomplete: 'off' }, pill, banner, chip, attach.tray, row, attach.input);
    attach.listen(ta, form);
    form.addEventListener('submit', (e) => { e.preventDefault(); send(false); });
    ta.addEventListener('input', () => {
      cur.sync.edit(ta.value);
      autosize();
      updateReplyChrome();
    });
    form.addEventListener('focusin', updateReplyChrome);
    form.addEventListener('focusout', () => setTimeout(() => { if (cur) updateReplyChrome(); }, 0));
    return { form, ta, send: send_, archiveBtn, chip, banner, pill, attach };
  }

  function refreshHints() {
    if (!cur) return;
    labelSend();
  }

  // ---- lifecycle ----
  function enter(it) {
    const id = it.id;
    const key = 'reply:' + id;
    const refs = { head: el('header', { class: 'thread-head' }), body: el('div', { class: 'thread-body' }) };
    cur = {
      id, item: it, refs, pending: null, route: '', notice: '', sendError: null, markedCount: 0, markedClosed: false,
      dividerIdx: -1, dividerLabel: '', dividerEl: null, sync: null, msgIdx: -1, shown: -1, sentByMe: false, sending: null, closedArmed: false,
    };
    const idx = openAtIndex(it);
    if (idx > 0) { cur.dividerIdx = idx; cur.dividerLabel = newDividerLabel(it.readAt); }
    Object.assign(refs, buildReply());
    cur.sync = createDraftSync({
      key, itemId: id, delay: 1500,
      put: (k, d, base) => api.putDraft(k, d, base),
      remove: (k, cid) => api.removeDraft(k, cid),
      saveLocal: (k, t) => saveLocalDraft(k, t).catch(() => {}),
      setTimer: (fn, ms) => setTimeout(fn, ms), clearTimer: (t) => clearTimeout(t),
      onStatus: () => { if (cur?.id === id) updateReplyChrome(); },
    });
    root.replaceChildren(el('div', { class: 'thread' }, refs.head, refs.body, refs.form));
    const server = draftOf(id);
    if (server) cur.sync.adopt(server);
    refs.ta.value = server?.text ?? '';
    // A buffer on this device that never reached the server wins and is saved.
    loadLocalDraft(key).then((t) => {
      if (cur?.id !== id || typeof t !== 'string' || t.trim() === '' || t === refs.ta.value) return;
      refs.ta.value = t;
      cur.sync.edit(t);
      autosize();
      updateReplyChrome();
    }).catch(() => {});
    update();
    autosize();
    requestAnimationFrame(() => {
      const open = (state.display?.keys?.ui?.openAt ?? 'new') === 'new';
      const target = open ? cur?.dividerEl : null;
      if (target) target.scrollIntoView({ block: 'start' });
      else toBottom();
    });
  }

  function leave() {
    if (!cur) return;
    const c = cur;
    cur = null;
    c.sync.flush();
  }

  document.addEventListener('visibilitychange', () => { if (cur && document.visibilityState === 'hidden') cur.sync.flush(); });
  window.addEventListener('pagehide', () => { cur?.sync.flush(); });

  function scrollTo(where) {
    const bottom = where === 'bottom';
    root.scrollTop = bottom ? root.scrollHeight : 0;
    if (!cur) return;
    const msgs = [...cur.refs.body.querySelectorAll('li.msg')];
    if (msgs.length <= 1) return;
    const next = bottom ? msgs.length - 1 : 0;
    cur.msgIdx = next;
    msgs.forEach((m, i) => m.classList.toggle('msg-active', i === next));
    msgs[next].scrollIntoView({ block: 'nearest' });
  }

  function stepMessage(delta) {
    if (!cur) return;
    const msgs = [...cur.refs.body.querySelectorAll('li.msg')];
    if (!msgs.length) return;
    const prev = cur.msgIdx;
    const next = prev < 0 ? (delta > 0 ? 0 : msgs.length - 1) : Math.max(0, Math.min(msgs.length - 1, prev + delta));
    cur.msgIdx = next;
    msgs.forEach((m, i) => m.classList.toggle('msg-active', i === next));
    msgs[next].scrollIntoView({ block: 'nearest' });
  }

  function answerOption(index) {
    if (!cur) return;
    const buttons = cur.refs.body.querySelectorAll('.pending-answer button.option');
    if (buttons.length) {
      const target = buttons[index - 1];
      if (target && !target.disabled) target.click();
      return;
    }
    const approvalBtns = cur.refs.body.querySelectorAll('.approval-actions button');
    const target = approvalBtns[index - 1];
    if (target && !target.disabled) target.click();
  }

  return {
    render(s, route) {
      state = s;
      if (route.name !== 'item') { leave(); return; }
      const it = itemOf(route.arg);
      if (!it) {
        leave();
        root.replaceChildren(el('p', { class: 'empty', text: 'Item not found.' }));
        return;
      }
      if (cur?.id !== route.arg) { leave(); enter(it); } else update();
    },
    leave,
    refreshHints,
    scrollBy(px) { root.scrollBy?.({ top: px, behavior: 'auto' }); },
    scrollTo,
    stepMessage,
    answerOption,
    focusReply() { cur?.refs.ta.focus(); },
    archive() { return cur ? archiveItem(cur.item) : undefined; },
    snooze() { if (cur && cur.item.state !== 'done' && cur.item.state !== 'withdrawn') snoozeSheet(cur.item); },
    flag() { if (cur) flagTarget(cur.item, cur.msgIdx >= 0 ? cur.msgIdx : null); },
    good() { if (cur) goodTarget(cur.item, cur.msgIdx >= 0 ? cur.msgIdx : null); },
    handoff() { if (cur) handoffTarget(cur.item); },
    returnToManager() { if (cur) returnTarget(cur.item); },
    done() { if (cur && cur.item.state !== 'done' && cur.item.state !== 'withdrawn') doneSheet(cur.item); },
    forward() { if (cur) location.hash = '#/compose/' + encodeURIComponent(cur.item.id); },
    sendReply(andArchive = false) { if (cur) send(andArchive); },
    discardReply() { if (cur) discard(); },
    blurReply() { cur?.refs.ta.blur(); },
    isReplyTarget(target) { return !!cur?.refs?.form?.contains(target); },
  };
}
