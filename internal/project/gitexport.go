package project

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/nonlabhq/r3v/internal/manifest"
	"github.com/nonlabhq/r3v/internal/store"
)

// A project's history as a Git repository (docs/design/git-export.md): its
// versions as commits, its branches as branches, its milestones as tags,
// written with the user's git (fast-import). Run again on the same folder,
// it adds what is new and never changes what it wrote.

// GitExport: exporting as a Git repository is on the Nightly channel while
// it's new (gitexport_nightly.go).
var GitExport = false

// ErrGitExportNotInBuild: this build doesn't export Git repositories.
var ErrGitExportNotInBuild = errors.New("exporting as a Git repository is on R3V's Nightly channel while it's new (Settings → Updates)")

// ErrNoGit: git isn't installed.
var ErrNoGit = errors.New("git isn't installed (or not on PATH): install it from git-scm.com, then export again")

// Large files: in Git LFS (the default), in Git, or left out.
const (
	LargeLFS   = "lfs"
	LargeInGit = "git"
	LargeLeave = "leave"
)

// GitExportOptions say how a project is exported. A folder keeps the
// options it was made with: going on with others is refused.
type GitExportOptions struct {
	Full     bool     // every version a commit (else an agent's runs in one step are one)
	Archived bool     // archived branches too (refs/archive/<key>)
	Branches []string // only these branches' keys (none: all)
	Line     string   // only this branch's line: its first parents, a merge one commit (none: every branch)
	Large    string   // LargeLFS (""), LargeInGit, LargeLeave
	LargeAt  int64    // what is large (0: 50 MB)
	Now      time.Time
}

// GitExportResult is what an export did.
type GitExportResult struct {
	Folder   string `json:"folder"`
	First    bool   `json:"first"`    // the folder was made now
	Commits  int    `json:"commits"`  // written now
	Versions int    `json:"versions"` // the versions they hold
	Waiting  int    `json:"waiting"`  // versions of steps still going on: written once those are over
	Branches int    `json:"branches"` // branches (and archived ones) pointed at
	Tags     int    `json:"tags"`     // milestones written now
	InLFS    int    `json:"in_lfs"`   // files put in Git LFS now
	LeftOut  int    `json:"left_out"` // large files left out now
	Bytes    int64  `json:"bytes"`    // content written now (each file once)
	// Downloaded: content that wasn't on this computer, got from the team
	// for it.
	Downloaded int64 `json:"downloaded"`
}

// The default size from which a file is large.
const gitLargeAt = 50 << 20

// A step is over when nothing came of it for this long (or something else
// followed it on its branch).
const gitStepOver = 30 * time.Minute

// gitRecord is what a folder keeps of its exports (.git/r3v-export.json):
// the options, each version written (its commit), the versions a commit
// holds with it, each content written (its blob, its LFS object, or left
// out), the milestones written.
type gitRecord struct {
	Format   int                  `json:"format"`
	Project  string               `json:"project"`
	Full     bool                 `json:"full"`
	Archived bool                 `json:"archived"`
	Branches []string             `json:"branches,omitempty"`
	Line     string               `json:"line,omitempty"`
	Large    string               `json:"large"`
	LargeAt  int64                `json:"large_at"`
	Commits  map[string]string    `json:"commits"` // version -> commit
	Held     map[string]string    `json:"held"`    // version held in another's commit -> that version
	Contents map[string]gitStored `json:"contents"`
	Tags     map[string]string    `json:"tags"` // tag -> version
	Notes    string               `json:"notes,omitempty"`
}

type gitStored struct {
	Blob string `json:"blob,omitempty"` // the blob in Git (a pointer's, for LFS)
	LFS  bool   `json:"lfs,omitempty"`
	Left bool   `json:"left,omitempty"` // left out (large)
}

const gitRecordFile = "r3v-export.json"

// ExportGit writes the project's history into the Git repository in dir:
// made there when dir doesn't exist or is empty, else one an export made
// before (it goes on). Only dir is written.
func (r *Repo) ExportGit(dir string, o GitExportOptions) (*GitExportResult, error) {
	if !GitExport {
		return nil, ErrGitExportNotInBuild
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return nil, ErrNoGit
	}
	if o.Large == "" {
		o.Large = LargeLFS
	}
	if o.LargeAt <= 0 {
		o.LargeAt = gitLargeAt
	}
	if o.Now.IsZero() {
		o.Now = time.Now()
	}
	sort.Strings(o.Branches)
	res := &GitExportResult{Folder: dir}
	rec, err := openGitFolder(git, dir, r.Config.ProjectID, o, res)
	if err != nil {
		return nil, err
	}
	h, err := r.History(o.Archived)
	if err != nil {
		return nil, err
	}
	x := &gitExport{r: r, git: git, dir: dir, o: o, rec: rec, res: res, names: r.MemberNames()}
	if err := x.plan(h); err != nil {
		return nil, err
	}
	if err := x.write(); err != nil {
		return nil, err
	}
	if res.First {
		x.checkout()
	}
	return res, nil
}

