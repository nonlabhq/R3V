package desktop

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/nonlabhq/r3v/internal/project"
)

// Settings' Export: a project exported as a Git repository, the folder
// kept on this computer, exported again there as it was.
func TestAppExportGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git isn't installed")
	}
	t.Setenv("R3V_CONFIG_DIR", t.TempDir())
	was := project.GitExport
	project.GitExport = true
	t.Cleanup(func() { project.GitExport = was })
	root := localSong(t)
	os.WriteFile(filepath.Join(root, "notes.txt"), []byte("one\n"), 0o644)
	r, _ := project.Open(root)
	if _, err := r.Snapshot("first"); err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	info, err := a.GitExportInfo(root)
	if err != nil || !info.Available || !info.HasGit || info.Folder != "" {
		t.Fatalf("before: %+v %v", info, err)
	}
	if _, err := a.ExportGitAgain(root); err == nil {
		t.Error("exported again before a first export")
	}
	dir := filepath.Join(t.TempDir(), "song-git")
	res, err := a.ExportGit(root, dir, GitExportChoice{Full: true, Large: project.LargeInGit})
	if err != nil || !res.First || res.Commits == 0 {
		t.Fatalf("export: %+v %v", res, err)
	}
	info, err = a.GitExportInfo(root)
	if err != nil || info.Folder != dir || info.Choice == nil || !info.Choice.Full || info.Choice.Large != project.LargeInGit {
		t.Fatalf("after: %+v %v", info, err)
	}
	again, err := a.ExportGitAgain(root)
	if err != nil || again.First || again.Commits != 0 {
		t.Fatalf("again: %+v %v", again, err)
	}
	// (the folder gone: no last export)
	os.RemoveAll(dir)
	if info, _ := a.GitExportInfo(root); info.Folder != "" {
		t.Errorf("a folder gone still offered: %+v", info)
	}
	project.GitExport = false
	if info, _ := a.GitExportInfo(root); info.Available {
		t.Error("offered in a build without it")
	}
}
