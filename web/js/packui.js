// Compile AI Context Pack modal (docs/planning/phase-2.md P2.2). Built in the browser from
// the notes of the current space; the secret scanner (P2.3) holds Copy and
// Download until the person confirms they reviewed what it found.
// User strings only reach the DOM through text nodes.
import { selectPack, compilePack, newNonce } from './pack.js';
import { scan } from './scan.js';
import { download } from './exporter.js';

let overlay = null;

const LENSES = [['', 'No lens (no role blocks)'], ['backend', 'Backend'], ['frontend', 'Frontend'], ['marketing', 'Marketing']];

function close() {
  if (overlay) overlay.hidden = true;
}

export const isPackOpen = () => !!overlay && !overlay.hidden;

// opts: { el, toast, notes, spaceName, lens, inWorkspace }
export function openPackDialog(opts) {
  const { el, toast } = opts;
  if (!overlay) {
    overlay = el('div', { class: 'overlay', id: 'pack-dialog' });
    overlay.addEventListener('click', (e) => { if (e.target === overlay) close(); });
    overlay.addEventListener('keydown', (e) => { if (e.key === 'Escape') { e.stopPropagation(); close(); } });
    document.body.append(overlay);
  }
  const nonce = newNonce();
  const lens = el('select', { class: 'field small', id: 'pack-lens', 'aria-label': 'Lens' },
    LENSES.map(([v, label]) => el('option', { value: v }, label)));
  if (opts.lens && !LENSES.some(([v]) => v === opts.lens)) lens.append(el('option', { value: opts.lens }, opts.lens));
  lens.value = opts.lens || '';
  const toggle = (label, on) => {
    const box = el('input', { type: 'checkbox', checked: on });
    return [box, el('label', { class: 'pack-toggle' }, box, label)];
  };
  const [verified, verifiedRow] = toggle('Verified docs only', true);
  const [aiSafe, aiSafeRow] = toggle('AI-Safe only', true);
  const [header, headerRow] = toggle('Include system header (anti-hallucination instructions)', true);
  const [fresh, freshRow] = toggle('Include freshness date', true);
  const estimate = el('p', { class: 'dialog-text pack-estimate', 'aria-live': 'polite' });
  const findingsBox = el('div', { class: 'pack-findings' });
  const reviewed = el('input', { type: 'checkbox' });
  const copy = el('button', { class: 'btn primary' }, 'Copy Context Pack');
  const save = el('button', { class: 'btn' }, 'Download .md');
  let pack = null;

  function build() {
    const policy = { lens: lens.value, verifiedOnly: verified.checked, aiSafeOnly: aiSafe.checked };
    const now = new Date();
    const notes = [...opts.notes].sort((a, b) => b.updated_at.localeCompare(a.updated_at));
    const docs = selectPack(notes, policy, now);
    pack = compilePack(docs, { title: opts.spaceName, lens: lens.value, header: header.checked, freshness: fresh.checked, nonce, now });
    const e = pack.estimate;
    estimate.textContent = `${e.docs} document${e.docs === 1 ? '' : 's'} · ${e.chars.toLocaleString()} characters · `
      + `${(e.bytes / 1024).toFixed(1)} KB · about ${e.tokens.toLocaleString()} tokens`;
    const found = e.docs ? scan(pack.text) : [];
    reviewed.checked = false;
    if (found.length) {
      findingsBox.replaceChildren(
        el('p', { class: 'dialog-text acct-warn' }, `The scanner found ${found.length} thing${found.length === 1 ? '' : 's'} that may be private. Check them before you share this pack.`),
        el('ul', { class: 'pack-finding-list' }, found.slice(0, 20).map((f) => el('li', {}, `Line ${f.line}: ${f.label} (${f.excerpt})`))),
        el('label', { class: 'pack-toggle' }, reviewed, 'I reviewed these and they\'re fine to share'));
    } else {
      findingsBox.replaceChildren();
    }
    gate();
  }
  function gate() {
    const held = findingsBox.childElementCount > 0 && !reviewed.checked;
    copy.disabled = save.disabled = held || !pack?.estimate.docs;
  }
  for (const c of [lens, verified, aiSafe, header, fresh]) c.addEventListener('change', build);
  reviewed.addEventListener('change', gate);
  copy.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText(pack.text);
      toast('Context pack copied.');
    } catch {
      toast('Copy didn\'t work here. Use Download .md instead.', 4000);
    }
  });
  save.addEventListener('click', () => {
    const slug = (opts.spaceName || 'shazydoc').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '') || 'shazydoc';
    download(`${slug}-${lens.value || 'context'}-pack.md`, pack.text, 'text/markdown');
  });

  overlay.replaceChildren(el('div', { class: 'dialog pack', role: 'dialog', 'aria-modal': 'true', 'aria-labelledby': 'pack-title' },
    el('h2', { id: 'pack-title' }, 'Compile AI Context Pack'),
    el('p', { class: 'dialog-text muted' }, `From ${opts.spaceName}. One Markdown file to paste into an AI tool that has no MCP. Other roles' blocks and HTML comments are left out.`),
    el('div', { class: 'acct-row' }, el('label', { class: 'device-meta', for: 'pack-lens' }, 'Lens'), lens),
    el('div', { class: 'pack-toggles' }, verifiedRow, aiSafeRow, headerRow, freshRow),
    estimate, findingsBox,
    el('div', { class: 'dialog-actions' }, copy, save),
    el('p', { class: 'dialog-text muted pack-feed' }, opts.inWorkspace
      ? 'Read-Only Feed URL: for AI tools that read a link, make a "Read & feedback" token for this workspace under Account, AI access. The feed always holds verified, AI-safe documents for your lens only.'
      : 'A Read-Only Feed URL is available for shared workspaces.'),
    el('div', { class: 'dialog-foot' }, el('button', { class: 'text-btn', onclick: close }, 'Close'))));
  overlay.hidden = false;
  build();
  lens.focus();
}
