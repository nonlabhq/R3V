package project

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nonlabhq/r3v/internal/remote"
	"github.com/nonlabhq/r3v/internal/remote/s3test"
)

func withGitExport(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git isn't installed")
	}
	was := GitExport
	GitExport = true
	t.Cleanup(func() { GitExport = was })
}

// gitOut runs git in dir and gives its output.
func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// exportHistory: main "first" (a person's, a milestone); branch idea
// out of it: an agent's three versions in one step, one in another step
// (binary, large for these tests), merged into main by a person; branch
// old: an agent's version, archived.
func exportHistory(t *testing.T) (*Repo, map[string]string) {
	t.Helper()
	withBranchRecords(t)
	fake := s3test.New("team")
	t.Cleanup(fake.Close)
	code := remote.EncodeConnectionCode(remote.Config{URL: "s3+" + fake.URL + "/team/r3v", AccessKey: "key", SecretKey: "secret"})
	a, _ := Init(newProject(t), "yi")
	if err := a.SetRemote(code); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	save := func(name, msg string) {
		t.Helper()
		m, _, err := a.Save(msg, Strategy("fail"))
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = m.ID
	}
	write(t, a.Root, "notes.txt", "one\n")
	save("first", "First")
	if _, err := a.AddMilestone(ids["first"], "Demo 1", "for the label"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.CreateBranchNamed("idea", ""); err != nil {
		t.Fatal(err)
	}
	a.Actor = &Actor{Kind: "agent", Tool: "claude-code", Session: "s1"}
	for i, text := range []string{"two\n", "three\n", "four\n"} {
		write(t, a.Root, "notes.txt", "one\n"+text)
		save("idea"+string(rune('1'+i)), "Idea "+string(rune('1'+i)))
	}
	a.Actor = &Actor{Kind: "agent", Tool: "claude-code", Session: "s2"}
	write(t, a.Root, "art/cover.bin", "\x00\x01binary cover")
	save("idea4", "Cover art")
	a.Actor = nil
	if _, err := a.SwitchBranch("main", false); err != nil {
		t.Fatal(err)
	}
	res, err := a.MergeBranch("idea", "", Strategy("fail"))
	if err != nil {
		t.Fatal(err)
	}
	ids["merge"] = res.To
	if _, err := a.CreateBranchNamed("old", ""); err != nil {
		t.Fatal(err)
	}
	a.Actor = &Actor{Kind: "agent", Tool: "codex", Session: "s3"}
	write(t, a.Root, "old.txt", "old\n")
	save("old", "Old try")
	a.Actor = nil
	if _, err := a.SwitchBranch("main", false); err != nil {
		t.Fatal(err)
	}
	if err := a.ArchiveBranch("old"); err != nil {
		t.Fatal(err)
	}
	return a, ids
}

// later: an export long after the history above (no step going on).
func later() GitExportOptions { return GitExportOptions{Now: time.Now().Add(2 * time.Hour)} }

// The history as commits: an agent's run in one step one commit, the rest
// one each, merges with their parents, the branches and the milestone as
// refs, binary files in Git LFS; run again, nothing changes.
func TestExportGit(t *testing.T) {
	withGitExport(t)
	a, ids := exportHistory(t)
	dir := filepath.Join(t.TempDir(), "song-git")
	res, err := a.ExportGit(dir, later())
	if err != nil {
		t.Fatal(err)
	}
	// first, idea1-3 (one), idea4, the merge
	if !res.First || res.Commits != 4 || res.Versions != 6 || res.Branches != 2 || res.Tags != 1 || res.InLFS < 1 || res.Waiting != 0 { // (InLFS: the cover and the project's own binary files)
		t.Fatalf("result: %+v", res)
	}
	if got := gitOut(t, dir, "rev-list", "--count", "main"); got != "4" {
		t.Errorf("commits on main: %s", got)
	}
	if got := gitOut(t, dir, "for-each-ref", "--format=%(refname)"); got != "refs/heads/idea\nrefs/heads/main\nrefs/notes/r3v-checks\nrefs/tags/Demo-1" &&
		got != "refs/heads/idea\nrefs/heads/main\nrefs/tags/Demo-1" {
		t.Errorf("refs: %q", got)
	}
	run := gitOut(t, dir, "log", "-1", "--format=%B", "main^2^")
	if !strings.Contains(run, "3 versions in one step") || !strings.Contains(run, "R3V-Versions: "+ids["idea1"]+".."+ids["idea3"]) ||
		!strings.Contains(run, "R3V-Agent: claude-code") || !strings.Contains(run, "R3V-Step: s1") {
		t.Errorf("the run's commit:\n%s", run)
	}
	// (a merge's list under its title: the subject is the title alone)
	if got := gitOut(t, dir, "log", "-1", "--format=%s", "main"); strings.Contains(got, "- ") || got == "" {
		t.Errorf("the merge's subject: %q", got)
	}
	if got := gitOut(t, dir, "log", "-1", "--format=%an <%ae>", "main"); !strings.HasSuffix(got, "@users.r3v.invalid>") {
		t.Errorf("author: %s", got)
	}
	if got := gitOut(t, dir, "show", "main:notes.txt"); got != "one\nfour" {
		t.Errorf("notes.txt: %q", got)
	}
	ptr := gitOut(t, dir, "cat-file", "-p", "main:art/cover.bin")
	if !strings.HasPrefix(ptr, "version https://git-lfs.github.com/spec/v1") {
		t.Errorf("not an LFS pointer: %q", ptr)
	}
	oid := strings.TrimPrefix(strings.Split(ptr, "\n")[1], "oid sha256:")
	if _, err := os.Stat(filepath.Join(dir, ".git", "lfs", "objects", oid[:2], oid[2:4], oid)); err != nil {
		t.Errorf("LFS object: %v", err)
	}
	if attrs := gitOut(t, dir, "show", "main:.gitattributes"); !strings.Contains(attrs, "/art/cover.bin filter=lfs") {
		t.Errorf(".gitattributes: %q", attrs)
	}
	if got := gitOut(t, dir, "show-ref", "-s", "refs/tags/Demo-1"); got == "" {
		t.Error("no tag")
	}
	gitOut(t, dir, "fsck", "--strict")

	// Again: nothing new, nothing changed.
	head := gitOut(t, dir, "rev-parse", "main")
	again, err := a.ExportGit(dir, later())
	if err != nil || again.Commits != 0 || again.First {
		t.Fatalf("again: %+v %v", again, err)
	}
	if got := gitOut(t, dir, "rev-parse", "main"); got != head {
		t.Errorf("main moved: %s -> %s", head, got)
	}
	// Other options on the same folder: refused.
	if _, err := a.ExportGit(dir, GitExportOptions{Full: true, Now: later().Now}); err == nil || !strings.Contains(err.Error(), "other options") {
		t.Errorf("other options: %v", err)
	}
	// The same history elsewhere: the same commits.
	other := filepath.Join(t.TempDir(), "again")
	if _, err := a.ExportGit(other, later()); err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, other, "rev-parse", "main"); got != head {
		t.Errorf("another export's main: %s, want %s", got, head)
	}
}

