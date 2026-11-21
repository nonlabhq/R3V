//go:build !nightly

package project

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Stable doesn't export Git repositories: nothing is written.
func TestStableExportsNoGit(t *testing.T) {
	if GitExport {
		t.Fatal("exporting as Git is on in Stable")
	}
	a, _ := Init(newProject(t), "yi")
	write(t, a.Root, "notes.txt", "one\n")
	if _, err := a.Snapshot("first"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "git")
	if _, err := a.ExportGit(dir, GitExportOptions{}); !errors.Is(err, ErrGitExportNotInBuild) {
		t.Errorf("ExportGit: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the folder was made: %v", err)
	}
}
