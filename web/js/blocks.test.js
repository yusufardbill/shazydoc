import { test } from 'node:test';
import assert from 'node:assert/strict';
import { calloutKind, isDiff, diffKinds } from './blocks.js';

test('calloutKind reads the five GitHub markers only', () => {
  for (const k of ['note', 'tip', 'important', 'warning', 'caution']) assert.equal(calloutKind(`[!${k.toUpperCase()}]`), k);
  assert.equal(calloutKind('[!note]  '), 'note');
  for (const s of ['[!INFO]', '[!NOTE] text', 'x [!NOTE]', '[NOTE]', '', '[!constructor]']) assert.equal(calloutKind(s), null, s);
});

test('isDiff goes by the first word of the fence info', () => {
  assert.equal(isDiff('diff'), true);
  assert.equal(isDiff(' Diff title=x'), true);
  assert.equal(isDiff('different'), false);
  assert.equal(isDiff(''), false);
});

test('diffKinds marks added, removed, hunk and file lines', () => {
  assert.deepEqual(diffKinds(['--- a/x.go', '+++ b/x.go', '@@ -1 +1 @@', ' same', '-old', '+new', '']),
    ['file', 'file', 'hunk', '', 'del', 'add', '']);
  // A removed SQL comment isn't a file header.
  assert.deepEqual(diffKinds(['--- comment', '+x']), ['del', 'add']);
});
