//go:build nightly

package remote

// Cleaning up hosted teams' storage (and early uploads to them) is on the
// Nightly channel while it's new.
func init() { HostedCleanup = true }
