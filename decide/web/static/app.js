// App shell: auth gate, theme, router, and rendering. DOM is built with
// textContent only; item text is never interpreted as HTML.
import * as api from './api.js';
import { createStore, parseRoute, freshness, busDown } from './store.js';
import { el } from './dom.js';
import { icon } from './icons.js';
import { createInboxView } from './inbox_view.js';
import { createThreadView } from './thread_view.js';
import { createComposeView } from './compose_view.js';
import { createStatusView } from './status_view.js';
import { createContactsView } from './contacts_view.js';
import { createSettingsView } from './settings_view.js';
import { createAsksView } from './asks_view.js';
import { createSectionsView } from './sections_view.js';
import { createLayout } from './layout_view.js';
import { openAskCount } from './asks_model.js';
import { unreadCount, selectFolder, FOLDERS } from './inbox_model.js';
import { buildCommands, isPaletteKey } from './palette_model.js';
import { openPalette } from './palette_view.js';
import { channelList } from './sections_model.js';
import { createKeymap, isTextField } from './keymap.js';
import { createAutoArchiver } from './auto_archive.js';
import { toggleHelp, isHelpOpen, closeHelp } from './help_sheet.js';

const $ = (id) => document.getElementById(id);
// toast shows a short message in the live region.
let toastTimer = 0;
function toast(msg) {
  const t = $('toast');
  t.textContent = msg;
  t.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { t.hidden = true; }, 5000);
}

// Theme: system | light | dark, persisted per browser.
const THEMES = ['system', 'light', 'dark'];
function getTheme() {
  try { const t = localStorage.getItem('theme'); if (THEMES.includes(t)) return t; } catch { /* private mode */ }
  return 'system';
}
function setTheme(t) {
  try { localStorage.setItem('theme', t); } catch { /* private mode */ }
  applyTheme(t);
}
function applyTheme(t) {
  if (t === 'system') document.documentElement.removeAttribute('data-theme');
  else document.documentElement.setAttribute('data-theme', t);
}
applyTheme(getTheme());

// Style: classic | glass | air, persisted per browser. Independent of the
// theme. Air is Glass with a triage layout: an icon rail, the inbox as tabs
// of one-line rows, and floating cards.
const SKINS = ['classic', 'glass', 'air'];
const SKIN_DEFAULT = 'classic';
function getSkin() {
  try { const s = localStorage.getItem('skin'); if (SKINS.includes(s)) return s; } catch { /* private mode */ }
  return SKIN_DEFAULT;
}
let skin = getSkin();
function setSkin(s) {
  try { localStorage.setItem('skin', s); } catch { /* private mode */ }
  applySkin(s);
  render();
}
function applySkin(s) {
  skin = s;
  const root = document.documentElement;
  if (s === 'classic') root.removeAttribute('data-skin');
  else root.setAttribute('data-skin', 'glass');
  if (s === 'air') root.setAttribute('data-air', ''); else root.removeAttribute('data-air');
}
applySkin(skin);
// Archiving closed items once read is per browser and off unless turned on.
const AUTO_ARCHIVE_DEFAULT = false;
function getAutoArchive() {
  try { const v = localStorage.getItem('autoArchive'); if (v === '1' || v === '0') return v === '1'; } catch { /* private mode */ }
  return AUTO_ARCHIVE_DEFAULT;
}
const autoArchiver = createAutoArchiver({ enabled: getAutoArchive, archive: api.archive, toast });
function setAutoArchive(on) {
  try { localStorage.setItem('autoArchive', on ? '1' : '0'); } catch { /* private mode */ }
  if (on && started) autoArchiver.sweep(store.state.items ?? []);
}
// Shortcut hints: shown unless turned off, per browser. The shortcuts work
// either way.
const KEY_HINTS_DEFAULT = true;
function getKeyHints() {
  try { const v = localStorage.getItem('keyHints'); if (v === 'on' || v === 'off') return v === 'on'; } catch { /* private mode */ }
  return KEY_HINTS_DEFAULT;
}
function setKeyHints(on) {
  try { localStorage.setItem('keyHints', on ? 'on' : 'off'); } catch { /* private mode */ }
  applyKeyHints(on);
}
function applyKeyHints(on) {
  if (on) document.documentElement.removeAttribute('data-key-hints');
  else document.documentElement.setAttribute('data-key-hints', 'off');
}
applyKeyHints(getKeyHints());

