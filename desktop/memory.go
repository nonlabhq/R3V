package desktop

import (
	"context"
	"math"
	"runtime/debug"
	"runtime/metrics"
	"time"

	"github.com/nonlabhq/r3v/internal/project"
)

// Reading a big project's state takes a few hundred MB for a moment (its
// history built, then sent to the page as JSON); Go keeps what it freed
// for its next use, so the app would stay at its busiest. Every so often
// what is free past a little is given back to the system; in the tray,
// nearly all of it, and the parsed trees are let go once (the team watches
// read again the few they need).

const (
	memoryCheck = 30 * time.Second
	memoryKept  = 64 << 20 // free memory kept for the next read
	trayKept    = 8 << 20  // in the tray: nothing is read soon
	// memoryLimit makes the collector work harder as the heap nears it,
	// rather than let garbage double it: several big reads at once once
	// took the app past 1.7 GB.
	memoryLimit = 1 << 30
)

func (a *App) returnMemory(ctx context.Context) {
	if debug.SetMemoryLimit(-1) == math.MaxInt64 { // not set with GOMEMLIMIT
		debug.SetMemoryLimit(memoryLimit)
	}
	wasHidden := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(memoryCheck):
		}
		wasHidden = a.tidyMemory(wasHidden)
	}
}

// tidyMemory is one check; it returns whether the window was in the tray.
func (a *App) tidyMemory(wasHidden bool) bool {
	hidden := a.hidden.Load()
	dropped := hidden && !wasHidden
	if dropped {
		project.DropCaches() // garbage now: FreeOSMemory collects it
	}
	kept := uint64(memoryKept)
	if hidden {
		kept = trayKept
	}
	sample := []metrics.Sample{{Name: "/memory/classes/heap/free:bytes"}}
	metrics.Read(sample)
	if dropped || sample[0].Value.Kind() == metrics.KindUint64 && sample[0].Value.Uint64() > kept {
		debug.FreeOSMemory()
	}
	return hidden
}
