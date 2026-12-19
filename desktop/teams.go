package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nonlabhq/r3v/internal/backup"
	"github.com/nonlabhq/r3v/internal/cloud"
	"github.com/nonlabhq/r3v/internal/health"
	"github.com/nonlabhq/r3v/internal/liveenv"
	"github.com/nonlabhq/r3v/internal/project"
	"github.com/nonlabhq/r3v/internal/remote"
	"github.com/nonlabhq/r3v/internal/teams"
)

// ChooseFolder asks the user for a folder ("" when cancelled).
func (a *App) ChooseFolder(title string) (string, error) {
	if a.pickDir == nil {
		return "", errors.New("folder picker not available")
	}
	return a.pickDir(title)
}

// --- data for the frontend ---

type TeamSummary struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Address   string `json:"address"`
	IsStorage bool   `json:"isStorage"`
	// Who this computer is in the team ("" until chosen).
	MemberID   string `json:"memberId"`
	MemberName string `json:"memberName"`
	// KeysUnreadable: this computer can't read the team's keys (settings
	// copied from another computer or Windows user).
	KeysUnreadable bool `json:"keysUnreadable"`
	// ShareSetup: this computer shares its setup with the team;
	// CanShareSetup: the team's storage keeps setups (a backend an extension
	// added may not).
	ShareSetup    bool `json:"shareSetup"`
	CanShareSetup bool `json:"canShareSetup"`
	// Preupload: big files go up in the background before they're
	// committed (on this computer); CanPreupload: the team's storage takes
	// them (a team's own, or R3V Cloud's).
	Preupload    bool `json:"preupload"`
	CanPreupload bool `json:"canPreupload"`
	// AskShareSetup: the app should ask whether to share it (not chosen yet).
	AskShareSetup bool `json:"askShareSetup"`
	// BackupFailing: this computer's backups of the team have failed for a
	// while (see BackupInfo).
	BackupFailing bool `json:"backupFailing"`
	// Looks: the team keeps pictures, icons and colours.
	Looks bool `json:"looks"`
	// Icon, Color and Picture: how the team shows (names, "" for the app's
	// pick; Picture a data: URL, "" for none), as it last gave them.
	Icon    string `json:"icon"`
	Color   string `json:"color"`
	Picture string `json:"picture"`
	// Moving: the team is moving to R3V Cloud (no shares meanwhile).
	// MovedTo: it moved there (the hosted team's address); MovedToTeam:
	// that team's id here, once this computer has joined it.
	Moving      bool   `json:"moving"`
	MovedTo     string `json:"movedTo"`
	MovedToTeam string `json:"movedToTeam"`
	// Hosted: kept by R3V-Cloud (people and access managed there);
	// SignedOut: this computer isn't signed in to it.
	Hosted    bool `json:"hosted"`
	SignedOut bool `json:"signedOut"`
	// TestService: a hosted team on another service than this build's (the
	// test service, api-dev, before R3V Cloud's own): to move from.
	TestService bool `json:"testService"`
	// NoAccess: a hosted team the account signed in isn't in (any more): it
	// stays, with its projects, until removed.
	NoAccess bool `json:"noAccess"`
	// CanArchive: this computer may archive the team's projects and bring
	// them back (docs/design/archive.md): anyone on a team's own storage,
	// an R3V Cloud team's admins (known once the team is asked).
	CanArchive bool `json:"canArchive"`
	// CanEditSections: this computer may make, change and fill the team's
	// sections (docs/design/sections.md), as CanArchive.
	CanEditSections bool `json:"canEditSections"`
	// CanCleanUp: this computer may clean up the team's storage: anyone on
	// a team's own storage, an R3V Cloud team's owners and admins (known
	// once the team is asked).
	CanCleanUp bool `json:"canCleanUp"`
}

