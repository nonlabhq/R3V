package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nonlabhq/r3v/internal/project"
)

// The next piece of work starts from the integration line, not from the
// end of the last one: branch new --from makes it at that branch's newest
// version and switches to it.
func TestBranchNewFrom(t *testing.T) {
	a, _ := behindLane(t)
	r, _ := project.Open(a)
	mainHead := r.Head()
	if exit, rep := run(t, a, "switch", "vfx"); exit != 0 {
		t.Fatalf("switch: %+v", rep.Error)
	}
	exit, rep := run(t, a, "branch", "new", "glow", "--from", "main")
	var made struct {
		Op, Key, From, Head string
		Move                moveJSON
	}
	json.Unmarshal(rep.Result, &made)
	if exit != 0 || made.Key != "glow" || made.From != "main" || made.Head != mainHead || made.Move.Branch != "glow" {
		t.Fatalf("branch new --from: exit %d %s %+v", exit, rep.Result, rep.Error)
	}
	if _, err := os.Stat(filepath.Join(a, "src", "vfx.ts")); !os.IsNotExist(err) {
		t.Error("vfx's file is still here: not main's newest version")
	}
	if exit, rep := run(t, a, "branch", "new", "dim", "--from", "nope"); exit == 0 || !strings.Contains(rep.Error.Message, "no branch \"nope\"") {
		t.Fatalf("from a branch that isn't there: exit %d %+v", exit, rep.Error)
	}
}
