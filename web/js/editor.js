// CodeMirror 6 editor: live decoration (markers hidden off the cursor line),
// tag pills, clickable task boxes, floating bubble toolbar. No fixed toolbar.
import { EditorState, EditorSelection, StateField, StateEffect, Transaction, Prec } from '@codemirror/state';
import { EditorView, ViewPlugin, Decoration, WidgetType, keymap, placeholder, drawSelection } from '@codemirror/view';
import { defaultKeymap, history, historyKeymap, indentWithTab } from '@codemirror/commands';
import { syntaxTree, LanguageSupport } from '@codemirror/language';
// markdownLanguage (GFM) without markdown(): skips the embedded HTML/JS/CSS
// parsers and keeps the bundle ~170 KB smaller.
import { markdownLanguage, markdownKeymap } from '@codemirror/lang-markdown';
import { splitFrontmatter, tagRangesInLine, parseTable } from './parser.js';
import { roleMarks } from './lens.js';
import { renderMermaidSvg, svgBlobUrl } from './mermaid.js';
import { noteLinkId, noteLink } from './links.js';
import { imageId } from './images.js';
import { cellParts } from './cells.js';
import { CALLOUTS, calloutKind, isDiff, diffKinds } from './blocks.js';

const HIDE = Decoration.replace({});
const mark = (cls) => Decoration.mark({ class: cls });
const lineDeco = (cls) => Decoration.line({ class: cls });

class CheckWidget extends WidgetType {
  constructor(checked, pos) { super(); this.checked = checked; this.pos = pos; }
  eq(o) { return o.checked === this.checked && o.pos === this.pos; }
  toDOM() {
    const el = document.createElement('span');
    el.className = `md-check${this.checked ? ' checked' : ''}`;
    el.setAttribute('role', 'checkbox');
    el.setAttribute('aria-checked', String(this.checked));
    el.dataset.pos = String(this.pos);
    return el;
  }
  ignoreEvent() { return false; }
}

// The title of a callout, in place of its [!NOTE] marker.
class CalloutWidget extends WidgetType {
  constructor(kind) { super(); this.kind = kind; }
  eq(o) { return o.kind === this.kind; }
  toDOM() {
    const el = document.createElement('span');
    el.className = 'md-callout-title';
    el.textContent = CALLOUTS[this.kind];
    return el;
  }
  ignoreEvent() { return false; }
}

function frontmatterEnd(doc) {
  if (!doc.lineAt(0).text.startsWith('---')) return -1;
  const head = doc.sliceString(0, Math.min(doc.length, 20000));
  const { lines } = splitFrontmatter(head);
  if (lines === null) return -1;
  return doc.line(lines.length + 2).to; // opening + lines + closing
}

function activeLines(state) {
  const set = new Set();
  for (const r of state.selection.ranges) {
    const a = state.doc.lineAt(r.from).number;
    const b = state.doc.lineAt(r.to).number;
    for (let n = a; n <= b; n++) set.add(n);
  }
  return set;
}

// The callbacks the app gives createEditor, read by the decorations and the
// [[ picker (one editor per page).
let linkHooks = { resolve: () => null, targets: () => [], hint: () => '', open: () => {} };
// Pictures: url(id) resolves to an object URL or null; add(files) stores
// pasted or dropped files and resolves to their Markdown lines.
let imageHooks = { url: async () => null, add: async () => [] };

// ---------- images ----------
// ![alt](img:<id>) shows the picture unless the cursor is on its line; then
// the Markdown comes back for editing. A click on the picture puts the
// cursor there.
class ImageWidget extends WidgetType {
  constructor(id, alt) { super(); this.id = id; this.alt = alt; }
  eq(o) { return o.id === this.id && o.alt === this.alt; }
  get estimatedHeight() { return 240; }
  ignoreEvent() { return false; }
  toDOM(view) {
    const box = document.createElement('span');
    box.className = 'md-image loading';
    box.title = 'Click to edit';
    const img = document.createElement('img');
    img.alt = this.alt || 'Image';
    box.append(img);
    imageHooks.url(this.id).then((url) => {
      if (!url) {
        box.className = 'md-image missing';
        box.textContent = `${this.alt || 'Image'} (not on this device yet)`;
        return;
      }
      img.addEventListener('load', () => { box.classList.remove('loading'); view.requestMeasure(); }, { once: true });
      img.src = url;
    }, () => { box.className = 'md-image missing'; box.textContent = `${this.alt || 'Image'} (couldn't load)`; });
    box.addEventListener('mousedown', (e) => {
      if (e.button !== 0) return;
      e.preventDefault();
      const pos = view.posAtDOM(box);
      view.dispatch({ selection: { anchor: pos } });
      view.focus();
    });
    return box;
  }
}

