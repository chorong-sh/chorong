// Pure model for an item's optional A2UI rich body (a2ui.org v1.0, basic
// catalog subset): turns the flat {"components": [...]} list into a nested
// tree. Anything it cannot render safely returns null, and the view shows
// the plain question or message text instead. No DOM here.
export const LIMITS = { components: 200, depth: 8, tableColumns: 12, tableRows: 100, chartPoints: 500, bars: 100, choiceOptions: 50, inputText: 4096, tabs: 12 };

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
// Badge and Table cell states, a decide extension.
export const STATES = ['ok', 'warn', 'fail', 'info'];
// A Table cell is a scalar shown as text; null is an empty cell. A
// {"text", "state"} cell is a decide extension, drawn as a badge.
const scalar = (v) => (v === null ? '' : ['string', 'number', 'boolean'].includes(typeof v) ? String(v) : undefined);
const cell = (v) => {
  if (!v || typeof v !== 'object' || Array.isArray(v) || !('text' in v)) return scalar(v);
  const text = scalar(v.text);
  if (text === undefined || (v.state !== undefined && !STATES.includes(v.state))) return undefined;
  return v.state ? { text, state: v.state } : text;
};
const ATTACHMENT = 'attachment:';
export const ATTACHMENT_NAME = /^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$/;
const bool = (v) => typeof v === 'boolean';
const optStr = (v) => v === undefined || str(v);
const INPUTS = ['CheckBox', 'ChoicePicker', 'TextField', 'DateTimeInput', 'Slider'];
const TEXT_FIELD_VARIANTS = ['longText', 'number', 'shortText', 'obscured'];
const DATE_RE = { date: /^\d{4}-\d{2}-\d{2}$/, time: /^\d{2}:\d{2}(:\d{2})?$/,
  'datetime-local': /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}(:\d{2})?$/ };
const PR_ENUMS = { state: ['open', 'draft', 'merged', 'closed'], checks: ['pass', 'pending', 'fail'], review: ['approved', 'changes', 'pending'] };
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
    case 'Tabs': {
      const t = c.tabs;
      if (!Array.isArray(t) || !t.length || t.length > LIMITS.tabs || !t.every((x) => x && str(x.title) && str(x.child))) return null;
      return { props: { titles: t.map((x) => x.title) }, kids: t.map((x) => x.child) };
    }
    case 'Divider':
      if (c.axis !== undefined && !['horizontal', 'vertical'].includes(c.axis)) return null;
      return { props: { axis: c.axis ?? 'horizontal' }, kids: [] };
    case 'Image': {
      if (!str(c.url) || (c.description !== undefined && !str(c.description))) return null;
      // attachment:<name> names an image filed with the same message.
      if (c.url.startsWith(ATTACHMENT)) {
        const name = c.url.slice(ATTACHMENT.length);
        return ATTACHMENT_NAME.test(name) ? { props: compact({ attachment: name, description: c.description }), kids: [] } : null;
      }
      if (!httpURL(c.url)) return null;
      return { props: compact({ url: c.url, description: c.description }), kids: [] };
    }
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
      const { series, plan, unit, limit, projection: p } = c;
      const okPoints = (s) => s.length <= LIMITS.chartPoints && s.every((pt) => pt && typeof pt === 'object' && str(pt.t) && pt.t.trim() && finite(pt.v));
      if (!Array.isArray(series) || !series.length || !okPoints(series)) return null;
      if (plan !== undefined && !(Array.isArray(plan) && okPoints(plan))) return null;
      if ((unit !== undefined && !str(unit)) || (limit !== undefined && !finite(limit))) return null;
      if (p !== undefined && !(p && finite(p.to) && str(p.at) && !Number.isNaN(Date.parse(p.at)))) return null;
      const pts = (s) => s.map((pt) => ({ t: pt.t, v: pt.v }));
      return { props: { data: compact({ series: pts(series), plan: plan && pts(plan), unit, limit,
        projection: p && { to: p.to, at: p.at } }) }, kids: [] };
    }
    // Badge is a decide extension: a short label colored by state.
    case 'Badge':
      if (!str(c.text) || (c.state !== undefined && !STATES.includes(c.state))) return null;
      return { props: { text: c.text, state: c.state ?? 'info' }, kids: [] };
    // Details is a decide extension: a summary line that opens one child.
    case 'Details':
      if (!str(c.summary) || !str(c.child) || (c.open !== undefined && !bool(c.open))) return null;
      return { props: { summary: c.summary, open: !!c.open }, kids: [c.child] };
    // Code is a decide extension: preformatted text; the diff variant
    // colors +, - and @@ lines.
    case 'Code':
      if (!str(c.text) || (c.variant !== undefined && !['plain', 'diff'].includes(c.variant))) return null;
      return { props: { text: c.text, variant: c.variant ?? 'plain' }, kids: [] };
    // PullRequest is a decide extension: a PR chip with literal states the
    // author read off the forge. The number comes from the link.
    case 'PullRequest': {
      const { url, title, note } = c;
      if (!str(url) || !httpURL(url) || !str(title) || !optStr(note)) return null;
      const props = { url, title, note: note || undefined, number: /\/(?:pull|merge_requests)\/(\d+)/.exec(new URL(url).pathname)?.[1] };
      for (const [k, allowed] of Object.entries(PR_ENUMS)) {
        if (c[k] !== undefined && !allowed.includes(c[k])) return null;
        props[k] = c[k];
      }
      return { props: compact(props), kids: [] };
    }
    // BarChart is a decide extension: labelled values against a max, the
    // bar's own or the chart's. A value above its max refuses the body
    // rather than drawing a full bar.
    case 'BarChart': {
      const { bars, unit, max } = c;
      const txt = (v) => v == null || str(v);
      const top = (m) => finite(m) && m > 0;
      if (!Array.isArray(bars) || !bars.length || bars.length > LIMITS.bars) return null;
      if (!txt(unit) || (max !== undefined && !top(max))) return null;
      const out = [];
      for (const b of bars) {
        if (!b || typeof b !== 'object' || !str(b.label) || !txt(b.note)) return null;
        const m = b.max === undefined ? max : b.max;
        if (!top(m) || !finite(b.value) || b.value < 0 || b.value > m) return null;
        out.push(compact({ label: b.label, value: b.value, max: m, note: b.note || undefined }));
      }
      return { props: compact({ bars: out, unit: unit || undefined }), kids: [] };
    }
    default:
      return INPUTS.includes(c.component) ? input(c) : null;
  }
}

