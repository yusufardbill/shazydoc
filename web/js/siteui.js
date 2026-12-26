// Publishing notes to the user's own website: the Sites section in the
// Account drawer, the dialog that manages a site, and "Publish to site…" in
// the note menu. The server (internal/publish) enforces every rule.
// User strings only ever reach the DOM through text nodes.
import { syncStatus, syncNow } from './sync.js';
import { plural, relativeTime } from './notes.js';
import { sha256Hex } from './images.js';
import { parseMeta } from './lens.js';
import { articleSlug, validSlug, coverOptions, localDate, deployMessage } from './articles.js';

let ctx = null; // { el, toast, api, rerender, closeDrawer, openGuide, getNote, flush }
let data = null; // { sites, can_publish, max_sites, endpoint }

export function initSiteUI(c) { ctx = c; }

export async function loadSites() {
  try { data = await ctx.api('GET', '/api/sites'); } catch { data = null; }
}

export function resetSiteUI() { data = null; close(); }

// Runs a change, then reloads the list. A failure shows as a toast and
// returns undefined.
async function act(btn, fn) {
  if (btn) btn.disabled = true;
  try {
    const r = await fn();
    await loadSites();
    ctx.rerender();
    return r ?? {};
  } catch (err) {
    ctx.toast(err.message, 7000);
    return undefined;
  } finally {
    if (btn) btn.disabled = false;
  }
}

const noteHash = (id) => sha256Hex(new TextEncoder().encode(ctx.getNote(id).content_md));

const deployToast = (done, r) => ctx.toast(deployMessage(done, r), r.deploy === 'failed' ? 9000 : 4000);

// ---------- dialog ----------

let overlay = null;

function close() { if (overlay) { overlay.hidden = true; overlay.replaceChildren(); } }

function draw(title, ...body) {
  const { el } = ctx;
  if (!overlay) {
    overlay = el('div', { class: 'overlay', id: 'site-dialog' });
    // mousedown, so selecting text and letting go outside doesn't close it.
    overlay.addEventListener('mousedown', (e) => { if (e.target === overlay) close(); });
    overlay.addEventListener('keydown', (e) => { if (e.key === 'Escape') { e.stopPropagation(); close(); } });
    document.body.append(overlay);
  }
  overlay.replaceChildren(el('div', { class: 'dialog tall', role: 'dialog', 'aria-modal': 'true', 'aria-labelledby': 'site-title' },
    el('h2', { id: 'site-title' }, title), ...body.filter(Boolean),
    el('div', { class: 'dialog-foot' }, el('button', { class: 'text-btn', onclick: close }, 'Close'))));
  overlay.hidden = false;
  (overlay.querySelector('input:not([readonly])') || overlay.querySelector('button')).focus();
}

const text = (s, cls = '') => ctx.el('p', { class: `dialog-text ${cls}`.trim() }, s);
const labeled = (label, input, hint) => ctx.el('label', { class: 'field-label' }, label, input, hint ? ctx.el('span', { class: 'device-meta' }, hint) : null);

function copyRow(value, label) {
  const { el, toast } = ctx;
  const input = el('input', { class: 'field mono', readonly: true, value, 'aria-label': label, onfocus: (e) => e.target.select() });
  return el('div', { class: 'acct-row' }, input, el('button', { class: 'btn small', type: 'button', onclick: async () => {
    try { await navigator.clipboard.writeText(value); toast('Copied.'); } catch { input.focus(); toast('Copy didn\'t work. Press Ctrl/⌘ C.'); }
  } }, 'Copy'));
}

const guideLink = () => ctx.el('button', { class: 'text-btn', type: 'button', onclick: () => { close(); ctx.closeDrawer(); ctx.openGuide('guide-integration'); } }, 'Read the Integration guide');

// ---------- drawer: sites ----------

