// Cloud sync engine. Pushes local changes, then pulls the server's changes
// after the last cursor. Decisions live in syncplan.js; the server resolves
// conflicts and enforces roles.
//
// Two kinds of scope: personal notes (M3) sync only when this browser is
// linked to the signed-in account; workspace notes (M4) sync whenever the
// account is signed in, and the server decides what each member may see
// and change. Cached workspace notes are deleted when the account loses
// access, signs out or another account signs in.
import * as db from './db.js';
import { pendingChanges, batches, planPushResult, planPulled, workspacesToDrop, conflictNotice, unsyncedInWorkspaces, rejectedText } from './syncplan.js';
import { imageIds } from './images.js';

const INTERVAL = 60_000;
const EDIT_DELAY = 2_000;

let app = null; // callbacks from app.js
let session = null; // { email, csrf }
let timer = null;
let running = null; // the sync in progress, as a promise
let again = false;
const rejected = new Map(); // id -> version the server refused
const reasons = new Map(); // id -> why it was refused
const overLimit = new Set(); // ids refused only because of the plan's quota
let kept = []; // this run's push results where another version went to history
const listeners = new Set();

const st = {
  available: false, // the account's plan includes sync
  readOnly: false, // plan ended but the account has synced notes: pull only
  linkedTo: null, // account this browser's notes are linked to
  state: 'off', // off | idle | syncing | offline | error
  error: null,
  lastSync: 0,
  usage: null,
  limits: null,
  personalReview: { open: 0, show: false }, // the account's own AI review queue (Propose only tokens)
  workspaces: [], // { id, name, role, plan, read_only, members, member_limit, can_invite, share_role, can_share }
  invites: [], // pending invites for this account
  canCreate: false,
  checked: false, // setSession has run, so `on` is the real answer, not a startup default
};

export const syncStatus = () => ({ ...st, on: isOn(), signedIn: !!session, overLimit: overLimit.size, rejected: refused() });
// Why the server refused this note, or null.
export const rejectedReason = (id) => reasons.get(id) ?? null;
// Refused notes that are still here.
const refused = () => [...reasons.keys()].filter((id) => { const n = app?.getNote(id); return n && !n.deleted_at; });
function forgetRejected(ids = [...rejected.keys()]) {
  for (const id of ids) { rejected.delete(id); reasons.delete(id); overLimit.delete(id); }
}
export const onSyncStatus = (fn) => listeners.add(fn);
const emit = () => { updateEvents(); listeners.forEach((fn) => fn(syncStatus())); };
const isOn = () => !!session && (st.available || st.readOnly) && st.linkedTo === session.email;

class HttpError extends Error {
  constructor(status, msg) { super(msg); this.status = status; }
}

async function api(method, path, body) {
  const headers = {};
  if (body) headers['Content-Type'] = 'application/json';
  if (session?.csrf) headers['X-CSRF-Token'] = session.csrf;
  const res = await fetch(path, { method, headers, body: body ? JSON.stringify(body) : undefined, credentials: 'same-origin' });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new HttpError(res.status, data.error || `Request failed (${res.status}).`);
  return data;
}

// Signed-in API call with the session's CSRF token (used by review.js).
export const request = (method, path, body) => api(method, path, body);

// app: { allNotes(), getNote(id), isEditing(id), beforeSync(), apply(notes), removed(ids), changed(), signedOut(), conflict(notice) }
export function initSync(callbacks) {
  app = callbacks;
  // Workspaces known from the last sync, so the app works offline.
  db.syncState().then(({ meta }) => {
    if (!st.workspaces.length && Array.isArray(meta.workspaces)) { st.workspaces = meta.workspaces; emit(); }
  }).catch(() => {});
  setInterval(() => { if (!document.hidden) scheduleSync(0); }, INTERVAL);
  document.addEventListener('visibilitychange', () => { if (!document.hidden) scheduleSync(0); });
  window.addEventListener('online', () => scheduleSync(0));
}

