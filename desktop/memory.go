package desktop

import (
	"context"
	"runtime/debug"
	"runtime/metrics"
	"time"
)

// Reading a big project's state takes a few hundred MB for a moment (its
// history built, then sent to the page as JSON); Go keeps what it freed
// for its next use, so the app would stay at its busiest. Every so often
// what is free past a little is given back to the system.

const (
	memoryCheck = 30 * time.Second
	memoryKept  = 64 << 20 // free memory kept for the next read
)

func (a *App) returnMemory(ctx context.Context) {
	sample := []metrics.Sample{{Name: "/memory/classes/heap/free:bytes"}}
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(memoryCheck):
		}
		metrics.Read(sample)
		if sample[0].Value.Kind() == metrics.KindUint64 && sample[0].Value.Uint64() > memoryKept {
			debug.FreeOSMemory()
		}
	}
}
