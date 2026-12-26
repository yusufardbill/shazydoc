import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { execFile } from 'node:child_process';
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { promisify } from 'node:util';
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

// People copy the Integration guide's script as it is, so run it.
test('the Integration guide script saves articles and pictures', async () => {
  const guide = guideNotes().find((n) => n.id === 'guide-integration').content_md;
  const script = /```js\n([\s\S]*?)\n```/.exec(guide)[1];
  const id = 'a'.repeat(64);
  let plan = true;
  const srv = createServer((req, res) => {
    if (req.headers.authorization !== 'Bearer shz_site_test' || !plan) { res.writeHead(403).end('{}'); return; }
    const image = { id, url: `${api}/images/${id}`, mime: 'image/webp' };
    const answers = {
      '/v1/articles': JSON.stringify({ site: 's', articles: [{ slug: 'one' }] }),
      '/v1/articles/one': JSON.stringify({ slug: 'one', title: 'One', cover: image, content_md: `![x](img:${id})`, images: [image] }),
      [`/v1/images/${id}`]: 'WEBP',
    };
    res.writeHead(answers[req.url] ? 200 : 404).end(answers[req.url]);
  });
  await new Promise((r) => srv.listen(0, '127.0.0.1', r));
  const api = `http://127.0.0.1:${srv.address().port}/v1`;
  const cwd = await mkdtemp(join(tmpdir(), 'shazydoc-guide-'));
  try {
    await writeFile(join(cwd, 'articles.mjs'), script);
    const run = () => promisify(execFile)(process.execPath, ['articles.mjs'], { cwd, env: { ...process.env, SHAZYDOC_API: api, SHAZYDOC_TOKEN: 'shz_site_test' } });
    await run();
    const [a] = JSON.parse(await readFile(join(cwd, 'src/data/articles.json'), 'utf8'));
    assert.equal(a.content_md, `![x](/article-images/${id}.webp)`);
    assert.equal(a.cover.url, `/article-images/${id}.webp`);
    assert.equal(await readFile(join(cwd, `public/article-images/${id}.webp`), 'utf8'), 'WEBP');
    // A plan that ended must stop the build, not empty the site.
    plan = false;
    await assert.rejects(run(), /answered 403/);
    assert.equal(JSON.parse(await readFile(join(cwd, 'src/data/articles.json'), 'utf8')).length, 1);
  } finally {
    srv.close();
    await rm(cwd, { recursive: true, force: true });
  }
});