export function sitesSection() {
  const { el } = ctx;
  if (!data || (!data.sites.length && !data.can_publish)) return null;
  const box = el('div', { class: 'acct-section' }, el('p', { class: 'acct-label' }, `Sites · ${data.sites.length}`));
  if (!data.can_publish) {
    box.append(el('p', { class: 'acct-text acct-warn' }, 'Your plan doesn\'t include publishing now, so your sites can\'t read articles. Pages they already built stay up.'));
  } else if (!data.sites.length) {
    box.append(el('p', { class: 'acct-text muted' }, 'Write articles here and show them on your own website.'));
  }
  if (data.sites.length) {
    box.append(el('ul', { class: 'devices' }, data.sites.map((s) => el('li', { class: 'device' },
      el('div', { class: 'device-main' },
        el('span', { class: 'device-name' }, s.name),
        el('span', { class: 'device-meta' }, `${plural(s.articles.length, 'article')} · ${s.last_used_at ? `read ${relativeTime(s.last_used_at, new Date())}` : 'not connected yet'}`)),
      el('button', { class: 'text-btn', onclick: () => { ctx.closeDrawer(); manage(s.id); } }, 'Manage')))));
  }
  if (data.can_publish && data.sites.length < data.max_sites) {
    box.append(el('div', { class: 'acct-row' },
      el('button', { class: 'btn', onclick: () => { ctx.closeDrawer(); addSite(); } }, 'Add a site'), guideLink()));
  }
  return box;
}

function addSite() {
  const { el } = ctx;
  const name = el('input', { class: 'field', maxlength: 60, placeholder: 'example.com', required: true, autocomplete: 'off' });
  const add = el('button', { class: 'btn primary', type: 'submit' }, 'Add site');
  draw('Add a site', text('Your site reads the notes you publish with a token of its own. It can\'t read your other notes or change anything.'),
    el('form', { onsubmit: async (e) => {
      e.preventDefault();
      const r = await act(add, () => ctx.api('POST', '/api/sites', { name: name.value }));
      if (r) manage(r.site.id, r.secret);
    } }, labeled('Name', name, 'Only you see it.'), el('div', { class: 'dialog-actions' }, add)));
}

