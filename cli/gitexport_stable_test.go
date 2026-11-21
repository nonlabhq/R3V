//go:build !nightly

package cli

import (
	"strings"
	"testing"
)

// Stable has no export-git: not a command, not in the usage.
func TestStableHasNoExportGit(t *testing.T) {
	a := teamProject(t)
	if exit, _ := run(t, a, "export-git", t.TempDir()); exit != exitUsage {
		t.Errorf("export-git: exit %d", exit)
	}
	if strings.Contains(fullUsage(), "export-git") {
		t.Error("in the usage")
	}
}
