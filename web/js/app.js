// Shazydoc app shell: state, list, tags, switcher, menus, data dialog.
// User strings only ever reach the DOM through textContent / text nodes.
import * as db from './db.js';
import { createEditor } from './editor.js';
import { extractTags, expandTag, countWords } from './parser.js';
import { parseMeta, stale, STATUS_NAMES } from './lens.js';
import { makeNote, withChanges, tombstone, isLive, mergeLWW, historyEntry, parseBackup, noteFromMarkdownFile, relativeTime, plural } from './notes.js';
import { hydrateIcons, icon } from './icons.js';
import { WELCOME } from './welcome.js';
import { GUIDE_TAG, guideNotes } from './guide.js';
import { titleRange } from './templatetitle.js';
import { starterNotes } from './starterfill.js';
import { renderMermaidSvg, svgBlobUrl } from './mermaid.js';
import { initReview, enterReview, leaveReview, selectReview, renderReviewList, renderReviewPane } from './review.js';
import { initSync, scheduleSync, remoteHistory, syncStatus, onSyncStatus, rejectedReason, fetchImage } from './sync.js';
import { mergeHistory, historyLabel } from './syncplan.js';
import { linkTargets, linkedFrom, linkHint } from './links.js';
import { prepareImage, altFromName, imageMarkdown, imageIds, sha256Hex } from './images.js';

// Parts the first screen doesn't show. They load right after it (warmParts),
// so a phone gets to the notes sooner, and an open tab still exports and
// backs up when it goes offline later. The browser keeps a loaded part, so
// asking again is free.
const part = (load) => () => load().catch(() => { throw new Error('This part of the app didn\'t load. Check your connection, then reload the page.'); });
const loadExports = part(() => import('./exports.js'));
const loadTemplates = part(() => import('./templates.js'));
const loadStarter = part(() => import('./starter.js'));
const loadPack = part(() => import('./packui.js'));
const loadAccount = part(() => import('./account.js'));

let account = null; // account.js, once loaded: the drawer, plans, sharing and publishing
let templates = null; // templates.js, once loaded
let packUI = null; // packui.js, once loaded

function warmParts() {
  const load = () => Promise.allSettled([loadExports(), loadStarter(), loadPack(), loadTemplates().then((m) => { templates = m; })]);
  const idle = () => (window.requestIdleCallback ? requestIdleCallback(load, { timeout: 3000 }) : setTimeout(load, 500));
  if (document.readyState === 'complete') idle(); else window.addEventListener('load', idle, { once: true });
}

const $ = (sel) => document.querySelector(sel);
const IS_MAC = /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent);
const MOD = IS_MAC ? '⌘' : 'Ctrl ';
const LS = {
  get: (k) => { try { return localStorage.getItem(`shazydoc.${k}`); } catch { return null; } },
  set: (k, v) => { try { localStorage.setItem(`shazydoc.${k}`, v); } catch { /* ignore */ } },
};

const state = {
  notes: new Map(), // id -> note (live and tombstones)
  guides: new Map(guideNotes().map((n) => [n.id, n])), // built-in, read-only, never stored
  tags: new Map(), // id -> string[]
  view: 'all',
  tag: null,
  currentId: null,
  dirty: false,
  space: LS.get('space') || 'personal', // 'personal' or a workspace id
};

const app = $('#app');
let editor;
let saveTimer = null;
let stopIntro = null;
let introTyping = null; // set while the welcome note is being typed out
const channel = 'BroadcastChannel' in window ? new BroadcastChannel('shazydoc') : null;

function el(tag, attrs = {}, ...children) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (k === 'class') e.className = v;
    else if (k === 'dataset') Object.assign(e.dataset, v);
    else if (k.startsWith('on')) e.addEventListener(k.slice(2), v);
    else if (v !== false && v != null) e.setAttribute(k, v === true ? '' : v);
  }
  for (const c of children.flat()) if (c != null) e.append(c instanceof Node ? c : document.createTextNode(String(c)));
  return e;
}

// action, when given, is a button in the toast: { label, run }.
function toast(msg, ms = 2600, action = null) {
  const t = $('#toast');
  t.textContent = msg;
  if (action) t.append(el('button', { onclick: () => { t.hidden = true; action.run(); } }, action.label));
  t.hidden = false;
  clearTimeout(toast.timer);
  toast.timer = setTimeout(() => { t.hidden = true; }, ms);
}

// ---------- data helpers ----------
const live = () => [...state.notes.values()].filter(isLive);
const current = () => (state.currentId ? state.notes.get(state.currentId) ?? state.guides.get(state.currentId) : null);

// ---------- spaces (M4): personal notes, or one shared workspace ----------
// Roles only change what the UI offers; the server enforces them.
const wsList = () => syncStatus().workspaces;
const workspaceOf = (id) => wsList().find((w) => w.id === id);
const spaceId = () => (state.space === 'personal' ? null : state.space);
const inSpace = (n) => (n.workspace_id || null) === spaceId();
const spaceNotes = () => live().filter(inSpace);
const personalNotes = () => [...state.notes.values()].filter((n) => !n.workspace_id);
function roleIn(wsId) {
  if (!wsId) return 'owner';
  return workspaceOf(wsId)?.role || 'viewer';
}
const canWrite = (wsId = spaceId()) => roleIn(wsId) !== 'viewer' && !(wsId && workspaceOf(wsId)?.read_only);
const canDeleteForever = (n) => roleIn(n.workspace_id) === 'owner';
const editable = (n) => !n.builtin && !n.is_trashed && canWrite(n.workspace_id);
const readOnlyText = (wsId = spaceId()) => (workspaceOf(wsId)?.read_only
  ? 'This workspace\'s plan has ended, so its notes are read-only. You can still read and export them.'
  : 'You have view-only access to this workspace.');

function indexNote(n) {
  state.notes.set(n.id, n);
  state.tags.set(n.id, isLive(n) ? extractTags(n.content_md) : []);
}

function visibleNotes() {
  if (state.view === 'review') return [];
  let list = spaceNotes();
  if (state.view === 'trash') list = list.filter((n) => n.is_trashed);
  else {
    list = list.filter((n) => !n.is_trashed);
    if (state.view === 'pinned') list = list.filter((n) => n.is_pinned);
    if (state.tag) list = list.filter((n) => state.tags.get(n.id).some((t) => t === state.tag || t.startsWith(`${state.tag}/`)));
  }
  list.sort((a, b) => (state.view === 'all' && b.is_pinned - a.is_pinned) || b.updated_at.localeCompare(a.updated_at));
  // The built-in guide comes first, in reading order, under its own tag.
  if (state.view !== 'trash' && state.tag === GUIDE_TAG) list.unshift(...state.guides.values());
  return list;
}

async function persist(notes, history = []) {
  await db.putNotes(notes, history);
  channel?.postMessage({ type: 'changed' });
  scheduleSync();
}

// Notes that came from cloud sync, already written by sync.js.
function applySynced(notes) {
  for (const n of notes) {
    indexNote(n);
    if (n.id === state.currentId && !state.dirty && isLive(n)) refreshEditor(n);
  }
  pickCurrent();
  renderAll();
}

// Notes deleted from this browser by sync (the account lost a workspace).
function removeNotes(ids) {
  for (const id of ids) { state.notes.delete(id); state.tags.delete(id); }
  if (ids.includes(state.currentId)) { state.currentId = null; state.dirty = false; }
  if (spaceId() && !workspaceOf(spaceId())) state.space = 'personal';
  pickCurrent();
  renderAll();
}

function setSpace(id) {
  stopIntro?.();
  flushSave();
  state.space = id === 'personal' || workspaceOf(id) ? id : 'personal';
  LS.set('space', state.space);
  if (state.view === 'review') leaveReview();
  state.view = 'all';
  state.tag = null;
  state.currentId = null;
  pickCurrent();
  renderAll();
}

