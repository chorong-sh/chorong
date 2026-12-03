// Monochrome line icons drawn as inline SVG in the text color. Glyphs like
// U+2699 or a thumbs-up turn into color emoji on iOS, so chrome buttons use
// these instead. Each icon is a list of path data on a 24x24 grid.
export const ICONS = {
  plus: ['M12 5v14', 'M5 12h14'],
  image: ['M5 4h14a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2z', 'M8.5 10.5a1.5 1.5 0 1 0 0-3a1.5 1.5 0 0 0 0 3z', 'M21 15l-5-5L5 20'],
  x: ['M6 6l12 12', 'M18 6L6 18'],
  archive: ['M3 3h18a1 1 0 0 1 1 1v3a1 1 0 0 1-1 1H3a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1z', 'M4 8v11a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8', 'M10 12h4'],
  send: ['M14.536 21.686a.5.5 0 0 0 .937-.024l6.5-19a.496.496 0 0 0-.635-.635l-19 6.5a.5.5 0 0 0-.024.937l7.93 3.18a2 2 0 0 1 1.112 1.11z', 'M21.854 2.147l-10.94 10.939'],
  more: ['M12 5h.01', 'M12 12h.01', 'M12 19h.01'],
  moreH: ['M5 12h.01', 'M12 12h.01', 'M19 12h.01'],
  good: ['M7 11v9H4.5a1.5 1.5 0 0 1-1.5-1.5v-6A1.5 1.5 0 0 1 4.5 11z',
    'M7 11l3.5-7a2 2 0 0 1 3.3 1.7L13 10h5.3a2 2 0 0 1 2 2.4l-1.3 6A2 2 0 0 1 17 20H7'],
  gear: ['M9.8 4.7L10.4 2.1L13.6 2.1L14.2 4.7L15.6 5.3L17.9 3.9L20.1 6.1L18.7 8.4L19.3 9.8L21.9 10.4L21.9 13.6L19.3 14.2L18.7 15.6L20.1 17.9L17.9 20.1L15.6 18.7L14.2 19.3L13.6 21.9L10.4 21.9L9.8 19.3L8.4 18.7L6.1 20.1L3.9 17.9L5.3 15.6L4.7 14.2L2.1 13.6L2.1 10.4L4.7 9.8L5.3 8.4L3.9 6.1L6.1 3.9L8.4 5.3Z',
    'M15 12a3 3 0 1 1-6 0a3 3 0 1 1 6 0Z'],
  inbox: ['M3 13l3-8h12l3 8v6H3z', 'M3 13h5l1 3h6l1-3h5'],
  folder: ['M3 6.5A1.5 1.5 0 0 1 4.5 5H9l2 2h8.5A1.5 1.5 0 0 1 21 8.5v10a1.5 1.5 0 0 1-1.5 1.5h-15A1.5 1.5 0 0 1 3 18.5z'],
  activity: ['M3 12h4l3-8l4 16l3-8h4'],
  users: ['M12 8a3 3 0 1 1-6 0a3 3 0 1 1 6 0Z', 'M3 20a6 6 0 0 1 12 0', 'M16 5a3 3 0 0 1 0 6', 'M18 14a6 6 0 0 1 3 6'],
  ask: ['M21 12a9 9 0 1 1-18 0a9 9 0 1 1 18 0Z', 'M9.5 9.5a2.5 2.5 0 1 1 3.5 2.3c-.6.3-1 .9-1 1.6v.6', 'M12 17h.01'],
};

const NS = 'http://www.w3.org/2000/svg';

// icon builds the named icon, sized to the surrounding text.
export function icon(name) {
  const paths = ICONS[name];
  if (!paths) throw new Error(`unknown icon "${name}"`);
  const svg = document.createElementNS(NS, 'svg');
  for (const [k, v] of Object.entries({
    class: `icon icon-${name}`, viewBox: '0 0 24 24', width: '1em', height: '1em', fill: 'none',
    stroke: 'currentColor', 'stroke-width': '2', 'stroke-linecap': 'round', 'stroke-linejoin': 'round', 'aria-hidden': 'true',
  })) svg.setAttribute(k, v);
  for (const d of paths) {
    const p = document.createElementNS(NS, 'path');
    p.setAttribute('d', d);
    svg.append(p);
  }
  return svg;
}

// sendButton is the paper-plane button that sends from inside a message box.
// It starts disabled; the box enables it once it holds text.
export function sendButton() {
  const b = document.createElement('button');
  for (const [k, v] of Object.entries({ type: 'submit', class: 'send-btn', 'aria-label': 'Send', title: 'Send' })) b.setAttribute(k, v);
  b.append(icon('send'));
  b.disabled = true;
  return b;
}

// withIcon appends the named icon to node and returns node.
export const withIcon = (node, name) => { node.append(icon(name)); return node; };
