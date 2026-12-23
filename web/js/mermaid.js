// Lazy Mermaid renderer. Nothing loads until a note shows a ```mermaid
// block; then a hidden same-origin iframe (/mermaid-frame.html) loads the
// mermaid bundle and draws there, so the app page keeps its strict CSP.
// Safety: securityLevel 'strict' and DOMPurify's SVG profile in the frame,
// and the result is only ever shown as an <img> (blob: or data: URL), where
// an SVG cannot run script or reach the page.

const MAX_SOURCE = 20000;
const TIMEOUT_MS = 15000;
let frameReady = null;
let frame = null;
let nextId = 0;
const pending = new Map(); // id -> {resolve, reject, timer}
const cache = new Map(); // theme + source -> Promise<svg string>
const MAX_CACHED = 100;

function onMessage(e) {
  if (e.origin !== location.origin || !frame || e.source !== frame.contentWindow) return;
  const d = e.data || {};
  const p = pending.get(d.id);
  if (!p) return;
  pending.delete(d.id);
  clearTimeout(p.timer);
  if (typeof d.svg === 'string') p.resolve(d.svg);
  else p.reject(new Error(typeof d.error === 'string' ? d.error : 'Diagram failed to render.'));
}

function ensureFrame() {
  if (frameReady) return frameReady;
  frameReady = new Promise((resolve, reject) => {
    frame = document.createElement('iframe');
    frame.src = '/mermaid-frame.html';
    frame.title = 'Diagram renderer';
    frame.setAttribute('aria-hidden', 'true');
    frame.tabIndex = -1;
    frame.className = 'mermaid-frame';
    const timer = setTimeout(() => {
      window.removeEventListener('message', ready);
      reject(new Error('Diagram renderer failed to load.'));
    }, TIMEOUT_MS);
    const ready = (e) => {
      if (e.origin !== location.origin || e.source !== frame.contentWindow || !e.data || e.data.ready !== true) return;
      window.removeEventListener('message', ready);
      clearTimeout(timer);
      window.addEventListener('message', onMessage);
      resolve();
    };
    window.addEventListener('message', ready);
    document.body.append(frame);
  });
  frameReady.catch(() => { frameReady = null; frame?.remove(); frame = null; });
  return frameReady;
}

async function draw(src, theme) {
  await ensureFrame();
  const id = ++nextId;
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => { pending.delete(id); reject(new Error('Diagram took too long to render.')); }, TIMEOUT_MS);
    pending.set(id, { resolve, reject, timer });
    frame.contentWindow.postMessage({ id, src, theme }, location.origin);
  });
}

const currentTheme = () => (document.documentElement.dataset.theme === 'dark' ? 'dark' : 'light');

// Returns a sanitized SVG string for the given source and theme.
export function renderMermaidSvg(src, theme = currentTheme()) {
  if (src.length > MAX_SOURCE) return Promise.reject(new Error('Diagram is too large.'));
  return remember(cache, `${theme}\u0000${src}`, () => draw(src, theme));
}

// The promise kept under key, or a new one from make. A failed one isn't
// kept: the renderer may only have been offline or slow to load.
export function remember(map, key, make, max = MAX_CACHED) {
  if (!map.has(key)) {
    const p = make();
    map.set(key, p);
    p.catch(() => { if (map.get(key) === p) map.delete(key); });
    if (map.size > max) map.delete(map.keys().next().value);
  }
  return map.get(key);
}

export function svgBlobUrl(svg) {
  return URL.createObjectURL(new Blob([svg], { type: 'image/svg+xml' }));
}
