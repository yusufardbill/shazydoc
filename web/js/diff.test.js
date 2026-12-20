import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lineDiff, revealHidden, compact } from './diff.js';

test('line diff', () => {
  assert.deepEqual(lineDiff('a\nb\nc', 'a\nB\nc\nd'), [
    { op: ' ', text: 'a' }, { op: '-', text: 'b' }, { op: '+', text: 'B' }, { op: ' ', text: 'c' }, { op: '+', text: 'd' },
  ]);
  assert.deepEqual(lineDiff('same', 'same'), [{ op: ' ', text: 'same' }]);
});

test('hidden characters are shown', () => {
  assert.deepEqual(revealHidden('ok\u200Bgo\u202E'), [{ text: 'ok' }, { hidden: 'U+200B' }, { text: 'go' }, { hidden: 'U+202E' }]);
  assert.deepEqual(revealHidden(''), [{ text: '' }]);
});

test('compact keeps context', () => {
  const d = lineDiff('1\n2\n3\n4\n5\n6\n7', '1\n2\n3\nX\n5\n6\n7');
  assert.deepEqual(compact(d, 1), [{ op: '…', count: 2 }, { op: ' ', text: '3' }, { op: '-', text: '4' }, { op: '+', text: 'X' }, { op: ' ', text: '5' }, { op: '…', count: 2 }]);
});