let connState = 'offline';
const store = createStore();
let started = false;
let route = parseRoute(location.hash);
let lastFolderHash = '#/inbox';
let keymap = null;
const hint = (name) => keymap?.hint(name) ?? '';

function renderChord(st) {
  const node = $('chord');
  if (!node) return;
  if (!st) { node.hidden = true; node.textContent = ''; return; }
  node.textContent = `${st.prefix} … (${st.entries.map((e) => e.helpNext).join(' ')})`;
  node.hidden = false;
}

async function loadKeymap() {
  try {
    const data = await api.get('/keymap');
    keymap = createKeymap(data, { onChordChange: renderChord });
    threadView.refreshHints();
    composeView.refreshHints();
    render();
  } catch { /* retry on reload */ }
}

function showLogin(msg) {
  store.stop();
  started = false;
  keymap?.clearChord();
  keymap = null;
  closeHelp();
  $('app').hidden = true;
  $('login').hidden = false;
  const err = $('login-error');
  err.hidden = !msg;
  err.textContent = msg ?? '';
  $('token').focus();
}

async function boot() {
  let st;
  try { st = await api.authStatus(); } catch { st = null; }
  if (st && st.authRequired && !st.authenticated) { showLogin(); return; }
  $('login').hidden = true;
  $('app').hidden = false;
  if (!started) {
    started = true;
    await store.start();
    loadKeymap();
  }
  render();
}

api.setUnauthorizedHandler(() => showLogin());

$('login-form').addEventListener('submit', async (e) => {
  e.preventDefault();
  try {
    await api.login($('token').value);
    $('token').value = '';
    await boot();
  } catch (err) {
    showLogin(api.unauthorized(err) ? 'Wrong token.' : 'Cannot reach the server.');
  }
});

const NAV = [['inbox', 'Inbox'], ['folder', 'Folders'], ['status', 'Status'], ['contacts', 'Contacts']];

// railLink is an Air-only icon link (hidden in the other styles).
function railLink(name, label, href) {
  return el('a', { class: 'rail-only', href, 'aria-label': label, title: label }, icon(name), el('span', { class: 'nav-label', text: label }));
}
const channelsToggle = el('button', { type: 'button', class: 'rail-only rail-btn', 'aria-label': 'Channels', title: 'Channels', 'aria-expanded': 'false' }, icon('channels'));
channelsToggle.addEventListener('click', () => setChannelsOpen($('app').dataset.channels !== 'open'));
function setChannelsOpen(open) {
  if (open) $('app').dataset.channels = 'open'; else delete $('app').dataset.channels;
  channelsToggle.setAttribute('aria-expanded', String(open));
}
// The channel panel closes on a click outside the rail or on Escape.
document.addEventListener('click', (e) => { if ($('app').dataset.channels === 'open' && !$('nav').contains(e.target)) setChannelsOpen(false); });
document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && $('app').dataset.channels === 'open') setChannelsOpen(false); });

function renderNav(state) {
  const nav = $('nav');
  const items = state.asksEnabled ? [...NAV, ['asks', 'Asks']] : NAV;
  nav.replaceChildren(...items.map(([name, label]) => {
    const a = el('a', { href: name === 'folder' ? '#/folder/open' : '#/' + name, title: label,
      'aria-current': route.name === name ? 'page' : false }, icon(name === 'folder' ? 'folder' : name), el('span', { class: 'nav-label', text: label }));
    const n = name === 'inbox'
      ? unreadCount(selectFolder(state.items, 'inbox'))
      : (name === 'asks' ? openAskCount(state.asks) : 0);
    if (n > 0) a.append(el('span', { class: 'badge-count', text: String(n), 'aria-label': `${n} ${name === 'asks' ? 'open' : 'unread'}` }));
    return a;
  }));
  nav.insertBefore(channelsToggle, nav.children[1] ?? null);
  sectionsView.render(state);
  nav.append(sectionsView.root, el('span', { class: 'rail-only rail-gap', 'aria-hidden': 'true' }),
    railLink('compose', 'Compose', '#/compose'), railLink('settings', 'Settings', '#/settings'),
    el('span', { class: 'rail-only rail-fresh', 'data-conn': connState, title: freshness(connState, state.syncedAt), role: 'img', 'aria-label': freshness(connState, state.syncedAt) }));
}

