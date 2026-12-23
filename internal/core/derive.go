package core

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf16"
)

// DeriveTitle mirrors deriveMeta in web/js/parser.js: the title is the first
// heading (or first non-empty line), the snippet the prose after it. The
// server uses it when it sends a filtered copy of a note, so the title and
// snippet never come from text the reader may not see.
var (
	reImage   = regexp.MustCompile(`!\[([^\]]*)\]\([^)]*\)`)
	reLink    = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	reEmph    = regexp.MustCompile("[*~`]+")
	reTag     = regexp.MustCompile(`<[^>]*>`)
	reHeading = regexp.MustCompile(`^#{1,6}\s+`)
	reQuote   = regexp.MustCompile(`^>\s?`)
	reBullet  = regexp.MustCompile(`^[-*+]\s+(\[[ xX]\]\s+)?`)
	reCallout = regexp.MustCompile(`(?i)^>[ \t]*\[!(?:note|tip|important|warning|caution)\]$`)
	reOrdered = regexp.MustCompile(`^\d+\.\s+`)
)

func stripInline(s string) string {
	s = reImage.ReplaceAllString(s, "$1")
	s = reLink.ReplaceAllString(s, "$1")
	s = reEmph.ReplaceAllString(s, "")
	s = stripUnderscores(s)
	s = reTag.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

// stripUnderscores drops runs of _ used as emphasis but keeps the ones
// inside a word, such as aws_access_key_id.
func stripUnderscores(s string) string {
	if !strings.Contains(s, "_") {
		return s
	}
	r := []rune(s)
	word := func(c rune) bool { return unicode.IsLetter(c) || unicode.IsNumber(c) }
	var b strings.Builder
	for i := 0; i < len(r); {
		if r[i] != '_' {
			b.WriteRune(r[i])
			i++
			continue
		}
		j := i
		for j < len(r) && r[j] == '_' {
			j++
		}
		if i > 0 && j < len(r) && word(r[i-1]) && word(r[j]) {
			b.WriteString(string(r[i:j]))
		}
		i = j
	}
	return b.String()
}

// sliceUTF16 cuts s to n UTF-16 code units, like String.prototype.slice.
func sliceUTF16(s string, n int) string {
	u := utf16.Encode([]rune(s))
	if len(u) <= n {
		return s
	}
	return string(utf16.Decode(u[:n]))
}

func lenUTF16(s string) int { return len(utf16.Encode([]rune(s))) }

// DeriveMeta returns the title and snippet of a note.
func DeriveMeta(text string) (title, snippet string) {
	_, body := SplitFrontmatter(text)
	var rest []string
	var open *fence
	for _, line := range splitLines(body) {
		was := open
		if open = nextFence(open, line); was != nil || open != nil {
			continue
		}
		t := strings.TrimSpace(line)
		if t == "" || reCallout.MatchString(t) {
			continue
		}
		if title == "" {
			title = stripInline(reHeading.ReplaceAllString(t, ""))
			if title != "" {
				continue
			}
		}
		c := reHeading.ReplaceAllString(t, "")
		c = reQuote.ReplaceAllString(c, "")
		c = reBullet.ReplaceAllString(c, "")
		c = reOrdered.ReplaceAllString(c, "")
		if clean := stripInline(c); clean != "" {
			rest = append(rest, clean)
		}
		if lenUTF16(strings.Join(rest, " ")) > 200 {
			break
		}
	}
	return sliceUTF16(title, 200), sliceUTF16(strings.Join(rest, " "), 160)
}
