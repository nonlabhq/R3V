package desktop

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/nonlabhq/r3v/internal/project"
	"github.com/nonlabhq/r3v/internal/store"
	"github.com/nonlabhq/r3v/internal/teams"
)

// A project's history as a Git repository (docs/design/git-export.md),
// from project Settings → General → Export; in the Nightly build while
// it's new. Where each project was last exported is kept on this computer.

// GitExportChoice is how to export: as the dialog's choices.
type GitExportChoice struct {
	Full     bool   `json:"full"`     // every version a commit
	Archived bool   `json:"archived"` // archived branches too
	Line     string `json:"line"`     // only this branch's line ("" every branch)
	Large    string `json:"large"`    // "lfs" (""), "git", "leave"
	LargeAt  int64  `json:"largeAt"`  // bytes (0: 50 MB)
}

// GitExportInfo is what project Settings shows of exporting: whether this
// build does, whether git is installed, and the last export (its folder
// still one).
type GitExportInfo struct {
	Available bool             `json:"available"`
	HasGit    bool             `json:"hasGit"`
	Folder    string           `json:"folder"` // "" none
	Time      string           `json:"time"`
	Choice    *GitExportChoice `json:"choice"`
}

type gitExportKept struct {
	Root   string `json:"root"`
	Folder string `json:"folder"`
	Time   string `json:"time"`
}

var gitExportMu sync.Mutex

var errNoGitExport = errors.New("this project hasn't been exported as a Git repository here yet")

func gitExportsFile() string { return filepath.Join(teams.Dir(), "git-exports.json") }

func readGitExports() map[string]gitExportKept {
	all := map[string]gitExportKept{}
	if data, err := os.ReadFile(gitExportsFile()); err == nil {
		json.Unmarshal(data, &all)
	}
	return all
}

// GitExportInfo says what project root's Export offers.
func (a *App) GitExportInfo(root string) (*GitExportInfo, error) {
	info := &GitExportInfo{Available: project.GitExport}
	if !info.Available {
		return info, nil
	}
	_, err := exec.LookPath("git")
	info.HasGit = err == nil
	gitExportMu.Lock()
	k, ok := readGitExports()[openWithKey(root)]
	gitExportMu.Unlock()
	if !ok {
		return info, nil
	}
	r, err := project.Open(root)
	if err != nil {
		return nil, err
	}
	// (a folder moved, deleted, or exported from elsewhere since: none)
	if o, pid, err := project.GitExported(k.Folder); err == nil && pid == r.Config.ProjectID {
		info.Folder, info.Time = k.Folder, k.Time
		info.Choice = &GitExportChoice{Full: o.Full, Archived: o.Archived, Line: o.Line, Large: o.Large, LargeAt: o.LargeAt}
	}
	return info, nil
}

// ExportGit exports project root's history into folder (a new or empty
// one, or one it was exported to), how is chosen; how it goes comes as
// "progress" events. Read as it is, without waiting for another program.
func (a *App) ExportGit(root, folder string, c GitExportChoice) (*project.GitExportResult, error) {
	r, err := project.Open(root)
	if err != nil {
		return nil, err
	}
	var done func()
	r.OnProgress, done = a.progressFor(root)
	defer done()
	res, err := r.ExportGit(folder, project.GitExportOptions{Full: c.Full, Archived: c.Archived, Line: c.Line, Large: c.Large, LargeAt: c.LargeAt})
	if err != nil {
		return nil, err
	}
	gitExportMu.Lock()
	defer gitExportMu.Unlock()
	all := readGitExports()
	all[openWithKey(root)] = gitExportKept{Root: root, Folder: folder, Time: time.Now().UTC().Format(time.RFC3339)}
	if data, err := json.MarshalIndent(all, "", " "); err == nil {
		store.WriteAtomic(gitExportsFile(), bytes.NewReader(data))
	}
	return res, nil
}

// ExportGitAgain exports project root again into the folder it was last
// exported to, as it was then: what is new is added.
func (a *App) ExportGitAgain(root string) (*project.GitExportResult, error) {
	info, err := a.GitExportInfo(root)
	if err != nil {
		return nil, err
	}
	if info.Folder == "" || info.Choice == nil {
		return nil, errNoGitExport
	}
	return a.ExportGit(root, info.Folder, *info.Choice)
}
