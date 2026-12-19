//go:build !nightly

package desktop

import (
	"errors"
	"testing"

	"github.com/nonlabhq/r3v/internal/remote"
	"github.com/nonlabhq/r3v/internal/remote/cloudtest"
	"github.com/nonlabhq/r3v/internal/remote/s3test"
	"github.com/nonlabhq/r3v/internal/teams"
)

// Stable offers an R3V Cloud team neither early uploads nor storage
// cleanup (Nightly's: remote.HostedCleanup), even to its owner; a team on
// its own storage keeps both.
func TestStableHostedTeamHasNoCleanupNorPreuploadApp(t *testing.T) {
	t.Setenv("R3V_CONFIG_DIR", t.TempDir())
	t.Cleanup(waitTidy)
	f := cloudtest.NewFake(t)
	a := NewApp()
	hosted, err := a.ConnectTeam(f.Address)
	if err != nil {
		t.Fatal(err)
	}
	teams.Update(func(s *teams.Store) error {
		s.Find(hosted.ID).MemberID = cloudtest.Owner
		return nil
	})
	if hosted.Preupload || hosted.CanPreupload || hosted.CanCleanUp {
		t.Errorf("offered: %+v", hosted)
	}
	team := func(id string) teams.Team {
		s, _ := teams.Load()
		return *s.Find(id)
	}
	if preuploads(team(hosted.ID)) {
		t.Error("an R3V Cloud team's big files go up early")
	}
	ov, err := a.Overview()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range ov.Teams {
		if s.ID == hosted.ID && (s.CanCleanUp || s.CanPreupload) {
			t.Errorf("offered to the owner once asked: %+v", s)
		}
	}
	if _, err := a.CleanUpStorage(hosted.ID, false); !errors.Is(err, remote.ErrHostedCleanupNotInBuild) {
		t.Errorf("cleanup: %v", err)
	}

	fake := s3test.New("band")
	defer fake.Close()
	own, err := a.CreateStorageTeam(remote.Storage{Endpoint: fake.URL, Bucket: "band", AccessKey: "k", SecretKey: "s"}, "Band")
	if err != nil {
		t.Fatal(err)
	}
	if !own.Preupload || !own.CanPreupload || !own.CanCleanUp || !preuploads(team(own.ID)) {
		t.Errorf("a team's own storage: %+v", own)
	}
	if _, err := a.CleanUpStorage(own.ID, false); err != nil {
		t.Errorf("a team's own storage's cleanup: %v", err)
	}
}
