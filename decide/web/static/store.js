// Client state: pure reducers (unit tested under node) plus the
// IndexedDB cache and EventSource wiring used only in the browser.

export const emptyState = () => ({
  seq: 0, items: [], status: null, panels: [], dashboardPanels: [], drafts: null, contacts: null,
  orgTree: null, display: null, busHealth: null, syncedAt: null,
  targets: [], agentbus: false, orgTreeEnabled: false,
  reasons: [], asksEnabled: false, asks: [], quietArchiveMinutes: 0,
});

// applyResync replaces everything the event carries and keeps the rest.
export function applyResync(state, ev, now = Date.now()) {
  return {
    ...state,
    seq: ev.seq,
    items: [...(ev.items ?? [])],
    status: ev.status ?? state.status,
    panels: ev.panels ?? state.panels ?? [],
    dashboardPanels: ev.dashboardPanels ?? state.dashboardPanels ?? [],
    drafts: ev.drafts ?? state.drafts,
    display: ev.display ?? state.display,
    busHealth: ev.busHealth ?? null,
    targets: ev.targets ?? state.targets,
    agentbus: ev.agentbus ?? state.agentbus,
    orgTreeEnabled: ev.orgTreeEnabled ?? state.orgTreeEnabled,
    reasons: ev.reasons ?? state.reasons ?? [],
    asksEnabled: ev.asksEnabled ?? state.asksEnabled ?? false,
    asks: ev.asks ?? state.asks ?? [],
    quietArchiveMinutes: ev.quietArchiveMinutes ?? state.quietArchiveMinutes ?? 0,
    syncedAt: now,
  };
}

// applyDelta upserts or deletes changed items. A delta at or below the
// current seq is stale and ignored, so replays are harmless.
export function applyDelta(state, ev, now = Date.now()) {
  if (ev.seq < state.seq) return state;
  const byId = new Map(state.items.map((it) => [it.id, it]));
  const changes = [...(ev.changes ?? [])].sort((a, b) => a.seq - b.seq);
  for (const c of changes) {
    if (c.deleted) byId.delete(c.id);
    else if (c.item) byId.set(c.id, c.item);
  }
  const next = {
    ...state,
    seq: Math.max(state.seq, ev.seq),
    items: [...byId.values()],
    syncedAt: now,
  };
  for (const k of ['status', 'panels', 'dashboardPanels', 'drafts', 'orgSpecModTime', 'reasons', 'asksEnabled', 'asks']) {
    if (ev[k] !== undefined) next[k] = ev[k];
  }
  if (ev.busHealth !== undefined) next.busHealth = ev.busHealth;
  return next;
}

const routeNames = new Set(['inbox', 'folder', 'item', 'compose', 'status', 'contacts', 'asks', 'settings']);

