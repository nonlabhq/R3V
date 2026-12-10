package desktop

import (
	"path"
	"strings"

	"github.com/nonlabhq/r3v/internal/diff"
	"github.com/nonlabhq/r3v/internal/profile"
	"github.com/nonlabhq/r3v/internal/project"
	"github.com/nonlabhq/r3v/internal/remote"
)

// Data sent to the frontend. Field names become the TypeScript model.

type Version struct {
	ID       string   `json:"id"`
	Short    string   `json:"short"`
	Author   string   `json:"author"`
	Time     string   `json:"time"` // RFC 3339
	Message  string   `json:"message"`
	Parents  []string `json:"parents"`
	Branches []string `json:"branches"` // team branches whose latest version this is
	AuthorID string   `json:"authorId"` // team member id ("" for older versions)
	Branch   string   `json:"branch"`   // the branch it was made on ("" for older versions)
	// InBranch: the current branch already contains this version (only set
	// in State.History); other versions can be merged in.
	InBranch bool `json:"inBranch"`
	// NotHere: some of its files are only in the storage of a team the
	// project is no longer in (going to it needs that team).
	NotHere bool `json:"notHere"`
	// Actor: the AI agent that made it for its author (nil: the author did).
	// Its message is a title (the first line) and details (the rest).
	Actor *Actor `json:"actor"`
	// WIP: its title says it isn't finished (set in previews only: such a
	// version is left out of a merge's description).
	WIP bool `json:"wip,omitempty"`
	// For the history graph's runs of an agent's versions (State.History
	// only): Files, how many files it changed against its first parent (0:
	// none, or not counted yet); Check, its checks' result ("pass", "fail";
	// none: not checked); Step, the agent's session it was made in.
	Files int    `json:"files,omitempty"`
	Check string `json:"check,omitempty"`
	Step  string `json:"step,omitempty"`
}

// Actor is the agent tool that made a version ("claude-code") and its
// model, when it said.
type Actor struct {
	Tool  string `json:"tool"`
	Model string `json:"model"`
}

func actorOf(m *project.Manifest) *Actor {
	if m.Actor == nil || m.Actor.Tool == "" && m.Actor.Model == "" {
		return nil
	}
	return &Actor{Tool: m.Actor.Tool, Model: m.Actor.Model}
}

type Change struct {
	Path    string   `json:"path"`
	Status  string   `json:"status"`  // added | modified | deleted | renamed | untracked
	From    string   `json:"from"`    // renamed: where it was
	Edited  bool     `json:"edited"`  // renamed: its content changed too
	Details []string `json:"details"` // semantic diff lines for sets
	// Weight: for sets, the heaviest change (diff.Weight*: noise, tidy,
	// mix, sound, arrangement); "" for other files.
	Weight string        `json:"weight"`
	Tracks []TrackWeight `json:"tracks"` // for sets: each changed track and its weight
}

// TrackWeight is a changed track of a set and how much it changed.
type TrackWeight struct {
	Name   string `json:"name"`
	Status string `json:"status"` // added | removed | modified
	Weight string `json:"weight"`
}

// toChange describes a changed file; d is its set diff (nil for others).
func toChange(path, status, from string, edited bool, d *diff.SetDiff) Change {
	c := Change{Path: path, Status: status, From: from, Edited: edited, Details: diffLines(d), Tracks: []TrackWeight{}}
	if d != nil && !d.Empty() {
		c.Weight = d.Weight()
		for _, tc := range d.TrackChanges {
			c.Tracks = append(c.Tracks, TrackWeight{Name: tc.Name, Status: tc.Status, Weight: tc.Weight()})
		}
	}
	return c
}

type Branch struct {
	Name string `json:"name"` // its key: what the app passes back
	// Label and Color: what people called it and its colour (a palette
	// number), where the team keeps them ("": its key, the app's pick).
	Label   string   `json:"label"`
	Color   string   `json:"color"`
	Parent  string   `json:"parent"` // the branch it was made from ("": not known)
	Current bool     `json:"current"`
	Latest  *Version `json:"latest"`
	// Kind is "agent" for an AI agent's branch (folded away in the graph),
	// "" for a person's; Owner the member it works for.
	Kind  string `json:"kind"`
	Owner string `json:"owner"`
	// Versions: how many versions are its own (branchVersionCounts), of
	// those on this computer.
	Versions int `json:"versions"`
}

