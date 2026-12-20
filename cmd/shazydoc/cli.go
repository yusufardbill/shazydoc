package main

// The CLI bridge: pull a workspace's documents for one lens into a local
// folder, propose an edit from that folder, or compile an AI Context Pack.
// It talks to /api/ai/docs and /api/ai/proposals with a workspace AI token;
// the lens comes from the token, never from a flag, so --role only checks it.

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/yusufardbill/shazydoc/internal/aidocs"
	"github.com/yusufardbill/shazydoc/internal/core"
)

const cliUsage = `Usage:
  shazydoc pull    [--dir DIR] [--role LENS] [--force]
  shazydoc propose FILE.md --message TEXT [--dir DIR] [--base VERSION]
  shazydoc pack    [--role LENS] [--out FILE] [--include-drafts] [--no-header] [--reviewed]

Needs SHAZYDOC_URL (e.g. https://note.example.com) and SHAZYDOC_TOKEN, a
workspace AI token (Developer for propose; Developer or Read & Feedback for
pull and pack). The token decides the lens; --role only checks it.

pull writes one Markdown file per document into DIR (default shazydoc-docs,
inside the current folder) and keeps versions in DIR/.shazydoc.json. Files you
changed locally are left alone unless --force.
propose sends FILE (inside DIR) to the review queue against the version you
pulled, or --base. A person accepts or rejects it in the app.
pack prints the pack (or writes --out). It refuses to write when the scanner
finds something that looks like a secret, until you check it and add --reviewed.
`

const manifestName = ".shazydoc.json"

type cliDoc struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Version   int       `json:"version"`
	Status    string    `json:"status"`
	UpdatedAt time.Time `json:"updated_at"`
	Content   string    `json:"content_md"`
}

type manifest struct {
	Lens  string                   `json:"lens"`
	Scope string                   `json:"scope"`
	Files map[string]manifestEntry `json:"files"`
}

type manifestEntry struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
	SHA256  string `json:"sha256"`
}

type cli struct {
	base   string
	token  string
	client *http.Client
	stdout io.Writer
	stderr io.Writer
}

func cliCommand(cmd string, args []string, stdout, stderr io.Writer) int {
	for _, a := range args {
		if a == "-h" || a == "--help" || a == "help" {
			fmt.Fprint(stderr, cliUsage)
			return 2
		}
	}
	c, err := newCLI(os.Getenv("SHAZYDOC_URL"), os.Getenv("SHAZYDOC_TOKEN"), stdout, stderr)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	switch cmd {
	case "pull":
		return c.pull(args)
	case "propose":
		return c.propose(args)
	case "pack":
		return c.pack(args)
	}
	fmt.Fprint(stderr, cliUsage)
	return 2
}

func newCLI(base, token string, stdout, stderr io.Writer) (*cli, error) {
	u, err := url.Parse(strings.TrimRight(base, "/"))
	if base == "" || err != nil || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
		return nil, errors.New("SHAZYDOC_URL must be the server's address, e.g. https://note.example.com")
	}
	local := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return nil, errors.New("SHAZYDOC_URL must use https (http only for localhost)")
	}
	if token == "" {
		return nil, errors.New("SHAZYDOC_TOKEN is not set (create a workspace AI token in Account > AI access)")
	}
	return &cli{base: u.Scheme + "://" + u.Host, token: token, stdout: stdout, stderr: stderr,
		client: &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse // never send the token elsewhere
		}}}, nil
}

func (c *cli) call(method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("server: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return fmt.Errorf("server: %w", err)
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			return fmt.Errorf("server (%d): %s", resp.StatusCode, e.Error)
		}
		return fmt.Errorf("server answered %s", resp.Status)
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

type docsResponse struct {
	Scope string   `json:"scope"`
	Lens  string   `json:"lens"`
	Docs  []cliDoc `json:"docs"`
}

func (c *cli) fetchDocs(role string) (docsResponse, error) {
	var r docsResponse
	if err := c.call(http.MethodGet, "/api/ai/docs", nil, &r); err != nil {
		return r, err
	}
	if role != "" && role != r.Lens {
		lens := r.Lens
		if lens == "" {
			lens = "no"
		}
		return r, fmt.Errorf("this token is bound to the %s lens, not %q; the lens comes from the token", lens, role)
	}
	return r, nil
}

// openDir opens DIR as a root that can't be escaped with ../ or symlinks,
// and refuses a DIR outside the current folder.
func openDir(dir string, create bool) (*os.Root, string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, "", err
	}
	realCwd, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return nil, "", err
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, "", err
	}
	if create {
		if rel, err := filepath.Rel(cwd, abs); err != nil || !local(rel) {
			return nil, "", fmt.Errorf("%s is outside the current folder", dir)
		}
		if err := os.MkdirAll(abs, 0o755); err != nil {
			return nil, "", err
		}
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, "", err
	}
	if rel, err := filepath.Rel(realCwd, real); err != nil || !local(rel) {
		return nil, "", fmt.Errorf("%s is outside the current folder", dir)
	}
	root, err := os.OpenRoot(real)
	return root, real, err
}

