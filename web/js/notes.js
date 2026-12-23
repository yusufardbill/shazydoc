// Note model (pure, no DOM): sync-ready schema, edits, backup validation and
// the last-write-wins merge rule. Tested in notes.test.js.
import { deriveMeta } from './parser.js';

export const BACKUP_FORMAT = 1;
export const MAX_NOTE_BYTES = 1_000_000; // per note, UTF-16 length approximation
export const MAX_NOTES = 20_000;
const ID_RE = /^[A-Za-z0-9-]{8,64}$/;

export function uuid() {
  if (globalThis.crypto?.randomUUID) return crypto.randomUUID();
  const b = crypto.getRandomValues(new Uint8Array(16));
  b[6] = (b[6] & 0x0f) | 0x40;
  b[8] = (b[8] & 0x3f) | 0x80;
  const h = [...b].map((x) => x.toString(16).padStart(2, '0')).join('');
  return `${h.slice(0, 8)}-${h.slice(8, 12)}-${h.slice(12, 16)}-${h.slice(16, 20)}-${h.slice(20)}`;
}

const iso = (d) => (d instanceof Date ? d : new Date(d)).toISOString();

// The 10 schema fields from docs/architecture/stack.md §3A. Tags are derived, never stored.
export function makeNote(content = '', now = new Date(), id = uuid()) {
  const { title, snippet } = deriveMeta(content);
  return {
    id,
    workspace_id: null,
    title,
    snippet,
    content_md: content,
    is_pinned: false,
    is_trashed: false,
    updated_at: iso(now),
    deleted_at: null,
    version: 1,
  };
}

// Every saved change bumps version (sent as base_version once sync exists).
// text_version, kept in this browser only, is the version whose text the note
// still has: sync uses it to tell a pin or a move to Trash from an edit.
export function withChanges(note, changes, now = new Date()) {
  const next = { ...note, ...changes, updated_at: iso(now), version: note.version + 1 };
  const edited = 'content_md' in changes && changes.content_md !== note.content_md;
  next.text_version = edited ? next.version : note.text_version ?? note.version;
  if ('content_md' in changes) Object.assign(next, deriveMeta(next.content_md));
  return next;
}

// Permanent delete keeps a tombstone (no content) so a future sync can
// propagate the delete.
export function tombstone(note, now = new Date()) {
  return { ...withChanges(note, { content_md: '', is_pinned: false }, now), title: '', snippet: '', deleted_at: iso(now) };
}

export const isLive = (n) => !n.deleted_at;

// Last-write-wins: newer updated_at wins, then higher version, then the
// existing copy. The loser goes to history when its content differs.
export function mergeLWW(existing, incoming) {
  if (!existing) return { winner: incoming, loser: null };
  const a = Date.parse(existing.updated_at);
  const b = Date.parse(incoming.updated_at);
  const incomingWins = b > a || (b === a && incoming.version > existing.version);
  const winner = incomingWins ? incoming : existing;
  const loser = incomingWins ? existing : incoming;
  const same = winner.content_md === loser.content_md;
  return { winner, loser: same ? null : loser };
}

export function historyEntry(note, reason, now = new Date()) {
  return {
    id: uuid(),
    note_id: note.id,
    title: note.title,
    content_md: note.content_md,
    version: note.version,
    updated_at: note.updated_at,
    saved_at: iso(now),
    reason, // 'conflict' | 'restore' | 'edit' | 'ai_edit' | 'verified' | 'large_edit' (the last three server only)
  };
}

export function buildBackup(notes, now = new Date()) {
  return {
    app: 'shazydoc',
    format: BACKUP_FORMAT,
    exported_at: iso(now),
    notes: notes.filter(isLive).map(({ text_version, ...n }) => n),
  };
}

function validDate(v) {
  return typeof v === 'string' && v.length <= 40 && !Number.isNaN(Date.parse(v));
}

// Strictly validate an untrusted backup. Unknown fields are dropped and
// title/snippet are recomputed from content, never trusted.
export function parseBackup(data) {
  if (!data || typeof data !== 'object' || data.app !== 'shazydoc') throw new Error('Not a Shazydoc backup file.');
  if (data.format !== BACKUP_FORMAT) throw new Error(`Backup format ${data.format} is not supported.`);
  if (!Array.isArray(data.notes)) throw new Error('The backup has no notes.');
  if (data.notes.length > MAX_NOTES) throw new Error(`The backup has more than ${MAX_NOTES} notes.`);
  const out = [];
  const ids = new Set();
  for (const n of data.notes) {
    if (!n || typeof n !== 'object') continue;
    if (typeof n.id !== 'string' || !ID_RE.test(n.id) || ids.has(n.id)) continue;
    if (typeof n.content_md !== 'string' || n.content_md.length > MAX_NOTE_BYTES) continue;
    const version = Number.isInteger(n.version) && n.version >= 1 ? n.version : 1;
    const note = {
      ...makeNote(n.content_md, validDate(n.updated_at) ? new Date(n.updated_at) : new Date(), n.id),
      is_pinned: n.is_pinned === true,
      is_trashed: n.is_trashed === true,
      version,
    };
    ids.add(n.id);
    out.push(note);
  }
  return out;
}

export function noteFromMarkdownFile(name, text, now = new Date()) {
  if (text.length > MAX_NOTE_BYTES) throw new Error(`${name} is too large (max 1 MB).`);
  let content = text.replace(/^\uFEFF/, '');
  const firstLine = content.split('\n').find((l) => l.trim()) || '';
  if (!/^#{1,6}\s/.test(firstLine.trim()) && !/^---\s*$/.test(firstLine)) {
    const base = String(name).replace(/\.(md|markdown|txt)$/i, '').slice(0, 120);
    content = `# ${base}\n\n${content}`;
  }
  return makeNote(content, now);
}

export function slugify(s, fallback = 'note') {
  const slug = String(s)
    .normalize('NFKD')
    .replace(/[\u0300-\u036f]/g, '')
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 60);
  return slug || fallback;
}

export function relativeTime(isoStr, now = new Date()) {
  const d = new Date(isoStr);
  const s = (now - d) / 1000;
  if (s < 45) return 'just now';
  if (s < 3600) return `${Math.round(s / 60)}m ago`;
  if (s < 86400 && d.getDate() === now.getDate()) return `${Math.round(s / 3600)}h ago`;
  const y = new Date(now);
  y.setDate(now.getDate() - 1);
  if (d.toDateString() === y.toDateString()) return 'Yesterday';
  const opts = { day: 'numeric', month: 'short' };
  if (d.getFullYear() !== now.getFullYear()) opts.year = 'numeric';
  return d.toLocaleDateString(undefined, opts);
}

// "1 note", "3 notes". Number formatting follows the browser locale.
export function plural(n, word) {
  return `${n.toLocaleString()} ${word}${n === 1 ? '' : 's'}`;
}
