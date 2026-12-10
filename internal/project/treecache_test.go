package project

import (
	"fmt"
	"testing"

	"github.com/nonlabhq/r3v/internal/manifest"
)

// The tree cache keeps the trees used last up to its bound, never more.
func TestTreeCacheBound(t *testing.T) {
	c := newTreeCache(10)
	tree := func(n int) []manifest.TreeEntry { return make([]manifest.TreeEntry, n) }
	for i := range 4 {
		c.put(fmt.Sprint(i), tree(3)) // 0 1 2 3: 12 entries, 0 goes
	}
	if _, ok := c.get("0"); ok || c.entries != 9 {
		t.Fatalf("oldest kept, or %d entries", c.entries)
	}
	c.get("1") // used: 2 is the oldest now
	c.put("4", tree(3))
	if _, ok := c.get("2"); ok {
		t.Fatal("2 kept after 1 was used")
	}
	for _, h := range []string{"1", "3", "4"} {
		if _, ok := c.get(h); !ok {
			t.Fatalf("%s dropped", h)
		}
	}
	c.put("big", tree(11)) // more than the bound: not kept, nothing pushed out
	if _, ok := c.get("big"); ok || c.entries != 9 {
		t.Fatalf("too big a tree kept, or %d entries", c.entries)
	}
	c.clear()
	if _, ok := c.get("1"); ok || c.entries != 0 || c.order.Len() != 0 {
		t.Fatal("not cleared")
	}
}
