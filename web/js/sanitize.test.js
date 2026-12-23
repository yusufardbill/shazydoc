// Runs the real sanitizer (DOMPurify on jsdom), the layer that protects
// exports and public share pages.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { JSDOM } from 'jsdom';
import createDOMPurify from 'dompurify';
import { setPurifier, sanitizeHtml, renderMarkdown, renderWithDiagrams } from './exporter.js';

const { window } = new JSDOM('');
setPurifier(createDOMPurify(window));

const dom = (html) => { const d = window.document.createElement('div'); d.innerHTML = html; return d; };

// Everything a page could run or load by itself.
function assertInert(html, label) {
  const d = dom(html);
  assert.equal(d.querySelector('script,style,iframe,object,embed,form,svg,math,link,meta,base,template,button,textarea'), null, `${label}: ${html}`);
  for (const el of d.querySelectorAll('*')) {
    for (const a of el.attributes) {
      assert.ok(!/^on|^style$|^srcset$|^id$|^name$/i.test(a.name), `${label}: ${a.name} in ${html}`);
      if (a.name === 'href' || a.name === 'src') assert.ok(!/^\s*(javascript|vbscript|file|data:text|data:image\/svg|\/[/\\])/i.test(a.value), `${label}: ${a.value}`);
    }
  }
}

const HTML = [
  '<script>alert(1)</script>',
  '<img src=x onerror=alert(1)>',
  '<svg onload=alert(1)><script>alert(1)</script></svg>',
  '<math><mtext><table><mglyph><style><img src=x onerror=alert(1)></style></mglyph></table></mtext></math>',
  '<a href="javascript:alert(1)">x</a>',
  '<a href="java&#10;script:alert(1)">x</a>',
  '<a href="//evil.example/x">x</a>',
  '<a href="/\\evil.example/x">x</a>',
  '<img src="data:image/svg+xml;base64,PHN2Zy8+">',
  '<iframe src="https://evil.example"></iframe>',
  '<form action="https://evil.example"><input name=password type=password></form>',
  '<div style="position:fixed;inset:0" id="share-foot" class="overlay">x</div>',
  '<details open ontoggle=alert(1)>x</details>',
];

test('hostile HTML is inert after the sanitizer alone', () => {
  for (const h of HTML) assertInert(sanitizeHtml(h), h);
});

test('hostile HTML in a note is inert, also inside callouts, diffs and role blocks', () => {
  for (const h of HTML) {
    for (const md of [h, `> [!NOTE]\n> ${h}`, `> [!WARNING]\n>\n> - ${h}`, `\`\`\`diff\n+${h}\n-${h}\n\`\`\``,
      `<!-- role:qa-only -->\n${h}\n<!-- /role:qa-only -->`, `[a](${h})`, `\`\`\`${h}\nx\n\`\`\``]) assertInert(renderMarkdown(md), md);
  }
});

test('only the classes the renderer makes survive', () => {
  assert.equal(sanitizeHtml('<div class="overlay">x</div>'), '<div>x</div>');
  assert.equal(sanitizeHtml('<div class="callout callout-note share-foot">x</div>'), '<div>x</div>');
  assert.equal(sanitizeHtml('<div class="callout callout-note">x</div>'), '<div class="callout callout-note">x</div>');
  assert.equal(renderMarkdown('```overlay\nx\n```'), '<pre><code>x\n</code></pre>\n');
});

test('a password field never survives', () => {
  assert.equal(dom(sanitizeHtml('<input type="password">')).querySelector('[type=password]'), null);
});

test('callouts get a title and keep their Markdown', () => {
  const d = dom(renderMarkdown('> [!WARNING]\n> Take a **backup** first.\n>\n> - one\n\n> [!tip]\n>\n> Later paragraph'));
  const [a, b] = d.querySelectorAll('div.callout');
  assert.equal(a.className, 'callout callout-warning');
  assert.equal(a.querySelector('p.callout-title').textContent, 'Warning');
  assert.equal(a.querySelector('strong').textContent, 'backup');
  assert.equal(a.querySelectorAll('li').length, 1);
  assert.equal(b.className, 'callout callout-tip');
  assert.equal(b.querySelectorAll('p').length, 2);
  assert.ok(!d.textContent.includes('[!'));
});

test('other quotes stay quotes', () => {
  for (const md of ['> plain', '> [!INFO]\n> x', '> [!NOTE] same line', '> [!NOTE]', '> a\n>\n> > [!NOTE]\n> > nested', '- > [!NOTE]\n  > in a list']) {
    const d = dom(renderMarkdown(md));
    assert.ok(d.querySelector('blockquote'), md);
    assert.equal(d.querySelector('.callout'), null, md);
  }
});

test('diff blocks color their lines and keep the text', () => {
  const code = dom(renderMarkdown('```diff\n@@ -1 +1 @@\n-a < b\n+a > b\n same\n```')).querySelector('code');
  assert.equal(code.className, 'diff');
  assert.equal(code.textContent, '@@ -1 +1 @@\n-a < b\n+a > b\n same\n');
  assert.deepEqual([...code.querySelectorAll('span')].map((s) => s.className), ['diff-hunk', 'diff-del', 'diff-add']);
});

test('role labels and task items keep their look', () => {
  const d = dom(renderMarkdown('<!-- role:qa-only -->\nsecret\n<!-- /role:qa-only -->\n\n- [x] done'));
  assert.equal(d.querySelector('div.role-tag').textContent, 'qa only');
  assert.ok(d.querySelector('div.role-tag-end'));
  assert.ok(d.querySelector('li.task input[type=checkbox]'));
});

test('diagrams are images; a failed one shows its source', async () => {
  const draw = async (src) => { if (src.includes('bad')) throw new Error('x'); return '<svg xmlns="http://www.w3.org/2000/svg"/>'; };
  const d = dom(await renderWithDiagrams('```mermaid\ngraph TD\n```\n\n```mermaid\nbad <img src=x onerror=alert(1)>\n```', draw));
  assert.match(d.querySelector('figure.diagram img').src, /^data:image\/svg\+xml;base64,/);
  assert.equal(d.querySelectorAll('img').length, 1);
  assert.ok(d.querySelector('pre code').textContent.startsWith('bad <img'));
});
