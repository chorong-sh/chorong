import test from 'node:test';
import assert from 'node:assert/strict';
import { pickImages, attachName, attachmentRefs, MAX_ATTACHMENTS } from './attach_model.js';

test('pickImages keeps png, jpeg and webp files only', () => {
  const f = (name, type) => ({ name, type });
  const got = pickImages([f('a.png', 'image/png'), f('b.gif', 'image/gif'), f('c.jpg', 'image/jpeg'), f('n.txt', 'text/plain'), f('d.webp', 'image/webp')]);
  assert.deepEqual(got.map((x) => x.name), ['a.png', 'c.jpg', 'd.webp']);
  assert.deepEqual(pickImages(null), []);
});

test('attachName gives a name the server accepts, once per message', () => {
  assert.equal(attachName('shot.png', 'image/png', []), 'shot.png');
  assert.equal(attachName('image.png', 'image/png', ['image.png']), 'image-2.png', 'two pastes keep apart');
  assert.equal(attachName('image.png', 'image/png', ['image.png', 'image-2.png']), 'image-3.png');
  assert.equal(attachName('스크린샷 2026-12-03 오전 9.41.png', 'image/png', []), '2026-12-03-9.41.png', 'letters the server refuses drop out');
  assert.equal(attachName('', 'image/jpeg', []), 'image.jpg', 'a pasted blob has no name');
  assert.equal(attachName('.hidden', 'image/webp', []), 'hidden.webp');
  assert.equal(attachName('photo', 'image/jpeg', []), 'photo.jpg', 'the type gives the extension');
  const long = attachName('x'.repeat(300) + '.png', 'image/png', []);
  assert.ok(long.length <= 100 && long.endsWith('.png'), long);
  for (const n of ['shot.png', 'image-2.png', '2026-12-03-9.41.png', 'image.jpg', long]) {
    assert.match(n, /^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$/);
  }
});

test('attachmentRefs sends only uploaded images, in order', () => {
  const entries = [
    { name: 'a.png', state: 'ready', att: { sha256: 'aa' } },
    { name: 'b.png', state: 'uploading' },
    { name: 'c.png', state: 'ready', att: { sha256: 'cc' } },
  ];
  assert.deepEqual(attachmentRefs(entries), [{ name: 'a.png', sha256: 'aa' }, { name: 'c.png', sha256: 'cc' }]);
  assert.equal(MAX_ATTACHMENTS, 6);
});
