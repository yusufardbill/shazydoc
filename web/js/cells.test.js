import { test } from 'node:test';
import assert from 'node:assert/strict';
import { cellParts } from './cells.js';

const el = (cls, ...parts) => ({ cls, note: null, parts });

test('a link in a cell shows its text', () => {
  assert.deepEqual(cellParts('[Code](code.md)'), [el('md-link', 'Code')]);
  assert.deepEqual(cellParts('see [Code](https://a.b "t"), ok'), ['see ', el('md-link', 'Code'), ', ok']);
});

test('a link to a note carries its id', () => {
  assert.deepEqual(cellParts('[Plan \\[v2\\]](note:abcdefgh)'), [{ cls: 'md-link', note: 'abcdefgh', parts: ['Plan [v2]'] }]);
});

test('styles nest', () => {
  assert.deepEqual(cellParts('**b *c*** ~~d~~ `e*f*`'), [
    el('md-strong', 'b ', el('md-em', 'c')), ' ', el('md-strike', 'd'), ' ', el('md-code', 'e*f*'),
  ]);
  assert.deepEqual(cellParts('[`x` **y**](z)'), [el('md-link', el('md-code', 'x'), ' ', el('md-strong', 'y'))]);
});

test('everything else stays as typed', () => {
  for (const s of ['', 'plain', '1. x', '# x', '- x', '> x', '[x]', '<b>x</b>', 'H~2~O', '![a](img:abcdefgh)', 'SECRET_KEY', 'https://a.b', '`open', '&amp;', '---']) {
    assert.deepEqual(cellParts(s), s ? [s] : [], s);
  }
});
