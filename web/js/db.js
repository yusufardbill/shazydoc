// IndexedDB storage. Stores: notes (keyPath id), history (older versions:
// edits, last-write-wins losers and restores, indexed by note_id), and for
// cloud sync: sync (per note: base = last server version seen, synced =
// local version that matches the server) and meta (linked account, cursor).
// Workspace notes (M4) live in the same notes store with workspace_id set;
// their sync records are in wsync and their cursors in meta as
// cursor:<workspace id>, so personal sync can be reset on its own.
// images (v4) holds pictures in notes: { id (SHA-256), type, blob, size,
// ws (the workspace it came with, null for personal), created }.
const DB_NAME = 'shazydoc';
const DB_VERSION = 4;
let dbPromise = null;

function req(r) {
  return new Promise((resolve, reject) => {
    r.onsuccess = () => resolve(r.result);
    r.onerror = () => reject(r.error);
  });
}

function done(tx) {
  return new Promise((resolve, reject) => {
    tx.oncomplete = () => resolve();
    tx.onerror = () => reject(tx.error);
    tx.onabort = () => reject(tx.error || new Error('Transaction aborted'));
  });
}

export function openDB() {
  if (dbPromise) return dbPromise;
  dbPromise = new Promise((resolve, reject) => {
    const r = indexedDB.open(DB_NAME, DB_VERSION);
    r.onupgradeneeded = () => {
      const db = r.result;
      if (!db.objectStoreNames.contains('notes')) {
        const s = db.createObjectStore('notes', { keyPath: 'id' });
        s.createIndex('updated_at', 'updated_at');
      }
      if (!db.objectStoreNames.contains('history')) {
        const h = db.createObjectStore('history', { keyPath: 'id' });
        h.createIndex('note_id', 'note_id');
      }
      if (!db.objectStoreNames.contains('sync')) db.createObjectStore('sync', { keyPath: 'id' });
      if (!db.objectStoreNames.contains('meta')) db.createObjectStore('meta', { keyPath: 'key' });
      if (!db.objectStoreNames.contains('wsync')) db.createObjectStore('wsync', { keyPath: 'id' });
      if (!db.objectStoreNames.contains('images')) db.createObjectStore('images', { keyPath: 'id' });
    };
    r.onsuccess = () => {
      const db = r.result;
      // A newer version of the app opened in another tab: let it upgrade.
      db.onversionchange = () => db.close();
      resolve(db);
    };
    r.onerror = () => reject(r.error);
    r.onblocked = () => reject(new Error('The database is blocked by another tab. Close other Shazydoc tabs and reload.'));
  });
  return dbPromise;
}

export async function allNotes() {
  const db = await openDB();
  return req(db.transaction('notes').objectStore('notes').getAll());
}

export async function getNote(id) {
  const db = await openDB();
  return req(db.transaction('notes').objectStore('notes').get(id));
}

// One transaction, so notes, their sync records and the sync cursor never
// get out of step. purge lists note ids whose history is deleted.
export async function putNotes(notes, history = [], { sync = [], wsync = [], meta = [], purge = [] } = {}) {
  const db = await openDB();
  const tx = db.transaction(['notes', 'history', 'sync', 'wsync', 'meta'], 'readwrite');
  for (const n of notes) tx.objectStore('notes').put(n);
  for (const id of purge) {
    const idx = tx.objectStore('history').index('note_id');
    idx.getAllKeys(id).onsuccess = (e) => { for (const k of e.target.result) tx.objectStore('history').delete(k); };
  }
  for (const h of history) tx.objectStore('history').put(h);
  for (const r of sync) tx.objectStore('sync').put(r);
  for (const r of wsync) tx.objectStore('wsync').put(r);
  for (const m of meta) tx.objectStore('meta').put(m);
  return done(tx);
}

export async function syncState() {
  const db = await openDB();
  const tx = db.transaction(['sync', 'wsync', 'meta']);
  const [records, wrecords, meta] = await Promise.all([req(tx.objectStore('sync').getAll()),
    req(tx.objectStore('wsync').getAll()), req(tx.objectStore('meta').getAll())]);
  const map = (list) => new Map(list.map((r) => [r.id, r]));
  return { records: map(records), wrecords: map(wrecords), meta: Object.fromEntries(meta.map((m) => [m.key, m.value])) };
}

export async function putMeta(entries) {
  const db = await openDB();
  const tx = db.transaction('meta', 'readwrite');
  for (const m of entries) tx.objectStore('meta').put(m);
  return done(tx);
}

