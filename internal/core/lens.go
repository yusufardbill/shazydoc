package core

// Role Lens (Phase 2, docs/planning/phase-2.md P2.1): the YAML frontmatter contract from
// docs/architecture/stack.md §3B and `<!-- role:NAME-only -->` blocks. The same rules live in
// web/js/lens.js; both run against shared/test-vectors/lens.json.
//
// The frontmatter reader is a deliberately small, safe subset of YAML:
// `key: value` lines, inline `[a, b]` lists and `- item` block lists. No
// anchors, aliases, tags, nesting or custom types, so anchor bombs and type
// tricks have nothing to work on. Input size is already capped by
// SplitFrontmatter (200 lines); values and lists are capped here too.

import (
	"strconv"
	"strings"
	"time"
)

// Document statuses.
const (
	StatusDraft       = "draft"
	StatusNeedsReview = "needs_review"
	StatusVerified    = "verified"
	StatusDeprecated  = "deprecated"
)

const (
	maxMetaValue = 200
	maxRoles     = 20
	maxSlug      = 32
	// StaleAfterDays is how long a verification stays fresh.
	StaleAfterDays = 90
)

// Meta is what Phase 2 reads from a note's frontmatter.
type Meta struct {
	HasFrontmatter bool     `json:"has_frontmatter"`
	Status         string   `json:"status"` // always one of the four statuses; missing or unknown is draft
	Roles          []string `json:"roles"`  // lowercase role slugs; empty means every role
	AISafe         bool     `json:"ai_safe"`
	LastVerified   string   `json:"last_verified"` // YYYY-MM-DD or ""
}

// ValidSlug reports whether s is a role (lens) name: a lowercase letter, then
// up to 31 lowercase letters, digits, '_' or '-'.
func ValidSlug(s string) bool {
	if len(s) == 0 || len(s) > maxSlug || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func validKey(k string) bool {
	if k == "" || len(k) > 64 {
		return false
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || (i > 0 && (c >= '0' && c <= '9' || c == '-'))) {
			return false
		}
	}
	return true
}

// scalar unquotes a value and drops a trailing ` # comment` when unquoted.
func scalar(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
		return v[1 : len(v)-1]
	}
	if i := strings.Index(v, " #"); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	if strings.HasPrefix(v, "#") {
		return ""
	}
	return v
}