// openGitFolder makes dir a Git repository, or reads what an export kept
// there; one with other options, of another project, or not an export's,
// is refused.
func openGitFolder(git, dir, project string, o GitExportOptions, res *GitExportResult) (*gitRecord, error) {
	fresh := &gitRecord{Format: 1, Project: project, Full: o.Full, Archived: o.Archived, Branches: o.Branches, Line: o.Line,
		Large: o.Large, LargeAt: o.LargeAt, Commits: map[string]string{}, Held: map[string]string{},
		Contents: map[string]gitStored{}, Tags: map[string]string{}}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) || (err == nil && len(entries) == 0) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		if out, err := exec.Command(git, "init", "-q", dir).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("git init: %v: %s", err, bytes.TrimSpace(out))
		}
		res.First = true
		return fresh, nil
	}
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, ".git", gitRecordFile))
	if errors.Is(err, os.ErrNotExist) {
		if _, gerr := os.Stat(filepath.Join(dir, ".git")); gerr == nil {
			// (made, and stopped before anything was kept: as new)
			if out, _ := exec.Command(git, "-C", dir, "for-each-ref", "--count=1").Output(); len(bytes.TrimSpace(out)) == 0 {
				res.First = true
				return fresh, nil
			}
		}
		return nil, fmt.Errorf("%s isn't empty, nor a Git repository R3V exported this project to: pick a new folder", dir)
	}
	if err != nil {
		return nil, err
	}
	var rec gitRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return nil, fmt.Errorf("%s: %w", gitRecordFile, err)
	}
	if rec.Project != project {
		return nil, fmt.Errorf("%s was exported from another project: pick a new folder", dir)
	}
	if rec.Full != o.Full || rec.Archived != o.Archived || rec.Line != o.Line || rec.Large != o.Large || rec.LargeAt != o.LargeAt ||
		strings.Join(rec.Branches, "\n") != strings.Join(o.Branches, "\n") {
		return nil, fmt.Errorf("%s was exported with other options (%s): export to a new folder for these", dir, rec.optionsText())
	}
	for _, m := range []*map[string]string{&rec.Commits, &rec.Held, &rec.Tags} {
		if *m == nil {
			*m = map[string]string{}
		}
	}
	if rec.Contents == nil {
		rec.Contents = map[string]gitStored{}
	}
	return &rec, nil
}

func (rec *gitRecord) optionsText() string {
	var w []string
	if rec.Full {
		w = append(w, "--full")
	}
	if rec.Archived {
		w = append(w, "--archived")
	}
	for _, b := range rec.Branches {
		w = append(w, "--branch "+b)
	}
	if rec.Line != "" {
		w = append(w, "--line "+rec.Line)
	}
	switch rec.Large {
	case LargeInGit:
		w = append(w, "--no-lfs")
	case LargeLeave:
		w = append(w, "--no-large")
	}
	if rec.LargeAt != gitLargeAt {
		w = append(w, fmt.Sprintf("--large-at %d", rec.LargeAt))
	}
	if len(w) == 0 {
		return "the defaults"
	}
	return strings.Join(w, " ")
}

type gitExport struct {
	r     *Repo
	git   string
	dir   string
	o     GitExportOptions
	rec   *gitRecord
	res   *GitExportResult
	names map[string]string

	byID      map[string]*Manifest
	order     []*Manifest          // to write, oldest first (each a commit)
	held      map[string][]string  // a commit's version -> the versions it holds (oldest first, itself last)
	refs      map[string]string    // ref -> version
	tags      map[string]*Manifest // tag -> version (new ones)
	tagInfo   map[string]tagRecord // tag -> its milestone
	checks    map[string]string    // version -> "pass"/"fail"
	waiting   map[string]bool      // versions of a step going on
	marks     map[string]int       // version -> its commit's mark (written now)
	blobs     map[string]int       // content -> its blob's mark (written now)
	stored    map[string]gitStored // content -> how it was written now (blob filled in after)
	prep      map[string]*gitPrep
	notesMark int
	nextMark  int
}

type tagRecord struct {
	name, by string
	note     string
	at       time.Time
}

