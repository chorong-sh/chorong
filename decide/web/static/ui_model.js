// Pure model for an item's optional A2UI rich body (a2ui.org v1.0, basic
// catalog subset): turns the flat {"components": [...]} list into a nested
// tree. Anything it cannot render safely returns null, and the view shows
// the plain question or message text instead. No DOM here.
export const LIMITS = { components: 200, depth: 8, tableColumns: 12, tableRows: 100, chartPoints: 500 };

// h1 to h3 are a decide extension to the basic catalog's Text variants.
const TEXT_VARIANTS = ['body', 'caption', 'h1', 'h2', 'h3'];
const JUSTIFY = ['start', 'center', 'end', 'spaceBetween', 'spaceAround', 'spaceEvenly', 'stretch'];
const ALIGN = ['start', 'center', 'end', 'stretch'];
const pick = (v, allowed) => (allowed.includes(v) ? v : undefined);
const str = (v) => typeof v === 'string';
const httpURL = (s) => {
  try { const u = new URL(s); return (u.protocol === 'http:' || u.protocol === 'https:') && !!u.host; } catch { return false; }
};
const ids = (v) => (v === undefined ? [] : Array.isArray(v) && v.every(str) ? v : null);
const finite = (v) => typeof v === 'number' && Number.isFinite(v);
// A Table cell is a scalar shown as text; null is an empty cell.
const cell = (v) => (v === null ? '' : ['string', 'number', 'boolean'].includes(typeof v) ? String(v) : undefined);
const compact = (o) => Object.fromEntries(Object.entries(o).filter(([, v]) => v !== undefined));

// node returns { props, kids } for one component, or null when it is
// unknown or malformed.
function node(c) {
  switch (c.component) {
    case 'Text':
      if (!str(c.text) || (c.variant !== undefined && !TEXT_VARIANTS.includes(c.variant))) return null;
      return { props: { text: c.text, variant: c.variant ?? 'body' }, kids: [] };
    case 'Column': case 'Row': {
      const kids = ids(c.children);
      return kids && { props: compact({ justify: pick(c.justify, JUSTIFY), align: pick(c.align, ALIGN) }), kids };
    }
    case 'List': {
      const kids = ids(c.children);
      if (!kids || (c.direction !== undefined && !['vertical', 'horizontal'].includes(c.direction))) return null;
      return { props: { direction: c.direction ?? 'vertical' }, kids };
    }
    case 'Card':
      return str(c.child) ? { props: {}, kids: [c.child] } : null;
    case 'Divider':
      if (c.axis !== undefined && !['horizontal', 'vertical'].includes(c.axis)) return null;
      return { props: { axis: c.axis ?? 'horizontal' }, kids: [] };
    case 'Image':
      if (!str(c.url) || !httpURL(c.url) || (c.description !== undefined && !str(c.description))) return null;
      return { props: compact({ url: c.url, description: c.description }), kids: [] };
    // Table and Chart are decide extensions: the dashboard panel kinds.
    case 'Table': {
      const { columns, rows } = c;
      if (!Array.isArray(columns) || !columns.length || columns.length > LIMITS.tableColumns || !columns.every(str)) return null;
      if (!Array.isArray(rows) || rows.length > LIMITS.tableRows) return null;
      const out = [];
      for (const r of rows) {
        if (!Array.isArray(r) || r.length !== columns.length) return null;
        const cells = r.map(cell);
        if (cells.includes(undefined)) return null;
        out.push(cells);
      }
      return { props: { columns: [...columns], rows: out }, kids: [] };
    }
    case 'Chart': {
      const { series, unit, limit, projection: p } = c;
      if (!Array.isArray(series) || !series.length || series.length > LIMITS.chartPoints) return null;
      if (!series.every((pt) => pt && typeof pt === 'object' && str(pt.t) && pt.t.trim() && finite(pt.v))) return null;
      if ((unit !== undefined && !str(unit)) || (limit !== undefined && !finite(limit))) return null;
      if (p !== undefined && !(p && finite(p.to) && str(p.at) && !Number.isNaN(Date.parse(p.at)))) return null;
      return { props: { data: compact({ series: series.map((pt) => ({ t: pt.t, v: pt.v })), unit, limit,
        projection: p && { to: p.to, at: p.at } }) }, kids: [] };
    }
    default:
      return null;
  }
}

// uiTree returns {type, props, children} from the root, or null.
export function uiTree(ui) {
  let body = ui;
  if (str(body)) { try { body = JSON.parse(body); } catch { return null; } }
  const list = body && typeof body === 'object' && !Array.isArray(body) ? body.components : null;
  if (!Array.isArray(list) || list.length > LIMITS.components) return null;
  const byId = new Map();
  for (const c of list) {
    if (!c || typeof c !== 'object' || !str(c.id) || !c.id || byId.has(c.id)) return null;
    byId.set(c.id, c);
  }
  const used = new Set(['root']);
  const build = (id, depth) => {
    const c = byId.get(id);
    if (!c || depth > LIMITS.depth) return null;
    const n = node(c);
    if (!n) return null;
    const children = [];
    for (const kid of n.kids) {
      if (used.has(kid)) return null;
      used.add(kid);
      const child = build(kid, depth + 1);
      if (!child) return null;
      children.push(child);
    }
    return { type: c.component, props: n.props, children };
  };
  return build('root', 1);
}
