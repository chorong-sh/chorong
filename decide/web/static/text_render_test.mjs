import { test } from 'node:test';
import assert from 'node:assert/strict';
import { safeHref, parseBlocks, inline } from './text_render.js';

test('safeHref accepts only http and https', () => {
  assert.equal(safeHref('https://example.com/a?b=1'), 'https://example.com/a?b=1');
  assert.equal(safeHref('http://example.com'), 'http://example.com/');
  for (const bad of ['javascript:alert(1)', 'JaVaScRiPt:alert(1)', 'data:text/html,<b>x</b>',
    'vbscript:x', 'file:///etc/passwd', 'ftp://x.example', '//evil.example', 'example.com', '',
    ' javascript:alert(1)', 'https://', 'blob:https://x/1']) {
    assert.equal(safeHref(bad), null, bad);
  }
  assert.equal(safeHref(null), null);
  assert.equal(safeHref(undefined), null);
});

test('inline splits text and links, trimming trailing punctuation', () => {
  assert.deepEqual(inline('see https://a.example/x, ok'), [
    { type: 'text', text: 'see ' },
    { type: 'link', text: 'https://a.example/x', href: 'https://a.example/x' },
    { type: 'text', text: ', ok' },
  ]);
  assert.deepEqual(inline('(https://a.example/p)'), [
    { type: 'text', text: '(' },
    { type: 'link', text: 'https://a.example/p', href: 'https://a.example/p' },
    { type: 'text', text: ')' },
  ]);
  const wiki = inline('https://a.example/w_(x)');
  assert.equal(wiki[0].text, 'https://a.example/w_(x)');
});

test('inline leaves non-http schemes and html as plain text', () => {
  for (const s of ['javascript:alert(1)', '<a href="javascript:x">y</a>', '<script>alert(1)</script>',
    'data:text/html;base64,AAAA', '<img src=x onerror=alert(1)>']) {
    assert.deepEqual(inline(s), [{ type: 'text', text: s }], s);
  }
});

test('inline does not link a javascript url smuggled after http text', () => {
  const segs = inline('http://x.example/ javascript:alert(1)');
  assert.equal(segs.filter((s) => s.type === 'link').length, 1);
  assert.equal(segs.map((s) => s.text).join(''), 'http://x.example/ javascript:alert(1)');
});