// Called by the account drawer whenever the session changes. s is null when
// signed out or waiting for a device slot.
export async function setSession(s) {
  session = s;
  if (!s) {
    forgetRejected();
    st.error = null;
    st.available = false;
    st.readOnly = false;
    st.state = 'off';
    st.checked = true;
    emit();
    return;
  }
  const { meta } = await db.syncState();
  if (meta.wsAccount !== s.email) {
    // Another account's workspace notes never stay on screen.
    await forgetWorkspaces();
    await db.putMeta([{ key: 'wsAccount', value: s.email }]);
  }
  await refreshSyncStatus();
  st.linkedTo = meta.account ?? null;
  st.state = isOn() ? 'idle' : 'off';
  st.checked = true;
  emit();
  scheduleSync(0);
}

// Delete every cached workspace note from this browser (sign-out, or a
// different account signed in).
export async function forgetWorkspaces() {
  const ids = await db.dropWorkspaces(null);
  await db.putMeta([{ key: 'workspaces', value: [] }, { key: 'wsAccount', value: null }]);
  st.workspaces = [];
  st.invites = [];
  st.canCreate = false;
  st.personalReview = { open: 0, show: false };
  if (ids.length) app?.removed(ids);
  emit();
}

const scopeOf = (wsId) => (wsId ? `?workspace=${encodeURIComponent(wsId)}` : '');

export async function refreshSyncStatus() {
  if (!session) return;
  try {
    const s = await api('GET', '/api/sync/status');
    st.available = !!s.enabled;
    st.readOnly = !s.enabled && !!s.read_only;
    st.usage = s.usage ?? null;
    st.limits = s.limits ?? null;
  } catch {
    // Keep what we knew; the drawer still works.
  }
  emit();
}

// Link this browser's notes to the signed-in account and upload them. The
// caller downloads a backup first.
export async function turnOnSync() {
  if (!session || !st.available) throw new Error('Cloud sync isn\'t available for this account.');
  await db.resetSync(session.email);
  forgetRejected();
  st.linkedTo = session.email;
  st.state = 'idle';
  emit();
  await runSync();
  if (st.state === 'error') throw new Error(st.error);
  await refreshSyncStatus();
}

export async function turnOffSync() {
  await db.resetSync(null);
  forgetRejected([...rejected.keys()].filter((id) => !app.getNote(id)?.workspace_id));
  st.error = problem();
  st.linkedTo = null;
  st.state = 'off';
  emit();
}

export function scheduleSync(delay = EDIT_DELAY) {
  if (!session) return;
  clearTimeout(timer);
  timer = setTimeout(runSync, delay);
}

export async function syncNow() {
  clearTimeout(timer);
  // Try refused notes again: there may be room now, or a new role.
  rejected.clear();
  await runSync();
  await refreshSyncStatus();
}

// Before signing out: workspace notes whose changes the server doesn't have,
// after one more try to send them. Signing out deletes them from this browser.
export async function unsentWorkspaceNotes() {
  const unsent = async () => unsyncedInWorkspaces(app.allNotes(), (await db.syncState()).wrecords, st.workspaces);
  app.beforeSync();
  if (!session || !(await unsent()).length) return [];
  clearTimeout(timer);
  while (running) await running;
  rejected.clear();
  await runSync();
  return unsent();
}

// Versions of a note that lost a conflict on the server.
export async function remoteHistory(id, wsId = null) {
  if (wsId ? !session : !isOn()) return [];
  const qs = new URLSearchParams({ note: id });
  if (wsId) qs.set('workspace', wsId);
  try {
    return (await api('GET', `/api/sync/history?${qs}`)).history;
  } catch {
    return [];
  }
}

function withLock(fn) {
  // One tab syncs at a time.
  return navigator.locks?.request ? navigator.locks.request('shazydoc-sync', fn) : fn();
}

async function runSync() {
  if (!session) return;
  if (running) { again = true; return; }
  running = syncOnce();
  await running;
}

// What still needs the user's attention after a sync that went through.
const problem = () => wsError || rejectedText(refused().map((id) => reasons.get(id))) || imageError;

