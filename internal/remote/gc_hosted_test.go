//go:build nightly

package remote

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/nonlabhq/r3v/internal/blob"
	"github.com/nonlabhq/r3v/internal/chunk"
	"github.com/nonlabhq/r3v/internal/manifest"
	"github.com/nonlabhq/r3v/internal/remote/cloudtest"
)

// hostedProject is a project on a fake hosted team, its contents kept apart.
type hostedProject struct {
	t   *testing.T
	f   *cloudtest.Fake
	pid string
	b   *BucketBackend // ForProject
}

func newHostedProject(t *testing.T, f *cloudtest.Fake, team *BucketBackend, pid, name string) *hostedProject {
	t.Helper()
	if err := team.PutProject(Project{ID: pid, Name: name}); err != nil {
		t.Fatal(err)
	}
	return &hostedProject{t, f, pid, ForProject(team, pid).(*BucketBackend)}
}

func (p *hostedProject) put(s string) string {
	p.t.Helper()
	sum := sha256.Sum256([]byte(s))
	h := hex.EncodeToString(sum[:])
	if err := p.b.PutObject(h, bytes.NewReader([]byte(s))); err != nil {
		p.t.Fatal(err)
	}
	return h
}

// version shares a version of the project with files path: hash, and
// returns its root tree.
func (p *hostedProject) version(files map[string]string) string {
	p.t.Helper()
	var entries []manifest.FileEntry
	for path, h := range files {
		entries = append(entries, manifest.FileEntry{Path: path, Hash: h, Size: 4})
	}
	root, trees, _ := manifest.BuildTrees(entries)
	for h, data := range trees {
		if err := p.b.PutObject(h, bytes.NewReader(data)); err != nil {
			p.t.Fatal(err)
		}
	}
	m := &manifest.Manifest{Version: manifest.Format, Parents: []string{}, Tree: root, FileCount: len(files), TotalSize: 4}
	if err := p.b.PutSnapshot(p.pid, m.ID, m.Seal()); err != nil {
		p.t.Fatal(err)
	}
	return root
}

func (p *hostedProject) has(h string) bool {
	return p.f.Has("projects/" + p.pid + "/" + objectKey(h))
}

func (p *hostedProject) inTrash(h string) bool {
	return p.f.Has("projects/" + p.pid + "/trash/" + objectKey(h))
}

func hostedTeam(t *testing.T) (*cloudtest.Fake, *BucketBackend) {
	t.Helper()
	f, team := bulkTeam(t)
	f.PageKeys = 3 // listings over several pages
	return f, team
}

const (
	pidSong = "11111111111111111111111111111111"
	pidFilm = "22222222222222222222222222222222"
)

