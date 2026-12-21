import { test } from 'node:test';
import assert from 'node:assert/strict';
import { imageId, imageIds, fitSize, altFromName, imageMarkdown, sha256Hex, extOf, typeOfExt } from './images.js';
import { renderUnsafe, backupZip, readZip } from './exporter.js';

const A = 'a'.repeat(64);
const B = 'b'.repeat(64);

test('imageId and imageIds read img: references only', () => {
  assert.equal(imageId(`img:${A}`), A);
  assert.equal(imageId('img:abc'), null);
  assert.equal(imageId('https://x.io/a.png'), null);
  const text = `![one](img:${A})\ntext ![two](img:${B} "title") ![dup](img:${A})\n![web](https://x.io/a.png) [not an image](img:short)`;
  assert.deepEqual(imageIds(text).sort(), [A, B]);
});

test('fitSize keeps the ratio and never upscales', () => {
  assert.deepEqual(fitSize(3200, 1800), { width: 1600, height: 900 });
  assert.deepEqual(fitSize(900, 2400), { width: 600, height: 1600 });
  assert.deepEqual(fitSize(800, 600), { width: 800, height: 600 });
});

test('altFromName and imageMarkdown', () => {
  assert.equal(altFromName('release-plan_v2.png'), 'release plan v2');
  assert.equal(altFromName('image.png'), 'Image');
  assert.equal(altFromName('Screenshot.PNG'), 'Image');
  assert.equal(altFromName('chart [q4].webp'), 'chart \\[q4\\]');
  assert.equal(imageMarkdown('Image', A), `![Image](img:${A})`);
});

test('sha256Hex and file types', async () => {
  assert.equal(await sha256Hex(new TextEncoder().encode('abc')), 'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad');
  assert.equal(extOf('image/jpeg'), 'jpg');
  assert.equal(typeOfExt('JPG'), 'image/jpeg');
  assert.equal(extOf('text/html'), null);
});

test('exports show a picture from env.images, or its alt text', () => {
  const md = `![Chart](img:${A})`;
  assert.match(renderUnsafe(md, { images: { [A]: 'data:image/webp;base64,AAAA' } }), /<img src="data:image\/webp;base64,AAAA" alt="Chart">/);
  const plain = renderUnsafe(md);
  assert.doesNotMatch(plain, /<img/);
  assert.match(plain, /\[Chart\]/);
});

test('ZIP backups carry pictures and read them back', () => {
  const note = { id: 'note-0001', workspace_id: null, title: 'T', snippet: '', content_md: `![x](img:${A})`, is_pinned: false, is_trashed: false, updated_at: '2026-12-21T00:00:00.000Z', deleted_at: null, version: 1 };
  const bytes = new Uint8Array([1, 2, 3]);
  const zip = backupZip([note], [{ id: A, type: 'image/webp', bytes }, { id: B, type: 'text/html', bytes }]);
  const r = readZip(zip);
  assert.ok(r.backup);
  assert.deepEqual(r.images, [{ id: A, type: 'image/webp', bytes }]);
});