createLayout($('app'), document.querySelector('.topbar'));
const inboxView = createInboxView({ root: $('list'), toast, hint, triage: () => skin === 'air' });
const sectionsView = createSectionsView({
  onOpen: (name) => { setChannelsOpen(false); inboxView.setAgent(inboxView.agent() === name ? '' : name); location.hash = '#/inbox'; render(); },
  current: () => inboxView.agent(),
});
// In Air, answering, archiving or snoozing the open thread opens the next
// row of the same tab (or the list when the tab is empty).
const threadView = createThreadView({ root: $('main'), toast, hint, advance: (id) => {
  if (skin !== 'air' || inboxView.agent() || route.name !== 'item' || route.arg !== id) return;
  const next = inboxView.nextAfter(id);
  location.hash = next ? '#/item/' + encodeURIComponent(next) : '#/inbox';
} });

const composeView = createComposeView({ root: $('main'), toast, hint });
const statusView = createStatusView({ root: $('main') });
const contactsView = createContactsView({
  root: $('main'), toast, hint,
  onFilter: (name) => { inboxView.setAgent(name); location.hash = '#/inbox'; },
});
const asksView = createAsksView({ root: $('main'), toast });
const settingsView = createSettingsView({
  root: $('main'), toast, themes: THEMES, getTheme, setTheme, skins: SKINS, getSkin, setSkin, getKeyHints, setKeyHints,
  autoArchive: { get: getAutoArchive, set: setAutoArchive },
  connection: () => connState,
  signOut: async () => { try { await api.logout(); } catch { /* ignore */ } showLogin(); },
});
const secondary = { compose: composeView, status: statusView, contacts: contactsView, asks: asksView, settings: settingsView };

function renderDetail(state) {
  const main = $('main');
  for (const [name, view] of Object.entries(secondary)) {
    if (name !== route.name) view.leave();
  }
  if (route.name === 'item') { threadView.render(state, route); return; }
  threadView.leave();
  if (secondary[route.name]) { secondary[route.name].render(state, route); return; }
  main.replaceChildren(el('p', { class: 'muted', text: 'Select an item.' }));
}

const TITLES = { inbox: 'Inbox', folder: 'Folders', item: 'Thread', compose: 'Compose',
  status: 'Status', contacts: 'Contacts', asks: 'Asks', settings: 'Settings' };

function render() {
  if (!started) return;
  const state = store.state;
  const conn = connState;
  const app = $('app');
  app.dataset.view = route.name === 'inbox' || route.name === 'folder' ? 'list' : 'detail';
  if (inboxView.agent()) app.dataset.mode = 'feed'; else delete app.dataset.mode;
  $('title').textContent = TITLES[route.name];
  $('fresh').textContent = freshness(conn, state.syncedAt);
  const bus = state.busHealth;
  const bad = busDown(bus);
  $('banner').hidden = !bad;
  if (bad) $('banner').textContent = ('Bus down: messages to agents are waiting. ' + (bus.problems?.[0] ?? '')).trim();
  renderNav(state);
  inboxView.render(state, route);
  renderDetail(state);
}

store.subscribe((state, conn) => {
  connState = conn;
  render();
  if (started) autoArchiver.sweep(state.items ?? []);
});

window.addEventListener('hashchange', () => {
  route = parseRoute(location.hash);
  if (route.name === 'inbox') lastFolderHash = '#/inbox';
  else if (route.name === 'folder') lastFolderHash = '#/folder/' + encodeURIComponent(route.arg);
  keymap?.clearChord();
  render();
  $('main').focus({ preventScroll: true });
});

function currentScope() {
  switch (route.name) {
  case 'item': return 'detail';
  case 'status': return 'status';
  case 'contacts': return 'contacts';
  case 'compose': return 'compose';
  default: return 'list';
  }
}

