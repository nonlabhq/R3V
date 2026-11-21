package cli

import (
	"flag"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nonlabhq/r3v/internal/project"
)

// cmdExportGit: r3v export-git, the project's history as a Git repository
// (docs/design/git-export.md); in the Nightly build while it's new
// (gitexport_nightly.go).
func cmdExportGit(args []string) error {
	fs := flag.NewFlagSet("export-git", flag.ContinueOnError)
	full := fs.Bool("full", false, "every version a commit of its own (default: an agent's versions in one step are one commit)")
	archived := fs.Bool("archived", false, "archived branches too (refs/archive/<key>)")
	noLFS := fs.Bool("no-lfs", false, "large and binary files into Git itself (default: Git LFS)")
	noLarge := fs.Bool("no-large", false, "leave large files out (kept in R3V)")
	largeAt := fs.String("large-at", "50MB", "from what size a file is large (e.g. 20MB)")
	line := fs.String("line", "", "only this branch's main line (e.g. main): a merge one commit, no other branches")
	var branches multiFlag
	fs.Var(&branches, "branch", "only this branch (and what it comes from); again for more")
	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 || (*noLFS && *noLarge) || (*line != "" && (*archived || len(branches) > 0)) {
		return usageError("usage: r3v export-git <folder> [--full] [--archived] [--branch NAME… | --line BRANCH] [--no-lfs | --no-large] [--large-at SIZE]")
	}
	at, err := parseSize(*largeAt)
	if err != nil {
		return usageError("--large-at: %v", err)
	}
	r, err := openRead()
	if err != nil {
		return err
	}
	o := project.GitExportOptions{Full: *full, Archived: *archived, LargeAt: at}
	switch {
	case *noLFS:
		o.Large = project.LargeInGit
	case *noLarge:
		o.Large = project.LargeLeave
	}
	if *line != "" {
		if o.Line, err = r.ResolveBranch(*line); err != nil {
			return err
		}
	}
	for _, b := range branches {
		key, err := r.ResolveBranch(b)
		if err != nil {
			return err
		}
		o.Branches = append(o.Branches, key)
	}
	dir, err := filepath.Abs(pos[0])
	if err != nil {
		return err
	}
	res, err := r.ExportGit(dir, o)
	if err != nil {
		return err
	}
	result("export-git", res, func() {
		fmt.Printf("exported to %s: %s (%s), %s, %s\n", res.Folder, plural(res.Commits, "commit", "commits"),
			plural(res.Versions, "version", "versions"), plural(res.Branches, "branch", "branches"), plural(res.Tags, "tag", "tags"))
		if res.Downloaded > 0 {
			fmt.Printf("got %.1f MB from the team for it\n", float64(res.Downloaded)/(1<<20))
		}
		if res.InLFS > 0 {
			fmt.Printf("%s in Git LFS: push them with `git lfs push --all <remote>` (and git-lfs installed where it's cloned)\n", plural(res.InLFS, "file", "files"))
		}
		if res.LeftOut > 0 {
			fmt.Printf("%s left out (large): kept in R3V\n", plural(res.LeftOut, "file", "files"))
		}
		if res.Waiting > 0 {
			fmt.Printf("%s of agents' steps still going on: exported once those are over (export again later)\n", plural(res.Waiting, "version", "versions"))
		}
		if !res.First && res.Commits > 0 {
			fmt.Println("the folder's own files are as they were: `git checkout` there for the newest")
		}
	})
	return nil
}

// multiFlag is a flag given again for more values.
type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

// parseSize reads "50MB", "1GB", "800KB" or bytes.
func parseSize(s string) (int64, error) {
	t := strings.ToUpper(strings.TrimSpace(s))
	mult := int64(1)
	for _, u := range []struct {
		suffix string
		n      int64
	}{{"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10}, {"B", 1}} {
		if strings.HasSuffix(t, u.suffix) {
			t, mult = strings.TrimSpace(strings.TrimSuffix(t, u.suffix)), u.n
			break
		}
	}
	n, err := strconv.ParseFloat(t, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%q isn't a size (e.g. 50MB)", s)
	}
	return int64(n * float64(mult)), nil
}
