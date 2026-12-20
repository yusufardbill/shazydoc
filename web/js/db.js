// IndexedDB storage. Stores: notes (keyPath id), history (losing versions
// from last-write-wins merges and restores, indexed by note_id), and for
// cloud sync: sync (per note: base = last server version seen, synced =
// local version that matches the server) and meta (linked account, cursor).
const DB_NAME = 'shazydoc';
const DB_VERSION = 2;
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
export async function putNotes(notes, history = [], { sync = [], meta = [], purge = [] } = {}) {
  const db = await openDB();
  const tx = db.transaction(['notes', 'history', 'sync', 'meta'], 'readwrite');
  for (const n of notes) tx.objectStore('notes').put(n);
  for (const id of purge) {
    const idx = tx.objectStore('history').index('note_id');
    idx.getAllKeys(id).onsuccess = (e) => { for (const k of e.target.result) tx.objectStore('history').delete(k); };
  }
  for (const h of history) tx.objectStore('history').put(h);
  for (const r of sync) tx.objectStore('sync').put(r);
  for (const m of meta) tx.objectStore('meta').put(m);
  return done(tx);
}

export async function syncState() {
  const db = await openDB();
  const tx = db.transaction(['sync', 'meta']);
  const [records, meta] = await Promise.all([req(tx.objectStore('sync').getAll()), req(tx.objectStore('meta').getAll())]);
  return { records: new Map(records.map((r) => [r.id, r])), meta: Object.fromEntries(meta.map((m) => [m.key, m.value])) };
}

// Link this browser's notes to account (an email, or null to unlink) and
// forget what was synced, so every note is pushed again.
export async function resetSync(account) {
  const db = await openDB();
  const tx = db.transaction(['sync', 'meta'], 'readwrite');
  tx.objectStore('sync').clear();
  tx.objectStore('meta').put({ key: 'account', value: account });
  tx.objectStore('meta').put({ key: 'cursor', value: 0 });
  return done(tx);
}

export const putNote = (n) => putNotes([n]);

export async function historyFor(noteId) {
  const db = await openDB();
  const items = await req(db.transaction('history').objectStore('history').index('note_id').getAll(noteId));
  return items.sort((a, b) => b.saved_at.localeCompare(a.saved_at));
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
