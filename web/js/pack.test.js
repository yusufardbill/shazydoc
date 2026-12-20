import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { selectPack, compilePack } from './pack.js';

const v = JSON.parse(readFileSync(new URL('../../shared/test-vectors/pack.json', import.meta.url)));

test('context pack matches Go', () => {
  for (const c of v.cases) {
    const now = new Date(c.now);
    const docs = selectPack(c.notes, { lens: c.lens, verifiedOnly: !!c.verified_only, aiSafeOnly: !!c.ai_safe_only }, now);
    const got = compilePack(docs, { title: c.title, lens: c.lens, header: c.header, freshness: c.freshness, nonce: c.nonce, now });
    assert.equal(got.text, c.text, c.name);
    assert.deepEqual(got.estimate, c.estimate, c.name);
  }
});