// TeamProject is a project as the sidebar shows it.
type TeamProject struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Root string `json:"root"`
	// Status: "downloaded" (folder here), "remote" (on the team only),
	// "missing" (downloaded before, folder not found), "local" (no team).
	Status string `json:"status"`
	Branch string `json:"branch"`
	// BranchLabel: what people called the branch, as last asked ("": its key).
	BranchLabel string `json:"branchLabel"`
	// Icon and Color: how the team shows it (names; "" for the app's pick);
	// Picture: its own picture (a data: URL; "" for none), over the icon.
	Icon    string `json:"icon"`
	Color   string `json:"color"`
	Picture string `json:"picture"`
	// Workspace: an agent's workspace of a project, shown as a project
	// (OpenWorkspace); MainRoot is the project's main copy.
	Workspace bool   `json:"workspace"`
	MainRoot  string `json:"mainRoot"`
	// Archived: the team archived it (docs/design/archive.md): out of the
	// left panel, listed under Archived in the team's home.
	Archived bool `json:"archived"`
	// Section and SectionName: the team's section it's in ("": none).
	Section     string `json:"section"`
	SectionName string `json:"sectionName"`
	// Shared: the team lists it (it was shared): only then can it go in a
	// section (the team's record names the team's projects).
	Shared bool `json:"shared"`
}

type Overview struct {
	Author      string        `json:"author"`
	Teams       []TeamSummary `json:"teams"`
	CurrentTeam string        `json:"currentTeam"`
	Projects    []TeamProject `json:"projects"` // of the current team
	TeamError   string        `json:"teamError"`
	// TeamChecked: the team was asked (its projects not downloaded here are
	// listed, TeamError says if it couldn't be reached); LocalOverview
	// doesn't ask it.
	TeamChecked bool `json:"teamChecked"`
	// Archive: this build archives projects (every build since 0.2.2).
	Archive bool `json:"archive"`
	// Sections: the current team's, in its order (as last read when it
	// isn't asked); SectionsOn: this build has them (every build since
	// 0.2.2).
	Sections   []SectionView `json:"sections"`
	SectionsOn bool          `json:"sectionsOn"`
}

func teamSummary(t teams.Team) TeamSummary {
	svc, hosted := cloud.Hosted(t)
	s := TeamSummary{Hosted: hosted, SignedOut: hosted && !cloud.SignedIn(svc), TestService: hosted && svc != cloud.Service(), ID: t.ID, Name: t.Name, Address: t.Remote.Display(), IsStorage: t.Remote.IsStorage(),
		MemberID: t.MemberID, MemberName: t.MemberName, KeysUnreadable: t.KeysUnreadable,
		ShareSetup: t.ShareSetup && t.Remote.IsStorage(), CanShareSetup: t.Remote.IsStorage(),
		Preupload: !t.NoPreupload && (t.Remote.IsStorage() || hosted && remote.HostedCleanup), CanPreupload: t.Remote.IsStorage() || hosted && remote.HostedCleanup,
		CanCleanUp:    t.Remote.IsStorage(),
		AskShareSetup: t.Remote.IsStorage() && t.MemberID != "" && !t.SetupAsked && !t.ShareSetup,
		BackupFailing: backup.Failing(t.Backup), Looks: remote.Looks}
	if remote.Looks && t.Look != nil {
		s.Icon, s.Color, s.Picture = t.Look.Icon, t.Look.Color, dataURL(readPicture(t.Look.Picture))
	}
	return s
}

func folderProject(root, status string) TeamProject {
	p := TeamProject{Root: root, Status: status, Name: filepath.Base(root)}
	if r, err := project.Open(root); err == nil && r.Root == root {
		p.ID, p.Name, p.Branch = r.Config.ProjectID, r.Config.Name, r.BranchName()
		p.BranchLabel = branchRecords(r, false)[p.Branch].Name
	} else if status != "remote" {
		p.Status = "missing"
	}
	return p
}

// Overview is everything the sidebar and onboarding need.
func (a *App) Overview() (*Overview, error) { return a.overview(true) }

// LocalOverview is Overview without asking the team (no network): what the
// app shows at once while Overview asks it, which can take a while when the
// team can't be reached.
func (a *App) LocalOverview() (*Overview, error) { return a.overview(false) }

