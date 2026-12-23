import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { extractTags, splitFrontmatter, deriveMeta, expandTag, parseTable } from './parser.js';

const vectors = JSON.parse(readFileSync(new URL('../../shared/test-vectors/tags.json', import.meta.url)));

for (const c of vectors.tag_cases) {
  test(`tags: ${c.name}`, () => assert.deepEqual(extractTags(c.input), c.tags));
}
for (const c of vectors.frontmatter_cases) {
  test(`frontmatter: ${c.name}`, () => {
    const r = splitFrontmatter(c.input);
    assert.deepEqual(r.lines, c.frontmatter_lines);
    assert.equal(r.body, c.body);
  });
}

test('tag limit', () => {
  const text = Array.from({ length: 150 }, (_, i) => `#t${i}`).join(' ');
  assert.equal(extractTags(text).length, 100);
});

test('long input stays fast', () => {
  const text = '#'.repeat(200000) + ' `'.repeat(50000) + '#a'.repeat(50000);
  const t0 = Date.now();
  extractTags(text);
  assert.ok(Date.now() - t0 < 2000);
});

test('expandTag', () => assert.deepEqual(expandTag('a/b/c'), ['a', 'a/b', 'a/b/c']));

test('deriveMeta', () => {
  const m = deriveMeta('---\nid: x\n---\n# Arsitektur **Local-First**\n\n> Kutipan\n- [ ] tugas #a\n```\ncode\n```\nAkhir');
  assert.equal(m.title, 'Arsitektur Local-First');
  assert.equal(m.snippet, 'Kutipan tugas #a Akhir');
});

import { tagRangesInLine } from './parser.js';
test('tagRangesInLine uses UTF-16 offsets', () => {
  const line = '😀 #a and `#b` #a #c/d.';
  const r = tagRangesInLine(line);
  assert.deepEqual(r.map(({ from, to }) => line.slice(from, to)), ['#a', '#a', '#c/d']);
});

test('parseTable reads cells and alignment', () => {
  const t = parseTable('| a | b | c |\n|:--|:-:|--:|\n| 1 | x \\| y |\n');
  assert.deepEqual(t.head, ['a', 'b', 'c']);
  assert.deepEqual(t.align, ['left', 'center', 'right']);
  assert.deepEqual(t.rows, [['1', 'x | y']]);
  assert.equal(parseTable('| only header |'), null);
});

test('deriveMeta stays fast on one huge line', () => {
  const start = performance.now();
  for (const piece of ['[', '![', '[](', '[a]', '<', '_a']) deriveMeta(`# T\n${piece.repeat(200_000)}`);
  assert.ok(performance.now() - start < 3000);
});