// Paste or drop image files: they go in as their own lines where the cursor
// (or the drop) is.
function imageFiles(list) {
  return [...(list || [])].filter((f) => f.type.startsWith('image/'));
}

async function insertImages(view, files, at) {
  const lines = await imageHooks.add(files);
  if (!lines.length || !view.state.facet(EditorView.editable)) return;
  const { doc } = view.state;
  const pos = Math.min(at ?? view.state.selection.main.head, doc.length);
  const before = pos > 0 && doc.sliceString(pos - 1, pos) !== '\n' ? '\n' : '';
  const after = pos < doc.length && doc.sliceString(pos, pos + 1) !== '\n' ? '\n' : '';
  const insert = `${before}${lines.join('\n')}${after}`;
  view.dispatch({ changes: { from: pos, insert }, selection: { anchor: pos + insert.length }, userEvent: 'input.paste' });
  view.focus();
}

const imageInput = EditorView.domEventHandlers({
  paste(e, view) {
    const files = imageFiles(e.clipboardData?.files);
    if (!files.length || view.state.readOnly) return false;
    e.preventDefault();
    insertImages(view, files, view.state.selection.main.head);
    return true;
  },
  dragover(e, view) {
    if (view.state.readOnly || ![...(e.dataTransfer?.items || [])].some((i) => i.kind === 'file')) return false;
    e.preventDefault();
    return true;
  },
  drop(e, view) {
    const files = imageFiles(e.dataTransfer?.files);
    if (!files.length || view.state.readOnly) return false;
    e.preventDefault();
    const pos = view.posAtCoords({ x: e.clientX, y: e.clientY });
    insertImages(view, files, pos == null ? null : view.state.doc.lineAt(pos).to);
    return true;
  },
});

function noteLinkAttrs(id, rendered) {
  const ok = !!linkHooks.resolve(id);
  return {
    class: `md-link md-notelink${ok ? '' : ' md-notelink-missing'}`,
    'data-note': id,
    ...(rendered ? { 'data-open': '' } : {}),
    title: ok ? (rendered ? 'Open note' : 'Ctrl/⌘ click to open') : 'This note was deleted or is in another space',
  };
}

const noteLinkMark = (id, rendered) => Decoration.mark({ attributes: noteLinkAttrs(id, rendered) });

// ---------- [[ note picker ----------
// Typing [[ opens a list of the notes in the same space; picking one
// replaces "[[query" with a link. Arrow keys move, Enter or Tab picks, Escape
// closes.
const PICK_MAX = 8;

function pickerQuery(state) {
  const sel = state.selection.main;
  if (!sel.empty) return null;
  const line = state.doc.lineAt(sel.head);
  const before = line.text.slice(0, sel.head - line.from);
  const i = before.lastIndexOf('[[');
  if (i < 0) return null;
  const q = before.slice(i + 2);
  if (q.length > 60 || /[\[\]\n]/.test(q)) return null;
  return { from: line.from + i, to: sel.head, q };
}

