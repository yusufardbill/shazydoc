// Role Lens (Phase 2, docs/planning/phase-2.md P2.1). Mirrors internal/core/lens.go; both
// run against shared/test-vectors/lens.json. The frontmatter reader is a
// small, safe subset of YAML: `key: value`, inline [a, b] lists and `- item`
// block lists. No anchors, aliases, tags or nesting.

import { splitFrontmatter, nextFence, codeSpans } from './parser.js';

export const STATUSES = ['draft', 'needs_review', 'verified', 'deprecated'];
export const STALE_AFTER_DAYS = 90;
const MAX_META_VALUE = 200;
const MAX_ROLES = 20;

// Go's strings.TrimSpace set (JS trim also strips U+FEFF, Go doesn't).
const WS = '\\t\\n\\v\\f\\r \\u0085\\u00a0\\u1680\\u2000-\\u200a\\u2028\\u2029\\u202f\\u205f\\u3000';
const RE_WS = new RegExp(`[${WS}]`);
// A loop, not /[ws]+$/: that regex is quadratic on long runs of spaces.
function trim(s) {
  let a = 0;
  let b = s.length;
  while (a < b && RE_WS.test(s[a])) a++;
  while (b > a && RE_WS.test(s[b - 1])) b--;
  return s.slice(a, b);
}

export function validSlug(s) {
  return typeof s === 'string' && /^[a-z][a-z0-9_-]{0,31}$/.test(s);
}

function validKey(k) {
  return k.length > 0 && k.length <= 64 && /^[A-Za-z_][A-Za-z0-9_-]*$/.test(k);
}

function scalar(v) {
  v = trim(v);
  if (v.length >= 2 && ((v[0] === '"' && v.at(-1) === '"') || (v[0] === "'" && v.at(-1) === "'"))) {
    return v.slice(1, -1);
  }
  const i = v.indexOf(' #');
  if (i >= 0) v = trim(v.slice(0, i));
  if (v.startsWith('#')) return '';
  return v;
}

function inlineList(v) {
  v = trim(v);
  const i = v.indexOf('] #');
  if (i >= 0) v = v.slice(0, i + 1);
  if (v.length < 2 || v[0] !== '[' || v.at(-1) !== ']') return [];
  return v
    .slice(1, -1)
    .split(',')
    .map(scalar)
    .filter((s) => s !== '');
}

function addRoles(dst, items) {
  for (const it of items) {
    const r = trim(it).toLowerCase();
    if (!validSlug(r) || dst.length >= MAX_ROLES || dst.includes(r)) continue;
    dst.push(r);
  }
  return dst;
}

export function validDate(s) {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(s)) return false;
  const d = new Date(`${s}T00:00:00Z`);
  return !Number.isNaN(d.getTime()) && d.toISOString().slice(0, 10) === s;
}

export const STATUS_NAMES = { draft: 'Draft', needs_review: 'Needs review', verified: 'Verified', deprecated: 'Deprecated' };

// parseMeta reads the Phase 2 fields. When a key repeats, the last wins.
export function parseMeta(text) {
  const m = { has_frontmatter: false, status: 'draft', roles: [], ai_safe: false, last_verified: '' };
  const { lines } = splitFrontmatter(text);
  if (lines === null) return m;
  m.has_frontmatter = true;
  let listKey = '';
  let rolesBlock = null;
  for (const raw of lines) {
    if (raw.length > 4 * MAX_META_VALUE) {
      listKey = '';
      continue;
    }
    const t = trim(raw);
    if (t === '' || t.startsWith('#')) continue;
    const indented = raw[0] === ' ' || raw[0] === '\t';
    if (t.startsWith('- ') || t === '-') {
      if (listKey === 'roles') (rolesBlock ??= []).push(scalar(t.slice(1)));
      continue;
    }
    if (indented) continue;
    const i = raw.indexOf(':');
    if (i <= 0 || !validKey(raw.slice(0, i))) {
      listKey = '';
      continue;
    }
    const key = raw.slice(0, i).toLowerCase();
    let val = raw.slice(i + 1);
    listKey = '';
    if (val !== '' && val[0] !== ' ' && val[0] !== '\t') continue;
    val = trim(val);
    if (key === 'status') {
      const s = scalar(val).toLowerCase();
      m.status = STATUSES.includes(s) ? s : 'draft';
    } else if (key === 'roles') {
      rolesBlock = null;
      m.roles = [];
      if (val === '') listKey = 'roles';
      else if (val.startsWith('[')) m.roles = addRoles([], inlineList(val));
      else m.roles = addRoles([], [scalar(val)]);
    } else if (key === 'ai_safe') {
      m.ai_safe = scalar(val).toLowerCase() === 'true';
    } else if (key === 'last_verified') {
      const d = scalar(val);
      m.last_verified = validDate(d) ? d : '';
    }
  }
  if (rolesBlock !== null) m.roles = addRoles([], rolesBlock);
  return m;
}

