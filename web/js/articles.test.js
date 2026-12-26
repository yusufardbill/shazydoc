import { test } from 'node:test';
import assert from 'node:assert/strict';
import { articleSlug, validSlug, coverOptions, localDate, deployMessage } from './articles.js';

test('articleSlug always gives a valid address', () => {
  assert.equal(articleSlug('Kenapa Gue Bikin Shazydoc?'), 'kenapa-gue-bikin-shazydoc');
  assert.equal(articleSlug('日本語'), 'article');
  const long = articleSlug(`${'a'.repeat(59)} tail`); // cut right after the dash
  assert.equal(long, 'a'.repeat(59));
  assert.ok(validSlug(long));
});

test('validSlug', () => {
  for (const s of ['a', 'my-post-2']) assert.ok(validSlug(s), s);
  for (const s of ['', 'My-post', 'a--b', '-a', 'a-', 'a b', 'a/b', 'a'.repeat(101)]) assert.ok(!validSlug(s), s);
});

test('coverOptions lists each picture once', () => {
  const [a, b] = ['a'.repeat(64), 'b'.repeat(64)];
  assert.deepEqual(coverOptions(`![Image](img:${a})\n![The \\[new\\] editor](img:${b})\n![again](img:${a})\n![web](https://x.io/y.png)`), [
    { id: a, label: 'Picture 1' },
    { id: b, label: 'Picture 2: The [new] editor' },
  ]);
  assert.deepEqual(coverOptions('no pictures'), []);
});

test('localDate uses the local calendar', () => {
  assert.equal(localDate(new Date(2026, 0, 5, 0, 30)), '2026-01-05');
});

test('deployMessage says when the rebuild failed', () => {
  assert.match(deployMessage('Published.', { deploy: 'started' }), /being rebuilt/);
  assert.match(deployMessage('Published.', { deploy: 'failed', deploy_error: 'The deploy hook answered 301.' }), /didn't start: The deploy hook answered 301/);
  assert.match(deployMessage('Published.', { deploy: 'none' }), /next build/);
});