function dispatchAction(action, target) {
  switch (action) {
  case 'help': toggleHelp(keymap); break;
  case 'search':
    if ($('list').offsetParent === null) location.hash = lastFolderHash;
    inboxView.focusSearch();
    break;
  case 'goto.inbox': location.hash = '#/inbox'; break;
  case 'goto.snoozed': location.hash = '#/folder/snoozed'; break;
  case 'goto.answered': location.hash = '#/folder/answered'; break;
  case 'goto.done': location.hash = '#/folder/done'; break;
  case 'goto.withdrawn': location.hash = '#/folder/withdrawn'; break;
  case 'goto.status': location.hash = '#/status'; break;
  case 'goto.contacts': location.hash = '#/contacts'; break;
  case 'goto.outbox': toast('Outbox is not available on web.'); break;
  case 'goto.asks':
    if (store.state.asksEnabled) location.hash = '#/asks';
    else toast('Asks view is disabled.');
    break;
  case 'goto.top':
    if (route.name === 'item') threadView.scrollTo('top');
    else if (route.name === 'status') statusView.jump('top');
    else if (route.name === 'contacts') contactsView.jump('top');
    else inboxView.jump('top');
    break;

  case 'list.next': inboxView.move(1); break;
  case 'list.prev': inboxView.move(-1); break;
  case 'list.pageDown': inboxView.move(10); break;
  case 'list.pageUp': inboxView.move(-10); break;
  case 'list.top': inboxView.jump('top'); break;
  case 'list.bottom': inboxView.jump('bottom'); break;
  case 'list.open': inboxView.openSelected(); break;
  case 'list.compose': case 'detail.compose': location.hash = '#/compose'; break;
  case 'list.archive': inboxView.archiveSelected(); break;
  case 'list.snooze': inboxView.snoozeSelected(); break;
  case 'list.flag': inboxView.flagSelected(); break;
  case 'list.good': inboxView.goodSelected(); break;
  case 'list.handoff': inboxView.handoffSelected(); break;
  case 'list.return': inboxView.returnSelected(); break;
  case 'list.clearFilter': inboxView.clearFilters(); break;

  case 'detail.back': case 'status.back': case 'contacts.back': location.hash = lastFolderHash; break;
  case 'detail.scrollDown': threadView.scrollBy(60); break;
  case 'detail.scrollUp': threadView.scrollBy(-60); break;
  case 'detail.pageDown': threadView.scrollBy(($('main').clientHeight || 400) * 0.85); break;
  case 'detail.pageUp': threadView.scrollBy(-(($('main').clientHeight || 400) * 0.85)); break;
  case 'detail.top': threadView.scrollTo('top'); break;
  case 'detail.bottom': threadView.scrollTo('bottom'); break;
  case 'detail.nextMessage': threadView.stepMessage(1); break;
  case 'detail.prevMessage': threadView.stepMessage(-1); break;
  case 'detail.archive': threadView.archive(); break;
  case 'detail.snooze': threadView.snooze(); break;
  case 'detail.flag': threadView.flag(); break;
  case 'detail.good': threadView.good(); break;
  case 'detail.handoff': threadView.handoff(); break;
  case 'detail.return': threadView.returnToManager(); break;
  case 'detail.outcome': threadView.done(); break;
  case 'detail.forward': threadView.forward(); break;
  case 'detail.reply': threadView.focusReply(); break;

  case 'status.next': statusView.move(1); break;
  case 'status.prev': statusView.move(-1); break;
  case 'status.pageDown': statusView.move(10); break;
  case 'status.pageUp': statusView.move(-10); break;
  case 'status.top': statusView.jump('top'); break;
  case 'status.bottom': statusView.jump('bottom'); break;
  case 'status.compose': statusView.composeSelected(); break;
  case 'status.clearFilter': inboxView.setAgent(''); break;

  case 'contacts.next': contactsView.move(1); break;
  case 'contacts.prev': contactsView.move(-1); break;
  case 'contacts.pageDown': contactsView.move(10); break;
  case 'contacts.pageUp': contactsView.move(-10); break;
  case 'contacts.top': contactsView.jump('top'); break;
  case 'contacts.bottom': contactsView.jump('bottom'); break;
  case 'contacts.filter': contactsView.filterSelected(); break;
  case 'contacts.clearFilter': inboxView.setAgent(''); break;
  case 'contacts.compose': contactsView.composeSelected(); break;
  case 'contacts.star': contactsView.starSelected(); break;
  case 'contacts.orgTree': contactsView.toggleOrgTree(); break;

  case 'compose.send':
    if (route.name === 'compose') composeView.send();
    else if (route.name === 'item' && threadView.isReplyTarget(target)) threadView.sendReply(false);
    break;
  case 'compose.sendAndArchive':
    if (route.name === 'item' && threadView.isReplyTarget(target)) threadView.sendReply(true);
    break;
  case 'compose.discard':
    if (route.name === 'item' && threadView.isReplyTarget(target)) threadView.discardReply();
    break;
  case 'compose.cancel':
    if (inboxView.isSearchTarget(target)) inboxView.clearSearch();
    else if (route.name === 'item' && threadView.isReplyTarget(target)) threadView.blurReply();
    else if (route.name === 'compose') composeView.cancel(lastFolderHash);
    else if (target instanceof HTMLElement) target.blur();
    break;
  default:
  }
}

