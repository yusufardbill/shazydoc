// Line diff for the AI review queue (docs/planning/phase-2.md P2.4), with hidden Unicode
// made visible so a reviewer can't be fooled by zero-width or bidi
// characters in a proposal.
import { isHiddenCodePoint } from './lens.js';

const MAX_CELLS = 4_000_000; // LCS table limit; beyond it, show the whole change

// lineDiff returns [{op: ' '|'-'|'+', text}], keeping common lines.
export function lineDiff(a, b) {
  const x = String(a ?? '').split('\n');
  const y = String(b ?? '').split('\n');
  let start = 0;
  while (start < x.length && start < y.length && x[start] === y[start]) start++;
  let endX = x.length;
  let endY = y.length;
  while (endX > start && endY > start && x[endX - 1] === y[endY - 1]) { endX--; endY--; }
  const out = x.slice(0, start).map((t) => ({ op: ' ', text: t }));
  const mx = x.slice(start, endX);
  const my = y.slice(start, endY);
  if (mx.length * my.length > MAX_CELLS) {
    out.push(...mx.map((t) => ({ op: '-', text: t })), ...my.map((t) => ({ op: '+', text: t })));
  } else {
    const w = my.length + 1;
    const L = new Uint32Array((mx.length + 1) * w);
    for (let i = mx.length - 1; i >= 0; i--) {
      for (let j = my.length - 1; j >= 0; j--) {
        L[i * w + j] = mx[i] === my[j] ? L[(i + 1) * w + j + 1] + 1 : Math.max(L[(i + 1) * w + j], L[i * w + j + 1]);
      }
    }
    let i = 0;
    let j = 0;
    while (i < mx.length && j < my.length) {
      if (mx[i] === my[j]) { out.push({ op: ' ', text: mx[i] }); i++; j++; } else if (L[(i + 1) * w + j] >= L[i * w + j + 1]) {
        out.push({ op: '-', text: mx[i++] });
      } else out.push({ op: '+', text: my[j++] });
    }
    while (i < mx.length) out.push({ op: '-', text: mx[i++] });
    while (j < my.length) out.push({ op: '+', text: my[j++] });
  }
  out.push(...x.slice(endX).map((t) => ({ op: ' ', text: t })));
  return out;
}

// revealHidden splits a line into plain text and hidden characters:
// [{text} | {hidden: 'U+200B'}].
export function revealHidden(line) {
  const parts = [];
  let buf = '';
  for (const ch of line) {
    const c = ch.codePointAt(0);
    if (isHiddenCodePoint(c)) {
      if (buf) { parts.push({ text: buf }); buf = ''; }
      parts.push({ hidden: `U+${c.toString(16).toUpperCase().padStart(4, '0')}` });
    } else buf += ch;
  }
  if (buf || !parts.length) parts.push({ text: buf });
  return parts;
}

// compact keeps changed lines with `context` lines around them; gaps become
// {op: '…', count}.
export function compact(diff, context = 2) {
  const keep = new Array(diff.length).fill(false);
  diff.forEach((d, i) => {
    if (d.op === ' ') return;
    for (let k = Math.max(0, i - context); k <= Math.min(diff.length - 1, i + context); k++) keep[k] = true;
  });
  const out = [];
  let gap = 0;
  diff.forEach((d, i) => {
    if (keep[i]) {
      if (gap) { out.push({ op: '…', count: gap }); gap = 0; }
      out.push(d);
    } else gap++;
  });
  if (gap) out.push({ op: '…', count: gap });
  return out;
}
