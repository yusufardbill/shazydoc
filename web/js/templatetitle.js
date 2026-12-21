// titleRange finds the part of a template's first heading a person replaces:
// the text after "# ", or after "ADR: " style prefixes. Returns [from, to].
export function titleRange(body) {
  const at = body.search(/^# /m);
  if (at < 0) return [0, 0];
  const start = at + 2;
  const end = body.indexOf('\n', start) < 0 ? body.length : body.indexOf('\n', start);
  const colon = body.slice(start, end).indexOf(': ');
  return [colon >= 0 ? start + colon + 2 : start, end];
}