// A hosted team's storage is cleaned up project by project, with the
// storage teams' rules: what no version of the project uses (nor a share
// in progress, nor a stored chunk list) is marked, then taken a cleanup a
// day later into the project's trash; recent files wait; other projects
// are left alone.
func TestHostedCleanup(t *testing.T) {
	f, team := hostedTeam(t)
	now := time.Now()
	defer func() { gcNow = time.Now }()
	gcNow = func() time.Time { return now }
	f.SetClock(func() time.Time { return now.Add(-30 * 24 * time.Hour) }) // a month ago

	song := newHostedProject(t, f, team, pidSong, "Song")
	film := newHostedProject(t, f, team, pidFilm, "Film")
	kick, snare := song.put("kick"), song.put("snare")
	// A big file kept as pieces, which its version uses through its list.
	var l chunk.List
	for _, s := range []string{"first piece", "second piece"} {
		l.Pieces = append(l.Pieces, chunk.Piece{Hash: song.put(s), Size: int64(len(s))})
	}
	video := chunk.HashOf([]byte("first piecesecond piece"))
	body := blob.ChunkList(l.Encode())
	if err := song.b.MarkChunked(video); err != nil {
		t.Fatal(err)
	}
	if err := song.b.PutObjectBody(video, bytes.NewReader(body), int64(len(body)), chunk.HashOf(body)); err != nil {
		t.Fatal(err)
	}
	root := song.version(map[string]string{"Samples/kick.wav": kick, "snare.wav": snare, "Video/take.mov": video})
	// Another, whose upload stopped before its version: its pieces stay as
	// long as its list does.
	stopped := chunk.List{Pieces: []chunk.Piece{{Hash: song.put("a stopped upload's piece"), Size: 24}, {Hash: song.put("its end"), Size: 7}}}
	stoppedFile := chunk.HashOf([]byte("a stopped upload's pieceits end"))
	body = blob.ChunkList(stopped.Encode())
	song.b.MarkChunked(stoppedFile)
	if err := song.b.PutObjectBody(stoppedFile, bytes.NewReader(body), int64(len(body)), chunk.HashOf(body)); err != nil {
		t.Fatal(err)
	}
	unused, leased := song.put("a take deleted before any commit"), song.put("old take a share reuses")
	filmUnused := film.put("the film's own leftover")
	film.version(map[string]string{"cut.mov": film.put("cut")})
	f.SetClock(nil)
	fresh := song.put("uploaded just now, its version not yet")
	release, err := song.b.Lease([]string{leased})
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	// First cleanup: the unused files only marked, per project.
	rep, err := team.CollectProjectGarbage(pidSong, true)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Deleted != 0 || rep.Waiting != 3 || rep.Versions != 1 || !song.has(unused) {
		t.Fatalf("first cleanup: %+v", rep)
	}
	if !f.Has("gc/candidates/" + pidSong + ".json") {
		t.Error("the project's unused files aren't recorded")
	}
	// A day later: the old unused file goes to the project's trash; what
	// the version uses (its files, trees, the big file's list and pieces),
	// the leased and the fresh stay; the other project is untouched.
	gcNow = func() time.Time { return now.Add(25 * time.Hour) }
	rep, err = team.CollectProjectGarbage(pidSong, true)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Deleted != 2 || song.has(unused) || !song.inTrash(unused) || song.has(stoppedFile) {
		t.Fatalf("second cleanup: %+v", rep)
	}
	for name, h := range map[string]string{"in a folder": kick, "at the top": snare, "big file's list": video,
		"a piece": l.Pieces[0].Hash, "another piece": l.Pieces[1].Hash, "tree": root, "leased": leased, "fresh": fresh,
		"the stopped upload's piece": stopped.Pieces[0].Hash} {
		if !song.has(h) {
			t.Errorf("%s: deleted", name)
		}
	}
	if !film.has(filmUnused) {
		t.Error("another project's file went with this project's cleanup")
	}

	// The whole team, project by project: the film's leftover is marked,
	// then goes a day later; the reports are summed.
	rep, err = team.CollectProjectsGarbage(true)
	if err != nil {
		t.Fatal(err)
	}
	// (and the stopped upload's pieces, their list gone)
	if rep.Projects != 2 || rep.Versions != 2 || rep.Deleted != 0 || rep.Waiting != 4 || len(rep.Skipped) != 0 {
		t.Fatalf("team, first: %+v", rep)
	}
	gcNow = func() time.Time { return now.Add(50 * time.Hour) }
	if rep, err = team.CollectProjectsGarbage(true); err != nil || rep.Deleted != 3 || film.has(filmUnused) || !film.inTrash(filmUnused) ||
		song.has(stopped.Pieces[0].Hash) {
		t.Fatalf("team, a day later: %+v %v", rep, err)
	}
	// A week on the fresh file, never used, goes too; the leased one stays
	// while its lease lasts.
	gcNow = func() time.Time { return now.Add(9 * 24 * time.Hour) }
	if rep, err = team.CollectProjectGarbage(pidSong, true); err != nil || rep.Deleted != 1 || song.has(fresh) || !song.has(leased) {
		t.Fatalf("a week on: %+v %v", rep, err)
	}
}