func (a *App) overview(askTeam bool) (*Overview, error) {
	store, err := teams.Load()
	if err != nil {
		return nil, err
	}
	// Every project is a team's: with "local" or no team picked, the
	// first team is shown.
	if store.Find(store.Current) == nil && len(store.Teams) > 0 {
		if s, err := teams.Update(func(s *teams.Store) error {
			if s.Find(s.Current) == nil && len(s.Teams) > 0 {
				s.Current = s.Teams[0].ID
			}
			return nil
		}); err == nil {
			store = s
		}
	}
	ov := &Overview{Author: store.Author, CurrentTeam: store.Current, Teams: []TeamSummary{},
		Projects: []TeamProject{}, Archive: remote.ProjectArchive, Sections: []SectionView{}, SectionsOn: remote.ProjectSections}
	for _, t := range store.Teams {
		s := teamSummary(t)
		s.CanArchive = remote.ProjectArchive && !s.Hosted
		s.CanEditSections = remote.ProjectSections && !s.Hosted
		ov.Teams = append(ov.Teams, s)
	}
	t := store.Find(store.Current)
	if t == nil {
		return ov, nil
	}
	// Downloaded projects first (known even when offline), then the team's list.
	seen := map[string]int{} // project id -> index in ov.Projects
	ov.Projects = downloadedProjects(store, t.ID, seen)
	// The team's projects not downloaded here: as the team lists them, or as
	// it did last time while it isn't asked or can't be reached (the app
	// shows them, not to be downloaded until it can).
	addRemote := func(ps []remote.Project, fresh bool) {
		for _, p := range ps {
			i, ok := seen[p.ID]
			if !ok {
				i = len(ov.Projects)
				seen[p.ID] = i
				ov.Projects = append(ov.Projects, TeamProject{ID: p.ID, Name: p.Name, Status: "remote"})
			}
			ov.Projects[i].Shared = true
			if remote.Looks {
				ov.Projects[i].Icon, ov.Projects[i].Color = p.Icon, p.Color
				ov.Projects[i].Picture = dataURL(readPicture(p.Picture))
			}
			if ok && fresh && p.Name != "" && ov.Projects[i].Name != p.Name {
				// The team's name wins (someone renamed it, or the folder is
				// gone); the copy here takes it on.
				ov.Projects[i].Name = p.Name
				if ov.Projects[i].Status == "downloaded" {
					go a.adoptName(ov.Projects[i].Root, p.Name)
				}
			}
		}
	}
	if !askTeam {
		addRemote(lastTeamProjects(t.ID), false)
		archivedOf(ov.Projects, lastArchived(t.ID))
		ov.Sections = lastSections(t.ID)
		sectionsOf(ov.Projects, ov.Sections)
		sortProjects(ov.Projects)
		ov.Projects = append(ov.Projects, openedWorkspaces(store, ov.Projects)...) // (after the projects: the page puts each by its own)
		return ov, nil
	}
	ov.TeamChecked = true
	b, err := t.Open()
	if err == nil {
		// Follow the team's name when whoever runs it renames it; and say
		// when it's moving, or moved, to R3V Cloud.
		if info, err := b.Info(); err == nil {
			synced := teams.SyncTeamName(t.ID, info.Name)
			for i := range ov.Teams {
				if ov.Teams[i].ID != t.ID {
					continue
				}
				if synced {
					ov.Teams[i].Name = info.Name
				}
				if remote.Looks {
					look := teams.TeamLook{Icon: info.Icon, Color: info.Color, Picture: info.Picture}
					fetchPicture(b, remote.PicturesOf("team", ""), info.Picture)
					teams.SyncTeamLook(t.ID, look)
					ov.Teams[i].Icon, ov.Teams[i].Color, ov.Teams[i].Picture = look.Icon, look.Color, dataURL(readPicture(look.Picture))
				}
				// (an R3V Cloud team's role asks the service: only now)
				ov.Teams[i].CanArchive = remote.ProjectArchive && canEditWorkflow(t)
				ov.Teams[i].CanEditSections = remote.ProjectSections && canEditWorkflow(t)
				if ov.Teams[i].Hosted && remote.HostedCleanup {
					ov.Teams[i].CanCleanUp = isAdmin(myRole(t))
				}
				ov.Teams[i].Moving = info.Moving != nil
				ov.Teams[i].MovedTo = info.MovedTo
				if to := store.FindByURL(info.MovedTo); info.MovedTo != "" && to != nil {
					ov.Teams[i].MovedToTeam = to.ID
				}
			}
		}
	}
	var ps []remote.Project
	if err == nil {
		ps, err = b.Projects()
	}
	if err != nil {
		ov.TeamError = err.Error()
		addRemote(lastTeamProjects(t.ID), false)
	} else {
		rememberTeamProjects(t.ID, ps)
		if remote.Looks {
			for _, p := range ps {
				fetchPicture(b, remote.PicturesOf("project", p.ID), p.Picture)
			}
		}
		addRemote(ps, true)
	}
	// The team-level records (unread: as last read, as the team's projects are).
	if err == nil {
		if archived, err := remote.ArchivedProjects(b); err == nil {
			a.followArchived(store, t.ID, archived)
		}
		if ss, err := remote.Sections(b); err == nil && remote.ProjectSections {
			rememberSections(t.ID, sectionViews(ss))
		}
	}
	archivedOf(ov.Projects, lastArchived(t.ID))
	ov.Sections = lastSections(t.ID)
	sectionsOf(ov.Projects, ov.Sections)
	sortProjects(ov.Projects)
	ov.Projects = append(ov.Projects, openedWorkspaces(store, ov.Projects)...) // (after the projects: the page puts each by its own)
	return ov, nil
}

