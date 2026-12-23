import { test } from 'node:test';
import assert from 'node:assert/strict';
import { remember } from './mermaid.js';

test('a drawing is made once, but a failed one is tried again', async () => {
  const cache = new Map();
  let calls = 0;
  const fail = () => { calls++; return Promise.reject(new Error('offline')); };
  const draw = () => { calls++; return Promise.resolve('<svg/>'); };
  await assert.rejects(remember(cache, 'a', fail), /offline/);
  assert.equal(await remember(cache, 'a', draw), '<svg/>');
  assert.equal(await remember(cache, 'a', fail), '<svg/>');
  assert.equal(calls, 2);
});

test('the cache drops its oldest drawing when full', async () => {
  const cache = new Map();
  for (const k of ['a', 'b', 'c']) await remember(cache, k, () => Promise.resolve(k), 2);
  assert.deepEqual([...cache.keys()], ['b', 'c']);
});
