import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { titleRange } from './templatetitle.js';
import { deriveMeta } from './parser.js';

const dir = new URL('../../shared/templates/', import.meta.url);
const index = JSON.parse(readFileSync(new URL('index.json', dir)));
const src = readFileSync(new URL('./templates.js', import.meta.url), 'utf8');

test('every template is bundled and starts with its frontmatter and a heading', () => {
  assert.equal(index.length, 17);
  assert.equal(index.filter((t) => t.pack === 'spec').length, 8);
  for (const t of index) {
    assert.ok(src.includes(`shared/templates/${t.id}.md'`), `${t.id} not imported`);
    const body = readFileSync(new URL(`${t.id}.md`, dir), 'utf8');
    assert.ok(body.startsWith(`---\ntemplate: ${t.id}\n---\n# `), t.id);
    assert.ok(deriveMeta(body).title, `${t.id} has no title`);
  }
});

test('titleRange selects the heading text after a prefix', () => {
  const body = '---\ntemplate: adr\n---\n# ADR: Decision title\n\nx';
  const [a, b] = titleRange(body);
  assert.equal(body.slice(a, b), 'Decision title');
  const plain = '# Plain\n';
  const [c, d] = titleRange(plain);
  assert.equal(plain.slice(c, d), 'Plain');
});
