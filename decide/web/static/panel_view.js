// Panel renderers shared by the status board and A2UI bodies: a board
// table and the Chart sparkline. Text is set with textContent and SVG
// nodes use createElementNS + setAttribute only.
import { el } from './dom.js';
import { chartModel, shortWhen } from './status_model.js';

const SVG_NS = 'http://www.w3.org/2000/svg';

export function svgEl(tag, attrs = {}, ...kids) {
  const n = document.createElementNS(SVG_NS, tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (v !== false && v != null) n.setAttribute(k, String(v));
  }
  n.append(...kids);
  return n;
}

// boardTable renders rows as a table that scrolls sideways when wide; the
// first cell of each row is its header. A cell is text or a built node.
const cellEl = (tag, attrs, c) => (typeof c === 'string' ? el(tag, { ...attrs, text: c }) : el(tag, attrs, c));
export const boardTable = (headers, rows, cells, rowAttrs = () => ({})) => el('div', { class: 'table-wrap' }, el('table', { class: 'board' },
  el('thead', {}, el('tr', {}, ...headers.map((h) => el('th', { scope: 'col', text: h })))),
  el('tbody', {}, ...rows.map((r) => el('tr', { class: r.stale ? 'dim' : '', tabindex: '0', ...rowAttrs(r) },
    ...cells(r).map((c, i) => cellEl(i === 0 ? 'th' : 'td', i === 0 ? { scope: 'row' } : {}, c)))))));

// chartNodes renders Chart data as a sparkline and a summary line.
export function chartNodes(data, label) {
  const cm = chartModel(data);
  if (cm.empty) return [el('p', { class: 'muted', text: '(no data)' })];
  const w = 240;
  const h = 60;
  const pad = 4;
  const px = (x) => (pad + x * (w - 2 * pad)).toFixed(1);
  const py = (y) => (pad + y * (h - 2 * pad)).toFixed(1);
  const pts = cm.points.map((pt) => `${px(pt.x)},${py(pt.y)}`).join(' ');
  const shapes = [];
  if (cm.limitY !== null) {
    const ly = py(cm.limitY);
    shapes.push(svgEl('line', { class: 'chart-limit', x1: pad, x2: w - pad, y1: ly, y2: ly }));
  }
  if (cm.projection) {
    const last = cm.points[cm.points.length - 1];
    shapes.push(svgEl('line', {
      class: 'chart-proj',
      x1: px(last.x), y1: py(last.y),
      x2: px(cm.projection.x), y2: py(cm.projection.y),
    }));
  }
  if (cm.planPoints.length) {
    shapes.push(svgEl('polyline', { class: 'chart-plan', fill: 'none', points: cm.planPoints.map((pt) => `${px(pt.x)},${py(pt.y)}`).join(' ') }));
  }
  shapes.push(svgEl('polyline', { class: 'chart-line', fill: 'none', points: pts }));
  const svg = svgEl('svg', { class: 'chart-svg', viewBox: `0 0 ${w} ${h}`, role: 'img', 'aria-label': label }, ...shapes);
  const parts = [`latest ${cm.latest}${cm.unit} (min ${cm.min}, max ${cm.max})`];
  if (cm.limit !== null) parts.push(`limit ${cm.limit}${cm.unit}`);
  if (cm.projection) parts.push(`projected ${cm.projection.to}${cm.unit} at ${shortWhen(cm.projection.at)}`);
  return [svg, el('p', { class: 'panel-meta', text: parts.join(' · ') })];
}