function renderSpaces() {
  const list = wsList();
  const picker = $('#space-picker');
  picker.hidden = !list.length;
  if (spaceId() && !workspaceOf(spaceId()) && list.length) state.space = 'personal';
  const sel = $('#space-select');
  sel.replaceChildren(el('option', { value: 'personal' }, 'Personal'),
    ...list.map((w) => el('option', { value: w.id }, w.name)));
  sel.value = state.space;
  const note = $('#space-note');
  const ws = workspaceOf(spaceId());
  note.hidden = !ws;
  if (ws) note.textContent = ws.read_only ? 'Read-only: plan ended' : ws.role === 'viewer' ? 'View only' : ws.role === 'owner' ? 'Owner' : 'Editor';
  $('[data-action="new-note"]').disabled = !canWrite();
  $('[data-action="new-from-template"]').disabled = !canWrite();
  renderReviewNav();
}

// The AI review queue sits in the sidebar for owners and editors of a
// workspace whose plan is active, and in the personal space once the account
// has a Propose only token (any plan); the count updates live (sync.js).
const reviewAllowed = () => {
  if (!spaceId()) return !!syncStatus().personalReview?.show;
  const ws = workspaceOf(spaceId());
  return !!ws && !ws.read_only && ws.role !== 'viewer';
};
const reviewOpen = () => (spaceId() ? workspaceOf(spaceId())?.review_open : syncStatus().personalReview?.open) || 0;

function renderReviewNav() {
  const show = reviewAllowed();
  const nav = $('#review-nav');
  nav.hidden = !show;
  const n = show ? reviewOpen() : 0;
  $('#review-count').textContent = n || '';
  nav.classList.toggle('has-items', n > 0);
  nav.setAttribute('aria-label', n ? `AI review, ${n} waiting` : 'AI review');
}

// ---------- rendering ----------
function renderSidebar() {
  renderSpaces();
  const notes = spaceNotes();
  const active = notes.filter((n) => !n.is_trashed);
  $('[data-count="all"]').textContent = active.length || '';
  $('[data-count="pinned"]').textContent = active.filter((n) => n.is_pinned).length || '';
  $('[data-count="trash"]').textContent = notes.filter((n) => n.is_trashed).length || '';
  for (const b of document.querySelectorAll('.nav-item')) b.classList.toggle('active', !state.tag && b.dataset.view === state.view);

  const counts = new Map();
  for (const n of active) {
    const all = new Set(state.tags.get(n.id).flatMap(expandTag));
    for (const t of all) counts.set(t, (counts.get(t) || 0) + 1);
  }
  counts.set(GUIDE_TAG, (counts.get(GUIDE_TAG) || 0) + state.guides.size);
  const tree = $('#tag-tree');
  tree.replaceChildren();
  const sorted = [...counts.keys()].sort((a, b) => a.localeCompare(b));
  if (!sorted.length) tree.append(el('div', { class: 'tags-empty' }, 'Type a #tag in a note'));
  const collapsed = collapsedTags();
  const hidden = (t) => t.split('/').slice(0, -1).some((_, i, parts) => collapsed.has(parts.slice(0, i + 1).join('/')));
  for (const t of sorted) {
    if (hidden(t)) continue;
    const depth = t.split('/').length - 1;
    const b = el('button', { class: `tag-item${state.tag === t ? ' active' : ''}`, dataset: { tag: t } },
      el('span', { class: 'tag-name' }, `#${t}`), el('span', { class: 'count' }, counts.get(t)));
    b.style.paddingLeft = `${24 + depth * 16}px`;
    const row = el('div', { class: 'tag-row' }, b);
    if (sorted.some((o) => o.startsWith(`${t}/`))) {
      const open = !collapsed.has(t);
      const tg = el('button', { class: 'tag-toggle', dataset: { toggleTag: t },
        'aria-expanded': String(open), 'aria-label': `${open ? 'Collapse' : 'Expand'} #${t}` }, icon('chevron'));
      tg.style.left = `${2 + depth * 16}px`;
      row.prepend(tg);
    }
    tree.append(row);
  }
}

// Collapsed parent tags, kept per browser.
function collapsedTags() {
  try { return new Set(JSON.parse(LS.get('collapsedTags') || '[]')); } catch { return new Set(); }
}

function toggleTagCollapse(t) {
  const c = collapsedTags();
  if (c.has(t)) c.delete(t); else c.add(t);
  LS.set('collapsedTags', JSON.stringify([...c]));
  renderSidebar();
}

function renderList() {
  const list = visibleNotes();
  const box = $('#note-list');
  box.replaceChildren();
  const title = $('#list-title');
  title.replaceChildren();
  if (state.view === 'review') { renderReviewList(box, title); return; }
  const label = state.tag ? `#${state.tag}` : state.view === 'trash' ? 'Trash' : state.view === 'pinned' ? 'Pinned' : '';
  if (label) title.append(el('span', {}, label));
  if (label && state.view === 'trash' && list.length) title.append(el('button', { class: 'text-btn danger', dataset: { action: 'empty-trash' } }, 'Empty'));
  if (!list.length) {
    box.append(el('div', { class: 'list-empty' }, state.view === 'trash' ? 'Trash is empty.' : 'No notes here yet.'));
    if (state.view === 'all' && !state.tag && canWrite()) {
      box.append(el('button', { class: 'text-btn starter-btn', onclick: createStarter }, 'Create starter docs'));
    }
    return;
  }
  const now = new Date();
  for (const n of list) {
    const tags = n.builtin ? [GUIDE_TAG] : state.tags.get(n.id);
    box.append(el('div', {
      class: `note${n.id === state.currentId ? ' active' : ''}`, role: 'option', tabindex: '0',
      'aria-selected': String(n.id === state.currentId), dataset: { id: n.id },
    },
    el('div', { class: 'note-title' }, n.is_pinned ? icon('pin') : null, el('span', {}, n.title || 'Untitled')),
    el('div', { class: 'note-snippet' }, n.snippet),
    el('div', { class: 'note-foot' }, el('span', { class: 'note-tag' }, tags[0] ? `#${tags[0]}` : ''), rejectedReason(n.id)
      ? el('span', { class: 'note-refused', title: rejectedReason(n.id) }, 'Not synced')
      : el('span', { class: 'note-time' }, relativeTime(n.updated_at, now)))));
  }
}

// A click on a note link opens the note it points to, in the same space.
function openLinkedNote(id) {
  const n = current();
  const t = state.notes.get(id);
  if (!t || !isLive(t) || !n || (t.workspace_id || null) !== (n.workspace_id || null)) {
    toast('That note was deleted or is in another space.');
    return;
  }
  if (t.is_trashed && state.view !== 'trash') toast('That note is in Trash.');
  openNote(id);
}

// "Linked from": the notes in this space that link to the open one.
function renderBacklinks() {
  const box = $('#backlinks');
  const n = current();
  const from = n && !n.builtin ? linkedFrom(n.id, live().filter(inSpace)) : [];
  box.hidden = !from.length;
  if (!from.length) { box.replaceChildren(); return; }
  box.replaceChildren(el('p', { class: 'backlinks-label' }, 'Linked from'),
    ...from.map((x) => el('button', { class: 'backlink', onclick: () => openNote(x.id) }, x.title || 'Untitled')));
}

function renderPane() {
  const reviewing = state.view === 'review';
  app.classList.toggle('reviewing', reviewing);
  $('#review-pane').hidden = !reviewing;
  if (reviewing) renderReviewPane($('#review-pane'));
  const n = current();
  $('#empty').hidden = !!n || reviewing;
  $('#editor').hidden = !n;
  $('#trash-banner').hidden = !(n && n.is_trashed);
  const ss = $('#save-state');
  if (n?.builtin) ss.textContent = 'Read-only guide';
  else if (ss.textContent === 'Read-only guide') ss.textContent = '';
  if (n?.is_trashed) {
    $('[data-action="restore-current"]').hidden = !canWrite(n.workspace_id);
    $('[data-action="delete-current"]').hidden = !canDeleteForever(n);
  }
  renderRefused();
  updateMeta();
  renderBacklinks();
}

// The open note was refused by the server: say so next to it.
function renderRefused() {
  const why = state.currentId && rejectedReason(state.currentId);
  $('#sync-refused').hidden = !why;
  $('#sync-refused').title = why || '';
}

