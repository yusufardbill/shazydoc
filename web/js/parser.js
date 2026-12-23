// Shazydoc parser: #nested/tag extraction, frontmatter split, title & snippet.
// The tag and frontmatter rules are mirrored in internal/core (Go) and both
// implementations run against shared/test-vectors/tags.json.
// Hand-written scanner, no backtracking regex: linear in input size.

export const MAX_TAG_LENGTH = 64;
export const MAX_TAGS = 100;
const MAX_FRONTMATTER_LINES = 200;

const RE_LETTER = /\p{L}/u;
const RE_TAGCHAR = /[\p{L}\p{M}\p{Nd}_\-/]/u;
const RE_HEX = /^[0-9a-fA-F]+$/;
const RE_DIGIT = /[0-9]/;

function isBoundary(ch) {
  return ch === undefined || ch === ' ' || ch === '\t' || ch === '\u00a0' || ch === '\u3000';
}

function splitLines(text) {
  return text.split('\n').map((l) => (l.endsWith('\r') ? l.slice(0, -1) : l));
}

// Returns { lines: string[] | null, body: string }.
export function splitFrontmatter(text) {
  const src = String(text ?? '');
  const first = src.indexOf('\n');
  const firstLine = (first === -1 ? src : src.slice(0, first)).replace(/\r$/, '');
  if (firstLine.trimEnd() !== '---' || first === -1) return { lines: null, body: src };
  let pos = first + 1;
  const lines = [];
  for (let n = 0; n < MAX_FRONTMATTER_LINES && pos <= src.length; n++) {
    const nl = src.indexOf('\n', pos);
    const raw = nl === -1 ? src.slice(pos) : src.slice(pos, nl);
    const line = raw.replace(/\r$/, '');
    if (line.trimEnd() === '---' || line.trimEnd() === '...') {
      return { lines, body: nl === -1 ? '' : src.slice(nl + 1) };
    }
    if (nl === -1) break;
    lines.push(line);
    pos = nl + 1;
  }
  return { lines: null, body: src };
}

function fenceOf(line) {
  let i = 0;
  while (i < 3 && line[i] === ' ') i++;
  const ch = line[i];
  if (ch !== '`' && ch !== '~') return null;
  let n = 0;
  while (line[i + n] === ch) n++;
  if (n < 3) return null;
  return { ch, n, rest: line.slice(i + n) };
}

// Length of the list markers a line starts with ("- ", "1. ", "- 1. ").
function listPrefix(line) {
  const re = / {0,3}(?:[-*+]|[0-9]{1,9}[.)])[ \t]/y;
  let end = 0;
  while (re.test(line)) end = re.lastIndex;
  return end;
}

// Code fences. openFence returns the fence a line opens, or null; it may
// follow list markers on the same line ("- ```sh"). The closing fence may be
// indented up to 3 columns more than the opening one; a tab counts as 4.
export function openFence(line) {
  const f = fenceOf(line.slice(listPrefix(line)));
  if (!f || (f.ch === '`' && f.rest.includes('`'))) return null;
  return { ...f, indent: line.length - f.rest.length - f.n };
}

function closesFence(open, line) {
  let i = 0;
  let col = 0;
  for (; line[i] === ' ' || line[i] === '\t'; i++) col += line[i] === '\t' ? 4 : 1;
  if (col > open.indent + 3) return false;
  const f = fenceOf(line.slice(i));
  return !!f && f.ch === open.ch && f.n >= open.n && f.rest.trim() === '';
}

// The fence open after line, given the one open before it.
export function nextFence(open, line) {
  if (!open) return openFence(line);
  return closesFence(open, line) ? null : open;
}

function isHexColor(raw) {
  return RE_HEX.test(raw) && [3, 4, 6, 8].includes(raw.length) && RE_DIGIT.test(raw);
}

function normalizeTag(raw) {
  return raw
    .split('/')
    .filter((s) => s.length > 0)
    .join('/')
    .toLowerCase();
}

// Backtick runs in a line: start index -> index just past the matching
// closing run (or -1). Precomputed so unmatched runs cost O(n), not O(n^2).
export function codeSpans(chars) {
  const runs = [];
  for (let i = 0; i < chars.length; ) {
    if (chars[i] !== '`') { i++; continue; }
    let n = 0;
    while (chars[i + n] === '`') n++;
    runs.push([i, n]);
    i += n;
  }
  const close = new Map();
  const open = new Map(); // run length -> start of the pending opener
  for (const [start, n] of runs) {
    if (open.has(n)) {
      close.set(open.get(n), start + n);
      // a closed span hides every opener between its ends
      for (const [k, v] of open) if (v > open.get(n) && k !== n) open.delete(k);
      open.delete(n);
    } else {
      open.set(n, start);
    }
  }
  return close;
}

function scanLine(chars, out, seen, onTag) {
  const spans = chars.includes('`') ? codeSpans(chars) : null;
  let i = 0;
  while (i < chars.length) {
    const ch = chars[i];
    if (ch === '`') {
      let n = 0;
      while (chars[i + n] === '`') n++;
      const end = spans.get(i);
      i = end === undefined ? i + n : end;
      continue;
    }
    if (ch === '#' && isBoundary(chars[i - 1]) && chars[i + 1] !== undefined && RE_LETTER.test(chars[i + 1])) {
      const start = i;
      let j = i + 1;
      while (j < chars.length && RE_TAGCHAR.test(chars[j])) j++;
      const raw = chars.slice(i + 1, j).join('');
      i = j;
      if (isHexColor(raw)) continue;
      const tag = normalizeTag(raw);
      if (!tag || [...tag].length > MAX_TAG_LENGTH || seen.has(tag)) continue;
      if (out.length >= MAX_TAGS) return;
      seen.add(tag);
      out.push(tag);
      if (onTag) onTag(start, j);
      continue;
    }
    i++;
  }
}

