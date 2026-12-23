// Public share page (/p/<slug>): fetches the note and renders it with the
// same sanitizer as exports (markdown-it with raw HTML off, then DOMPurify).
// Mermaid loads only when the note has a diagram, and draws in its own frame.
import DOMPurify from 'dompurify';
import { setPurifier, renderWithSlots, svgDataUrl } from './exporter.js';
import { renderMermaidSvg } from './mermaid.js';
import { imageIds } from './images.js';

setPurifier(DOMPurify);

const $ = (id) => document.getElementById(id);
const status = $('share-status');

function fail(msg) {
  status.textContent = msg;
  status.hidden = false;
}

// Shows each diagram's source as code at once, then swaps in the drawings
// one by one, so a slow or broken diagram never holds up the page.
async function drawDiagrams(doc, token, sources) {
  const slots = [];
  for (const p of doc.querySelectorAll('p')) {
    const i = p.textContent.startsWith(token) ? Number(p.textContent.slice(token.length)) : NaN;
    if (!(i in sources)) continue;
    const pre = document.createElement('pre');
    pre.appendChild(document.createElement('code')).textContent = sources[i];
    p.replaceWith(pre);
    slots.push([pre, sources[i]]);
  }
  for (const [pre, src] of slots) {
    try {
      const img = document.createElement('img');
      img.alt = 'Diagram';
      img.src = svgDataUrl(await renderMermaidSvg(src));
      const fig = document.createElement('figure');
      fig.className = 'diagram';
      fig.append(img);
      pre.replaceWith(fig);
    } catch (_) { /* the source stays */ }
  }
}

async function load() {
  const slug = location.pathname.split('/')[2] || '';
  let res;
  try {
    res = await fetch(`/api/p/${encodeURIComponent(slug)}`, { credentials: 'omit', cache: 'no-store' });
  } catch (_) {
    fail("Couldn't load this page. Check your connection and try again.");
    return;
  }
  if (res.status === 429) return fail('Too many visits right now. Try again in a minute.');
  if (!res.ok) return fail("This link doesn't exist or is no longer shared.");
  const note = await res.json();
  const doc = $('share-doc');
  // Pictures come from this link's own image address.
  const images = {};
  for (const id of imageIds(note.content_md || '')) images[id] = `/api/p/${encodeURIComponent(slug)}/images/${id}`;
  const { html, token, sources } = renderWithSlots(note.content_md || '', images);
  doc.innerHTML = html;
  if (!doc.querySelector('h1') && note.title) {
    const h = document.createElement('h1');
    h.textContent = note.title;
    doc.prepend(h);
  }
  document.title = `${note.title || 'Shared note'} · Shazydoc`;
  const updated = new Date(note.updated_at);
  $('share-updated').textContent = `Updated ${updated.toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' })}`;
  if (note.report_url) {
    const a = $('share-report');
    a.href = note.report_url;
    a.hidden = false;
    $('share-report-sep').hidden = false;
  }
  status.hidden = true;
  doc.hidden = false;
  $('share-foot').hidden = false;
  drawDiagrams(doc, token, sources);
}

load();