// downloadedProjects are team teamID's projects on this computer; seen
// gets their ids (to their index).
func downloadedProjects(store *teams.Store, teamID string, seen map[string]int) []TeamProject {
	out := []TeamProject{}
	prefix := teamID + "/"
	for key, root := range store.Projects {
		if strings.HasPrefix(key, prefix) {
			p := folderProject(root, "downloaded")
			if p.ID == "" {
				p.ID = strings.TrimPrefix(key, prefix)
			}
			seen[p.ID] = len(out)
			out = append(out, p)
		}
	}
	return out
}

// TeamProjects is a team's projects, for looking across teams.
type TeamProjects struct {
	Team     string        `json:"team"`
	Projects []TeamProject `json:"projects"`
}

// AllProjects lists every team's projects as this computer knows them,
// without asking the teams (no network): the ones here, and the rest as
// each team last listed them (the quick launcher looks across teams).
func (a *App) AllProjects() ([]TeamProjects, error) {
	store, err := teams.Load()
	if err != nil {
		return nil, err
	}
	out := []TeamProjects{}
	for _, t := range store.Teams {
		seen := map[string]int{}
		ps := downloadedProjects(store, t.ID, seen)
		for _, p := range lastTeamProjects(t.ID) {
			if i, ok := seen[p.ID]; ok {
				if remote.Looks {
					ps[i].Icon, ps[i].Color, ps[i].Picture = p.Icon, p.Color, dataURL(readPicture(p.Picture))
				}
				continue
			}
			tp := TeamProject{ID: p.ID, Name: p.Name, Status: "remote"}
			if remote.Looks {
				tp.Icon, tp.Color, tp.Picture = p.Icon, p.Color, dataURL(readPicture(p.Picture))
			}
			ps = append(ps, tp)
		}
		archivedOf(ps, lastArchived(t.ID))
		sectionsOf(ps, lastSections(t.ID))
		sortProjects(ps)
		out = append(out, TeamProjects{Team: t.ID, Projects: ps})
	}
	return out, nil
}

func sortProjects(ps []TeamProject) {
	sort.SliceStable(ps, func(i, j int) bool { return strings.ToLower(ps[i].Name) < strings.ToLower(ps[j].Name) })
}

func (a *App) SetAuthor(name string) error {
	_, err := teams.Update(func(s *teams.Store) error {
		s.Author = strings.TrimSpace(name)
		return nil
	})
	return err
}

// updateTeam changes team id in the settings (see teams.Update) and returns
// it as saved.
func updateTeam(id string, fn func(*teams.Store, *teams.Team) error) (teams.Team, error) {
	var out teams.Team
	_, err := teams.Update(func(s *teams.Store) error {
		t := s.Find(id)
		if t == nil {
			return errors.New("unknown team")
		}
		if err := fn(s, t); err != nil {
			return err
		}
		out = *t
		return nil
	})
	return out, err
}

// TeamMembers lists a team's members (to pick yourself on a new computer).
func (a *App) TeamMembers(teamID string) ([]remote.Member, error) {
	store, err := teams.Load()
	if err != nil {
		return nil, err
	}
	t := store.Find(teamID)
	if t == nil {
		return nil, errors.New("unknown team")
	}
	b, err := t.Open()
	if err != nil {
		return nil, err
	}
	return b.Members()
}

