package core

import (
	"reflect"
	"strings"
	"testing"
)

func TestArticleOf(t *testing.T) {
	img, hidden := strings.Repeat("a", 64), strings.Repeat("b", 64)
	a := ArticleOf("---\nowner: internal\n---\n#blog #Work/AI\n\n# My *first* post\n\n" +
		"Intro with [a plan](note:abcd-1234) and #inline tag.\n\n" +
		"<!-- secret todo -->\n" +
		"![shot](img:" + img + ")\n\n" +
		"<!-- role:backend-only -->\nprivate ![x](img:" + hidden + ")\n<!-- /role:backend-only -->\n\n" +
		"`[code](note:abcd-1234)`\n\n" +
		"```md\n#blog\n[a plan](note:abcd-1234)\n```\n\n#blog\n")
	if a.Title != "My first post" || !strings.HasPrefix(a.Snippet, "Intro with a plan") {
		t.Errorf("title %q, snippet %q", a.Title, a.Snippet)
	}
	want := "Intro with a plan and #inline tag.\n\n![shot](img:" + img + ")\n\n\n`[code](note:abcd-1234)`\n\n" +
		"```md\n#blog\n[a plan](note:abcd-1234)\n```"
	if a.Body != want {
		t.Errorf("body:\n%q\nwant\n%q", a.Body, want)
	}
	if !reflect.DeepEqual(a.Tags, []string{"blog", "work/ai", "inline"}) {
		t.Errorf("tags %v", a.Tags)
	}
	if !reflect.DeepEqual(a.Images, []string{img}) {
		t.Errorf("images %v", a.Images)
	}
}

func TestArticleOfTitleStaysWhenNotAHeading(t *testing.T) {
	for _, c := range []struct{ in, title, body string }{
		{"Just a line\n\nMore", "Just a line", "Just a line\n\nMore"},
		{"## Section\n\nMore", "Section", "## Section\n\nMore"},
		{"# Only a title", "Only a title", ""},
		{"# Windows\r\n\r\nText\r\n", "Windows", "Text"},
		{"# Colors\n\n#ff0000", "Colors", "#ff0000"},
		{"", "", ""},
	} {
		if a := ArticleOf(c.in); a.Title != c.title || a.Body != c.body {
			t.Errorf("%q: got %q, %q", c.in, a.Title, a.Body)
		}
	}
}