function pickerPlugin(box) {
  let open = null; // { from, to, items, index }
  let viewRef = null;
  const close = () => { open = null; box.hidden = true; box.replaceChildren(); };
  const choose = (view, item) => {
    const insert = noteLink(item.title, item.id);
    view.dispatch({ changes: { from: open.from, to: open.to, insert }, selection: { anchor: open.from + insert.length }, userEvent: 'input.complete' });
    close();
    view.focus();
  };
  const draw = (view) => {
    box.replaceChildren();
    if (!open.items.length) {
      const empty = document.createElement('div');
      empty.className = 'picker-empty';
      empty.textContent = 'No matching notes';
      box.append(empty);
    }
    open.items.forEach((item, i) => {
      const b = document.createElement('button');
      b.type = 'button';
      b.className = `picker-item${i === open.index ? ' active' : ''}`;
      b.setAttribute('role', 'option');
      b.setAttribute('aria-selected', String(i === open.index));
      b.textContent = item.title || 'Untitled';
      const hint = linkHooks.hint(item.id);
      if (hint) {
        const s = document.createElement('span');
        s.textContent = hint;
        b.append(s);
      }
      b.addEventListener('mousedown', (e) => { e.preventDefault(); choose(view, item); });
      box.append(b);
    });
    const c = view.coordsAtPos(open.to);
    if (!c) return close();
    box.hidden = false;
    const w = box.offsetWidth;
    const below = c.bottom + 6;
    box.style.left = `${Math.max(8, Math.min(window.innerWidth - w - 8, c.left))}px`;
    box.style.top = `${below + box.offsetHeight > window.innerHeight - 8 ? Math.max(8, c.top - box.offsetHeight - 6) : below}px`;
  };
  const keys = keymap.of([
    { key: 'ArrowDown', run: (v) => { if (!open) return false; if (open.items.length) open.index = (open.index + 1) % open.items.length; draw(v); return true; } },
    { key: 'ArrowUp', run: (v) => { if (!open) return false; if (open.items.length) open.index = (open.index - 1 + open.items.length) % open.items.length; draw(v); return true; } },
    { key: 'Enter', run: (v) => { if (!open || !open.items.length) return false; choose(v, open.items[open.index]); return true; } },
    { key: 'Tab', run: (v) => { if (!open || !open.items.length) return false; choose(v, open.items[open.index]); return true; } },
    { key: 'Escape', run: () => { if (!open) return false; close(); return true; } },
  ]);
  const listener = EditorView.updateListener.of((u) => {
    viewRef = u.view;
    if (!u.docChanged && !u.selectionSet && !u.focusChanged) return;
    const q = u.view.hasFocus && u.view.state.facet(EditorView.editable) ? pickerQuery(u.view.state) : null;
    if (!q) { if (open) close(); return; }
    // Only open on typing; moving the cursor into old text keeps it shut.
    if (!open && !u.transactions.some((t) => t.isUserEvent('input.type'))) return;
    const items = linkHooks.targets(q.q).slice(0, PICK_MAX);
    open = { ...q, items, index: open && open.q === q.q ? Math.min(open.index, Math.max(items.length - 1, 0)) : 0 };
    requestAnimationFrame(() => { if (open && viewRef) draw(viewRef); });
  });
  box.addEventListener('mousedown', (e) => e.preventDefault());
  return [Prec.highest(keys), listener];
}

// A click on a shown note link opens it; on the line being edited, where the
// Markdown is visible, Ctrl/⌘ click does.
const noteLinkClicks = EditorView.domEventHandlers({
  mousedown(e) {
    const el = e.target.closest?.('[data-note]');
    if (!el || e.button !== 0) return false;
    if (!el.hasAttribute('data-open') && !(e.ctrlKey || e.metaKey)) return false;
    e.preventDefault();
    linkHooks.open(el.dataset.note);
    return true;
  },
});