function updateMeta() {
  const n = current();
  const text = n ? editor.view.state.doc.toString() : '';
  $('#word-count').textContent = n ? `${plural(countWords(text), 'word')} • ${plural(text.length, 'character')}` : '';
  // Phase 2 status chip, only for notes that use the frontmatter contract.
  const chip = $('#doc-status');
  const m = n ? parseMeta(text) : null;
  chip.hidden = !m?.has_frontmatter;
  if (chip.hidden) return;
  const s = stale(m, n.updated_at);
  let label = STATUS_NAMES[m.status];
  if (m.status === 'verified' && m.last_verified) label += ` · ${m.last_verified}`;
  if (s.stale) label += ' · re-check';
  chip.textContent = label + (m.ai_safe ? ' · AI-safe' : '');
  chip.dataset.status = s.stale ? 'stale' : m.status;
  chip.title = s.stale ? s.reason : (m.roles.length ? `Roles: ${m.roles.join(', ')}` : 'All roles');
  // A member's edit sends a verified note back to review (decided on the server).
  if (m.status === 'verified' && n.workspace_id && roleIn(n.workspace_id) === 'editor') {
    chip.title += '. Your edits send it back to Needs review until the owner verifies it again.';
  }
}

function renderAll() { renderSidebar(); renderList(); renderPane(); renderStorage(); }

let syncKnown = false; // the account check has answered (or given up)

async function renderStorage() {
  const persisted = await db.isPersisted();
  // The dot and label follow cloud sync: green when it works, orange when it
  // doesn't, grey when it's off. Until the account check answers, a browser
  // that synced last time says "Connecting…" rather than "Sync off".
  const sync = syncStatus();
  if (syncKnown) LS.set('syncOn', sync.on ? '1' : '');
  let label; let tone = '';
  if (!syncKnown && LS.get('syncOn')) label = 'Connecting…';
  else if (sync.state !== 'syncing' && sync.state !== 'offline' && sync.rejected.length > sync.overLimit) {
    label = `${plural(sync.rejected.length, 'note')} not synced`; tone = 'accent';
  } else if (!sync.on && sync.workspaces.length && sync.error && sync.state !== 'syncing') {
    // Personal sync is off, but workspace notes still sync.
    label = sync.state === 'offline' ? 'Sync offline' : 'Sync problem'; tone = 'accent';
  } else if (!sync.on) label = 'Local-first • Sync off';
  else if (!sync.available) label = 'Sync read-only';
  else if (sync.state === 'offline' || sync.state === 'error') { label = sync.state === 'offline' ? 'Sync offline' : 'Sync problem'; tone = 'accent'; }
  else if (sync.overLimit && sync.state !== 'syncing') { label = 'Sync limit reached'; tone = 'accent'; }
  else { label = sync.state === 'syncing' ? 'Syncing…' : 'Synced'; tone = 'ok'; }
  $('#storage-dot').classList.toggle('ok', tone === 'ok');
  $('#storage-dot').classList.toggle('accent', tone === 'accent');
  $('#storage-label').textContent = label;
  $('.storage-status').title = `${label}. ${tone === 'accent' && sync.error ? `${sync.error} ` : ''}${persisted ? 'Notes are stored persistently in this browser.' : 'This browser may clear its data automatically. Back up regularly.'}`;
  const hint = $('#backup-hint');
  const last = Number(LS.get('lastBackup') || 0);
  const first = Number(LS.get('firstUse') || Date.now());
  const days = Math.floor((Date.now() - (last || first)) / 86400000);
  const show = personalNotes().some((n) => isLive(n) && !n.is_trashed) && days >= 7;
  hint.hidden = !show;
  if (show) hint.replaceChildren(last ? `Last backup ${plural(days, 'day')} ago. ` : 'Never backed up. ', el('button', { dataset: { action: 'backup-zip' } }, 'Back up now'));
}

// ---------- open / edit / save ----------
// Reloads the editor with a note's saved text. While the welcome note is being
// typed out its full text is already saved, so a reload would double it.
// refreshEditor shows a newer copy of the open note (sync, another tab, a
// role change) where the user is: the cursor and scroll stay put.
function refreshEditor(n) {
  if (introTyping?.id === n.id) return;
  stopIntro?.();
  editor.update(n.content_md, { editable: editable(n) });
}

function loadEditor(n) {
  if (introTyping?.id === n.id) return;
  stopIntro?.();
  editor.load(n.content_md, { editable: editable(n) });
}

function openNote(id, { focus = false } = {}) {
  stopIntro?.(); // finishes the welcome text first so the save below keeps it
  flushSave();
  state.currentId = id;
  const n = current();
  // A note opened from the switcher or a link leaves the AI review view.
  if (n && state.view === 'review') {
    leaveReview();
    state.view = n.is_trashed ? 'trash' : 'all';
    renderSidebar();
  }
  if (n) {
    editor.load(n.content_md, { editable: editable(n) });
    app.classList.add('editing');
    if (focus) editor.focus(true);
  }
  renderList();
  renderPane();
}

function onEditorChange(text) {
  // While the welcome note is typed out, nothing the animation writes is
  // saved: the full welcome text is already stored, and the current note may
  // already be another one (switching space finishes the animation after the
  // new note is picked).
  if (introTyping) return;
  const n = current();
  if (!n || !editable(n)) return;
  state.dirty = true;
  $('#save-state').textContent = 'Saving…';
  updateMeta();
  clearTimeout(saveTimer);
  saveTimer = setTimeout(() => flushSave(text, n.id), 400);
}

const EDIT_SNAPSHOT_MS = 10 * 60 * 1000;
const HISTORY_KEEP = 20; // versions kept per note in this browser, as on the server
const editSnapshots = new Map(); // note id -> when its last edit version was kept

// forId, when given, is the note the text was typed into: a save never lands
// on another note.
function flushSave(text, forId) {
  clearTimeout(saveTimer);
  const n = current();
  if (!state.dirty || !n) return;
  if (forId && n.id !== forId) { state.dirty = false; return; }
  const content = text ?? editor.view.state.doc.toString();
  state.dirty = false;
  if (content === n.content_md) { $('#save-state').textContent = ''; return; }
  const next = withChanges(n, { content_md: content });
  indexNote(next);
  // Manual edits leave a version in history too, at most one per note every
  // EDIT_SNAPSHOT_MS, so a writing session doesn't fill it with keystrokes.
  const snap = [];
  const now = Date.now();
  if (n.content_md.trim() && now - (editSnapshots.get(n.id) || 0) > EDIT_SNAPSHOT_MS) {
    editSnapshots.set(n.id, now);
    snap.push(historyEntry(n, 'edit'));
  }
  persist([next], snap).then(() => {
    if (snap.length) db.pruneHistory(n.id, HISTORY_KEEP).catch(() => {});
    $('#save-state').textContent = 'Saved';
    maybePersistStorage();
  }).catch((e) => { $('#save-state').textContent = 'Save failed'; toast(`Save failed: ${e.message}`); });
  renderSidebar();
  renderList();
}

let askedPersist = false;
async function maybePersistStorage() {
  if (askedPersist) return;
  askedPersist = true;
  await db.requestPersistence().catch(() => {});
  renderStorage();
}

async function createNote(content = '', { focus = true } = {}) {
  if (!canWrite()) { toast(readOnlyText()); return null; }
  if (state.view === 'trash') state.view = 'all';
  let body = content;
  if (!body && state.tag) body = `\n\n#${state.tag}`;
  const n = { ...makeNote(body), workspace_id: spaceId() };
  indexNote(n);
  await persist([n]);
  if (!LS.get('firstUse')) LS.set('firstUse', String(Date.now()));
  renderSidebar();
  openNote(n.id, { focus: false });
  if (focus) { editor.focus(); editor.view.dispatch({ selection: { anchor: 0 } }); }
  return n;
}

// A new note from a built-in template, with its title selected to type over.
async function createFromTemplate(t) {
  const tag = state.tag && state.tag !== GUIDE_TAG ? `\n#${state.tag}\n` : '';
  const n = await createNote(t.body + tag, { focus: false });
  if (!n) return;
  const [anchor, head] = titleRange(n.content_md);
  editor.focus();
  editor.view.dispatch({ selection: { anchor, head }, scrollIntoView: true });
}

// Four linked example notes in the current space. Only ever made on request.
async function createStarter() {
  if (!canWrite()) { toast(readOnlyText()); return; }
  let texts;
  try { texts = (await loadStarter()).STARTER; } catch (e) { toast(e.message, 5000); return; }
  const owner = roleIn(spaceId()) === 'owner';
  const notes = starterNotes(texts, { owner }).map((n) => ({ ...n, workspace_id: spaceId() }));
  setView('all');
  for (const n of notes) indexNote(n);
  await persist(notes);
  renderSidebar();
  openNote(notes[0].id);
  toast(owner
    ? 'Created 4 example notes. To see what each role gets, open Export, then AI Context Pack.'
    : 'Created 4 example notes. They need review until the workspace owner verifies them.', 8000);
}

