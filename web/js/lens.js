// Role Lens (Phase 2, docs/planning/phase-2.md P2.1). Mirrors internal/core/lens.go; both
// run against shared/test-vectors/lens.json. The frontmatter reader is a
// small, safe subset of YAML: `key: value`, inline [a, b] lists and `- item`
// block lists. No anchors, aliases, tags or nesting.

import { splitFrontmatter, fenceOf } from './parser.js';

export const STATUSES = ['draft', 'needs_review', 'verified', 'deprecated'];
export const STALE_AFTER_DAYS = 90;
const MAX_META_VALUE = 200;
const MAX_ROLES = 20;

// Go's strings.TrimSpace set (JS trim also strips U+FEFF, Go doesn't).
const WS = '\\t\\n\\v\\f\\r \\u0085\\u00a0\\u1680\\u2000-\\u200a\\u2028\\u2029\\u202f\\u205f\\u3000';
const RE_TRIM = new RegExp(`^[${WS}]+|[${WS}]+$`, 'g');
const trim = (s) => s.replace(RE_TRIM, '');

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

export function roleMarker(line) {
  const t = trim(line);
  if (!t.startsWith('<!--') || !t.endsWith('-->') || t.length < 7) return null;
  let inner = trim(t.slice(4, -3));
  let open = true;
  if (inner.startsWith('/')) {
    open = false;
    inner = inner.slice(1);
  }
  if (!inner.startsWith('role:') || !inner.endsWith('-only')) return null;
  const name = inner.slice(5, -5).toLowerCase();
  if (!validSlug(name)) return null;
  return { name, open };
}

export function isRoleMarker(line) {
  return roleMarker(line) !== null;
}

const placeholder = (n) => `<!-- shazydoc:hidden-block ${n} -->`;

function placeholderIndex(line) {
  const m = /^<!-- shazydoc:hidden-block ([0-9]+) -->$/.exec(trim(line));
  if (!m) return 0;
  const n = Number(m[1]);
  return n >= 1 && n <= 10000 ? n : 0;
}

function lensLines(body, lens, emit, hidden) {
  const stack = [];
  let region = null;
  let open = null;
  const isVisible = () => stack.every((s) => lens !== '' && s === lens);
  const flush = () => {
    if (region) hidden(region);
    region = null;
  };
  const hide = (line) => (region ??= []).push(line);
  for (const line of body.split('\n')) {
    const bare = line.replace(/\r$/, '');
    if (open === null) {
      const mk = roleMarker(bare);
      if (mk) {
        const before = isVisible();
        if (mk.open) {
          stack.push(mk.name);
        } else {
          const idx = stack.lastIndexOf(mk.name);
          if (idx === -1) {
            if (before) emit(line);
            else hide(line);
            continue;
          }
          stack.length = idx;
        }
        const after = isVisible();
        if (before && after) emit(line);
        else if (!before && after) {
          hide(line);
          flush();
        } else hide(line);
        continue;
      }
    }
    const f = fenceOf(bare);
    if (f) {
      if (open === null) {
        if (!(f.ch === '`' && f.rest.includes('`'))) open = f;
      } else if (f.ch === open.ch && f.n >= open.n && trim(f.rest) === '') {
        open = null;
      }
    }
    if (isVisible()) emit(line);
    else hide(line);
  }
  flush();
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
      const f = fenceOf(bare);
      if (f) {
        if (open === null) {
          if (!(f.ch === '`' && f.rest.includes('`'))) open = f;
        } else if (f.ch === open.ch && f.n >= open.n && trim(f.rest) === '') {
          open = null;
        }
        out.push(line);
        continue;
      }
      if (open !== null || isRoleMarker(bare)) {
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
      const mk = open === null ? roleMarker(bare) : null;
      if (mk) return `\n${TOKEN}:${mk.open ? 'open' : 'close'}:${mk.name}@@\n`;
      const f = fenceOf(bare);
      if (f) {
        if (open === null) {
          if (!(f.ch === '`' && f.rest.includes('`'))) open = f;
        } else if (f.ch === open.ch && f.n >= open.n && trim(f.rest) === '') {
          open = null;
        }
      }
      return line;
    })
    .join('\n');
}

export function roleLabels(html) {
  return html.replace(/<p>@@SHAZYDOC-ROLE:(open|close):([a-z][a-z0-9_-]{0,31})@@<\/p>/g, (_, kind, name) =>
    kind === 'open' ? `<div class="role-tag" data-role="${name}">${name} only</div>` : '<div class="role-tag role-tag-end"></div>',
  );
}