// secret is a token that was just made; it can't be shown again.
function manage(id, secret = null) {
  const { el } = ctx;
  const s = data?.sites.find((x) => x.id === id);
  if (!s) { close(); return; }
  const token = secret
    ? el('div', { class: 'acct-card secret-box' },
      el('p', { class: 'acct-strong' }, 'Token'),
      el('p', { class: 'acct-text acct-warn' }, 'Copy it now. It won\'t be shown again.'),
      copyRow(secret, 'Token'),
      el('p', { class: 'acct-text' }, 'API address'),
      copyRow(data.endpoint, 'API address'),
      el('p', { class: 'acct-text' }, 'Keep the token in your site\'s build settings (for example SHAZYDOC_TOKEN), never in a page.'))
    : null;

  const hook = el('input', { class: 'field mono', type: 'url', autocomplete: 'off', placeholder: s.hook_host ? `https://${s.hook_host}/…` : 'https://' });
  const branch = el('input', { class: 'field', value: s.hook_branch, maxlength: 100, autocomplete: 'off' });
  const save = el('button', { class: 'btn', type: 'submit' }, 'Save');
  const rebuild = el('button', { class: 'btn', type: 'button', onclick: async () => {
    const r = await act(rebuild, () => ctx.api('POST', `/api/sites/${id}/deploy`));
    if (r) ctx.toast(r.deploy === 'started' ? 'Your site is being rebuilt.' : r.deploy_error || 'This site has no deploy hook.', 7000);
  } }, 'Rebuild site');
  const removeHook = el('button', { class: 'text-btn danger', type: 'button', onclick: async () => {
    if (await act(removeHook, () => ctx.api('PATCH', `/api/sites/${id}`, { hook_url: '' }))) { ctx.toast('Deploy hook removed.'); manage(id, secret); }
  } }, 'Remove hook');
  const hookForm = el('form', { onsubmit: async (e) => {
    e.preventDefault();
    const change = { hook_branch: branch.value };
    if (hook.value.trim()) change.hook_url = hook.value;
    if (await act(save, () => ctx.api('PATCH', `/api/sites/${id}`, change))) { ctx.toast('Saved.'); manage(id, secret); }
  } },
  labeled('Deploy hook', hook, s.hook_host
    ? `Set to an address on ${s.hook_host}. Paste a new one to replace it.`
    : 'Optional. The address your host gives you to start a build. Shazydoc calls it when you publish.'),
  labeled('Branch', branch, 'The branch your host builds. Dokploy checks it.'),
  el('div', { class: 'dialog-actions' }, save, s.hook_host ? rebuild : null, s.hook_host ? removeHook : null));

  const articles = s.articles.length ? el('ul', { class: 'devices' }, s.articles.map((a) => {
    const un = el('button', { class: 'text-btn danger', onclick: async () => { if (await unpublish(s, a, un)) manage(id, secret); } }, 'Unpublish');
    return el('li', { class: 'device' },
      el('div', { class: 'device-main' },
        el('span', { class: 'device-name' }, a.title),
        el('span', { class: 'device-meta' }, `/${a.slug} · ${!a.live ? 'hidden: the note is in Trash' : a.changed ? 'has unpublished changes' : 'up to date'}`)),
      un);
  })) : text('Nothing is published here yet. Open a note\'s menu and choose Publish to site.', 'muted');

  const replace = el('button', { class: 'btn', onclick: async () => {
    if (!confirm(`Replace the token of "${s.name}"? The old one stops working right away, so the next build fails until you put the new one in your site's settings.`)) return;
    const r = await act(replace, () => ctx.api('POST', `/api/sites/${id}/token`));
    if (r) manage(id, r.secret);
  } }, 'Replace token');
  const remove = el('button', { class: 'text-btn danger', onclick: async () => {
    if (!confirm(`Remove "${s.name}"? Its token stops working and its articles are unpublished. Your notes stay. Pages your site already built stay up until its next build.`)) return;
    if (await act(remove, () => ctx.api('DELETE', `/api/sites/${id}`))) { ctx.toast('Site removed.'); close(); }
  } }, 'Remove site');

  draw(s.name, token, hookForm, el('p', { class: 'acct-label' }, 'Articles'), articles,
    el('div', { class: 'dialog-actions' }, secret ? null : replace, remove, guideLink()));
}

async function unpublish(site, a, btn) {
  if (!confirm(`Unpublish "${a.title}" from ${site.name}? The note stays here. The page goes away when the site is built again.`)) return false;
  const r = await act(btn, () => ctx.api('DELETE', `/api/sites/${site.id}/articles/${encodeURIComponent(a.note_id)}`));
  if (r) deployToast('Unpublished.', r);
  return !!r;
}

// ---------- note menu: publish ----------

// Personal notes with sync on, and notes in a workspace the user owns: the
// server publishes its synced copy.
export function canPublishNote(n) {
  const s = syncStatus();
  if (!n || n.builtin || n.is_trashed || !s.signedIn || !data?.can_publish) return false;
  if (!n.workspace_id) return s.on && s.available;
  return s.workspaces.some((w) => w.id === n.workspace_id && w.role === 'owner' && !w.read_only);
}

