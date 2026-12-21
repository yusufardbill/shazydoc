package core

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

type lensVectors struct {
	MetaCases []struct {
		Name  string `json:"name"`
		Input string `json:"input"`
		Meta  Meta   `json:"meta"`
	} `json:"meta_cases"`
	LensCases []struct {
		Name   string `json:"name"`
		Input  string `json:"input"`
		Lens   string `json:"lens"`
		Output string `json:"output"`
		View   string `json:"view"`
	} `json:"lens_cases"`
	VisibleCases []struct {
		Name   string `json:"name"`
		Meta   string `json:"meta"`
		Policy struct {
			Lens         string `json:"lens"`
			VerifiedOnly bool   `json:"verified_only"`
			AISafeOnly   bool   `json:"ai_safe_only"`
			StrictRoles  bool   `json:"strict_roles"`
		} `json:"policy"`
		Visible bool `json:"visible"`
	} `json:"visible_cases"`
	StripCases []struct {
		Name   string `json:"name"`
		Input  string `json:"input"`
		Output string `json:"output"`
	} `json:"strip_cases"`
	HiddenCases []struct {
		Name   string       `json:"name"`
		Input  string       `json:"input"`
		Hidden []HiddenChar `json:"hidden"`
	} `json:"hidden_cases"`
	DeriveCases []struct {
		Name    string `json:"name"`
		Input   string `json:"input"`
		Title   string `json:"title"`
		Snippet string `json:"snippet"`
	} `json:"derive_cases"`
	PlaceholderCases []struct {
		Name   string `json:"name"`
		Base   string `json:"base"`
		Edit   string `json:"edit"`
		Lens   string `json:"lens"`
		Merged string `json:"merged"`
		Error  bool   `json:"error"`
	} `json:"placeholder_cases"`
	StaleCases []struct {
		Name      string    `json:"name"`
		Meta      string    `json:"meta"`
		UpdatedAt time.Time `json:"updated_at"`
		Now       time.Time `json:"now"`
		Stale     bool      `json:"stale"`
		Reason    string    `json:"reason"`
	} `json:"stale_cases"`
}

