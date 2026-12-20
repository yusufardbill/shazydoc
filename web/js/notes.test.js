import { test } from 'node:test';
import assert from 'node:assert/strict';
import { makeNote, withChanges, tombstone, mergeLWW, parseBackup, buildBackup, noteFromMarkdownFile, slugify } from './notes.js';

const T0 = new Date('2026-12-20T10:00:00Z');
const T1 = new Date('2026-12-20T11:00:00Z');

test('makeNote has the 10 schema fields', () => {
  const n = makeNote('# Halo\nIsi catatan', T0);
  assert.deepEqual(Object.keys(n).sort(), ['content_md', 'deleted_at', 'id', 'is_pinned', 'is_trashed', 'snippet', 'title', 'updated_at', 'version', 'workspace_id']);
  assert.equal(n.workspace_id, null);
  assert.equal(n.version, 1);
  assert.equal(n.title, 'Halo');
  assert.equal(n.snippet, 'Isi catatan');
});

test('withChanges bumps version and recomputes meta', () => {
  const n = withChanges(makeNote('# A', T0), { content_md: '# B\nx' }, T1);
  assert.equal(n.version, 2);
  assert.equal(n.title, 'B');
  assert.equal(n.updated_at, T1.toISOString());
});

test('tombstone clears content and sets deleted_at', () => {
  const t = tombstone(makeNote('# rahasia', T0), T1);
  assert.equal(t.content_md, '');
  assert.equal(t.title, '');
  assert.equal(t.deleted_at, T1.toISOString());
});

test('mergeLWW: newer wins, loser kept when content differs', () => {
  const a = makeNote('# lama', T0, 'aaaaaaaa-1');
  const b = { ...withChanges(a, { content_md: '# baru' }, T1) };
  assert.equal(mergeLWW(a, b).winner, b);
  assert.equal(mergeLWW(a, b).loser, a);
  assert.equal(mergeLWW(b, a).winner, b);
  const same = { ...a, version: 5 };
  assert.equal(mergeLWW(a, same).loser, null);
  assert.equal(mergeLWW(null, a).winner, a);
});

test('parseBackup validates and drops bad notes', () => {
  const good = makeNote('# Satu', T0);
  const data = buildBackup([good, tombstone(makeNote('x'), T1)], T1);
  assert.equal(data.notes.length, 1);
  const parsed = parseBackup(JSON.parse(JSON.stringify({
    ...data,
    notes: [
      { ...good, title: '<img src=x onerror=alert(1)>', evil: 1 },
      { id: '../../etc', content_md: 'x' },
      { id: 'bbbbbbbb-2', content_md: 42 },
      { id: 'cccccccc-3', content_md: 'a'.repeat(1_000_001) },
      { ...good }, // duplicate id
    ],
  })));
  assert.equal(parsed.length, 1);
  assert.equal(parsed[0].title, 'Satu');
  assert.equal('evil' in parsed[0], false);
  assert.throws(() => parseBackup({ app: 'other' }));
  assert.throws(() => parseBackup({ app: 'shazydoc', format: 99, notes: [] }));
});

test('noteFromMarkdownFile adds a title from the file name', () => {
  assert.equal(noteFromMarkdownFile('rapat-senin.md', 'isi saja').title, 'rapat-senin');
  assert.equal(noteFromMarkdownFile('x.md', '\uFEFF# Judul\nisi').title, 'Judul');
});

test('slugify', () => {
  assert.equal(slugify('Arsitektur Sistem Local-First!'), 'arsitektur-sistem-local-first');
  assert.equal(slugify('   '), 'catatan');
});