// visible reports whether a document passes a policy
// { lens, verifiedOnly, aiSafeOnly, strictRoles }.
export function visible(meta, policy) {
  const lens = policy.lens || '';
  if (policy.verifiedOnly && meta.status !== 'verified') return false;
  if (policy.aiSafeOnly && !meta.ai_safe) return false;
  if (meta.roles.length > 0 && (lens !== '' || policy.strictRoles)) {
    return lens !== '' && meta.roles.includes(lens);
  }
  return true;
}

// officialMarker reads a role marker in its official, whole-line form.
function officialMarker(line) {
  const t = trim(line);
  if (!t.startsWith('<!--') || !t.endsWith('-->') || t.length < 7) return null;
  const m = /^(\/?)role:(.+)-only$/.exec(trim(t.slice(4, -3)));
  const name = m ? m[2].toLowerCase() : '';
  return validSlug(name) ? { name, open: !m[1] } : null;
}

// parseRole reads the inside of a comment as a role marker. It is lenient on
// purpose: a near miss (spacing, case, "roles", no colon, no "-only") that was
// ignored would show the block to everyone. A name that is not a valid slug
// is still returned; it matches no lens.
function parseRole(inner) {
  let s = trim(inner).toLowerCase();
  const open = !s.startsWith('/');
  if (!open) s = trim(s.slice(1));
  if (!s.startsWith('role')) return null;
  s = s.slice(4);
  if (s.startsWith('s')) s = s.slice(1);
  let name = trim(s);
  const colon = name[0] === ':' || name[0] === '=';
  if (colon) name = trim(name.slice(1));
  else if (s === '' || !' \t-_'.includes(s[0])) return null;
  let only = false;
  if (name.endsWith('only')) {
    let end = name.length - 4;
    while (end > 0 && ' \t-_'.includes(name[end - 1])) end--;
    only = end < name.length - 4 || name === 'only';
    if (only) name = name.slice(0, end);
  }
  // Without "only" (or the colon), several words are a normal comment.
  if ((!only || !colon) && name.split(',').some((p) => /[ \t]/.test(trim(p)))) return null;
  return only || colon ? { name, open } : null;
}

// RoleWalk tracks the open role blocks while reading a note line by line.
// Everything that filters by role uses it, so they always agree.
//
// When in doubt it hides. An opening marker counts anywhere in a line and even
// inside fenced code, because a fence someone forgot to close must not turn
// the blocks after it into visible text. Only inline code is exempt. A closing
// marker inside fenced code closes a block only if it was opened in that same
// fence.
export class RoleWalk {
  stack = []; // { name, fence }
  fence = null;

