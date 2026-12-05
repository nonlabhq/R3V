//go:build !windows

package desktop

import (
	"errors"
	"io/fs"
	"os"
)

// renameNoReplace moves src to dst, failing when dst exists. Where file
// names ignore case (a Mac), dst "exists" when only the case changes: it
// is src itself, and the rename goes on.
func renameNoReplace(src, dst string) error {
	if d, err := os.Lstat(dst); err == nil {
		if s, err := os.Lstat(src); err != nil || !os.SameFile(s, d) {
			return fs.ErrExist
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Rename(src, dst)
}

func inUseErr(error) bool { return false }
