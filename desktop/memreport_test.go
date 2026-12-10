package desktop

import (
	"os"
	"strings"
	"testing"
)

func TestSaveMemoryReport(t *testing.T) {
	dir := t.TempDir()
	txt, err := NewApp().saveMemoryReport(dir)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(txt)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"HeapInuse", "goroutines", "tree cache entries", "team watches"} {
		if !strings.Contains(string(data), k) {
			t.Errorf("summary lacks %s:\n%s", k, data)
		}
	}
	if fi, err := os.Stat(strings.TrimSuffix(txt, ".txt") + ".pprof"); err != nil || fi.Size() == 0 {
		t.Errorf("no heap profile: %v", err)
	}
}
