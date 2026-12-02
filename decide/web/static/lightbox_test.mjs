import test from 'node:test';
import assert from 'node:assert/strict';
import { lightboxItems, stepIndex, counterText } from './lightbox.js';

test('lightboxItems lists each attachment once, in page order, and only same-origin attachment URLs', () => {
  const a = (href, alt = '') => ({ getAttribute: (k) => (k === 'href' ? href : null), querySelector: () => ({ getAttribute: () => alt }) });
  const sha = (c) => '/api/v1/attachments/' + c.repeat(64);
  const got = lightboxItems([a(sha('a'), 'login'), a(sha('b'), 'chart'), a(sha('a'), 'login again'), a('https://evil.example/x.png'), a('/api/v1/attachments/../x')]);
  assert.deepEqual(got, [{ src: sha('a'), alt: 'login' }, { src: sha('b'), alt: 'chart' }]);
});

test('stepIndex moves with the arrow keys and wraps; other keys do nothing', () => {
  assert.equal(stepIndex('ArrowRight', 0, 3), 1);
  assert.equal(stepIndex('ArrowRight', 2, 3), 0);
  assert.equal(stepIndex('ArrowLeft', 0, 3), 2);
  assert.equal(stepIndex('ArrowLeft', 0, 1), null, 'one image: nothing to step to');
  assert.equal(stepIndex('Enter', 1, 3), null);
});

test('counterText shows the position only when there are several images', () => {
  assert.equal(counterText(1, 3), '2 / 3');
  assert.equal(counterText(0, 1), '');
});