// parseRoute turns a location hash into {name, arg, query?}; #/compose/<id>
// forwards item <id> and #/compose?to=<name> picks a recipient. Unknown routes fall
// back to the inbox.
export function parseRoute(hash) {
  const [path, qs = ''] = String(hash ?? '').split('?', 2);
  const parts = path.replace(/^#\/?/, '').split('/').filter(Boolean);
  const name = parts[0] ?? 'inbox';
  if (!routeNames.has(name)) return { name: 'inbox', arg: '' };
  let arg = '';
  try { arg = parts[1] ? decodeURIComponent(parts[1]) : ''; } catch { arg = ''; }
  if ((name === 'item' || name === 'folder') && !arg) return { name: 'inbox', arg: '' };
  const route = { name, arg };
  if (qs) route.query = Object.fromEntries(new URLSearchParams(qs));
  return route;
}

// busDown mirrors the TUI: the bus cannot deliver while the daemon or
// transport is down.
// Styles in Settings, and the style a stored value names. Glass was
// renamed Air; a stored "glass" still means it.
export const SKINS = ['classic', 'air'];
export const storedSkin = (v) => (v === 'glass' ? 'air' : SKINS.includes(v) ? v : null);

export const busDown = (h) => !!h && (h.daemon === 'down' || h.transport === 'down');

// Size scales the whole page through the root font size, per browser.
export const SIZES = ['80%', '90%', '100%', '110%', '120%'];
export const storedSize = (v) => (SIZES.includes(v) ? v : null);

const pad = (n) => String(n).padStart(2, '0');

// freshness is the top-bar indicator text.
export function freshness(conn, syncedAt) {
  if (conn === 'connected' || conn === 'connecting') return conn;
  if (conn === 'reconnecting') return 'reconnecting';
  if (!syncedAt) return 'offline';
  const d = new Date(syncedAt);
  return `offline · copy from ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

// STREAM_STALE_MS is how long the event stream may stay silent. The
// server pings every 25s, so a longer gap means the connection died
// without an error, as after a laptop sleeps or a PWA resumes.
export const STREAM_STALE_MS = 60000;
export const streamStale = (lastFrameAt, now) => now - lastFrameAt > STREAM_STALE_MS;

// --- browser only below ---

const DB = 'decide-web';

function openDB() {
  return new Promise((resolve, reject) => {
    const req = indexedDB.open(DB, 1);
    req.onupgradeneeded = () => {
      req.result.createObjectStore('snapshot');
      req.result.createObjectStore('localDrafts');
    };
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
}

async function idb(store, mode, fn) {
  const db = await openDB();
  return new Promise((resolve, reject) => {
    const tx = db.transaction(store, mode);
    const r = fn(tx.objectStore(store));
    tx.oncomplete = () => resolve(r?.result);
    tx.onerror = () => reject(tx.error);
  });
}

export const loadSnapshot = () => idb('snapshot', 'readonly', (s) => s.get('state'));
export const saveSnapshot = (state) => idb('snapshot', 'readwrite', (s) => s.put(state, 'state'));
export const saveLocalDraft = (key, text) => idb('localDrafts', 'readwrite', (s) => s.put(text, key));
export const loadLocalDraft = (key) => idb('localDrafts', 'readonly', (s) => s.get(key));

// createStore hydrates from IndexedDB, then follows the event stream.
// subscribe(fn) calls fn(state, conn) on every change.
export function createStore({ loadCached = loadSnapshot } = {}) {
  let state = emptyState();
  // connecting until the first stream event: no attempt has failed yet.
  let conn = 'connecting';
  let es = null;
  let lastFrameAt = 0;
  const subs = new Set();
  const emit = () => subs.forEach((fn) => fn(state, conn));
  const persist = () => saveSnapshot(state).catch(() => {});
  const set = (s) => { state = s; persist(); emit(); };

  function connect(since = state.seq) {
    es?.close();
    es = new EventSource('/api/v1/events?since=' + since);
    lastFrameAt = Date.now();
    const seen = () => { lastFrameAt = Date.now(); };
    es.addEventListener('open', () => { seen(); conn = 'connected'; emit(); });
    es.addEventListener('ping', seen);
    es.addEventListener('resync', (e) => { seen(); set(applyResync(state, JSON.parse(e.data))); });
    es.addEventListener('delta', (e) => { seen(); set(applyDelta(state, JSON.parse(e.data))); });
    es.addEventListener('error', () => {
      conn = es.readyState === EventSource.CLOSED ? 'offline' : 'reconnecting';
      emit();
    });
  }

  // revive reopens a stream that closed or went silent; it resumes from
  // state.seq, so changes made meanwhile (a quiet archive) still arrive.
  function revive() {
    if (es && (es.readyState === EventSource.CLOSED || streamStale(lastFrameAt, Date.now()))) connect();
  }

  return {
    subscribe(fn) { subs.add(fn); fn(state, conn); return () => subs.delete(fn); },
    get state() { return state; },
    async start() {
      try {
        const cached = await loadCached();
        if (cached) { state = { ...emptyState(), ...cached }; emit(); }
      } catch { /* no cache */ }
      // The cache only paints the first frame. Its seq can be past a change
      // its items never took (tabs share one snapshot), and resuming from it
      // would never resend that change, so a page load resyncs in full.
      connect(0);
      setInterval(revive, STREAM_STALE_MS / 4);
      document.addEventListener('visibilitychange', () => { if (document.visibilityState === 'visible') revive(); });
      window.addEventListener('pageshow', revive);
      window.addEventListener('online', revive);
    },
    stop() { es?.close(); es = null; conn = 'offline'; emit(); },
    reconnect: () => connect(),
    patch(fields) { set({ ...state, ...fields }); },
  };
}
