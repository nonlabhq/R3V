package remote

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/nonlabhq/r3v/internal/blob"
	"github.com/nonlabhq/r3v/internal/chunk"
	"github.com/nonlabhq/r3v/internal/manifest"
)

// Cleaning up a team's storage: files no version of any project uses (left
// by deleted projects, or by uploads that stopped) are deleted. Deleting
// shared data must never remove a file someone is about to use:
//
//   - A client sharing versions first writes a lease (gc/leases/<id>)
//     listing every file and folder list it relies on, and removes it when
//     done. Leased files are kept; leases older than leaseLife are leftovers.
//   - Files written in the last minAge are kept: a share uploads files
//     before the version that uses them.
//   - Unused files are first marked (gc/candidates.json), and deleted only
//     by a cleanup at least confirmAfter later, if still unused.
//   - Deleting moves a file to the trash (gc/trash/: a copy within the
//     storage, then the delete), where it stays trashLife: should a cleanup
//     ever be wrong, reading the file takes it back (GetObject), and
//     `r3v verify --repair` does so for a whole project.
//   - A big file may be kept as pieces (a chunk list, marked chunked/<hash>):
//     its pieces are used for as long as the list is stored, used or not, so
//     a share relying on a list that is there keeps its pieces too. Pieces
//     of a deleted list go in a later cleanup.
//
// A hosted team keeps each project's contents apart (PerProject), so its
// cleanup goes project by project (CollectProjectGarbage), with the same
// rules: a project's files are used by its own versions, and by every
// lease of the team (they don't say which project they are for, so all
// count); its unused files are marked in gc/candidates/<pid>.json and go
// to its own trash (projects/<pid>/trash/), through the service's cleanup
// calls, which are the team's owners' and admins' only.

const (
	leaseLife    = 14 * 24 * time.Hour
	trashLife    = 14 * 24 * time.Hour
	minAge       = 7 * 24 * time.Hour
	confirmAfter = 24 * time.Hour

	leasesDir      = "gc/leases/"
	candidatesKey  = "gc/candidates.json"
	gcObjectsDir   = "objects/"
	gcProjectsDir  = "projects/"
	gcSnapshotsDir = "snapshots/"
	chunkedDir     = "chunked/"
	trashDir       = "gc/trash/"
)

var gcNow = time.Now // tests move time on

// Leaser is a backend whose cleanup can be told which files a share relies
// on (see CollectGarbage).
type Leaser interface {
	// Lease keeps the files (content or tree hashes) until release.
	Lease(hashes []string) (release func(), err error)
}

var _ Leaser = (*BucketBackend)(nil)

func (s *BucketBackend) Lease(hashes []string) (func(), error) {
	id := make([]byte, 12)
	rand.Read(id)
	key := leasesDir + hex.EncodeToString(id)
	if err := s.put(key, []byte(strings.Join(hashes, "\n"))); err != nil {
		return nil, err
	}
	return func() { s.delete(key) }, nil
}

// GCReport is what a cleanup found and did.
type GCReport struct {
	Versions int // version records read (all projects)
	Used     int // files some version (or a share in progress) uses
	Stored   int // files in storage
	// Unused files: Due for deleting (deleted, with remove); Waiting to be
	// confirmed by a later cleanup (or too recent to judge).
	Due, Deleted, Waiting                int
	DueBytes, DeletedBytes, WaitingBytes int64
	// NextCleanup: when waiting files can be deleted (zero when none).
	NextCleanup time.Time
	// Projects: how many were cleaned up, one by one (a hosted team's);
	// Skipped: those left as they were, and why.
	Projects int
	Skipped  []SkippedProject
}

// ErrCleanupPerProject: storage that keeps each project's contents apart
// (a hosted team's) isn't cleaned up as one store: see
// CollectProjectsGarbage.
var ErrCleanupPerProject = errors.New("this team's storage is cleaned up project by project")

// HostedCleanup: cleaning up a hosted team's storage project by project is
// on the Nightly channel while it's new (hostedcleanup_nightly.go); so are
// early uploads to hosted teams, which rely on it.
var HostedCleanup = false

// ErrHostedCleanupNotInBuild: this build doesn't clean up hosted teams'
// storage (HostedCleanup).
var ErrHostedCleanupNotInBuild = errors.New("storage cleanup of R3V Cloud teams isn't in this build of R3V (it's in Nightly for now)")

// ErrCleanupAdminsOnly: on a hosted team, storage cleanup is for the
// team's owners and admins (the service lets only them list, copy and
// delete a project's contents).
var ErrCleanupAdminsOnly = errors.New("storage cleanup is for the team's owners and admins")

