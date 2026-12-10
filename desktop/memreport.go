package desktop

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strings"
	"time"

	"github.com/nonlabhq/r3v/internal/project"
	"github.com/nonlabhq/r3v/internal/version"
)

// The tray's "Save memory report": a heap profile and a few numbers in the
// logs folder, for when R3V holds more memory than it should. It stays on
// this computer; the user sends it if they want to.

// saveMemoryReport writes memory-<time>.pprof and memory-<time>.txt in dir
// and returns the text file's path.
func (a *App) saveMemoryReport(dir string) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	runtime.GC() // the profile shows what is live, not garbage
	base := filepath.Join(dir, "memory-"+time.Now().Format("20060102-150405"))
	f, err := os.Create(base + ".pprof")
	if err != nil {
		return "", err
	}
	err = pprof.WriteHeapProfile(f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	txt := base + ".txt"
	return txt, os.WriteFile(txt, []byte(a.memorySummary()), 0o600)
}

func (a *App) memorySummary() string {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	mb := func(n uint64) string { return fmt.Sprintf("%.1f MB", float64(n)/(1<<20)) }
	var b strings.Builder
	line := func(k string, v any) { fmt.Fprintf(&b, "%-22s %v\n", k, v) }
	line("R3V", version.Name()+" "+version.Full())
	line("time", time.Now().Format(time.RFC3339))
	line("in tray", a.hidden.Load())
	line("Sys", mb(m.Sys))
	line("HeapInuse", mb(m.HeapInuse))
	line("HeapIdle", mb(m.HeapIdle))
	line("HeapReleased", mb(m.HeapReleased))
	line("HeapObjects", m.HeapObjects)
	line("StackInuse", mb(m.StackInuse))
	line("GC runs", m.NumGC)
	line("goroutines", runtime.NumGoroutine())

	treeEntries, headerCount := project.CacheSizes()
	line("tree cache entries", treeEntries)
	line("version headers", headerCount)
	a.mu.Lock()
	line("team watches", len(a.teamWatches))
	line("folder watches", len(a.watches))
	a.mu.Unlock()
	teamViews.Lock()
	line("team views", len(teamViews.byRoot))
	teamViews.Unlock()
	previewCache.Lock()
	line("preview cache", fmt.Sprintf("%d (%s)", len(previewCache.m), mb(uint64(previewCache.bytes))))
	previewCache.Unlock()
	peaksCache.Lock()
	line("waveforms", len(peaksCache.m))
	peaksCache.Unlock()
	return b.String()
}

// showMemoryReport saves a report in the logs folder and shows it in
// Explorer (from the tray only: not bound to the page).
func (a *App) showMemoryReport() error {
	path, err := a.saveMemoryReport(logDir())
	if err != nil {
		return err
	}
	return shellSelect(path)
}