function buildDecorations(view) {
  const { state } = view;
  const { doc } = state;
  const focused = view.hasFocus;
  const active = focused ? activeLines(state) : new Set();
  const isActive = (pos) => active.has(doc.lineAt(pos).number);
  const fmEnd = frontmatterEnd(doc);
  const decos = []; // [from, to, deco]
  const lines = new Map(); // line.from -> Set(classes)
  const addLine = (pos, cls) => {
    const l = doc.lineAt(pos);
    if (!lines.has(l.from)) lines.set(l.from, new Set());
    lines.get(l.from).add(cls);
  };
  const codeLines = new Set();

  if (fmEnd >= 0) for (let p = 0; p <= fmEnd;) { const l = doc.lineAt(p); addLine(l.from, 'md-frontmatter'); codeLines.add(l.number); p = l.to + 1; }

  for (const { from, to } of view.visibleRanges) {
    syntaxTree(state).iterate({
      from, to,
      enter: (node) => {
        if (node.from <= fmEnd) return node.name === 'Document' ? undefined : false;
        const name = node.name;
        const h = /^ATXHeading(\d)$/.exec(name) || /^SetextHeading(\d)$/.exec(name);
        if (h) { addLine(node.from, `md-h${h[1]}`); return; }
        switch (name) {
          case 'HeaderMark': {
            const l = doc.lineAt(node.from);
            if (isActive(node.from)) decos.push([node.from, node.to, mark('md-mark')]);
            else if (node.from === l.from || /^\s*$/.test(doc.sliceString(l.from, node.from))) {
              const end = Math.min(node.to + 1, l.to);
              decos.push([node.from, end, HIDE]);
            }
            return;
          }
          case 'StrongEmphasis': decos.push([node.from, node.to, mark('md-strong')]); return;
          case 'Emphasis': decos.push([node.from, node.to, mark('md-em')]); return;
          case 'Strikethrough': decos.push([node.from, node.to, mark('md-strike')]); return;
          case 'InlineCode': decos.push([node.from, node.to, mark('md-code')]); return;
          case 'EmphasisMark': case 'StrikethroughMark': case 'CodeMark': {
            const parent = node.node.parent;
            if (parent && (parent.name === 'FencedCode' || parent.name === 'CodeBlock')) return;
            decos.push([node.from, node.to, isActive(node.from) ? mark('md-mark') : HIDE]);
            return;
          }
          case 'Link': {
            const linkNode = node.node;
            const act = isActive(node.from);
            const url = linkNode.getChild('URL');
            // "[text]" with no "(url)" or "[ref]" after it is plain text: we
            // have no reference definitions, and the exports render it as text.
            if (!url && !linkNode.getChild('LinkLabel')) return undefined;
            const marks = linkNode.getChildren('LinkMark');
            const target = url ? noteLinkId(doc.sliceString(url.from, url.to)) : null;
            if (!act && marks.length >= 2) {
              decos.push([marks[0].from, marks[0].to, HIDE]);
              decos.push([marks[0].to, marks[1].from, target ? noteLinkMark(target, true) : mark('md-link')]);
              decos.push([marks[1].from, node.to, HIDE]);
            } else {
              decos.push([node.from, node.to, target ? noteLinkMark(target, false) : mark('md-link')]);
              if (url) decos.push([url.from, url.to, mark('md-url')]);
            }
            return false;
          }
          case 'Image': {
            const img = node.node;
            const url = img.getChild('URL');
            const id = url ? imageId(doc.sliceString(url.from, url.to)) : null;
            if (!id) return false;
            const marks = img.getChildren('LinkMark');
            if (isActive(node.from) || marks.length < 2) {
              decos.push([url.from, url.to, mark('md-url md-image-src')]);
              return false;
            }
            const alt = doc.sliceString(marks[0].to, marks[1].from).replace(/\\([\[\]\\])/g, '$1');
            decos.push([node.from, node.to, Decoration.replace({ widget: new ImageWidget(id, alt) })]);
            return false;
          }
          case 'Blockquote': {
            const first = doc.lineAt(node.from);
            const marker = /^> ?/.exec(doc.sliceString(node.from, first.to))?.[0].length ?? 0;
            const kind = node.node.parent.name === 'Document' && node.to > first.to
              ? calloutKind(doc.sliceString(node.from + marker, first.to)) : null;
            const cls = kind ? `md-callout callout-${kind}` : 'md-quote';
            for (let p = node.from; p <= node.to;) { const l = doc.lineAt(p); addLine(l.from, cls); p = l.to + 1; }
            if (kind && !isActive(node.from)) decos.push([node.from + marker, first.to, Decoration.replace({ widget: new CalloutWidget(kind) })]);
            return;
          }
          case 'QuoteMark': {
            const l = doc.lineAt(node.from);
            const end = doc.sliceString(node.to, node.to + 1) === ' ' ? node.to + 1 : node.to;
            decos.push([node.from, Math.min(end, l.to), isActive(node.from) ? mark('md-mark') : HIDE]);
            return;
          }
          case 'FencedCode': case 'CodeBlock': {
            const first = doc.lineAt(node.from).number;
            const last = doc.lineAt(node.to).number;
            for (let n = first; n <= last; n++) {
              const l = doc.line(n);
              addLine(l.from, 'md-fence');
              if (name === 'FencedCode' && n === first) addLine(l.from, 'md-fence-start');
              if (name === 'FencedCode' && n === last) addLine(l.from, 'md-fence-end');
              codeLines.add(n);
            }
            const info = node.node.getChild('CodeInfo');
            if (info && isDiff(doc.sliceString(info.from, info.to))) {
              const indent = node.from - doc.line(first).from;
              const body = [];
              for (let n = first + 1; n <= last; n++) body.push(doc.line(n));
              if (node.node.getChildren('CodeMark').length > 1) body.pop();
              diffKinds(body.map((l) => l.text.slice(indent))).forEach((k, i) => { if (k) addLine(body[i].from, `md-diff-${k}`); });
            }
            return false;
          }
          case 'ListMark': {
            const item = node.node.parent;
            const task = item && item.getChild('Task');
            if (task && !isActive(node.from)) {
              const end = doc.sliceString(node.to, node.to + 1) === ' ' ? node.to + 1 : node.to;
              decos.push([node.from, end, HIDE]);
            } else decos.push([node.from, node.to, mark('md-bullet')]);
            return;
          }
          case 'TaskMarker': {
            const checked = /x/i.test(doc.sliceString(node.from, node.to));
            if (checked) addLine(node.from, 'md-task-done');
            const end = doc.sliceString(node.to, node.to + 1) === ' ' ? node.to + 1 : node.to;
            decos.push([node.from, end, Decoration.replace({ widget: new CheckWidget(checked, node.from) })]);
            return;
          }
          case 'HorizontalRule': decos.push([node.from, node.to, mark('md-hr')]); return;
          default: return undefined;
        }
      },
    });

    // #tags (outside code and frontmatter)
    for (let p = from; p <= to;) {
      const l = doc.lineAt(p);
      if (!codeLines.has(l.number) && l.text.includes('#')) {
        for (const r of tagRangesInLine(l.text)) decos.push([l.from + r.from, l.from + r.to, mark('md-tag')]);
      }
      p = l.to + 1;
    }
  }

  // Decoration.set(..., true) sorts by from/startSide. Replace ranges must
  // not overlap each other, so drop later ones that would.
  const ranges = [];
  for (const [pos, set] of lines) ranges.push(lineDeco([...set].join(' ')).range(pos));
  const replaces = decos.filter(([a, b, d]) => a <= b && (d === HIDE || d.spec.widget)).sort((x, y) => x[0] - y[0] || x[1] - y[1]);
  let lastEnd = -1;
  for (const [a, b, d] of replaces) {
    if (a < lastEnd) continue;
    lastEnd = b;
    ranges.push(d.range(a, b));
  }
  for (const [a, b, d] of decos) if (a < b && !(d === HIDE || d.spec.widget)) ranges.push(d.range(a, b));
  return Decoration.set(ranges, true);
}