async function templateMenu(x, y, pack = '') {
  if (!canWrite()) { toast(readOnlyText()); return; }
  try { templates = await loadTemplates(); } catch (e) { toast(e.message, 5000); return; }
  const { TEMPLATES, PACKS } = templates;
  const items = TEMPLATES.filter((t) => t.pack === pack).map((t) => ({ label: t.name, run: () => createFromTemplate(t) }));
  if (!pack) {
    const packs = Object.entries(PACKS).map(([id, name]) => ({ label: `${name}…`, run: () => setTimeout(() => templateMenu(x, y, id)) }));
    items.push('-', ...packs, { label: 'Starter docs (4 example notes)', run: createStarter });
  }
  openMenu(x, y, items);
}

async function updateNote(id, changes, msg) {
  const n = state.notes.get(id);
  if (!n) return;
  if (!canWrite(n.workspace_id)) { toast(readOnlyText(n.workspace_id)); return; }
  if (id === state.currentId) flushSave();
  const next = withChanges(state.notes.get(id), changes);
  indexNote(next);
  await persist([next]);
  if (id === state.currentId) {
    // A note that left the current view (trashed or restored) hands the
    // pane to the next note in the list, or to the empty state.
    if ('is_trashed' in changes && !visibleNotes().some((x) => x.id === id)) { state.currentId = null; pickCurrent(); }
    else if ('is_trashed' in changes || 'content_md' in changes) openNote(id);
  }
  renderAll();
  if (msg) toast(msg);
}

async function deleteForever(id) {
  const n = state.notes.get(id);
  if (!n) return;
  if (!canDeleteForever(n)) { toast('Only the workspace owner can delete notes forever.'); return; }
  const where = n.workspace_id ? ` It's deleted for everyone in ${workspaceOf(n.workspace_id)?.name || 'the workspace'}.` : '';
  if (!confirm(`Delete "${n.title || 'Untitled'}" forever? This can't be undone.${where}`)) return;
  const t = tombstone(n);
  indexNote(t);
  await persist([t]);
  await db.deleteHistoryFor(id);
  if (state.currentId === id) state.currentId = null;
  pickCurrent();
  renderAll();
}

async function emptyTrash() {
  const trashed = spaceNotes().filter((n) => n.is_trashed && canDeleteForever(n));
  if (!trashed.length || !confirm(`Delete ${plural(trashed.length, 'note')} in Trash forever?`)) return;
  const ts = trashed.map((n) => tombstone(n));
  ts.forEach(indexNote);
  await persist(ts);
  for (const n of trashed) await db.deleteHistoryFor(n.id);
  pickCurrent();
  renderAll();
}

function pickCurrent() {
  const list = visibleNotes();
  if (!current() || !isLive(current()) || !list.some((n) => n.id === state.currentId)) {
    state.currentId = list[0]?.id ?? null;
    if (state.currentId) loadEditor(current());
  }
}

function setView(view, tag = null) {
  flushSave();
  if (view === 'review' && !reviewAllowed()) view = 'all';
  if (view === 'review') enterReview(spaceId() || 'personal');
  else if (state.view === 'review') leaveReview();
  state.view = view;
  state.tag = tag;
  app.classList.remove('sidebar-open');
  pickCurrent();
  renderAll();
}

// The AI review view (review.js): a click on an item shows it in the pane,
// which on phones slides in like an open note.
function openReviewItem(id) {
  selectReview(id);
  app.classList.add('editing');
}

// "Open note" in a review item: back to the notes, with that note open.
function openReviewedNote(id) {
  const t = state.notes.get(id);
  if (!t || !isLive(t) || !inSpace(t)) {
    toast('That note isn\'t in this browser yet, or it was deleted.');
    return;
  }
  openNote(id);
}

// ---------- images ----------
// Pictures live in IndexedDB; ones this browser doesn't have yet come from
// the note's space in the cloud (sync.js) and are kept after that.
const imageUrls = new Map(); // id -> object URL

async function imageBlob(id, wsId) {
  const rec = await db.getImage(id);
  if (rec) return rec.blob;
  const blob = await fetchImage(id, wsId);
  if (!blob) return null;
  await db.putImage({ id, type: blob.type, blob, size: blob.size, ws: wsId || null, created: new Date().toISOString() });
  return blob;
}

async function imageUrl(id) {
  if (imageUrls.has(id)) return imageUrls.get(id);
  const blob = await imageBlob(id, current()?.workspace_id || null);
  if (!blob) return null;
  const url = URL.createObjectURL(blob);
  imageUrls.set(id, url);
  return url;
}

async function addImages(files) {
  const n = current();
  if (!n || !editable(n)) { toast(readOnlyText(n?.workspace_id)); return []; }
  const lines = [];
  for (const f of files) {
    try {
      const img = await prepareImage(f);
      await db.putImage({ ...img, ws: n.workspace_id || null, created: new Date().toISOString() });
      lines.push(imageMarkdown(altFromName(f.name), img.id));
    } catch (e) {
      toast(files.length > 1 ? `${f.name}: ${e.message}` : e.message, 5000);
    }
  }
  return lines;
}

// id -> data: URL for the pictures a note uses, for exports. Missing ones
// are left out (the export shows their alt text).
async function imageDataUrls(n) {
  const out = {};
  for (const id of imageIds(n.content_md)) {
    const blob = await imageBlob(id, n.workspace_id || null).catch(() => null);
    if (blob) out[id] = await new Promise((resolve) => { const r = new FileReader(); r.onload = () => resolve(r.result); r.onerror = () => resolve(null); r.readAsDataURL(blob); });
  }
  return out;
}

// ---------- export ----------
async function exportNote(n, kind) {
  if (!n) return;
  if (n.id === state.currentId) flushSave();
  try {
    const { download, noteFilename, renderWithDiagrams, toStandaloneHtml } = await loadExports();
    if (kind === 'md') download(noteFilename(n, 'md'), n.content_md, 'text/markdown;charset=utf-8');
    if (kind === 'html') {
      // Exports always use the light diagram theme.
      const body = await renderWithDiagrams(n.content_md, (src) => renderMermaidSvg(src, 'light'), await imageDataUrls(n));
      download(noteFilename(n, 'html'), toStandaloneHtml(n.title, n.content_md, body), 'text/html;charset=utf-8');
    }
    if (kind === 'pdf') await printNote(n);
  } catch (e) { toast(`Export failed: ${e.message}`, 5000); }
}

async function printNote(n) {
  const { DOMPurify, renderDiagramParts } = await loadExports();
  const images = await imageDataUrls(n);
  const { html, token, sources, svgs } = await renderDiagramParts(n.content_md, (src) => renderMermaidSvg(src, 'light'), images);
  const frag = DOMPurify.sanitize(html, { RETURN_DOM_FRAGMENT: true });
  const urls = [];
  const slot = new RegExp(`^${token}(\\d+)$`);
  for (const p of frag.querySelectorAll('p')) {
    const m = slot.exec(p.textContent);
    if (!m) continue;
    const svg = svgs[Number(m[1])];
    if (typeof svg === 'string') {
      const url = svgBlobUrl(svg);
      urls.push(url);
      p.replaceWith(el('figure', { class: 'diagram' }, el('img', { alt: 'Diagram', src: url })));
    } else p.replaceWith(el('pre', {}, el('code', {}, sources[Number(m[1])])));
  }
  const root = $('#print-root');
  const article = el('article', { class: 'doc' });
  article.append(frag);
  root.replaceChildren(article);
  await Promise.all([...root.querySelectorAll('img')].map((img) => img.decode().catch(() => {})));
  const prevTitle = document.title;
  document.title = n.title || 'Note';
  const cleanup = () => {
    root.replaceChildren();
    urls.forEach((u) => URL.revokeObjectURL(u));
    document.title = prevTitle;
    window.removeEventListener('afterprint', cleanup);
  };
  window.addEventListener('afterprint', cleanup);
  setTimeout(() => window.print(), 50);
}

