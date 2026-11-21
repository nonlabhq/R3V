package desktop

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nonlabhq/r3v/internal/project"
)

// The Files tab reads while another program holds the project (an agent
// committing): a file's text, its history and diff come at once, not after
// that program is done.
func TestFilesReadWhileBusy(t *testing.T) {
	root := localSong(t)
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := project.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Snapshot("notes"); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(root, "notes.txt"), []byte("one\ntwo\n"), 0o644)
	a := NewApp()

	other, _ := project.Open(root)
	release, err := other.Lock(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	start := time.Now()
	text, err := a.TextFile(root, "notes.txt", "")
	if err != nil || !text.Text || len(text.Lines) != 2 {
		t.Fatalf("text: %+v %v", text, err)
	}
	if hist, err := a.FileHistory(root, "notes.txt"); err != nil || len(hist) != 1 {
		t.Fatalf("history: %+v %v", hist, err)
	}
	if _, err := a.TextDiff(root, "notes.txt", "HEAD", "", false, ""); err != nil {
		t.Fatalf("diff: %v", err)
	}
	if _, err := a.LastChanges(root); err != nil {
		t.Fatalf("last changes: %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("waited for the other program: %v", took)
	}
}

// One of the app's own steps waiting for that program (a share, say) holds
// the app's turn on the project meanwhile: the Files tab's reads don't
// queue behind it.
func TestFilesReadBehindAWaitingStep(t *testing.T) {
	root := localSong(t)
	a := NewApp()
	other, _ := project.Open(root)
	release, err := other.Lock(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	waiting, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		close(waiting)
		if _, unlock, err := a.open(root); err == nil { // (waits for the other program)
			unlock()
		}
	}()
	// (the step finished before the test ends: its folder is removed after)
	defer func() { release(); <-done }()
	<-waiting
	time.Sleep(100 * time.Millisecond) // (it has the app's turn now)

	start := time.Now()
	if _, err := a.ProjectFiles(root, false); err != nil {
		t.Fatalf("files: %v", err)
	}
	if _, err := a.FileHistory(root, "x.txt"); err != nil {
		t.Fatalf("history: %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("queued behind the waiting step: %v", took)
	}
}