func inlineList(v string) []string {
	v = strings.TrimSpace(v)
	if i := strings.Index(v, "] #"); i >= 0 {
		v = v[:i+1]
	}
	if len(v) < 2 || v[0] != '[' || v[len(v)-1] != ']' {
		return nil
	}
	var out []string
	for _, part := range strings.Split(v[1:len(v)-1], ",") {
		if s := scalar(part); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func addRoles(dst []string, items []string) []string {
	for _, it := range items {
		r := strings.ToLower(strings.TrimSpace(it))
		if !ValidSlug(r) || len(dst) >= maxRoles {
			continue
		}
		dup := false
		for _, d := range dst {
			if d == r {
				dup = true
				break
			}
		}
		if !dup {
			dst = append(dst, r)
		}
	}
	return dst
}

// ValidDate reports whether s is a real calendar date in YYYY-MM-DD form.
func ValidDate(s string) bool {
	if len(s) != 10 {
		return false
	}
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}

// ParseMeta reads the Phase 2 fields from a note. When a key appears more
// than once, the last line wins.
func ParseMeta(text string) Meta {
	m := Meta{Status: StatusDraft, Roles: []string{}}
	lines, _ := SplitFrontmatter(text)
	if lines == nil {
		return m
	}
	m.HasFrontmatter = true
	listKey := ""
	var rolesBlock []string
	for _, raw := range lines {
		if len(raw) > 4*maxMetaValue {
			listKey = ""
			continue
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indented := raw[0] == ' ' || raw[0] == '\t'
		if strings.HasPrefix(trimmed, "- ") || trimmed == "-" {
			if listKey == "roles" {
				rolesBlock = append(rolesBlock, scalar(strings.TrimPrefix(trimmed, "-")))
			}
			continue
		}
		if indented {
			continue // nested maps are not part of the contract
		}
		i := strings.IndexByte(raw, ':')
		if i <= 0 {
			listKey = ""
			continue
		}
		key := strings.ToLower(raw[:i])
		if !validKey(raw[:i]) {
			listKey = ""
			continue
		}
		val := raw[i+1:]
		if val != "" && val[0] != ' ' && val[0] != '\t' {
			listKey = ""
			continue // "a:b" is not a key
		}
		val = strings.TrimSpace(val)
		listKey = ""
		switch key {
		case "status":
			s := strings.ToLower(scalar(val))
			switch s {
			case StatusDraft, StatusNeedsReview, StatusVerified, StatusDeprecated:
				m.Status = s
			default:
				m.Status = StatusDraft
			}
		case "roles":
			rolesBlock = nil
			m.Roles = []string{}
			if val == "" {
				listKey = "roles"
			} else if strings.HasPrefix(val, "[") {
				m.Roles = addRoles(m.Roles, inlineList(val))
			} else {
				m.Roles = addRoles(m.Roles, []string{scalar(val)})
			}
		case "ai_safe":
			m.AISafe = strings.ToLower(scalar(val)) == "true"
		case "last_verified":
			d := scalar(val)
			if ValidDate(d) {
				m.LastVerified = d
			} else {
				m.LastVerified = ""
			}
		}
	}
	if rolesBlock != nil {
		m.Roles = addRoles([]string{}, rolesBlock)
	}
	return m
}

// Policy decides which documents a reader sees.
type Policy struct {
	Lens         string // the reader's role; "" for none
	VerifiedOnly bool   // only status: verified
	AISafeOnly   bool   // only ai_safe: true
	// StrictRoles hides a document whose roles list doesn't name Lens (an
	// empty Lens matches no list). Without it, a roles list only restricts
	// readers that have a lens.
	StrictRoles bool
}

// Visible reports whether a document with meta passes the policy.
func Visible(m Meta, p Policy) bool {
	if p.VerifiedOnly && m.Status != StatusVerified {
		return false
	}
	if p.AISafeOnly && !m.AISafe {
		return false
	}
	if len(m.Roles) > 0 && (p.Lens != "" || p.StrictRoles) {
		for _, r := range m.Roles {
			if r == p.Lens && p.Lens != "" {
				return true
			}
		}
		return false
	}
	return true
}

// NotPublic says why a workspace note may not be public (a share link, an
// article), "" when it may: only a verified note that isn't limited to some
// roles.
func NotPublic(content string) string {
	m := ParseMeta(content)
	switch {
	case !Visible(m, Policy{VerifiedOnly: true}):
		return "the note isn't verified"
	case !Visible(m, Policy{StrictRoles: true}):
		return "the note is limited to some roles"
	}
	return ""
}

// IsRoleMarker reports whether line is a role block marker in its official,
// whole-line form.
func IsRoleMarker(line string) bool {
	t := strings.TrimSpace(line)
	if !strings.HasPrefix(t, "<!--") || !strings.HasSuffix(t, "-->") || len(t) < 7 {
		return false
	}
	inner := strings.TrimPrefix(strings.TrimSpace(t[4:len(t)-3]), "/")
	return strings.HasPrefix(inner, "role:") && strings.HasSuffix(inner, "-only") &&
		len(inner) > len("role:-only") && ValidSlug(strings.ToLower(inner[len("role:"):len(inner)-len("-only")]))
}

// placeholder is the line that stands for a hidden block in a lens view
// that can be edited and merged back (MergeLensView).
func placeholder(n int) string { return "<!-- shazydoc:hidden-block " + strconv.Itoa(n) + " -->" }

func placeholderIndex(line string) (int, bool) {
	t := strings.TrimSpace(line)
	const pre, suf = "<!-- shazydoc:hidden-block ", " -->"
	if !strings.HasPrefix(t, pre) || !strings.HasSuffix(t, suf) {
		return 0, false
	}
	digits := t[len(pre) : len(t)-len(suf)]
	if digits == "" || strings.Trim(digits, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(digits)
	if err != nil || n < 1 || n > 10000 {
		return 0, false
	}
	return n, true
}

// parseRole reads the inside of a comment as a role marker. It is lenient on
// purpose: a near miss (spacing, case, "roles", no colon, no "-only") that was
// ignored would show the block to everyone. A name that is not a valid slug
// is still returned; it matches no lens.
func parseRole(inner string) (name string, open, ok bool) {
	s := strings.ToLower(strings.TrimSpace(inner))
	open = true
	if strings.HasPrefix(s, "/") {
		open = false
		s = strings.TrimSpace(s[1:])
	}
	if !strings.HasPrefix(s, "role") {
		return "", false, false
	}
	s = strings.TrimPrefix(s[len("role"):], "s")
	rest := strings.TrimSpace(s)
	colon := strings.HasPrefix(rest, ":") || strings.HasPrefix(rest, "=")
	if colon {
		rest = strings.TrimSpace(rest[1:])
	} else if s == "" || !strings.ContainsAny(s[:1], " \t-_") {
		return "", false, false
	}
	name = rest
	only := false
	if v, cut := strings.CutSuffix(rest, "only"); cut {
		t := strings.TrimRight(v, " \t-_")
		if only = t != v || v == ""; only {
			name = t
		}
	}
	// Without "only" (or the colon), several words are a normal comment.
	if !only || !colon {
		for _, part := range strings.Split(name, ",") {
			if strings.ContainsAny(strings.TrimSpace(part), " \t") {
				return "", false, false
			}
		}
	}
	return name, open, only || colon
}

type roleBlock struct {
	name string
	in   *fence // the fenced code block the marker sits in, or nil
}

// roleWalk tracks the open role blocks while reading a note line by line.
// Everything that filters by role uses it, so they always agree.
//
// When in doubt it hides. An opening marker counts anywhere in a line and even
// inside fenced code, because a fence someone forgot to close must not turn
// the blocks after it into visible text. Only inline code is exempt. A closing
// marker inside fenced code closes a block only if it was opened in that same
// fence.
type roleWalk struct {
	stack []roleBlock
	fence *fence
}

// step reads one line and calls seen with the state before it and after each
// marker in it.
func (w *roleWalk) step(line string, seen func()) {
	seen()
	if at := strings.Index(line, "<!--"); at >= 0 {
		var spans map[int]int
		if strings.IndexByte(line, '`') >= 0 {
			spans = codeSpans([]byte(line))
		}
		for i := 0; i < len(line); {
			if line[i] == '`' {
				if end, ok := spans[i]; ok {
					i = end
					continue
				}
				for i < len(line) && line[i] == '`' {
					i++
				}
				continue
			}
			if !strings.HasPrefix(line[i:], "<!--") {
				i++
				continue
			}
			i += len("<!--")
			inner := line[i:]
			if end := strings.IndexAny(inner, "<>"); end >= 0 {
				inner = inner[:end]
			}
			if name, open, ok := parseRole(strings.TrimRight(inner, " \t-")); ok {
				w.mark(name, open)
				seen()
			}
		}
	}
	w.fence = nextFence(w.fence, line)
}

func (w *roleWalk) mark(name string, open bool) {
	if open {
		w.stack = append(w.stack, roleBlock{name, w.fence})
		return
	}
	for i := len(w.stack) - 1; i >= 0; i-- {
		if b := w.stack[i]; b.name == name && (w.fence == nil || b.in == w.fence) {
			w.stack = w.stack[:i]
			return
		}
	}
}

func (w *roleWalk) visible(lens string) bool {
	for _, b := range w.stack {
		if b.name != lens || lens == "" {
			return false
		}
	}
	return true
}

// lensLines splits body lines into visible lines and hidden regions. Every
// line lands in exactly one of them, so the split can be reversed. A line is
// hidden when any part of it is; a block left open hides the rest of the note.
func lensLines(body, lens string, emit func(line string), hidden func(region []string)) {
	var w roleWalk
	var region []string
	for _, line := range strings.Split(body, "\n") {
		hide := false
		w.step(strings.TrimSuffix(line, "\r"), func() { hide = hide || !w.visible(lens) })
		if !hide {
			emit(line)
			continue
		}
		region = append(region, line)
		if w.visible(lens) {
			hidden(region)
			region = nil
		}
	}
	if region != nil {
		hidden(region)
	}
}

// joinFront puts the frontmatter (as written) back in front of a body.
func frontOf(text string) (front, body string) {
	lines, b := SplitFrontmatter(text)
	if lines == nil {
		return "", text
	}
	return text[:len(text)-len(b)], b
}

// SetStatus rewrites the status line of a note's frontmatter (the last one,
// which is the one ParseMeta reads), keeping everything else as written. A
// note without frontmatter or without a status line comes back unchanged.
func SetStatus(text, status string) string {
	front, body := frontOf(text)
	if front == "" {
		return text
	}
	lines := strings.Split(front, "\n")
	at := -1
	for i := 1; i < len(lines); i++ {
		raw := strings.TrimSuffix(lines[i], "\r")
		if raw == "" || raw[0] == ' ' || raw[0] == '\t' {
			continue
		}
		j := strings.IndexByte(raw, ':')
		if j > 0 && strings.EqualFold(raw[:j], "status") && (j+1 == len(raw) || raw[j+1] == ' ' || raw[j+1] == '\t') {
			at = i
		}
	}
	if at < 0 {
		return text
	}
	cr := ""
	if strings.HasSuffix(lines[at], "\r") {
		cr = "\r"
	}
	lines[at] = "status: " + status + cr
	return strings.Join(lines, "\n") + body
}

// FilterLens returns the note as a reader with lens sees it: the frontmatter
// as written, then the body without role blocks for other roles.
func FilterLens(text, lens string) string {
	front, body := frontOf(text)
	var out []string
	lensLines(body, lens, func(l string) { out = append(out, l) }, func([]string) {})
	return front + strings.Join(out, "\n")
}

// LensView is FilterLens with one placeholder line per hidden block, for
// views that may be edited and merged back with MergeLensView.
func LensView(text, lens string) string {
	front, body := frontOf(text)
	var out []string
	n := 0
	lensLines(body, lens, func(l string) { out = append(out, l) }, func([]string) {
		n++
		out = append(out, placeholder(n))
	})
	return front + strings.Join(out, "\n")
}

// MergeError explains why an edited lens view can't be merged.
type MergeError string

func (e MergeError) Error() string { return string(e) }

// MergeLensView puts the hidden blocks of base back into an edited lens view.
// Every placeholder must appear exactly once; they may move.
func MergeLensView(base, edited, lens string) (string, error) {
	_, body := frontOf(base)
	var regions [][]string
	lensLines(body, lens, func(string) {}, func(r []string) { regions = append(regions, r) })
	lines := strings.Split(edited, "\n")
	seen := make([]bool, len(regions))
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		n, ok := placeholderIndex(l)
		if !ok {
			out = append(out, l)
			continue
		}
		if n > len(regions) || seen[n-1] {
			return "", MergeError("Keep each hidden-block placeholder exactly once, as it was.")
		}
		seen[n-1] = true
		out = append(out, regions[n-1]...)
	}
	for _, s := range seen {
		if !s {
			return "", MergeError("A hidden-block placeholder is missing. Keep every placeholder line as it was.")
		}
	}
	return strings.Join(out, "\n"), nil
}

// Body returns the note without its frontmatter.
func Body(text string) string {
	_, b := frontOf(text)
	return b
}

// StripForeignComments removes HTML comments outside fenced code, except
// whole-line role block markers, so hidden instructions can't ride along
// into an AI context (docs/architecture/security-baseline.md §2). A line left empty by the removal is
// dropped. An unclosed `<!--` is left as text.
func StripForeignComments(text string) string {
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	var open *fence
	var pending []string // lines since an unclosed "<!--", first one already cleaned
	prefix := ""         // cleaned text before that "<!--"
	for _, line := range lines {
		bare := strings.TrimSuffix(line, "\r")
		rest := line
		changed := false
		var b strings.Builder
		if pending != nil {
			end := strings.Index(line, "-->")
			if end == -1 {
				pending = append(pending, line)
				continue
			}
			b.WriteString(prefix)
			rest = line[end+3:]
			pending, prefix, changed = nil, "", true
		} else {
			was := open
			if open = nextFence(open, bare); was != open {
				out = append(out, line)
				continue
			}
			if open != nil || IsRoleMarker(bare) {
				out = append(out, line)
				continue
			}
		}
		for {
			start := strings.Index(rest, "<!--")
			if start == -1 {
				b.WriteString(rest)
				break
			}
			b.WriteString(rest[:start])
			changed = true
			end := strings.Index(rest[start+4:], "-->")
			if end == -1 {
				prefix = b.String()
				pending = []string{prefix + rest[start:]}
				break
			}
			rest = rest[start+4+end+3:]
		}
		if pending != nil {
			continue
		}
		s := b.String()
		if changed && strings.TrimSpace(s) == "" {
			continue
		}
		out = append(out, s)
	}
	out = append(out, pending...)
	return strings.Join(out, "\n")
}

// Stale reports whether a verified document needs re-verification, and why.
// updated is when the note last changed; dates are compared in UTC.
func Stale(m Meta, updated, now time.Time) (bool, string) {
	if m.Status != StatusVerified {
		return false, ""
	}
	if m.LastVerified == "" {
		return true, "No last_verified date."
	}
	lv, _ := time.Parse("2006-01-02", m.LastVerified)
	if now.UTC().Sub(lv) > StaleAfterDays*24*time.Hour {
		return true, "Not re-verified in over 90 days."
	}
	if updated.UTC().Format("2006-01-02") > m.LastVerified {
		return true, "Changed after it was last verified."
	}
	return false, ""
}

// HiddenChar is an invisible or direction-changing character in text.
type HiddenChar struct {
	Line int    `json:"line"` // 1-based
	Code string `json:"code"` // e.g. U+200B
}

// IsHiddenRune reports characters that can hide or reorder text: zero-width
// characters, bidi controls, the BOM, soft hyphens and Unicode tag
// characters.
func IsHiddenRune(r rune) bool {
	switch {
	case r >= 0x200B && r <= 0x200F, r >= 0x202A && r <= 0x202E, r >= 0x2060 && r <= 0x2064,
		r >= 0x2066 && r <= 0x2069, r == 0xFEFF, r == 0x00AD, r == 0x180E, r == 0x061C,
		r >= 0xE0000 && r <= 0xE007F:
		return true
	}
	return false
}

// HiddenChars lists the hidden characters in text (at most 200).
func HiddenChars(text string) []HiddenChar {
	out := []HiddenChar{}
	line := 1
	for _, r := range text {
		if r == '\n' {
			line++
			continue
		}
		if IsHiddenRune(r) {
			out = append(out, HiddenChar{Line: line, Code: "U+" + strings.ToUpper(strconv.FormatInt(int64(r), 16))})
			if len(out) >= 200 {
				break
			}
		}
	}
	for i := range out {
		if c := out[i].Code; len(c) < 6 {
			out[i].Code = "U+" + strings.Repeat("0", 6-len(c)) + c[2:]
		}
	}
	return out
}
