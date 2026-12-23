import { test } from 'node:test';
import assert from 'node:assert/strict';
import { noteLinkId, linkText, noteLink, linksTo, linkTargets, linkedFrom, linkHint } from './links.js';
import { renderUnsafe } from './exporter.js';

const ID = '6f1c2a3b-0000-4000-8000-000000000001';

test('noteLinkId reads note: URLs only', () => {
  assert.equal(noteLinkId(`note:${ID}`), ID);
  assert.equal(noteLinkId(' note:abcdefgh '), 'abcdefgh');
  assert.equal(noteLinkId('https://example.com'), null);
  assert.equal(noteLinkId('note:short'), null);
  assert.equal(noteLinkId('note:bad id!'), null);
});

test('linkText escapes brackets and squeezes whitespace', () => {
  assert.equal(linkText('Plan [v2]\n draft'), 'Plan \\[v2\\] draft');
  assert.equal(linkText(''), 'Untitled');
  assert.equal(noteLink('A', ID), `[A](note:${ID})`);
});

test('linkTargets: same list, prefix first, skips self and trash', () => {
  const notes = [
    { id: 'a1234567', title: 'Release plan', updated_at: '2026-12-01T00:00:00Z' },
    { id: 'b1234567', title: 'Plan for Q1', updated_at: '2026-11-01T00:00:00Z' },
    { id: 'c1234567', title: 'Old plan', updated_at: '2026-12-02T00:00:00Z', is_trashed: true },
    { id: 'd1234567', title: 'Self plan', updated_at: '2026-12-03T00:00:00Z' },
  ];
  assert.deepEqual(linkTargets('plan', notes, 'd1234567').map((n) => n.id), ['b1234567', 'a1234567']);
  assert.deepEqual(linkTargets('', notes, null).map((n) => n.id), ['d1234567', 'a1234567', 'b1234567']);
});

test('linkedFrom finds notes that link here', () => {
  const notes = [
    { id: 'x1234567', title: 'B', content_md: `see [it](note:${ID})` },
    { id: 'y1234567', title: 'A', content_md: `see [it](note:${ID} "tip")` },
    { id: 'z1234567', title: 'C', content_md: `[it](note:${ID})`, is_trashed: true },
    { id: ID, title: 'Self', content_md: `[me](note:${ID})` },
  ];
  assert.deepEqual(linkedFrom(ID, notes).map((n) => n.id), ['y1234567', 'x1234567']);
  assert.equal(linksTo('note:' + ID, ID), false);
});

test('exports show note links as text', () => {
  const html = renderUnsafe(`Read [the plan](note:${ID}) and [docs](https://example.com).`);
  assert.ok(html.includes('Read the plan and'));
  assert.ok(!html.includes('note:'));
  assert.ok(html.includes('href="https://example.com"'));
});

test('linkHint says what readers of the link should know about the note', () => {
  assert.equal(linkHint('# Plain note'), '');
  assert.equal(linkHint('---\nstatus: verified\n---\n# A'), 'Verified');
  assert.equal(linkHint('---\nstatus: needs_review\nroles: [backend, qa]\n---\n# A'), 'Needs review · backend, qa only');
  assert.equal(linkHint('---\nstatus: draft\nroles: [a1, b1, c1, d1]\n---\n# A'), 'Draft · 4 roles only');
});