async function syncOnce() {
  kept = [];
  imageError = null;
  st.state = 'syncing';
  emit();
  try {
    await withLock(async () => {
      app.beforeSync();
      const { records, wrecords, meta } = await db.syncState();
      if (isOn()) {
        if (meta.account !== session?.email) st.linkedTo = meta.account ?? null; // changed in another tab
        else {
          // Personal notes stay editable here even when the plan ended
          // (readOnly is false so local edits are kept); they just don't
          // upload until the plan is back.
          const scope = { ws: null, records, store: 'sync', cursorKey: 'cursor', readOnly: false };
          if (st.available) await push(scope);
          await pull(scope, meta.cursor || 0);
        }
      }
      if (session) await syncWorkspaces(wrecords, meta);
    });
    st.lastSync = Date.now();
    st.state = isOn() ? 'idle' : 'off';
    st.error = problem();
  } catch (e) {
    handleError(e);
  } finally {
    running = null;
    emit();
    const notice = conflictNotice(kept);
    if (notice) app.conflict(notice);
    if (again) { again = false; scheduleSync(500); }
  }
}

let wsError = null;

// Workspaces: refresh the list, drop the ones the account lost, then push
// (unless view-only) and pull each one. A failure in one workspace doesn't
// stop the others or personal sync.
async function syncWorkspaces(wrecords, meta) {
  wsError = null;
  let list;
  try {
    list = await api('GET', '/api/workspaces');
  } catch (e) {
    if (!(e instanceof HttpError) || e.status === 401) throw e;
    wsError = e.message;
    return;
  }
  st.workspaces = list.workspaces || [];
  st.invites = list.invites || [];
  st.canCreate = !!list.can_create;
  st.personalReview = list.personal_review || { open: 0, show: false };
  await db.putMeta([{ key: 'workspaces', value: st.workspaces }]);
  await drop(workspacesToDrop(app.allNotes(), st.workspaces.map((w) => w.id)));
  for (const w of st.workspaces) {
    const scope = { ws: w.id, records: wrecords, store: 'wsync', cursorKey: `cursor:${w.id}`, readOnly: w.role === 'viewer' || !!w.read_only };
    // Viewers sync a copy filtered for their lens; owners and editors the full
    // notes. When that changes, the local copy is dropped and pulled again, so
    // a filtered copy is never edited and pushed over the full note.
    const view = w.role === 'viewer' ? `lens:${w.lens || ''}` : 'full';
    const viewKey = `view:${w.id}`;
    if (meta[viewKey] !== view) {
      if (!(meta[viewKey] === undefined && view === 'full')) {
        await drop([w.id]);
        meta[scope.cursorKey] = 0;
      }
      meta[viewKey] = view;
      await db.putMeta([{ key: viewKey, value: view }, { key: scope.cursorKey, value: meta[scope.cursorKey] || 0 }]);
    }
    try {
      if (!scope.readOnly) await push(scope);
      await pull(scope, meta[scope.cursorKey] || 0);
    } catch (e) {
      if (!(e instanceof HttpError) || e.status === 401) throw e;
      if (e.status === 404) {
        await drop([w.id]); // removed while we were syncing
        st.workspaces = st.workspaces.filter((x) => x.id !== w.id);
        await db.putMeta([{ key: 'workspaces', value: st.workspaces }]);
      } else {
        wsError = `${w.name}: ${e.message}`;
      }
    }
  }
}

async function drop(wsIds) {
  if (!wsIds.length) return;
  const ids = await db.dropWorkspaces(wsIds);
  forgetRejected(ids);
  if (ids.length) { app.removed(ids); app.changed(); }
}

function handleError(e) {
  if (!(e instanceof HttpError)) {
    st.state = 'offline';
    st.error = 'Offline. Your changes are saved here and will sync when you\'re back online.';
    return;
  }
  st.state = 'error';
  st.error = e.message;
  if (e.status === 401) {
    session = null;
    st.state = 'off';
    app.signedOut();
  } else if (e.status === 403) {
    // Plan ended mid-sync: drop to read-only and ask the server what's left.
    st.available = false;
    st.readOnly = true;
    refreshSyncStatus();
  }
}