func local(rel string) bool {
	return rel == "." || filepath.IsLocal(rel)
}

func readManifest(root *os.Root) manifest {
	m := manifest{Files: map[string]manifestEntry{}}
	if b, err := root.ReadFile(manifestName); err == nil {
		_ = json.Unmarshal(b, &m)
		if m.Files == nil {
			m.Files = map[string]manifestEntry{}
		}
	}
	return m
}

func writeManifest(root *os.Root, m manifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return root.WriteFile(manifestName, append(b, '\n'), 0o644)
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

// fileName is the local file for a document: a slug of its title plus the
// start of its id, so two documents never share a file.
func fileName(d cliDoc) string {
	s := strings.Trim(slugRe.ReplaceAllString(strings.ToLower(d.Title), "-"), "-")
	if len(s) > 60 {
		s = strings.TrimRight(s[:60], "-")
	}
	if s == "" {
		s = "untitled"
	}
	id := d.ID
	if len(id) > 8 {
		id = id[:8]
	}
	return s + "-" + slugRe.ReplaceAllString(strings.ToLower(id), "") + ".md"
}

func (c *cli) pull(args []string) int {
	fs := flag.NewFlagSet("pull", flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	dir := fs.String("dir", "shazydoc-docs", "folder for the documents, inside the current folder")
	role := fs.String("role", "", "check that the token's lens is this one")
	force := fs.Bool("force", false, "overwrite files you changed locally")
	if fs.Parse(args) != nil || fs.NArg() > 0 {
		fmt.Fprint(c.stderr, cliUsage)
		return 2
	}
	r, err := c.fetchDocs(*role)
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	root, _, err := openDir(*dir, true)
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	defer root.Close()
	old := readManifest(root)
	next := manifest{Lens: r.Lens, Scope: r.Scope, Files: map[string]manifestEntry{}}
	changedLocally := func(name string) bool {
		e, ok := old.Files[name]
		if !ok {
			_, err := root.Stat(name)
			return err == nil // a file we didn't write
		}
		b, err := root.ReadFile(name)
		return err == nil && sum(b) != e.SHA256
	}
	wrote, kept := 0, 0
	for _, d := range r.Docs {
		name := fileName(d)
		body := []byte(d.Content)
		if e, ok := old.Files[name]; ok && e.Version == d.Version && !changedLocally(name) {
			next.Files[name] = e
			continue
		}
		if changedLocally(name) && !*force {
			fmt.Fprintf(c.stderr, "kept %s: it has local changes (use --force to overwrite)\n", name)
			if e, ok := old.Files[name]; ok {
				next.Files[name] = e
			}
			kept++
			continue
		}
		if err := root.WriteFile(name, body, 0o644); err != nil {
			fmt.Fprintln(c.stderr, err)
			return 1
		}
		next.Files[name] = manifestEntry{ID: d.ID, Version: d.Version, SHA256: sum(body)}
		wrote++
	}
	removed := 0
	for name := range old.Files {
		if _, ok := next.Files[name]; ok {
			continue
		}
		if changedLocally(name) {
			fmt.Fprintf(c.stderr, "kept %s: no longer visible to this token, but it has local changes\n", name)
			continue
		}
		if root.Remove(name) == nil {
			removed++
		}
	}
	if err := writeManifest(root, next); err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	lens := r.Lens
	if lens == "" {
		lens = "none"
	}
	fmt.Fprintf(c.stdout, "%d documents for lens %s in %s: %d written, %d removed, %d kept with local changes.\n",
		len(r.Docs), lens, *dir, wrote, removed, kept)
	return 0
}

func (c *cli) propose(args []string) int {
	// The file may come before or after the flags.
	var file string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		file, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("propose", flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	dir := fs.String("dir", "shazydoc-docs", "the folder pull wrote")
	base := fs.Int("base", 0, "the version your edit starts from (default: the one you pulled)")
	message := fs.String("message", "", "what changed and why (required)")
	if fs.Parse(args) != nil {
		fmt.Fprint(c.stderr, cliUsage)
		return 2
	}
	if file == "" && fs.NArg() == 1 {
		file = fs.Arg(0)
	} else if fs.NArg() > 0 {
		fmt.Fprint(c.stderr, cliUsage)
		return 2
	}
	if file == "" || strings.TrimSpace(*message) == "" {
		fmt.Fprintln(c.stderr, "propose needs a file and --message")
		return 2
	}
	root, real, err := openDir(*dir, false)
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	defer root.Close()
	abs, err := filepath.Abs(file)
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	if r, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		abs = filepath.Join(r, filepath.Base(abs))
	}
	rel, err := filepath.Rel(real, abs)
	if err != nil || !filepath.IsLocal(rel) {
		fmt.Fprintf(c.stderr, "%s is not inside %s\n", file, *dir)
		return 1
	}
	// os.Root refuses ../ and symlinks that lead out of the folder.
	content, err := root.ReadFile(rel)
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	e, ok := readManifest(root).Files[filepath.ToSlash(rel)]
	if !ok {
		fmt.Fprintf(c.stderr, "%s isn't a pulled document; run shazydoc pull first\n", file)
		return 1
	}
	version := e.Version
	if *base > 0 {
		version = *base
	}
	var out struct {
		ID       string         `json:"id"`
		Findings []core.Finding `json:"findings"`
	}
	err = c.call(http.MethodPost, "/api/ai/proposals", map[string]any{"kind": "update", "note_id": e.ID,
		"base_version": version, "content_md": string(content), "message": *message}, &out)
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	fmt.Fprintf(c.stdout, "Sent to the review queue against version %d. A person accepts or rejects it in the app.\n", version)
	for _, f := range out.Findings {
		fmt.Fprintf(c.stdout, "  scanner: %s on line %d (%s); the reviewer has to check it\n", f.Label, f.Line, f.Excerpt)
	}
	return 0
}

func (c *cli) pack(args []string) int {
	fs := flag.NewFlagSet("pack", flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	role := fs.String("role", "", "check that the token's lens is this one")
	outFile := fs.String("out", "", "write the pack to this file (inside the current folder)")
	drafts := fs.Bool("include-drafts", false, "also include documents that aren't verified and AI-Safe")
	noHeader := fs.Bool("no-header", false, "leave out the instructions for the AI")
	reviewed := fs.Bool("reviewed", false, "I checked the scanner's findings")
	if fs.Parse(args) != nil || fs.NArg() > 0 {
		fmt.Fprint(c.stderr, cliUsage)
		return 2
	}
	r, err := c.fetchDocs(*role)
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	notes := make([]aidocs.PackNote, 0, len(r.Docs))
	for _, d := range r.Docs {
		notes = append(notes, aidocs.PackNote{ID: d.ID, Content: d.Content, UpdatedAt: d.UpdatedAt})
	}
	sort.SliceStable(notes, func(i, j int) bool { return notes[i].UpdatedAt.After(notes[j].UpdatedAt) })
	now := time.Now()
	p := core.Policy{Lens: r.Lens, VerifiedOnly: !*drafts, AISafeOnly: !*drafts, StrictRoles: true}
	docs := aidocs.SelectPack(notes, p, now)
	nonce := make([]byte, 8)
	if _, err := rand.Read(nonce); err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	text, est := aidocs.CompileText(docs, aidocs.PackOptions{Lens: r.Lens, Header: !*noHeader, Freshness: true,
		Nonce: hex.EncodeToString(nonce), Now: now})
	if findings := core.Scan(text); len(findings) > 0 && !*reviewed {
		fmt.Fprintln(c.stderr, "The scanner found text that looks like a secret:")
		for _, f := range findings {
			fmt.Fprintf(c.stderr, "  %s on line %d (%s)\n", f.Label, f.Line, f.Excerpt)
		}
		fmt.Fprintln(c.stderr, "Check it, remove it in the app if it's real, then run again with --reviewed.")
		return 1
	}
	fmt.Fprintf(c.stderr, "%d documents, %d characters, about %d tokens.\n", est.Docs, est.Chars, est.Tokens)
	if *outFile == "" {
		fmt.Fprint(c.stdout, text)
		return 0
	}
	root, _, err := openDir(".", false)
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	defer root.Close()
	cwd, _ := os.Getwd()
	abs, _ := filepath.Abs(*outFile)
	rel, err := filepath.Rel(cwd, abs)
	if err != nil || !filepath.IsLocal(rel) {
		fmt.Fprintf(c.stderr, "%s is outside the current folder\n", *outFile)
		return 1
	}
	if err := root.WriteFile(rel, []byte(text), 0o644); err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	return 0
}
