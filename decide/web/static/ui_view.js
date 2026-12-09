// Renders an A2UI rich body (see ui_model.js) as plain elements. Text only
// ever becomes text nodes and http(s) anchors. Images become links: the
// page's CSP keeps third-party URLs from loading, and a link never fetches.
import { el, linked } from './dom.js';
import { uiTree, inputValue, attachmentRefs } from './ui_model.js';
import { boardTable, chartNodes, svgEl } from './panel_view.js';

// Body headings sit under the page's own h1 to h3.
const TEXT_TAGS = { h1: 'h3', h2: 'h4', h3: 'h5' };

// Tabs follow the ARIA tabs pattern: one tab in the tab order, arrows move
// between tabs, the first tab is shown.
let tabSeq = 0;

export function selectTab(tabs, panels, i) {
  tabs.forEach((t, j) => { t.setAttribute('aria-selected', String(i === j)); t.setAttribute('tabindex', i === j ? '0' : '-1'); });
  panels.forEach((p, j) => p.toggleAttribute('hidden', i !== j));
}

const TAB_KEYS = { ArrowRight: 1, ArrowLeft: -1 };
export function tabKey(key, i, n) {
  if (key === 'Home') return 0;
  if (key === 'End') return n - 1;
  return key in TAB_KEYS ? (i + TAB_KEYS[key] + n) % n : null;
}

function tabsEl(titles, panelKids) {
  const base = 'ui-tab-' + ++tabSeq;
  const tabs = titles.map((t, i) => el('button', { type: 'button', role: 'tab', id: `${base}-${i}`, 'aria-controls': `${base}-p${i}`,
    'aria-selected': String(i === 0), tabindex: i === 0 ? '0' : '-1', class: 'ui-tab', text: t }));
  const panels = panelKids.map((k, i) => el('div', { role: 'tabpanel', id: `${base}-p${i}`, 'aria-labelledby': `${base}-${i}`,
    class: 'ui-tabpanel', hidden: i !== 0 }, k));
  tabs.forEach((t, i) => {
    t.addEventListener?.('click', () => selectTab(tabs, panels, i));
    t.addEventListener?.('keydown', (e) => {
      const j = tabKey(e.key, i, tabs.length);
      if (j === null) return;
      e.preventDefault();
      selectTab(tabs, panels, j);
      tabs[j].focus();
    });
  });
  return el('div', { class: 'ui-tabs' }, el('div', { role: 'tablist', class: 'ui-tablist' }, ...tabs), ...panels);
}

// barChart draws one row per bar: label, a track filled to value/max, and
// "value/max (pct%)" with the optional note after it.
function barChart({ bars, unit = '' }) {
  return el('div', { class: 'ui-bar-chart', role: 'list' }, ...bars.map((b) => {
    const ratio = b.value / b.max;
    const num = `${b.value}/${b.max}${unit} (${Math.round(ratio * 100)}%)`;
    const fill = svgEl('svg', { class: 'bar-svg', role: 'img', 'aria-label': `${b.label}: ${num}` },
      svgEl('rect', { class: 'bar-track', width: '100%', height: '100%', rx: 3 }),
      svgEl('rect', { class: 'bar-fill', width: `${(ratio * 100).toFixed(1)}%`, height: '100%', rx: 3 }));
    return el('div', { class: 'bar-row', role: 'listitem' },
      el('span', { class: 'bar-label', text: b.label }), fill,
      el('span', { class: 'bar-val' }, el('span', { class: 'bar-num', text: num }),
        ...(b.note ? [el('span', { class: 'bar-note', text: b.note })] : [])));
  }));
}

const badge = ({ text, state = 'info' }) => el('span', { class: `ui-badge state-${state}`, text });

// diffLine classes one line of a unified diff.
const diffLine = (l) => (/^(@@|\+\+\+|---)/.test(l) ? 'diff-meta' : l[0] === '+' ? 'diff-add' : l[0] === '-' ? 'diff-del' : 'diff-ctx');

const code = ({ text, variant }) => el('pre', { class: 'ui-code', 'data-variant': variant }, el('code', variant === 'diff'
  ? {} : { text }, ...(variant === 'diff' ? text.split('\n').map((l) => el('span', { class: diffLine(l), text: l + '\n' })) : [])));

