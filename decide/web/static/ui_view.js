// Renders an A2UI rich body (see ui_model.js) as plain elements. Text only
// ever becomes text nodes and http(s) anchors. Images become links: the
// page's CSP keeps third-party URLs from loading, and a link never fetches.
import { el, linked } from './dom.js';
import { uiTree } from './ui_model.js';
import { boardTable, chartNodes } from './panel_view.js';

// Body headings sit under the page's own h1 to h3.
const TEXT_TAGS = { h1: 'h3', h2: 'h4', h3: 'h5' };

function render(n) {
  const kids = () => n.children.map(render);
  switch (n.type) {
    case 'Text': return el(TEXT_TAGS[n.props.variant] ?? 'p', { class: 'ui-text', 'data-variant': n.props.variant }, ...linked(n.props.text));
    case 'Column': case 'Row':
      return el('div', { class: n.type === 'Row' ? 'ui-row' : 'ui-col', 'data-justify': n.props.justify, 'data-align': n.props.align }, ...kids());
    case 'List': return el('ul', { class: 'ui-list', 'data-direction': n.props.direction }, ...kids().map((k) => el('li', {}, k)));
    case 'Card': return el('div', { class: 'ui-card' }, ...kids());
    case 'Divider': return el('hr', { class: 'ui-divider', 'data-axis': n.props.axis });
    case 'Image': return el('a', { class: 'ui-image', href: n.props.url, target: '_blank', rel: 'noopener noreferrer',
      text: '🖼 ' + (n.props.description || n.props.url) });
    case 'Table': return el('div', { class: 'ui-table' },
      boardTable(n.props.columns, n.props.rows, (r) => r, () => ({ tabindex: false })));
    case 'Chart': return el('figure', { class: 'ui-chart' }, ...chartNodes(n.props.data, 'Chart'));
  }
  return null;
}

// renderUI returns the body's DOM, or null when the body cannot be
// rendered and the caller should show the plain text instead.
export function renderUI(ui) {
  const tree = uiTree(ui);
  return tree && el('div', { class: 'ui-body' }, render(tree));
}
