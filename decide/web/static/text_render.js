// Pure text rendering model for a small, safe Markdown subset: splits
// message text into blocks and a line into inline nodes. No DOM here; the
// view turns them into elements and text nodes. Only http(s) links exist.

// safeHref returns the normalised URL when raw is an absolute http(s) URL,
// else null. Everything else (javascript:, data:, relative, ...) is refused.
export function safeHref(raw) {
  if (typeof raw !== 'string' || raw === '' || raw !== raw.trim()) return null;
  let u;
  try { u = new URL(raw); } catch { return null; }
  if (u.protocol !== 'http:' && u.protocol !== 'https:') return null;
  if (!u.hostname) return null;
  return u.href;
}

// trimURL drops trailing punctuation and unbalanced closing brackets.
function trimURL(s) {
  const pairs = { ')': '(', ']': '[', '}': '{' };
  for (;;) {
    const last = s[s.length - 1];
    if (/[.,;:!?]/.test(last)) { s = s.slice(0, -1); continue; }
    const open = pairs[last];
    if (open) {
      const opens = s.split(open).length - 1;
      const closes = s.split(last).length - 1;
      if (closes > opens) { s = s.slice(0, -1); continue; }
    }
    return s;
  }
}

const FENCE = /^ {0,3}```\s*([^\s`]*)\s*$/;
const indented = (l) => /^(?: {4}|\t)\s*\S/.test(l);

const dedent = (l) => l.replace(/^(?: {4}|\t)/, '');

// Line shapes inside a paragraph. Bullets at any depth count, so nested
// lists come out flat.
const BULLET = /^\s*[-*•] +(\S.*)$/;
const ORDERED = /^\s*\d{1,9}[.)] +(\S.*)$/;
const HEADING = /^ {0,3}(#{1,3}) +(.*?)(?: +#+)? *$/;
const QUOTE = /^ {0,3}> ?(.*)$/;

// splitLines turns a paragraph's lines into text, list, heading and quote
// blocks. Blank lines end a text block.
function splitLines(text, out) {
  let lines = [];
  let list = null;
  let quote = null;
  const flushText = () => {
    const t = lines.join('\n').replace(/^\n+|\n+$/g, '');
    if (t) out.push({ type: 'text', text: t });
    lines = [];
  };
  const flushList = () => { if (list) out.push(list); list = null; };
  const flushQuote = () => { if (quote) out.push({ type: 'quote', text: quote.join('\n') }); quote = null; };
  const flushAll = () => { flushText(); flushList(); flushQuote(); };
  for (const l of text.split('\n')) {
    const bullet = BULLET.exec(l);
    const ordered = !bullet && ORDERED.exec(l);
    if (bullet || ordered) {
      flushText(); flushQuote();
      if (list && !!list.ordered !== !!ordered) flushList();
      list ??= ordered ? { type: 'list', ordered: true, items: [] } : { type: 'list', items: [] };
      list.items.push((bullet ?? ordered)[1]);
      continue;
    }
    const heading = HEADING.exec(l);
    if (heading && heading[2]) {
      flushAll();
      out.push({ type: 'heading', level: heading[1].length, text: heading[2] });
      continue;
    }
    const q = QUOTE.exec(l);
    if (q) { flushText(); flushList(); (quote ??= []).push(q[1]); continue; }
    flushList(); flushQuote();
    if (l.trim() === '') { flushText(); continue; }
    lines.push(l);
  }
  flushAll();
}

const CODE_SPAN = '`([^`\\n]+)`';
const LINK = '\\[([^\\]\\n]+)\\]\\(([^()\\s]+)\\)';
const BARE_URL = '(https?:\\/\\/[^\\s<>"\'`]+)';
const STRONG = '\\*\\*([^\\s*](?:[\\s\\S]*?[^\\s])?)\\*\\*';
const EM_STAR = '(?<![\\w*])\\*([^\\s*](?:[^*\\n]*[^\\s*])?)\\*(?![\\w*])';
const EM_UNDER = '(?<![\\w_])_([^\\s_](?:[^_\\n]*[^\\s_])?)_(?![\\w_])';
const INLINE = [CODE_SPAN, LINK, BARE_URL, STRONG, EM_STAR, EM_UNDER].join('|');

// inline splits one line of text into nodes: {type:'text'|'code', text},
// {type:'link', text, href} and {type:'strong'|'em', children}. Anything
// that does not form a complete, safe span stays text.
export function inline(s) {
  const out = [];
  const text = (t) => {
    if (!t) return;
    const prev = out[out.length - 1];
    if (prev?.type === 'text') prev.text += t; else out.push({ type: 'text', text: t });
  };
  const re = new RegExp(INLINE, 'g');
  let pos = 0;
  for (let m = re.exec(s); m; m = re.exec(s)) {
    let raw = m[0];
    let node = null;
    if (m[1] !== undefined) node = { type: 'code', text: m[1] };
    else if (m[2] !== undefined) {
      const href = safeHref(m[3]);
      if (href) node = { type: 'link', text: m[2], href };
    } else if (m[4] !== undefined) {
      raw = trimURL(m[4]);
      const href = safeHref(raw);
      if (href) node = { type: 'link', text: raw, href };
      re.lastIndex = m.index + raw.length;
    } else if (m[5] !== undefined) node = { type: 'strong', children: inline(m[5]) };
    else node = { type: 'em', children: inline(m[6] ?? m[7]) };
    text(s.slice(pos, m.index));
    if (node) out.push(node); else text(raw);
    pos = m.index + raw.length;
  }
  text(s.slice(pos));
  return out;
}

// parseBlocks splits text into {type:'text', text}, {type:'list', items,
// ordered?}, {type:'heading', level, text}, {type:'quote', text} and
// {type:'code', text, lang} blocks. Fenced blocks end at the closing fence
// or the end of the text. An indented block needs a blank line (or the
// start of the text) before it, so an indented continuation line inside a
// paragraph stays text.
export function parseBlocks(text) {
  const lines = String(text ?? '').replace(/\r\n?/g, '\n').split('\n');
  const blocks = [];
  let para = [];
  const flush = () => {
    const t = para.join('\n').replace(/^\n+|\n+$/g, '');
    if (t) splitLines(t, blocks);
    para = [];
  };
  let i = 0;
  while (i < lines.length) {
    const fence = FENCE.exec(lines[i]);
    if (fence) {
      flush();
      const body = [];
      i++;
      while (i < lines.length && !/^ {0,3}```\s*$/.test(lines[i])) body.push(lines[i++]);
      i++; // closing fence, if any
      blocks.push({ type: 'code', text: body.join('\n'), lang: fence[1] });
      continue;
    }
    const startOfBlock = para.length === 0 || para[para.length - 1] === '';
    if (startOfBlock && indented(lines[i])) {
      flush();
      const body = [];
      let j = i;
      while (j < lines.length) {
        if (indented(lines[j])) { body.push(dedent(lines[j])); j++; continue; }
        // blank lines belong to the block only when another indented line follows
        let k = j;
        while (k < lines.length && lines[k].trim() === '') k++;
        if (k > j && k < lines.length && indented(lines[k])) {
          for (; j < k; j++) body.push('');
          continue;
        }
        break;
      }
      blocks.push({ type: 'code', text: body.join('\n'), lang: '' });
      i = j;
      continue;
    }
    para.push(lines[i]);
    i++;
  }
  flush();
  return blocks;
}