func readJSON(t *testing.T, name string, v any) {
	t.Helper()
	b, err := os.ReadFile("../../shared/test-vectors/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

func TestLensVectors(t *testing.T) {
	var v lensVectors
	readJSON(t, "lens.json", &v)
	for _, c := range v.MetaCases {
		if got := ParseMeta(c.Input); !reflect.DeepEqual(got, c.Meta) {
			t.Errorf("meta %q: got %+v want %+v", c.Name, got, c.Meta)
		}
	}
	for _, c := range v.LensCases {
		if got := FilterLens(c.Input, c.Lens); got != c.Output {
			t.Errorf("lens %q: got %q want %q", c.Name, got, c.Output)
		}
		if got := LensView(c.Input, c.Lens); got != c.View {
			t.Errorf("view %q: got %q want %q", c.Name, got, c.View)
		}
		// A lens view merged back unchanged must give the original back.
		if got, err := MergeLensView(c.Input, c.View, c.Lens); err != nil || got != c.Input {
			t.Errorf("roundtrip %q: got %q err %v", c.Name, got, err)
		}
	}
	for _, c := range v.VisibleCases {
		p := Policy{Lens: c.Policy.Lens, VerifiedOnly: c.Policy.VerifiedOnly, AISafeOnly: c.Policy.AISafeOnly, StrictRoles: c.Policy.StrictRoles}
		if got := Visible(ParseMeta(c.Meta), p); got != c.Visible {
			t.Errorf("visible %q: got %v", c.Name, got)
		}
	}
	for _, c := range v.StripCases {
		if got := StripForeignComments(c.Input); got != c.Output {
			t.Errorf("strip %q: got %q want %q", c.Name, got, c.Output)
		}
	}
	for _, c := range v.HiddenCases {
		got := HiddenChars(c.Input)
		if len(got) == 0 && len(c.Hidden) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, c.Hidden) {
			t.Errorf("hidden %q: got %+v want %+v", c.Name, got, c.Hidden)
		}
	}
	for _, c := range v.DeriveCases {
		title, snippet := DeriveMeta(c.Input)
		if title != c.Title || snippet != c.Snippet {
			t.Errorf("derive %q: got %q / %q", c.Name, title, snippet)
		}
	}
	for _, c := range v.PlaceholderCases {
		got, err := MergeLensView(c.Base, c.Edit, c.Lens)
		if c.Error != (err != nil) || (!c.Error && got != c.Merged) {
			t.Errorf("merge %q: got %q err %v", c.Name, got, err)
		}
	}
	for _, c := range v.StaleCases {
		stale, reason := Stale(ParseMeta(c.Meta), c.UpdatedAt, c.Now)
		if stale != c.Stale || reason != c.Reason {
			t.Errorf("stale %q: got %v %q", c.Name, stale, reason)
		}
	}
}

func TestScanVectors(t *testing.T) {
	var v struct {
		ScanCases []struct {
			Name     string   `json:"name"`
			Parts    []string `json:"parts"`
			Findings []struct {
				Rule        string `json:"rule"`
				Line        int    `json:"line"`
				Excerpt     string `json:"excerpt"`
				Fingerprint string `json:"fingerprint"`
			} `json:"findings"`
		} `json:"scan_cases"`
	}
	readJSON(t, "scan.json", &v)
	for _, c := range v.ScanCases {
		got := Scan(strings.Join(c.Parts, ""))
		if len(got) != len(c.Findings) {
			t.Errorf("scan %q: got %d findings %+v, want %d", c.Name, len(got), got, len(c.Findings))
			continue
		}
		for i, f := range c.Findings {
			g := got[i]
			if g.Rule != f.Rule || g.Line != f.Line || g.Excerpt != f.Excerpt || g.Fingerprint != f.Fingerprint {
				t.Errorf("scan %q #%d: got %+v want %+v", c.Name, i, g, f)
			}
		}
	}
}

func TestLensNeverLeaksOtherRoles(t *testing.T) {
	doc := "a\n<!-- role:backend-only -->\nDB pw\n<!-- /role:backend-only -->\n<!-- role:marketing-only -->\nm\n<!-- /role:marketing-only -->"
	if got := FilterLens(doc, "marketing"); strings.Contains(got, "DB pw") {
		t.Fatalf("leaked: %q", got)
	}
	if got := LensView(doc, ""); strings.Contains(got, "DB pw") || strings.Contains(got, "\nm\n") {
		t.Fatalf("leaked: %q", got)
	}
}

func TestSetStatus(t *testing.T) {
	cases := []struct{ in, want string }{
		{"---\nstatus: verified\nlast_verified: 2026-12-01\n---\n# A\nstatus: verified\n", "---\nstatus: draft\nlast_verified: 2026-12-01\n---\n# A\nstatus: verified\n"},
		{"---\r\nStatus: verified\r\nstatus: verified # last wins\r\n---\r\nbody", "---\r\nStatus: verified\r\nstatus: draft\r\n---\r\nbody"},
		{"---\nroles: [a]\n---\nno status", "---\nroles: [a]\n---\nno status"},
		{"# No frontmatter\nstatus: verified", "# No frontmatter\nstatus: verified"},
		{"---\nstatus:verified\n  status: verified\n---\n", "---\nstatus:verified\n  status: verified\n---\n"},
	}
	for _, c := range cases {
		got := SetStatus(c.in, StatusDraft)
		if got != c.want {
			t.Errorf("SetStatus(%q) = %q, want %q", c.in, got, c.want)
		}
		if ParseMeta(c.in).Status == StatusVerified && ParseMeta(got).Status != StatusDraft {
			t.Errorf("SetStatus(%q) still reads %q", c.in, ParseMeta(got).Status)
		}
	}
}