// plan picks what becomes a commit: every version not written yet, an
// agent's run in one step held in its newest version's commit (unless
// Full), a run of a step still going on left waiting.
func (x *gitExport) plan(h *History) error {
	x.byID = map[string]*Manifest{}
	versions := h.Versions
	x.refs = map[string]string{}
	keep := func(key string) bool {
		if x.o.Line != "" {
			return key == x.o.Line
		}
		if len(x.o.Branches) == 0 {
			return true
		}
		i := sort.SearchStrings(x.o.Branches, key)
		return i < len(x.o.Branches) && x.o.Branches[i] == key
	}
	var tips []string
	for _, b := range h.Branches {
		if keep(b.Name) && b.Head != "" {
			x.refs["refs/heads/"+gitRefName(b.Name)] = b.Head
			tips = append(tips, b.Head)
		}
	}
	for _, b := range h.Archived {
		if x.o.Line == "" && keep(b.Key) && b.Head != "" {
			x.refs["refs/archive/"+gitRefName(b.Key)] = b.Head
			tips = append(tips, b.Head)
		}
	}
	all := map[string]*Manifest{}
	for _, m := range versions {
		all[m.ID] = m
	}
	if x.o.Line != "" && len(tips) == 0 {
		return fmt.Errorf("no branch %q to export the line of", x.o.Line)
	}
	// (only what the branches kept lead to; a line: down its first parents)
	reach := map[string]bool{}
	stack := append([]string(nil), tips...)
	if len(x.o.Branches) == 0 && x.o.Line == "" {
		for _, m := range versions {
			stack = append(stack, m.ID)
		}
	}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if reach[id] || all[id] == nil {
			continue
		}
		reach[id] = true
		if x.o.Line != "" {
			stack = append(stack, all[id].Parents[:min(1, len(all[id].Parents))]...)
		} else {
			stack = append(stack, all[id].Parents...)
		}
	}
	var kept []*Manifest // newest first
	merge := map[string]bool{}
	for _, m := range versions {
		if reach[m.ID] {
			merge[m.ID] = len(m.Parents) > 1
			if x.o.Line != "" && len(m.Parents) > 1 { // (a line: a merge one commit after the one before it)
				one := *m
				one.Parents = m.Parents[:1]
				m = &one
			}
			kept = append(kept, m)
			x.byID[m.ID] = m
		}
	}
	children := map[string][]*Manifest{}
	for _, m := range kept {
		for _, p := range m.Parents {
			children[p] = append(children[p], m)
		}
	}
	isTip := map[string]bool{}
	for _, t := range tips {
		isTip[t] = true
	}
	ids := make([]string, len(kept))
	for i, m := range kept {
		ids[i] = m.ID
	}
	x.checks = x.r.Checked(ids...)
	ms, err := x.r.Milestones()
	if err != nil {
		ms = nil // (no milestones here: none written)
	}
	milestone := map[string]bool{}
	x.tags, x.tagInfo = map[string]*Manifest{}, map[string]tagRecord{}
	for _, m := range ms {
		if v := x.byID[m.Version]; v != nil {
			milestone[v.ID] = true
			name := gitRefName(m.Name)
			if _, done := x.rec.Tags[name]; !done {
				x.tags[name] = v
				x.tagInfo[name] = tagRecord{name: m.Name, by: x.names[m.By], note: m.Note, at: m.Time}
			}
		}
	}
	agent := func(m *Manifest) string {
		if m.Actor == nil || m.Actor.Session == "" || m.Branch == "" || merge[m.ID] || x.checks[m.ID] == "fail" {
			return ""
		}
		return m.Branch + "\n" + m.Actor.Tool + "\n" + m.Actor.Session
	}
	// m is held in its child's commit: an agent's version whose only
	// child goes on from it on its branch in the same step.
	heldBy := func(m *Manifest) *Manifest {
		if x.o.Full || milestone[m.ID] || isTip[m.ID] || agent(m) == "" || len(children[m.ID]) != 1 {
			return nil
		}
		c := children[m.ID][0]
		if merge[c.ID] || agent(c) != agent(m) {
			return nil
		}
		return c
	}
	written := func(id string) bool { return x.rec.Commits[id] != "" || x.rec.Held[id] != "" }
	x.held = map[string][]string{}
	x.waiting = map[string]bool{}
	holder := map[string]string{} // version -> the version whose commit holds it (written now)
	for i := len(kept) - 1; i >= 0; i-- {
		m := kept[i]
		if written(m.ID) {
			continue
		}
		if c := heldBy(m); c != nil && !written(c.ID) {
			holder[m.ID] = c.ID
			continue
		}
		x.order = append(x.order, m)
	}
	for id, c := range holder { // (to the top of its run)
		for holder[c] != "" {
			c = holder[c]
		}
		holder[id] = c
	}
	// A run is one line: down from its top through first parents (times
	// can be the same second), oldest first.
	for _, m := range x.order {
		var run []string
		for id := m.Parents; len(id) > 0 && holder[id[0]] == m.ID; id = x.byID[id[0]].Parents {
			run = append([]string{id[0]}, run...)
		}
		if len(run) > 0 {
			x.held[m.ID] = append(run, m.ID)
		}
	}
	// A run at its branch's end, of a step still going on (its newest
	// version recent): written once the step is over.
	if !x.o.Full {
		var still []*Manifest
		for _, m := range x.order {
			at, err := time.Parse(time.RFC3339, m.Time)
			if agent(m) != "" && len(children[m.ID]) == 0 && err == nil && x.o.Now.Sub(at) < gitStepOver {
				x.waiting[m.ID] = true
				x.res.Waiting += len(x.versionsOf(m.ID))
				continue
			}
			still = append(still, m)
		}
		x.order = still
	}
	for _, m := range x.order {
		x.res.Versions += len(x.versionsOf(m.ID))
	}
	return nil
}

