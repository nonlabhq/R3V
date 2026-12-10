package desktop

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nonlabhq/r3v/internal/project"
)

// The history a page has isn't sent again; a new version changes it.
func TestStateSinceSendsTheHistoryOnce(t *testing.T) {
	root := localSong(t)
	r, _ := project.Open(root)
	os.WriteFile(filepath.Join(root, "notes.txt"), []byte("one\n"), 0o644)
	if _, err := r.Snapshot("first"); err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	st, err := a.StateSince(root, "")
	if err != nil || st.HistoryKey == "" || st.HistorySame || len(st.History) == 0 {
		t.Fatalf("first: %v %q %v %d", err, st.HistoryKey, st.HistorySame, len(st.History))
	}
	again, err := a.StateSince(root, st.HistoryKey)
	if err != nil || !again.HistorySame || len(again.History) != 0 || again.HistoryKey != st.HistoryKey {
		t.Fatalf("again: %v %v %d", err, again.HistorySame, len(again.History))
	}
	if full, _ := a.State(root); len(full.History) == 0 { // (State always sends it)
		t.Error("State without its history")
	}
	os.WriteFile(filepath.Join(root, "notes.txt"), []byte("two\n"), 0o644)
	if _, err := r.Snapshot("second"); err != nil {
		t.Fatal(err)
	}
	after, err := a.StateSince(root, st.HistoryKey)
	if err != nil || after.HistorySame || len(after.History) != len(st.History)+1 {
		t.Fatalf("after a version: %v %v %d", err, after.HistorySame, len(after.History))
	}
}

// Shown from the tray, the project the page showed last is read while the
// page loads: its State is that one.
func TestPrefetchedState(t *testing.T) {
	root := localSong(t)
	a := NewApp()
	a.prefetch() // (nothing shown yet: nothing read)
	if a.pre != nil {
		t.Fatal("read ahead with no project shown")
	}
	first, err := a.State(root)
	if err != nil {
		t.Fatal(err)
	}
	a.prefetch()
	p := a.pre
	if p == nil || p.root != root {
		t.Fatalf("not read ahead: %+v", p)
	}
	st, err := a.State(root)
	<-p.done
	if err != nil || st != p.st || st == first || a.pre != nil {
		t.Errorf("State isn't the one read ahead (%v)", err)
	}
}

// Gone to the tray, the app lets go of the parsed trees once; back in the
// window they are kept.
func TestTidyMemoryDropsTreesInTray(t *testing.T) {
	r, err := project.Init(newSong(t), "yi")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Snapshot("first"); err != nil {
		t.Fatal(err)
	}
	project.DropCaches()
	if _, err := r.Load(r.Head()); err != nil {
		t.Fatal(err)
	}
	trees := func() int { n, _ := project.CacheSizes(); return n }
	a := NewApp()
	if a.tidyMemory(false) || trees() == 0 {
		t.Fatalf("in the window: %d tree entries", trees())
	}
	a.setHidden(true)
	if !a.tidyMemory(false) || trees() != 0 {
		t.Fatalf("in the tray: %d tree entries", trees())
	}
}