// ---------- backup / restore / import ----------
function markBackup() {
  LS.set('lastBackup', String(Date.now()));
  renderStorage();
  if (!$('#data-dialog').hidden) renderDataStatus();
}
const stamp = () => new Date().toISOString().slice(0, 10);

// Backups hold personal notes only: workspace notes belong to the workspace
// and stay in its cloud copy.
// The ZIP also holds the pictures personal notes use; JSON is text only.
// Throws when it fails, so turning on sync doesn't go ahead without the
// backup that was asked for (account.js).
async function backup(kind) {
  flushSave();
  const notes = personalNotes();
  const { download, backupJson, backupZip } = await loadExports();
  if (kind === 'json') download(`shazydoc-backup-${stamp()}.json`, backupJson(notes), 'application/json');
  else {
    const used = new Set(notes.filter(isLive).flatMap((n) => imageIds(n.content_md)));
    const images = [];
    for (const r of await db.allImages().catch(() => [])) {
      if (used.has(r.id)) images.push({ id: r.id, type: r.type, bytes: new Uint8Array(await r.blob.arrayBuffer()) });
    }
    download(`shazydoc-backup-${stamp()}.zip`, new Blob([backupZip(notes, images)], { type: 'application/zip' }));
  }
  markBackup();
  toast('Backup downloaded.');
}
const backupNow = (kind) => backup(kind).catch((e) => toast(`Backup failed: ${e.message}`, 6000));

async function mergeIncoming(incoming) {
  const toPut = [];
  const history = [];
  let added = 0; let updated = 0; let skipped = 0;
  for (const raw of incoming) {
    const inc = { ...raw, workspace_id: null }; // restores always go to personal notes
    const ex = state.notes.get(inc.id);
    if (ex && (!isLive(ex) || ex.workspace_id)) { skipped++; continue; } // deleted here, or a workspace note
    const { winner, loser } = mergeLWW(ex, inc);
    if (loser) history.push(historyEntry(loser, 'conflict'));
    if (!ex) added++;
    else if (winner === inc) updated++;
    // The version only goes up, so cloud sync sees the change.
    if (winner === inc) toPut.push(ex ? { ...inc, version: Math.max(inc.version, ex.version + 1) } : inc);
    else skipped++;
  }
  toPut.forEach(indexNote);
  if (toPut.length || history.length) await persist(toPut, history);
  return { added, updated, skipped, kept: history.length };
}

const MAX_FILE = 50 * 1024 * 1024;

async function restoreFile(file) {
  if (file.size > MAX_FILE) throw new Error('File is larger than 50 MB.');
  let incoming;
  if (/\.zip$/i.test(file.name) || file.type === 'application/zip') {
    const { readZip } = await loadExports();
    const r = readZip(new Uint8Array(await file.arrayBuffer()));
    incoming = r.backup ? parseBackup(r.backup) : r.markdown.map((f) => noteFromMarkdownFile(f.name, f.text));
    for (const img of r.images) {
      if (await sha256Hex(img.bytes) !== img.id) continue; // changed since the backup: its id would lie
      const blob = new Blob([img.bytes], { type: img.type });
      await db.putImage({ id: img.id, type: img.type, blob, size: blob.size, ws: null, created: new Date().toISOString() });
    }
  } else {
    incoming = parseBackup(JSON.parse(await file.text()));
  }
  const r = await mergeIncoming(incoming);
  if (!state.currentId) pickCurrent(); else if (state.notes.get(state.currentId)) openNote(state.currentId);
  renderAll();
  const extra = [
    r.skipped ? `${r.skipped} skipped because the copy here is newer` : '',
    r.kept ? `${plural(r.kept, 'older version')} moved to history` : '',
  ].filter(Boolean).join(', ');
  toast(`Restore done: ${r.added} added, ${r.updated} updated${extra ? `, ${extra}` : ''}.`, 5000);
}

async function importMarkdown(files) {
  if (!canWrite()) { toast(readOnlyText()); return; }
  const notes = [];
  for (const f of files) {
    if (f.size > MAX_FILE) { toast(`${f.name} is too large.`); continue; }
    try { notes.push({ ...noteFromMarkdownFile(f.name, await f.text()), workspace_id: spaceId() }); } catch (e) { toast(e.message); }
  }
  if (!notes.length) return;
  notes.forEach(indexNote);
  await persist(notes);
  setView('all');
  openNote(notes[0].id);
  toast(`${plural(notes.length, 'note')} imported.`);
}

// ---------- history (edits every 10 minutes, merge losers, restores, AI edits) ----------
async function showHistory(n, x, y) {
  const items = mergeHistory(await db.historyFor(n.id), await remoteHistory(n.id, n.workspace_id));
  if (!items.length) { toast('No version history for this note yet.'); return; }
  openMenu(x, y, items.slice(0, 15).map((h) => ({
    label: `${new Date(h.updated_at).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })} · v${h.version}${historyLabel(h.reason) && ` · ${historyLabel(h.reason)}`}`,
    run: async () => {
      if (!canWrite(n.workspace_id)) { toast(readOnlyText(n.workspace_id)); return; }
      if (!confirm('Restore this version? The current content will be saved to history.')) return;
      flushSave();
      const cur = state.notes.get(n.id);
      const next = withChanges(cur, { content_md: h.content_md });
      indexNote(next);
      await persist([next], [historyEntry(cur, 'restore')]);
      openNote(n.id);
      renderAll();
      toast('Version restored.');
    },
  })));
}

// Sync put a version of this note in its history: open the note with it.
function showConflict(id) {
  const n = state.notes.get(id);
  if (!n || !isLive(n)) return;
  if (!inSpace(n)) setSpace(n.workspace_id || 'personal');
  openNote(id);
  showHistory(n, window.innerWidth / 2 - 120, 120);
}

// ---------- menus ----------
let menuAt = [200, 120];
function openMenu(x, y, items) {
  menuAt = [x, y];
  const m = $('#menu');
  m.replaceChildren();
  for (const it of items) {
    if (it === '-') { m.append(el('hr')); continue; }
    m.append(el('button', { role: 'menuitem', class: it.danger ? 'danger' : '', onclick: () => { closeMenu(); it.run(); } }, it.label));
  }
  m.hidden = false;
  const r = m.getBoundingClientRect();
  m.style.left = `${Math.max(8, Math.min(x, window.innerWidth - r.width - 8))}px`;
  m.style.top = `${Math.max(8, Math.min(y, window.innerHeight - r.height - 8))}px`;
  m.querySelector('button')?.focus();
}
function closeMenu() { $('#menu').hidden = true; }

function noteMenuItems(n) {
  const exportsOnly = [
    { label: 'Export .md', run: () => exportNote(n, 'md') },
    { label: 'Export .html', run: () => exportNote(n, 'html') },
    { label: 'Export PDF', run: () => exportNote(n, 'pdf') },
  ];
  if (n.builtin) return exportsOnly;
  const write = canWrite(n.workspace_id);
  if (n.is_trashed) {
    return [
      write ? { label: 'Restore', run: () => updateNote(n.id, { is_trashed: false }, 'Note restored.') } : null,
      canDeleteForever(n) ? { label: 'Delete forever', danger: true, run: () => deleteForever(n.id) } : null,
    ].filter(Boolean);
  }
  const exports = exportsOnly;
  const targets = wsList().filter((w) => w.role !== 'viewer' && !w.read_only && w.id !== n.workspace_id);
  const copy = targets.length ? [{ label: 'Copy to workspace…', run: () => copyToMenu(n, targets) }] : [];
  const share = account?.canShareNote(n) ? [{ label: 'Share link…', run: () => account.openShareDialog(n) }] : [];
  const publish = account?.canPublishNote(n) ? [{ label: 'Publish to site…', run: () => account.openPublishDialog(n) }] : [];
  if (!write) return [...exports, ...copy];
  return [
    { label: n.is_pinned ? 'Unpin' : 'Pin', run: () => updateNote(n.id, { is_pinned: !n.is_pinned }) },
    '-',
    ...exports,
    ...share,
    ...publish,
    ...(copy.length ? ['-', ...copy] : []),
    '-',
    { label: 'Move to Trash', danger: true, run: () => updateNote(n.id, { is_trashed: true, is_pinned: false }, 'Moved to Trash.') },
  ];
}

