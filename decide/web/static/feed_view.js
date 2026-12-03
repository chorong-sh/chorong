// Channel feed: one agent's items as chat posts, oldest first. A decision
// can be answered from its post; anything else opens its thread. All text
// is set with textContent or text nodes. Clicking a bubble opens its thread.
import { el, btn } from './dom.js';
import { renderText } from './text_view.js';
import { badgeOf, effectiveClass, hasUnread } from './inbox_model.js';
import { hhmm } from './thread_model.js';
import { initials, hue } from './sections_model.js';
import { bubbleClickOpens } from './feed_model.js';

const dayLabel = (t) => new Date(t).toLocaleDateString([], { weekday: 'short', month: 'short', day: 'numeric' });
const openHref = (id) => '#/item/' + encodeURIComponent(id);

// renderFeed returns the feed element for posts from feedPosts.
// onAnswer(item, optionKey) answers a decision from its post; menu(item)
// gives the post's ⋮ button and menu, the same as its inbox row's.
// fyiGroup wraps FYI threads in a details group, open unless this browser
// closed it last time.
export function fyiGroup(count, body, summaryClass = '') {
  let open = true;
  try { open = localStorage.getItem('fyiOpen') !== '0'; } catch { /* private mode */ }
  const d = el('details', { class: 'fyi-group', open }, el('summary', { class: summaryClass, text: `FYI · ${count}` }), body);
  d.addEventListener('toggle', () => {
    try { localStorage.setItem('fyiOpen', d.open ? '1' : '0'); } catch { /* private mode */ }
  });
  return d;
}

export function renderFeed(posts, { onAnswer, menu = () => [], current = '' }) {
  const list = el('ol', { class: 'feed' });
  // Threads I answered whose agent only reported back sit on top.
  const fyi = posts.filter((p) => p.fyi);
  if (fyi.length) {
    list.append(el('li', { class: 'feed-fyi' }, fyiGroup(fyi.length, el('ol', { class: 'feed' }, ...fyi.map(postNode)))));
  }
  let lastDay = '';
  for (const p of posts.filter((x) => !x.fyi)) {
    const day = dayLabel(p.item.createdAt);
    if (day !== lastDay) {
      list.append(el('li', { class: 'feed-day', role: 'separator', text: day }));
      lastDay = day;
    }
    list.append(postNode(p));
  }
  return list;

  function postNode(p) {
    const it = p.item;
    const cls = badgeOf(it);
    const head = el('div', { class: 'post-head' },
      el('strong', { text: it.owner }),
      el('span', { class: 'cls cls-' + cls, text: cls, title: effectiveClass(it) }),
      el('a', { class: 'mono id', href: openHref(it.id), text: it.id }),
      el('time', { text: hhmm(it.createdAt) }),
      ...(hasUnread(it) ? [el('span', { class: 'dot', role: 'img', 'aria-label': 'unread' })] : []),
      ...(p.archived ? [el('span', { class: 'pill archived', text: p.archived })] : []));
    const bubble = el('div', { class: 'post-bubble' }, el('span', { class: 'post-menu' }, ...menu(it)), renderText(it.question ?? ''));
    bubble.addEventListener('click', (e) => {
      if (bubbleClickOpens(e.target, globalThis.getSelection?.()?.toString() ?? '')) location.hash = openHref(it.id);
    });
    if (p.choices.length) {
      const row = el('div', { class: 'post-choices', role: 'group', 'aria-label': `Answer ${it.id}` });
      for (const o of p.choices) {
        const b = btn('', () => {
          for (const x of row.querySelectorAll('button')) x.disabled = true;
          onAnswer(it, o.key);
        }, o.recommended ? 'primary' : '', { 'aria-label': `Answer ${it.id} with ${o.key}: ${o.label}${o.recommended ? ' (recommended)' : ''}` });
        b.append(el('kbd', { class: 'post-key', text: o.key }), o.label);
        row.append(b);
      }
      row.append(el('a', { class: 'post-note', href: openHref(it.id), text: p.freeText ? 'Reply with text…' : 'Add a note…' }));
      bubble.append(row);
    } else if (p.approval || p.freeText) {
      bubble.append(el('div', { class: 'post-choices' },
        el('a', { class: 'post-open', href: openHref(it.id), text: p.approval ? 'Review approval' : 'Answer in thread' })));
    } else if (it.state !== 'open') {
      bubble.append(el('p', { class: 'muted post-state', text: it.answer ? `✓ Answered: ${[it.answer.key, it.answer.label].filter(Boolean).join(' ') || it.answer.value}` : it.state }));
    }
    const meta = el('div', { class: 'post-meta' },
      el('a', { href: openHref(it.id), text: p.replies ? `${p.replies} ${p.replies === 1 ? 'reply' : 'replies'}` : 'Open thread' }),
      ...(p.replies ? [el('span', { class: 'muted', text: `last ${hhmm(p.last)}` })] : []));
    return el('li', { class: 'post', 'aria-current': current === it.id ? 'true' : false, 'data-id': it.id },
      el('span', { class: 'avatar post-avatar', 'data-hue': String(hue(it.owner)), 'aria-hidden': 'true', text: initials(it.owner) }),
      el('div', { class: 'post-main' }, head, bubble, meta));
  }
}