// Plans are applied to the app's memory first, synchronously, so an edit
// made while the request was in flight is never overwritten; then written
// to IndexedDB in one transaction.
async function commit(plans, scope, meta = []) {
  const notes = []; const history = []; const recs = []; const purge = [];
  for (const p of plans) {
    if (p.note) notes.push(p.note);
    if (p.history) history.push(p.history);
    if (p.purge) purge.push(p.sync.id);
    if (p.sync) { recs.push(p.sync); scope.records.set(p.sync.id, p.sync); }
  }
  if (notes.length) app.apply(notes);
  if (notes.length || recs.length || meta.length) await db.putNotes(notes, history, { [scope.store]: recs, meta, purge });
  if (notes.length) app.changed();
}

// The note as planning should see it: a note with unsaved typing in the
// editor counts as changed.
function current(id) {
  const n = app.getNote(id);
  return n && app.isEditing(id) ? { ...n, version: Number.NaN } : n;
}

const inScope = (scope) => (n) => (n.workspace_id || null) === scope.ws;

async function push(scope) {
  const changes = pendingChanges(app.allNotes().filter(inScope(scope)), scope.records, rejected);
  for (const batch of batches(changes)) {
    const { results } = await api('POST', `/api/sync/push${scopeOf(scope.ws)}`, { notes: batch });
    const sent = new Map(batch.map((c) => [c.id, c]));
    const plans = [];
    for (const r of results) {
      const c = sent.get(r.id);
      if (!c) continue;
      const plan = planPushResult(c, current(r.id), scope.records.get(r.id), r);
      if (plan.error) {
        rejected.set(r.id, c.version);
        reasons.set(r.id, plan.error);
        if (r.limit) overLimit.add(r.id); else overLimit.delete(r.id);
      } else {
        forgetRejected([r.id]);
        plans.push(plan);
        // An empty plan waits for the next push, which tells the user then.
        if (r.kept && plan.sync) kept.push(r);
      }
    }
    await commit(plans, scope);
  }
  await pushImages(scope, changes);
}

// ---------- images ----------
// After notes are pushed, upload the pictures they use that the server
// doesn't have yet. meta images:<cursor key> lists the ones known to be
// there, so a sync usually costs no request. A picture this browser doesn't
// hold (added on another device) is left to that device.
let imageError = null;
const MAX_CHECK = 200;

async function pushImages(scope, changes) {
  const key = `images:${scope.cursorKey}`;
  const { meta } = await db.syncState();
  const known = new Set(meta[key] || []);
  const want = new Set();
  // Pictures in notes just pushed are checked even when known, since the
  // server deletes ones no note used for an hour (a restored old version).
  for (const c of changes) for (const id of imageIds(c.content_md || '')) want.add(id);
  for (const n of app.allNotes().filter(inScope(scope))) {
    if (n.deleted_at) continue;
    for (const id of imageIds(n.content_md || '')) if (!known.has(id)) want.add(id);
  }
  const held = [];
  for (const id of want) {
    if (held.length >= MAX_CHECK) break;
    const rec = await db.getImage(id);
    if (rec) held.push(rec);
  }
  if (!held.length) return;
  const q = scopeOf(scope.ws);
  try {
    const { missing, room } = await api('POST', `/api/sync/images/check${q}`, { ids: held.map((r) => r.id) });
    const gone = new Set(missing);
    let left = room;
    for (const r of held) {
      if (!gone.has(r.id)) { known.add(r.id); continue; }
      if (r.size > left) {
        imageError = scope.ws
          ? "This workspace's image storage is full. New images stay on this device."
          : "Your plan's image storage is full. New images stay on this device until you upgrade or remove some.";
        continue;
      }
      const res = await fetch(`/api/sync/images/${r.id}${q}`, {
        method: 'PUT', body: r.blob, credentials: 'same-origin',
        headers: { 'Content-Type': r.type, ...(session?.csrf ? { 'X-CSRF-Token': session.csrf } : {}) },
      });
      if (res.ok) { known.add(r.id); left -= r.size; continue; }
      const data = await res.json().catch(() => ({}));
      imageError = data.error || `An image couldn't sync (${res.status}).`;
      if (res.status === 401 || res.status === 403) break;
    }
  } catch (e) {
    if (e instanceof HttpError && e.status === 401) throw e;
    imageError = e instanceof HttpError ? e.message : null; // offline: try next time
  }
  await db.putMeta([{ key, value: [...known] }]);
}