  // step reads one line and calls seen(marker) with the state before it
  // (marker undefined) and after each marker { name, open, block }.
  step(line, seen) {
    seen();
    if (line.includes('<!--')) {
      const spans = line.includes('`') ? codeSpans(line) : null;
      for (let i = 0; i < line.length;) {
        if (line[i] === '`') {
          const end = spans.get(i);
          if (end !== undefined) i = end;
          else while (line[i] === '`') i++;
          continue;
        }
        if (!line.startsWith('<!--', i)) { i++; continue; }
        i += 4;
        let end = i;
        while (end < line.length && line[end] !== '<' && line[end] !== '>') end++;
        while (end > i && ' \t-'.includes(line[end - 1])) end--;
        const mk = parseRole(line.slice(i, end));
        if (mk) seen({ ...mk, block: this.#mark(mk) });
      }
    }
    this.fence = nextFence(this.fence, line);
  }

  // Returns the block the marker opened or closed, or null.
  #mark({ name, open }) {
    if (open) {
      const b = { name, fence: this.fence };
      this.stack.push(b);
      return b;
    }
    for (let i = this.stack.length - 1; i >= 0; i--) {
      const b = this.stack[i];
      if (b.name === name && (!this.fence || b.fence === this.fence)) {
        this.stack.length = i;
        return b;
      }
    }
    return null;
  }

  visible(lens) {
    return this.stack.every((b) => lens !== '' && b.name === lens);
  }
}

const placeholder = (n) => `<!-- shazydoc:hidden-block ${n} -->`;

function placeholderIndex(line) {
  const m = /^<!-- shazydoc:hidden-block ([0-9]+) -->$/.exec(trim(line));
  if (!m) return 0;
  const n = Number(m[1]);
  return n >= 1 && n <= 10000 ? n : 0;
}

// lensLines splits body lines into visible lines and hidden regions. A line
// is hidden when any part of it is; a block left open hides the rest.
function lensLines(body, lens, emit, hidden) {
  const w = new RoleWalk();
  let region = null;
  for (const line of body.split('\n')) {
    let hide = false;
    w.step(line.replace(/\r$/, ''), () => { hide ||= !w.visible(lens); });
    if (!hide) {
      emit(line);
      continue;
    }
    (region ??= []).push(line);
    if (w.visible(lens)) {
      hidden(region);
      region = null;
    }
  }
  if (region) hidden(region);
}

function frontOf(text) {
  const src = String(text ?? '');
  const { lines, body } = splitFrontmatter(src);
  if (lines === null) return { front: '', body: src };
  return { front: src.slice(0, src.length - body.length), body };
}

export function filterLens(text, lens) {
  const { front, body } = frontOf(text);
  const out = [];
  lensLines(body, lens || '', (l) => out.push(l), () => {});
  return front + out.join('\n');
}

export function lensView(text, lens) {
  const { front, body } = frontOf(text);
  const out = [];
  let n = 0;
  lensLines(body, lens || '', (l) => out.push(l), () => out.push(placeholder(++n)));
  return front + out.join('\n');
}

// mergeLensView returns { text } or { error }.
export function mergeLensView(base, edited, lens) {
  const { body } = frontOf(base);
  const regions = [];
  lensLines(body, lens || '', () => {}, (r) => regions.push(r));
  const seen = regions.map(() => false);
  const out = [];
  for (const l of String(edited).split('\n')) {
    const n = placeholderIndex(l);
    if (!n) {
      out.push(l);
      continue;
    }
    if (n > regions.length || seen[n - 1]) {
      return { error: 'Keep each hidden-block placeholder exactly once, as it was.' };
    }
    seen[n - 1] = true;
    out.push(...regions[n - 1]);
  }
  if (seen.includes(false)) {
    return { error: 'A hidden-block placeholder is missing. Keep every placeholder line as it was.' };
  }
  return { text: out.join('\n') };
}

export function body(text) {
  return frontOf(text).body;
}

// stripForeignComments removes HTML comments outside fenced code, except
// whole-line role markers. Lines emptied by the removal are dropped; an
// unclosed "<!--" stays as text.
export function stripForeignComments(text) {
  const out = [];
  let open = null;
  let pending = null;
  let prefix = '';
  for (const line of String(text ?? '').split('\n')) {
    const bare = line.replace(/\r$/, '');
    let rest = line;
    let changed = false;
    let b = '';
    if (pending) {
      const end = line.indexOf('-->');
      if (end === -1) {
        pending.push(line);
        continue;
      }
      b = prefix;
      rest = line.slice(end + 3);
      pending = null;
      prefix = '';
      changed = true;
    } else {
      const was = open;
      open = nextFence(open, bare);
      if (was !== open) {
        out.push(line);
        continue;
      }
      if (open !== null || officialMarker(bare)) {
        out.push(line);
        continue;
      }
    }
    for (;;) {
      const start = rest.indexOf('<!--');
      if (start === -1) {
        b += rest;
        break;
      }
      b += rest.slice(0, start);
      changed = true;
      const end = rest.indexOf('-->', start + 4);
      if (end === -1) {
        prefix = b;
        pending = [prefix + rest.slice(start)];
        break;
      }
      rest = rest.slice(end + 3);
    }
    if (pending) continue;
    if (changed && trim(b) === '') continue;
    out.push(b);
  }
  if (pending) out.push(...pending);
  return out.join('\n');
}

// stale returns { stale, reason } for a verified document. Dates are UTC.
export function stale(meta, updatedAt, now = new Date()) {
  if (meta.status !== 'verified') return { stale: false, reason: '' };
  if (!meta.last_verified) return { stale: true, reason: 'No last_verified date.' };
  const lv = Date.parse(`${meta.last_verified}T00:00:00Z`);
  if (new Date(now).getTime() - lv > STALE_AFTER_DAYS * 86400000) {
    return { stale: true, reason: 'Not re-verified in over 90 days.' };
  }
  if (new Date(updatedAt).toISOString().slice(0, 10) > meta.last_verified) {
    return { stale: true, reason: 'Changed after it was last verified.' };
  }
  return { stale: false, reason: '' };
}

export function isHiddenCodePoint(c) {
  return (
    (c >= 0x200b && c <= 0x200f) ||
    (c >= 0x202a && c <= 0x202e) ||
    (c >= 0x2060 && c <= 0x2064) ||
    (c >= 0x2066 && c <= 0x2069) ||
    c === 0xfeff ||
    c === 0x00ad ||
    c === 0x180e ||
    c === 0x061c ||
    (c >= 0xe0000 && c <= 0xe007f)
  );
}

// hiddenChars lists invisible or direction-changing characters (max 200).
export function hiddenChars(text) {
  const out = [];
  let line = 1;
  for (const ch of String(text ?? '')) {
    const c = ch.codePointAt(0);
    if (c === 10) {
      line++;
      continue;
    }
    if (isHiddenCodePoint(c)) {
      out.push({ line, code: `U+${c.toString(16).toUpperCase().padStart(4, '0')}` });
      if (out.length >= 200) break;
    }
  }
  return out;
}

// labelRoleBlocks swaps whole-line role markers outside fenced code for
// token paragraphs that roleLabels() turns into small labels after render.
const TOKEN = '@@SHAZYDOC-ROLE';
export function labelRoleBlocks(body) {
  let open = null;
  return String(body ?? '')
    .split('\n')
    .map((line) => {
      const bare = line.replace(/\r$/, '');
      const mk = open === null ? officialMarker(bare) : null;
      if (mk) return `\n${TOKEN}:${mk.open ? 'open' : 'close'}:${mk.name}@@\n`;
      open = nextFence(open, bare);
      return line;
    })
    .join('\n');
}

export function roleLabels(html) {
  return html.replace(/<p>@@SHAZYDOC-ROLE:(open|close):([a-z][a-z0-9_-]{0,31})@@<\/p>/g, (_, kind, name) =>
    kind === 'open' ? `<div class="role-tag" data-role="${name}">${name} only</div>` : '<div class="role-tag role-tag-end"></div>',
  );
}

// roleMarks tells the editor which lines belong to role blocks:
// [{ line (1-based), marker, problem }]. problem is '' or a hint to show.
export function roleMarks(text) {
  const src = String(text ?? '');
  if (!src.includes('<!--')) return [];
  const { front, body } = frontOf(src);
  const first = front ? front.split('\n').length : 1;
  const out = [];
  const openedBy = new Map(); // block -> its entry in out
  const w = new RoleWalk();
  body.split('\n').forEach((line, i) => {
    const m = { line: first + i, marker: false, problem: '' };
    let inside = false;
    const stray = w.fence === null;
    w.step(line.replace(/\r$/, ''), (mk) => {
      inside ||= w.stack.length > 0;
      if (!mk) return;
      if (mk.open) {
        m.marker = true;
        openedBy.set(mk.block, m);
        if (!validSlug(mk.name)) m.problem = `"${mk.name}" isn't a role name, so this block is hidden from every role. Use one name, like <!-- role:backend-only -->.`;
      } else if (mk.block || stray) {
        m.marker = true;
        if (!mk.block) m.problem = 'Nothing to close here: no open block has this name.';
      }
    });
    if (inside || m.marker) out.push(m);
  });
  for (const b of w.stack) {
    const m = openedBy.get(b);
    m.problem ||= `Never closed, so the rest of the note is hidden from other roles. Add <!-- /role:${b.name}-only --> after the block.`;
  }
  return out;
}
