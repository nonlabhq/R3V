package project

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/nonlabhq/r3v/internal/store"
)

// scanned is a working file with its size and modification time, as the
// folder listing gives them (no extra call per file).
type scanned struct {
	rel     string
	size    int64
	mtime   int64
	ignored bool // left out by the rules (listed only when asked for)
}

// scanWorkers is how many folders are listed at once: listing folders is
// most of a scan.
const scanWorkers = 8

// scan lists working files as slash-separated paths relative to the root,
// sorted. withIgnored also lists the files the rules leave out, but not
// the folders they leave out whole (Unity's Library, say).
func (r *Repo) scan(withIgnored bool) ([]scanned, error) {
	rules := r.rules()
	var (
		mu    sync.Mutex
		files []scanned
		first error
		wg    sync.WaitGroup
	)
	sem := make(chan struct{}, scanWorkers)
	fail := func(err error) {
		mu.Lock()
		if first == nil {
			first = err
		}
		mu.Unlock()
	}
	var list func(rel string)
	list = func(rel string) {
		defer wg.Done()
		sem <- struct{}{}
		entries, err := os.ReadDir(r.Abs(rel))
		<-sem
		if err != nil {
			if rel == "" || !errors.Is(err, fs.ErrNotExist) { // a folder removed meanwhile is fine
				fail(err)
			}
			return
		}
		var mine []scanned
		for _, d := range entries {
			p := d.Name()
			if rel != "" {
				p = rel + "/" + p
			}
			if d.IsDir() {
				if p == metaDir || rules.SkipDir(p) {
					continue
				}
				wg.Add(1)
				go list(p)
				continue
			}
			if !d.Type().IsRegular() {
				continue
			}
			ignored := rules.Ignored(p, false)
			if ignored && !withIgnored {
				continue
			}
			fi, err := d.Info()
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					fail(err)
				}
				continue
			}
			mine = append(mine, scanned{p, fi.Size(), fi.ModTime().UnixNano(), ignored})
		}
		mu.Lock()
		files = append(files, mine...)
		mu.Unlock()
	}
	wg.Add(1)
	list("")
	wg.Wait()
	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })
	return files, first
}

// index caches file stat -> content hash, so unchanged samples are not
// rehashed, and so a file rewritten on checkout (sample relinking) still maps
// to the snapshot object it came from.
type indexEntry struct {
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"`
	Hash  string `json:"hash"`
	// ObjSize is the size of the object Hash names; it differs from Size
	// when the file was rewritten on checkout (sample relinking).
	ObjSize int64 `json:"obj_size,omitempty"`
}

func (e indexEntry) objSize() int64 {
	if e.ObjSize != 0 {
		return e.ObjSize
	}
	return e.Size
}

type index struct {
	path    string
	entries map[string]indexEntry
	dirty   bool
}

// The index is kept in .r3v/index.bin (binary: a big project has a
// hundred thousand entries, read on every status).
const (
	indexFile  = "index.bin"
	indexMagic = "R3V-INDEX-1\n"
)

func (r *Repo) loadIndex() *index {
	ix := &index{path: filepath.Join(r.Dir, indexFile), entries: map[string]indexEntry{}}
	data, err := os.ReadFile(ix.path)
	if err == nil && decodeIndex(data, ix.entries) == nil {
		return ix
	}
	clear(ix.entries) // unreadable: everything is hashed again
	return ix
}

func (ix *index) save() error {
	if !ix.dirty {
		return nil
	}
	if err := store.WriteAtomic(ix.path, bytes.NewReader(encodeIndex(ix.entries))); err != nil {
		return err
	}
	ix.dirty = false
	return nil
}

// encodeIndex: the magic line, then per entry the path (length first),
// size, time, object size (varints) and the hash (32 bytes).
func encodeIndex(entries map[string]indexEntry) []byte {
	b := make([]byte, 0, 64+len(entries)*80)
	b = append(b, indexMagic...)
	for rel, e := range entries {
		raw, err := hex.DecodeString(e.Hash)
		if err != nil || len(raw) != 32 {
			continue // not a content hash: hashed again when needed
		}
		b = binary.AppendUvarint(b, uint64(len(rel)))
		b = append(b, rel...)
		b = binary.AppendVarint(b, e.Size)
		b = binary.AppendVarint(b, e.Mtime)
		b = binary.AppendVarint(b, e.ObjSize)
		b = append(b, raw...)
	}
	return b
}

// findInIndex reads the index at path through for an entry with the
// content raw (a hash's bytes) that ok accepts, holding only one entry at
// a time.
func findInIndex(path string, raw []byte, ok func(rel string, e indexEntry) bool) (string, indexEntry, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", indexEntry{}, false
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 64<<10)
	magic := make([]byte, len(indexMagic))
	if _, err := io.ReadFull(br, magic); err != nil || string(magic) != indexMagic {
		return "", indexEntry{}, false
	}
	var rel []byte
	var sum [sha256.Size]byte
	for {
		l, err := binary.ReadUvarint(br)
		if err != nil || l > 1<<16 {
			return "", indexEntry{}, false // the end, or damaged
		}
		rel = slices.Grow(rel[:0], int(l))[:l]
		if _, err := io.ReadFull(br, rel); err != nil {
			return "", indexEntry{}, false
		}
		size, err1 := binary.ReadVarint(br)
		mtime, err2 := binary.ReadVarint(br)
		objSize, err3 := binary.ReadVarint(br)
		if _, err := io.ReadFull(br, sum[:]); err != nil || err1 != nil || err2 != nil || err3 != nil {
			return "", indexEntry{}, false
		}
		if !bytes.Equal(sum[:], raw) {
			continue
		}
		e := indexEntry{Size: size, Mtime: mtime, ObjSize: objSize, Hash: hex.EncodeToString(raw)}
		if ok(string(rel), e) {
			return string(rel), e, true
		}
	}
}