export function extractTags(text) {
  const { body } = splitFrontmatter(text);
  const out = [];
  const seen = new Set();
  let fence = null;
  for (const line of splitLines(body)) {
    const was = fence;
    fence = nextFence(fence, line);
    if (was || fence) continue;
    scanLine(Array.from(line), out, seen);
    if (out.length >= MAX_TAGS) break;
  }
  return out;
}

// Tag ranges inside one line (UTF-16 offsets), for editor decoration.
// The caller is responsible for skipping fenced code and frontmatter lines.
export function tagRangesInLine(line) {
  const chars = Array.from(line);
  const offs = new Array(chars.length + 1);
  let o = 0;
  for (let k = 0; k < chars.length; k++) { offs[k] = o; o += chars[k].length; }
  offs[chars.length] = o;
  const ranges = [];
  scanLine(chars, [], { has: () => false, add() {} }, (a, b) => ranges.push({ from: offs[a], to: offs[b] }));
  return ranges;
}

// Expand nested tags into every ancestor path: work/backend -> work, work/backend.
export function expandTag(tag) {
  const parts = tag.split('/');
  return parts.map((_, i) => parts.slice(0, i + 1).join('/'));
}

const WORD_END = /[\p{L}\p{N}]$/u;
const WORD_START = /^[\p{L}\p{N}]/u;

// Replaces [text](url) with text; open is '[' for links or '![' for images.
// A regex would rescan the line from every unclosed bracket (O(n^2)).
function stripLinks(s, open) {
  let out = '';
  let pos = 0;
  for (;;) {
    const from = s.indexOf(open, pos);
    const close = from === -1 ? -1 : s.indexOf(']', from + open.length);
    if (close === -1) break;
    if (s[close + 1] !== '(') { out += s.slice(pos, close + 1); pos = close + 1; continue; }
    const end = s.indexOf(')', close + 2);
    if (end === -1) break;
    out += s.slice(pos, from) + s.slice(from + open.length, close);
    pos = end + 1;
  }
  return out + s.slice(pos);
}

function stripHtmlTags(s) {
  let out = '';
  let pos = 0;
  for (;;) {
    const from = s.indexOf('<', pos);
    const end = from === -1 ? -1 : s.indexOf('>', from);
    if (end === -1) break;
    out += s.slice(pos, from);
    pos = end + 1;
  }
  return out + s.slice(pos);
}

function stripInline(s) {
  const text = stripLinks(stripLinks(s, '!['), '[')
    .replace(/[*~`]+/g, '')
    // Underscores inside a word (aws_access_key_id) are text, not emphasis.
    .replace(/_+/g, (m, at, str) => (WORD_END.test(str.slice(0, at)) && WORD_START.test(str.slice(at + m.length)) ? m : ''));
  return stripHtmlTags(text).trim();
}

// A callout's marker line (> [!NOTE]) is no text of its own.
const CALLOUT_LINE = /^>[ \t]*\[!(?:note|tip|important|warning|caution)\]$/i;

// Title: first heading, else first non-empty line. Snippet: the next prose.
export function deriveMeta(text) {
  const { body } = splitFrontmatter(text);
  let title = '';
  const rest = [];
  let fence = null;
  for (const line of splitLines(body)) {
    const was = fence;
    fence = nextFence(fence, line);
    if (was || fence) continue;
    const t = line.trim();
    if (!t || CALLOUT_LINE.test(t)) continue;
    if (!title) {
      title = stripInline(t.replace(/^#{1,6}\s+/, ''));
      if (title) continue;
    }
    const clean = stripInline(
      t.replace(/^#{1,6}\s+/, '').replace(/^>\s?/, '').replace(/^[-*+]\s+(\[[ xX]\]\s+)?/, '').replace(/^\d+\.\s+/, ''),
    );
    if (clean) rest.push(clean);
    if (rest.join(' ').length > 200) break;
  }
  const snippet = rest.join(' ').slice(0, 160);
  return { title: title.slice(0, 200), snippet };
}

export function countWords(text) {
  const m = String(text).match(/\S+/g);
  return m ? m.length : 0;
}

// GFM table source (header, delimiter, rows) to cells and alignments.
function splitRow(line) {
  let t = line.trim();
  if (t.startsWith('|')) t = t.slice(1);
  if (t.endsWith('|') && !t.endsWith('\\|')) t = t.slice(0, -1);
  const cells = [];
  let cur = '';
  for (let i = 0; i < t.length; i++) {
    if (t[i] === '\\' && t[i + 1] === '|') { cur += '|'; i++; continue; }
    if (t[i] === '|') { cells.push(cur.trim()); cur = ''; continue; }
    cur += t[i];
  }
  cells.push(cur.trim());
  return cells;
}

export function parseTable(src) {
  const lines = src.split('\n').filter((l) => l.trim());
  if (lines.length < 2) return null;
  const head = splitRow(lines[0]);
  const align = splitRow(lines[1]).map((c) => {
    const l = c.startsWith(':');
    const r = c.endsWith(':');
    return l && r ? 'center' : r ? 'right' : l ? 'left' : '';
  });
  const rows = lines.slice(2).map(splitRow);
  return { head, align, rows };
}