const livePreview = ViewPlugin.fromClass(class {
  constructor(view) { this.decorations = buildDecorations(view); }
  update(u) {
    if (u.docChanged || u.viewportChanged || u.selectionSet || u.focusChanged || syntaxTree(u.startState) !== syntaxTree(u.state)) {
      this.decorations = buildDecorations(u.view);
    }
  }
}, {
  decorations: (v) => v.decorations,
  eventHandlers: {
    mousedown(e, view) {
      const t = e.target;
      if (!(t instanceof HTMLElement) || !t.classList.contains('md-check')) return false;
      if (view.state.readOnly) { e.preventDefault(); return true; }
      const pos = Number(t.dataset.pos);
      const cur = view.state.doc.sliceString(pos, pos + 3);
      const next = /x/i.test(cur) ? '[ ]' : '[x]';
      view.dispatch({ changes: { from: pos, to: pos + 3, insert: next } });
      e.preventDefault();
      return true;
    },
  },
});

// ---------- mermaid diagrams ----------
// A rendered diagram sits under each ```mermaid block; the source stays
// editable above it. Block widgets must come from a StateField.
const refreshDiagrams = StateEffect.define();
const diagramTheme = () => (document.documentElement.dataset.theme === 'dark' ? 'dark' : 'light');

class MermaidWidget extends WidgetType {
  constructor(src, theme) { super(); this.src = src; this.theme = theme; }
  eq(o) { return o.src === this.src && o.theme === this.theme; }
  get estimatedHeight() { return 180; }
  ignoreEvent() { return true; }
  toDOM() {
    const box = document.createElement('div');
    box.className = 'md-mermaid';
    box.textContent = 'Rendering diagram...';
    // Wait for typing to pause; a widget replaced meanwhile is detached.
    setTimeout(() => {
      if (!box.isConnected) return;
      renderMermaidSvg(this.src, this.theme).then((svg) => {
        const img = document.createElement('img');
        img.alt = 'Diagram';
        const url = svgBlobUrl(svg);
        img.addEventListener('load', () => URL.revokeObjectURL(url), { once: true });
        img.src = url;
        box.replaceChildren(img);
      }, (e) => {
        box.classList.add('error');
        const msg = String((e && e.message) || e).split('\n')[0].slice(0, 200);
        box.textContent = `Couldn't render diagram: ${msg}`;
      });
    }, 350);
    return box;
  }
}

function mermaidDecos(state) {
  const theme = diagramTheme();
  const out = [];
  syntaxTree(state).iterate({
    enter(node) {
      if (node.name !== 'FencedCode') return undefined;
      const info = node.node.getChild('CodeInfo');
      if (!info || state.sliceDoc(info.from, info.to).trim().toLowerCase() !== 'mermaid') return false;
      const text = node.node.getChild('CodeText');
      const src = text ? state.sliceDoc(text.from, text.to) : '';
      if (src.trim()) out.push(Decoration.widget({ widget: new MermaidWidget(src, theme), block: true, side: 1 }).range(node.to));
      return false;
    },
  });
  return Decoration.set(out);
}

const mermaidField = StateField.define({
  create: mermaidDecos,
  update(value, tr) {
    if (tr.docChanged || tr.effects.some((e) => e.is(refreshDiagrams)) || syntaxTree(tr.startState) !== syntaxTree(tr.state)) {
      return mermaidDecos(tr.state);
    }
    return value;
  },
  provide: (f) => EditorView.decorations.from(f),
});

