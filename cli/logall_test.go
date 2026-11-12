package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// r3v log --all: every branch's versions once, archived ones too (unless
// --no-archived), each branch listed, and how many of each.
func TestLogAll(t *testing.T) {
	a := teamProject(t)
	if exit, text := runText(t, a, "branch", "new", "vfx"); exit != 0 {
		t.Fatalf("branch new: %s", text)
	}
	os.WriteFile(filepath.Join(a, "src", "vfx.ts"), []byte("bloom"), 0o644)
	exit, rep := run(t, a, "commit", "-m", "Add bloom pass")
	var c commitJSON
	json.Unmarshal(rep.Result, &c)
	if exit != 0 || c.Saved == nil {
		t.Fatalf("commit: %+v", rep.Error)
	}
	if exit, rep := run(t, a, "switch", "main"); exit != 0 {
		t.Fatalf("switch: %+v", rep.Error)
	}
	if exit, rep := run(t, a, "branch", "archive", "vfx"); exit != 0 {
		t.Fatalf("archive: %+v", rep.Error)
	}
	type all struct {
		Versions []versionJSON
		Branches []branchItem
		Summary  struct{ Branches, Archived, Versions int }
	}
	exit, rep = run(t, a, "log", "--all")
	var got all
	json.Unmarshal(rep.Result, &got)
	if exit != 0 || got.Summary.Branches != 1 || got.Summary.Archived != 1 || got.Summary.Versions != 2 || len(got.Versions) != 2 {
		t.Fatalf("log --all: exit %d %s %+v", exit, rep.Result, rep.Error)
	}
	if v := got.Versions[0]; v.ID != c.Saved.ID || v.MadeOn != "vfx" || v.Files == nil || *v.Files != 1 {
		t.Errorf("the archived branch's version: %+v", v)
	}
	if len(got.Branches) != 2 || got.Branches[0].Key != "main" || got.Branches[0].Archived || got.Branches[1].Key != "vfx" || !got.Branches[1].Archived {
		t.Errorf("branches: %+v", got.Branches)
	}
	exit, rep = run(t, a, "log", "--all", "--no-archived")
	got = all{}
	json.Unmarshal(rep.Result, &got)
	if exit != 0 || got.Summary.Archived != 0 || got.Summary.Versions != 1 || len(got.Branches) != 1 {
		t.Fatalf("log --all --no-archived: exit %d %s", exit, rep.Result)
	}
	exit, rep = run(t, a, "log", "--all", "-n", "1")
	got = all{}
	json.Unmarshal(rep.Result, &got)
	if exit != 0 || len(got.Versions) != 1 || got.Summary.Versions != 2 {
		t.Fatalf("log --all -n 1: exit %d %s", exit, rep.Result)
	}
	for _, args := range [][]string{{"log", "--all", "main"}, {"log", "--all", "--first-parent"}, {"log", "--no-archived"}} {
		if exit, rep := run(t, a, args...); exit != exitUsage {
			t.Errorf("%v: exit %d %+v", args, exit, rep.Error)
		}
	}
}
