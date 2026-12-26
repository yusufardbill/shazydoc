package core

import (
	"regexp"
	"strings"
	"unicode"
)

// Article is what a note becomes when its owner publishes it to a site.
type Article struct {
	Title   string
	Snippet string
	Body    string   // Markdown, without the title heading
	Tags    []string // every tag in the note's public text
	Images  []string // ids of the pictures Body shows
}

var (
	reNoteLink = regexp.MustCompile(`\[([^\]]*)\]\(note:[A-Za-z0-9-]{8,64}\)`)
	reImageID  = regexp.MustCompile(`\]\(img:([0-9a-f]{64})[\s)]`)
	reH1       = regexp.MustCompile(`^#\s+\S`)
)

// ArticleOf returns the public form of a note. It leaves out what a reader
// of a share link doesn't get either (the frontmatter and role-only blocks),
// and also HTML comments and lines that hold only tags. Links to other notes
// become plain text, since a site has no such page. A leading "# Title"
// becomes Title and leaves Body, so a site can place the title itself.
func ArticleOf(text string) Article {
	body := StripForeignComments(Body(FilterLens(text, "")))
	a := Article{Tags: ExtractTags(body)}
	var out []string
	var open *fence
	for _, line := range splitLines(body) {
		was := open
		if open = nextFence(open, line); was == nil && open == nil {
			if tagsOnly(line) {
				continue
			}
			line = dropNoteLinks(line)
		}
		out = append(out, line)
	}
	for len(out) > 0 && strings.TrimSpace(out[0]) == "" {
		out = out[1:]
	}
	a.Title, a.Snippet = DeriveMeta(strings.Join(out, "\n"))
	if len(out) > 0 && reH1.MatchString(out[0]) {
		out = out[1:]
	}
	for len(out) > 0 && strings.TrimSpace(out[0]) == "" {
		out = out[1:]
	}
	a.Body = strings.TrimRight(strings.Join(out, "\n"), " \t\n")
	a.Images = imageIDs(a.Body)
	return a
}

// tagsOnly reports whether a line is one or more #tags and nothing else.
func tagsOnly(line string) bool {
	fields := strings.Fields(line)
	for _, f := range fields {
		r := []rune(f)
		if len(r) < 2 || r[0] != '#' || !unicode.IsLetter(r[1]) || isHexColor(string(r[1:])) {
			return false
		}
		for _, c := range r[1:] {
			if !isTagChar(c) {
				return false
			}
		}
	}
	return len(fields) > 0
}

// dropNoteLinks turns [text](note:id) into text, except in inline code.
func dropNoteLinks(line string) string {
	links := reNoteLink.FindAllStringSubmatchIndex(line, -1)
	if links == nil {
		return line
	}
	spans := codeSpans([]byte(line))
	inCode := func(i int) bool {
		for s, e := range spans {
			if i > s && i < e {
				return true
			}
		}
		return false
	}
	var b strings.Builder
	pos := 0
	for _, m := range links {
		if inCode(m[0]) {
			continue
		}
		b.WriteString(line[pos:m[0]])
		b.WriteString(line[m[2]:m[3]])
		pos = m[1]
	}
	b.WriteString(line[pos:])
	return b.String()
}

func imageIDs(text string) []string {
	ids := []string{}
	seen := map[string]bool{}
	for _, m := range reImageID.FindAllStringSubmatch(text, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			ids = append(ids, m[1])
		}
	}
	return ids
}
