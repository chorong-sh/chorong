// Pure thread model. It mirrors devtools/decide: mark.go (delivery marks),
// inbox.go (ApprovalCard), worker.go (ReplyTargets, RouteWarning),
// tui/model.go (isOpenQuestion, canSendAndArchive) and tui/drafts.go
// (formatMergeConflict). No DOM here: it runs under node for tests.
import { formatUpdatedAgo } from './status_model.js';
import { lastStamp } from './inbox_model.js';

const ms = (t) => {
  const n = typeof t === 'number' ? t : Date.parse(t);
  return Number.isNaN(n) ? 0 : n;
};
// A zero Go time marshals as 0001-01-01; treat it like a missing one.
const hasTime = (t) => !!t && ms(t) > 0 && !String(t).startsWith('0001-');
const pad = (n) => String(n).padStart(2, '0');
export function hhmm(t) {
  const d = new Date(t);
  return `${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

// openAtIndex is the index of the first message from someone else that is
// newer than the previous read, or -1 when nothing is new. Your own and
// system messages are never "new".
export function openAtIndex(it) {
  const msgs = it?.messages ?? [];
  const seen = hasTime(it?.readAt) ? ms(it.readAt) : 0;
  return msgs.findIndex((m) => m.author !== 'human' && m.author !== 'system' && ms(m.time) > seen);
}

export const newDividerLabel = (readAt) =>
  hasTime(readAt) ? `── new since ${hhmm(readAt)} ──` : '── new ──';

// --- delivery marks (mark.go) ---
const heldText = (reason) => {
  switch (reason) {
  case 'transport unreachable': return 'bus down';
  case 'composer busy': return 'target composer busy';
  case 'other': return '';
  }
  return reason ?? '';
};

const deliveryFor = (it, d, at) => {
  if (hasTime(d.message)) return ms(d.message) === ms(at);
  return hasTime(it.answeredAt) && ms(at) === ms(it.answeredAt) && ms(d.at) >= ms(it.answeredAt);
};

// deliveryMark is the mark text beside a human message, or '' for none.
export function deliveryMark(it, msg) {
  if (!it || msg?.author !== 'human' || !hasTime(msg.time)) return '';
  const list = it.delivery ?? [];
  for (let i = list.length - 1; i >= 0; i--) {
    const d = list[i];
    const state = d.outcome === 'queued' ? 'waiting' : d.outcome;
    if (state === 'resend' || !deliveryFor(it, d, msg.time)) continue;
    switch (state) {
    case 'waiting': {
      const r = heldText(d.reason);
      return r ? `waiting: ${r}` : 'waiting';
    }
    case 'delivered': {
      const at = hasTime(d.deliveredAt) ? d.deliveredAt : d.at;
      const mins = Math.round((ms(at) - ms(d.at)) / 60000);
      return `delivered ${hhmm(at)}` + (mins > 0 ? `, ${mins} min late` : '');
    }
    case 'failed': return d.error ? `failed: ${d.error}` : 'failed';
    case 'held': {
      const detail = d.reason || d.error;
      return detail ? `held: ${detail}` : 'held';
    }
    }
    return state;
  }
  return '';
}

// --- approvals and questions ---
const cls = (it) => it.class || 'decision';

// approvalCardFor is the open approval to act on for it: it itself when
// it is an open approval, else the newest open approval filed under it. An
// answered approval stays answered when an agent's later reply reopens it
// as a notification, so it gets no card.
const awaitsApproval = (a) => a.state === 'open' && !a.answer;
export function approvalCardFor(items, it) {
  if (!it) return null;
  if (cls(it) === 'approval') return awaitsApproval(it) ? it : null;
  let best = null;
  for (const c of items ?? []) {
    if (c.parent !== it.id || cls(c) !== 'approval' || !awaitsApproval(c)) continue;
    if (!best || ms(lastStamp(c)) >= ms(lastStamp(best))) best = c;
  }
  return best;
}

// approvalStep moves the approval bubble between idle, confirming an approve
// or a decline, and sent. Only confirm sends, and only while confirming, so
// an approval always takes a second, deliberate click on the exact text.
export function approvalStep(s, ev) {
  if (s.mode === 'sent') return s;
  if (ev === 'cancel') return { mode: 'idle' };
  if (ev === 'approve' || ev === 'decline') return s.mode === 'idle' ? { mode: ev } : s;
  if (ev === 'confirm' && (s.mode === 'approve' || s.mode === 'decline')) {
    return { mode: 'sent', value: s.mode === 'approve' ? 'yes' : 'no' };
  }
  return s;
}

export const isOpenQuestion = (it) => !!it && it.kind === 'relay' && it.state === 'open'
  && ((it.options?.length ?? 0) > 0 || !!it.freeText);

// closedCard returns { kind, icon, title, time, body } for a relay
// question closed or withdrawn without an answer, or null otherwise.
export function closedCard(it) {
  if (!it || it.kind !== 'relay' || it.answer) return null;
  if (!(it.options?.length) && !it.freeText) return null;
  if (it.state !== 'done' && it.state !== 'done-unread' && it.state !== 'withdrawn') return null;
  const owner = it.owner || 'owner';
  if (it.state === 'withdrawn') {
    const body = String(it.reason ?? it.outcome ?? '').replace(/\r\n?/g, '\n').trim();
    const at = hasTime(it.withdrawnAt) ? it.withdrawnAt : it.doneAt;
    return {
      kind: 'withdrawn',
      icon: '↩️',
      title: `Withdrawn by ${owner}`,
      time: hasTime(at) ? hhmm(at) : '',
      body,
    };
  }
  const body = String(it.outcome ?? '').replace(/\r\n?/g, '\n').trim();
  const archived = body === 'archived';
  return {
    kind: archived ? 'archived' : 'closed',
    icon: archived ? '📦' : '✅',
    title: `Closed by ${owner}`,
    time: hasTime(it.doneAt) ? hhmm(it.doneAt) : '',
    body,
  };
}

// canSendAndArchive: never on an open question or a pending answer, nor
// on a closed item.
export function canSendAndArchive(it, pendingAnswer) {
  if (!it || pendingAnswer) return false;
  if (it.state === 'done' || it.state === 'done-unread' || it.state === 'withdrawn') return false;
  return !isOpenQuestion(it);
}

// --- routing (worker.go) ---
export const hasOtherWorker = (it) => !!it?.worker && it.worker !== it.owner;

export const routeWarning = (it) => hasOtherWorker(it)
  ? `This reply goes to ${it.owner} (owner); ${it.worker} is working on it.` : '';

const BUS = 'agentbus:';
const busName = (pane) => {
  const t = String(pane ?? '').trim();
  return t.startsWith(BUS) && t.slice(BUS.length).trim() !== '';
};

// replyOnBus: does a reply with this route reach an agentbus recipient?
export function replyOnBus(it, route) {
  if (it?.digestManagers?.length) {
    return it.digestManagers.some((m) => !m.notifyPane || busName(m.notifyPane));
  }
  const worker = hasOtherWorker(it) && (route === 'worker' || route === 'both');
  const panes = [];
  if ((!worker || route === 'both') && !it.notifyClosed) panes.push(it.notifyPane);
  if (worker) panes.push(it.workerNotifyPane || BUS + it.worker);
  return panes.some(busName);
}

// replyReaches mirrors ReplyTargets: does a plain reply have a pane, bus or
// target to go to? ponytail: the config-wide notifyPane is not in the
// item, so with one set this reads "no" for items without their own pane.
function replyReaches(it) {
  if (it?.digestManagers?.length) return true;
  if (String(it.notifyPane ?? '').trim() && !it.notifyClosed) return true;
  return hasOtherWorker(it) && !!(it.workerNotifyPane || it.worker);
}

// closedReplyHint is the line the reply box shows on a closed thread, or
// null. A done thread still stores a reply and delivers it to the agent's
// pane when it has one; with none (an agent that only pulls), nobody may
// read it, so the reply asks to be sent twice. A withdrawn thread refuses
// replies.
export function closedReplyHint(it) {
  if (it.state === 'withdrawn') return { text: 'This thread was withdrawn. decide does not accept a reply here.', confirm: false };
  if ((it.state !== 'done' && it.state !== 'done-unread') || replyReaches(it)) return null;
  return { text: `This thread is closed. ${it.owner} may not see a reply.`, confirm: true };
}

// --- drafts ---
// mergeMarkers is the "Merge both" text, as the TUI writes it.
export function mergeMarkers(current, other, { updatedBy = '', updatedAt = '' } = {}) {
  const nl = (s) => (s !== '' && !s.endsWith('\n') ? s + '\n' : s);
  return `<<<<<<< current\n${nl(current)}=======\n${nl(other)}>>>>>>> ${updatedBy || 'other'} ${updatedAt}`;
}

// --- sends ---
// answerPlan builds the answer request for item it. The conflictCheck makes
// the server refuse it when the item changed since it was shown, so a stale
// approval can never be answered. A blank note is left out.
export function answerPlan(it, value, note = '', values = null) {
  const body = {
    value,
    conflictCheck: {
      baseState: it.state,
      baseMessageCount: it.messages?.length ?? 0,
      baseLastMessageAt: lastStamp(it) ?? null,
      baseAnswered: !!it.answer,
    },
  };
  if (note.trim() !== '') body.note = note;
  if (values && Object.keys(values).length) body.values = values;
  return { op: 'answer', id: it.id, body };
}

// replyPlan decides what Send does: a pending option/edit answer carries the
// text as its note; free text on an open question is the answer; anything
// else is a reply, routed when a route was picked.
export function replyPlan(it, text, { route = '', pending = null, values = null, attachments = [] } = {}) {
  if (pending) return answerPlan(pending.item, pending.value, text, values);
  // An answer carries no images, so text with images goes as a reply.
  if (isOpenQuestion(it) && it.freeText && !attachments.length) return answerPlan(it, text, '', values);
  const body = { text };
  if (route) body.route = route;
  if (attachments.length) body.attachments = attachments;
  return { op: 'reply', id: it.id, body };
}

// threadText is the plain-text copy of a thread, oldest first.
export function threadText(it) {
  const msgs = it.messages?.length ? it.messages : [{ author: it.owner, time: it.createdAt, text: it.question }];
  const lines = [`${it.id} ${it.question ?? ''}`.trim()];
  for (const m of msgs) {
    lines.push('', `${m.by || m.author} ${hhmm(m.time)}:`, m.text ?? '');
    if (m.verbatim) lines.push('---', m.verbatim, '---');
  }
  return lines.join('\n');
}

// messagesOf is the messages to show: the thread, or the ask alone for an
// item that has none yet.
export const messagesOf = (it) => it.messages?.length ? it.messages
  : [{ author: it.owner, time: it.createdAt, text: it.question ?? '', verbatim: it.verbatim }];

// --- chat-style scrolling ---
const BOTTOM_SLACK = 80;

// nearBottom says whether a scroll position is within BOTTOM_SLACK px of
// its end, so the reader is following the conversation.
export const nearBottom = ({ scrollTop, scrollHeight, clientHeight }) =>
  scrollHeight - scrollTop - clientHeight <= BOTTOM_SLACK;

// scrollAfterUpdate decides what a re-render does to the scroll position:
// 'bottom' after my own send or when a message arrives while I follow the
// end, 'pill' when one arrives while I read further up, else 'stay'.
export function scrollAfterUpdate({ sentByMe, atBottom, newMessages }) {
  if (sentByMe) return 'bottom';
  if (newMessages <= 0) return 'stay';
  return atBottom ? 'bottom' : 'pill';
}

// answerLine splits a message that answers with an option into its key,
// its label and any text beyond the "key: label" the ledger writes, so
// the answer shows once. null for any other message.
export function answerLine(m) {
  if (!m?.optionKey) return null;
  const key = m.optionKey;
  const label = m.optionLabel ?? '';
  const text = String(m.text ?? '');
  const echo = label ? `${key}: ${label}` : key;
  const rest = text === echo ? '' : text.startsWith(echo + '\n') ? text.slice(echo.length + 1).trim() : text;
  return { key, label, rest };
}

// editedLabel is the "updated 3m ago" mark of a message edited in place
// (decide edit), with the edit time and how many versions came before it,
// or null for a message never edited.
export function editedLabel(m, now = Date.now()) {
  const at = Date.parse(m?.updatedAt ?? '');
  if (Number.isNaN(at)) return null;
  const n = m.revisions?.length ?? 0;
  return {
    text: formatUpdatedAgo(m.updatedAt, now),
    title: `Edited ${new Date(at).toLocaleString()} · ${n} earlier version${n === 1 ? '' : 's'}`,
  };
}
