//go:build nightly

package project

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nonlabhq/r3v/internal/remote"
	"github.com/nonlabhq/r3v/internal/remote/cloudtest"
)

// On an R3V Cloud team too, big files go up early into the project's own
// contents, leased; one deleted before any commit is cleaned up once its
// lease has run out (a cleanup marks it, one a day later takes it), while
// one that gets committed is shared whole and never taken.
func TestPreuploadHostedIsCleanedUp(t *testing.T) {
	f := cloudtest.NewFake(t)
	r, _ := Init(newProject(t), "yi")
	if err := r.SetRemote(f.Address); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.Save("v1", Strategy("fail")); err != nil {
		t.Fatal(err)
	}
	defer func(m int64, s time.Duration) { PreuploadMin, PreuploadStable = m, s }(PreuploadMin, PreuploadStable)
	PreuploadMin, PreuploadStable = 1000, time.Minute
	pid := r.Config.ProjectID
	b, err := remote.Open(remote.Config{URL: f.Address})
	if err != nil {
		t.Fatal(err)
	}
	team := b.(*remote.BucketBackend)
	cleanup := func() *remote.GCReport {
		t.Helper()
		rep, err := team.CollectProjectGarbage(pid, true)
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}
	// A cleanup's marks moved a day back: as if it had run then.
	aDayBefore := func() {
		t.Helper()
		key := "gc/candidates/" + pid + ".json"
		data, _, err := team.Bucket().Get(key)
		if err != nil {
			t.Fatal(err)
		}
		marked := map[string]time.Time{}
		json.Unmarshal(data, &marked)
		for h, since := range marked {
			marked[h] = since.Add(-25 * time.Hour)
		}
		data, _ = json.Marshal(marked)
		if err := team.Bucket().Put(key, strings.NewReader(string(data)), int64(len(data)), "", ""); err != nil {
			t.Fatal(err)
		}
	}
	c, _ := r.Client()
	preupload := func(path, content string) string {
		t.Helper()
		write(t, r.Root, path, content)
		cands, err := r.PreuploadCandidates(time.Now().Add(2 * time.Minute))
		if err != nil || len(cands) != 1 || cands[0].Path != path {
			t.Fatalf("candidates: %+v %v", cands, err)
		}
		if err := r.Preupload(c, cands[0], nil, nil); err != nil {
			t.Fatal(err)
		}
		if err := r.NotePreuploaded(cands[0].Hash); err != nil {
			t.Fatal(err)
		}
		return cands[0].Hash
	}
	stored := func(h string) bool {
		return f.Has("projects/" + pid + "/objects/" + h[:2] + "/" + h[2:])
	}

	// Just up: in the project's contents, kept by its lease and its age.
	fresh := preupload("Video/fresh.mov", strings.Repeat("fresh frame ", 1000))
	if !stored(fresh) {
		t.Fatal("not in the project's contents")
	}
	if rep := cleanup(); rep.Waiting != 0 || rep.Due != 0 {
		t.Fatalf("a fresh early upload taken for unused: %+v", rep)
	}
	os.Remove(r.Abs("Video/fresh.mov"))

	// Up three weeks ago (their leases run out): one deleted, never
	// committed; the other committed now.
	f.SetClock(func() time.Time { return time.Now().Add(-20 * 24 * time.Hour) })
	take := strings.Repeat("take frame ", 1000)
	kept := preupload("Video/take.mov", take)
	gone := preupload("Video/old.mov", strings.Repeat("old frame ", 1000))
	f.SetClock(nil)
	os.Remove(r.Abs("Video/old.mov"))
	if _, _, err := r.Save("with the take", Strategy("fail")); err != nil {
		t.Fatal(err)
	}
	rep := cleanup()
	if rep.Waiting != 1 || rep.Deleted != 0 || !stored(gone) { // (the fresh one still leased)
		t.Fatalf("the deleted file's early upload isn't on its way out: %+v", rep)
	}
	aDayBefore()
	rep = cleanup()
	if rep.Deleted != 1 || stored(gone) || !f.Has("projects/"+pid+"/trash/objects/"+gone[:2]+"/"+gone[2:]) {
		t.Fatalf("the deleted file's early upload wasn't taken: %+v", rep)
	}
	if !stored(kept) || !stored(fresh) {
		t.Fatal("an early upload a version uses, or a recent one, was taken")
	}
	// The committed take is shared whole, and stays.
	if got := cloneFiles(t, f.Address, r.Config.Name); got["Video/take.mov"] != take {
		t.Errorf("a teammate gets %d bytes", len(got["Video/take.mov"]))
	}
	aDayBefore()
	cleanup()
	if !stored(kept) {
		t.Error("the committed take was taken later")
	}
}