// The Cmd+K / Ctrl+K palette reaches tabs, folders, views, channels and the
// open thread's actions, from anywhere, even while typing.
function paletteCommands() {
  const state = store.state;
  const it = route.name === 'item' ? state.items.find((x) => x.id === route.arg) : null;
  return buildCommands({
    tabs: inboxView.tabs(), folders: FOLDERS, channels: channelList(state.items).map((c) => c.name), asks: state.asksEnabled, hint,
    item: it && { id: it.id, open: it.state === 'open', options: it.kind === 'relay' ? it.options : [] },
  });
}
function runCommand(c) {
  const [kind, arg] = [c.id.slice(0, c.id.indexOf(':')), c.id.slice(c.id.indexOf(':') + 1)];
  switch (kind) {
  case 'answer': threadView.answerOption(c.index); break;
  case 'item':
    if (arg === 'archive') threadView.archive();
    else if (arg === 'snooze') threadView.snooze();
    else if (arg === 'flag') threadView.flag();
    else threadView.focusReply();
    break;
  case 'tab': inboxView.setAgent(''); inboxView.setTab(arg); location.hash = '#/inbox'; break;
  case 'folder': location.hash = arg === 'inbox' ? '#/inbox' : '#/folder/' + arg; break;
  case 'view': location.hash = '#/' + arg; break;
  case 'channel': inboxView.setAgent(arg); location.hash = '#/inbox'; render(); break;
  default:
  }
}
document.addEventListener('keydown', (e) => {
  if (!started || !isPaletteKey(e) || document.querySelector('dialog[open]')) return;
  e.preventDefault();
  e.stopImmediatePropagation();
  keymap?.clearChord();
  openPalette({ commands: paletteCommands(), run: runCommand });
});

document.addEventListener('keydown', (e) => {
  if (!started || !keymap) return;
  if (isHelpOpen()) {
    const r = keymap.handleKey(e, { scope: 'list', typing: false });
    if (r?.type === 'action' && r.action === 'help') { e.preventDefault(); closeHelp(); }
    return;
  }
  if (document.querySelector('dialog[open]')) return;

  const res = keymap.handleKey(e, { scope: currentScope(), typing: isTextField(e.target) });
  if (!res) return;
  e.preventDefault();
  if (res.type === 'action') dispatchAction(res.action, e.target);
  else if (res.type === 'answer') threadView.answerOption(res.index);
});
// Status ages tick between events.
setInterval(() => { if (route.name === 'status') render(); }, 30000);
const clientId = crypto.randomUUID();
const presence = () => {
  if (started) api.post('/presence', { clientId, active: document.visibilityState === 'visible' }).catch(() => {});
};
setInterval(() => { if (document.visibilityState === 'visible') presence(); }, 30000);
document.addEventListener('visibilitychange', presence);

if ('serviceWorker' in navigator) {
  navigator.serviceWorker.register('/sw.js', { scope: '/' }).catch(() => {});
}
boot();
