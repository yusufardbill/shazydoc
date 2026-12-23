// Markdown rendering for export (.html, PDF) plus backup files (JSON, ZIP).
// Rendering is two-layered: markdown-it with raw HTML disabled (user HTML is
// escaped, javascript:/vbscript:/file:/data: links rejected), then DOMPurify
// with a strict allowlist when a DOM is available.
import MarkdownIt from 'markdown-it';
import { zipSync, unzipSync, strToU8, strFromU8 } from 'fflate';
import { splitFrontmatter } from './parser.js';
import { labelRoleBlocks, roleLabels } from './lens.js';
import { buildBackup, slugify } from './notes.js';
import { noteLinkId } from './links.js';
import { CALLOUTS, calloutKind, isDiff, diffKinds } from './blocks.js';
import { imageId, extOf, typeOfExt } from './images.js';

const md = new MarkdownIt({ html: false, linkify: false, typographer: false });

// ```mermaid fences become slot paragraphs when env.diagrams is set, so the
// rendered SVG can be put back in after sanitizing. The slot token is random
// per render, so note text cannot forge one.
const defaultFence = md.renderer.rules.fence;
md.renderer.rules.fence = (tokens, idx, options, env, self) => {
  const t = tokens[idx];
  if (env && env.diagrams && t.info.trim().toLowerCase() === 'mermaid') {
    env.diagrams.sources.push(t.content);
    return `<p>${env.diagrams.token}${env.diagrams.sources.length - 1}</p>\n`;
  }
  if (isDiff(t.info)) {
    const lines = t.content.replace(/\n$/, '').split('\n');
    const kinds = diffKinds(lines);
    const body = lines.map((l, i) => (kinds[i] ? `<span class="diff-${kinds[i]}">${escapeHtml(l)}\n</span>` : `${escapeHtml(l)}\n`));
    return `<pre><code class="diff">${body.join('')}</code></pre>\n`;
  }
  return defaultFence(tokens, idx, options, env, self);
};

// Links to other notes ([text](note:id)) only work inside the app, so
// exports and share pages show their text without a link.
md.core.ruler.push('note_links', (state) => {
  for (const t of state.tokens) {
    if (t.type !== 'inline' || !t.children) continue;
    let drop = false;
    t.children = t.children.filter((c) => {
      if (c.type === 'link_open' && noteLinkId(c.attrGet('href') || '')) { drop = true; return false; }
      if (c.type === 'link_close' && drop) { drop = false; return false; }
      return true;
    });
  }
});

// Pictures in notes (![alt](img:id)) point at nothing outside the app:
// env.images maps an id to the URL to use (a data: URL in exports, the share
// link's image address on a share page). Without one the picture becomes its
// alt text.
md.core.ruler.push('note_images', (state) => {
  const urls = (state.env && state.env.images) || {};
  for (const t of state.tokens) {
    if (t.type !== 'inline' || !t.children) continue;
    t.children = t.children.map((c) => {
      if (c.type !== 'image') return c;
      const id = imageId(c.attrGet('src') || '');
      if (!id) return c;
      const url = Object.prototype.hasOwnProperty.call(urls, id) ? urls[id] : null;
      if (url) { c.attrSet('src', url); return c; }
      const text = new state.Token('text', '', 0);
      text.content = `[${c.content || 'Image'}]`;
      return text;
    });
  }
});

