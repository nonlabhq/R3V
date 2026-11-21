//go:build nightly

package cli

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/nonlabhq/r3v/internal/project"
)

// r3v export-git: the history as a Git repository, --json saying what it did.
func TestExportGitCommand(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git isn't installed")
	}
	a := teamProject(t)
	dir := filepath.Join(t.TempDir(), "git")
	exit, rep := run(t, a, "export-git", dir, "--full")
	var res project.GitExportResult
	json.Unmarshal(rep.Result, &res)
	if exit != 0 || !res.First || res.Commits != 1 || res.Branches != 1 {
		t.Fatalf("export-git: exit %d %s %+v", exit, rep.Result, rep.Error)
	}
	if out, err := exec.Command("git", "-C", dir, "log", "--format=%s", "main").Output(); err != nil || string(out) != "first\n" {
		t.Errorf("git log: %q %v", out, err)
	}
	if exit, rep := run(t, a, "export-git", dir); exit == 0 {
		t.Errorf("other options on the same folder: %s", rep.Result)
	}
	if exit, _ := run(t, a, "export-git", dir, "--large-at", "big"); exit != exitUsage {
		t.Errorf("--large-at big: exit %d", exit)
	}
}
