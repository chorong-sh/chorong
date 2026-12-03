// Pure model for a channel feed: one agent's items in the current folder,
// oldest first like a chat, with what a post may offer inline. No DOM.
import { selectFolder, effectiveClass, lastStamp, isFyi } from './inbox_model.js';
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
      };
    });
}

const CONTROLS = 'a, button, input, textarea, select, summary, label';

// bubbleClickOpens says whether a click on a post's bubble should open its
// thread: not when it hit a control, and not when it ended a text selection.
export function bubbleClickOpens(target, selectedText) {
  return !selectedText && !target?.closest?.(CONTROLS);
}