// A copy, not a move: the original stays where it was.
function copyToMenu(n, targets) {
  openMenu(menuAt[0], menuAt[1], targets.map((w) => ({
    label: w.name,
    run: async () => {
      if (n.id === state.currentId) flushSave();
      const copy = { ...makeNote(state.notes.get(n.id).content_md), workspace_id: w.id };
      indexNote(copy);
      await persist([copy]);
      toast(`Copied to ${w.name}.`);
    },
  })));
}

// ---------- quick switcher ----------
const actions = () => [
  { label: 'New note', hint: `${MOD}${IS_MAC ? '⌥N' : 'Alt N'}`, icon: 'plus', run: () => createNote() },
  { label: 'New from template…', icon: 'template', run: () => setTimeout(() => templateMenu(window.innerWidth / 2 - 120, 120)) },
  ...(templates?.TEMPLATES ?? []).map((t) => ({ label: `Template: ${t.pack ? `${templates.PACKS[t.pack]}, ` : ''}${t.name}`, icon: 'template', run: () => createFromTemplate(t), searchOnly: true })),
  { label: 'Create starter docs (4 example notes)', icon: 'template', run: createStarter },
  { label: 'Toggle light/dark theme', icon: 'moon', run: toggleTheme },
  { label: 'Focus mode', hint: 'Esc to exit', icon: 'expand', run: () => toggleFocus(true) },
  { label: 'Export this note (.md)', icon: 'download', run: () => exportNote(current(), 'md') },
  { label: 'Export this note (PDF)', icon: 'download', run: () => exportNote(current(), 'pdf') },
  { label: 'Back up everything (ZIP)', icon: 'download', run: () => backupNow('zip') },
  { label: 'Restore from backup', icon: 'bolt', run: () => $('#file-restore').click() },
  { label: 'Import .md files', icon: 'note', run: () => $('#file-import').click() },
  { label: 'Open Trash', icon: 'trash', run: () => setView('trash') },
  ...(account?.canShareNote(current()) && !current().builtin ? [{ label: 'Share this note (link)', icon: 'link', run: () => account.openShareDialog(current()) }] : []),
  ...(account?.canPublishNote(current()) ? [{ label: 'Publish this note to your site', icon: 'link', run: () => account.openPublishDialog(current()) }] : []),
  ...(!$('#account-btn').hidden ? [{ label: 'See plans', icon: 'user', run: () => account.openPricing() }] : []),
];

let swItems = [];
let swIndex = 0;

function openSwitcher() {
  closeMenu();
  $('#switcher').hidden = false;
  const input = $('#switcher-input');
  input.value = '';
  renderSwitcher();
  input.focus();
  // Opened before the templates arrived: search them once they're here.
  if (!templates) loadTemplates().then((m) => { templates = m; if (!$('#switcher').hidden && input.value) renderSwitcher(); }).catch(() => {});
}
function closeSwitcher() { $('#switcher').hidden = true; }

function renderSwitcher() {
  const q = $('#switcher-input').value.trim().toLowerCase();
  const box = $('#switcher-results');
  box.replaceChildren();
  swItems = [];
  const groups = [];
  const notes = spaceNotes().filter((n) => !n.is_trashed);
  const guides = [...state.guides.values()];
  if (q.startsWith('#')) {
    const tq = q.slice(1);
    const tags = [...new Set([...notes.flatMap((n) => state.tags.get(n.id).flatMap(expandTag)), GUIDE_TAG])].filter((t) => t.includes(tq)).sort().slice(0, 10);
    groups.push(['Tags', tags.map((t) => ({ label: `#${t}`, icon: 'hash', run: () => setView('all', t) }))]);
  } else {
    const scored = [];
    for (const n of q ? [...notes, ...guides] : notes) {
      const title = n.title.toLowerCase();
      let s = 0;
      if (!q) s = 1;
      else if (title.startsWith(q)) s = 3;
      else if (title.includes(q)) s = 2;
      else if (n.content_md.toLowerCase().includes(q)) s = 1;
      if (s) scored.push([s, n]);
    }
    scored.sort((a, b) => b[0] - a[0] || b[1].updated_at.localeCompare(a[1].updated_at));
    groups.push([q ? 'Notes' : 'Recent', scored.slice(0, 8).map(([, n]) => ({
      label: n.title || 'Untitled', hint: relativeTime(n.updated_at), icon: 'note', run: () => { setView('all', n.builtin ? GUIDE_TAG : null); openNote(n.id, { focus: !n.builtin }); },
    }))]);
    const tags = [...new Set([...notes.flatMap((n) => state.tags.get(n.id).flatMap(expandTag)), GUIDE_TAG])].filter((t) => q && t.includes(q)).sort().slice(0, 5);
    if (tags.length) groups.push(['Tags', tags.map((t) => ({ label: `#${t}`, icon: 'hash', run: () => setView('all', t) }))]);
    groups.push(['Actions', actions().filter((a) => (q ? a.label.toLowerCase().includes(q) : !a.searchOnly))]);
  }
  for (const [name, items] of groups) {
    if (!items.length) continue;
    box.append(el('div', { class: 'sw-group' }, name));
    for (const it of items) {
      const idx = swItems.length;
      swItems.push(it);
      box.append(el('button', { class: 'sw-item', role: 'option', dataset: { idx: String(idx) }, onclick: () => runSwitcher(idx), onmousemove: () => selectSwitcher(idx) },
        icon(it.icon), el('span', { class: 'sw-label' }, it.label), it.hint ? el('span', { class: 'sw-hint' }, it.hint) : null));
    }
  }
  if (!swItems.length) box.append(el('div', { class: 'sw-empty' }, 'No results. Press Enter to create a note with this title.'));
  selectSwitcher(0);
}

function selectSwitcher(i) {
  swIndex = Math.max(0, Math.min(i, swItems.length - 1));
  for (const b of document.querySelectorAll('.sw-item')) {
    const on = Number(b.dataset.idx) === swIndex;
    b.classList.toggle('selected', on);
    b.setAttribute('aria-selected', String(on));
    if (on) b.scrollIntoView({ block: 'nearest' });
  }
}

function runSwitcher(i) {
  const it = swItems[i];
  const q = $('#switcher-input').value.trim();
  closeSwitcher();
  if (it) it.run();
  else if (q) createNote(`# ${q}\n\n`);
}

// ---------- theme, focus, layout ----------
function toggleTheme() {
  const dark = document.documentElement.dataset.theme !== 'dark';
  document.documentElement.dataset.theme = dark ? 'dark' : 'light';
  LS.set('theme', dark ? 'dark' : 'light');
  document.querySelector('meta[name="theme-color"]').setAttribute('content', dark ? '#121211' : '#FAF9F6');
  document.querySelector('meta[name="color-scheme"]')?.setAttribute('content', dark ? 'dark' : 'light');
  const btn = $('[data-action="toggle-theme"]');
  btn.replaceChildren(icon(dark ? 'sun' : 'moon'));
  editor.refreshDiagrams();
}

function toggleFocus(on = !app.classList.contains('focus')) {
  app.classList.toggle('focus', on);
  if (on) toast('Focus mode. Press Esc to exit.', 1800);
}

function toggleSidebar() {
  if (window.matchMedia('(max-width: 760px)').matches) app.classList.toggle('sidebar-open');
  else {
    app.classList.toggle('sidebar-hidden');
    LS.set('sidebarHidden', app.classList.contains('sidebar-hidden') ? '1' : '');
  }
}

// ---------- first visit: app-as-landing ----------
// Until here the intro was shown by CSS alone (theme-init.js).
const introTakenOver = () => document.documentElement.classList.remove('first-visit');

function startIntro() {
  LS.set('introSeen', '1');
  $('#intro-strip').hidden = false;
  // The note is stored with the whole welcome text up front, so the list
  // shows its real title and snippet while the editor only animates it.
  createNote(WELCOME, { focus: false }).then((n) => {
    if (!n) return;
    const typing = { id: n.id };
    introTyping = typing;
    editor.load('', { editable: editable(n) });
    const stop = editor.typeIn(WELCOME, { onDone: () => { stopIntro = null; if (introTyping === typing) introTyping = null; } });
    stopIntro = stop;
    const interrupt = (e) => {
      if (e.target.closest?.('.intro-strip')) return;
      stopIntro?.();
      window.removeEventListener('keydown', interrupt, true);
      $('#canvas').removeEventListener('pointerdown', interrupt, true);
    };
    window.addEventListener('keydown', interrupt, true);
    $('#canvas').addEventListener('pointerdown', interrupt, true);
  }).finally(introTakenOver);
}

