package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/nonlabhq/r3v/internal/agentsetup"
	"github.com/nonlabhq/r3v/internal/cloud"
	"github.com/nonlabhq/r3v/internal/handlers"
	"github.com/nonlabhq/r3v/internal/project"
	"github.com/nonlabhq/r3v/internal/remote"
	"github.com/nonlabhq/r3v/internal/teams"
	"github.com/nonlabhq/r3v/internal/teamwatch"
	"github.com/nonlabhq/r3v/internal/version"
)

// App is the service the frontend calls. Every method that touches a project
// takes its folder (root) and holds that project's lock, so the background
// team watch and user actions never run at the same time.
type App struct {
	notify      func(title, body string)
	emit        func(name string, data any)
	mu          sync.Mutex              // guards locks, teamWatches, saving
	saving      map[string]*atomic.Bool // commits that can be cancelled (CancelSave)
	locks       map[string]*sync.Mutex
	teamWatches map[string]context.CancelFunc
	hidden      atomic.Bool             // the window is in the tray or minimised
	watches     map[string]*folderWatch // guarded by mu
	pickDir     func(title string) (string, error)
	pickFile    func(title string) (string, error) // a program (.exe)
	openURL     func(url string) error
	quit        func()       // ends the app (to let an update's installer replace it)
	working     atomic.Int32 // projects open for an operation right now
	// lastProgress: when a long step (save, upload, download) last said how
	// it was going (UnixNano).
	lastProgress atomic.Int64
	// preuploadNow: projects to look at for big files at once (one just
	// added), not at the next round.
	preuploadNow chan string
	// live: hosted teams' notices (R3V-Cloud), instead of waiting for the
	// next poll.
	live *cloud.Hub
	// teamLive: the hosted teams listened to as teams (watchHostedTeams),
	// by address: their stops. liveKeys: their keys' notices gathered.
	teamLive map[string]func()
	liveKeys liveKeys
	// shown: the project the page read last (guarded by mu), read ahead
	// (pre) as the window comes back from the tray.
	shown string
	pre   *prefetched
}

func NewApp() *App {
	project.LockProgram = "app" // (a command refused names the app)
	a := &App{locks: map[string]*sync.Mutex{}, teamWatches: map[string]context.CancelFunc{}, watches: map[string]*folderWatch{},
		preuploadNow: make(chan string, 8), live: cloud.NewHub()}
	// People, roles or projects changed on the service: the team list
	// follows, and the frontend is told.
	a.live.OnTeamChange = func(service string) { a.syncTeams(service) }
	a.live.OnRecord = a.onRecord
	a.live.OnLock = a.onLock
	a.live.OnKey = a.onKey
	return a
}

func (a *App) ServiceName() string { return "App" }

// Version is the R3V release number.
func (a *App) Version() string { return version.Full() }

// Edition names a build with extensions ("" for the public app).
func (a *App) Edition() string { return version.Edition }

// ServiceStartup starts a team watch for every downloaded team project (in all
// teams, so notices keep coming whichever team is selected).
// The background work starts a moment after R3V does (startupQuiet): the
// first page reads its project first, without it in the way.
func (a *App) ServiceStartup(ctx context.Context, _ application.ServiceOptions) error {
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(startupQuiet):
		}
		store, err := teams.Load()
		if err != nil {
			return
		}
		for _, root := range store.Roots() {
			a.startWatch(root)
		}
		a.watchHostedTeams()
		go a.syncHosted()
		go a.shareSetups(ctx)
		go a.backUpOnSchedule(ctx)
		go a.preuploadOnSchedule(ctx)
		go a.returnMemory(ctx)
		if remote.HostedTeams {
			a.resumeTeamMoves() // (a move finishing when R3V closed goes on)
		}
		if remote.Looks {
			go prunePictures()
		}
	}()
	return nil
}

// startupQuiet is how long after starting R3V waits before its background
// work (the team watches, setups, backups, uploads before commits).
const startupQuiet = 3 * time.Second

func (a *App) ServiceShutdown() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, cancel := range a.teamWatches {
		cancel()
	}
	a.live.Close()
	return nil
}

