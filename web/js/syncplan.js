// Cloud sync decisions (pure, no DOM or network), tested in syncplan.test.js.
// The server decides conflicts with last-write-wins (docs/architecture/stack.md §3D); the
// client only pushes its changes and adopts what the server returns.
//
// Each note has a sync record { id, base, synced }:
//   base   = the server version this browser last saw,
//   synced = the local version that matches the server copy.
// A note is dirty (needs a push) when it has no record or its local version
// differs from synced.
import { historyEntry } from './notes.js';

const FIELDS = ['id', 'workspace_id', 'title', 'snippet', 'content_md', 'is_pinned', 'is_trashed', 'updated_at', 'deleted_at', 'version'];

export const PUSH_MAX_NOTES = 100;
export const PUSH_MAX_BYTES = 1_500_000;

export const isDirty = (note, rec) => !rec || rec.synced !== note.version;

// The notes to push, oldest change first. A note deleted before it ever
// reached the server stays local. skip maps id -> version the server
// rejected, so a rejected note waits until it changes again.
export function pendingChanges(notes, records, skip = new Map()) {
  const out = [];
  for (const n of notes) {
    const rec = records.get(n.id);
    if (!isDirty(n, rec)) continue;
    if (!rec && n.deleted_at) continue;
    if (skip.get(n.id) === n.version) continue;
    const c = { base_version: rec ? rec.base : 0 };
    for (const f of FIELDS) c[f] = n[f] ?? null;
    out.push(c);
  }
  return out.sort((a, b) => a.updated_at.localeCompare(b.updated_at));
}

// Split changes into requests under the server's limits. A single large
// note still goes alone.
export function batches(changes, maxNotes = PUSH_MAX_NOTES, maxBytes = PUSH_MAX_BYTES) {
  const out = [];
  let cur = [];
  let size = 0;
  for (const c of changes) {
    const n = c.content_md.length * 3 + 500;
    if (cur.length && (cur.length >= maxNotes || size + n > maxBytes)) {
      out.push(cur);
      cur = [];
      size = 0;
    }
    cur.push(c);
    size += n;
  }
  if (cur.length) out.push(cur);
  return out;
}

// adopt stores the server copy locally. The local version only goes up, so
// other tabs (which reload newer versions) see the change.
function adopt(server, local) {
  const version = Math.max(server.version, (local?.version ?? 0) + 1);
  const note = {};
  for (const f of FIELDS) note[f] = server[f] ?? null;
  note.version = version;
  return { note, sync: { id: server.id, base: server.version, synced: version } };
}

// Plan for one push result. sent is the change as pushed, local the note as
// it is now (the user may have kept typing). Returns { note?, sync?, history?,
// purge?, error? }; an empty plan changes nothing.
export function planPushResult(sent, local, rec, result, now = new Date()) {
  if (result.status === 'rejected') return { error: result.error || 'This note could not sync.' };
  const server = result.note;
  if (!server) return {};
  const unchanged = local && local.version === sent.version;
  if (result.status === 'applied') {
    if (unchanged) return adopt(server, local);
    // Edited again while the push was in flight: the server has the sent
    // copy, so the next push is a plain update from there.
    return { sync: { id: server.id, base: server.version, synced: -1 } };
  }
  if (result.status === 'server_won') {
    // If the note changed meanwhile, leave the record as it was: the next
    // push conflicts again and the server decides with the newest edit.
    if (!unchanged) return {};
    const plan = adopt(server, local);
    if (server.deleted_at) plan.purge = true;
    else if (!sent.deleted_at && sent.content_md !== server.content_md) plan.history = historyEntry(local, 'conflict', now);
    return plan;
  }
  return {};
}

// Plan for one pulled note. In a read-only scope (a workspace where the user
// is a viewer) the server copy always wins: a local edit could never be
// pushed.
export function planPulled(server, local, rec, readOnly = false) {
  if (!local) return { note: { ...adopt(server, null).note, version: server.version }, sync: { id: server.id, base: server.version, synced: server.version } };
  if (readOnly && rec?.base !== server.version) {
    const plan = adopt(server, local);
    if (server.deleted_at) plan.purge = true;
    return plan;
  }
  if (isDirty(local, rec)) return {}; // the next push sends the local edit and the server resolves it
  if (rec.base === server.version) return {}; // already have it (often our own push coming back)
  const plan = adopt(server, local);
  if (server.deleted_at) plan.purge = true;
  return plan;
}

// Workspaces cached in this browser that the server no longer lists for the
// account (removed, left or deleted): their notes are deleted here.
export function workspacesToDrop(notes, listed) {
  const keep = new Set(listed);
  const out = new Set();
  for (const n of notes) if (n.workspace_id && !keep.has(n.workspace_id)) out.add(n.workspace_id);
  return [...out];
}

// Server history entries look like local ones; drop the ones this browser
// already has and sort newest first.
export function mergeHistory(local, remote) {
  const key = (h) => `${h.version}|${h.updated_at}|${h.content_md}`;
  const seen = new Set(local.map(key));
  return [...local, ...remote.filter((h) => !seen.has(key(h)))].sort((a, b) => b.saved_at.localeCompare(a.saved_at));
}