// SetIdentity sets who this computer is in a team: an existing member
// (memberID, e.g. the same person on another computer) or a new one
// (memberID ""). The name goes to the team's member list, so everyone sees
// it on all of that member's versions, old ones included.
func (a *App) SetIdentity(teamID, memberID, name string) (TeamSummary, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return TeamSummary{}, errors.New("a name needs 1 to 100 characters")
	}
	store, err := teams.Load()
	if err != nil {
		return TeamSummary{}, err
	}
	t := store.Find(teamID)
	if t == nil {
		return TeamSummary{}, errors.New("unknown team")
	}
	if memberID == "" {
		memberID = teams.NewID(16)
	}
	if !remote.ValidMemberID(memberID) {
		return TeamSummary{}, errors.New("invalid member id")
	}
	b, err := t.Open()
	if err != nil {
		return TeamSummary{}, err
	}
	if err := remote.RenameMember(b, memberID, name); err != nil {
		return TeamSummary{}, err
	}
	saved, err := updateTeam(teamID, func(s *teams.Store, t *teams.Team) error {
		t.MemberID, t.MemberName = memberID, name
		if s.Author == "" {
			s.Author = name
		}
		return nil
	})
	if err != nil {
		return TeamSummary{}, err
	}
	forgetNames(saved.Remote.URL)
	if saved.ShareSetup {
		go shareSetup(saved, health.SetupFrom(liveenv.Read(), time.Now()))
	}
	if saved.Backup != nil { // set up before the name (creating a team)
		go backup.Announce(saved)
	}
	go shareLookWith(saved)
	return teamSummary(saved), nil
}

// ConnectTeam adds a team (its connection code) and makes it the current one.
func (a *App) ConnectTeam(address string) (TeamSummary, error) {
	t, err := project.Connect(address)
	if err != nil {
		return TeamSummary{}, err
	}
	if err := a.SelectTeam(t.ID); err != nil {
		return TeamSummary{}, err
	}
	return teamSummary(*t), nil
}

func (a *App) SelectTeam(id string) error {
	_, err := updateTeam(id, func(s *teams.Store, _ *teams.Team) error {
		s.Current = id
		return nil
	})
	return err
}

func (a *App) RenameTeam(id, name string) error {
	t, err := updateTeam(id, func(s *teams.Store, _ *teams.Team) error {
		return s.Rename(id, name)
	})
	if err != nil {
		return err
	}
	if !t.CustomName { // back to the team's own name
		if b, err := t.Open(); err == nil {
			if info, err := b.Info(); err == nil {
				teams.SyncTeamName(id, info.Name)
			}
		}
	}
	return nil
}

// RenameTeamForEveryone changes the team's own name, in its storage; every
// member's R3V follows it.
func (a *App) RenameTeamForEveryone(id, name string) error {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return errors.New("a team name needs 1 to 100 characters")
	}
	store, err := teams.Load()
	if err != nil {
		return err
	}
	t := store.Find(id)
	if t == nil {
		return errors.New("unknown team")
	}
	if svc, ok := cloud.Hosted(*t); ok {
		// The service keeps a hosted team's name (everyone gets it from
		// there): one call, so it is renamed or it isn't, never half.
		if err := cloud.RenameTeam(svc, cloud.TeamID(t.Remote.URL), name); err != nil {
			return err
		}
	} else {
		b, err := t.Open()
		if err != nil {
			return err
		}
		if err := remote.Rename(b, name); err != nil {
			return err
		}
	}
	_, err = updateTeam(id, func(_ *teams.Store, t *teams.Team) error {
		t.Name, t.CustomName = name, false
		return nil
	})
	return err
}