test('inline keeps html metacharacters inside link text, only as text', () => {
  const segs = inline('https://a.example/?q=<b>&x="y"');
  assert.equal(segs.map((s) => s.text).join(''), 'https://a.example/?q=<b>&x="y"');
  for (const s of segs) if (s.type === 'link') assert.match(s.href, /^https:\/\//);
});

test('parseBlocks handles fenced code', () => {
  const b = parseBlocks('before\n```sh\nls -l\n\n  echo hi\n```\nafter');
  assert.deepEqual(b, [
    { type: 'text', text: 'before' },
    { type: 'code', text: 'ls -l\n\n  echo hi', lang: 'sh' },
    { type: 'text', text: 'after' },
  ]);
});

test('parseBlocks: unterminated fence runs to the end', () => {
  assert.deepEqual(parseBlocks('```\na\nb'), [{ type: 'code', text: 'a\nb', lang: '' }]);
});

test('parseBlocks: indented command block after blank line', () => {
  const b = parseBlocks('Run this:\n\n    git push\n    git status\n\nthen wait');
  assert.deepEqual(b, [
    { type: 'text', text: 'Run this:' },
    { type: 'code', text: 'git push\ngit status', lang: '' },
    { type: 'text', text: 'then wait' },
  ]);
});

test('parseBlocks: indented line inside a paragraph is not code', () => {
  assert.deepEqual(parseBlocks('a\n    b'), [{ type: 'text', text: 'a\n    b' }]);
});

test('parseBlocks: plain, empty and html text stay verbatim', () => {
  assert.deepEqual(parseBlocks(''), []);
  assert.deepEqual(parseBlocks('<b>x</b> & y'), [{ type: 'text', text: '<b>x</b> & y' }]);
});

test('parseBlocks: CRLF is normalised', () => {
  assert.deepEqual(parseBlocks('a\r\n```\r\nx\r\n```'), [
    { type: 'text', text: 'a' }, { type: 'code', text: 'x', lang: '' }]);
});

test('parseBlocks: dash and star bullet runs become lists', () => {
  assert.deepEqual(parseBlocks('Which store?\n\n- SQLite: zero ops\n* Postgres: shared\n\nYour action:'), [
    { type: 'text', text: 'Which store?' },
    { type: 'list', items: ['SQLite: zero ops', 'Postgres: shared'] },
    { type: 'text', text: 'Your action:' },
  ]);
});

test('parseBlocks: a bullet right under a line still starts a list', () => {
  assert.deepEqual(parseBlocks('Done:\n- a\n- b'), [
    { type: 'text', text: 'Done:' },
    { type: 'list', items: ['a', 'b'] },
  ]);
});

test('parseBlocks: dashes that are not bullets stay text', () => {
  for (const s of ['--force is off', '-1 degrees', '-', 'a - b', '---']) {
    assert.deepEqual(parseBlocks(s), [{ type: 'text', text: s }], s);
  }
});

test('parseBlocks: bullets inside code stay code', () => {
  assert.deepEqual(parseBlocks('```\n- not a list\n```'), [{ type: 'code', text: '- not a list', lang: '' }]);
});

test('parseBlocks: blank lines split paragraphs; single newlines stay inside one', () => {
  assert.deepEqual(parseBlocks('a\nb\n\n\nc'), [{ type: 'text', text: 'a\nb' }, { type: 'text', text: 'c' }]);
});

test('parseBlocks: small headings, ordered lists and quotes', () => {
  assert.deepEqual(parseBlocks('# Plan\n## Steps ##\n1. build\n2) test\n> careful\n> really\nafter'), [
    { type: 'heading', level: 1, text: 'Plan' },
    { type: 'heading', level: 2, text: 'Steps' },
    { type: 'list', ordered: true, items: ['build', 'test'] },
    { type: 'quote', text: 'careful\nreally' },
    { type: 'text', text: 'after' },
  ]);
  for (const s of ['#hashtag', '#### deep', '#', '1.5 is a number', '2026.']) {
    assert.deepEqual(parseBlocks(s), [{ type: 'text', text: s }], s);
  }
});

test('parseBlocks: nested lists are flattened, bullets switch list kinds', () => {
  assert.deepEqual(parseBlocks('- a\n  - a1\n    * a2\n1. one\n• b'), [
    { type: 'list', items: ['a', 'a1', 'a2'] },
    { type: 'list', ordered: true, items: ['one'] },
    { type: 'list', items: ['b'] },
  ]);
});

const plain = (nodes) => nodes.map((n) => n.text ?? `<${n.type}>${plain(n.children)}</${n.type}>`).join('');

test('inline: bold, italic, code and links', () => {
  assert.deepEqual(inline('a **b** *c* _d_ `e` [f](https://x.dev/f) https://y.dev.'), [
    { type: 'text', text: 'a ' }, { type: 'strong', children: [{ type: 'text', text: 'b' }] },
    { type: 'text', text: ' ' }, { type: 'em', children: [{ type: 'text', text: 'c' }] },
    { type: 'text', text: ' ' }, { type: 'em', children: [{ type: 'text', text: 'd' }] },
    { type: 'text', text: ' ' }, { type: 'code', text: 'e' },
    { type: 'text', text: ' ' }, { type: 'link', text: 'f', href: 'https://x.dev/f' },
    { type: 'text', text: ' ' }, { type: 'link', text: 'https://y.dev', href: 'https://y.dev/' },
    { type: 'text', text: '.' },
  ]);
});

test('inline: nasty input falls back to text and never throws', () => {
  const cases = {
    'unclosed **bold': 'unclosed **bold',
    '**a `b` c**': '<strong>a <code>b</code> c</strong>',
    '[x](javascript:alert(1))': '[x](javascript:alert(1))',
    '[x](javascript:alert)': '[x](javascript:alert)',
    '[x](data:text/html,hi)': '[x](data:text/html,hi)',
    'snake_case_name and 2*3*4': 'snake_case_name and 2*3*4',
    'https://a.dev/x_y_z and https://a.dev/**/q': 'https://a.dev/x_y_z and https://a.dev/**/q',
    '<img src=x onerror=alert(1)>': '<img src=x onerror=alert(1)>',
    '** spaced ** and * spaced *': '** spaced ** and * spaced *',
    '`unclosed code': '`unclosed code',
    '': '',
  };
  for (const [src, want] of Object.entries(cases)) {
    const got = inline(src).map((n) => (n.type === 'code' ? `<code>${n.text}</code>` : n.type === 'link' ? n.text
      : n.children ? `<${n.type}>${n.children.map((c) => (c.type === 'code' ? `<code>${c.text}</code>` : c.text)).join('')}</${n.type}>` : n.text)).join('');
    assert.equal(got, want, src);
  }
  assert.equal(inline('https://a.dev/x_y_z').find((n) => n.type === 'link')?.href, 'https://a.dev/x_y_z');
  assert.equal(inline('[x](javascript:alert)').some((n) => n.type === 'link'), false);
  assert.ok(plain(inline('*'.repeat(5000))).length > 0);
});
