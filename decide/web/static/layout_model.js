// Pure model for the desktop pane layout: sidebar and list widths in px
// (0 means the stylesheet default) and whether each pane is hidden. The
// split tier keeps its own list width, since its list sits beside a rail
// rather than the full sidebar. No DOM.
export const LIMITS = { nav: [192, 448], list: [240, 900] };

// clampWidth keeps a dragged width inside its pane's limits; 0 for junk.
export function clampWidth(pane, px) {
  if (!Number.isFinite(px)) return 0;
  const [lo, hi] = LIMITS[pane];
  return Math.round(Math.min(hi, Math.max(lo, px)));
}

const width = (pane, v) => (typeof v === 'number' && v > 0 ? clampWidth(pane, v) : 0);

// normalizeLayout turns whatever localStorage held into a valid layout.
export function normalizeLayout(raw) {
  const o = raw && typeof raw === 'object' ? raw : {};
  return { navW: width('nav', o.navW), listW: width('list', o.listW), splitListW: width('list', o.splitListW), hideNav: !!o.hideNav, hideList: !!o.hideList };
}

// widthKey is the layout field a pane's width is saved under in a tier.
export const widthKey = (pane, mode) => (pane === 'list' && mode === 'split' ? 'splitListW' : pane + 'W');

// TIERS are the CSS widths where each layout starts; styles.css uses the same
// numbers, and a Go test keeps the two in step. Below the first is 'phone'.
// single: slim rail + one pane (list or thread); split: rail + list + thread;
// full: the resizable desktop sidebar.
export const TIERS = [[640, 'single'], [900, 'split'], [1100, 'full']];

export function layoutMode(width) {
  let mode = 'phone';
  for (const [min, name] of TIERS) if (width >= min) mode = name;
  return mode;
}

// railed: the middle tiers always show the slim rail, and the full layout
// shows it in place of a hidden sidebar.
export const railed = (mode, hideNav = false) => mode === 'single' || mode === 'split' || (mode === 'full' && hideNav);

// backSwipe: a drag that starts on the pane's left edge and moves mostly
// right goes back, like iOS's edge swipe that a home-screen app lacks.
export function backSwipe(x0, dx, dy, edge = 24, min = 80) {
  return x0 <= edge && dx >= min && Math.abs(dy) * 2 < dx;
}

// drawerMode: the sidebar toggle opens the sidebar over the content (a
// drawer on the phone, the full rail on the middle tiers) instead of hiding
// a pane.
export const drawerMode = (mode) => mode !== 'full';

// keyboardInset is how much of the layout viewport the on-screen keyboard
// covers, from window.innerHeight and the visual viewport. A change under
// KEYBOARD_MIN is the browser's URL bar resizing, not a keyboard.
const KEYBOARD_MIN = 120;
export function keyboardInset(innerHeight, vvHeight, vvTop) {
  const covered = Math.round(innerHeight - vvHeight - vvTop);
  return Number.isFinite(covered) && covered >= KEYBOARD_MIN ? covered : 0;
}