// Callouts: a top-level quote whose first line is [!NOTE] (or another marker
// in blocks.js) becomes a titled box. A marker with nothing after it stays a
// quote, as on GitHub.
md.core.ruler.push('callouts', (state) => {
  const out = [];
  let open = false;
  const tokens = state.tokens;
  for (let i = 0; i < tokens.length; i++) {
    const t = tokens[i];
    if (t.type === 'blockquote_close' && t.level === 0 && open) { t.tag = 'div'; open = false; }
    out.push(t);
    if (t.type !== 'blockquote_open' || t.level !== 0 || tokens[i + 1]?.type !== 'paragraph_open') continue;
    const inline = tokens[i + 2];
    const kind = calloutKind(inline.content.split('\n')[0]);
    const more = inline.content.includes('\n');
    if (!kind || (!more && tokens[i + 4].type === 'blockquote_close')) continue;
    open = true;
    t.tag = 'div';
    t.attrSet('class', `callout callout-${kind}`);
    const p = new state.Token('paragraph_open', 'p', 1);
    p.block = true;
    p.attrSet('class', 'callout-title');
    const title = new state.Token('inline', '', 0);
    title.children = [new state.Token('text', '', 0)];
    title.children[0].content = CALLOUTS[kind];
    const end = new state.Token('paragraph_close', 'p', -1);
    end.block = true;
    out.push(p, title, end);
    if (more) inline.children.splice(0, inline.children.findIndex((c) => c.type === 'softbreak' || c.type === 'hardbreak') + 1);
    else i += 3; // the marker was a paragraph of its own
  }
  state.tokens = out;
});

const ALLOWED_TAGS = ['p', 'br', 'hr', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'strong', 'em', 's', 'del', 'code', 'pre',
  'blockquote', 'ul', 'ol', 'li', 'a', 'img', 'table', 'thead', 'tbody', 'tr', 'th', 'td', 'input', 'div', 'span'];
const ALLOWED_ATTR = ['href', 'title', 'src', 'alt', 'type', 'checked', 'disabled', 'start', 'align', 'class'];
// The renderer's own classes, as whole attribute values. Note text can set a
// class (the word after ```), so anything else is dropped.
const ALLOWED_CLASSES = new Set(['task', 'role-tag', 'role-tag role-tag-end', 'callout-title', 'diff',
  ...Object.keys(CALLOUTS).map((k) => `callout callout-${k}`), ...['add', 'del', 'hunk', 'file'].map((k) => `diff-${k}`)]);
