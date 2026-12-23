import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { STARTER_DOCS, starterNotes } from './starterfill.js';
import { parseMeta } from './lens.js';
import { selectPack, compilePack } from './pack.js';
import { scan } from './scan.js';

const dir = new URL('../../shared/starter/', import.meta.url);
const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8');
const bodies = Object.fromEntries(STARTER_DOCS.map((k) => [k, readFileSync(new URL(`${k}.md`, dir), 'utf8')]));
const now = new Date('2026-12-23T00:00:00.001Z');
const make = (o = {}) => starterNotes(bodies, { owner: true, now, ...o });
const titles = (notes, lens) => selectPack(notes, { lens, verifiedOnly: true, aiSafeOnly: true }, now).map((d) => d.title);

test('the starter is four notes, all of them bundled', () => {
  assert.deepEqual(readdirSync(dir).sort(), STARTER_DOCS.map((k) => `${k}.md`).sort());
  const src = read('./starter.js');
  for (const k of STARTER_DOCS) assert.ok(src.includes(`shared/starter/${k}.md'`), k);
  assert.deepEqual(make().map((n) => n.title), [
    'AGENTS.md', 'Loanshelf architecture and schema', 'Loanshelf API contract', 'Loanshelf tasks and handoff',
  ]);
});

test('every link points at another note of the same set, by its title', () => {
  const notes = make();
  const byId = new Map(notes.map((n) => [n.id, n.title]));
  let links = 0;
  for (const n of notes) {
    assert.ok(!n.content_md.includes('{{'), n.title);
    for (const [, text, id] of n.content_md.matchAll(/\[([^\]]+)\]\(note:([^)]*)\)/g)) {
      assert.equal(byId.get(id), text);
      links++;
    }
  }
  assert.ok(links >= 5);
  assert.notEqual(make()[0].id, notes[0].id); // a second set gets its own ids
});

test('the list shows the notes in reading order', () => {
  const at = make().map((n) => n.updated_at);
  assert.deepEqual([...at].sort().reverse(), at);
  assert.equal(new Set(at).size, 4);
});

test('each lens gets a different pack, without the draft and with nothing stale', () => {
  const notes = make();
  const all = ['AGENTS.md', 'Loanshelf architecture and schema', 'Loanshelf API contract'];
  assert.deepEqual(titles(notes, 'backend'), all);
  assert.deepEqual(titles(notes, 'frontend'), all);
  assert.deepEqual(titles(notes, 'marketing'), [all[0], all[2]]);
  const pack = (lens) => {
    const docs = selectPack(notes, { lens, verifiedOnly: true, aiSafeOnly: true }, now);
    assert.ok(docs.every((d) => !d.stale));
    return compilePack(docs, { lens, header: true, freshness: true, nonce: 'n', now }).text;
  };
  assert.match(pack('backend'), /Backend rules/);
  assert.doesNotMatch(pack('backend'), /Marketing rules|Frontend rules/);
  assert.match(pack('marketing'), /don't mention it/);
  assert.doesNotMatch(pack('marketing'), /unique index|Backend rules/);
  for (const lens of ['backend', 'frontend', 'marketing']) assert.deepEqual(scan(pack(lens)), []);
});

test('only an owner gets verified notes: the server refuses them from an editor', () => {
  for (const n of make({ owner: false })) {
    const m = parseMeta(n.content_md);
    assert.notEqual(m.status, 'verified', n.title);
    assert.equal(m.ai_safe, false);
    assert.equal(m.last_verified, '');
  }
  assert.equal(parseMeta(make({ owner: false })[2].content_md).status, 'needs_review');
});
