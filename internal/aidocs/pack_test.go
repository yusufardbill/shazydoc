package aidocs

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yusufardbill/shazydoc/internal/core"
)

const packVectors = "../../shared/test-vectors/pack.json"

type packCase struct {
	Name         string     `json:"name"`
	Title        string     `json:"title"`
	Lens         string     `json:"lens"`
	VerifiedOnly bool       `json:"verified_only"`
	AISafeOnly   bool       `json:"ai_safe_only"`
	Header       bool       `json:"header"`
	Freshness    bool       `json:"freshness"`
	Nonce        string     `json:"nonce"`
	Now          time.Time  `json:"now"`
	Notes        []PackNote `json:"notes"`
	Text         string     `json:"text"`
	Estimate     Estimate   `json:"estimate"`
}

// The pack format is shared with web/js/pack.js. Set UPDATE_VECTORS=1 to
// rewrite the expected text after a deliberate format change.
func TestPackVectors(t *testing.T) {
	raw, err := os.ReadFile(packVectors)
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Cases []packCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	for i, c := range v.Cases {
		p := core.Policy{Lens: c.Lens, VerifiedOnly: c.VerifiedOnly, AISafeOnly: c.AISafeOnly}
		text, est := CompileText(SelectPack(c.Notes, p, c.Now), PackOptions{Title: c.Title, Lens: c.Lens, Header: c.Header,
			Freshness: c.Freshness, Nonce: c.Nonce, Now: c.Now})
		if os.Getenv("UPDATE_VECTORS") == "1" {
			v.Cases[i].Text, v.Cases[i].Estimate = text, est
			continue
		}
		if text != c.Text || est != c.Estimate {
			t.Errorf("%s:\n got %q %+v\nwant %q %+v", c.Name, text, est, c.Text, c.Estimate)
		}
		if strings.Contains(text, "DB password") {
			t.Errorf("%s: backend block leaked", c.Name)
		}
	}
	if os.Getenv("UPDATE_VECTORS") == "1" {
		b, _ := json.MarshalIndent(v, "", "  ")
		if err := os.WriteFile(packVectors, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