const SAFE_URL = /^(?:https?:|mailto:|#|\/(?![/\\]))/i;
const SAFE_IMG = /^data:image\/(?:png|jpeg|gif|webp);base64,[a-z0-9+/=]+$/i;

let purifier = null;
export function setPurifier(p) {
  purifier = p;
  purifier.addHook('uponSanitizeAttribute', (node, data) => {
    const v = data.attrValue.trim();
    if ((data.attrName === 'href' || data.attrName === 'src') && !SAFE_URL.test(v) && !(data.attrName === 'src' && node.tagName === 'IMG' && SAFE_IMG.test(v))) {
      data.keepAttr = false;
    }
    if (data.attrName === 'class' && !ALLOWED_CLASSES.has(data.attrValue)) data.keepAttr = false;
    if (node.tagName === 'INPUT' && data.attrName === 'type' && data.attrValue !== 'checkbox') data.keepAttr = false;
  });
  purifier.addHook('afterSanitizeAttributes', (node) => {
    if (node.tagName === 'A') node.setAttribute('rel', 'noopener noreferrer nofollow');
  });
}

// GFM task list items: "[ ] " / "[x] " at the start of a list item.
function taskLists(html) {
  return html.replace(/<li>(<p>)?\[([ xX])\] /g, (_, p, c) =>
    `<li class="task">${p || ''}<input type="checkbox" disabled${c === ' ' ? '' : ' checked'}> `);
}

// Raw markdown -> HTML string. Frontmatter is dropped from rendered output.
export function renderUnsafe(text, env = {}) {
  return roleLabels(taskLists(md.render(labelRoleBlocks(splitFrontmatter(text).body), env)));
}

export function sanitizeHtml(html) {
  if (!purifier) throw new Error('sanitizer not initialised');
  return purifier.sanitize(html, { ALLOWED_TAGS, ALLOWED_ATTR, ALLOW_DATA_ATTR: false });
}

export const renderMarkdown = (text, env) => sanitizeHtml(renderUnsafe(text, env));

function slotToken() {
  const b = new Uint8Array(12);
  crypto.getRandomValues(b);
  return `MERMAIDSLOT${Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('')}N`;
}

export function svgDataUrl(svg) {
  const bytes = new TextEncoder().encode(svg);
  let bin = '';
  for (let i = 0; i < bytes.length; i += 0x8000) bin += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return `data:image/svg+xml;base64,${btoa(bin)}`;
}

// Replaces slot paragraphs in already-sanitized HTML. Each diagram goes in as
// an <img> of a data: SVG, which cannot run script; a failed one goes back to
// its escaped source as a code block.
export function insertDiagrams(html, token, sources, svgs) {
  return html.replace(new RegExp(`<p>${token}(\\d+)</p>`, 'g'), (_, i) => {
    const svg = svgs[Number(i)];
    if (typeof svg === 'string') return `<figure class="diagram"><img alt="Diagram" src="${svgDataUrl(svg)}"></figure>`;
    return `<pre><code>${escapeHtml(sources[Number(i)] ?? '')}</code></pre>`;
  });
}

// Markdown -> sanitized HTML with a slot paragraph (token + index) for each
// ```mermaid source.
export function renderWithSlots(text, images = {}) {
  const env = { diagrams: { token: slotToken(), sources: [] }, images };
  const html = renderMarkdown(text, env);
  return { html, ...env.diagrams };
}

// Markdown -> sanitized HTML plus the ```mermaid sources drawn by renderSvg
// (async, returns a sanitized SVG string). renderSvg is only called when the
// note has a mermaid block. Slots are left in `html` for the caller.
export async function renderDiagramParts(text, renderSvg, images = {}) {
  const { html, token, sources } = renderWithSlots(text, images);
  const svgs = [];
  for (const src of sources) svgs.push(await renderSvg(src).catch(() => null));
  return { html, token, sources, svgs };
}

export async function renderWithDiagrams(text, renderSvg, images = {}) {
  const r = await renderDiagramParts(text, renderSvg, images);
  return r.sources.length ? insertDiagrams(r.html, r.token, r.sources, r.svgs) : r.html;
}

const escapeHtml = (s) => String(s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c]);

const EXPORT_CSS = `body{margin:0;padding:48px 24px;background:#FAF9F6;color:#1F1E1C}
.doc{font:400 17px/1.75 Newsreader,Lora,Georgia,serif;max-width:680px;margin:0 auto}
h1,h2,h3{line-height:1.3;letter-spacing:-.3px}a{color:#C85A3F}img{max-width:100%}
code{font:13px 'JetBrains Mono',ui-monospace,monospace;background:#F2EFE9;padding:1px 4px;border-radius:4px}
pre{background:#F2EFE9;padding:12px 16px;border-radius:6px;overflow-x:auto}pre code{background:none;padding:0}
blockquote{margin:0;padding:4px 16px;border-left:2px solid #C85A3F;background:#F5F2EB;font-style:italic;color:#4A4742}
figure.diagram{margin:16px 0;text-align:center}table{border-collapse:collapse}th,td{border:1px solid #E5E2DA;padding:4px 10px}li.task{list-style:none}
:root{--note:#3F6285;--tip:#4F6D56;--important:#75517F;--warning:#8A5A12;--caution:#9E3B23;--add:#E4ECE4;--del:#F4E8E4;--box:#F5F2EB;--muted:#757169}
.callout{margin:16px 0;padding:8px 16px;border-left:3px solid var(--c);background:var(--box);border-radius:0 6px 6px 0}.callout>:last-child{margin-bottom:0}
.callout-title{margin:0 0 4px;font:600 13px/1.6 system-ui,sans-serif;color:var(--c)}.callout-title+*{margin-top:0}
.callout-note{--c:var(--note)}.callout-tip{--c:var(--tip)}.callout-important{--c:var(--important)}.callout-warning{--c:var(--warning)}.callout-caution{--c:var(--caution)}
pre code.diff{display:inline-block;min-width:100%;font-variant-ligatures:none}.diff span{display:block}.diff-add{background:var(--add);color:var(--tip)}.diff-del{background:var(--del);color:var(--caution)}.diff-hunk,.diff-file{color:var(--muted)}
.role-tag{font:11px/1.6 system-ui,sans-serif;letter-spacing:.04em;text-transform:uppercase;color:var(--tip);border-top:1px dashed #B9B4A8;padding-top:4px;margin:12px 0 4px}.role-tag-end{padding:0;margin:4px 0 12px}
@media (prefers-color-scheme:dark){body{background:#1E1E1C;color:#ECEAE4}code,pre{background:#151513}blockquote{background:#242320;color:#B5B1A8}a{color:#E07A5F}figure.diagram img{background:#FAF9F6;border-radius:6px}
:root{--note:#8FB3D9;--tip:#9DB59B;--important:#C3A0CE;--warning:#D9AE63;--caution:#E07A5F;--add:#222B22;--del:#31231F;--box:#242320;--muted:#8E8A82}}`;