export async function openPublishDialog(n, siteId = null) {
  const { el } = ctx;
  await loadSites();
  if (!data) { ctx.toast('Couldn\'t load your sites. Check your connection and try again.', 5000); return; }
  if (!data.sites.length) {
    draw('Publish to site', text('Show this note as an article on your own website. First add the site and connect it once.'),
      el('div', { class: 'dialog-actions' }, el('button', { class: 'btn primary', onclick: addSite }, 'Add a site'), guideLink()));
    return;
  }
  ctx.flush();
  const note = ctx.getNote(n.id);
  const site = data.sites.find((s) => s.id === siteId)
    || data.sites.find((s) => s.articles.some((a) => a.note_id === n.id)) || data.sites[0];
  const a = site.articles.find((x) => x.note_id === n.id);
  // The server refuses it too: the same rule as share links of workspace notes.
  const meta = note.workspace_id ? parseMeta(note.content_md) : null;
  if (meta && (meta.status !== 'verified' || meta.roles.length)) {
    const un = a ? el('button', { class: 'text-btn danger', type: 'button', onclick: async () => { if (await unpublish(site, a, un)) close(); } }, 'Unpublish') : null;
    draw('Publish to site',
      text(meta.status !== 'verified'
        ? 'From a workspace, only verified notes can be published. When you\'ve read this one, set its status at the very top of the note, then publish.'
        : 'This note is limited to some roles, so it can\'t be published. Remove the roles line at the top of the note first.'),
      meta.status !== 'verified' ? el('pre', { class: 'snippet' }, '---\nstatus: verified\n---') : null,
      a ? text(`The version published on ${site.name} stays up.`, 'muted') : null,
      un ? el('div', { class: 'dialog-actions' }, un) : null);
    return;
  }
  const changed = !!a && a.note_sha256 !== await noteHash(n.id);

  const pick = data.sites.length > 1
    ? el('select', { class: 'field', onchange: (e) => openPublishDialog(n, e.target.value) },
      data.sites.map((s) => el('option', { value: s.id, selected: s.id === site.id }, s.name)))
    : null;
  const slug = el('input', { class: 'field mono', value: a?.slug || articleSlug(note.title), maxlength: 100, required: true, autocomplete: 'off', spellcheck: 'false' });
  const desc = el('textarea', { class: 'field', rows: 3, maxlength: 300 });
  desc.value = a?.description || '';
  const date = el('input', { class: 'field', type: 'date', value: a?.published_on || localDate(), max: localDate(), required: true });
  const covers = coverOptions(note.content_md);
  const cover = covers.length
    ? el('select', { class: 'field' }, el('option', { value: '' }, 'No cover'),
      covers.map((c) => el('option', { value: c.id, selected: c.id === a?.cover }, c.label)))
    : null;
  const go = el('button', { class: 'btn primary', type: 'submit' }, a ? 'Publish update' : 'Publish');
  const un = a ? el('button', { class: 'text-btn danger', type: 'button', onclick: async () => { if (await unpublish(site, a, un)) close(); } }, 'Unpublish') : null;

  const status = !a ? `The note becomes an article on ${site.name}. Later edits stay here until you publish them.`
    : changed ? `Published on ${site.name}. This note has changes that aren't on the site yet.`
      : `Published on ${site.name} and up to date.`;
  draw('Publish to site', text(status), el('form', { onsubmit: async (e) => {
    e.preventDefault();
    const address = slug.value.trim();
    if (!validSlug(address)) { ctx.toast('The address may hold lowercase letters, digits and single dashes.', 5000); slug.focus(); return; }
    const r = await act(go, async () => {
      // The hash of what's on screen: the server refuses to publish when its
      // synced copy says something else.
      ctx.flush();
      const hash = await noteHash(n.id);
      await syncNow();
      return ctx.api('PUT', `/api/sites/${site.id}/articles/${encodeURIComponent(n.id)}`,
        { slug: address, description: desc.value, published_on: date.value, cover: cover?.value || '', content_sha256: hash, workspace_id: n.workspace_id || '' });
    });
    if (r) { close(); deployToast(a ? 'Update published.' : 'Published.', r); }
  } },
  pick ? labeled('Site', pick) : null,
  labeled('Address', slug, a ? 'Changing it breaks links to the old address.' : 'The last part of the article\'s link.'),
  labeled('Description', desc, 'For search results and link previews. Empty uses the start of the note.'),
  labeled('Date', date),
  cover ? labeled('Cover', cover) : null,
  text('Frontmatter, role-only blocks, comments and lines with only tags are left out.', 'muted'),
  el('div', { class: 'dialog-actions' }, go, un)));
}
