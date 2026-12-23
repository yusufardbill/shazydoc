// The starter set: four example notes that link to each other and show what
// status, roles and role blocks do. Pure, so node can test it; the texts are
// in shared/starter and starter.js bundles them.
import { makeNote, uuid } from './notes.js';

// Reading order.
export const STARTER_DOCS = ['agents', 'architecture', 'api', 'tasks'];

// starterNotes fills in the note ids and today's date. The server lets only a
// workspace owner create verified or AI-safe notes, so for anyone else they
// start in needs_review.
export function starterNotes(bodies, { owner, now = new Date() }) {
  const ids = Object.fromEntries(STARTER_DOCS.map((k) => [k, uuid()]));
  const values = { ...ids, today: now.toISOString().slice(0, 10) };
  return STARTER_DOCS.map((key, i) => {
    let text = bodies[key];
    if (!owner) {
      text = text.replace('status: verified\n', 'status: needs_review\n')
        .replace('ai_safe: true\n', '').replace('last_verified: {{today}}\n', '');
    }
    text = text.replace(/\{\{(\w+)\}\}/g, (_, k) => values[k]);
    // The list is newest first: a millisecond apart keeps the reading order.
    return makeNote(text, new Date(now.getTime() - i), ids[key]);
  });
}
