package docs

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"
)

// These tests keep docs/ ready for r3v.so/docs, which is built from it:
// nav.json names every page, and every link and anchor works both here
// and on the website. docs/README.md explains the rules.

type navPage struct {
	Path    string `json:"path"`
	Slug    string `json:"slug"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
}

type navFile struct {
	Sections []struct {
		Title string    `json:"title"`
		Pages []navPage `json:"pages"`
	} `json:"sections"`
	Languages map[string]struct {
		Name     string    `json:"name"`
		Fallback string    `json:"fallback"`
		Pages    []navPage `json:"pages"`
	} `json:"languages"`
	External []string `json:"external"`
	Internal []string `json:"internal"`
}

// repoRoot is the repository's root, seen from this package's folder.
const repoRoot = ".."

func loadNav(t *testing.T) navFile {
	t.Helper()
	b, err := os.ReadFile("nav.json")
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	var n navFile
	if err := dec.Decode(&n); err != nil {
		t.Fatalf("nav.json: %v", err)
	}
	return n
}

// englishPages is the sections' pages, in order.
func (n navFile) englishPages() []navPage {
	var pages []navPage
	for _, s := range n.Sections {
		pages = append(pages, s.Pages...)
	}
	return pages
}

// allPages is every page of every language.
func (n navFile) allPages() []navPage {
	pages := n.englishPages()
	for _, code := range sortedKeys(n.Languages) {
		pages = append(pages, n.Languages[code].Pages...)
	}
	return pages
}

func (n navFile) isPage(p string) bool {
	return slices.ContainsFunc(n.allPages(), func(pg navPage) bool { return pg.Path == p })
}

func (n navFile) isInternal(p string) bool {
	for _, in := range n.Internal {
		if p == in || strings.HasSuffix(in, "/") && strings.HasPrefix(p, in) {
			return true
		}
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func readDoc(t *testing.T, repoPath string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(repoPath)))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

func exists(repoPath string) bool {
	_, err := os.Stat(filepath.Join(repoRoot, filepath.FromSlash(repoPath)))
	return err == nil
}

// prose is the text with fenced code blocks blanked out (lines kept, so
// line numbers stay right).
func prose(text string) string {
	lines := strings.Split(text, "\n")
	fenced := false
	for i, l := range lines {
		trimmed := strings.TrimSpace(l)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			fenced = !fenced
			lines[i] = ""
			continue
		}
		if fenced {
			lines[i] = ""
		}
	}
	return strings.Join(lines, "\n")
}

type heading struct {
	level int
	text  string
}

var headingRe = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*#*\s*$`)

func headings(text string) []heading {
	var hs []heading
	for _, l := range strings.Split(prose(text), "\n") {
		if m := headingRe.FindStringSubmatch(l); m != nil {
			hs = append(hs, heading{len(m[1]), m[2]})
		}
	}
	return hs
}

var linkInHeadingRe = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)

// anchor is GitHub's anchor for a heading: lower case, spaces as '-',
// punctuation dropped (letters, digits, '-' and '_' stay).
func anchor(h string) string {
	h = linkInHeadingRe.ReplaceAllString(h, "$1")
	var b strings.Builder
	for _, r := range strings.ToLower(h) {
		switch {
		case r == ' ':
			b.WriteRune('-')
		case r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.Is(unicode.Mn, r):
			b.WriteRune(r)
		}
	}
	return b.String()
}

// anchors are a page's anchors, numbered as GitHub numbers repeats.
func anchors(text string) map[string]bool {
	seen := map[string]int{}
	out := map[string]bool{}
	for _, h := range headings(text) {
		a := anchor(h.text)
		if n := seen[a]; n > 0 {
			out[fmt.Sprintf("%s-%d", a, n)] = true
		} else {
			out[a] = true
		}
		seen[a]++
	}
	return out
}

var (
	inlineCodeRe = regexp.MustCompile("`[^`]*`")
	linkRe       = regexp.MustCompile(`!?\[((?:[^\[\]]|\[[^\[\]]*\])*)\]\(([^()\s]+)(?:\s+"[^"]*")?\)`)
)

type link struct {
	text, target string
}

// links are a file's Markdown links, outside code.
func links(text string) []link {
	var out []link
	for _, m := range linkRe.FindAllStringSubmatch(inlineCodeRe.ReplaceAllString(prose(text), ""), -1) {
		out = append(out, link{strings.Join(strings.Fields(m[1]), " "), m[2]})
	}
	return out
}

