//go:build nightly

package project

// Exporting as a Git repository is on the Nightly channel while it's new.
func init() { GitExport = true }
