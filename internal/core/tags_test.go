package core

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

type vectors struct {
	TagCases []struct {
		Name  string   `json:"name"`
		Input string   `json:"input"`
		Tags  []string `json:"tags"`
	} `json:"tag_cases"`
	FrontmatterCases []struct {
		Name  string   `json:"name"`
		Input string   `json:"input"`
		Lines []string `json:"frontmatter_lines"`
		Body  string   `json:"body"`
	} `json:"frontmatter_cases"`
}

func loadVectors(t *testing.T) vectors {
	t.Helper()
	b, err := os.ReadFile("../../shared/test-vectors/tags.json")
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestTagVectors(t *testing.T) {
	v := loadVectors(t)
	if len(v.TagCases) == 0 {
		t.Fatal("no vectors")
	}
	for _, c := range v.TagCases {
		t.Run(c.Name, func(t *testing.T) {
			got := ExtractTags(c.Input)
			if !reflect.DeepEqual(got, c.Tags) {
				t.Fatalf("got %q want %q", got, c.Tags)
			}
		})
	}
}

func TestFrontmatterVectors(t *testing.T) {
	v := loadVectors(t)
	for _, c := range v.FrontmatterCases {
		t.Run(c.Name, func(t *testing.T) {
			lines, body := SplitFrontmatter(c.Input)
			if !reflect.DeepEqual(lines, c.Lines) {
				t.Fatalf("lines: got %q want %q", lines, c.Lines)
			}
			if body != c.Body {
				t.Fatalf("body: got %q want %q", body, c.Body)
			}
		})
	}
}

func TestTagLimit(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 150; i++ {
		b.WriteString(" #t")
		b.WriteString(strings.Repeat("x", i%5))
		b.WriteRune(rune('a' + i%26))
		b.WriteRune(rune('a' + i/26))
	}
	if n := len(ExtractTags(b.String())); n != MaxTags {
		t.Fatalf("got %d tags", n)
	}
}

func TestLongInputLinear(t *testing.T) {
	var b strings.Builder
	for i := 1; i < 2000; i++ { // backtick runs of distinct lengths
		b.WriteString(strings.Repeat("`", i%300+1))
		b.WriteString(" ")
	}
	text := strings.Repeat("#", 200000) + b.String() + strings.Repeat("#a", 50000)
	start := time.Now()
	ExtractTags(text)
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("too slow: %v", d)
	}
}
