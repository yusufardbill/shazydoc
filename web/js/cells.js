// Inline Markdown in a table cell, for the table drawn in the editor. It uses
// the editor's own parser, so a cell shows links, bold, italic, strikethrough
// and code like any other line.
import { markdownLanguage } from '@codemirror/lang-markdown';
import { noteLinkId } from './links.js';

const STYLES = { StrongEmphasis: 'md-strong', Emphasis: 'md-em', Strikethrough: 'md-strike', InlineCode: 'md-code' };
const MARKS = new Set(['EmphasisMark', 'StrikethroughMark', 'CodeMark']);
// Keeps a cell such as "1. x" or "# x" from being read as a list or heading.
const LEAD = 'a ';

// Cell text -> a list of strings and {cls, note, parts}. note is the id of a
// linked note, or null. Anything not listed above stays as it was typed.
export function cellParts(text) {
  const src = LEAD + text;
  const walk = (node, from, to) => {
    const out = [];
    const add = (p) => {
      if (typeof p === 'string' && typeof out[out.length - 1] === 'string') out[out.length - 1] += p;
      else if (p !== '') out.push(p);
    };
    let pos = from;
    for (let c = node.firstChild; c; c = c.nextSibling) {
      if (c.from < from || c.to > to) continue;
      add(src.slice(pos, c.from));
      pos = c.to;
      if (MARKS.has(c.name)) continue;
      const link = c.name === 'Link' && linkOf(c);
      if (link) add({ cls: 'md-link', note: link.note, parts: walk(c, link.from, link.to) });
      else if (STYLES[c.name]) add({ cls: STYLES[c.name], note: null, parts: walk(c, c.from, c.to) });
      else if (c.name === 'Escape') add(src.slice(c.from + 1, c.to));
      else walk(c, c.from, c.to).forEach(add);
    }
    add(src.slice(pos, to));
    return out;
  };
  // "[text]" with no "(url)" or "[ref]" after it is plain text, as in editor.js.
  const linkOf = (node) => {
    const url = node.getChild('URL');
    const marks = node.getChildren('LinkMark');
    if ((!url && !node.getChild('LinkLabel')) || marks.length < 2) return null;
    return { from: marks[0].to, to: marks[1].from, note: url ? noteLinkId(src.slice(url.from, url.to)) : null };
  };
  return walk(markdownLanguage.parser.parse(src).topNode.firstChild, LEAD.length, src.length);
}
