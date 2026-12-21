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

const ALLOWED_TAGS = ['p', 'br', 'hr', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'strong', 'em', 's', 'del', 'code', 'pre',
  'blockquote', 'ul', 'ol', 'li', 'a', 'img', 'table', 'thead', 'tbody', 'tr', 'th', 'td', 'input'];
const ALLOWED_ATTR = ['href', 'title', 'src', 'alt', 'type', 'checked', 'disabled', 'start', 'align'];
const SAFE_URL = /^(?:https?:|mailto:|#|\/(?!\/))/i;
const SAFE_IMG = /^data:image\/(?:png|jpeg|gif|webp);base64,[a-z0-9+/=]+$/i;

let purifier = null;
export function setPurifier(p) {
  purifier = p;
  purifier.addHook('uponSanitizeAttribute', (node, data) => {
    const v = data.attrValue.trim();
    if ((data.attrName === 'href' || data.attrName === 'src') && !SAFE_URL.test(v) && !(data.attrName === 'src' && node.tagName === 'IMG' && SAFE_IMG.test(v))) {
      data.keepAttr = false;
    }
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

export function renderMarkdown(text, env) {
  const html = renderUnsafe(text, env);
  if (!purifier) throw new Error('sanitizer not initialised');
  return purifier.sanitize(html, { ALLOWED_TAGS, ALLOWED_ATTR, ALLOW_DATA_ATTR: false });
}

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

// Markdown -> sanitized HTML plus the ```mermaid sources drawn by renderSvg
// (async, returns a sanitized SVG string). renderSvg is only called when the
// note has a mermaid block. Slots are left in `html` for the caller.
export async function renderDiagramParts(text, renderSvg, images = {}) {
  const env = { diagrams: { token: slotToken(), sources: [] }, images };
  const html = renderMarkdown(text, env);
  const { sources, token } = env.diagrams;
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
@media (prefers-color-scheme:dark){body{background:#1E1E1C;color:#ECEAE4}code,pre{background:#151513}blockquote{background:#242320;color:#B5B1A8}a{color:#E07A5F}}`;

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