// toBranch is a branch with what the team keeps of it (rec: its record).
func toBranch(b project.BranchInfo, rec remote.BranchRecord) Branch {
	br := Branch{Name: b.Name, Label: rec.Name, Color: rec.Color, Parent: rec.Parent, Current: b.Current,
		Kind: rec.Kind, Owner: rec.Owner}
	if b.Latest != nil {
		v := toVersion(b.Latest, nil)
		br.Latest = &v
	}
	return br
}

type Conflict struct {
	Key         string `json:"key"`
	File        string `json:"file"`
	Unit        string `json:"unit"`
	Description string `json:"description"`
	CanKeepBoth bool   `json:"canKeepBoth"`
	// Kind is what it is: "track" (a track of a Live Set; Track its id,
	// Name its name), "file" (a whole file), "hunk" (lines of a text file
	// both sides changed: Hunk its number, Text its lines; Name the file's
	// name), or "set" (another part of a set: track order, a send, the
	// set's settings).
	Kind  string `json:"kind"`
	Track string `json:"track"`
	Name  string `json:"name"`
	// Ours and Theirs: what each side did to it, "changed" or "deleted".
	Ours   string    `json:"ours"`
	Theirs string    `json:"theirs"`
	Hunk   int       `json:"hunk"`
	Text   *HunkText `json:"text"`
}

// HunkText is a hunk's lines in the version both sides started from, in
// yours and in theirs.
type HunkText struct {
	Base   HunkSide `json:"base"`
	Ours   HunkSide `json:"ours"`
	Theirs HunkSide `json:"theirs"`
}

// HunkSide is a hunk's lines on one side: Start the first line's number
// (from 1); with no lines (Count 0), where they would be (before Start).
type HunkSide struct {
	Start int    `json:"start"`
	Count int    `json:"count"`
	Text  string `json:"text"`
}

func hunkSide(s *project.HunkSide) HunkSide {
	if s == nil {
		return HunkSide{}
	}
	return HunkSide{Start: s.Start, Count: s.Count, Text: s.Text}
}

// Combined is a thing a merge took in on its own: a track or a file
// "added", "changed" or "removed" (File the file, Name the track's name
// or "" for the file itself).
type Combined struct {
	File string `json:"file"`
	Name string `json:"name"`
	What string `json:"what"`
}

// RulesInfo is how a project's rules come about (see profile).
type RulesInfo struct {
	Applied  []profile.Applied `json:"applied"`  // presets by folder
	FromFile bool              `json:"fromFile"` // a .r3v.yaml (else detected)
	Error    string            `json:"error"`    // why commits are refused
	// Suggestions: projects of tools found in folders the rules don't name
	// yet (asked about before committing).
	Suggestions []RuleSuggestion `json:"suggestions"`
}

// BuiltFolder is a folder new in the changes that looks like a build's
// output (see project.BuiltFolder): Rule, an ignore pattern, leaves it out.
// Kind says why ("name": named like Like, "built", "size"), for the app to
// word in the user's language; Reason is English.
type BuiltFolder struct {
	Folder string `json:"folder"`
	Kind   string `json:"kind"`
	Like   string `json:"like"`
	Reason string `json:"reason"`
	Files  int    `json:"files"`
	Bytes  int64  `json:"bytes"`
	Rule   string `json:"rule"`
}