// CollectGarbage finds the files no version uses and marks them; with
// remove it also deletes those marked at least a day before.
func (s *BucketBackend) CollectGarbage(remove bool) (*GCReport, error) {
	// Contents kept per project (hosted teams): this cleanup reads them as
	// one store, so it could take one project's files for unused. Refuse
	// rather than guess: they are cleaned up project by project.
	if s.perProject() {
		return nil, ErrCleanupPerProject
	}
	return s.collect(remove)
}

// contentsCleaner is storage whose projects' contents are cleaned up
// through its service (the hosted one): listing a project's contents with
// their trash, and deleting them, is its owners' and admins' only; nobody
// deletes them otherwise. Copy moves them to and from the trash.
type contentsCleaner interface {
	// ListContents lists the keys under prefix (projects/<pid>/…: its
	// objects/, chunked/, snapshots/ or trash/), with their sizes and times.
	ListContents(prefix string) ([]Item, error)
	// DeleteContents deletes keys of one project's contents or trash.
	DeleteContents(keys []string) error
}

func (s *BucketBackend) perProject() bool {
	pp, ok := s.b.(PerProject)
	return ok && pp.ContentsPerProject()
}

// CollectProjectGarbage cleans up project pid's contents on storage that
// keeps them per project (a hosted team), with CollectGarbage's rules:
// the files none of its versions uses, nor any share in progress (a lease)
// nor a stored chunk list, are marked, and deleted with remove once marked
// a day before. ErrCleanupAdminsOnly for members who aren't owners or
// admins.
func (s *BucketBackend) CollectProjectGarbage(pid string, remove bool) (*GCReport, error) {
	if !HostedCleanup {
		return nil, ErrHostedCleanupNotInBuild
	}
	if _, ok := s.b.(contentsCleaner); !ok || !s.perProject() {
		return nil, errors.New("this team's storage is cleaned up as a whole")
	}
	if !validHex(pid, 32) {
		return nil, fmt.Errorf("invalid project id %q", pid)
	}
	p := *s
	p.objs = projectDir(pid)
	rep, err := p.collect(remove)
	if errors.Is(err, ErrForbidden) {
		return nil, ErrCleanupAdminsOnly
	}
	return rep, err
}

// CollectProjectsGarbage cleans up every project of a team that keeps
// contents per project, one after the other (CollectProjectGarbage), and
// sums what they found. A project that can't be cleaned up (a version
// that can't be read…) is left as it is, named in the report, and the
// others go on; the error is the first project's when none could be.
func (s *BucketBackend) CollectProjectsGarbage(remove bool) (*GCReport, error) {
	if !HostedCleanup {
		return nil, ErrHostedCleanupNotInBuild
	}
	dirs, err := s.b.Folders(gcProjectsDir)
	if err != nil {
		return nil, err
	}
	sum := &GCReport{}
	var first error
	for _, dir := range dirs {
		pid := strings.TrimSuffix(strings.TrimPrefix(dir, gcProjectsDir), "/")
		if !validHex(pid, 32) {
			continue
		}
		rep, err := s.CollectProjectGarbage(pid, remove)
		switch {
		case errors.Is(err, ErrCleanupAdminsOnly), errors.Is(err, ErrSignedOut):
			return nil, err
		case err != nil:
			if first == nil {
				first = err
			}
			sum.Skipped = append(sum.Skipped, SkippedProject{ID: pid, Reason: err.Error()})
			continue
		}
		sum.add(rep)
	}
	if sum.Projects == 0 && first != nil {
		return nil, first
	}
	return sum, nil
}

// SkippedProject is a project a cleanup left as it was, and why.
type SkippedProject struct {
	ID     string
	Reason string
}

func (r *GCReport) add(o *GCReport) {
	r.Projects++
	r.Versions += o.Versions
	r.Used += o.Used
	r.Stored += o.Stored
	r.Due += o.Due
	r.Deleted += o.Deleted
	r.Waiting += o.Waiting
	r.DueBytes += o.DueBytes
	r.DeletedBytes += o.DeletedBytes
	r.WaitingBytes += o.WaitingBytes
	if !o.NextCleanup.IsZero() && (r.NextCleanup.IsZero() || o.NextCleanup.Before(r.NextCleanup)) {
		r.NextCleanup = o.NextCleanup
	}
}

