// Pure model for a channel feed: one agent's items in the current folder,
// oldest first like a chat, with what a post may offer inline. No DOM.
import { selectFolder, effectiveClass, lastStamp, isFyi, archivedLabel } from './inbox_model.js';
import { isOpenQuestion } from './thread_model.js';

const ms = (t) => Date.parse(t) || 0;

// feedPosts returns [{ item, choices, approval, freeText, replies, last, fyi }].
// choices are the options a post can answer in one click; approvals and
// free-text answers still go through the thread. keepSettled is
// selectFolder's: on while the quiet archive runs.
export function feedPosts(items, agent, folder = 'inbox', now = Date.now(), keepSettled = false) {
  if (!agent) return [];
  return selectFolder(items, folder, now, keepSettled)
    .filter((it) => it.owner === agent)
    .sort((a, b) => ms(a.createdAt) - ms(b.createdAt))
    .map((it) => {
      const open = isOpenQuestion(it);
      const approval = effectiveClass(it) === 'approval';
      return {
        item: it,
        choices: open && !approval ? (it.options ?? []) : [],
        approval: open && approval,
        freeText: open && !approval && !!it.freeText,
        replies: Math.max(0, (it.messages?.length ?? 0) - 1),
        last: lastStamp(it),
        fyi: isFyi(it, now),
        archived: archivedLabel(it, keepSettled),
      };
    });
}

const CONTROLS = 'a, button, input, textarea, select, summary, label';

// bubbleClickOpens says whether a click on a post's bubble should open its
// thread: not when it hit a control, and not when it ended a text selection.
export function bubbleClickOpens(target, selectedText) {
  return !selectedText && !target?.closest?.(CONTROLS);
}

// feedFollows says whether a feed render scrolls to its newest post: when
// the channel opens, and when posts arrive while I read the end or after I
// sent from the box. Reading further up keeps my place.
export const feedFollows = ({ opened, wasAtEnd, added, sentByMe = false }) =>
  opened || (added > 0 && (wasAtEnd || sentByMe));

// endMargin is how far above the scroll end the newest post must stop so the
// sticky message box (and, on a phone, the tab bar under it) never covers it.
export const endMargin = ({ hidden, height, bottom }) => (hidden ? 0 : height + bottom);