type State struct {
	Rules     RulesInfo `json:"rules"`
	Root      string    `json:"root"`
	Name      string    `json:"name"`
	Author    string    `json:"author"`
	Branch    string    `json:"branch"`
	RemoteURL string    `json:"remoteUrl"`
	TeamID    string    `json:"teamId"` // "" for a project kept on this computer only
	TeamName  string    `json:"teamName"`
	// TeamChecked: the team fields below come from a TeamState call (false
	// until one ran for this project since R3V started).
	TeamChecked bool   `json:"teamChecked"`
	Unshared    bool   `json:"unshared"` // from TeamState: versions here, none on the team yet
	Online      bool   `json:"online"`
	Offline     string `json:"offline"`     // why the team's storage is unreachable
	LiveRunning bool   `json:"liveRunning"` // a set of this project is open in Live
	Head        string `json:"head"`
	// Busy: another program holds the project (an agent committing): read
	// as it was, nothing kept; read again once it's done. Stale: as R3V
	// last read it (LastState), before it is read now.
	Busy  bool `json:"busy"`
	Stale bool `json:"stale"`
	// Tool is the program the project is made with ("Ableton Live", "Unity";
	// "" when its rules don't say); Openable what "Open in <Tool>" offers
	// (relative paths, "." for the project folder).
	Tool     string   `json:"tool"`
	Openable []string `json:"openable"`
	// OlderVersion is the version the project was moved back to (Go to
	// version); nil on the latest version. Latest is the branch's newest.
	OlderVersion *Version `json:"olderVersion"`
	Latest       string   `json:"latest"`
	// Unfinished is the version a switch was putting in place when it
	// stopped halfway (R3V closed, a file in use); nil normally. The
	// project is still on Head (OlderVersion or the latest).
	Unfinished *Version `json:"unfinished"`
	// Parking: switches keep uncommitted changes (every build since 0.3);
	// Parked the sets kept, oldest first.
	Parking bool        `json:"parking"`
	Parked  []ParkedSet `json:"parked"`
	// CloudFolder names the syncing service whose folder holds the project
	// (OneDrive, Dropbox…); "" when none.
	CloudFolder string `json:"cloudFolder"`

	Changes []Change `json:"changes"`
	// Built: folders new in the changes that look like a build's output,
	// worth leaving out before committing (Rule does).
	Built []BuiltFolder `json:"built"`
	// InUse: files another program holds (Live writing a Freeze), read once
	// they are free; until then they count as in the version you are on.
	InUse    []string            `json:"inUse"`
	MyEdits  []project.TrackEdit `json:"myEdits"`
	Incoming []Version           `json:"incoming"`
	// TakenBack: versions here a teammate took back (Update takes them out).
	TakenBack []Version `json:"takenBack"`
	History   []Version `json:"history"`
	// HistoryKey says which History this is (StateSince: the same one is
	// not sent again, HistorySame says so and History is empty).
	HistoryKey  string   `json:"historyKey"`
	HistorySame bool     `json:"historySame"`
	Branches    []Branch `json:"branches"`
	// BranchNames: the team keeps branch names and colours: any
	// name, renaming and colours are offered.
	BranchNames bool `json:"branchNames"`
	// BranchGone: from TeamState (TeamPart.BranchGone).
	BranchGone *ArchivedBranch `json:"branchGone"`
	Milestones []Milestone     `json:"milestones"` // (TeamPart.Milestones)
	// ArchivedNames: from TeamPart.ArchivedNames.
	ArchivedNames []ArchivedBranch `json:"archivedNames"`
	LocksOffer    bool             `json:"locksOffer"` // (TeamPart.LocksOffer)
	// AgentWorkspaces: the Agents view is offered (a team's project, its
	// main copy); WorkspaceCount its workspaces here.
	// WorkspaceOf: this copy is a workspace, of the project in that folder.
	AgentWorkspaces bool `json:"agentWorkspaces"`
	WorkspaceCount  int  `json:"workspaceCount"`
	// AgentGuide: the project has the agents' guide (AGENTS.md): agents
	// know it's versioned with R3V and how to work beside each other.
	AgentGuide bool `json:"agentGuide"`
	// AgentGuideOld: R3V's part of it is an older R3V's (AddAgentGuide
	// brings it up to date).
	AgentGuideOld bool   `json:"agentGuideOld"`
	WorkspaceOf   string `json:"workspaceOf"`
}