// PR chip badges: what each literal state reads as, and its color.
const PR_BADGES = {
  state: { open: ['open', 'ok'], draft: ['draft', 'info'], merged: ['merged', 'info'], closed: ['closed', 'fail'] },
  checks: { pass: ['CI pass', 'ok'], pending: ['CI pending', 'warn'], fail: ['CI fail', 'fail'] },
  review: { approved: ['approved', 'ok'], changes: ['changes requested', 'fail'], pending: ['review pending', 'warn'] },
};

function pullRequest(p) {
  const chips = Object.entries(PR_BADGES).filter(([k]) => p[k]).map(([k, m]) => badge({ text: m[p[k]][0], state: m[p[k]][1] }));
  return el('div', { class: 'ui-pr' },
    el('a', { class: 'ui-pr-link', href: p.url, target: '_blank', rel: 'noopener noreferrer' },
      ...(p.number ? [el('span', { class: 'ui-pr-num', text: '#' + p.number })] : []), el('span', { class: 'ui-pr-title', text: p.title })),
    ...chips, ...(p.note ? [el('span', { class: 'ui-pr-note', text: p.note })] : []));
}

const SHA = /^[0-9a-f]{64}$/;
const attachmentURL = (a) => (a && SHA.test(a.sha256) ? '/api/v1/attachments/' + a.sha256 : null);

// attachmentImage shows a stored image, served by decide itself, as a
// link to the full size.
function attachmentImage(a, description) {
  const src = attachmentURL(a);
  if (!src) return el('span', { class: 'ui-image missing', text: '🖼 ' + a.name });
  return el('a', { class: 'ui-attachment', href: src, target: '_blank', rel: 'noopener' },
    el('img', { src, alt: description || a.name, loading: 'lazy', decoding: 'async' }));
}

// attachmentGallery shows a message's attachments that its body does not
// already show, or null when there are none.
export function attachmentGallery(atts, ui) {
  const shown = new Set(attachmentRefs(ui));
  const rest = (atts ?? []).filter((a) => !shown.has(a.name) && attachmentURL(a));
  return rest.length ? el('div', { class: 'attachments' }, ...rest.map((a) => attachmentImage(a))) : null;
}

// control builds an element and sets its live properties, which the
// attributes only seed.
function control(tag, attrs, props) {
  const n = el(tag, attrs);
  Object.assign(n, props);
  return n;
}

// input renders one input component and registers how to read it back.
// Given values win over the initial value when they are valid.
function input(n, ctx) {
  const p = n.props;
  const given = ctx.values && Object.hasOwn(ctx.values, p.id) && inputValue(n.type, p, ctx.values[p.id]);
  const value = given ? ctx.values[p.id] : p.value;
  const disabled = !!ctx.disabled;
  const field = (ctl, extra = []) => el('label', { class: 'ui-input', 'data-kind': n.type },
    el('span', { class: 'ui-label', text: p.label || p.id }), ctl, ...extra);
  switch (n.type) {
    case 'CheckBox': {
      const box = control('input', { type: 'checkbox', 'data-ui-input': p.id }, { checked: value, disabled });
      ctx.read.push(() => [p.id, !!box.checked]);
      return el('label', { class: 'ui-input ui-check', 'data-kind': n.type }, box, el('span', { class: 'ui-label', text: p.label }));
    }
    case 'ChoicePicker': {
      const boxes = p.options.map((o) => [o.value, control('input', { type: p.multi ? 'checkbox' : 'radio', name: 'ui-' + p.id, 'data-ui-input': p.id },
        { checked: value.includes(o.value), disabled })]);
      ctx.read.push(() => [p.id, boxes.filter(([, b]) => b.checked).map(([v]) => v)]);
      return el('fieldset', { class: 'ui-input ui-choice', 'data-kind': n.type },
        ...(p.label ? [el('legend', { class: 'ui-label', text: p.label })] : []),
        ...boxes.map(([, b], i) => el('label', { class: 'ui-option' }, b, el('span', { text: p.options[i].label }))));
    }
    case 'TextField': {
      const long = p.variant === 'longText';
      const type = { number: 'number', obscured: 'password' }[p.variant] ?? 'text';
      const ctl = control(long ? 'textarea' : 'input', { ...(long ? { rows: 3 } : { type }), ...(type === 'number' ? { step: 'any' } : {}),
        maxlength: 4096, placeholder: p.placeholder, autocomplete: 'off', 'data-ui-input': p.id }, { value, disabled });
      ctx.read.push(() => [p.id, String(ctl.value ?? '')]);
      return field(ctl);
    }
    case 'DateTimeInput': {
      const ctl = control('input', { type: p.type, min: p.min, max: p.max, 'data-ui-input': p.id }, { value, disabled });
      ctx.read.push(() => [p.id, String(ctl.value ?? '')]);
      return field(ctl);
    }
    case 'Slider': {
      const out = el('output', { class: 'ui-slider-value', text: String(value) });
      const ctl = control('input', { type: 'range', min: p.min, max: p.max, step: p.step, 'data-ui-input': p.id }, { value: String(value), disabled });
      ctl.addEventListener?.('input', () => { out.textContent = ctl.value; });
      ctx.read.push(() => [p.id, Number(ctl.value)]);
      return field(ctl, [out]);
    }
  }
  return null;
}

