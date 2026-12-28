// Bold and italic HTML tags in Mermaid labels. Diagrams are drawn as plain SVG
// text (htmlLabels: false, see mermaid-frame.js), where Mermaid only knows
// <br> and would print <b> as text. scripts/build.mjs makes Mermaid call these
// two functions, so labels are measured and wrapped without the tags.

// Inline tags with no SVG counterpart (u, span, ...) are dropped, their text
// stays. Any other <word> is kept as text, such as List<String>.
const TOKEN = /<(\/?)(b|strong|i|em|u|s|small|sub|sup|span|code|mark|font)(?:\s[^<>]*)?\/?>|\s+|[^\s<]+|</gi;
const isBold = (tag) => tag === 'b' || tag === 'strong';
const isItalic = (tag) => tag === 'i' || tag === 'em';

// Label text -> lines of {content, type} words, the shape Mermaid draws.
// Mermaid puts a space between words, so text that touches a tag stays in one
// word: "<b>Name</b>:" is "Name:". A word has one style, and bold wins.
export function labelLines(text) {
  let bold = false;
  let italic = false;
  return text.split(/\\n|\n|<br\s*\/?>/gi).map((line) => {
    const words = [];
    let joined = false;
    for (const [token, close, name] of line.matchAll(TOKEN)) {
      const tag = name?.toLowerCase();
      if (tag) {
        if (isBold(tag)) bold = !close;
        else if (isItalic(tag)) italic = !close;
      } else if (!token.trim()) {
        joined = false;
      } else if (joined) {
        words[words.length - 1].content += token;
      } else {
        words.push({ content: token, type: bold ? 'strong' : italic ? 'em' : 'normal' });
        joined = true;
      }
    }
    return words;
  });
}

// For labels Mermaid reads as Markdown (subgraph titles, "`...`" strings).
export function tagsToMarkdown(text) {
  return text.replace(/<\/?(?:b|strong)>/gi, '**').replace(/<\/?(?:i|em)>/gi, '*');
}