func decodeIndex(data []byte, into map[string]indexEntry) error {
	bad := errors.New("damaged index")
	rest, ok := bytes.CutPrefix(data, []byte(indexMagic))
	if !ok {
		return bad
	}
	varint := func() (int64, bool) {
		v, n := binary.Varint(rest)
		if n <= 0 {
			return 0, false
		}
		rest = rest[n:]
		return v, true
	}
	for len(rest) > 0 {
		l, n := binary.Uvarint(rest)
		if n <= 0 || uint64(len(rest)-n) < l {
			return bad
		}
		rel := string(rest[n : n+int(l)])
		rest = rest[n+int(l):]
		size, ok1 := varint()
		mtime, ok2 := varint()
		objSize, ok3 := varint()
		if !ok1 || !ok2 || !ok3 || len(rest) < 32 {
			return bad
		}
		into[rel] = indexEntry{Size: size, Mtime: mtime, ObjSize: objSize, Hash: hex.EncodeToString(rest[:32])}
		rest = rest[32:]
	}
	return nil
}

// record associates the file's current stat with object hash (of objSize bytes).
func (ix *index) record(abs, rel, hash string, objSize int64) error {
	fi, err := os.Stat(abs)
	if err != nil {
		return err
	}
	ix.entries[rel] = indexEntry{Size: fi.Size(), Mtime: fi.ModTime().UnixNano(), Hash: hash, ObjSize: objSize}
	ix.dirty = true
	return nil
}

// cached returns the content hash of a scanned file when its size and time
// haven't changed since it was hashed.
func (ix *index) cached(f scanned) (string, int64, bool) {
	if e, ok := ix.entries[f.rel]; ok && e.Size == f.size && e.Mtime == f.mtime {
		return e.Hash, e.objSize(), true
	}
	return "", 0, false
}

// hashWorkers hash files in parallel (a first commit hashes every file).
var hashWorkers = min(runtime.NumCPU(), 8)

// workingFiles hashes every tracked working file.
func (r *Repo) workingFiles(ix *index) ([]FileEntry, error) {
	files, err := r.scan(false)
	if err != nil {
		return nil, err
	}
	return r.hashScanned(ix, files)
}

// hashScanned hashes scanned files (those not hashed since they changed).
// A file another program holds (Live writing a Freeze) is skipped, not an
// error: it counts as it is in the version you are on (absent if it is new)
// until it can be read, and InUse lists it.
func (r *Repo) hashScanned(ix *index, files []scanned) ([]FileEntry, error) {
	r.inUse = nil
	out := make([]FileEntry, len(files))
	var todo []int
	for i, f := range files {
		out[i].Path = f.rel
		if h, n, ok := ix.cached(f); ok {
			out[i].Hash, out[i].Size = h, n
		} else {
			todo = append(todo, i)
		}
	}
	if len(todo) == 0 {
		return out, nil
	}
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		first  error
		next   atomic.Int64
		hashed int
	)
	for range min(hashWorkers, len(todo)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				k := int(next.Add(1)) - 1
				if k >= len(todo) {
					return
				}
				i := todo[k]
				abs := r.Abs(files[i].rel)
				// The time before hashing: a file changed meanwhile is hashed
				// again next time.
				fi, err := os.Stat(abs)
				var h string
				var n int64
				if err == nil {
					h, n, err = r.hashFile(abs)
				}
				mu.Lock()
				if err != nil && inUse(err) {
					r.inUse = append(r.inUse, files[i].rel)
				} else if err != nil {
					if first == nil {
						first = err
					}
				} else {
					out[i].Hash, out[i].Size = h, n
					ix.entries[files[i].rel] = indexEntry{Size: fi.Size(), Mtime: fi.ModTime().UnixNano(), Hash: h}
					ix.dirty = true
				}
				hashed++
				// Many new files (a first commit): show how reading them goes.
				if len(todo) >= 200 && (hashed%50 == 0 || hashed == len(todo)) {
					r.report(StageScanning, hashed, len(todo))
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if first != nil || len(r.inUse) == 0 {
		return out, first
	}
	return r.withoutInUse(out)
}

// withoutInUse puts the files in use as they are in the version you are on,
// and leaves out those it doesn't have.
func (r *Repo) withoutInUse(files []FileEntry) ([]FileEntry, error) {
	sort.Strings(r.inUse)
	var head map[string]FileEntry
	if id := r.Head(); id != "" {
		m, err := r.Load(id)
		if err != nil {
			return nil, err
		}
		head = m.FileMap()
	}
	skip := map[string]bool{}
	for _, p := range r.inUse {
		skip[p] = true
	}
	out := files[:0]
	for _, f := range files {
		if !skip[f.Path] {
			out = append(out, f)
		} else if h, ok := head[f.Path]; ok {
			out = append(out, h)
		}
	}
	return out, nil
}

// FilesInUseError: files another program holds stop a step that rewrites
// the project's files (it can't tell whether they have changes).
type FilesInUseError struct{ Paths []string }

func (e *FilesInUseError) Error() string {
	return fmt.Sprintf("%s is in use by another program (Live writing a Freeze file?): close it, or wait until it is free, and try again", strings.Join(e.Paths, ", "))
}

// InUse lists the files the last look at the folder couldn't read because
// another program holds them (relative, sorted).
func (r *Repo) InUse() []string { return append([]string(nil), r.inUse...) }
