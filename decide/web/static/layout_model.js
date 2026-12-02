// Pure model for the desktop pane layout: sidebar and list widths in px
// (0 means the stylesheet default) and whether each pane is hidden. No DOM.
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
  return { navW: width('nav', o.navW), listW: width('list', o.listW), hideNav: !!o.hideNav, hideList: !!o.hideList };
}