func (a *App) lock(root string) func() {
	a.mu.Lock()
	l, ok := a.locks[root]
	if !ok {
		l = &sync.Mutex{}
		a.locks[root] = l
	}
	a.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// lockWithin is lock, waiting at most d: ok false (and unlock a no-op)
// when another of the app's steps kept the project that long.
func (a *App) lockWithin(root string, d time.Duration) (unlock func(), ok bool) {
	a.mu.Lock()
	l, found := a.locks[root]
	if !found {
		l = &sync.Mutex{}
		a.locks[root] = l
	}
	a.mu.Unlock()
	for deadline := time.Now().Add(d); ; time.Sleep(10 * time.Millisecond) {
		if l.TryLock() {
			return l.Unlock, true
		}
		if time.Now().After(deadline) {
			return func() {}, false
		}
	}
}

func (a *App) open(root string) (*project.Repo, func(), error) {
	a.working.Add(1)
	unlock0 := a.lock(root)
	unlock := func() { unlock0(); a.working.Add(-1) }
	r, err := project.Open(root)
	if err != nil {
		unlock()
		return nil, nil, err
	}
	// Other programs (the command line, the other edition) wait their turn.
	release, err := r.Lock(30 * time.Second)
	if err != nil {
		unlock()
		return nil, nil, err
	}
	var done func()
	r.OnProgress, done = a.progressFor(r.Root)
	return r, func() { done(); release(); unlock() }, nil
}

// openRead opens the project in root to read it: with its lock when that
// is free at once, else read only (another program holds it, an agent
// committing say: nothing is written here, and busy says so) rather than
// wait for it.
//
// The app's own steps on the project wait their turn (lock), and one that
// waits for another program holds that turn meanwhile (open waits up to
// 30 s): a read doesn't queue behind it either, it reads as it is.
func (a *App) openRead(root string) (r *project.Repo, unlock func(), busy bool, err error) {
	a.working.Add(1)
	unlock0, ours := a.lockWithin(root, readLockWait)
	free := func() { unlock0(); a.working.Add(-1) }
	if r, err = project.Open(root); err != nil {
		free()
		return nil, nil, false, err
	}
	if !ours {
		r.ReadOnly = true
		return r, free, true, nil
	}
	release, err := r.Lock(readLockWait)
	if errors.Is(err, project.ErrBusy) {
		r.ReadOnly = true
		return r, free, true, nil
	}
	if err != nil {
		free()
		return nil, nil, false, err
	}
	var done func()
	r.OnProgress, done = a.progressFor(r.Root)
	return r, func() { done(); release(); free() }, false, nil
}

// readLockWait is how long reading a project waits for another program's
// lock before reading it as it is.
const readLockWait = 300 * time.Millisecond

// ProgressEvent tells the frontend how a long step (save, upload, download)
// is going.
type ProgressEvent struct {
	Root  string `json:"root"`
	Stage string `json:"stage"`
	Done  int    `json:"done"`
	Total int    `json:"total"`
	// Transfers: bytes so far and in all (0 when not known).
	Bytes      int64 `json:"bytes"`
	TotalBytes int64 `json:"totalBytes"`
	// Cancellable: a commit or share that CancelSave can still stop.
	Cancellable bool `json:"cancellable"`
}

// progressFor emits "progress" events for root, at most every 150 ms unless
// the stage changes; one held back goes out when its time comes (so the
// last of a stage, its 100%, is never lost). Call done when the operation
// ends: if anything was reported, it sends a final "done" event.
func (a *App) progressFor(root string) (report func(project.Progress), done func()) {
	const every = 150 * time.Millisecond
	var mu sync.Mutex
	var last time.Time
	stage := ""
	var held *project.Progress
	var timer *time.Timer
	send := func(p project.Progress) {
		last, stage = time.Now(), p.Stage
		a.lastProgress.Store(last.UnixNano())
		a.emit("progress", ProgressEvent{Root: root, Stage: p.Stage, Done: p.Done, Total: p.Total,
			Bytes: p.Bytes, TotalBytes: p.TotalBytes, Cancellable: a.canCancel(root)})
	}
	report = func(p project.Progress) {
		if a.emit == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if p.Stage == stage && time.Since(last) < every {
			held = &p
			if timer == nil {
				timer = time.AfterFunc(every-time.Since(last), func() {
					mu.Lock()
					defer mu.Unlock()
					if held != nil {
						send(*held)
						held = nil
					}
					timer = nil
				})
			}
			return
		}
		held = nil
		send(p)
	}
	done = func() {
		mu.Lock()
		defer mu.Unlock()
		held = nil
		if timer != nil {
			timer.Stop()
			timer = nil
		}
		if a.emit != nil && stage != "" {
			a.emit("progress", ProgressEvent{Root: root, Stage: "done"})
		}
	}
	return report, done
}

// Signature changes when a set in the project is saved (or the project moves
// to another version). It only looks at file sizes and times, and takes no
// lock, so the frontend polls it to notice Ctrl+S in Live right away.
func (a *App) Signature(root string) string {
	r, err := project.Open(root)
	if err != nil {
		return ""
	}
	return r.SetsSignature()
}

// --- team watch ---

type WatchEvent struct {
	Root     string    `json:"root"`
	Kind     string    `json:"kind"`
	Author   string    `json:"author"`
	Labels   []string  `json:"labels"`
	Text     string    `json:"text"`
	Versions []Version `json:"versions"`
}

func (a *App) startWatch(root string) {
	r, err := project.Open(root)
	if err != nil || r.Config.Remote == nil {
		return
	}
	if store, err := teams.Load(); err == nil {
		if t := store.FindByURL(r.Config.Remote.URL); t != nil && t.NoAccess {
			return // (a team the account isn't in: nothing to watch)
		}
		if isArchivedHere(store, r) {
			return // (archived for the team: not watched until it's back)
		}
	}
	a.mu.Lock()
	if _, running := a.teamWatches[root]; running {
		a.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.teamWatches[root] = cancel
	a.mu.Unlock()

	a.tidyLater(root) // e.g. a project from before files were kept in the team's storage
	// Hosted teams tell when a branch moves; the poll is then the safety net.
	go teamwatch.RunLive(ctx, root, a.pollInterval, a.live, func(e teamwatch.Event) { a.handleEvent(root, r.Config.Name, e) })
}

// pollInterval is how often a team watch looks for new versions. Storage bills
// each request, so it looks every minute while the window is open and every
// five minutes from the tray.
func (a *App) pollInterval() time.Duration {
	if a.hidden.Load() {
		return 5 * time.Minute
	}
	return time.Minute
}

// setHidden records whether the window is hidden (in the tray) or minimised.
func (a *App) setHidden(h bool) { a.hidden.Store(h) }

func (a *App) stopWatch(root string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if cancel, ok := a.teamWatches[root]; ok {
		cancel()
		delete(a.teamWatches, root)
	}
}

func (a *App) handleEvent(root, name string, e teamwatch.Event) {
	ev := WatchEvent{Root: root, Kind: string(e.Kind), Author: e.Author, Labels: nonNil(e.Labels), Text: e.Text,
		Versions: toVersions(e.Versions, nil)}
	// Something changed in the team: the history asks it for looks again.
	if r, err := project.Open(root); err == nil && r.Config.Remote != nil {
		looksCache.forget(r.Config.Remote.URL)
	}
	if a.emit != nil {
		a.emit("team-watch", ev)
	}
	if a.notify == nil {
		return
	}
	switch e.Kind {
	case teamwatch.NewVersions:
		var names map[string]string
		if r, err := project.Open(root); err == nil {
			names = a.memberNames(r)
		}
		var lines []string
		for _, m := range e.Versions {
			lines = append(lines, fmt.Sprintf("%s: %s", project.AuthorName(m, names), m.Message))
		}
		a.notify(name+": new version from the team", strings.Join(lines, "\n"))
	}
}

// OpenInLive opens a set with its default application (Ableton Live).
func (a *App) OpenInLive(root, set string) error {
	return shellOpen(filepath.Join(root, set))
}

// OpenInTool opens one of State.Openable in the project's tool: with the
// preset's opener, or the file's own program.
func (a *App) OpenInTool(root, rel string) error {
	if !knownProject(root) {
		return errors.New("unknown project")
	}
	r, err := project.Open(root)
	if err != nil {
		return err
	}
	rules, _ := r.Profile()
	_, openers := rules.Openable(root)
	with, ok := openers[rel]
	if !ok {
		return fmt.Errorf("%s can't be opened from R3V", rel)
	}
	if with != "" {
		open := handlers.Opener(with)
		if open == nil {
			return fmt.Errorf("this R3V can't open it (no %q)", with)
		}
		return open(root, rel)
	}
	return shellOpen(filepath.Join(root, filepath.FromSlash(rel)))
}

// CommitWarnings runs the project's pre-commit checks (e.g. a Unity asset
// without its .meta) on what would be committed; the page shows them first.
func (a *App) CommitWarnings(root string) ([]string, error) {
	r, unlock, err := a.open(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	rules, _ := r.Profile()
	names := rules.Checks()
	out := []string{}
	if len(names) == 0 {
		return out, nil
	}
	changes, err := r.Status()
	if err != nil {
		return nil, err
	}
	var list []handlers.Change
	for _, c := range changes {
		// Checks reason with files added and deleted: a move is both (an asset
		// moved without its .meta is still found).
		if c.Status == "renamed" {
			list = append(list, handlers.Change{Path: c.From, Status: "deleted"}, handlers.Change{Path: c.Path, Status: "added"})
			continue
		}
		list = append(list, handlers.Change{Path: c.Path, Status: c.Status})
	}
	// The rest of the project, as committed before.
	if head := r.Head(); head != "" {
		m, err := r.Load(head)
		if err != nil {
			return nil, err
		}
		changed := map[string]bool{}
		for _, c := range changes {
			changed[c.Path], changed[c.From] = true, true
		}
		for _, f := range m.Files {
			if !changed[f.Path] {
				list = append(list, handlers.Change{Path: f.Path, Status: "unchanged"})
			}
		}
	}
	for _, name := range names {
		if check := handlers.Check(name); check != nil {
			out = append(out, check(root, list)...)
		}
	}
	return out, nil
}

func (a *App) ShowFolder(root string) error {
	return shellOpen(root)
}

// logDir is where the app's log is kept (see package applog).
func logDir() string { return filepath.Join(teams.Dir(), "logs") }

// ShowLogFolder opens the folder of the app's log (to attach to a report).
func (a *App) ShowLogFolder() error { return shellOpen(logDir()) }

// --- state ---

func (a *App) State(root string) (*State, error) {
	a.mu.Lock()
	a.shown = root
	p := a.pre
	if p != nil && p.root == root {
		a.pre = nil
	}
	a.mu.Unlock()
	if p != nil && p.root == root {
		<-p.done
		if p.err == nil && time.Since(p.at) < prefetchFresh {
			return p.st, nil
		}
	}
	return a.state(root)
}

// prefetched is a project read ahead: as the window comes back from the
// tray, while its page loads.
type prefetched struct {
	root string
	done chan struct{}
	st   *State
	err  error
	at   time.Time
}

// prefetchFresh: how long a project read ahead stands for reading it now.
const prefetchFresh = 15 * time.Second

// prefetch reads the project the page showed last, for its State as the
// page comes back (the window shown from the tray).
func (a *App) prefetch() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.shown == "" || (a.pre != nil && a.pre.root == a.shown) {
		return
	}
	p := &prefetched{root: a.shown, done: make(chan struct{})}
	a.pre = p
	go func() {
		defer close(p.done)
		p.st, p.err = a.state(p.root)
		p.at = time.Now()
	}()
}

func (a *App) state(root string) (*State, error) {
	sw := startWatch("State " + filepath.Base(root))
	defer sw.done()
	r, unlock, busy, err := a.openRead(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	sw.lap("open")
	// On the latest version of another branch (e.g. gone there before this
	// was handled): that branch is where commits go.
	if r.OnOlderVersion() && r.Config.Remote != nil && !busy {
		r.AdoptBranchAtHead()
	}
	st := &State{Root: r.Root, Name: r.Config.Name, Author: r.Config.Author, Branch: r.BranchName(),
		Head: r.Head(), LiveRunning: toolOpen(r) != "",
		Changes: []Change{}, Built: []BuiltFolder{}, MyEdits: []project.TrackEdit{}, Incoming: []Version{}, TakenBack: []Version{}, History: []Version{},
		Branches: []Branch{}}
	if st.Name == "" {
		st.Name = filepath.Base(r.Root)
	}
	if r.IsWorkspace() {
		st.WorkspaceOf = r.MainRoot()
	} else if project.AgentWorkspaces && r.Config.Remote != nil {
		st.AgentWorkspaces = true
		if list, err := r.LocalWorkspaces(); err == nil {
			st.WorkspaceCount = len(list)
		}
		st.AgentGuide = agentsetup.HasGuide(r.Root)
		st.AgentGuideOld = st.AgentGuide && agentsetup.GuideOld(r.Root)
	}
	rules, _ := r.Profile()
	st.Rules = RulesInfo{Applied: rules.Applied(), FromFile: rules.FromFile, Suggestions: suggestions(r)}
	if err := r.CheckRules(); err != nil {
		st.Rules.Error = err.Error()
	}
	st.Latest = r.Latest()
	if r.OnOlderVersion() {
		if m, err := r.Load(r.Head()); err == nil {
			v := toVersion(m, nil)
			st.OlderVersion = &v
		}
	}
	st.CloudFolder = cloudFolder(r.Root)
	if id := r.UnfinishedSwitch(); id != "" {
		if m, err := r.Header(strings.TrimPrefix(id, "work ")); err == nil {
			v := toVersion(m, nil)
			st.Unfinished = &v
		}
	}
	st.Busy = busy
	if !busy {
		r.TidyParked()
	}
	st.Parking, st.Parked = project.Parking, parkedSets(r)
	if rules, _ := r.Profile(); rules != nil {
		st.Tool = rules.Tool()
		st.Openable, _ = rules.Openable(r.Root)
	}
	if st.Openable == nil {
		st.Openable = []string{}
	}

	sw.lap("head")
	changes, built, err := r.StatusChecked()
	if err != nil {
		return nil, err
	}
	for _, b := range built {
		st.Built = append(st.Built, BuiltFolder{Folder: b.Folder, Kind: b.Kind, Like: b.Like, Reason: b.Reason, Files: b.Files, Bytes: b.Bytes, Rule: b.Rule})
	}
	sw.lap("status")
	var changed []string
	for _, c := range changes {
		st.Changes = append(st.Changes, toChange(c.Path, c.Status, c.From, c.Edited, c.SetDiff))
		if c.Status != "deleted" && c.Status != "untracked" {
			changed = append(changed, c.Path)
		}
	}
	if len(changed) > 0 && r.Config.Remote != nil && !busy {
		go a.autoLock(r.Root, changed) // (files of a locked kind changed meanwhile)
	}
	if r.Config.Remote != nil {
		a.noteWorkLater(r.Root, len(changes))
	}
	st.MyEdits = nonNil(project.EditsIn(changes))
	st.InUse = nonNil(r.InUse())
	sw.lap("edits")

	// The team's side comes from the last TeamState (no network here); the
	// page then asks TeamState for a fresh one.
	var view *project.TeamView
	if r.Config.Remote != nil {
		st.RemoteURL = r.Config.Remote.Display()
		if t, err := r.Team(); err == nil {
			st.TeamID, st.TeamName = t.ID, t.Name
		}
		var tc *teamCache
		view, tc = a.cachedTeam(root)
		if tc != nil {
			st.TeamChecked, st.Online, st.Offline = true, tc.err == "", tc.err
		}
	}
	part, err := a.teamPart(r, view, false)
	if err != nil {
		return nil, err
	}
	sw.lap("log")
	st.Branches, st.Incoming, st.TakenBack, st.History, st.HistoryKey = part.Branches, part.Incoming, part.TakenBack, part.History, part.HistoryKey
	st.BranchNames = keepsBranchRecords(r)
	st.Milestones, st.ArchivedNames = part.Milestones, part.ArchivedNames
	if part.OlderVersion != nil {
		st.OlderVersion = part.OlderVersion
	}
	if !busy {
		keepState(st)
	}
	return st, nil
}

// TeamPart is the team's side of a project's state (see TeamState).
type TeamPart struct {
	Online       bool      `json:"online"`
	Offline      string    `json:"offline"`
	Branches     []Branch  `json:"branches"`
	Incoming     []Version `json:"incoming"`
	TakenBack    []Version `json:"takenBack"`  // see State.TakenBack
	History      []Version `json:"history"`    // all branches, with the team's
	HistoryKey   string    `json:"historyKey"` // see State.HistoryKey
	HistorySame  bool      `json:"historySame"`
	OlderVersion *Version  `json:"olderVersion"`
	// Unshared: this branch has versions here and none on the team yet (the
	// project was added and not shared).
	Unshared bool `json:"unshared"`
	// Capabilities of the team's backend (locks, presence…): the app shows
	// what goes with them only when it has them.
	Capabilities remote.Capabilities `json:"capabilities"`
	// BranchNames: the team keeps branch names and colours: they
	// can be renamed and coloured.
	BranchNames bool `json:"branchNames"`
	// BranchGone: the branch you are on was deleted from the team (nil
	// otherwise): the page says so and offers it back.
	BranchGone *ArchivedBranch `json:"branchGone"`
	// ArchivedNames: the names and colours of branches put away, which the
	// graph shows on their lines, faded (name: the key; nothing else said).
	ArchivedNames []ArchivedBranch `json:"archivedNames"`
	// Milestones: versions given a name for the team, newest first.
	Milestones []Milestone `json:"milestones"`
	// LocksOffer: offer to turn file locks on for the team (you its admin;
	// a project that benefits; never asked).
	LocksOffer bool `json:"locksOffer"`
}

// TeamState asks the team for its branches and new versions. It runs
// without the project lock, so the page shows State at once and fills this in.
func (a *App) TeamState(root string) (*TeamPart, error) {
	sw := startWatch("TeamState " + filepath.Base(root))
	defer sw.done()
	r, err := project.Open(root)
	if err != nil {
		return nil, err
	}
	if r.Config.Remote == nil {
		return a.teamPart(r, nil, false)
	}
	view, err := r.FetchTeam()
	sw.lap("fetch")
	a.storeTeam(root, view, err)
	if err != nil {
		part, perr := a.teamPart(r, nil, false)
		if perr != nil {
			return nil, perr
		}
		part.Offline = err.Error()
		return part, nil
	}
	part, err := a.teamPart(r, view, true)
	sw.lap("log")
	if err == nil {
		if c, cerr := r.Client(); cerr == nil {
			part.Capabilities = remote.CapabilitiesOf(c)
		}
		part.LocksOffer = locksOffer(r)
		part.BranchNames = keepsBranchRecords(r)
		if b := r.BranchName(); view.Heads[b] == "" && b != "main" {
			if gone, err := a.archivedBranches(r); err == nil {
				for i := range gone {
					if gone[i].Name == b {
						part.BranchGone = &gone[i]
						part.Unshared = false // (not "not shared yet": deleted)
					}
				}
			}
		}
	}
	return part, err
}

// teamPart works out the team's side from a fetched view (nil: none), with
// no network except, when fetchNames, the member list (cached a minute).
func (a *App) teamPart(r *project.Repo, view *project.TeamView, fetchNames bool) (*TeamPart, error) {
	part := &TeamPart{Online: view != nil, Branches: []Branch{}, ArchivedNames: []ArchivedBranch{}, Incoming: []Version{}, TakenBack: []Version{}, Milestones: []Milestone{}}
	part.Unshared = view != nil && view.Heads[r.BranchName()] == "" && r.Head() != ""
	tips := map[string][]string{}
	var infos []project.BranchInfo
	if view != nil {
		recs := branchRecords(r, fetchNames)
		infos = r.BranchesFrom(view.Heads)
		for _, b := range infos {
			tips[b.Head] = append(tips[b.Head], b.Name)
			br := toBranch(b, recs[b.Name])
			part.Branches = append(part.Branches, br)
		}
		for key, rec := range recs {
			if view.Heads[key] == "" && rec.Name != "" && !rec.Removed {
				part.ArchivedNames = append(part.ArchivedNames, ArchivedBranch{Name: key, Label: rec.Name, Color: rec.Color})
			}
		}
		sort.Slice(part.ArchivedNames, func(i, j int) bool { return part.ArchivedNames[i].Name < part.ArchivedNames[j].Name })
		if in, err := r.IncomingFrom(view.Heads); err == nil {
			part.Incoming = toVersions(in, nil)
		}
		if tb, err := r.TakenBackFrom(view.Heads); err == nil {
			part.TakenBack = toVersions(tb, nil)
		}
	}
	// The whole tree: every branch (including the team's versions of this
	// branch not taken yet), wherever this workspace is.
	var heads []string
	for h := range tips {
		if h != "" {
			heads = append(heads, h)
		}
	}
	sort.Strings(heads)
	all, err := r.LogAll(heads)
	if err != nil {
		return nil, err
	}
	part.History = toVersions(all, tips)
	if len(infos) > 0 {
		byID := make(map[string]*project.Manifest, len(all))
		for _, m := range all {
			byID[m.ID] = m
		}
		counts := branchVersionCounts(byID, infos)
		for i := range part.Branches {
			part.Branches[i].Versions = counts[part.Branches[i].Name]
		}
	}
	graphData(r, all, part.History)
	part.HistoryKey = historyKey(part.History)
	if notHere := r.MissingHere(all); len(notHere) > 0 {
		for i := range part.History {
			part.History[i].NotHere = notHere[part.History[i].ID]
		}
	}
	if r.OnOlderVersion() {
		if m, err := r.Load(r.Head()); err == nil {
			v := toVersion(m, nil)
			part.OlderVersion = &v
		}
	}
	if r.Config.Remote != nil {
		var names map[string]string
		if fetchNames {
			names = a.memberNames(r)
		} else {
			names = cachedMemberNames(r)
		}
		part.Milestones = a.milestonesOf(r, fetchNames, names)
		renameAuthors(names, part.History)
		renameAuthors(names, part.Incoming)
		renameAuthors(names, part.TakenBack)
		for _, b := range part.Branches {
			if b.Latest != nil {
				if n := names[b.Latest.AuthorID]; n != "" {
					b.Latest.Author = n
				}
			}
		}
		if v := part.OlderVersion; v != nil && names[v.AuthorID] != "" {
			v.Author = names[v.AuthorID]
		}
	}
	if in, err := r.InBranch(); err == nil {
		for i := range part.History {
			part.History[i].InBranch = in[part.History[i].ID]
		}
	}
	return part, nil
}

// graphData fills in what the history graph's segments use, in vs (ms as
// versions). Counting a version's files reads its trees, so a call counts
// for at most countBudget (the newest first) and the next refresh goes on;
// counts are kept for good (project.ChangeCounts). Step is the agent's
// session: what versions record (its steps stay on the computer that made
// them).
func graphData(r *project.Repo, ms []*project.Manifest, vs []Version) {
	ids := make([]string, len(ms))
	for i, m := range ms {
		ids[i] = m.ID
	}
	files := r.ChangeCounts(ids, countBudget)
	checked := r.Checked(ids...)
	for i, m := range ms {
		vs[i].Files, vs[i].Check = files[m.ID], checked[m.ID]
		if m.Actor != nil {
			vs[i].Step = m.Actor.Session
		}
	}
}

// countBudget is how long one State may spend counting versions' files.
var countBudget = 200 * time.Millisecond

// teamCache keeps each project's last TeamState fetch, so State (and
// switching back to a project) shows the team's side without waiting.
type teamCache struct {
	view *project.TeamView // last good one
	err  string            // the last fetch failed: why
}

var teamViews = struct {
	sync.Mutex
	byRoot map[string]*teamCache
}{byRoot: map[string]*teamCache{}}

func (a *App) cachedTeam(root string) (*project.TeamView, *teamCache) {
	teamViews.Lock()
	defer teamViews.Unlock()
	c := teamViews.byRoot[root]
	if c == nil {
		return nil, nil
	}
	if c.err != "" {
		return nil, c
	}
	return c.view, c
}

func (a *App) storeTeam(root string, view *project.TeamView, err error) {
	teamViews.Lock()
	defer teamViews.Unlock()
	if err != nil {
		teamViews.byRoot[root] = &teamCache{err: err.Error()}
		return
	}
	teamViews.byRoot[root] = &teamCache{view: view}
}

// --- actions ---

// liveGuard returns the set of this project open in Live ("?" when Live
// runs but that cannot be told), which must be closed before R3V rewrites
// files; "" when it is safe or forced.
func liveGuard(r *project.Repo, force bool) string {
	if force {
		return ""
	}
	return toolOpen(r)
}

// toolOpen runs the running-tool checks of the project's rules: the set of
// this project open in Live ("?" when Live runs but that cannot be told).
func toolOpen(r *project.Repo) string {
	rules, _ := r.Profile()
	_, open := handlers.OpenIn(r.Root, rules.Running())
	return open
}

// blocked asks the user to close the set in Live first.
func blocked(set string) *Result {
	if set == "?" {
		set = ""
	}
	return &Result{Action: "blocked", LiveRunning: true, OpenSet: set, Log: []string{}, Relinked: []string{}, Conflicts: []Conflict{}}
}

// conflictResult: things changed on both sides, to decide, with the two
// sides (their authors' current names as the team last told them) and
// what was combined on its own.
func conflictResult(r *project.Repo, err error) (*Result, error) {
	if errors.Is(err, project.ErrSwitchUnfinished) { // (nothing committed: the files to put back first)
		return &Result{Action: "switch-unfinished", Log: []string{}, Relinked: []string{}, Conflicts: []Conflict{}}, nil
	}
	if out, ok := lockedResult(r, err); ok {
		return out, nil
	}
	if out, ok := agentLockedResult(r, err); ok {
		return out, nil
	}
	if out, ok := deletedResult(r, err); ok {
		return out, nil
	}
	var c *project.MergeConflictError
	if !errors.As(err, &c) {
		return nil, err
	}
	out := &Result{Action: "conflicts", Conflicts: toConflicts(c.Conflicts), Log: []string{}, Relinked: []string{},
		TakenBack: []Version{}, Combined: combinedOf(c.Log)}
	names := cachedMemberNames(r)
	side := func(m *project.Manifest) *Version {
		if m == nil {
			return nil
		}
		v := Version{ID: m.ID, Author: m.Author, Time: m.Time, Message: m.Message, AuthorID: m.AuthorID,
			Parents: []string{}, Branches: []string{}}
		if len(m.ID) >= 10 {
			v.Short = m.ID[:10]
		}
		vs := []Version{v}
		renameAuthors(names, vs)
		return &vs[0]
	}
	out.Ours, out.Theirs = side(c.Ours), side(c.Theirs)
	if c.Work && out.Ours != nil {
		out.Ours.ID, out.Ours.Short, out.Ours.Message = "", "", ""
	}
	return out, nil
}

func syncResult(res *project.SyncResult) *Result {
	out := &Result{Log: []string{}, Relinked: []string{}, Conflicts: []Conflict{}, TakenBack: []Version{}}
	if res != nil {
		out.Action, out.Log, out.Relinked, out.KeptWork = res.Action, nonNil(res.MergeLog), nonNil(res.Relinked), res.KeptWork
		out.TakenBack = toVersions(res.TakenBack, nil)
		out.Park = parkingOf(res.Park)
		out.SameFilesAs = res.SameFilesAs
		out.Restored = res.Restored
	}
	return out
}

func opts(resolutions map[string]string) project.MergeOptions {
	return project.MergeOptions{Strategy: "fail", Resolutions: resolutions}
}

// Save records a version and shares it (merging the team's versions first).
//
// combine: when teammates committed on this branch in the meantime, their
// versions are combined with this one. Without it such a save changes
// nothing and returns action "behind", so the user decides (combine, new
// branch, or discard) with a preview.
// Save commits (and shares) the changes; paths, when not empty, are the
// changes to commit: the others stay uncommitted.
func (a *App) Save(root, message string, combine bool, resolutions map[string]string, force bool, paths []string) (*Result, error) {
	a.stopPreupload(root) // one queue: the commit takes over its uploads
	defer a.tidyLater(root)
	r, unlock, err := a.open(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if strings.TrimSpace(message) == "" {
		return nil, errors.New("describe what changed")
	}
	defer a.cancellable(root, r)()
	if len(paths) > 0 {
		r.Only = paths
	}
	incoming := false
	if r.Config.Remote != nil {
		incoming, _ = r.Incoming()
		// Changes made on an older version: newer versions are "incoming"
		// for them, just as when teammates committed in the meantime.
		incoming = incoming || r.OnOlderVersion()
	}
	// Teammates' versions are taken in first (Repo.Save); changes made on
	// an older version are combined only when asked.
	if r.OnOlderVersion() && !combine {
		return &Result{Action: "behind", Log: []string{}, Relinked: []string{}, Conflicts: []Conflict{}}, nil
	}
	if set := liveGuard(r, force); incoming && set != "" {
		return blocked(set), nil
	}
	var older *project.Manifest
	if r.OnOlderVersion() && r.Config.Remote != nil {
		if older, err = r.CommitOnOlderVersion(message); err != nil {
			return conflictResult(r, err)
		}
	}
	m, res, err := r.Save(message, opts(resolutions))
	if errors.Is(err, project.ErrCancelled) {
		return cancelled(res, m != nil || older != nil), nil
	}
	if m == nil {
		m = older
	}
	if errors.Is(err, project.ErrNoRemote) {
		out := syncResult(nil)
		out.Action = "saved-locally"
		if m == nil {
			out.Action = "nothing"
		}
		return out, nil
	}
	if err != nil {
		log.Printf("commit %s: %v", root, err) // (the app shows it for a moment only)
		return conflictResult(r, err)
	}
	out := syncResult(res)
	if m == nil && res.Action == "up-to-date" {
		out.Action = "nothing"
	}
	a.afterShare(root) // (a share frees your locks on what it changed)
	return out, nil
}

// ShareVersions shares the versions committed here with the project's team
// without committing the files (a project added to a team, shared later).
func (a *App) ShareVersions(root string) (*Result, error) {
	a.stopPreupload(root) // one queue: the share takes over its uploads
	defer a.tidyLater(root)
	r, unlock, err := a.open(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	defer a.cancellable(root, r)()
	res, err := r.Share(opts(nil))
	if errors.Is(err, project.ErrCancelled) {
		return cancelled(nil, true), nil
	}
	if err != nil {
		log.Printf("share %s: %v", root, err) // (the app shows it for a moment only)
		return conflictResult(r, err)
	}
	a.afterShare(root)
	return syncResult(res), nil
}

func toPreview(p *project.Preview, names map[string]string) *Preview {
	out := &Preview{Action: p.Action, Versions: toVersions(p.Versions, nil), Changes: []Change{},
		Conflicts: toConflicts(p.Conflicts), Base: p.Base, Target: p.Target, SameFilesAs: p.SameFilesAs}
	renameAuthors(names, out.Versions)
	for i, m := range p.Versions {
		out.Versions[i].WIP = project.LooksWIP(m.Message)
	}
	for _, c := range p.Changes {
		out.Changes = append(out.Changes, toChange(c.Path, c.Status, c.From, c.Edited, c.SetDiff))
	}
	return out
}

func (a *App) PreviewUpdate(root string) (*Preview, error) {
	r, unlock, err := a.open(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	p, err := r.PreviewUpdate()
	if err != nil {
		return nil, err
	}
	return toPreview(p, a.memberNames(r)), nil
}

// Update brings in the team's latest versions.
func (a *App) Update(root string, resolutions map[string]string, force bool) (*Result, error) {
	defer a.tidyLater(root)
	r, unlock, err := a.open(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if set := liveGuard(r, force); set != "" {
		return blocked(set), nil
	}
	res, err := r.Update(opts(resolutions))
	if err != nil {
		return conflictResult(r, err)
	}
	return syncResult(res), nil
}

// GoToVersion puts the project folder in the state of a version ("latest"
// goes back to the newest). discard drops uncommitted changes; force goes
// ahead while Live is running.
func (a *App) GoToVersion(root, id string, discard, force bool) (*Result, error) {
	defer a.tidyLater(root)
	r, unlock, err := a.open(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if set := liveGuard(r, force); set != "" {
		return blocked(set), nil
	}
	_, notes, err := r.GoTo(id, discard)
	if errors.Is(err, project.ErrDirty) {
		return nil, errors.New("you have uncommitted changes: commit or discard them first")
	}
	if err != nil {
		return nil, err
	}
	return &Result{Action: "moved", Log: []string{}, Relinked: nonNil(notes), Conflicts: []Conflict{}, Park: parkingOf(r.Park)}, nil
}

// RecoverSwitch puts the files back as the version the project is on, after
// a switch that stopped halfway (State.Unfinished). Files changed since
// would be replaced or deleted: without replace it lists them instead
// (action "changed-since") and changes nothing, so the user decides.
func (a *App) RecoverSwitch(root string, force, replace bool) (*Result, error) {
	defer a.tidyLater(root)
	r, unlock, err := a.open(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if set := liveGuard(r, force); set != "" {
		return blocked(set), nil
	}
	if !replace {
		changed, err := r.ChangedSinceSwitch()
		if err != nil {
			return nil, err
		}
		if len(changed) > 0 {
			return &Result{Action: "changed-since", ChangedSince: changed, Log: []string{}, Relinked: []string{}, Conflicts: []Conflict{}}, nil
		}
	}
	notes, err := r.RecoverSwitch()
	if err != nil {
		return nil, err
	}
	return &Result{Action: "moved", Log: []string{}, Relinked: nonNil(notes), Conflicts: []Conflict{}}, nil
}

// KeepThisVersion continues from the older version the project is on: it
// becomes a new version on top of the latest (shared with the team).
func (a *App) KeepThisVersion(root, message string, resolutions map[string]string) (*Result, error) {
	r, unlock, err := a.open(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if strings.TrimSpace(message) == "" {
		return nil, errors.New("describe the version")
	}
	if _, err := r.KeepThisVersion(message); err != nil {
		return conflictResult(r, err)
	}
	if r.Config.Remote == nil {
		out := syncResult(nil)
		out.Action = "saved-locally"
		return out, nil
	}
	_, res, err := r.Save(message, opts(resolutions))
	if err != nil {
		return conflictResult(r, err)
	}
	return syncResult(res), nil
}

// ExportVersion writes a version as a separate project folder inside parent
// and returns its path.
func (a *App) ExportVersion(root, id, parent string) (string, error) {
	r, unlock, err := a.open(root)
	if err != nil {
		return "", err
	}
	defer unlock()
	full, err := r.Resolve(id)
	if err != nil {
		return "", err
	}
	m, err := r.Load(full)
	if err != nil {
		return "", err
	}
	name := r.ExportName(m)
	dir := filepath.Join(parent, name)
	for n := 2; ; n++ { // exported before: "… Project 2", "… Project 3"
		if entries, err := os.ReadDir(dir); err != nil || len(entries) == 0 {
			break
		}
		dir = filepath.Join(parent, fmt.Sprintf("%s %d", name, n))
	}
	if _, err := r.Export(full, dir); err != nil {
		return "", err
	}
	return dir, nil
}

// DiscardAndUpdate drops uncommitted changes and takes the team's latest
// versions of this branch.
func (a *App) DiscardAndUpdate(root string, resolutions map[string]string, force bool) (*Result, error) {
	r, unlock, err := a.open(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if set := liveGuard(r, force); set != "" {
		return blocked(set), nil
	}
	if r.OnOlderVersion() {
		return nil, project.ErrOlderVersion
	}
	if head := r.Head(); head != "" {
		if _, _, err := r.Checkout(head, true); err != nil {
			return nil, err
		}
	}
	res, err := r.Update(opts(resolutions))
	if err != nil {
		return conflictResult(r, err)
	}
	return syncResult(res), nil
}

func (a *App) SwitchBranch(root, name string, force bool) (*Result, error) {
	defer a.tidyLater(root)
	r, unlock, err := a.open(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if set := liveGuard(r, force); set != "" {
		return blocked(set), nil
	}
	res, err := r.SwitchBranch(name, false)
	if err != nil {
		return nil, err
	}
	return syncResult(res), nil
}

func (a *App) PreviewMerge(root, name string) (*Preview, error) {
	r, unlock, err := a.open(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	p, err := r.PreviewMerge(name)
	if err != nil {
		return nil, err
	}
	out := toPreview(p, a.memberNames(r))
	out.Message = p.Message
	return out, nil
}

// PreviewMergeVersion previews merging any version (e.g. one in the middle
// of another branch) into the current branch.
func (a *App) PreviewMergeVersion(root, id string) (*Preview, error) {
	r, unlock, err := a.open(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	p, err := r.PreviewVersion(id)
	if err != nil {
		return nil, err
	}
	out := toPreview(p, a.memberNames(r))
	out.Message = p.Message
	return out, nil
}

// VersionChanges lists what a version changed compared with the one before
// it (for a merge: what it brought into its branch), for the History tab.
func (a *App) VersionChanges(root, id string) ([]Change, error) {
	r, err := project.Open(root) // reads stored versions only: no lock
	if err != nil {
		return nil, err
	}
	// A teammate's version not taken in yet: its sets are downloaded first
	// (they are small, and kept), under the project's lock.
	if missing, err := r.MissingSets(id); err == nil && len(missing) > 0 && r.Config.Remote != nil {
		lr, unlock, err := a.open(root)
		if err != nil {
			return nil, err
		}
		err = lr.FetchSets(missing)
		unlock()
		if err != nil {
			return nil, err
		}
	}
	changes, err := r.VersionChanges(id)
	if err != nil {
		return nil, err
	}
	out := []Change{}
	for _, c := range changes {
		out = append(out, toChange(c.Path, c.Status, c.From, c.Edited, c.SetDiff))
	}
	return out, nil
}

// MergeVersion merges a version into the current branch; message describes
// the merge version (the preview's, edited; "" for the plain "Merge version
// <id>" or "Merge branch <name>").
func (a *App) MergeVersion(root, id, message string, resolutions map[string]string, force bool) (*Result, error) {
	defer a.tidyLater(root)
	r, unlock, err := a.open(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if set := liveGuard(r, force); set != "" {
		return blocked(set), nil
	}
	if strings.TrimSpace(message) == "" {
		if message, err = r.MergeMessage(id); err != nil {
			return nil, err
		}
	}
	res, err := r.MergeVersion(id, message, opts(resolutions))
	if err != nil {
		return conflictResult(r, err)
	}
	return syncResult(res), nil
}

// MergeBranch merges another branch into the current one; message describes
// the merge version (the preview's, edited; "" for the plain "Merge branch
// <name>").
func (a *App) MergeBranch(root, name, message string, resolutions map[string]string, force bool) (*Result, error) {
	defer a.tidyLater(root)
	r, unlock, err := a.open(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if set := liveGuard(r, force); set != "" {
		return blocked(set), nil
	}
	if strings.TrimSpace(message) == "" {
		message = r.PlainMergeMessage(name)
	}
	res, err := r.MergeBranch(name, message, opts(resolutions))
	if err != nil {
		return conflictResult(r, err)
	}
	return syncResult(res), nil
}

// UndoPlan is what undoing a version would do (for its confirmation): the
// files it changes, the uncommitted changes in the way, and conflicts with
// later versions to decide.
type UndoPlan struct {
	Changed   []string   `json:"changed"`
	Blocked   []string   `json:"blocked"`
	Conflicts []Conflict `json:"conflicts"`
	// Error: why it can't be undone with a new version ("" when it can).
	Error    string   `json:"error"`
	TakeBack TakeBack `json:"takeBack"`
}

// TakeBack says whether the latest version can be taken back instead:
// gone from the history, its changes uncommitted here (see
// project.PlanTakeBack).
type TakeBack struct {
	OK bool `json:"ok"`
	// Why not: older-version | not-latest | not-yours | who | merge | first |
	// has-it | on-branch; "" when OK.
	Why      string   `json:"why"`
	HaveIt   []string `json:"haveIt"`   // names of who has it
	Branches []string `json:"branches"` // other branches that have it
	// Shared: the team has it (else it is only here). FeatureOff: taking it
	// back turns taking back on for the team.
	Shared     bool `json:"shared"`
	FeatureOff bool `json:"featureOff"`
}

// PlanUndo says what undoing version id would do: with a new version, or
// by taking it back.
func (a *App) PlanUndo(root, id string) (*UndoPlan, error) {
	r, unlock, err := a.open(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	out := &UndoPlan{Changed: []string{}, Blocked: []string{}, Conflicts: []Conflict{},
		TakeBack: TakeBack{HaveIt: []string{}, Branches: []string{}}}
	tb, err := r.PlanTakeBack(id)
	if err != nil {
		return nil, err
	}
	out.TakeBack.OK, out.TakeBack.Why, out.TakeBack.Shared, out.TakeBack.FeatureOff = tb.OK, tb.Why, tb.Shared, tb.FeatureOff
	out.TakeBack.Branches = nonNil(tb.Branches)
	if len(tb.HaveIt) > 0 {
		names := a.memberNames(r)
		for _, m := range tb.HaveIt {
			if names[m] != "" {
				m = names[m]
			} else {
				m = "?"
			}
			out.TakeBack.HaveIt = append(out.TakeBack.HaveIt, m)
		}
	}
	plan, err := r.PlanUndo(id, opts(nil))
	var c *project.MergeConflictError
	switch {
	case errors.As(err, &c):
		out.Conflicts = toConflicts(c.Conflicts)
	case err != nil && !tb.OK:
		return nil, err
	case err != nil:
		out.Error = err.Error()
	default:
		out.Changed, out.Blocked = nonNil(plan.Changed), nonNil(plan.Blocked)
	}
	return out, nil
}

// TakeBackVersion takes back the latest version id: gone from the history
// (and the team's, when it was shared), its changes stay in the files,
// uncommitted. turnOn turns taking back on for the team when it isn't.
// Action "taken-back", or "taken-back-locally" when it wasn't shared.
func (a *App) TakeBackVersion(root, id string, turnOn bool) (*Result, error) {
	defer a.tidyLater(root)
	r, unlock, err := a.open(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	p, err := r.TakeBack(id, turnOn)
	if err != nil {
		return nil, err
	}
	out := syncResult(nil)
	out.Action = "taken-back"
	if !p.Shared {
		out.Action = "taken-back-locally"
	}
	return out, nil
}

// UndoCommit makes a version that takes back version id's changes (keeping
// what came after it) and shares it. Uncommitted changes in other files
// stay. It rewrites files: not while Live has a set of the project open
// (unless force).
func (a *App) UndoCommit(root, id, message string, resolutions map[string]string, force bool) (*Result, error) {
	defer a.tidyLater(root)
	r, unlock, err := a.open(root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if set := liveGuard(r, force); set != "" {
		return blocked(set), nil
	}
	_, res, err := r.UndoCommit(id, message, opts(resolutions))
	if err != nil {
		return conflictResult(r, err)
	}
	if res == nil { // no team: committed here
		out := syncResult(nil)
		out.Action = "saved-locally"
		return out, nil
	}
	return syncResult(res), nil
}

// StateSince is State for a page that has the history known by historyKey:
// unchanged, it isn't sent again (HistorySame, History empty). A big
// project's history is most of its state, read every few seconds.
func (a *App) StateSince(root, historyKey string) (*State, error) {
	st, err := a.State(root)
	if err != nil || historyKey == "" || st.HistoryKey != historyKey {
		return st, err
	}
	same := *st
	same.History, same.HistorySame = []Version{}, true
	return &same, nil
}

// TeamStateSince is TeamState as StateSince is State.
func (a *App) TeamStateSince(root, historyKey string) (*TeamPart, error) {
	part, err := a.TeamState(root)
	if err != nil || historyKey == "" || part == nil || part.HistoryKey != historyKey {
		return part, err
	}
	same := *part
	same.History, same.HistorySame = []Version{}, true
	return &same, nil
}

// historyKey tells one history from another: every field of every version
// as the page gets it, hashed as it is written (never the whole JSON at
// once).
func historyKey(vs []Version) string {
	h := sha256.New()
	enc := json.NewEncoder(h)
	for i := range vs {
		enc.Encode(&vs[i])
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}