// input returns props for an input component, keyed by its id so the
// answer can send what was filled in. "value" is the literal initial value.
function input(c) {
  const base = compact({ id: c.id, label: c.label });
  if (!optStr(c.label)) return null;
  const leaf = (props) => props && { props: { ...base, ...props }, kids: [] };
  switch (c.component) {
    case 'CheckBox':
      return str(c.label) && bool(c.value) ? leaf({ value: c.value }) : null;
    case 'ChoicePicker': {
      const multi = c.variant === 'multipleSelection';
      if (c.variant !== undefined && !multi && c.variant !== 'mutuallyExclusive') return null;
      const opts = c.options;
      if (!Array.isArray(opts) || !opts.length || opts.length > LIMITS.choiceOptions) return null;
      if (!opts.every((o) => o && str(o.label) && str(o.value))) return null;
      const values = new Set(opts.map((o) => o.value));
      if (values.size !== opts.length) return null;
      return choiceValue(c.value, values, multi)
        ? leaf({ multi, options: opts.map((o) => ({ label: o.label, value: o.value })), value: [...c.value] }) : null;
    }
    case 'TextField': {
      const variant = c.variant ?? 'shortText';
      if (!str(c.label) || !TEXT_FIELD_VARIANTS.includes(variant) || !optStr(c.placeholder)) return null;
      return textValue(c.value, variant) ? leaf(compact({ value: c.value, variant, placeholder: c.placeholder })) : null;
    }
    case 'DateTimeInput': {
      if ((c.enableDate !== undefined && !bool(c.enableDate)) || (c.enableTime !== undefined && !bool(c.enableTime))) return null;
      const type = c.enableDate && c.enableTime ? 'datetime-local' : c.enableDate ? 'date' : c.enableTime ? 'time' : null;
      if (!type || ![c.value, c.min, c.max].every((v) => v === undefined || (str(v) && (v === '' || DATE_RE[type].test(v))))) return null;
      return str(c.value) ? leaf(compact({ value: c.value, type, min: c.min || undefined, max: c.max || undefined })) : null;
    }
    case 'Slider': {
      const min = c.min ?? 0;
      if (!finite(min) || !finite(c.max) || min >= c.max || !finite(c.value) || c.value < min || c.value > c.max) return null;
      if (c.steps !== undefined && !(Number.isInteger(c.steps) && c.steps >= 1)) return null;
      return leaf({ min, max: c.max, value: c.value, step: c.steps ? (c.max - min) / c.steps : 'any' });
    }
  }
  return null;
}

function choiceValue(v, values, multi) {
  return Array.isArray(v) && v.every((x) => str(x) && values.has(x)) && new Set(v).size === v.length && (multi || v.length <= 1);
}

function textValue(v, variant) {
  if (!str(v) || v.length > LIMITS.inputText) return false;
  return variant !== 'number' || v.trim() === '' || Number.isFinite(Number(v));
}

// inputValue reports whether v is a valid value for input props p.
export function inputValue(type, p, v) {
  switch (type) {
    case 'CheckBox': return bool(v);
    case 'ChoicePicker': return choiceValue(v, new Set(p.options.map((o) => o.value)), p.multi);
    case 'TextField': return textValue(v, p.variant);
    case 'DateTimeInput': return str(v) && (v === '' || DATE_RE[p.type].test(v));
    case 'Slider': return finite(v) && v >= p.min && v <= p.max;
  }
  return false;
}

const inputNodes = (tree) => {
  const out = [];
  const walk = (n) => { if (INPUTS.includes(n.type)) out.push(n); n.children.forEach(walk); };
  if (tree) walk(tree);
  return out;
};

// hasInputs reports whether a body asks the human to fill anything in.
export const hasInputs = (ui) => inputNodes(uiTree(ui)).length > 0;

// inputSummary renders answered values as "label: value" lines in body
// order, matching the server's summary.
export function inputSummary(ui, values) {
  if (!values || typeof values !== 'object') return [];
  const show = (n, v) => {
    switch (n.type) {
      case 'CheckBox': return v ? 'yes' : 'no';
      case 'ChoicePicker': return v.map((x) => n.props.options.find((o) => o.value === x)?.label ?? x).join(', ') || '(none)';
      case 'Slider': return String(v);
      case 'TextField': if (n.props.variant === 'obscured') return '(hidden)';
    }
    return v === '' ? '(empty)' : v;
  };
  return inputNodes(uiTree(ui))
    .filter((n) => Object.hasOwn(values, n.props.id) && inputValue(n.type, n.props, values[n.props.id]))
    .map((n) => `${n.props.label || n.props.id}: ${show(n, values[n.props.id])}`);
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

// attachmentRefs lists the attachment names a body's images point at.
export function attachmentRefs(ui) {
  const out = [];
  const walk = (n) => { if (n.type === 'Image' && n.props.attachment) out.push(n.props.attachment); n.children.forEach(walk); };
  const tree = uiTree(ui);
  if (tree) walk(tree);
  return out;
}