// Delete the cached notes of the given workspaces (all workspaces when ids
// is null): notes, history, sync records and cursors. Returns the note ids.
export async function dropWorkspaces(ids = null) {
  const want = ids && new Set(ids);
  const db = await openDB();
  const tx = db.transaction(['notes', 'history', 'wsync', 'meta', 'images'], 'readwrite');
  const removed = [];
  const notes = await req(tx.objectStore('notes').getAll());
  const hist = tx.objectStore('history').index('note_id');
  for (const n of notes) {
    if (!n.workspace_id || (want && !want.has(n.workspace_id))) continue;
    removed.push(n.id);
    tx.objectStore('notes').delete(n.id);
    tx.objectStore('wsync').delete(n.id);
    hist.getAllKeys(n.id).onsuccess = (e) => { for (const k of e.target.result) tx.objectStore('history').delete(k); };
  }
  const meta = await req(tx.objectStore('meta').getAllKeys());
  for (const k of meta) {
    if (typeof k !== 'string') continue;
    if (k.startsWith('cursor:') && (!want || want.has(k.slice(7)))) tx.objectStore('meta').delete(k);
    if (k.startsWith('images:cursor:') && (!want || want.has(k.slice(14)))) tx.objectStore('meta').delete(k);
  }
  // Pictures that came with those workspaces go too.
  const imgs = await req(tx.objectStore('images').getAllKeys());
  for (const id of imgs) {
    tx.objectStore('images').get(id).onsuccess = (e) => {
      const r = e.target.result;
      if (r && r.ws && (!want || want.has(r.ws))) tx.objectStore('images').delete(id);
    };
  }
  if (!want) tx.objectStore('wsync').clear();
  await done(tx);
  return removed;
}

// Link this browser's notes to account (an email, or null to unlink) and
// forget what was synced, so every note is pushed again.
export async function resetSync(account) {
  const db = await openDB();
  const tx = db.transaction(['sync', 'meta'], 'readwrite');
  tx.objectStore('sync').clear();
  tx.objectStore('meta').put({ key: 'account', value: account });
  tx.objectStore('meta').put({ key: 'cursor', value: 0 });
  tx.objectStore('meta').delete('images:cursor');
  return done(tx);
}

export async function getImage(id) {
  const db = await openDB();
  return req(db.transaction('images').objectStore('images').get(id));
}

// Stores a picture. One kept for a workspace becomes personal when a
// personal note uses it too, so leaving the workspace doesn't remove it.
export async function putImage(rec) {
  const db = await openDB();
  const tx = db.transaction('images', 'readwrite');
  const store = tx.objectStore('images');
  store.get(rec.id).onsuccess = (e) => {
    const old = e.target.result;
    if (!old) store.put(rec);
    else if (old.ws && old.ws !== rec.ws) store.put({ ...old, ws: null });
  };
  return done(tx);
}

export async function allImages() {
  const db = await openDB();
  return req(db.transaction('images').objectStore('images').getAll());
}

export const putNote = (n) => putNotes([n]);

export async function historyFor(noteId) {
  const db = await openDB();
  const items = await req(db.transaction('history').objectStore('history').index('note_id').getAll(noteId));
  return items.sort((a, b) => b.saved_at.localeCompare(a.saved_at));
}

// Keep only the newest `keep` versions of a note.
export async function pruneHistory(noteId, keep) {
  const items = await historyFor(noteId);
  if (items.length <= keep) return undefined;
  const db = await openDB();
  const tx = db.transaction('history', 'readwrite');
  for (const h of items.slice(keep)) tx.objectStore('history').delete(h.id);
  return done(tx);
}

export async function deleteHistoryFor(noteId) {
  const db = await openDB();
  const tx = db.transaction('history', 'readwrite');
  const idx = tx.objectStore('history').index('note_id');
  const keys = await req(idx.getAllKeys(noteId));
  for (const k of keys) tx.objectStore('history').delete(k);
  return done(tx);
}

// Ask the browser not to evict our data under storage pressure.
export async function requestPersistence() {
  if (!navigator.storage?.persist) return { supported: false, persisted: false };
  let persisted = await navigator.storage.persisted();
  if (!persisted) persisted = await navigator.storage.persist();
  return { supported: true, persisted };
}

export async function isPersisted() {
  if (!navigator.storage?.persisted) return false;
  return navigator.storage.persisted();
}
