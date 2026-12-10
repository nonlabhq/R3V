package project

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// A few contents are found by reading the index through, a project file
// only while it is as it was hashed; past a few, the table is gathered.
func TestLocalCopyLooksUpFewWithoutTheTable(t *testing.T) {
	a, _ := team(t)
	for i := range quickLookups + 1 {
		os.WriteFile(a.Abs(fmt.Sprintf("Samples/more-%d.wav", i)), []byte(fmt.Sprintf("RIFF-%d", i)), 0o644)
	}
	if _, _, err := a.Save("more samples", Strategy("fail")); err != nil {
		t.Fatal(err)
	}
	if _, err := a.PruneObjects(); err != nil { // the samples live in the project folder only
		t.Fatal(err)
	}
	m, _ := a.Load(a.Head())
	var hashes []string
	var sample FileEntry
	for _, f := range m.Files {
		if !isSet(f.Path) && !a.Store.Has(f.Hash) {
			if sample.Path == "" {
				sample = f
			}
			hashes = append(hashes, f.Hash)
		}
	}
	if len(hashes) <= quickLookups {
		t.Fatalf("only %d files outside the store", len(hashes))
	}

	r, _ := Open(a.Root)
	if p := r.localCopy(sample.Hash); !samePath(p, a.Abs(sample.Path)) {
		t.Fatalf("found %q, not %s", p, sample.Path)
	}
	if r.gathered || len(r.sources) != 1 {
		t.Fatalf("gathered %v, %d sources", r.gathered, len(r.sources))
	}
	for _, h := range hashes {
		if r.localCopy(h) == "" {
			t.Fatalf("%s not found", short(h))
		}
	}
	if !r.gathered {
		t.Fatal("not gathered past a few lookups")
	}

	// Changed since it was hashed, the file stands in for nothing.
	os.WriteFile(a.Abs(sample.Path), []byte("RIFF-changed since"), 0o644)
	again, _ := Open(a.Root)
	if p := again.localCopy(sample.Hash); p != "" {
		t.Fatalf("a changed file stands in: %s", p)
	}
}

// findInIndex reads the index as decodeIndex does.
func TestFindInIndex(t *testing.T) {
	a, _ := team(t)
	ix := a.loadIndex()
	if len(ix.entries) == 0 {
		t.Fatal("empty index")
	}
	path := filepath.Join(a.Dir, indexFile)
	any := func(string, indexEntry) bool { return true }
	for rel, e := range ix.entries {
		raw, _ := hex.DecodeString(e.Hash)
		got, ge, ok := findInIndex(path, raw, any)
		if !ok || ge.Hash != e.Hash || ix.entries[got].Hash != e.Hash {
			t.Fatalf("%s: found %q %+v %v", rel, got, ge, ok)
		}
	}
	none := make([]byte, 32)
	if _, _, ok := findInIndex(path, none, any); ok {
		t.Fatal("found a content nobody has")
	}
	os.WriteFile(path, []byte("R3V-INDEX-1\n\xff"), 0o600) // damaged
	if _, _, ok := findInIndex(path, none, any); ok {
		t.Fatal("found in a damaged index")
	}
}
