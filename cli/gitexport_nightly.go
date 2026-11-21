//go:build nightly

package cli

// Exporting as a Git repository, on the Nightly channel while it's new.
func init() {
	extraCommands["export-git"] = cmdExportGit
	jsonCommands["export-git"] = true
	extraUsage += `
a project as a Git repository (Nightly):
  export-git <folder> [--full] [--archived] [--branch NAME… | --line BRANCH] [--no-lfs | --no-large] [--large-at SIZE]
                                         the history as commits, branches and tags (run again: adds
                                         what's new); an agent's versions in one step are one commit
                                         unless --full; --line main: only main's line, a merge one
                                         commit; large and binary files in Git LFS
`
}
