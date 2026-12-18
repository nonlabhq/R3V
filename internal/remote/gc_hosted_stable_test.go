//go:build !nightly

package remote

import (
	"errors"
	"testing"
)

// Stable doesn't clean up a hosted team's storage (HostedCleanup is
// Nightly's): refused, nothing read or written.
func TestStableRefusesHostedCleanup(t *testing.T) {
	f, team := bulkTeam(t)
	if err := team.PutProject(Project{ID: pidOfStable, Name: "Song"}); err != nil {
		t.Fatal(err)
	}
	if _, err := team.CollectProjectGarbage(pidOfStable, true); !errors.Is(err, ErrHostedCleanupNotInBuild) {
		t.Errorf("one project: %v", err)
	}
	if _, err := team.CollectProjectsGarbage(true); !errors.Is(err, ErrHostedCleanupNotInBuild) {
		t.Errorf("the team: %v", err)
	}
	if _, err := team.CollectGarbage(true); !errors.Is(err, ErrCleanupPerProject) {
		t.Errorf("as one store: %v", err)
	}
	if n := f.Requests()["GET projects/contents"]; n != 0 {
		t.Errorf("the service's cleanup calls asked %d times", n)
	}
	if keys := f.Keys("gc/"); len(keys) != 0 {
		t.Errorf("written: %v", keys)
	}
}

const pidOfStable = "33333333333333333333333333333333"
