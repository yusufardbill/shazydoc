// Runs inside /mermaid-frame.html (a hidden same-origin iframe). Takes
// {id, src, theme} from the app page, answers {id, svg} or {id, error}.
import mermaid from 'mermaid';
import DOMPurify from 'dompurify';

const FONT = "system-ui, -apple-system, 'Segoe UI', Roboto, sans-serif";
let seq = 0;

// Give the SVG its natural size: as an <img>, width="100%" would stretch
// small diagrams to the column width.
function fixSize(svg) {
  const doc = new DOMParser().parseFromString(svg, 'image/svg+xml');
  const el = doc.documentElement;
  const vb = (el.getAttribute('viewBox') || '').split(/[\s,]+/).map(Number);
  if (vb.length === 4 && vb.every(Number.isFinite)) {
    el.setAttribute('width', String(Math.ceil(vb[2])));
    el.setAttribute('height', String(Math.ceil(vb[3])));
    el.removeAttribute('style');
  }
  return new XMLSerializer().serializeToString(el);
}

window.addEventListener('message', async (e) => {
  if (e.origin !== location.origin || e.source !== window.parent) return;
  const { id, src, theme } = e.data || {};
  if (typeof id !== 'number' || typeof src !== 'string') return;
  const reply = (msg) => window.parent.postMessage({ id, ...msg }, location.origin);
  try {
    mermaid.initialize({
      startOnLoad: false,
      securityLevel: 'strict',
      theme: theme === 'dark' ? 'dark' : 'neutral',
      htmlLabels: false, // plain SVG text renders inside an <img>; foreignObject may not
      flowchart: { htmlLabels: false },
      fontFamily: FONT,
      maxTextSize: 20000,
    });
    const elId = `mmd-${++seq}`;
    const { svg } = await mermaid.render(elId, src);
    document.getElementById(elId)?.remove();
    document.getElementById(`d${elId}`)?.remove();
    // Sanitized here: this page allows the inline styles an SVG carries.
    const clean = DOMPurify.sanitize(fixSize(svg), { USE_PROFILES: { svg: true, svgFilters: true }, ADD_TAGS: ['style'] });
    reply({ svg: clean });
  } catch (err) {
    reply({ error: String((err && err.message) || err).split('\n')[0].slice(0, 200) });
  }
});

window.parent.postMessage({ ready: true }, location.origin);
