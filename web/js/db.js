// IndexedDB storage. Stores: notes (keyPath id), history (losing versions
// from last-write-wins merges and restores, indexed by note_id).
const DB_NAME = 'shazydoc';
const DB_VERSION = 1;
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
    };
    r.onsuccess = () => resolve(r.result);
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

export async function putNotes(notes, history = []) {
  const db = await openDB();
  const tx = db.transaction(['notes', 'history'], 'readwrite');
  for (const n of notes) tx.objectStore('notes').put(n);
  for (const h of history) tx.objectStore('history').put(h);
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