// Standalone HTML file. Its own CSP blocks every script, so even a missed
// sanitizer case cannot execute when the file is opened.
export function toStandaloneHtml(title, text, bodyHtml) {
  const body = bodyHtml ?? renderMarkdown(text);
  return `<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; img-src https: data:">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>${escapeHtml(title || 'Note')}</title><style>${EXPORT_CSS}</style></head>
<body><article class="doc">${body}</article></body></html>`;
}

export function download(filename, data, type) {
  const blob = data instanceof Blob ? data : new Blob([data], { type });
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export const noteFilename = (note, ext) => `${slugify(note.title)}.${ext}`;

export function backupJson(notes) {
  return JSON.stringify(buildBackup(notes), null, 2);
}

// ZIP = backup.json (lossless) + one readable .md per note + the pictures
// they use as images/<id>.<ext> ([{ id, type, bytes }]).
export function backupZip(notes, images = []) {
  const files = { 'backup.json': strToU8(backupJson(notes)) };
  for (const img of images) {
    const ext = extOf(img.type);
    if (ext) files[`images/${img.id}.${ext}`] = [img.bytes, { level: 0 }];
  }
  const used = new Set();
  for (const n of buildBackup(notes).notes) {
    let base = `notes/${n.is_trashed ? 'trash/' : ''}${slugify(n.title)}`;
    let name = `${base}.md`;
    for (let i = 2; used.has(name); i++) name = `${base}-${i}.md`;
    used.add(name);
    files[name] = strToU8(n.content_md);
  }
  return zipSync(files, { level: 6 });
}

const MAX_UNZIPPED = 100 * 1024 * 1024;

const ZIP_IMAGE = /^images\/([0-9a-f]{64})\.(webp|jpg|png|gif)$/;

// Returns { backup, images } when backup.json exists, else { markdown:
// [{name,text}], images }. images is [{ id, type, bytes }]; the caller checks
// each id against its bytes.
export function readZip(bytes) {
  let total = 0;
  const entries = unzipSync(bytes, {
    filter: (f) => {
      total += f.originalSize;
      if (total > MAX_UNZIPPED) throw new Error('ZIP contents are too large (max 100 MB).');
      return f.name === 'backup.json' || /\.(md|markdown)$/i.test(f.name) || ZIP_IMAGE.test(f.name);
    },
  });
  const images = [];
  for (const [name, bytes] of Object.entries(entries)) {
    const m = ZIP_IMAGE.exec(name);
    if (m) images.push({ id: m[1], type: typeOfExt(m[2]), bytes });
  }
  if (entries['backup.json']) return { backup: JSON.parse(strFromU8(entries['backup.json'])), images };
  return {
    images,
    markdown: Object.entries(entries)
      .filter(([name]) => !name.startsWith('__MACOSX/') && !ZIP_IMAGE.test(name))
      .map(([name, data]) => ({ name: name.split('/').pop(), text: strFromU8(data) })),
  };
}
