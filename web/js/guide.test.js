import { test } from 'node:test';
import assert from 'node:assert/strict';
import { guideNotes, GUIDE_TAG } from './guide.js';
import { extractTags } from './parser.js';

test('guide notes are built-in, stable and tagged', () => {
  const a = guideNotes();
  const b = guideNotes();
  assert.ok(a.length >= 5);
  assert.deepEqual(a.map((n) => n.id), b.map((n) => n.id));
  assert.equal(new Set(a.map((n) => n.id)).size, a.length);
  for (const n of a) {
    assert.equal(n.builtin, true);
    assert.ok(n.id.startsWith('guide-'));
    assert.ok(n.title.startsWith('Guide: '), n.title);
    assert.deepEqual(extractTags(n.content_md), [GUIDE_TAG], n.title);
  }
});
