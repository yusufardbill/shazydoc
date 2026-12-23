// Package core holds pure Go logic shared by the server and future CLI.
//
// The tag and frontmatter rules mirror web/js/parser.js; both run against
// shared/test-vectors/tags.json. The scanner is hand written (no regex
// backtracking) and linear in the size of the input.
package core

import (
	"strings"
	"unicode"
)

const (
	MaxTagLength        = 64
	MaxTags             = 100
	maxFrontmatterLines = 200
)

func splitLines(text string) []string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	return lines
}

// SplitFrontmatter returns the frontmatter lines (nil when there is none)
// and the body that follows the closing line.
func SplitFrontmatter(text string) ([]string, string) {
	first := strings.IndexByte(text, '\n')
	if first == -1 {
		return nil, text
	}
	if strings.TrimRight(strings.TrimSuffix(text[:first], "\r"), " \t") != "---" {
		return nil, text
	}
	pos := first + 1
	lines := []string{}
	for n := 0; n < maxFrontmatterLines && pos <= len(text); n++ {
		nl := strings.IndexByte(text[pos:], '\n')
		var raw string
		if nl == -1 {
			raw = text[pos:]
		} else {
			raw = text[pos : pos+nl]
		}
		line := strings.TrimSuffix(raw, "\r")
		trimmed := strings.TrimRight(line, " \t")
		if trimmed == "---" || trimmed == "..." {
			if nl == -1 {
				return lines, ""
			}
			return lines, text[pos+nl+1:]
		}
		if nl == -1 {
			break
		}
		lines = append(lines, line)
		pos += nl + 1
	}
	return nil, text
}

type fence struct {
	ch     rune
	n      int
	rest   string
	indent int // where the opening fence starts in its line
}

func fenceOf(line string) *fence {
	i := 0
	for i < 3 && i < len(line) && line[i] == ' ' {
		i++
	}
	if i >= len(line) || (line[i] != '`' && line[i] != '~') {
		return nil
	}
	ch := line[i]
	n := 0
	for i+n < len(line) && line[i+n] == ch {
		n++
	}
	if n < 3 {
		return nil
	}
	return &fence{ch: rune(ch), n: n, rest: line[i+n:]}
}

// listPrefix returns the length of the list markers a line starts with
// ("- ", "1. ", "- 1. "), 0 when there are none.
func listPrefix(line string) int {
	end := 0
	for {
		i := end
		for i < end+3 && i < len(line) && line[i] == ' ' {
			i++
		}
		start := i
		if i < len(line) && (line[i] == '-' || line[i] == '*' || line[i] == '+') {
			i++
		} else {
			for i < len(line) && i-start < 9 && line[i] >= '0' && line[i] <= '9' {
				i++
			}
			if i == start || i >= len(line) || (line[i] != '.' && line[i] != ')') {
				return end
			}
			i++
		}
		if i >= len(line) || (line[i] != ' ' && line[i] != '\t') {
			return end
		}
		end = i + 1
	}
}

// openFence returns the code fence a line opens, or nil. The fence may follow
// list markers on the same line ("- ```sh").
func openFence(line string) *fence {
	p := listPrefix(line)
	f := fenceOf(line[p:])
	if f == nil || f.ch == '`' && strings.Contains(f.rest, "`") {
		return nil
	}
	f.indent = len(line) - len(f.rest) - f.n
	return f
}

// closedBy reports whether line closes the fence. The closing fence may be
// indented up to 3 columns more than the opening one; a tab counts as 4.
func (f *fence) closedBy(line string) bool {
	i, col := 0, 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		if line[i] == '\t' {
			col += 4
		} else {
			col++
		}
		i++
	}
	if col > f.indent+3 {
		return false
	}
	c := fenceOf(line[i:])
	return c != nil && c.ch == f.ch && c.n >= f.n && strings.TrimSpace(c.rest) == ""
}

// nextFence returns the fence that is open after line, given the one open
// before it.
func nextFence(open *fence, line string) *fence {
	if open == nil {
		return openFence(line)
	}
	if open.closedBy(line) {
		return nil
	}
	return open
}

func isBoundary(r rune, ok bool) bool {
	return !ok || r == ' ' || r == '\t' || r == '\u00a0' || r == '\u3000'
}

func isTagChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsMark(r) || unicode.Is(unicode.Nd, r) || r == '_' || r == '-' || r == '/'
}

func isHexColor(raw string) bool {
	switch len(raw) {
	case 3, 4, 6, 8:
	default:
		return false
	}
	digit := false
	for _, c := range raw {
		switch {
		case c >= '0' && c <= '9':
			digit = true
		case (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F'):
		default:
			return false
		}
	}
	return digit
}

func normalizeTag(raw string) string {
	parts := strings.Split(raw, "/")
	kept := parts[:0]
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.ToLower(strings.Join(kept, "/"))
}

// codeSpans maps the index of an opening backtick run to the index just past
// its matching closing run, following CommonMark's left-to-right rule.
func codeSpans[T rune | byte](chars []T) map[int]int {
	type run struct{ start, n int }
	var runs []run
	for i := 0; i < len(chars); {
		if chars[i] != '`' {
			i++
			continue
		}
		n := 0
		for i+n < len(chars) && chars[i+n] == '`' {
			n++
		}
		runs = append(runs, run{i, n})
		i += n
	}
	closeAt := map[int]int{}
	open := map[int]int{}
	for _, r := range runs {
		if s, ok := open[r.n]; ok {
			closeAt[s] = r.start + r.n
			for k, v := range open {
				if v > s && k != r.n {
					delete(open, k)
				}
			}
			delete(open, r.n)
		} else {
			open[r.n] = r.start
		}
	}
	return closeAt
}

func scanLine(chars []rune, out []string, seen map[string]bool) []string {
	var spans map[int]int
	for _, c := range chars {
		if c == '`' {
			spans = codeSpans(chars)
			break
		}
	}
	at := func(i int) (rune, bool) {
		if i < 0 || i >= len(chars) {
			return 0, false
		}
		return chars[i], true
	}
	for i := 0; i < len(chars); {
		ch := chars[i]
		if ch == '`' {
			n := 0
			for i+n < len(chars) && chars[i+n] == '`' {
				n++
			}
			if end, ok := spans[i]; ok {
				i = end
			} else {
				i += n
			}
			continue
		}
		next, hasNext := at(i + 1)
		if ch == '#' && isBoundary(at(i-1)) && hasNext && unicode.IsLetter(next) {
			j := i + 1
			for j < len(chars) && isTagChar(chars[j]) {
				j++
			}
			raw := string(chars[i+1 : j])
			i = j
			if isHexColor(raw) {
				continue
			}
			tag := normalizeTag(raw)
			if tag == "" || len([]rune(tag)) > MaxTagLength || seen[tag] {
				continue
			}
			if len(out) >= MaxTags {
				return out
			}
			seen[tag] = true
			out = append(out, tag)
			continue
		}
		i++
	}
	return out
}

// ExtractTags returns the normalized #nested/tags in a Markdown note.
func ExtractTags(text string) []string {
	_, body := SplitFrontmatter(text)
	out := []string{}
	seen := map[string]bool{}
	var open *fence
	for _, line := range splitLines(body) {
		was := open
		if open = nextFence(open, line); was != nil || open != nil {
			continue
		}
		out = scanLine([]rune(line), out, seen)
		if len(out) >= MaxTags {
			break
		}
	}
	return out
}
