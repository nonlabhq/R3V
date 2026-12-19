//go:build nightly

package desktop

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nonlabhq/r3v/internal/project"
	"github.com/nonlabhq/r3v/internal/remote/cloudtest"
	"github.com/nonlabhq/r3v/internal/teams"
)

// On an R3V Cloud team big files go up early too, into the project's own
// contents, and the setting is offered; off, or signed out, nothing goes.
func TestPreuploadOnCloudApp(t *testing.T) {
	t.Setenv("R3V_CONFIG_DIR", t.TempDir())
	defer func(m int64, s time.Duration) { project.PreuploadMin, project.PreuploadStable = m, s }(project.PreuploadMin, project.PreuploadStable)
	project.PreuploadMin, project.PreuploadStable = 1000, 0
	t.Cleanup(waitTidy)
	f := cloudtest.NewFake(t)
	a := NewApp()
	hosted, err := a.ConnectTeam(f.Address)
	if err != nil {
		t.Fatal(err)
	}
	if !hosted.Preupload || !hosted.CanPreupload {
		t.Errorf("not offered: %+v", hosted)
	}
	root := newSong(t)
	tp, err := a.AddProjectToTeam(hosted.ID, root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Save(root, "first", true, nil, true, nil); err != nil {
		t.Fatal(err)
	}
	waitTidy()
	os.MkdirAll(filepath.Join(root, "Video"), 0o755)
	os.WriteFile(filepath.Join(root, "Video", "take.mov"), []byte(strings.Repeat("frame ", 1000)), 0o644)

	team := func() teams.Team {
		s, _ := teams.Load()
		return *s.Find(hosted.ID)
	}
	if !preuploads(team()) {
		t.Fatal("an R3V Cloud team's big files don't go up early")
	}
	t.Setenv("R3V_CLOUD_TOKEN", "")
	if preuploads(team()) {
		t.Error("going up while signed out")
	}
	t.Setenv("R3V_CLOUD_TOKEN", "token")

	a.preuploadProject(context.Background(), root)
	r, _ := project.Open(root)
	if c, _ := r.PreuploadCandidates(time.Now()); len(c) != 0 {
		t.Fatalf("not up: %+v", c)
	}
	if len(f.Keys("projects/"+tp.ID+"/objects/")) == 0 || len(f.Keys("gc/leases/")) == 0 {
		t.Error("not in the project's contents, or not leased")
	}

	if err := a.SetPreupload(hosted.ID, false); err != nil {
		t.Fatal(err)
	}
	if preuploads(team()) {
		t.Error("going up with the setting off")
	}
}
