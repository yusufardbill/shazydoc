import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { parseMeta, filterLens, lensView, mergeLensView, visible, stripForeignComments, hiddenChars, stale } from './lens.js';
import { deriveMeta } from './parser.js';
import { scan } from './scan.js';

const v = JSON.parse(readFileSync(new URL('../../shared/test-vectors/lens.json', import.meta.url)));
const sv = JSON.parse(readFileSync(new URL('../../shared/test-vectors/scan.json', import.meta.url)));

test('frontmatter meta', () => {
  for (const c of v.meta_cases) assert.deepEqual(parseMeta(c.input), c.meta, c.name);
});

test('lens filter, view and roundtrip', () => {
  for (const c of v.lens_cases) {
    assert.equal(filterLens(c.input, c.lens), c.output, c.name);
    assert.equal(lensView(c.input, c.lens), c.view, c.name);
    assert.deepEqual(mergeLensView(c.input, c.view, c.lens), { text: c.input }, c.name);
  }
});

test('visibility policy', () => {
  for (const c of v.visible_cases) {
    const p = c.policy;
    const got = visible(parseMeta(c.meta), { lens: p.lens, verifiedOnly: p.verified_only, aiSafeOnly: p.ai_safe_only, strictRoles: p.strict_roles });
    assert.equal(got, c.visible, c.name);
  }
});

test('strip foreign comments', () => {
  for (const c of v.strip_cases) assert.equal(stripForeignComments(c.input), c.output, c.name);
});

test('hidden characters', () => {
  for (const c of v.hidden_cases) assert.deepEqual(hiddenChars(c.input), c.hidden, c.name);
});

test('derived title and snippet match Go', () => {
  for (const c of v.derive_cases) assert.deepEqual(deriveMeta(c.input), { title: c.title, snippet: c.snippet }, c.name);
});

test('placeholder merge', () => {
  for (const c of v.placeholder_cases) {
    const got = mergeLensView(c.base, c.edit, c.lens);
    if (c.error) assert.ok(got.error, c.name);
    else assert.deepEqual(got, { text: c.merged }, c.name);
  }
});

test('stale', () => {
  for (const c of v.stale_cases) {
    assert.deepEqual(stale(parseMeta(c.meta), c.updated_at, c.now), { stale: c.stale, reason: c.reason }, c.name);
  }
});

test('secret scan', () => {
  for (const c of sv.scan_cases) {
    const got = scan(c.parts.join('')).map(({ rule, line, excerpt }) => ({ rule, line, excerpt }));
    assert.deepEqual(got, c.findings.map(({ rule, line, excerpt }) => ({ rule, line, excerpt })), c.name);
  }
});