// Read back by an owner or admin, a file a cleanup took comes back from the
// project's trash; for a member it stays missing (the service copies
// contents for owners and admins only). The trash is emptied after a while.
func TestHostedCleanupTrash(t *testing.T) {
	f, team := hostedTeam(t)
	clock := time.Now().Add(-30 * 24 * time.Hour)
	defer func() { gcNow = time.Now }()
	gcNow = func() time.Time { return clock }
	f.SetClock(func() time.Time { return clock })
	song := newHostedProject(t, f, team, pidSong, "Song")
	h := song.put("old take")
	clean := func(after time.Duration) *GCReport {
		t.Helper()
		clock = clock.Add(after)
		rep, err := team.CollectProjectGarbage(pidSong, true)
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	read := func(b *BucketBackend) (string, error) {
		r, err := b.GetObject(h)
		if err != nil {
			return "", err
		}
		defer r.Close()
		data, err := io.ReadAll(r)
		return string(data), err
	}
	clean(8 * 24 * time.Hour) // marked
	if rep := clean(25 * time.Hour); rep.Deleted != 1 || song.has(h) {
		t.Fatalf("not taken: %+v", rep)
	}

	f.AddMember("member", strings.Repeat("b", 32), false)
	mb, _ := NewBroker(strings.TrimPrefix(f.Address, "r3v-cloud+"), "member")
	member := ForProject(NewBucketBackend(mb), pidSong).(*BucketBackend)
	if _, err := read(member); !errors.Is(err, ErrNotFound) || song.has(h) || !song.inTrash(h) {
		t.Fatalf("a member's read: %v", err)
	}
	if got, err := read(song.b); err != nil || got != "old take" || !song.has(h) {
		t.Fatalf("an admin's read, from the trash: %q %v", got, err)
	}
	// Back in place it's new again: taken a week on, and the trash emptied
	// once that is old.
	clean(8 * 24 * time.Hour)
	clean(25 * time.Hour)
	if song.has(h) {
		t.Fatal("not taken again")
	}
	clean(trashLife + time.Hour)
	if keys := f.Keys("projects/" + pidSong + "/trash/"); len(keys) != 0 {
		t.Fatalf("trash left: %v", keys)
	}
	if _, err := read(song.b); err == nil {
		t.Fatal("still there after the trash's time")
	}
}

// A member who isn't an owner or admin is told cleanup is theirs, and
// nothing is changed.
func TestHostedCleanupIsForAdmins(t *testing.T) {
	f, team := hostedTeam(t)
	newHostedProject(t, f, team, pidSong, "Song").put("a take")
	f.AddMember("member", strings.Repeat("b", 32), false)
	mb, _ := NewBroker(strings.TrimPrefix(f.Address, "r3v-cloud+"), "member")
	member := NewBucketBackend(mb)
	if _, err := member.CollectProjectGarbage(pidSong, false); !errors.Is(err, ErrCleanupAdminsOnly) {
		t.Errorf("one project: %v", err)
	}
	if _, err := member.CollectProjectsGarbage(true); !errors.Is(err, ErrCleanupAdminsOnly) {
		t.Errorf("the team: %v", err)
	}
	if keys := f.Keys("gc/"); len(keys) != 0 {
		t.Errorf("written: %v", keys)
	}
	// The storage teams' cleanup still refuses a hosted team as one store.
	if _, err := team.CollectGarbage(true); !errors.Is(err, ErrCleanupPerProject) {
		t.Errorf("as one store: %v", err)
	}
}

// A project whose version can't be read isn't cleaned up (its files might
// be taken for unused); the team's other projects are, and the report
// names the one left.
func TestHostedCleanupRefusesWhatItCantRead(t *testing.T) {
	f, team := hostedTeam(t)
	now := time.Now()
	defer func() { gcNow = time.Now }()
	gcNow = func() time.Time { return now }
	f.SetClock(func() time.Time { return now.Add(-30 * 24 * time.Hour) })
	song := newHostedProject(t, f, team, pidSong, "Song")
	film := newHostedProject(t, f, team, pidFilm, "Film")
	songFile, filmFile := song.put("used by the unreadable version"), film.put("unused")
	bad := strings.Repeat("c", 64)
	if err := team.b.Put("projects/"+pidSong+"/snapshots/"+bad+".json", strings.NewReader("{not a version"), 14, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := team.CollectProjectGarbage(pidSong, true); err == nil || !strings.Contains(err.Error(), "can't be read") {
		t.Fatalf("one project: %v", err)
	}
	for _, after := range []time.Duration{0, 25 * time.Hour} {
		gcNow = func() time.Time { return now.Add(after) }
		rep, err := team.CollectProjectsGarbage(true)
		if err != nil || rep.Projects != 1 || len(rep.Skipped) != 1 || rep.Skipped[0].ID != pidSong {
			t.Fatalf("the team: %+v %v", rep, err)
		}
	}
	if !song.has(songFile) || film.has(filmFile) {
		t.Errorf("song's file kept %v, film's unused file kept %v", song.has(songFile), film.has(filmFile))
	}
	if f.Has("gc/candidates/" + pidSong + ".json") {
		t.Error("the unreadable project's files were marked")
	}
}

// Stopped half-way (the service failing as files go to the trash), a
// cleanup leaves every file a version needs in place, and what it took in
// place or in the trash; the next cleanup finishes the work.
func TestHostedCleanupStoppedHalfWay(t *testing.T) {
	// The step that fails, after how many of its requests went through.
	for step, after := range map[string]int{"POST projects/copy": 2, "POST projects/delete": 0, "PUT key": 0} {
		t.Run(step, func(t *testing.T) {
			f, team := hostedTeam(t)
			now := time.Now()
			defer func() { gcNow = time.Now }()
			gcNow = func() time.Time { return now }
			f.SetClock(func() time.Time { return now.Add(-30 * 24 * time.Hour) })
			song := newHostedProject(t, f, team, pidSong, "Song")
			kept := song.put("kick")
			root := song.version(map[string]string{"kick.wav": kept})
			var unused []string
			for _, s := range []string{"take 1", "take 2", "take 3", "take 4", "take 5"} {
				unused = append(unused, song.put(s))
			}
			f.SetClock(nil)
			if _, err := team.CollectProjectGarbage(pidSong, true); err != nil {
				t.Fatal(err)
			}
			gcNow = func() time.Time { return now.Add(25 * time.Hour) }
			calls := 0
			f.Failing = func(what string) bool {
				if what == step {
					calls++
				}
				return what == step && calls > after
			}
			if _, err := team.CollectProjectGarbage(pidSong, true); err == nil {
				t.Fatal("went through")
			}
			f.Failing = nil
			if !song.has(kept) || !song.has(root) {
				t.Fatal("a version's file is gone")
			}
			for i, h := range unused {
				if !song.has(h) && !song.inTrash(h) {
					t.Errorf("take %d lost", i+1)
				}
			}
			rep, err := team.CollectProjectGarbage(pidSong, true)
			if err != nil {
				t.Fatal(err)
			}
			for i, h := range unused {
				if song.has(h) || !song.inTrash(h) {
					t.Errorf("take %d: in place %v, in the trash %v (%+v)", i+1, song.has(h), song.inTrash(h), rep)
				}
			}
			if !song.has(kept) || !song.has(root) {
				t.Fatal("a version's file is gone")
			}
		})
	}
}
