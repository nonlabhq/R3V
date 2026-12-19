//go:build nightly

package desktop

import (
	"errors"
	"testing"

	"github.com/nonlabhq/r3v/internal/remote"
	"github.com/nonlabhq/r3v/internal/remote/cloudtest"
	"github.com/nonlabhq/r3v/internal/teams"
)

// On an R3V Cloud team storage cleanup is offered to its owners and admins,
// and goes over every project; a member is neither offered it nor let.
func TestCleanUpStorageOnCloudApp(t *testing.T) {
	t.Setenv("R3V_CONFIG_DIR", t.TempDir())
	t.Cleanup(waitTidy)
	f := cloudtest.NewFake(t)
	f.AddMember("kai", kaiID, false)
	a := NewApp()
	hosted, err := a.ConnectTeam(f.Address)
	if err != nil {
		t.Fatal(err)
	}
	teams.Update(func(s *teams.Store) error {
		s.Find(hosted.ID).MemberID = cloudtest.Owner
		return nil
	})
	for _, name := range []string{"first", "second"} {
		root := newSong(t)
		if _, err := a.AddProjectToTeam(hosted.ID, root); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Save(root, name, true, nil, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	forgetRoles := func() {
		roles.Lock()
		roles.byTeam = map[string]cachedRole{}
		roles.Unlock()
	}
	defer forgetRoles()

	forgetRoles()
	if ov, _ := a.LocalOverview(); ov.Teams[0].CanCleanUp {
		t.Error("cleanup offered before the team was asked")
	}
	if ov, _ := a.Overview(); !ov.Teams[0].CanCleanUp {
		t.Error("cleanup not offered to the owner")
	}
	rep, err := a.CleanUpStorage(hosted.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Versions != 2 || rep.Stored == 0 || rep.Unused != 0 || len(rep.Skipped) != 0 {
		t.Errorf("the owner's cleanup: %+v", rep)
	}

	t.Setenv("R3V_CLOUD_TOKEN", "kai")
	forgetRoles()
	if ov, _ := a.Overview(); ov.Teams[0].CanCleanUp {
		t.Error("cleanup offered to a member")
	}
	if _, err := a.CleanUpStorage(hosted.ID, true); !errors.Is(err, remote.ErrCleanupAdminsOnly) {
		t.Errorf("a member's cleanup: %v", err)
	}
}