// ---------- events ----------
const actionHandlers = {
  'toggle-sidebar': toggleSidebar,
  'toggle-theme': toggleTheme,
  'toggle-focus': () => toggleFocus(),
  'new-note': () => createNote(),
  'new-from-template': (e, btn) => { const r = btn.getBoundingClientRect(); templateMenu(r.left, r.bottom + 4); },
  'open-switcher': openSwitcher,
  'open-data': openData,
  'sync-refused': () => toast(`This note isn't synced: ${rejectedReason(state.currentId)}`, 8000),
  'close-dialog': () => { $('#data-dialog').hidden = true; },
  'open-account': () => { app.classList.remove('sidebar-open'); account?.toggleAccount(); },
  'close-account': () => account?.closeAccount(),
  'backup-zip': () => backupNow('zip'),
  'backup-json': () => backupNow('json'),
  restore: () => $('#file-restore').click(),
  'import-md': () => $('#file-import').click(),
  'empty-trash': emptyTrash,
  'restore-current': () => updateNote(state.currentId, { is_trashed: false }, 'Note restored.'),
  'delete-current': () => deleteForever(state.currentId),
  'dismiss-intro': () => { $('#intro-strip').hidden = true; },
  back: () => { flushSave(); app.classList.remove('editing'); },
  'hide-keyboard': () => editor.view.contentDOM.blur(),
  'open-export': (e, btn) => {
    const r = btn.getBoundingClientRect();
    const n = current();
    const pack = { label: 'AI Context Pack…', run: openPack };
    if (!n) return openMenu(r.left, r.bottom + 4, [pack]);
    openMenu(r.left, r.bottom + 4, [
      { label: 'Markdown (.md)', run: () => exportNote(n, 'md') },
      { label: 'HTML (.html)', run: () => exportNote(n, 'html') },
      { label: 'PDF (print)', run: () => exportNote(n, 'pdf') },
      '-',
      pack,
    ]);
  },
  'note-menu': (e, btn) => {
    const n = current();
    if (!n) return;
    const r = btn.getBoundingClientRect();
    const history = n.builtin ? [] : ['-', { label: 'Version history', run: () => showHistory(n, r.right - 220, r.bottom + 4) }];
    openMenu(r.right - 200, r.bottom + 4, [...noteMenuItems(n), ...history]);
  },
};

// AI Context Pack (Phase 2) from the live notes of the current space. A
// viewer's copy is already filtered by the server for their lens.
async function openPack() {
  flushSave();
  try { packUI = await loadPack(); } catch (e) { toast(e.message, 5000); return; }
  const w = workspaceOf(spaceId());
  packUI.openPackDialog({
    el, toast,
    notes: spaceNotes().filter((n) => !n.is_trashed),
    spaceName: w ? w.name : 'Personal notes',
    lens: w?.lens || '',
    inWorkspace: !!w,
  });
}

async function openData() {
  await renderDataStatus();
  $('#data-dialog').hidden = false;
}

async function renderDataStatus() {
  const notes = personalNotes().filter(isLive);
  const persisted = await db.isPersisted();
  const est = navigator.storage?.estimate ? await navigator.storage.estimate() : null;
  const last = Number(LS.get('lastBackup') || 0);
  $('#data-status').textContent = `${plural(notes.filter((n) => !n.is_trashed).length, 'note')}, ${notes.filter((n) => n.is_trashed).length} in Trash. `
    + `${persisted ? 'Persistent storage is on.' : 'Storage is not persistent yet (the browser may clear it when space runs low).'} `
    + `${est ? `Using ${(est.usage / 1048576).toFixed(1)} MB. ` : ''}`
    + `${last ? `Last backup ${new Date(last).toLocaleDateString()}.` : 'Never backed up.'}`;
}

function bindEvents() {
  document.addEventListener('click', (e) => {
    const btn = e.target.closest('[data-action]');
    if (btn && actionHandlers[btn.dataset.action]) { actionHandlers[btn.dataset.action](e, btn); return; }
    const view = e.target.closest('[data-view]');
    if (view) return setView(view.dataset.view);
    const toggle = e.target.closest('[data-toggle-tag]');
    if (toggle) return toggleTagCollapse(toggle.dataset.toggleTag);
    const tag = e.target.closest('[data-tag]');
    if (tag) return setView('all', state.tag === tag.dataset.tag ? null : tag.dataset.tag);
    const item = e.target.closest('[data-review]');
    if (item) return openReviewItem(item.dataset.review);
    const note = e.target.closest('.note');
    if (note) return openNote(note.dataset.id);
    if (!e.target.closest('#menu')) closeMenu();
    if (e.target.id === 'switcher') closeSwitcher();
    if (e.target.id === 'data-dialog') $('#data-dialog').hidden = true;
    // composedPath, not closest: a click can re-render (detach) its own target.
    if (account?.isAccountOpen() && !e.composedPath().includes($('#account-drawer'))) account.closeAccount();
    if (app.classList.contains('sidebar-open') && !e.target.closest('.sidebar')) app.classList.remove('sidebar-open');
  });

  $('#note-list').addEventListener('keydown', (e) => {
    const note = e.target.closest('.note');
    if (!note) return;
    if (e.key === 'Enter') {
      if (note.dataset.review) openReviewItem(note.dataset.review);
      else openNote(note.dataset.id, { focus: true });
    }
    if (e.key === 'ArrowDown') note.nextElementSibling?.focus();
    if (e.key === 'ArrowUp') note.previousElementSibling?.focus();
  });

  // Custom context menu; Shift + right click keeps the browser's own menu.
  $('#note-list').addEventListener('contextmenu', (e) => {
    const note = e.target.closest('.note');
    if (!note || note.dataset.review || e.shiftKey) return;
    e.preventDefault();
    openMenu(e.clientX, e.clientY, noteMenuItems(state.notes.get(note.dataset.id)));
  });

  document.querySelector('#accessory').addEventListener('mousedown', (e) => e.preventDefault());
  document.querySelector('#accessory').addEventListener('click', (e) => {
    const b = e.target.closest('[data-format]');
    if (b) editor.format(b.dataset.format);
  });

  $('#switcher-input').addEventListener('input', renderSwitcher);
  $('#switcher-input').addEventListener('keydown', (e) => {
    if (e.key === 'ArrowDown') { e.preventDefault(); selectSwitcher(swIndex + 1); }
    if (e.key === 'ArrowUp') { e.preventDefault(); selectSwitcher(swIndex - 1); }
    if (e.key === 'Enter') { e.preventDefault(); runSwitcher(swIndex); }
  });

  $('#file-restore').addEventListener('change', async (e) => {
    const f = e.target.files[0];
    e.target.value = '';
    if (!f) return;
    $('#data-dialog').hidden = true;
    try { await restoreFile(f); } catch (err) { toast(`Restore failed: ${err.message}`, 5000); }
  });
  $('#file-import').addEventListener('change', async (e) => {
    const files = [...e.target.files];
    e.target.value = '';
    $('#data-dialog').hidden = true;
    await importMarkdown(files);
  });

  window.addEventListener('keydown', (e) => {
    const mod = e.metaKey || e.ctrlKey;
    const k = e.key.toLowerCase();
    if (mod && k === 'k') { e.preventDefault(); $('#switcher').hidden ? openSwitcher() : closeSwitcher(); return; }
    if (mod && k === 'n' && (e.altKey || IS_MAC)) { e.preventDefault(); createNote(); return; }
    if (mod && k === 's') { e.preventDefault(); flushSave(); toast('Saved in this browser.'); return; }
    if (mod && e.key === '\\') { e.preventDefault(); toggleSidebar(); return; }
    if (mod && e.shiftKey && e.key === 'Enter') { e.preventDefault(); toggleFocus(); return; }
    if (e.key === 'Escape') {
      if (!$('#menu').hidden) return closeMenu();
      if (!$('#switcher').hidden) return closeSwitcher();
      if (!$('#data-dialog').hidden) { $('#data-dialog').hidden = true; return; }
      if (account?.isPricingOpen() || packUI?.isPackOpen()) return;
      if (account?.isAccountOpen()) return account.closeAccount();
      if (app.classList.contains('focus')) return toggleFocus(false);
    }
  });

  window.addEventListener('beforeunload', () => flushSave());
  document.addEventListener('visibilitychange', () => { if (document.hidden) flushSave(); });

  // Keep the mobile accessory bar above the on-screen keyboard.
  if (window.visualViewport) {
    const vv = window.visualViewport;
    const place = () => {
      const offset = window.innerHeight - vv.height - vv.offsetTop;
      document.documentElement.style.setProperty('--kb-offset', `${-Math.max(0, offset)}px`);
    };
    vv.addEventListener('resize', place);
    vv.addEventListener('scroll', place);
  }

  // Another tab changed the data: reload, keep unsaved local edits.
  channel?.addEventListener('message', async (e) => {
    if (e.data?.type === 'removed') { removeNotes(e.data.ids); return; }
    const notes = await db.allNotes();
    for (const n of notes) {
      const mine = state.notes.get(n.id);
      if (mine && n.version <= mine.version) continue;
      indexNote(n);
      if (n.id === state.currentId && !state.dirty) refreshEditor(n);
    }
    pickCurrent();
    renderAll();
  });

  $('#space-select').addEventListener('change', (e) => setSpace(e.target.value));
}