// Result of save / update / merge / switch.
type Result struct {
	Action   string   `json:"action"`
	Log      []string `json:"log"`
	Relinked []string `json:"relinked"`
	// Conflicts need decisions; nothing was changed. Call again with
	// resolutions keyed by Conflict.Key.
	Conflicts []Conflict `json:"conflicts"`
	// LiveRunning: a set of this project is open in Ableton Live and must be
	// closed first (OpenSet names it; "" when it cannot be told); call again
	// with force when it is closed.
	LiveRunning bool   `json:"liveRunning"`
	OpenSet     string `json:"openSet"`
	// KeptWork: uncommitted changes were kept through an update (still
	// uncommitted, the team's versions merged in).
	KeptWork bool `json:"keptWork"`
	// TakenBack: versions a teammate took back, taken out here too.
	TakenBack []Version `json:"takenBack"`
	// With Conflicts: the two sides (Ours with no id: the uncommitted
	// files), and what was combined on its own.
	Ours     *Version   `json:"ours"`
	Theirs   *Version   `json:"theirs"`
	Combined []Combined `json:"combined"`
	// Locks: action "locked": the share was refused, someone else holds
	// these paths; the version stays committed here. Action
	// "agent-locked": the commit was refused, another workspace on this
	// computer holds them (nothing committed).
	Locks []HeldLock `json:"locks"`
	// Park: a switch kept uncommitted changes (Parking).
	Park *Parking `json:"park"`
	// SameFilesAs: a merge whose version has exactly this version's files;
	// its results carry over.
	SameFilesAs string `json:"sameFilesAs"`
	// ChangedSince: action "changed-since": files changed after a switch
	// stopped halfway, which putting the files back would replace; nothing
	// was done. Call again with replace once the user agrees.
	ChangedSince []string `json:"changedSince"`
	// Restored: the team had deleted the project (it keeps one a while);
	// sharing brought it back.
	Restored bool `json:"restored"`
	// Deleted: action "deleted": the team deleted the project (moved it
	// away, or deleted it for everyone); the versions stay here.
	Deleted *DeletedInfo `json:"deleted"`
}

// ParkedSet is uncommitted changes kept on this computer while the project
// is elsewhere: at a branch's latest version (At "") or an older one.
type ParkedSet struct {
	Branch  string `json:"branch"`
	At      string `json:"at"`
	Base    string `json:"base"`    // the version they were made on
	Version string `json:"version"` // the files as they were
	Files   int    `json:"files"`
	Bytes   int64  `json:"bytes"`
	Since   string `json:"since"`
}

// Parking is what a switch did with uncommitted changes.
type Parking struct {
	Parked   *ParkedSet `json:"parked"`   // the changes left behind
	Restored *ParkedSet `json:"restored"` // the place's own, back
	Merged   bool       `json:"merged"`   // ...merged with the versions since
	Waiting  *ParkedSet `json:"waiting"`  // the place's own, needing choices: still parked
}

type Preview struct {
	Action    string     `json:"action"` // up-to-date | ahead | fast-forward (update only) | merge
	Versions  []Version  `json:"versions"`
	Changes   []Change   `json:"changes"`
	Conflicts []Conflict `json:"conflicts"`
	// Message: for merges, the default description of the merge version.
	Message string `json:"message"`
	// Changes compare Base (where the two sides parted; "" none) with
	// Target (what comes in).
	Base   string `json:"base"`
	Target string `json:"target"`
	// SameFilesAs: the merge version will have exactly this version's
	// files (HEAD is behind it); its results carry over.
	SameFilesAs string `json:"sameFilesAs"`
}

func toVersion(m *project.Manifest, tips map[string][]string) Version {
	parents := m.Parents
	if parents == nil {
		parents = []string{}
	}
	return Version{ID: m.ID, Short: m.ID[:10], Author: m.Author, Time: m.Time, Message: m.Message,
		Parents: parents, Branches: tips[m.ID], AuthorID: m.AuthorID, Branch: m.Branch, Actor: actorOf(m)}
}