// collect is a cleanup of the team's shared folder (objs ""), or of one
// project's contents (objs projects/<pid>/, a hosted team's).
func (s *BucketBackend) collect(remove bool) (*GCReport, error) {
	now := gcNow()
	rep := &GCReport{}
	used, err := s.usedFiles(rep)
	if err != nil {
		return nil, err
	}
	// Leases: files shares in progress rely on.
	var stale []string
	leases, err := listAll(s.b, leasesDir)
	if err != nil {
		return nil, err
	}
	for _, l := range leases {
		if now.Sub(l.Modified) > leaseLife {
			stale = append(stale, l.Key)
			continue
		}
		data, err := s.get(l.Key)
		if errors.Is(err, ErrNotFound) {
			continue // released meanwhile
		}
		if err != nil {
			return nil, err
		}
		for _, h := range strings.Fields(string(data)) {
			used[h] = true
		}
	}
	rep.Used = len(used)

	objects := s.objs + gcObjectsDir
	stored, err := s.listContents(objects)
	if err != nil {
		return nil, err
	}
	rep.Stored = len(stored)
	isStored := map[string]bool{}
	for _, it := range stored {
		isStored[strings.ReplaceAll(strings.TrimPrefix(it.Key, objects), "/", "")] = true
	}
	// Pieces of the files kept as chunk lists.
	markers, err := s.listContents(s.objs + chunkedDir)
	if err != nil {
		return nil, err
	}
	var lists, staleMarkers []string
	for _, m := range markers {
		h := strings.TrimPrefix(m.Key, s.objs+chunkedDir)
		switch {
		case isStored[h]:
			lists = append(lists, h)
		case now.Sub(m.Modified) >= minAge: // the list was deleted (or never made it)
			staleMarkers = append(staleMarkers, m.Key)
		}
	}
	var mu sync.Mutex
	err = parallelN(checks, lists, func(h string) error {
		l, err := s.chunkList(h)
		if err != nil {
			return fmt.Errorf("a big file's list of pieces %s can't be read (%w): storage not cleaned up", h[:10], err)
		}
		mu.Lock()
		defer mu.Unlock()
		for _, p := range l.Pieces {
			used[p.Hash] = true
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	rep.Used = len(used)
	marked := map[string]time.Time{} // hash: first found unused
	candidates := s.candidatesKey()
	if data, err := s.get(candidates); err == nil {
		json.Unmarshal(data, &marked)
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	nextMarked := map[string]time.Time{}
	var doomed []string
	for _, it := range stored {
		h := strings.ReplaceAll(strings.TrimPrefix(it.Key, objects), "/", "")
		if used[h] || len(h) != 64 {
			continue
		}
		since, ok := marked[h]
		if !ok {
			since = now
		}
		if now.Sub(it.Modified) >= minAge && now.Sub(since) >= confirmAfter {
			rep.Due++
			rep.DueBytes += it.Size
			if remove {
				doomed = append(doomed, it.Key)
				rep.Deleted++
				rep.DeletedBytes += it.Size
				continue
			}
		}
		nextMarked[h] = since
		rep.Waiting++
		rep.WaitingBytes += it.Size
		ready := since.Add(confirmAfter)
		if old := it.Modified.Add(minAge); old.After(ready) {
			ready = old
		}
		if rep.NextCleanup.IsZero() || ready.Before(rep.NextCleanup) {
			rep.NextCleanup = ready
		}
	}
	if remove {
		if err := s.trashAll(doomed); err != nil {
			return nil, err
		}
		// The trash keeps files for a while, not for ever.
		trash, err := s.listContents(s.trashDir())
		if err != nil {
			return nil, err
		}
		var old []string
		for _, it := range trash {
			if now.Sub(it.Modified) > trashLife {
				old = append(old, it.Key)
			}
		}
		s.deleteContents(old)
		for _, l := range stale {
			s.delete(l)
		}
		s.deleteContents(staleMarkers)
	}
	data, _ := json.Marshal(nextMarked)
	if err := s.put(candidates, data); err != nil {
		return nil, err
	}
	return rep, nil
}

// usedFiles reads every version record of every project (also projects
// being created or deleted), or of the one project whose contents are
// cleaned up, and the folder lists they name.
func (s *BucketBackend) usedFiles(rep *GCReport) (map[string]bool, error) {
	dirs := []string{s.objs}
	if s.objs == "" {
		var err error
		if dirs, err = s.b.Folders(gcProjectsDir); err != nil {
			return nil, err
		}
	}
	var mu sync.Mutex
	used := map[string]bool{}
	var roots []string
	var keys []string
	for _, dir := range dirs {
		items, err := s.listContents(dir + gcSnapshotsDir)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			keys = append(keys, it.Key)
		}
	}
	err := parallelN(checks, keys, func(key string) error {
		data, err := s.get(key)
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		id := strings.TrimSuffix(key[strings.LastIndex(key, "/")+1:], ".json")
		m, err := manifest.Parse(id, data)
		if err != nil {
			// Can't tell what it uses: cleaning up could delete its files.
			return fmt.Errorf("version %s can't be read (%w): storage not cleaned up", id[:min(10, len(id))], err)
		}
		mu.Lock()
		defer mu.Unlock()
		rep.Versions++
		for _, h := range m.Objects() {
			used[h] = true
		}
		if m.Tree != "" {
			roots = append(roots, m.Tree)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Folder lists, a level at a time: each is read once.
	level := roots
	for len(level) > 0 {
		var todo []string
		for _, h := range level {
			if !used[h] {
				used[h] = true
				todo = append(todo, h)
			}
		}
		var next []string
		err := parallelN(checks, todo, func(h string) error {
			data, err := s.get(s.objectKey(h))
			if err != nil {
				return fmt.Errorf("a version's folder list %s can't be read (%w): storage not cleaned up", h[:10], err)
			}
			entries, err := manifest.ParseTree(h, data)
			if err != nil {
				return fmt.Errorf("%w: storage not cleaned up", err)
			}
			mu.Lock()
			defer mu.Unlock()
			for _, e := range entries {
				if e.Dir {
					next = append(next, e.Hash)
				} else {
					used[e.Hash] = true
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		level = next
	}
	return used, nil
}

// chunkList reads the list of pieces stored for the file h.
func (s *BucketBackend) chunkList(h string) (*chunk.List, error) {
	data, err := s.get(s.objectKey(h))
	if err != nil {
		return nil, err
	}
	rc, list, err := blob.Open(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	if !list {
		return &chunk.List{}, nil // kept whole after all
	}
	text, err := io.ReadAll(rc)
	if err != nil {
		return nil, err
	}
	return chunk.Parse(text)
}

// candidatesKey is where a cleanup keeps the unused files it found, with
// when: the team's, or one project's (contents kept per project).
func (s *BucketBackend) candidatesKey() string {
	if pid := s.cleanedProject(); pid != "" {
		return "gc/candidates/" + pid + ".json"
	}
	return candidatesKey
}

// cleanedProject is the project whose contents this backend cleans up (a
// hosted team's, ForProject), "" for the team's shared folder.
func (s *BucketBackend) cleanedProject() string {
	if s.objs == "" {
		return ""
	}
	return strings.TrimSuffix(strings.TrimPrefix(s.objs, gcProjectsDir), "/")
}

// trashDir is where the files a cleanup takes go: the team's trash, or the
// project's own (projects/<pid>/trash/).
func (s *BucketBackend) trashDir() string {
	if s.objs != "" {
		return s.objs + "trash/"
	}
	return trashDir
}

// trashKey is where key goes in the trash.
func (s *BucketBackend) trashKey(key string) string {
	if rel, ok := strings.CutPrefix(key, s.objs); ok && s.objs != "" {
		return s.objs + "trash/" + rel
	}
	return trashDir + key
}

// listContents lists the keys under prefix: through the service's cleanup
// calls for a project's contents and trash on a hosted team.
func (s *BucketBackend) listContents(prefix string) ([]Item, error) {
	if cc, ok := s.b.(contentsCleaner); ok && s.objs != "" {
		return cc.ListContents(prefix)
	}
	return listAll(s.b, prefix)
}

// deleteContents deletes the keys of contents or trash a cleanup is done
// with (absent is fine): through the service's cleanup calls on a hosted
// team, a batch at a time.
func (s *BucketBackend) deleteContents(keys []string) error {
	if cc, ok := s.b.(contentsCleaner); ok && s.objs != "" {
		return cc.DeleteContents(keys)
	}
	var first error
	for _, k := range keys {
		if err := s.delete(k); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// trashAll moves keys to the trash: each copied there first, then deleted,
// so a copy that fails deletes nothing.
func (s *BucketBackend) trashAll(keys []string) error {
	if _, ok := s.b.(contentsCleaner); !ok || s.objs == "" {
		return parallelN(checks, keys, s.toTrash)
	}
	// A project's contents: every copy first, then the deletes in batches.
	if err := parallelN(checks, keys, func(k string) error { return s.b.Copy(k, s.trashKey(k)) }); err != nil {
		return err
	}
	return s.deleteContents(keys)
}

// toTrash moves key to the trash: copied there first, then deleted, so a
// copy that fails deletes nothing.
func (s *BucketBackend) toTrash(key string) error {
	if err := s.b.Copy(key, s.trashKey(key)); err != nil {
		return err
	}
	return s.delete(key)
}

// fromTrash puts key back from the trash (a cleanup took it, wrongly). On a
// hosted team only owners and admins may (the service copies contents for
// them only): for anyone else the file stays missing.
func (s *BucketBackend) fromTrash(key string) error {
	return s.b.Copy(s.trashKey(key), key)
}
