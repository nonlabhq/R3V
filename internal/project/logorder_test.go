package project

import (
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"testing"
	"time"
)

// history makes n versions in memory, each with up to two of those before
// it as parents, some made at the same time and some "before" a parent (a
// computer's clock set wrong).
func history(rnd *rand.Rand, n int) map[string]*Manifest {
	all := map[string]*Manifest{}
	for i := range n {
		m := &Manifest{ID: fmt.Sprintf("%05d", i), Time: fmt.Sprintf("%05d", i/2+rnd.Intn(8))}
		for range min(i, rnd.Intn(3)) {
			m.Parents = append(m.Parents, fmt.Sprintf("%05d", i-1-rnd.Intn(min(i, 10))))
		}
		all[m.ID] = m
	}
	return all
}

// The order is, version by version, the newest of all those left whose
// children are listed.
func TestNewestFirst(t *testing.T) {
	for seed := range int64(200) {
		all := history(rand.New(rand.NewSource(seed)), 80)
		var got, want []string
		for _, m := range newestFirst(all) {
			got = append(got, m.ID)
		}
		left := maps.Clone(all)
		for len(left) > 0 {
			waiting := map[string]bool{}
			for _, m := range left {
				for _, p := range m.Parents {
					waiting[p] = true
				}
			}
			var next *Manifest
			for id, m := range left {
				if !waiting[id] && (next == nil || m.Time > next.Time || m.Time == next.Time && id > next.ID) {
					next = m
				}
			}
			want = append(want, next.ID)
			delete(left, next.ID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("seed %d:\n got %v\nwant %v", seed, got, want)
		}
	}
	if got := newestFirst(nil); len(got) != 0 {
		t.Errorf("no versions: %v", got)
	}
}

// A long history is listed at once: the app does it each time it reads a
// project's state. (Looking through all that's left for each version would
// take about a minute here; this takes well under a second.)
func TestNewestFirstLongHistory(t *testing.T) {
	all := history(rand.New(rand.NewSource(1)), 50_000)
	start := time.Now()
	if got := len(newestFirst(all)); got != len(all) {
		t.Fatalf("%d of %d versions listed", got, len(all))
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("listing %d versions took %v", len(all), d)
	}
}

// Several branches: each version once, those they share after both; a
// branch whose latest version isn't here is left out.
func TestLogAllBranches(t *testing.T) {
	r, err := Init(newProject(t), "yi")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	version := func(message string, parents ...string) string {
		at = at.Add(time.Minute)
		m := &Manifest{Parents: parents, Author: "yi", Time: at.Format(time.RFC3339), Message: message}
		if err := r.save(m); err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	first := version("first")
	a := version("a", first)
	b := version("b", first)
	merged := version("merged", a, b)
	side := version("side", b)
	log, err := r.LogAll([]string{side, merged, a, "", fmt.Sprintf("%064d", 0)})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range log {
		got = append(got, m.Message)
	}
	if want := []string{"side", "merged", "b", "a", "first"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