// RemoveTeam disconnects this computer from a team. With keepProjects its
// downloaded projects move to Local (their versions stay, and they can be
// committed to here or reconnected later); otherwise they are no longer
// listed. With fullHistory the files of older versions that are only in the
// team's storage are downloaded first. Project folders always stay on disk.
func (a *App) RemoveTeam(id string, keepProjects, fullHistory bool) error {
	store, err := teams.Load()
	if err != nil {
		return err
	}
	// (a hosted team the account isn't in: its storage won't let us in)
	gone := false
	if t := store.Find(id); t != nil {
		gone = t.NoAccess
	}
	// The projects first: moving them to Local downloads what they need from
	// the team's storage, which a hosted team no longer lets in once left.
	for key, root := range store.Projects {
		if !strings.HasPrefix(key, id+"/") {
			continue
		}
		a.stopWatch(root)
		if keepProjects {
			if err := a.detach(root, fullHistory, gone); err != nil {
				return err
			}
		}
	}
	// Then a hosted team is left on the service too; otherwise it would come
	// back with the next look at the account's teams. (Failing, it stays
	// listed: removing it again tries again.)
	if t := store.Find(id); t != nil {
		if svc, ok := cloud.Hosted(*t); ok && cloud.SignedIn(svc) && !t.NoAccess {
			if err := cloud.Leave(svc, cloud.TeamID(t.Remote.URL)); err != nil {
				return err
			}
		}
	}
	_, err = teams.Update(func(s *teams.Store) error {
		s.Remove(id)
		return nil
	})
	return err
}

// detach makes a downloaded team project one kept on this computer only:
// the project forgets the team's address (keeping its id, so it can be
// reconnected) and is listed under Local. Its current version is made
// complete here first, and with fullHistory every older one too (else those
// keep needing the team's storage). The downloads happen before the
// settings are changed (they can take long).
// gone: the team's storage refuses us for good (a hosted team the account
// isn't in): what can't be downloaded stays out, the rest is kept as asked.
func (a *App) detach(root string, fullHistory, gone bool) error {
	a.stopWatch(root)
	unlisted := func(local string) error {
		_, err := teams.Update(func(s *teams.Store) error {
			for key, p := range s.Projects {
				if p == root {
					delete(s.Projects, key)
				}
			}
			if local != "" {
				s.AddLocal(local)
			}
			return nil
		})
		return err
	}
	r, unlock, err := a.open(root)
	if err != nil {
		return unlisted("") // the folder is gone: nothing to keep
	}
	defer unlock()
	if r.Config.Remote != nil {
		if err := r.PrepareDetach(fullHistory); err != nil && !(gone && errors.Is(err, remote.ErrForbidden)) {
			return fmt.Errorf("%s: %w", filepath.Base(root), err)
		}
	}
	r.Config.Remote = nil
	if err := r.SaveConfig(); err != nil {
		return err
	}
	return unlisted(r.Root)
}

// FoundProject is a project on this computer that belongs to a team.
type FoundProject struct {
	Root string `json:"root"`
	Name string `json:"name"`
}

// TeamProjectsHere lists Local projects that are the team's (e.g. kept when
// this computer disconnected from it), to offer reconnecting them.
func (a *App) TeamProjectsHere(teamID string) ([]FoundProject, error) {
	store, err := teams.Load()
	if err != nil {
		return nil, err
	}
	t := store.Find(teamID)
	if t == nil {
		return nil, errors.New("unknown team")
	}
	b, err := t.Open()
	if err != nil {
		return nil, err
	}
	projects, err := b.Projects()
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	for _, p := range projects {
		ids[p.ID] = true
	}
	out := []FoundProject{}
	for _, root := range store.Local {
		if r, err := project.Open(root); err == nil && ids[r.Config.ProjectID] {
			name := r.Config.Name
			if name == "" {
				name = filepath.Base(root)
			}
			out = append(out, FoundProject{Root: root, Name: name})
		}
	}
	return out, nil
}

// ReconnectProjects puts Local projects back in their team (see
// TeamProjectsHere).
func (a *App) ReconnectProjects(teamID string, roots []string) error {
	for _, root := range roots {
		if _, err := a.AddProjectToTeam(teamID, root); err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(root), err)
		}
	}
	return nil
}

// DownloadSize is the size of a team project's latest version, shown
// before downloading it.
type DownloadSize struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

// ProjectDownloadSize reads the size of a team project's latest version.
func (a *App) ProjectDownloadSize(teamID, projectID string) (DownloadSize, error) {
	store, err := teams.Load()
	if err != nil {
		return DownloadSize{}, err
	}
	t := store.Find(teamID)
	if t == nil {
		return DownloadSize{}, errors.New("unknown team")
	}
	s, err := project.SizeOnTeam(t, projectID)
	if err != nil {
		return DownloadSize{}, err
	}
	return DownloadSize{Files: s.Files, Bytes: s.Bytes}, nil
}

