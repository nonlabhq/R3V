package project

import (
	"errors"
	"sort"

	"github.com/nonlabhq/r3v/internal/remote"
)

// History is the whole project's history (r3v log --all): every version
// once, newest first and each before its parents, with the team's
// branches and, when asked for, those archived.
type History struct {
	Versions []*Manifest
	Branches []BranchInfo
	Archived []ArchivedBranch // (archived: nil when not asked for)
}

// History reads the whole project's history: the versions of every team
// branch (fetched when not on this computer), this copy's own not shared
// yet, and with archived those of the branches put away too (one more
// question to the team). A version that can't be fetched leaves out what
// only it leads to.
func (r *Repo) History(archived bool) (*History, error) {
	h := &History{}
	if r.Config.Remote == nil { // (one branch: this one)
		log, err := r.Log()
		if err != nil {
			return nil, err
		}
		h.Versions = log
		h.Branches = []BranchInfo{{Name: r.BranchName(), Head: r.Head(), Current: true}}
		return h, nil
	}
	c, err := r.Client()
	if err != nil {
		return nil, err
	}
	heads, err := c.Branches(r.Config.ProjectID)
	if err != nil && !errors.Is(err, remote.ErrNotFound) {
		return nil, err
	}
	var tips []string
	for _, head := range heads {
		r.fetchSnapshots(c, head)
		tips = append(tips, head)
	}
	h.Branches = r.BranchesFrom(heads)
	sort.Slice(h.Branches, func(i, j int) bool { return h.Branches[i].Name < h.Branches[j].Name })
	if archived {
		gone, err := r.ArchivedBranches()
		if err != nil {
			return nil, err
		}
		h.Archived = []ArchivedBranch{}
		for _, b := range gone {
			r.fetchSnapshots(c, b.Head)
			tips = append(tips, b.Head)
			h.Archived = append(h.Archived, b)
		}
		sort.Slice(h.Archived, func(i, j int) bool { return h.Archived[i].Key < h.Archived[j].Key })
	}
	sort.Strings(tips) // (the same order each time)
	if h.Versions, err = r.LogAll(tips); err != nil {
		return nil, err
	}
	return h, nil
}
