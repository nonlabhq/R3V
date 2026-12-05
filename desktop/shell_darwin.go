package desktop

import "os/exec"

// shellOpen opens a file or folder like double-clicking it in Finder.
func shellOpen(path string) error { return exec.Command("/usr/bin/open", path).Run() }

// shellSelect opens Finder with the file selected.
func shellSelect(path string) error { return exec.Command("/usr/bin/open", "-R", path).Run() }

// shellEdit opens a text file in its editor, or the default text editor
// when no program is set for its type (e.g. .yaml on a fresh Mac).
func shellEdit(path string) error {
	if err := shellOpen(path); err == nil {
		return nil
	}
	return exec.Command("/usr/bin/open", "-t", path).Run()
}
