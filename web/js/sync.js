// Cloud sync engine (M3). Pushes local changes, then pulls the server's
// changes after the last cursor. Decisions live in syncplan.js; the server
// resolves conflicts. Runs only when this browser is linked to the
// signed-in account.
import * as db from './db.js';
import { pendingChanges, batches, planPushResult, planPulled } from './syncplan.js';

const INTERVAL = 60_000;
const EDIT_DELAY = 2_000;

let app = null; // callbacks from app.js
let session = null; // { email, csrf }
let timer = null;
let running = false;
let again = false;
const rejected = new Map(); // id -> version the server refused
const listeners = new Set();

const st = {
  available: false, // the account's plan includes sync
  linkedTo: null, // account this browser's notes are linked to
  state: 'off', // off | idle | syncing | offline | error
  error: null,
  lastSync: 0,
  usage: null,
  limits: null,
};

export const syncStatus = () => ({ ...st, on: isOn() });
export const onSyncStatus = (fn) => listeners.add(fn);
const emit = () => listeners.forEach((fn) => fn(syncStatus()));
const isOn = () => !!session && st.available && st.linkedTo === session.email;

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

// app: { allNotes(), getNote(id), isEditing(id), beforeSync(), apply(notes), changed(), signedOut() }
export function initSync(callbacks) {
  app = callbacks;
  setInterval(() => { if (!document.hidden) scheduleSync(0); }, INTERVAL);
  document.addEventListener('visibilitychange', () => { if (!document.hidden) scheduleSync(0); });
  window.addEventListener('online', () => scheduleSync(0));
}

// Called by the account drawer whenever the session changes. s is null when
// signed out or waiting for a device slot.
export async function setSession(s) {
  session = s;
  if (!s) {
    st.available = false;
    st.state = 'off';
    emit();
    return;
  }
  await refreshSyncStatus();
  const { meta } = await db.syncState();
  st.linkedTo = meta.account ?? null;
  st.state = isOn() ? 'idle' : 'off';
  emit();
  if (isOn()) scheduleSync(0);
}

export async function refreshSyncStatus() {
  if (!session) return;
  try {
    const s = await api('GET', '/api/sync/status');
    st.available = !!s.enabled;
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
  rejected.clear();
  st.linkedTo = session.email;
  st.state = 'idle';
  emit();
  await runSync();
  if (st.state === 'error') throw new Error(st.error);
  await refreshSyncStatus();
}

export async function turnOffSync() {
  await db.resetSync(null);
  st.linkedTo = null;
  st.state = 'off';
  emit();
}

export function scheduleSync(delay = EDIT_DELAY) {
  if (!isOn()) return;
  clearTimeout(timer);
  timer = setTimeout(runSync, delay);
}

export async function syncNow() {
  clearTimeout(timer);
  await runSync();
  await refreshSyncStatus();
}

// Versions of a note that lost a conflict on the server.
export async function remoteHistory(id) {
  if (!isOn()) return [];
  try {
    return (await api('GET', `/api/sync/history?note=${encodeURIComponent(id)}`)).history;
  } catch {
    return [];
  }
}

function withLock(fn) {
  // One tab syncs at a time.
  return navigator.locks?.request ? navigator.locks.request('shazydoc-sync', fn) : fn();
}

async function runSync() {
  if (!isOn()) return;
  if (running) { again = true; return; }
  running = true;
  st.state = 'syncing';
  emit();
  try {
    await withLock(async () => {
      app.beforeSync();
      const { records, meta } = await db.syncState();
      if (meta.account !== session?.email) { st.linkedTo = meta.account ?? null; return; } // changed in another tab
      await push(records);
      await pull(records, meta.cursor || 0);
    });
    st.lastSync = Date.now();
    st.state = isOn() ? 'idle' : 'off';
    if (!rejected.size) st.error = null;
  } catch (e) {
    handleError(e);
  } finally {
    running = false;
    emit();
    if (again) { again = false; scheduleSync(500); }
  }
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
    st.available = false;
  }
}

// Plans are applied to the app's memory first, synchronously, so an edit
// made while the request was in flight is never overwritten; then written
// to IndexedDB in one transaction.
async function commit(plans, records, meta = []) {
  const notes = []; const history = []; const sync = []; const purge = [];
  for (const p of plans) {
    if (p.note) notes.push(p.note);
    if (p.history) history.push(p.history);
    if (p.purge) purge.push(p.sync.id);
    if (p.sync) { sync.push(p.sync); records.set(p.sync.id, p.sync); }
  }
  if (notes.length) app.apply(notes);
  if (notes.length || sync.length || meta.length) await db.putNotes(notes, history, { sync, meta, purge });
  if (notes.length) app.changed();
}

// The note as planning should see it: a note with unsaved typing in the
// editor counts as changed.
function current(id) {
  const n = app.getNote(id);
  return n && app.isEditing(id) ? { ...n, version: Number.NaN } : n;
}

async function push(records) {
  const changes = pendingChanges(app.allNotes(), records, rejected);
  const errors = [];
  for (const batch of batches(changes)) {
    const { results } = await api('POST', '/api/sync/push', { notes: batch });
    const sent = new Map(batch.map((c) => [c.id, c]));
    const plans = [];
    for (const r of results) {
      const c = sent.get(r.id);
      if (!c) continue;
      const plan = planPushResult(c, current(r.id), records.get(r.id), r);
      if (plan.error) {
        rejected.set(r.id, c.version);
        errors.push(plan.error);
      } else {
        rejected.delete(r.id);
        plans.push(plan);
      }
    }
    await commit(plans, records);
  }
  if (errors.length) {
    st.error = errors.length === 1 ? `A note couldn't sync: ${errors[0]}` : `${errors.length} notes couldn't sync: ${errors[0]}`;
  }
}

async function pull(records, cursor) {
  for (let page = 0; page < 1000; page++) {
    const res = await api('GET', `/api/sync/pull?cursor=${cursor}`);
    const plans = [];
    for (const n of res.notes) {
      if (app.isEditing(n.id)) {
        // Unsaved typing on this note: push it next time and let the server
        // decide, instead of replacing what's on screen.
        const rec = records.get(n.id);
        plans.push({ sync: { id: n.id, base: rec ? rec.base : 0, synced: -1 } });
        continue;
      }
      plans.push(planPulled(n, app.getNote(n.id), records.get(n.id)));
    }
    cursor = res.cursor;
    await commit(plans, records, [{ key: 'cursor', value: cursor }]);
    if (!res.more) return;
  }
}
