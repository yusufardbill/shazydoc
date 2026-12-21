package notesync

import (
	"testing"
	"time"
)

// Pentest SY-03..05: a pushed version near int4's top must be refused, not
// stored, so the note stays editable.
func TestValidateRejectsHugeVersions(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct{ v, base int }{{MaxVersion + 1, 0}, {2147483647, 0}, {1, 1 << 31}, {1 << 40, 0}} {
		c := Change{Note: Note{ID: "note-0001", Version: tc.v, UpdatedAt: Time{now}}, BaseVersion: tc.base}
		if msg := validate(&c, Scope{}, now); msg != "invalid version" {
			t.Errorf("version %d base %d: got %q", tc.v, tc.base, msg)
		}
	}
	c := Change{Note: Note{ID: "note-0001", Version: MaxVersion, UpdatedAt: Time{now}}}
	if msg := validate(&c, Scope{}, now); msg != "" {
		t.Errorf("MaxVersion refused: %q", msg)
	}
}