// versionsOf are the versions commit id's version holds (itself last).
func (x *gitExport) versionsOf(id string) []string {
	if hs := x.held[id]; len(hs) > 0 {
		return hs
	}
	return []string{id}
}

// commitOf is how the stream names version id's commit: its mark, the
// commit an export wrote, or (held in another's) that one's; "" when it
// has none (left out, waiting).
func (x *gitExport) commitOf(id string) (ref, version string) {
	if n, ok := x.marks[id]; ok {
		return fmt.Sprintf(":%d", n), id
	}
	if c := x.rec.Commits[id]; c != "" {
		return c, id
	}
	if top := x.rec.Held[id]; top != "" && x.rec.Commits[top] != "" {
		return x.rec.Commits[top], top
	}
	return "", ""
}

// write streams the commits, refs and tags to git fast-import, then keeps
// what it wrote (.git/r3v-export.json).
func (x *gitExport) write() error {
	if err := x.prepare(); err != nil {
		return err
	}
	marks := filepath.Join(x.dir, ".git", "r3v-export-marks")
	cmd := exec.Command(x.git, "-C", x.dir, "fast-import", "--quiet", "--force", "--done", "--export-marks="+marks)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	w := bufio.NewWriterSize(stdin, 1<<20)
	x.marks, x.blobs, x.stored = map[string]int{}, map[string]int{}, map[string]gitStored{}
	werr := x.stream(w)
	if werr == nil {
		_, werr = w.WriteString("done\n")
	}
	if werr == nil {
		werr = w.Flush()
	}
	stdin.Close()
	if err := cmd.Wait(); err != nil {
		if werr != nil {
			return werr
		}
		return fmt.Errorf("git fast-import: %v: %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	if werr != nil {
		return werr
	}
	got, err := readMarks(marks)
	if err != nil {
		return err
	}
	os.Remove(marks)
	exec.Command(x.git, "-C", x.dir, "update-ref", "-d", "refs/r3v-export/building").Run()
	for id, n := range x.marks {
		x.rec.Commits[id] = got[n]
		for _, h := range x.versionsOf(id) {
			if h != id {
				x.rec.Held[h] = id
			}
		}
	}
	for hash, s := range x.stored {
		if !s.Left {
			s.Blob = got[x.blobs[hash]]
		}
		x.rec.Contents[hash] = s
	}
	for name, v := range x.tags {
		if _, ok := x.marks[v.ID]; ok || x.rec.Commits[v.ID] != "" {
			x.rec.Tags[name] = v.ID
		}
	}
	if x.notesMark > 0 {
		x.rec.Notes = got[x.notesMark]
	}
	data, err := json.MarshalIndent(x.rec, "", " ")
	if err != nil {
		return err
	}
	return store.WriteAtomic(filepath.Join(x.dir, ".git", gitRecordFile), bytes.NewReader(data))
}

func readMarks(path string) (map[int]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := map[int]string{}
	for _, line := range strings.Split(string(data), "\n") {
		var n int
		var sha string
		if _, err := fmt.Sscanf(line, ":%d %s", &n, &sha); err == nil {
			out[n] = sha
		}
	}
	return out, nil
}

func (x *gitExport) mark() int {
	x.nextMark++
	return x.nextMark
}

func (x *gitExport) stream(w *bufio.Writer) error {
	for i, m := range x.order {
		x.r.report(StageGit, i, len(x.order))
		if err := x.commit(w, m); err != nil {
			return err
		}
	}
	x.res.Commits = len(x.order)
	// The branches: at their newest version, else (a step going on, left
	// out) the nearest one written before it.
	refs := make([]string, 0, len(x.refs))
	for ref := range x.refs {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	for _, ref := range refs {
		id := x.refs[ref]
		for id != "" {
			if c, _ := x.commitOf(id); c != "" {
				fmt.Fprintf(w, "reset %s\nfrom %s\n\n", ref, c)
				x.res.Branches++
				break
			}
			m := x.byID[id]
			if m == nil || len(m.Parents) == 0 {
				break
			}
			id = m.Parents[0]
		}
	}
	names := make([]string, 0, len(x.tags))
	for name := range x.tags {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		v := x.tags[name]
		c, _ := x.commitOf(v.ID)
		if c == "" {
			continue
		}
		t := x.tagInfo[name]
		msg := t.name
		if t.note != "" {
			msg += "\n\n" + t.note
		}
		fmt.Fprintf(w, "tag %s\nfrom %s\ntagger %s %d +0000\ndata %d\n%s\n", name, c, gitIdent(t.by, ""), t.at.Unix(), len(msg), msg)
		x.res.Tags++
	}
	return x.notes(w)
}

// notes are the commits' checks (refs/notes/r3v-checks), for those written now.
func (x *gitExport) notes(w *bufio.Writer) error {
	var lines []string
	var newest string
	for _, m := range x.order {
		if c := x.checks[m.ID]; c != "" {
			lines = append(lines, fmt.Sprintf("N inline :%d\ndata %d\nR3V checks: %s\n", x.marks[m.ID], len("R3V checks: "+c+"\n"), c))
			if m.Time > newest {
				newest = m.Time
			}
		}
	}
	if len(lines) == 0 {
		return nil
	}
	at, _ := time.Parse(time.RFC3339, newest)
	n := x.mark()
	x.notesMark = n
	msg := "R3V checks\n"
	fmt.Fprintf(w, "commit refs/notes/r3v-checks\nmark :%d\ncommitter R3V <r3v@users.r3v.invalid> %d +0000\ndata %d\n%s", n, at.Unix(), len(msg), msg)
	if x.rec.Notes != "" {
		fmt.Fprintf(w, "from %s\n", x.rec.Notes)
	}
	for _, l := range lines {
		w.WriteString(l)
	}
	w.WriteString("\n")
	return nil
}

// gitPrep is a commit worked out before writing: the versions whose
// commits are its parents (the run's oldest version's parents: a run is
// one line; a merge's own), its files as changes from its first parent's.
type gitPrep struct {
	parents []string
	now     *Manifest
	changes []gitChange
}

// prepare works out every commit's changes, then gets the contents not on
// this computer in one go (downloading them file by file, commit by
// commit, would take a round trip each).
func (x *gitExport) prepare() error {
	x.prep = map[string]*gitPrep{}
	now := map[string]bool{}
	for _, m := range x.order {
		now[m.ID] = true
	}
	versionFor := func(id string) string {
		switch {
		case now[id] || x.rec.Commits[id] != "":
			return id
		case x.rec.Held[id] != "":
			return x.rec.Held[id]
		}
		return "" // (left out: not among the branches exported)
	}
	var need []string
	sizes := map[string]int64{}
	for _, m := range x.order {
		vs := x.versionsOf(m.ID)
		p := &gitPrep{}
		for i, id := range x.byID[vs[0]].Parents {
			if len(vs) > 1 && i > 0 {
				break
			}
			if v := versionFor(id); v != "" {
				p.parents = append(p.parents, v)
			}
		}
		var before *Manifest
		if len(p.parents) > 0 {
			b, err := x.r.Header(p.parents[0])
			if err != nil {
				return err
			}
			before = b
		}
		var err error
		if p.now, err = x.r.Header(m.ID); err != nil {
			return err
		}
		if p.changes, err = x.r.gitChanges(before, p.now); err != nil {
			return err
		}
		x.prep[m.ID] = p
		for _, c := range p.changes {
			if _, seen := sizes[c.hash]; seen || c.gone {
				continue
			}
			sizes[c.hash] = c.size
			if _, done := x.rec.Contents[c.hash]; done || (x.o.Large == LargeLeave && c.size >= x.o.LargeAt) {
				continue
			}
			need = append(need, c.hash)
		}
	}
	for _, h := range need {
		if !x.r.available(h) {
			x.res.Downloaded += sizes[h]
		}
	}
	return x.r.ensureHashes(need)
}

// commit writes version m's commit (with the versions it holds): its
// parents, and its files as changes from its first parent's.
func (x *gitExport) commit(w *bufio.Writer, m *Manifest) error {
	vs := x.versionsOf(m.ID)
	p := x.prep[m.ID]
	var parents []string
	for _, v := range p.parents {
		if c, _ := x.commitOf(v); c != "" {
			parents = append(parents, c)
		}
	}
	now, changes := p.now, p.changes
	// The contents not written yet: blobs first (fast-import wants them
	// before the commit naming them).
	var left []string
	lfsTouched := false
	for _, c := range changes {
		if c.gone {
			lfsTouched = lfsTouched || x.inLFS(c.hash) || c.path == ".gitattributes"
			continue
		}
		if x.contentRef(c.hash) == "" && !x.left(c.hash) {
			if err := x.blob(w, c.hash, c.size); err != nil {
				return fmt.Errorf("%s: %w", c.path, err)
			}
		}
		if x.left(c.hash) {
			left = append(left, c.path)
		}
		lfsTouched = lfsTouched || x.inLFS(c.hash) || c.path == ".gitattributes"
	}
	var attrs *string
	if x.o.Large == LargeLFS && lfsTouched {
		a, err := x.attributes(now)
		if err != nil {
			return err
		}
		attrs = &a
	}

	n := x.mark()
	x.marks[m.ID] = n
	msg := x.message(vs, left)
	at, err := time.Parse(time.RFC3339, m.Time)
	if err != nil {
		at = time.Unix(0, 0)
	}
	ident := gitIdent(AuthorName(m, x.names), m.AuthorID)
	if len(parents) == 0 { // (a first commit: not after the one written before it)
		w.WriteString("reset refs/r3v-export/building\n")
	}
	fmt.Fprintf(w, "commit refs/r3v-export/building\nmark :%d\nauthor %s %d +0000\ncommitter %s %d +0000\ndata %d\n%s\n",
		n, ident, at.Unix(), ident, at.Unix(), len(msg), msg)
	if len(parents) == 0 {
		w.WriteString("deleteall\n")
	} else {
		fmt.Fprintf(w, "from %s\n", parents[0])
		for _, p := range parents[1:] {
			fmt.Fprintf(w, "merge %s\n", p)
		}
	}
	for _, c := range changes {
		switch {
		case c.gone:
			fmt.Fprintf(w, "D %s\n", gitPath(c.path))
		case x.left(c.hash):
			fmt.Fprintf(w, "D %s\n", gitPath(c.path)) // (in the parent, maybe: not here)
		case c.path == ".gitattributes" && attrs != nil:
		default:
			fmt.Fprintf(w, "M 100644 %s %s\n", x.contentRef(c.hash), gitPath(c.path))
		}
	}
	if attrs != nil {
		if *attrs == "" {
			w.WriteString("D .gitattributes\n")
		} else {
			fmt.Fprintf(w, "M 100644 inline .gitattributes\ndata %d\n%s\n", len(*attrs), *attrs)
		}
	}
	w.WriteString("\n")
	return nil
}

// message is a commit's: the version's own, or for a run its newest
// version's title and every version's; then the trailers.
func (x *gitExport) message(vs []string, left []string) string {
	m := x.byID[vs[len(vs)-1]]
	var b strings.Builder
	if len(vs) == 1 {
		// (Git's subject is the first paragraph: a blank line after the
		// title, where a merge's list comes right under it)
		title, rest, _ := strings.Cut(strings.TrimSpace(m.Message), "\n")
		b.WriteString(strings.TrimSpace(title))
		if rest = strings.TrimSpace(rest); rest != "" {
			b.WriteString("\n\n" + rest)
		}
		if b.Len() == 0 {
			b.WriteString("(no description)")
		}
	} else {
		b.WriteString(manifest.Title(m.Message))
		fmt.Fprintf(&b, "\n\n%d versions in one step:\n", len(vs))
		for _, id := range vs {
			fmt.Fprintf(&b, "- %s\n", manifest.Title(x.byID[id].Message))
		}
		s := strings.TrimRight(b.String(), "\n")
		b.Reset()
		b.WriteString(s)
	}
	if len(left) > 0 {
		sort.Strings(left)
		fmt.Fprintf(&b, "\n\nLeft out (large files, kept in R3V):\n- %s", strings.Join(left, "\n- "))
	}
	b.WriteString("\n\n")
	if len(vs) == 1 {
		fmt.Fprintf(&b, "R3V-Version: %s\n", m.ID)
	} else {
		fmt.Fprintf(&b, "R3V-Versions: %s..%s\n", vs[0], m.ID)
	}
	if m.Branch != "" {
		fmt.Fprintf(&b, "R3V-Branch: %s\n", m.Branch)
	}
	if a := m.Actor; a != nil {
		if a.Tool != "" {
			fmt.Fprintf(&b, "R3V-Agent: %s\n", a.Tool)
		}
		if a.Model != "" {
			fmt.Fprintf(&b, "R3V-Model: %s\n", a.Model)
		}
		if a.Session != "" {
			fmt.Fprintf(&b, "R3V-Step: %s\n", a.Session)
		}
	}
	return b.String()
}

// contentRef names content h in the stream: its blob's mark, or the blob
// an export wrote ("" not written yet).
func (x *gitExport) contentRef(h string) string {
	if n, ok := x.blobs[h]; ok {
		return fmt.Sprintf(":%d", n)
	}
	if s, ok := x.rec.Contents[h]; ok && s.Blob != "" {
		return s.Blob
	}
	return ""
}

func (x *gitExport) left(h string) bool {
	if s, ok := x.stored[h]; ok {
		return s.Left
	}
	return x.rec.Contents[h].Left
}

func (x *gitExport) inLFS(h string) bool {
	if s, ok := x.stored[h]; ok {
		return s.LFS
	}
	return x.rec.Contents[h].LFS
}

// blob writes content h: into Git, into Git LFS (its object, a pointer in
// Git) or, large and left out, nowhere.
func (x *gitExport) blob(w *bufio.Writer, h string, size int64) error {
	large := size >= x.o.LargeAt
	if x.o.Large == LargeLeave && large {
		x.stored[h] = gitStored{Left: true}
		x.res.LeftOut++
		return nil
	}
	f, err := x.r.openObject(h)
	if err != nil {
		return err
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil {
		size = fi.Size()
	}
	lfs := false
	if x.o.Large == LargeLFS {
		lfs = size >= x.o.LargeAt
		if !lfs && size > 0 {
			head := make([]byte, 8000)
			n, _ := io.ReadFull(f, head)
			lfs = bytes.IndexByte(head[:n], 0) >= 0 // (binary: as git tells)
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				return err
			}
		}
	}
	n := x.mark()
	x.blobs[h] = n
	x.res.Bytes += size
	if !lfs {
		x.stored[h] = gitStored{}
		fmt.Fprintf(w, "blob\nmark :%d\ndata %d\n", n, size)
		if _, err := io.CopyN(w, f, size); err != nil {
			return err
		}
		w.WriteString("\n")
		return nil
	}
	oid, err := x.lfsObject(f)
	if err != nil {
		return err
	}
	ptr := fmt.Sprintf("version https://git-lfs.github.com/spec/v1\noid sha256:%s\nsize %d\n", oid, size)
	x.stored[h] = gitStored{LFS: true}
	x.res.InLFS++
	fmt.Fprintf(w, "blob\nmark :%d\ndata %d\n%s\n", n, len(ptr), ptr)
	return nil
}

// lfsObject copies f into .git/lfs/objects, named by its SHA-256.
func (x *gitExport) lfsObject(f *os.File) (string, error) {
	objects := filepath.Join(x.dir, ".git", "lfs", "objects")
	if err := os.MkdirAll(objects, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(objects, "incoming-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	sum := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, sum), f); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	oid := hex.EncodeToString(sum.Sum(nil))
	dst := filepath.Join(objects, oid[:2], oid[2:4], oid)
	if _, err := os.Stat(dst); err == nil {
		return oid, nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	return oid, os.Rename(tmp.Name(), dst)
}

// attributes is the .gitattributes version m's commit has: the project's
// own, then a line per file in LFS.
func (x *gitExport) attributes(m *Manifest) (string, error) {
	full, err := x.r.Load(m.ID)
	if err != nil {
		return "", err
	}
	var own string
	var lfs []string
	for _, f := range full.Files {
		if f.Path == ".gitattributes" {
			if p, err := x.r.copyHere(f.Hash); err == nil {
				data, _ := os.ReadFile(p)
				own = string(data)
			}
			continue
		}
		if x.inLFS(f.Hash) {
			lfs = append(lfs, f.Path)
		}
	}
	if len(lfs) == 0 {
		return own, nil
	}
	sort.Strings(lfs)
	var b strings.Builder
	if own != "" {
		b.WriteString(strings.TrimRight(own, "\n"))
		b.WriteString("\n\n")
	}
	b.WriteString("# Files R3V exported into Git LFS\n")
	for _, p := range lfs {
		fmt.Fprintf(&b, "%s filter=lfs diff=lfs merge=lfs -text\n", gitAttrPattern(p))
	}
	return b.String(), nil
}

// checkout puts the files of HEAD (main's, else the branch you are on) in
// a folder made now.
func (x *gitExport) checkout() {
	head := "refs/heads/" + gitRefName(x.r.BranchName())
	if _, ok := x.refs["refs/heads/main"]; ok {
		head = "refs/heads/main"
	}
	if _, ok := x.refs[head]; !ok {
		return
	}
	exec.Command(x.git, "-C", x.dir, "symbolic-ref", "HEAD", head).Run()
	exec.Command(x.git, "-C", x.dir, "reset", "-q", "--hard").Run()
}

type gitChange struct {
	path, hash string
	size       int64
	gone       bool
}

// gitChanges are the files that differ from before (nil: none) to now:
// added or changed with their content, gone.
func (r *Repo) gitChanges(before, now *Manifest) ([]gitChange, error) {
	var out []gitChange
	if now.Tree != "" && (before == nil || before.Tree != "") {
		a := ""
		if before != nil {
			a = before.Tree
		}
		if err := r.gitTreeChanges(a, now.Tree, "", &out); err != nil {
			return nil, err
		}
	} else { // format 1: the records list the files
		full, err := r.Load(now.ID)
		if err != nil {
			return nil, err
		}
		old := map[string]FileEntry{}
		if before != nil {
			b, err := r.Load(before.ID)
			if err != nil {
				return nil, err
			}
			old = b.FileMap()
		}
		for _, f := range full.Files {
			if o, ok := old[f.Path]; !ok || o.Hash != f.Hash {
				out = append(out, gitChange{path: f.Path, hash: f.Hash, size: f.Size})
			}
			delete(old, f.Path)
		}
		for p, f := range old {
			out = append(out, gitChange{path: p, hash: f.Hash, gone: true})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path < out[j].path })
	return out, nil
}

func (r *Repo) gitTreeChanges(a, b, prefix string, out *[]gitChange) error {
	if a == b {
		return nil
	}
	old, err := r.entries(a)
	if err != nil {
		return err
	}
	now, err := r.entries(b)
	if err != nil {
		return err
	}
	before := make(map[string]manifest.TreeEntry, len(old))
	for _, e := range old {
		before[e.Name] = e
	}
	for _, e := range now {
		o, ok := before[e.Name]
		delete(before, e.Name)
		switch {
		case ok && o.Dir == e.Dir && o.Hash == e.Hash:
		case e.Dir:
			sub := ""
			if ok && o.Dir {
				sub = o.Hash
			} else if ok {
				*out = append(*out, gitChange{path: prefix + o.Name, hash: o.Hash, gone: true})
			}
			if err := r.gitTreeChanges(sub, e.Hash, prefix+e.Name+"/", out); err != nil {
				return err
			}
		default:
			if ok && o.Dir {
				if err := r.gitTreeChanges(o.Hash, "", prefix+o.Name+"/", out); err != nil {
					return err
				}
			}
			*out = append(*out, gitChange{path: prefix + e.Name, hash: e.Hash, size: e.Size})
		}
	}
	for _, o := range before {
		if o.Dir {
			if err := r.gitTreeChanges(o.Hash, "", prefix+o.Name+"/", out); err != nil {
				return err
			}
			continue
		}
		*out = append(*out, gitChange{path: prefix + o.Name, hash: o.Hash, gone: true})
	}
	return nil
}

// gitIdent is a commit's author: the name and an address from the
// member's id (the same person the same author everywhere).
func gitIdent(name, id string) string {
	name = strings.TrimSpace(strings.NewReplacer("<", "", ">", "", "\n", " ").Replace(name))
	if name == "" {
		name = "R3V"
	}
	local := id
	if local == "" {
		local = strings.Trim(gitUnsafe.ReplaceAllString(strings.ToLower(name), "-"), "-")
	}
	if local == "" {
		local = "unknown"
	}
	return fmt.Sprintf("%s <%s@users.r3v.invalid>", name, local)
}

var gitUnsafe = regexp.MustCompile(`[^a-z0-9._-]+`)

// gitRefName makes a branch key or a milestone's name a valid Git ref name.
func gitRefName(s string) string {
	s = strings.TrimSpace(s)
	s = regexp.MustCompile(`[\x00-\x20\x7f~^:?*\[\\]+`).ReplaceAllString(s, "-")
	s = strings.ReplaceAll(s, "..", "-")
	s = strings.ReplaceAll(s, "@{", "-")
	parts := strings.Split(s, "/")
	var keep []string
	for _, p := range parts {
		p = strings.Trim(p, ".")
		p = strings.TrimSuffix(p, ".lock")
		if p != "" {
			keep = append(keep, p)
		}
	}
	s = strings.Join(keep, "/")
	if s == "" || s == "@" {
		s = "unnamed"
	}
	return s
}

// gitPath writes a path for fast-import: quoted when it must be.
func gitPath(p string) string {
	if !strings.ContainsAny(p, "\"\n\\") && !strings.HasPrefix(p, " ") {
		return p
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, c := range []byte(p) {
		switch c {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// gitAttrPattern matches exactly one path in .gitattributes.
func gitAttrPattern(p string) string {
	var b strings.Builder
	b.WriteByte('/')
	for _, c := range p {
		switch c {
		case ' ':
			b.WriteString("[[:space:]]")
		case '*', '?', '[', ']', '\\', '!', '#':
			b.WriteByte('\\')
			b.WriteRune(c)
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

// GitExported reads the options the Git repository in dir was exported
// with, and the project it was exported from (an error: not an export's).
func GitExported(dir string) (GitExportOptions, string, error) {
	data, err := os.ReadFile(filepath.Join(dir, ".git", gitRecordFile))
	if err != nil {
		return GitExportOptions{}, "", err
	}
	var rec gitRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		return GitExportOptions{}, "", err
	}
	return GitExportOptions{Full: rec.Full, Archived: rec.Archived, Branches: rec.Branches, Line: rec.Line, Large: rec.Large, LargeAt: rec.LargeAt},
		rec.Project, nil
}