// Downloads a picture this browser doesn't have, from the note's space.
// null when it isn't synced (or sync is off for that space).
export async function fetchImage(id, wsId) {
  if (!session || (!wsId && !isOn())) return null;
  try {
    const res = await fetch(`/api/sync/images/${id}${scopeOf(wsId)}`, { credentials: 'same-origin' });
    if (!res.ok) return null;
    return await res.blob();
  } catch (_) {
    return null;
  }
}

async function pull(scope, cursor) {
  const sep = scope.ws ? '&' : '?';
  for (let page = 0; page < 1000; page++) {
    const res = await api('GET', `/api/sync/pull${scopeOf(scope.ws)}${sep}cursor=${cursor}`);
    const plans = [];
    for (const n of res.notes) {
      if (app.isEditing(n.id) && !scope.readOnly) {
        // Unsaved typing on this note: push it next time and let the server
        // decide, instead of replacing what's on screen.
        const rec = scope.records.get(n.id);
        plans.push({ sync: { id: n.id, base: rec ? rec.base : 0, synced: -1 } });
        continue;
      }
      plans.push(planPulled(n, app.getNote(n.id), scope.records.get(n.id), scope.readOnly));
    }
    cursor = res.cursor;
    await commit(plans, scope, [{ key: scope.cursorKey, value: cursor }]);
    if (!res.more) return;
  }
}

// ---------- live review counts ----------
// While the account owns or edits a workspace with an active plan, or has a
// personal AI review queue (Propose only tokens), one EventSource on
// /api/events tells this tab when a review queue changed. The event carries
// only the workspace id ("personal" for the account's own): the counts come
// from /api/workspaces, which checks access as usual. EventSource reconnects
// by itself; each reconnect refetches the counts, so a missed event only
// delays the badge.
let events = null;
let eventsOpened = false;
let eventsRetryAt = 0;
let countsTimer = null;
const countsFor = new Set();
const reviewListeners = new Set();
export const onReviewChange = (fn) => reviewListeners.add(fn);
const reviewable = () => st.personalReview.show || st.workspaces.some((w) => w.role !== 'viewer' && !w.read_only);

function updateEvents() {
  const want = !!session && reviewable() && typeof EventSource !== 'undefined';
  if (!want) {
    if (events) { events.close(); events = null; }
    return;
  }
  if (events || Date.now() < eventsRetryAt) return;
  eventsOpened = false;
  const es = new EventSource('/api/events');
  events = es;
  es.addEventListener('ready', () => {
    // The first connect comes with a sync anyway; a reconnect may have missed events.
    if (eventsOpened) refreshReviewCounts();
    eventsOpened = true;
  });
  es.addEventListener('review', (e) => {
    let ws = null;
    try { ws = JSON.parse(e.data).workspace || null; } catch { /* ignore */ }
    refreshReviewCounts(ws);
  });
  es.addEventListener('error', () => {
    // A refused stream (signed out, too many tabs) closes for good: try again later.
    if (es.readyState === EventSource.CLOSED && events === es) {
      events = null;
      eventsRetryAt = Date.now() + 60000;
    }
  });
}

// Refetch the review counts (coalescing bursts), then tell listeners which
// workspace changed (null: any).
export function refreshReviewCounts(wsId = null) {
  countsFor.add(wsId);
  clearTimeout(countsTimer);
  countsTimer = setTimeout(async () => {
    const changed = [...countsFor];
    countsFor.clear();
    if (!session) return;
    try {
      const list = await api('GET', '/api/workspaces');
      const fresh = list.workspaces || [];
      const ids = (l) => l.map((w) => w.id).join();
      if (ids(fresh) !== ids(st.workspaces)) {
        scheduleSync(0); // membership changed: a full sync updates everything
      } else {
        const byId = new Map(fresh.map((w) => [w.id, w.review_open || 0]));
        st.workspaces = st.workspaces.map((w) => ({ ...w, review_open: byId.get(w.id) ?? 0 }));
        st.personalReview = list.personal_review || { open: 0, show: false };
        emit();
      }
    } catch {
      return;
    }
    for (const id of changed) reviewListeners.forEach((fn) => fn(id));
  }, 250);
}