function render(n, ctx) {
  const kids = () => n.children.map((k) => render(k, ctx));
  switch (n.type) {
    case 'Text': return el(TEXT_TAGS[n.props.variant] ?? 'p', { class: 'ui-text', 'data-variant': n.props.variant }, ...linked(n.props.text));
    case 'Column': case 'Row':
      return el('div', { class: n.type === 'Row' ? 'ui-row' : 'ui-col', 'data-justify': n.props.justify, 'data-align': n.props.align }, ...kids());
    case 'List': return el('ul', { class: 'ui-list', 'data-direction': n.props.direction }, ...kids().map((k) => el('li', {}, k)));
    case 'Card': return el('div', { class: 'ui-card' }, ...kids());
    case 'Tabs': return tabsEl(n.props.titles, kids());
    case 'Divider': return el('hr', { class: 'ui-divider', 'data-axis': n.props.axis });
    case 'Image': {
      if (n.props.attachment) {
        const a = ctx.attachments.find((x) => x.name === n.props.attachment);
        return a ? attachmentImage(a, n.props.description) : el('span', { class: 'ui-image missing', text: '🖼 ' + n.props.attachment });
      }
      return el('a', { class: 'ui-image', href: n.props.url, target: '_blank', rel: 'noopener noreferrer',
        text: '🖼 ' + (n.props.description || n.props.url) });
    }
    case 'Badge': return badge(n.props);
    case 'PullRequest': return pullRequest(n.props);
    case 'Code': return code(n.props);
    case 'Details': return el('details', { class: 'ui-details', open: n.props.open },
      el('summary', { class: 'ui-details-summary', text: n.props.summary }), ...kids());
    case 'Table': return el('div', { class: 'ui-table' },
      boardTable(n.props.columns, n.props.rows, (r) => r.map((c) => (typeof c === 'string' ? c : badge(c))), () => ({ tabindex: false })));
    case 'Chart': return el('figure', { class: 'ui-chart' }, ...chartNodes(n.props.data, 'Chart'));
    case 'BarChart': return barChart(n.props);
  }
  return input(n, ctx);
}

// renderUI returns the body's DOM, or null when the body cannot be
// rendered and the caller should show the plain text instead. attachments
// are the message's stored images that attachment: Images name. values fill
// the inputs (a draft or a sent answer); disabled locks them. The root's
// uiValues() reads every input back, keyed by component id.
export function renderUI(ui, { values = null, disabled = false, attachments = [] } = {}) {
  const tree = uiTree(ui);
  if (!tree) return null;
  const ctx = { values, disabled, attachments: attachments ?? [], read: [] };
  const root = el('div', { class: 'ui-body' }, render(tree, ctx));
  root.uiValues = () => Object.fromEntries(ctx.read.map((r) => r()));
  return root;
}