// --full: a commit each; --archived: archived branches under
// refs/archive; --no-lfs, --no-large.
func TestExportGitOptions(t *testing.T) {
	withGitExport(t)
	a, _ := exportHistory(t)
	o := later()
	o.Full, o.Archived, o.Large = true, true, LargeInGit
	dir := filepath.Join(t.TempDir(), "full")
	res, err := a.ExportGit(dir, o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Commits != 7 || res.Branches != 3 || res.InLFS != 0 {
		t.Fatalf("full: %+v", res)
	}
	if got := gitOut(t, dir, "rev-list", "--count", "main"); got != "6" {
		t.Errorf("commits on main: %s", got)
	}
	if got := gitOut(t, dir, "show", "refs/archive/old:old.txt"); got != "old" {
		t.Errorf("archived branch: %q", got)
	}
	if got := gitOut(t, dir, "show", "main:art/cover.bin"); !strings.Contains(got, "binary cover") {
		t.Errorf("cover in Git: %q", got)
	}

	o = later()
	o.Large, o.LargeAt = LargeLeave, 4
	dir = filepath.Join(t.TempDir(), "small")
	if res, err = a.ExportGit(dir, o); err != nil {
		t.Fatal(err)
	}
	if res.LeftOut == 0 {
		t.Errorf("nothing left out: %+v", res)
	}
	if _, err := exec.Command("git", "-C", dir, "cat-file", "-e", "main:art/cover.bin").Output(); err == nil {
		t.Error("the large file is there")
	}
	if msg := gitOut(t, dir, "log", "--format=%B", "main"); !strings.Contains(msg, "Left out (large files, kept in R3V):\n- art/cover.bin") {
		t.Errorf("not said:\n%s", msg)
	}
}

// A step still going on waits: its run is written once it's over, and
// what was written before doesn't change.
func TestExportGitWaitsForAStep(t *testing.T) {
	withGitExport(t)
	a, _ := exportHistory(t)
	if _, err := a.SwitchBranch("idea", false); err != nil {
		t.Fatal(err)
	}
	a.Actor = &Actor{Kind: "agent", Tool: "claude-code", Session: "s4"}
	for _, text := range []string{"five\n", "six\n"} {
		write(t, a.Root, "notes.txt", "one\n"+text)
		if _, _, err := a.Save("going on", Strategy("fail")); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(t.TempDir(), "waits")
	res, err := a.ExportGit(dir, GitExportOptions{Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	// (s2's version is followed by s4's on idea: over; s4's two wait)
	if res.Waiting != 2 {
		t.Fatalf("waiting: %+v", res)
	}
	idea := gitOut(t, dir, "rev-parse", "idea")
	main := gitOut(t, dir, "rev-parse", "main")
	if got := gitOut(t, dir, "rev-parse", "main^2"); got != idea {
		t.Errorf("idea isn't at its last version written (%s), main^2 %s", idea, got)
	}
	res, err = a.ExportGit(dir, later())
	if err != nil || res.Commits != 1 || res.Versions != 2 || res.Waiting != 0 {
		t.Fatalf("once over: %+v %v", res, err)
	}
	if got := gitOut(t, dir, "rev-parse", "idea^"); got != idea {
		t.Errorf("the run isn't on top of what was written: %s, want %s", got, idea)
	}
	if got := gitOut(t, dir, "rev-parse", "main"); got != main {
		t.Errorf("main changed: %s -> %s", main, got)
	}
}

// Stopped after git wrote the commits but before R3V kept what it wrote:
// the next run writes the same commits again, the result as one run's.
func TestExportGitStoppedBeforeTheRecord(t *testing.T) {
	withGitExport(t)
	a, ids := exportHistory(t)
	dir := filepath.Join(t.TempDir(), "stopped")
	if _, err := a.ExportGit(dir, later()); err != nil {
		t.Fatal(err)
	}
	head := gitOut(t, dir, "rev-parse", "main")
	rec := filepath.Join(dir, ".git", gitRecordFile)
	data, _ := os.ReadFile(rec)
	var kept gitRecord
	json.Unmarshal(data, &kept)
	os.Remove(rec)
	if _, err := a.ExportGit(dir, later()); err == nil {
		t.Fatal("a folder with commits and no record taken as new")
	}
	// (the record back, as an older one: some commits not in it)
	delete(kept.Commits, ids["merge"])
	data, _ = json.Marshal(kept)
	os.WriteFile(rec, data, 0o644)
	if _, err := a.ExportGit(dir, later()); err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, dir, "rev-parse", "main"); got != head {
		t.Errorf("main: %s, want %s", got, head)
	}
	gitOut(t, dir, "fsck", "--strict")
}

// --line main: only main's line, each merge one commit (one parent), no
// other branch.
func TestExportGitLine(t *testing.T) {
	withGitExport(t)
	a, ids := exportHistory(t)
	o := later()
	o.Line = "main"
	dir := filepath.Join(t.TempDir(), "line")
	res, err := a.ExportGit(dir, o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Commits != 2 || res.Versions != 2 || res.Branches != 1 || res.Tags != 1 {
		t.Fatalf("line: %+v", res)
	}
	if got := gitOut(t, dir, "for-each-ref", "--format=%(refname)", "refs/heads"); got != "refs/heads/main" {
		t.Errorf("branches: %q", got)
	}
	if got := gitOut(t, dir, "rev-list", "--count", "--merges", "main"); got != "0" {
		t.Errorf("merge commits: %s", got)
	}
	if got := gitOut(t, dir, "log", "-1", "--format=%B", "main"); !strings.Contains(got, "R3V-Version: "+ids["merge"]) {
		t.Errorf("the merge's commit:\n%s", got)
	}
	if got := gitOut(t, dir, "show", "main:notes.txt"); got != "one\nfour" {
		t.Errorf("notes.txt: %q", got)
	}
	if _, err := a.ExportGit(dir, later()); err == nil || !strings.Contains(err.Error(), "--line main") {
		t.Errorf("other options: %v", err)
	}
	o.Line = "nope"
	if _, err := a.ExportGit(filepath.Join(t.TempDir(), "nope"), o); err == nil {
		t.Error("a line of no branch")
	}
}