// DownloadProject downloads a team project into parent/<name> Project.
func (a *App) DownloadProject(teamID, projectID, parent string) (TeamProject, error) {
	store, err := teams.Load()
	if err != nil {
		return TeamProject{}, err
	}
	t := store.Find(teamID)
	if t == nil {
		return TeamProject{}, errors.New("unknown team")
	}
	b, err := t.Open()
	if err != nil {
		return TeamProject{}, err
	}
	list, err := b.Projects()
	if err != nil {
		return TeamProject{}, err
	}
	name := ""
	for _, p := range list {
		if p.ID == projectID {
			name = p.Name
		}
	}
	if name == "" {
		return TeamProject{}, errors.New("the project is no longer on the team")
	}
	dir := filepath.Join(parent, name+" Project")
	report, done := a.progressFor(dir)
	r, _, err := project.CloneFromTeam(t, projectID, dir, store.Author, report)
	done()
	if err != nil {
		return TeamProject{}, err
	}
	r.EnsureRules() // a project from before the rules' file: shown as a change
	a.startWatch(r.Root)
	return folderProject(r.Root, "downloaded"), nil
}

// AddProjectToTeam starts tracking an Ableton project folder as part of a
// team. It returns quickly; the frontend then commits and uploads the first
// version with Save, showing its progress.
func (a *App) AddProjectToTeam(teamID, folder string) (TeamProject, error) {
	folder = projectFolder(folder)
	store, err := teams.Load()
	if err != nil {
		return TeamProject{}, err
	}
	t := store.Find(teamID)
	if t == nil {
		return TeamProject{}, errors.New("unknown team")
	}
	r, err := project.Open(folder)
	switch {
	case errors.Is(err, project.ErrNotRepo):
		if r, err = project.Init(folder, store.Author); err != nil {
			return TeamProject{}, err
		}
	case err != nil:
		return TeamProject{}, err
	case r.Config.Remote != nil && teams.NormalizeURL(r.Config.Remote.URL) != t.Remote.URL:
		return TeamProject{}, fmt.Errorf("this project already belongs to another team (%s)", r.Config.Remote.URL)
	}
	unlock := a.lock(r.Root)
	release, err := r.Lock(30 * time.Second)
	if err != nil {
		unlock()
		return TeamProject{}, err
	}
	err = r.JoinTeam(t)
	if err == nil {
		_, err = r.EnsureRules() // shown with the first version's files
	}
	release()
	unlock()
	if err != nil {
		return TeamProject{}, err
	}
	// The project now lives in this team, so show that team.
	if err := a.SelectTeam(teamID); err != nil {
		return TeamProject{}, err
	}
	a.startWatch(r.Root)
	a.preuploadSoon(r.Root) // its big files can start going up now
	return folderProject(r.Root, "downloaded"), nil
}

// projectFolder is the project a chosen folder means: picking the hidden
// .r3v folder (the folder dialog opens where it was last, and lists it
// first) or a folder inside it means its project.
func projectFolder(folder string) string {
	clean := filepath.Clean(folder)
	parts := strings.Split(clean, string(filepath.Separator))
	for i, p := range parts {
		if strings.EqualFold(p, ".r3v") && i > 0 {
			return strings.Join(parts[:i], string(filepath.Separator))
		}
	}
	return clean
}

// LocateProject points a team project at a folder that was moved.
func (a *App) LocateProject(teamID, projectID, folder string) (TeamProject, error) {
	folder = projectFolder(folder)
	r, err := project.Open(folder)
	if err != nil {
		return TeamProject{}, err
	}
	if r.Config.ProjectID != projectID {
		return TeamProject{}, errors.New("that folder holds a different project")
	}
	if _, err := teams.Update(func(s *teams.Store) error {
		s.SetProjectRoot(teamID, projectID, r.Root)
		return nil
	}); err != nil {
		return TeamProject{}, err
	}
	a.startWatch(r.Root)
	return folderProject(r.Root, "downloaded"), nil
}

