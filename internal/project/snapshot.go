package project

import (
	"bytes"
	"container/heap"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nonlabhq/r3v/internal/als"
	"github.com/nonlabhq/r3v/internal/manifest"
	"github.com/nonlabhq/r3v/internal/remote"
	"github.com/nonlabhq/r3v/internal/store"
)

type (
	FileEntry = manifest.FileEntry
	Manifest  = manifest.Manifest
	Actor     = manifest.Actor
)

func (r *Repo) snapshotPath(id string) string {
	return filepath.Join(r.CommonDir(), "snapshots", id+".json")
}

// Head returns the current snapshot id, or "" before the first snapshot.
func (r *Repo) Head() string {
	b, err := os.ReadFile(filepath.Join(r.Dir, "HEAD"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// setHead writes HEAD whole, then in place of the old (store.Replace waits
// out a reader without the lock holding it): a reader never sees it empty.
func (r *Repo) setHead(id string) error {
	return store.WriteAtomic(filepath.Join(r.Dir, "HEAD"), strings.NewReader(id+"\n"))
}

// Resolve expands a unique id prefix, "HEAD" or "HEAD~N" to a full snapshot id.
func (r *Repo) Resolve(ref string) (string, error) {
	if rest, ok := strings.CutPrefix(ref, "HEAD~"); ok {
		n := 1
		if rest != "" {
			if _, err := fmt.Sscanf(rest, "%d", &n); err != nil {
				return "", fmt.Errorf("bad ref %q", ref)
			}
		}
		id, err := r.Resolve("HEAD")
		for ; err == nil && n > 0; n-- {
			var m *Manifest
			if m, err = r.Load(id); err == nil {
				if len(m.Parents) == 0 {
					return "", fmt.Errorf("%s: history is not that long", ref)
				}
				id = m.Parents[0]
			}
		}
		return id, err
	}
	if ref == "HEAD" || ref == "" {
		if h := r.Head(); h != "" {
			return h, nil
		}
		return "", errors.New("no snapshots yet")
	}
	entries, err := os.ReadDir(filepath.Join(r.CommonDir(), "snapshots"))
	if err != nil {
		return "", err
	}
	var found []string
	for _, e := range entries {
		id := strings.TrimSuffix(e.Name(), ".json")
		if strings.HasPrefix(id, ref) {
			found = append(found, id)
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("unknown snapshot %q", ref)
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("ambiguous snapshot %q (%d matches)", ref, len(found))
}

// Load reads a version with all its files.
func (r *Repo) Load(id string) (*Manifest, error) {
	m, err := r.readRecord(id)
	if err != nil {
		return nil, err
	}
	return m, r.fillFiles(m)
}

// readSnapshot reads a stored version record as it was made: one a tool
// laid out again (a code formatter run over the project folder) is put
// back. Anything else is returned as read, for Parse to say it's damaged.
func (r *Repo) readSnapshot(id string) ([]byte, error) {
	data, err := os.ReadFile(r.snapshotPath(id))
	if err != nil || manifest.ID(data) == id {
		return data, err
	}
	fixed, ok := manifest.Restore(id, data)
	if !ok {
		return data, nil
	}
	store.WriteAtomic(r.snapshotPath(id), bytes.NewReader(fixed)) // or again next time
	return fixed, nil
}

// sharedSnapshot is a version record to send to the team: never a damaged
// one.
func (r *Repo) sharedSnapshot(id string) ([]byte, error) {
	data, err := r.readSnapshot(id)
	if err != nil {
		return nil, err
	}
	if manifest.ID(data) != id {
		return nil, fmt.Errorf("version %s: the version record is damaged (r3v verify --repair)", short(id))
	}
	return data, nil
}

// readRecord reads a version record (format 2: without its files).
func (r *Repo) readRecord(id string) (*Manifest, error) {
	data, err := r.readSnapshot(id)
	if err != nil {
		return nil, err
	}
	m, err := manifest.Parse(id, data)
	if err == nil {
		headers.put(m)
	}
	return m, err
}

// Header is a version without its lists of files (Files, External are
// nil): enough for history and ancestry. Versions never change, so headers
// are kept once read; a project with many files then lists its history
// without reading every version's file list each time.
func (r *Repo) Header(id string) (*Manifest, error) {
	if h := headers.get(id); h != nil {
		return h, nil
	}
	m, err := r.readRecord(id)
	if err != nil {
		return nil, err
	}
	return headers.get(m.ID), nil
}

var headers = &headerCache{m: map[string]*Manifest{}}

type headerCache struct {
	mu sync.Mutex
	m  map[string]*Manifest // by version id (a content hash)
}

func (c *headerCache) get(id string) *Manifest {
	c.mu.Lock()
	defer c.mu.Unlock()
	h := c.m[id]
	if h == nil {
		return nil
	}
	cp := *h
	cp.Parents = slices.Clone(h.Parents)
	return &cp
}

func (c *headerCache) put(m *Manifest) {
	h := *m
	h.Files, h.External = nil, nil
	h.Parents = slices.Clone(m.Parents)
	h.Packs, h.Missing = slices.Clone(m.Packs), slices.Clone(m.Missing)
	c.mu.Lock()
	c.m[m.ID] = &h
	c.mu.Unlock()
}

// HasSnapshot reports whether a snapshot is stored locally.
func (r *Repo) HasSnapshot(id string) bool {
	_, err := os.Stat(r.snapshotPath(id))
	return err == nil
}

// save seals m (computing its id) and stores it, as format 2: its folders'
// trees first.
func (r *Repo) save(m *Manifest) error {
	if m.Actor == nil { // a version made here is by this process's agent, if any
		m.Actor = r.Actor
	}
	return r.saveAsIs(m)
}

// saveAsIs is save keeping m's actor, none included (a replayed version
// stays who made it).
func (r *Repo) saveAsIs(m *Manifest) error {
	m.Version = manifest.Format
	if m.Branch == "" { // the branch it's made on, for good (docs/design/branch-tree.md)
		m.Branch = r.BranchName()
	}
	if err := r.sealTrees(m); err != nil {
		return err
	}
	data := m.Seal() // sets m.ID
	return r.storeSnapshot(m.ID, data)
}

// storeSnapshot writes an encoded manifest after checking its id.
func (r *Repo) storeSnapshot(id string, data []byte) error {
	if _, err := manifest.Parse(id, data); err != nil {
		return err
	}
	// Atomic: team state is read without the project lock.
	return store.WriteAtomic(r.snapshotPath(id), bytes.NewReader(data))
}

// sampleRefs classifies the samples referenced by the sets among files.
func (r *Repo) sampleRefs(files []FileEntry) (external []FileEntry, packs, missing []string, err error) {
	seenExt, seenPack, seenMissing := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, f := range files {
		if !isSet(f.Path) {
			continue
		}
		s, err := als.Load(r.Abs(f.Path))
		if err != nil {
			return nil, nil, nil, err
		}
		for _, ref := range s.SampleRefs() {
			if hash, ok := r.cacheHash(ref.Path); ok {
				// Relinked into an external cache (Live may since have saved it
				// as project-relative): keep it external under its original key.
				// Samples with the same content share one cached copy: keep
				// every original that maps to it.
				for _, orig := range r.originalExternals(hash, ref.Path) {
					if !seenExt[orig.Path] {
						seenExt[orig.Path] = true
						external = append(external, orig)
					}
				}
				continue
			}
			switch {
			case ref.Pack != "":
				if !seenPack[ref.Pack] {
					seenPack[ref.Pack] = true
					packs = append(packs, ref.Pack)
				}
			case ref.RelativePathType == "3":
				// Project-relative: covered by the file scan when present.
				if _, err := os.Stat(r.Abs(ref.RelativePath)); err != nil && !seenMissing[ref.RelativePath] {
					seenMissing[ref.RelativePath] = true
					missing = append(missing, ref.RelativePath)
				}
			case ref.Path != "":
				if r.inProject(ref.Path) || seenExt[ref.Path] {
					continue
				}
				if _, err := os.Stat(filepath.FromSlash(ref.Path)); err != nil {
					if !seenMissing[ref.Path] {
						seenMissing[ref.Path] = true
						missing = append(missing, ref.Path)
					}
					continue
				}
				seenExt[ref.Path] = true
				h, n, err := r.Store.PutFile(filepath.FromSlash(ref.Path))
				if err != nil {
					return nil, nil, nil, err
				}
				external = append(external, FileEntry{Path: ref.Path, Hash: h, Size: n})
			}
		}
	}
	sort.Slice(external, func(i, j int) bool { return external[i].Path < external[j].Path })
	sort.Strings(packs)
	sort.Strings(missing)
	return external, packs, missing, nil
}

// originalExternals finds the original entries of an external sample by hash
// in HEAD's manifest (all of them: samples with the same content share one
// cached copy), falling back to fallback.
func (r *Repo) originalExternals(hash, fallback string) []FileEntry {
	var out []FileEntry
	if head := r.Head(); head != "" {
		if m, err := r.Load(head); err == nil {
			for _, e := range m.External {
				if e.Hash == hash {
					out = append(out, e)
				}
			}
		}
	}
	if len(out) == 0 {
		e := FileEntry{Path: fallback, Hash: hash}
		if fi, err := os.Stat(r.localCopy(hash)); err == nil {
			e.Size = fi.Size()
		}
		out = []FileEntry{e}
	}
	return out
}

func (r *Repo) inProject(abs string) bool {
	rel, err := filepath.Rel(r.Root, filepath.FromSlash(abs))
	return err == nil && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)
}

func isSet(rel string) bool { return strings.EqualFold(filepath.Ext(rel), ".als") }

// ErrNothingToSnapshot is returned when the working files match HEAD.
var ErrNothingToSnapshot = errors.New("nothing changed since the last snapshot")

// Snapshot records the working files as a new snapshot on top of HEAD.
func (r *Repo) Snapshot(message string) (*Manifest, error) {
	if err := r.guardSwitch(); err != nil {
		return nil, err
	}
	if err := r.guardLatest(); err != nil {
		return nil, err
	}
	m, ix, err := r.workingManifest(message)
	if err != nil {
		return nil, err
	}
	if err := r.checkAgentLocks(m); err != nil {
		return nil, err
	}
	if err := r.stopped(); err != nil {
		return nil, err
	}
	if err := r.save(m); err != nil {
		return nil, err
	}
	if err := r.setHead(m.ID); err != nil {
		return nil, err
	}
	if err := ix.save(); err != nil {
		return m, err
	}
	r.releaseCommittedLocks(m, ix)
	return m, nil
}

// workingManifest is the working files as a version after HEAD (not
// saved): their contents are kept in the store. ErrNothingToSnapshot when
// they are as HEAD has them.
func (r *Repo) workingManifest(message string) (*Manifest, *index, error) {
	if err := r.checkProfile(); err != nil {
		return nil, nil, err
	}
	ix := r.loadIndex()
	r.report(StageScanning, 0, 0)
	files, err := r.workingFiles(ix)
	if err != nil {
		return nil, nil, err
	}
	// Content the version we're on already has is kept (here or in the
	// team's storage): only new content is looked for in the store.
	var prev *Manifest
	known := map[string]bool{}
	head := r.Head()
	if head != "" {
		if prev, err = r.Load(head); err != nil {
			return nil, nil, err
		}
		for _, f := range prev.Files {
			known[f.Hash] = true
		}
	}
	// Only some changes (Repo.Only): every other file stays as in the version
	// we're on, its changes left uncommitted. Samples are found in the sets
	// committed as they are now.
	working := files
	if r.Only != nil {
		var base []FileEntry
		if prev != nil {
			base = prev.Files
		}
		files, working = onlyChanges(base, files, r.Only)
	}
	var toStore []FileEntry
	for _, f := range files {
		if !known[f.Hash] && !r.Store.Has(f.Hash) && !r.remoteOnly()[f.Hash] {
			toStore = append(toStore, f)
		}
	}
	paths := make([]string, len(toStore))
	for i, f := range toStore {
		paths[i] = f.Path
	}
	var mu sync.Mutex
	stored := 0
	if len(paths) > 0 {
		r.report(StageStoring, 0, len(paths))
	}
	// A relinked set the index maps to the version's object stands for that
	// object; if the object is gone (here and in the team's storage), the
	// file is what it is.
	rehashed := map[string]FileEntry{}
	if err := inParallel(paths, func(p string) error {
		h, n, err := r.storeFile(r.Abs(p))
		if err != nil {
			return err
		}
		mu.Lock()
		rehashed[p] = FileEntry{Path: p, Hash: h, Size: n}
		stored++
		r.report(StageStoring, stored, len(paths))
		mu.Unlock()
		return nil
	}); err != nil {
		return nil, nil, err
	}
	for _, list := range [][]FileEntry{files, working} {
		for i, f := range list {
			if e, ok := rehashed[f.Path]; ok && e.Hash != f.Hash {
				list[i] = e
				if err := ix.record(r.Abs(e.Path), e.Path, e.Hash, 0); err != nil {
					return nil, nil, err
				}
			}
		}
	}
	external, packs, missing, err := r.sampleRefs(working)
	if err != nil {
		return nil, nil, err
	}
	if r.Only != nil && prev != nil { // the sets not committed keep theirs
		external, packs, missing = keepRefs(prev, external, packs, missing)
	}
	authorID, author := r.Identity()
	m := &Manifest{Version: manifest.Format, Parents: []string{}, Author: author, AuthorID: authorID,
		Time: time.Now().UTC().Format(time.RFC3339), Message: message,
		Files: files, External: external, Packs: packs, Missing: missing}
	if prev != nil {
		if sameContent(prev, m) {
			return nil, nil, ErrNothingToSnapshot
		}
		m.Parents = []string{head}
	}
	return m, ix, nil
}

// onlyChanges is base with the files at paths as they are in working (or
// gone, if not there), and those working files.
func onlyChanges(base, working []FileEntry, paths []string) (files, picked []FileEntry) {
	now := map[string]FileEntry{}
	for _, f := range working {
		now[f.Path] = f
	}
	out := map[string]FileEntry{}
	for _, f := range base {
		out[f.Path] = f
	}
	for _, p := range paths {
		if f, ok := now[p]; ok {
			out[p] = f
			picked = append(picked, f)
		} else {
			delete(out, p)
		}
	}
	for _, f := range out {
		files = append(files, f)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, picked
}

// keepRefs adds prev's outside samples, packs and missing samples to the
// ones found: sets left out of a commit still use them.
func keepRefs(prev *Manifest, external []FileEntry, packs, missing []string) ([]FileEntry, []string, []string) {
	have := map[string]bool{}
	for _, e := range external {
		have[e.Path] = true
	}
	for _, e := range prev.External {
		if !have[e.Path] {
			external = append(external, e)
		}
	}
	add := func(xs, more []string) []string {
		for _, x := range more {
			if !slices.Contains(xs, x) {
				xs = append(xs, x)
			}
		}
		return xs
	}
	return external, add(packs, prev.Packs), add(missing, prev.Missing)
}

func sameContent(a, b *Manifest) bool {
	return slices.Equal(a.Files, b.Files) && slices.Equal(a.External, b.External)
}

// Log returns every version of the current branch (everyone's, including
// both sides of merges), newest first; a version is always listed before its
// parents. Versions come as headers (see Header).
func (r *Repo) Log() ([]*Manifest, error) {
	return r.LogAll(nil)
}

// LogAll is Log for the whole tree: also every version leading to heads
// (e.g. the latest version of each branch). Heads not on this computer are
// skipped. Versions come as headers (see Header): Load one for its files.
func (r *Repo) LogAll(heads []string) ([]*Manifest, error) {
	return r.logFrom(append([]string{r.Latest(), r.Head()}, heads...))
}

// BranchVersions is Log for the team's branch name (its key or its name):
// its versions from its latest one, fetched when not on this computer.
// The branch you are on lists as Log does, with the team's newer ones.
func (r *Repo) BranchVersions(name string) ([]*Manifest, error) {
	if r.Config.Remote == nil { // (one branch: this one)
		if b := r.BranchName(); remote.SameBranchName(b, name) {
			return r.Log()
		}
		return nil, &NoBranchError{Name: name, Suggestion: closestName(name, map[string]string{r.BranchName(): r.BranchName()})}
	}
	key, err := r.ResolveBranch(name)
	if err != nil {
		return nil, err
	}
	c, err := r.Client()
	if err != nil {
		return nil, err
	}
	heads, err := c.Branches(r.Config.ProjectID)
	if err != nil && !errors.Is(err, remote.ErrNotFound) {
		return nil, err
	}
	head, ok := heads[key]
	switch {
	case !ok && key == r.BranchName(): // (not shared yet)
		return r.Log()
	case !ok:
		return nil, r.noBranch(c, heads, name, "")
	}
	if err := r.fetchSnapshots(c, head); err != nil && !r.HasSnapshot(head) {
		return nil, fmt.Errorf("the versions of branch %s aren't on this computer, and getting them failed: %w", name, err)
	}
	if key == r.BranchName() {
		return r.LogAll([]string{head})
	}
	return r.logFrom([]string{head})
}

// logFrom lists the versions leading to heads (those on this computer),
// newest first, each before its parents.
func (r *Repo) logFrom(heads []string) ([]*Manifest, error) {
	all := map[string]*Manifest{}
	for _, h := range heads {
		if h == "" || all[h] != nil {
			continue
		}
		if _, err := r.Header(h); err != nil {
			continue
		}
		// (what an earlier head led to is in all, with all before it)
		for stack := []string{h}; len(stack) > 0; {
			id := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if id == "" || all[id] != nil {
				continue
			}
			m, err := r.Header(id)
			if err != nil {
				return nil, err
			}
			all[id] = m
			stack = append(stack, m.Parents...)
		}
	}
	return newestFirst(all), nil
}

// newestFirst orders versions each before its parents, the newest first
// where several could come. The versions that could come next are kept in a
// heap: looking for the newest among all those left, for each one listed,
// took seconds on a history of thousands.
func newestFirst(all map[string]*Manifest) []*Manifest {
	children := map[string]int{} // unlisted children per version
	for _, m := range all {
		for _, p := range m.Parents {
			children[p]++
		}
	}
	var next versionHeap // those whose children are all listed
	for id, m := range all {
		if children[id] == 0 {
			next = append(next, m)
		}
	}
	heap.Init(&next)
	out := make([]*Manifest, 0, len(all))
	for len(next) > 0 {
		m := heap.Pop(&next).(*Manifest)
		out = append(out, m)
		for _, p := range m.Parents {
			if children[p]--; children[p] == 0 && all[p] != nil {
				heap.Push(&next, all[p])
			}
		}
	}
	return out
}

// versionHeap has the newest version on top (of two made at the same time,
// the one with the greater id).
type versionHeap []*Manifest

func (h versionHeap) Len() int { return len(h) }
func (h versionHeap) Less(i, j int) bool {
	if h[i].Time != h[j].Time {
		return h[i].Time > h[j].Time
	}
	return h[i].ID > h[j].ID
}
func (h versionHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }
func (h *versionHeap) Push(m any)   { *h = append(*h, m.(*Manifest)) }
func (h *versionHeap) Pop() any {
	last := len(*h) - 1
	m := (*h)[last]
	*h = (*h)[:last]
	return m
}
