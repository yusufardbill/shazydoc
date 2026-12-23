// Links between notes. They are plain Markdown links with a note: URL, e.g.
// [Release plan](note:6f1c…): the id keeps a link working when the note's
// title changes, and other Markdown tools show it as an ordinary link.
import { parseMeta, STATUS_NAMES } from './lens.js';

const NOTE_URL = /^note:([A-Za-z0-9-]{8,64})$/;

// noteLinkId returns the note id of a link URL, or null.
export const noteLinkId = (url) => NOTE_URL.exec(String(url).trim())?.[1] ?? null;

// linkText escapes a note title for use as Markdown link text.
export function linkText(title) {
  return String(title || '').replace(/\s+/g, ' ').trim().replace(/[\\[\]]/g, (c) => `\\${c}`) || 'Untitled';
}

export const noteLink = (title, id) => `[${linkText(title)}](note:${id})`;

// linksTo reports whether Markdown text links to note id.
export const linksTo = (text, id) => text.includes(`(note:${id})`) || text.includes(`(note:${id} `);

// linkTargets lists the notes a [[ query can pick: same space, not trashed,
// not the note itself; titles that start with the query come first, then
// ones that contain it, newest first within each.
export function linkTargets(query, notes, selfId) {
  const q = query.trim().toLowerCase();
  const scored = [];
  for (const n of notes) {
    if (n.id === selfId || n.is_trashed || n.deleted_at || n.builtin) continue;
    const t = (n.title || 'Untitled').toLowerCase();
    const at = q ? t.indexOf(q) : 0;
    if (at < 0) continue;
    scored.push([at === 0 ? 0 : 1, n]);
  }
  scored.sort((a, b) => a[0] - b[0] || b[1].updated_at.localeCompare(a[1].updated_at));
  return scored.map(([, n]) => ({ id: n.id, title: n.title || 'Untitled' }));
}

// linkedFrom lists the notes (same space, not trashed) that link to id,
// by title.
export function linkedFrom(id, notes) {
  return notes
    .filter((n) => n.id !== id && !n.is_trashed && !n.deleted_at && linksTo(n.content_md || '', id))
    .sort((a, b) => (a.title || '').localeCompare(b.title || ''));
}

// linkHint is a short note for the [[ list: the note's status and the roles
// it's limited to, so nobody links to (and shows the title of) a draft or a
// restricted note by accident. '' for notes without frontmatter.
export function linkHint(content) {
  const m = parseMeta(content);
  if (!m.has_frontmatter) return '';
  const roles = m.roles.length > 3 ? `${m.roles.length} roles` : m.roles.join(', ');
  return STATUS_NAMES[m.status] + (roles ? ` · ${roles} only` : '');
}
