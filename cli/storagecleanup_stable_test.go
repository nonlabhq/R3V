//go:build !nightly

package cli

import (
	"strings"
	"testing"

	"github.com/nonlabhq/r3v/internal/project"
	"github.com/nonlabhq/r3v/internal/remote/cloudtest"
)

// Stable's storage-cleanup says an R3V Cloud team's isn't in this build.
func TestStableStorageCleanupOfCloudTeam(t *testing.T) {
	shortScan(t)
	f := cloudtest.NewFake(t)
	a := newFolder(t, map[string]string{".r3v.yaml": "presets:\n  ./: none\n", "notes.txt": "hi"})
	ra, err := project.Init(a, "yi")
	if err != nil {
		t.Fatal(err)
	}
	if err := ra.SetRemote(f.Address); err != nil {
		t.Fatal(err)
	}
	if exit, rep := run(t, a, "commit", "-m", "first"); exit != 0 {
		t.Fatalf("commit: %+v", rep.Error)
	}
	t.Chdir(a)
	defer releaseHeld()
	if err := cmdStorageCleanup([]string{"--delete"}); err == nil || !strings.Contains(err.Error(), "isn't in this build") {
		t.Fatalf("storage-cleanup: %v", err)
	}
}