// ---------- tables ----------
// A GFM table shows as a real table unless the cursor is inside it; then
// the source lines come back for editing. Cells show links and text styles
// (cells.js), built as DOM nodes, never as HTML.
function appendParts(parent, parts) {
  for (const p of parts) {
    if (typeof p === 'string') { parent.append(p); continue; }
    const el = document.createElement('span');
    if (p.note) for (const [k, v] of Object.entries(noteLinkAttrs(p.note, true))) el.setAttribute(k, v);
    else el.className = p.cls;
    appendParts(el, p.parts);
    parent.append(el);
  }
}

class TableWidget extends WidgetType {
  constructor(src, from) {
    super();
    this.src = src;
    this.from = from;
    // Which linked notes exist, so the table is redrawn when that changes.
    this.links = [...src.matchAll(/\(note:([A-Za-z0-9-]+)/g)].map((m) => (linkHooks.resolve(m[1]) ? 1 : 0)).join('');
  }
  eq(o) { return o.src === this.src && o.from === this.from && o.links === this.links; }
  ignoreEvent() { return false; }
  toDOM(view) {
    const t = parseTable(this.src);
    const table = document.createElement('table');
    table.className = 'md-table';
    const addRow = (parent, cells, tag) => {
      const tr = document.createElement('tr');
      const n = t.head.length;
      for (let i = 0; i < n; i++) {
        const c = document.createElement(tag);
        appendParts(c, cellParts(cells[i] ?? ''));
        if (t.align[i]) c.classList.add(`align-${t.align[i]}`);
        tr.append(c);
      }
      parent.append(tr);
    };
    const thead = document.createElement('thead');
    addRow(thead, t.head, 'th');
    const tbody = document.createElement('tbody');
    for (const r of t.rows) addRow(tbody, r, 'td');
    table.append(thead, tbody);
    const box = document.createElement('div');
    box.className = 'md-table-wrap';
    box.title = 'Click to edit the table';
    box.append(table);
    box.addEventListener('mousedown', (e) => {
      if (e.button === 0 && e.target.closest('[data-note]')) return; // noteLinkClicks opens it
      e.preventDefault();
      view.dispatch({ selection: { anchor: this.from } });
      view.focus();
    });
    return box;
  }
}

function tableDecos(state) {
  const out = [];
  const sel = state.selection.ranges;
  syntaxTree(state).iterate({
    enter(node) {
      if (node.name !== 'Table') return undefined;
      const from = state.doc.lineAt(node.from).from;
      const to = state.doc.lineAt(node.to).to;
      if (sel.some((r) => r.to >= from && r.from <= to)) return false;
      const src = state.sliceDoc(from, to);
      if (parseTable(src)) out.push(Decoration.replace({ widget: new TableWidget(src, from), block: true }).range(from, to));
      return false;
    },
  });
  return Decoration.set(out);
}

const tableField = StateField.define({
  create: tableDecos,
  update(value, tr) {
    if (tr.docChanged || tr.selection || syntaxTree(tr.startState) !== syntaxTree(tr.state)) return tableDecos(tr.state);
    return value;
  },
  provide: (f) => EditorView.decorations.from(f),
});

// ---------- role blocks ----------
// Lines inside <!-- role:NAME-only --> blocks get a side bar, so the author
// sees exactly what other roles don't get; mistakes get a hint next to them.
class RoleHintWidget extends WidgetType {
  constructor(text) { super(); this.text = text; }
  eq(o) { return o.text === this.text; }
  toDOM() {
    const el = document.createElement('span');
    el.className = 'md-role-hint';
    el.textContent = this.text;
    return el;
  }
}

function roleDecos(state) {
  const out = [];
  for (const m of roleMarks(state.doc.toString())) {
    const l = state.doc.line(m.line);
    out.push(lineDeco(`md-role${m.marker ? ' md-role-marker' : ''}`).range(l.from));
    if (m.problem) out.push(Decoration.widget({ widget: new RoleHintWidget(m.problem), side: 1 }).range(l.to));
  }
  return Decoration.set(out, true);
}

const roleField = StateField.define({
  create: roleDecos,
  update: (value, tr) => (tr.docChanged ? roleDecos(tr.state) : value),
  provide: (f) => EditorView.decorations.from(f),
});

// ---------- formatting commands ----------
function toggleWrap(view, before, after = before) {
  const { state } = view;
  const changes = state.changeByRange((r0) => {
    // A triple-click selection ends at the next line's start; keep the
    // wrap on the selected line.
    let r = r0;
    if (r.to > r.from && state.doc.lineAt(r.to).from === r.to && state.doc.lineAt(r.from).number < state.doc.lineAt(r.to).number) {
      r = EditorSelection.range(r.from, r.to - 1);
    }
    const text = state.sliceDoc(r.from, r.to);
    const pre = state.sliceDoc(r.from - before.length, r.from);
    const post = state.sliceDoc(r.to, r.to + after.length);
    if (pre === before && post === after) {
      return {
        changes: [{ from: r.from - before.length, to: r.from }, { from: r.to, to: r.to + after.length }],
        range: EditorSelection.range(r.from - before.length, r.to - before.length),
      };
    }
    if (text.startsWith(before) && text.endsWith(after) && text.length >= before.length + after.length) {
      const inner = text.slice(before.length, text.length - after.length);
      return { changes: { from: r.from, to: r.to, insert: inner }, range: EditorSelection.range(r.from, r.from + inner.length) };
    }
    return {
      changes: { from: r.from, to: r.to, insert: before + text + after },
      range: EditorSelection.range(r.from + before.length, r.to + before.length),
    };
  });
  view.dispatch(state.update(changes, { scrollIntoView: true, userEvent: 'input.format' }));
  view.focus();
  return true;
}


function toggleLinePrefix(view, prefix, re) {
  const { state } = view;
  const line = state.doc.lineAt(state.selection.main.head);
  const m = re.exec(line.text);
  const change = m
    ? { from: line.from, to: line.from + m[0].length, insert: '' }
    : { from: line.from, insert: prefix };
  view.dispatch({ changes: change, userEvent: 'input.format' });
  view.focus();
  return true;
}

function makeLink(view) {
  const r = view.state.selection.main;
  const text = view.state.sliceDoc(r.from, r.to) || 'text';
  const insert = `[${text}](https://)`;
  const urlStart = r.from + text.length + 3;
  view.dispatch({ changes: { from: r.from, to: r.to, insert }, selection: { anchor: urlStart, head: urlStart + 8 }, userEvent: 'input.format' });
  view.focus();
  return true;
}

function makeTag(view) {
  const r = view.state.selection.main;
  const text = view.state.sliceDoc(r.from, r.to).trim();
  if (!text) {
    view.dispatch({ changes: { from: r.from, insert: '#' }, selection: { anchor: r.from + 1 }, userEvent: 'input.format' });
  } else {
    const tag = text.toLowerCase().replace(/\s+/g, '-').replace(/[^\p{L}\p{M}\p{Nd}_\-/]/gu, '');
    const insert = `#${/^\p{L}/u.test(tag) ? tag : `tag-${tag}`}`;
    view.dispatch({ changes: { from: r.from, to: r.to, insert }, selection: { anchor: r.from + insert.length }, userEvent: 'input.format' });
  }
  view.focus();
  return true;
}

export const formats = {
  bold: (v) => toggleWrap(v, '**'),
  italic: (v) => toggleWrap(v, '*'),
  code: (v) => toggleWrap(v, '`'),
  link: makeLink,
  tag: makeTag,
  heading: (v) => toggleLinePrefix(v, '# ', /^#{1,6}\s/),
  task: (v) => toggleLinePrefix(v, '- [ ] ', /^\s*[-*+]\s\[[ xX]\]\s/),
};

// ---------- bubble toolbar ----------
function bubblePlugin(bubble) {
  let hideTimer = null;
  const hide = () => { bubble.hidden = true; };
  return EditorView.updateListener.of((u) => {
    if (!u.selectionSet && !u.focusChanged && !u.geometryChanged) return;
    const view = u.view;
    const sel = view.state.selection.main;
    clearTimeout(hideTimer);
    if (sel.empty || !view.hasFocus) { hideTimer = setTimeout(hide, view.hasFocus ? 0 : 120); return; }
    requestAnimationFrame(() => {
      const start = view.coordsAtPos(sel.from);
      const end = view.coordsAtPos(sel.to);
      if (!start || !end) return hide();
      bubble.hidden = false;
      const w = bubble.offsetWidth;
      const top = Math.min(start.top, end.top) - bubble.offsetHeight - 8;
      const center = start.top === end.top ? (start.left + end.left) / 2 : start.left + w / 2;
      bubble.style.left = `${Math.max(8, Math.min(window.innerWidth - w - 8, center - w / 2))}px`;
      bubble.style.top = `${Math.max(8, top)}px`;
    });
  });
}

// CodeMirror mounts its base styles in a <style> tag; the server puts a
// per-response nonce in this meta tag and allows it in style-src.
const nonceMeta = document.querySelector('meta[name="csp-nonce"]');
const CSP_NONCE = nonceMeta && /^[A-Za-z0-9+/=]{16,}$/.test(nonceMeta.content) ? nonceMeta.content : '';

export function createEditor({ parent, bubble, picker, links, images, onChange }) {
  let suppress = false;
  if (links) linkHooks = { ...linkHooks, ...links };
  if (images) imageHooks = { ...imageHooks, ...images };
  let view;
  const extensions = () => [
    EditorView.cspNonce.of(CSP_NONCE),
    history(),
    drawSelection(),
    EditorView.lineWrapping,
    new LanguageSupport(markdownLanguage),
    livePreview,
    mermaidField,
    tableField,
    roleField,
    placeholder('Start writing...'),
    keymap.of([
      { key: 'Mod-b', run: formats.bold },
      { key: 'Mod-i', run: formats.italic },
      { key: 'Mod-e', run: formats.code },
      { key: 'Mod-Shift-l', run: formats.task },
      ...markdownKeymap,
      ...historyKeymap,
      ...defaultKeymap,
      indentWithTab,
    ]),
    EditorView.contentAttributes.of({ 'aria-label': 'Note content', spellcheck: 'true', autocapitalize: 'sentences' }),
    EditorView.updateListener.of((u) => { if (u.docChanged && !suppress) onChange(u.state.doc.toString()); }),
    bubblePlugin(bubble),
    noteLinkClicks,
    imageInput,
    ...(picker ? pickerPlugin(picker) : []),
  ];
  view = new EditorView({ parent, state: EditorState.create({ doc: '', extensions: extensions() }) });

  bubble.addEventListener('mousedown', (e) => e.preventDefault()); // keep editor focus
  bubble.addEventListener('click', (e) => {
    const b = e.target.closest('[data-format]');
    if (b) formats[b.dataset.format](view);
  });

  return {
    view,
    load(content, { editable = true } = {}) {
      suppress = true;
      view.setState(EditorState.create({
        doc: content,
        extensions: [...extensions(), EditorView.editable.of(editable), EditorState.readOnly.of(!editable)],
      }));
      suppress = false;
    },
    // update shows a newer copy of the note that is already open (from sync or
    // another tab) without moving the cursor or the scroll: unchanged text does
    // nothing, and changed text is applied as one edit around the cursor, so
    // the selection maps through it. Not added to undo history.
    update(content, { editable = true } = {}) {
      const doc = view.state.doc.toString();
      if (view.state.readOnly === editable) {
        // Editability changed: rebuild, but keep the selection where it was.
        const { anchor, head } = view.state.selection.main;
        const top = view.scrollDOM.scrollTop;
        this.load(content, { editable });
        const len = view.state.doc.length;
        view.dispatch({ selection: { anchor: Math.min(anchor, len), head: Math.min(head, len) } });
        view.scrollDOM.scrollTop = top;
        return;
      }
      if (content === doc) return;
      let from = 0;
      const max = Math.min(doc.length, content.length);
      while (from < max && doc.charCodeAt(from) === content.charCodeAt(from)) from++;
      let end = 0;
      while (end < max - from && doc.charCodeAt(doc.length - 1 - end) === content.charCodeAt(content.length - 1 - end)) end++;
      suppress = true;
      view.dispatch({
        changes: { from, to: doc.length - end, insert: content.slice(from, content.length - end) },
        annotations: Transaction.addToHistory.of(false),
      });
      suppress = false;
    },
    focus(atEnd = false) {
      if (atEnd) view.dispatch({ selection: { anchor: view.state.doc.length } });
      view.focus();
    },
    format(name) { formats[name]?.(view); },
    refreshDiagrams() { view.dispatch({ effects: refreshDiagrams.of(null) }); },
    // Typewriter for the first-visit welcome note, at a steady rate from
    // requestAnimationFrame, so frames don't bunch up the
    // way chained timers do; a short pause after each line break.
    typeIn(text, { perSecond = 50, linePause = 200, onDone } = {}) {
      let i = 0;
      let stopped = false;
      let last = null;
      let budget = 0; // ms owed to typing
      const frame = (t) => {
        if (stopped) return;
        if (last !== null) budget += Math.min(t - last, 100);
        last = t;
        let chunk = '';
        while (i < text.length && budget >= 1000 / perSecond) {
          budget -= 1000 / perSecond;
          chunk += text[i];
          i += 1;
          if (text[i - 1] === '\n') { budget -= linePause; break; }
        }
        if (chunk) view.dispatch({ changes: { from: view.state.doc.length, insert: chunk }, selection: { anchor: view.state.doc.length + chunk.length } });
        if (i < text.length) requestAnimationFrame(frame);
        else { stopped = true; onDone?.(); }
      };
      requestAnimationFrame(frame);
      return () => {
        if (stopped) return;
        stopped = true;
        if (i < text.length) view.dispatch({ changes: { from: view.state.doc.length, insert: text.slice(i) } });
        onDone?.();
      };
    },
  };
}
