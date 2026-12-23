// Rules for callouts and diff blocks, shared by the editor and the renderer
// (exports, share pages). Pure, tested in blocks.test.js.

// GitHub's callouts: a quote whose first line is only [!NOTE] or another of
// these markers.
export const CALLOUTS = { note: 'Note', tip: 'Tip', important: 'Important', warning: 'Warning', caution: 'Caution' };
const CALLOUT = /^\[!(note|tip|important|warning|caution)\][ \t]*$/i;

export const calloutKind = (line) => CALLOUT.exec(line)?.[1].toLowerCase() ?? null;

// ```diff fences, whatever follows the first word.
export const isDiff = (info) => /^\s*diff(?:\s|$)/i.test(info);

// What each line of a diff is: 'add', 'del', 'hunk', 'file' or ''. "--- " is
// a file header only when "+++ " follows; alone it's a removed "-- " line.
export function diffKinds(lines) {
  const header = (i) => !!lines[i]?.startsWith('--- ') && !!lines[i + 1]?.startsWith('+++ ');
  return lines.map((l, i) => {
    if (header(i) || header(i - 1)) return 'file';
    if (l.startsWith('@@')) return 'hunk';
    return { '+': 'add', '-': 'del' }[l[0]] ?? '';
  });
}
