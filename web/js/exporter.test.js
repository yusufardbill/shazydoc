import { test } from 'node:test';
import assert from 'node:assert/strict';
import { renderUnsafe, backupZip, readZip, insertDiagrams, svgDataUrl } from './exporter.js';
import { makeNote, parseBackup } from './notes.js';

test('raw HTML from the note is escaped, not rendered', () => {
  const html = renderUnsafe('<script>alert(1)</script>\n\n<img src=x onerror=alert(1)>');
  assert.ok(!html.includes('<script'));
  assert.ok(!html.includes('<img'));
  assert.ok(html.includes('&lt;script&gt;'));
});

test('dangerous link schemes are not linked', () => {
  for (const url of ['javascript:alert(1)', 'vbscript:x', 'data:text/html;base64,PHNjcmlwdD4=']) {
    assert.ok(!renderUnsafe(`[klik](${url})`).includes('href'), url);
  }
  assert.ok(renderUnsafe('[ok](https://shaziadev.id)').includes('href="https://shaziadev.id"'));
});

test('frontmatter is not rendered and tasks become checkboxes', () => {
  const html = renderUnsafe('---\nid: x\n---\n- [x] selesai\n- [ ] belum');
  assert.ok(!html.includes('id: x'));
  assert.equal((html.match(/type="checkbox"/g) || []).length, 2);
  assert.ok(html.includes('checked'));
});

test('zip backup round-trips', () => {
  const notes = [makeNote('# Satu\nisi'), makeNote('# Satu\nduplikat judul')];
  const zip = backupZip(notes);
  const r = readZip(zip);
  assert.equal(parseBackup(r.backup).length, 2);
});

test('mermaid fences become slots only when diagrams are requested', () => {
  const src = '```mermaid\ngraph TD; A-->B\n```';
  assert.ok(renderUnsafe(src).includes('language-mermaid'));
  const env = { diagrams: { token: 'TOKX', sources: [] } };
  const html = renderUnsafe(src, env);
  assert.deepEqual(env.diagrams.sources, ['graph TD; A-->B\n']);
  assert.ok(html.includes('<p>TOKX0</p>'));
});

test('diagram slots become data: images, failures fall back to escaped source', () => {
  const html = '<p>TOKX0</p><p>TOKX1</p><p>TOKY0</p>';
  const out = insertDiagrams(html, 'TOKX', ['a', '<b>'], ['<svg xmlns="http://www.w3.org/2000/svg"></svg>', null]);
  assert.ok(out.includes(`src="${svgDataUrl('<svg xmlns="http://www.w3.org/2000/svg"></svg>')}"`));
  assert.ok(out.includes('<pre><code>&lt;b&gt;</code></pre>'));
  assert.ok(out.includes('<p>TOKY0</p>'), 'other tokens untouched');
});