// resolve turns a relative link in the file at from into a repository
// path and an anchor; ok is false for absolute URLs and for paths above
// the repository (GitHub's own pages, as ../../releases).
func resolve(from, target string) (p, frag string, ok bool) {
	if strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:") {
		return "", "", false
	}
	p, frag, _ = strings.Cut(target, "#")
	if p == "" {
		return from, frag, true
	}
	p = path.Clean(path.Join(path.Dir(from), p))
	if p == ".." || strings.HasPrefix(p, "../") {
		return "", "", false
	}
	return p, frag, true
}

func TestNavNamesEveryDoc(t *testing.T) {
	n := loadNav(t)
	if _, ok := n.Languages["en"]; !ok {
		t.Error(`nav.json: languages has no "en"`)
	}
	for code, lang := range n.Languages {
		if lang.Name == "" {
			t.Errorf("nav.json: language %s has no name", code)
		}
		if code == "en" {
			if len(lang.Pages) > 0 {
				t.Error("nav.json: en's pages are the sections; give it none of its own")
			}
			continue
		}
		if _, ok := n.Languages[lang.Fallback]; !ok {
			t.Errorf("nav.json: language %s falls back to %q, which isn't a language", code, lang.Fallback)
		}
	}

	en := map[string]bool{}
	for _, s := range n.Sections {
		if s.Title == "" || len(s.Pages) == 0 {
			t.Errorf("nav.json: a section needs a title and pages: %q", s.Title)
		}
	}
	for _, pg := range n.englishPages() {
		if en[pg.Slug] {
			t.Errorf("nav.json: slug %q twice", pg.Slug)
		}
		en[pg.Slug] = true
	}
	paths := map[string]bool{}
	for _, code := range sortedKeys(n.Languages) {
		for _, pg := range n.Languages[code].Pages {
			if !en[pg.Slug] {
				t.Errorf("nav.json: %s page %q has no English page", code, pg.Slug)
			}
		}
	}
	for _, pg := range n.allPages() {
		if pg.Path == "" || pg.Slug == "" || pg.Title == "" || pg.Summary == "" {
			t.Errorf("nav.json: page %+v needs path, slug, title and summary", pg)
		}
		if paths[pg.Path] {
			t.Errorf("nav.json: %s is two pages", pg.Path)
		}
		paths[pg.Path] = true
		if !strings.HasPrefix(pg.Path, "docs/") || !strings.HasSuffix(pg.Path, ".md") || !exists(pg.Path) {
			t.Errorf("nav.json: page %s isn't a .md file under docs/", pg.Path)
		}
		if n.isInternal(pg.Path) {
			t.Errorf("nav.json: %s is both a page and internal", pg.Path)
		}
	}
	for _, in := range n.Internal {
		if !exists(in) {
			t.Errorf("nav.json: internal %s doesn't exist", in)
		}
	}

	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
			return err
		}
		rp := "docs/" + filepath.ToSlash(p)
		if !n.isPage(rp) && !n.isInternal(rp) {
			t.Errorf("%s is in no section of nav.json: add it as a page, or to internal if it isn't for the website", rp)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestPagesStartWithTitleAndSummary(t *testing.T) {
	n := loadNav(t)
	for _, pg := range n.allPages() {
		lines := strings.Split(readDoc(t, pg.Path), "\n")
		if len(lines) < 4 || !strings.HasPrefix(lines[0], "# ") || lines[1] != "" {
			t.Errorf("%s: start with the title (# ...) and a blank line", pg.Path)
			continue
		}
		summary := lines[2]
		if summary == "" || strings.ContainsAny(summary[:1], "#-*|>`<0123456789") || lines[3] != "" {
			t.Errorf("%s: the title is followed by a one-line summary paragraph, got %q", pg.Path, summary)
			continue
		}
		if summary != pg.Summary {
			t.Errorf("%s: its summary and nav.json's differ:\n  page: %s\n  nav:  %s", pg.Path, summary, pg.Summary)
		}
	}
}

func TestLinksAndAnchors(t *testing.T) {
	n := loadNav(t)
	files := []string{"README.md", "README-cht.md", "docs/README.md"}
	for _, pg := range n.allPages() {
		files = append(files, pg.Path)
	}
	linkedExternal := map[string]bool{}
	anchorsOf := map[string]map[string]bool{}
	for _, f := range files {
		if !exists(f) {
			continue
		}
		public := n.isPage(f)
		for _, l := range links(readDoc(t, f)) {
			p, frag, ok := resolve(f, l.target)
			if !ok {
				continue
			}
			if !exists(p) {
				t.Errorf("%s: link %s: %s doesn't exist", f, l.target, p)
				continue
			}
			if public {
				if slices.Contains(n.External, p) {
					linkedExternal[p] = true
				} else if !n.isPage(p) {
					t.Errorf("%s: link %s: %s isn't on the website; link a page, or add it to external in nav.json", f, l.target, p)
				}
			}
			if frag == "" {
				continue
			}
			if !strings.HasSuffix(p, ".md") {
				t.Errorf("%s: link %s: an anchor into a file that isn't a page", f, l.target)
				continue
			}
			if anchorsOf[p] == nil {
				anchorsOf[p] = anchors(readDoc(t, p))
			}
			if !anchorsOf[p][frag] {
				t.Errorf("%s: link %s: %s has no heading #%s", f, l.target, p, frag)
			}
		}
	}
	for _, e := range n.External {
		switch {
		case !exists(e):
			t.Errorf("nav.json: external %s doesn't exist", e)
		case n.isPage(e):
			t.Errorf("nav.json: external %s is a page", e)
		case !linkedExternal[e]:
			t.Errorf("nav.json: external %s: no page links it any more; take it out", e)
		}
	}
}

func TestTranslationsKeepHeadings(t *testing.T) {
	n := loadNav(t)
	english := map[string]string{}
	for _, pg := range n.englishPages() {
		english[pg.Slug] = pg.Path
	}
	levels := func(hs []heading) []int {
		var out []int
		for _, h := range hs {
			out = append(out, h.level)
		}
		return out
	}
	for _, code := range sortedKeys(n.Languages) {
		for _, pg := range n.Languages[code].Pages {
			en, ok := english[pg.Slug]
			if !ok {
				continue
			}
			want, got := headings(readDoc(t, en)), headings(readDoc(t, pg.Path))
			if !slices.Equal(levels(want), levels(got)) {
				t.Errorf("%s: its headings don't follow %s's (%d against %d); translate the page as it is now",
					pg.Path, en, len(got), len(want))
			}
		}
	}
}

func TestReadmeFollowsNav(t *testing.T) {
	n := loadNav(t)
	text := readDoc(t, "docs/README.md")
	var h2 []string
	for _, h := range headings(text) {
		if h.level == 2 {
			h2 = append(h2, h.text)
		}
	}
	for i, s := range n.Sections {
		if i >= len(h2) || h2[i] != s.Title {
			t.Errorf("docs/README.md: section %d should be %q", i+1, s.Title)
		}
	}
	titles := map[string]string{}
	for _, pg := range n.allPages() {
		titles[pg.Path] = pg.Title
	}
	var order []string
	for _, l := range links(text) {
		p, _, ok := resolve("docs/README.md", l.target)
		title, page := titles[p]
		if !ok || !page {
			continue
		}
		if l.text != title {
			t.Errorf("docs/README.md: the link to %s says %q; nav.json's title is %q", p, l.text, title)
		}
		if !slices.Contains(order, p) {
			order = append(order, p)
		}
	}
	var want []string
	for _, pg := range n.allPages() {
		want = append(want, pg.Path)
	}
	var en []string
	for _, p := range order {
		if slices.ContainsFunc(n.englishPages(), func(pg navPage) bool { return pg.Path == p }) {
			en = append(en, p)
		}
	}
	var wantEn []string
	for _, pg := range n.englishPages() {
		wantEn = append(wantEn, pg.Path)
	}
	if !slices.Equal(en, wantEn) {
		t.Errorf("docs/README.md: the pages should be, in order: %v; it has %v", wantEn, en)
	}
	for _, p := range want {
		if !slices.Contains(order, p) {
			t.Errorf("docs/README.md: no link to %s", p)
		}
	}
}

func TestAnchor(t *testing.T) {
	for h, want := range map[string]string{
		"1. Install":                                "1-install",
		"Project rules (`.r3v.yaml`)":               "project-rules-r3vyaml",
		"What's different, and why":                 "whats-different-and-why",
		"Workspaces: several agents on one project": "workspaces-several-agents-on-one-project",
		"Code: hunk by hunk":                        "code-hunk-by-hunk",
		"Stable 與 Nightly":                          "stable-與-nightly",
		"[Good to know](#x)":                        "good-to-know",
	} {
		if got := anchor(h); got != want {
			t.Errorf("anchor(%q) = %q, want %q", h, got, want)
		}
	}
}
