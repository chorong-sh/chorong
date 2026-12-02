// Archives closed items the user has already read, so they leave the inbox.
// Each item is tried once per last-message time: the server refuses when a
// newer message arrived, and that newer message makes it a fresh attempt.
import { autoArchivable, lastStamp } from './inbox_model.js';

export function createAutoArchiver({ enabled, archive, toast }) {
  const tried = new Set();
  return {
    async sweep(items) {
      if (!enabled()) return;
      const todo = autoArchivable(items).filter((it) => !tried.has(it.id + '@' + lastStamp(it)));
      for (const it of todo) tried.add(it.id + '@' + lastStamp(it));
      const done = await Promise.all(todo.map((it) => archive(it.id, lastStamp(it)).then(() => true, () => false)));
      const n = done.filter(Boolean).length;
      if (n) toast(n === 1 ? `Archived ${todo[done.indexOf(true)].id}, a closed item you had read` : `Archived ${n} closed items you had read`);
    },
  };
}