// ForgetProject removes a project from the list (the folder is untouched).
func (a *App) ForgetProject(root string) error {
	a.stopWatch(root)
	_, err := teams.Update(func(s *teams.Store) error {
		for key, r := range s.Projects {
			if r == root {
				delete(s.Projects, key)
			}
		}
		s.RemoveLocal(root)
		s.RemoveWorkspace(root)
		return nil
	})
	return err
}

// DeleteProjectFromTeam removes a project from the team's storage for
// everyone. The copy on this computer (if any) is kept, with its history, as
// a project on this computer only.
func (a *App) DeleteProjectFromTeam(teamID, projectID string) error {
	store, err := teams.Load()
	if err != nil {
		return err
	}
	t := store.Find(teamID)
	if t == nil {
		return errors.New("unknown team")
	}
	b, err := t.Open()
	if err != nil {
		return err
	}
	// Deleted for everyone: first bring what isn't here yet (the copy here is
	// kept under Local with its whole history).
	if root := store.ProjectRoot(teamID, projectID); root != "" {
		if err := a.detach(root, true, false); err != nil {
			return err
		}
	}
	if err := b.DeleteProject(projectID); err != nil {
		return err
	}
	_, err = teams.Update(func(s *teams.Store) error {
		s.ForgetProject(teamID, projectID)
		return nil
	})
	return err
}

// HistoryDownloadSize is how much the files of older versions that are only
// in the team's storage weigh, for one project (root) or for every project
// of a team (teamID), to offer downloading them when leaving the team.
func (a *App) HistoryDownloadSize(root, teamID string) (int64, error) {
	roots := []string{root}
	if teamID != "" {
		store, err := teams.Load()
		if err != nil {
			return 0, err
		}
		roots = nil
		for key, r := range store.Projects {
			if strings.HasPrefix(key, teamID+"/") {
				roots = append(roots, r)
			}
		}
	}
	var total int64
	for _, rt := range roots {
		if r, err := project.Open(rt); err == nil {
			_, size, _ := r.HistoryNotHere()
			total += size
		}
	}
	return total, nil
}

// team-projects.json keeps each team's project list as last seen, so the
// app lists the team's projects at once, and while it can't be reached.
var teamProjectsMu sync.Mutex

func teamProjectsFile() string { return filepath.Join(teams.Dir(), "team-projects.json") }

func readTeamProjects() map[string][]remote.Project {
	all := map[string][]remote.Project{}
	if data, err := os.ReadFile(teamProjectsFile()); err == nil {
		json.Unmarshal(data, &all)
	}
	return all
}

func lastTeamProjects(teamID string) []remote.Project {
	teamProjectsMu.Lock()
	defer teamProjectsMu.Unlock()
	return readTeamProjects()[teamID]
}

// rememberTeamProjects keeps the team's list (as well as can be: it's only
// what the app shows while the team can't be asked).
func rememberTeamProjects(teamID string, ps []remote.Project) {
	teamProjectsMu.Lock()
	defer teamProjectsMu.Unlock()
	all := readTeamProjects()
	keep := make([]remote.Project, len(ps))
	for i, p := range ps {
		keep[i] = remote.Project{ID: p.ID, Name: p.Name, Icon: p.Icon, Color: p.Color, Picture: p.Picture}
	}
	if slices.EqualFunc(all[teamID], keep, func(a, b remote.Project) bool {
		return a.ID == b.ID && a.Name == b.Name && a.Icon == b.Icon && a.Color == b.Color && a.Picture == b.Picture
	}) {
		return // unchanged: not written every minute
	}
	all[teamID] = keep
	if data, err := json.Marshal(all); err == nil {
		os.WriteFile(teamProjectsFile(), data, 0o644)
	}
}

// AddProjectAs adds a folder R3V finds nothing of a kind it knows in (only
// documents, say), as preset says: "code" (text merged line by line, its
// .gitignore followed) or "none" (every file as it is). The choice goes
// in a .r3v.yaml, committed with the project.
func (a *App) AddProjectAs(teamID, folder, preset string) (TeamProject, error) {
	folder = projectFolder(folder)
	if err := project.ChooseKind(folder, preset); err != nil {
		return TeamProject{}, err
	}
	return a.AddProjectToTeam(teamID, folder)
}