// renameAuthors shows members' current names (a rename applies to
// everything they did).
func renameAuthors(names map[string]string, vs []Version) {
	for i := range vs {
		if n := names[vs[i].AuthorID]; n != "" {
			vs[i].Author = n
		}
	}
}

func toVersions(ms []*project.Manifest, tips map[string][]string) []Version {
	out := []Version{}
	for _, m := range ms {
		out = append(out, toVersion(m, tips))
	}
	return out
}

func diffLines(d *diff.SetDiff) []string {
	if d == nil || d.Empty() {
		return []string{}
	}
	return strings.Split(d.Render(), "\n")
}

func toConflicts(cs []project.ConflictItem) []Conflict {
	out := []Conflict{}
	for _, c := range cs {
		x := Conflict{Key: c.Key, File: c.File, Unit: c.Unit, Description: c.Description,
			CanKeepBoth: c.CanKeepBoth, Kind: "set", Name: c.Unit, Ours: "changed", Theirs: "changed"}
		_, inSet, _ := strings.Cut(c.Key, "#")
		switch {
		case c.Hunk > 0 && strings.HasPrefix(c.Key, "text:"):
			x.Kind, x.Name, x.Hunk = "hunk", path.Base(c.File), c.Hunk
			x.Text = &HunkText{Base: hunkSide(c.Base), Ours: hunkSide(c.Ours), Theirs: hunkSide(c.Theirs)}
		case c.Unit == c.File:
			x.Kind, x.Name = "file", path.Base(c.File)
		case strings.HasPrefix(inSet, "track:"):
			x.Kind, x.Track = "track", strings.TrimPrefix(inSet, "track:")
			if _, n, ok := quoted(c.Unit); ok {
				x.Name = n
			}
		}
		// (the words of internal/merge and project.mergeManifests)
		d := c.Description
		if strings.HasPrefix(d, "deleted in ours") || strings.HasPrefix(d, "deleted by you") {
			x.Ours = "deleted"
		}
		if strings.HasSuffix(d, "deleted in theirs") || strings.HasSuffix(d, "deleted by others") {
			x.Theirs = "deleted"
		}
		out = append(out, x)
	}
	return out
}

// quoted splits a merge label, `AudioTrack "Bass"`, into its kind and name.
func quoted(label string) (kind, name string, ok bool) {
	kind, rest, ok := strings.Cut(label, ` "`)
	if !ok || !strings.HasSuffix(rest, `"`) {
		return "", "", false
	}
	return kind, strings.TrimSuffix(rest, `"`), true
}

// combinedOf reads a merge's log (the lines of project.mergeManifests and
// internal/merge) for what came in on its own; other lines are left out.
func combinedOf(log []string) []Combined {
	out := []Combined{}
	seen := map[Combined]bool{}
	add := func(c Combined) {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	for _, l := range log {
		switch {
		case strings.HasPrefix(l, "took theirs: "):
			add(Combined{File: strings.TrimPrefix(l, "took theirs: "), What: "changed"})
		case strings.HasPrefix(l, "deleted (theirs): "):
			add(Combined{File: strings.TrimPrefix(l, "deleted (theirs): "), What: "removed"})
		case strings.HasSuffix(l, ": changed on both sides -> merged"):
			add(Combined{File: strings.TrimSuffix(l, ": changed on both sides -> merged"), What: "changed"})
		default:
			// A set's track: `Song.als: AudioTrack "Choir": added from theirs`.
			file, rest, ok := strings.Cut(l, ": ")
			if !ok {
				continue
			}
			label, what, ok := strings.Cut(rest, `": `)
			if !ok {
				continue
			}
			_, name, ok := quoted(label + `"`)
			if !ok {
				continue
			}
			switch {
			case strings.HasPrefix(what, "added from theirs"):
				add(Combined{File: file, Name: name, What: "added"})
			case what == "took theirs":
				add(Combined{File: file, Name: name, What: "changed"})
			case strings.HasPrefix(what, "removed"):
				add(Combined{File: file, Name: name, What: "removed"})
			}
		}
	}
	return out
}

func nonNil[T any](xs []T) []T {
	if xs == nil {
		return []T{}
	}
	return xs
}