// ---------- sidebar width ----------
// Desktop only: drag the sidebar's right edge (or use the arrow keys on it);
// the width is kept per browser. Double-click puts it back to the default.
// Draggable column edges: the sidebar and the note list.
const COLUMNS = {
  sidebar: { prop: '--w-sidebar', key: 'sidebarWidth', min: 180, max: 420, col: '.sidebar', handle: '#sidebar-resize' },
  list: { prop: '--w-list', key: 'listWidth', min: 220, max: 560, col: '.list', handle: '#list-resize' },
};

function setColumnWidth(c, px, save) {
  if (px == null) { app.style.removeProperty(c.prop); if (save) LS.set(c.key, ''); return; }
  const w = Math.round(Math.min(c.max, Math.max(c.min, px)));
  app.style.setProperty(c.prop, `${w}px`);
  if (save) LS.set(c.key, String(w));
}

function initColumnResize(c) {
  const saved = Number(LS.get(c.key));
  if (saved) setColumnWidth(c, saved, false);
  const handle = $(c.handle);
  const col = $(c.col);
  handle.addEventListener('pointerdown', (e) => {
    if (e.button !== 0) return;
    e.preventDefault();
    handle.setPointerCapture(e.pointerId);
    app.classList.add('resizing');
    handle.classList.add('dragging');
    const left = col.getBoundingClientRect().left;
    const move = (ev) => setColumnWidth(c, ev.clientX - left, false);
    const up = () => {
      handle.removeEventListener('pointermove', move);
      app.classList.remove('resizing');
      handle.classList.remove('dragging');
      setColumnWidth(c, col.getBoundingClientRect().width, true);
    };
    handle.addEventListener('pointermove', move);
    handle.addEventListener('pointerup', up, { once: true });
    handle.addEventListener('pointercancel', up, { once: true });
  });
  handle.addEventListener('dblclick', () => setColumnWidth(c, null, true));
  handle.addEventListener('keydown', (e) => {
    const step = { ArrowLeft: -16, ArrowRight: 16 }[e.key];
    if (!step) return;
    e.preventDefault();
    setColumnWidth(c, col.getBoundingClientRect().width + step, true);
  });
}

// ---------- boot ----------
async function boot() {
  hydrateIcons();
  for (const k of document.querySelectorAll('.kbd-mod')) k.textContent = IS_MAC ? '⌘K' : 'Ctrl K';
  for (const k of document.querySelectorAll('.kbd-mod-n')) k.textContent = IS_MAC ? '⌥⌘N' : 'Ctrl Alt N';
  if (document.documentElement.dataset.theme === 'dark') $('[data-action="toggle-theme"]').replaceChildren(icon('sun'));
  if (LS.get('sidebarHidden')) app.classList.add('sidebar-hidden');
  initColumnResize(COLUMNS.sidebar);
  initColumnResize(COLUMNS.list);

  editor = createEditor({
    parent: $('#editor'), bubble: $('#bubble'), picker: $('#link-picker'), onChange: onEditorChange,
    links: {
      // Links stay inside a space: personal notes link to personal notes,
      // a workspace's notes to that workspace's notes.
      resolve: (id) => { const t = state.notes.get(id); const n = current(); return t && isLive(t) && n && (t.workspace_id || null) === (n.workspace_id || null) ? t : null; },
      targets: (q) => { const n = current(); return n ? linkTargets(q, live().filter((x) => (x.workspace_id || null) === (n.workspace_id || null)), n.id) : []; },
      hint: (id) => linkHint(state.notes.get(id)?.content_md || ''),
      open: openLinkedNote,
    },
    images: { url: imageUrl, add: addImages },
  });
  bindEvents();

  try {
    for (const n of await db.allNotes()) indexNote(n);
  } catch (e) {
    toast(`Local storage is unavailable: ${e.message}`, 8000);
  }
  // A workspace with nothing cached here (e.g. signed out since): start in
  // personal notes.
  if (spaceId() && !live().some(inSpace)) state.space = 'personal';
  pickCurrent();
  renderAll();

  const hasNotes = live().length > 0;
  if (!hasNotes && !LS.get('introSeen')) startIntro();
  else {
    introTakenOver();
    if (current() && !window.matchMedia('(max-width: 760px)').matches) app.classList.add('editing');
  }
  if (window.matchMedia('(max-width: 760px)').matches) app.classList.remove('editing');
  initSync({
    allNotes: () => [...state.notes.values()],
    getNote: (id) => state.notes.get(id),
    isEditing: (id) => id === state.currentId && state.dirty,
    beforeSync: () => flushSave(),
    apply: applySynced,
    removed: (ids) => { removeNotes(ids); channel?.postMessage({ type: 'removed', ids }); },
    changed: () => channel?.postMessage({ type: 'changed' }),
    signedOut: () => { toast('You were signed out, so sync stopped. Your notes stay in this browser.', 5000); account?.refreshAccount(); },
    conflict: (c) => toast(c.text, 12000, c.id && { label: 'See versions', run: () => showConflict(c.id) }),
  });
  // Workspaces or roles changed: refresh the space picker and whether the
  // open note can be edited.
  let wsKey = '';
  let refusedKey = '';
  setTimeout(() => { if (!syncKnown) { syncKnown = true; renderStorage(); } }, 15000); // offline or no accounts
  onSyncStatus((s) => {
    if (s.checked) syncKnown = true;
    renderStorage();
    renderReviewNav();
    if (s.rejected.join() !== refusedKey) {
      refusedKey = s.rejected.join();
      renderList();
      renderRefused();
    }
    const key = JSON.stringify([s.personalReview?.show, s.workspaces.map((w) => [w.id, w.name, w.role, !!w.read_only])]);
    if (key === wsKey) return;
    wsKey = key;
    if (spaceId() && !workspaceOf(spaceId())) { setSpace('personal'); return; }
    if (state.view === 'review' && !reviewAllowed()) { setView('all'); return; }
    const n = current();
    if (n && !state.dirty) refreshEditor(n);
    renderAll();
  });
  initReview({ el, toast, rerender: () => { renderList(); renderPane(); }, openNote: openReviewedNote });
  const openReview = (id) => { account.closeAccount(); setSpace(id); setView('review'); };
  window.addEventListener('hashchange', () => { if (location.hash === '#pricing') account?.openPricing(); });
  warmParts();
  // The account button stays hidden and sync waits until this has answered.
  try {
    account = await loadAccount();
  } catch {
    toast('Accounts and sync didn\'t load. Reload the page to try again.', 8000);
    return;
  }
  await account.initAccount({ el, toast, backupNow: () => backup('zip'), localCount: () => personalNotes().filter(isLive).length, openSpace: setSpace, openReview,
    getNote: (id) => state.notes.get(id), flush: () => flushSave(), openGuide: (id) => { setView('all', GUIDE_TAG); openNote(id); } });
  if (location.hash === '#pricing') account.openPricing();
}

boot();
