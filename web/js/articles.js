// Pure helpers for publishing a note to the user's own site (siteui.js).
import { slugify } from './notes.js';

// The address an article gets by default: "My post!" -> "my-post".
export const articleSlug = (title) => slugify(title, 'article').replace(/-+$/, '');

export const validSlug = (s) => s.length <= 100 && /^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(s);

// The pictures in a note, in order, for picking a cover.
export function coverOptions(text) {
  const out = new Map();
  for (const m of String(text).matchAll(/!\[((?:\\.|[^\]\\])*)\]\(img:([0-9a-f]{64})[\s)]/g)) {
    if (!out.has(m[2])) out.set(m[2], m[1].replace(/\\(.)/g, '$1').trim());
  }
  return [...out].map(([id, alt], i) => ({ id, label: `Picture ${i + 1}${alt && alt !== 'Image' ? `: ${alt}` : ''}` }));
}

// Today as YYYY-MM-DD on the user's own calendar.
export function localDate(d = new Date()) {
  const p = (n) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
}

// What to tell the user after a change, given the server's answer.
export function deployMessage(done, r) {
  if (r.deploy === 'started') return `${done} Your site is being rebuilt.`;
  if (r.deploy === 'failed') return `${done} But the rebuild didn't start: ${r.deploy_error}`;
  return `${done} It shows on your site after its next build.`;
}
