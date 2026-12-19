# Development

How R3V is built, how to build it, and how it is tested. For using R3V, see the [README](../README.md).

## Build

Requirements: Go 1.27+, Node.js, the Wails v3 CLI (`wails3`) and, for the installer, NSIS.

```
go build -o r3v.exe ./cmd/r3v                       # command line tool
go test -timeout 30m ./...                                # all Go tests (internal/project takes ~10 min)
powershell -ExecutionPolicy Bypass -File scripts\build-windows.ps1   # -> dist\R3V-<version>-setup.exe
```

The release number lives in `internal/version/version.go`; the build script reads it for the installer name and the file properties of `R3V.exe`.

Two release lines come from `main`: Stable (the default build) and Nightly (`-tags nightly`; the build script's `-Channel nightly`), which adds what is still in testing (today: moving projects between teams, and the style lab). Run their tests with `go test -tags nightly ./...` too. See [design/channels.md](design/channels.md).

The desktop app is in `desktop/` (Go + Svelte 5 frontend in `desktop/frontend/`). After changing Go methods the frontend calls, regenerate the TypeScript bindings:

```
cd desktop
wails3 generate bindings -ts
cd frontend && npx svelte-check && npm run build
```

To try the desktop UI in a browser (no native dialogs), build it in server mode:

```
cd desktop
go build -tags server -o bin/R3V-server.exe ./cmd/r3v-desktop
set WAILS_SERVER_PORT=8765
set R3V_CONFIG_DIR=%TEMP%\r3v-dev      # a fresh settings folder (shows onboarding)
set R3V_DEV_PICK_DIR=C:\path\to\a\folder   # what the folder picker returns
bin\R3V-server.exe                         # then open http://localhost:8765/
```

For the app's look, `go run ./desktop/cmd/r3v-demo` (from the repository
root, after building `bin/R3V-server.exe`) runs that build on a made-up team
instead: teammates, a branch, a version to get and unsaved changes, made
afresh each time in a temporary folder, with the team's storage in memory.
Build it with `-tags server,nightly` to get the Style lab (Ctrl+Alt+L, in
every Nightly build): looks to try (`src/lib/themes.ts`) and knobs for
spacing, corners, borders, shadows, see-through surfaces, accent and font.
"Copy as CSS" gives the tokens of what is on screen, to make it the default
in `src/shared/tokens.css`.

## Layout

- `cmd/r3v` — command line tool (package `cli`; `--json` results and error codes in `cli/output.go`)
- `docs/` — also a Go package: embeds `agents.md` and `agents-snippet.md` for `r3v help agents [--snippet]`, and `profiles.md` for `r3v help rules`
- `desktop/` — Windows desktop app (Wails v3, Svelte 5); installer in `desktop/build/windows/installer.nsi`
  - `desktop/frontend/src/shared/` — what the App shares with R3V Cloud's web app (tokens, icons, the version graph, small components), imported as `$shared/…`; it never imports the App (its README)
- `internal/xmltree` — ordered XML tree with byte-exact round-trip of Live's output
- `internal/als` — Live Set model, content fingerprints (noise-aware), structural validator
- `internal/diff` — track-level semantic diff
- `internal/merge` — track-level 3-way merge (tracks, placement, order, sends, globals) with id repair
- `internal/store` — content-addressed blob store (SHA-256)
- `internal/project` — versions, status, history, restore with sample relinking; `sync.go` does save/update/clone and merges
- `internal/teamwatch` — background watcher: tells about versions teammates committed on the project's branch (never changes files)
- `internal/livecheck` — detects a running Live before rewriting sets
- `internal/manifest` — version records and folder trees
- `internal/remote` — the `Backend` interface and its implementation on S3-compatible object storage (extensions can register more)
- `internal/teams` — per-user team store (`%APPDATA%\R3V\teams.json`): team addresses, credentials, project locations
- `internal/version` — release number, channel (Stable or Nightly) and Nightly build stamp
- `presets/` — the project kinds beyond Live (Unity, Unreal, Godot, code, design files); a kind still in testing comes in through a Nightly-only import of its own
- `cmd/publish` — publishes a Nightly installer and its signed feed to the releases bucket
- `testdata/golden` — the expected output of diff and merge: the specification
- `testdata/live/` — sets saved by Ableton Live 12.3.1 (a project, its Backup folder, two hand-made branches): the fixtures, read byte for byte

## Tests

- `go test ./...` runs everything that needs no network; `go test -tags nightly ./...` the Nightly build too.
- `npm test` (in `desktop/frontend`) runs the frontend's tests: logic in `.ts` files and components rendered in jsdom, with the Go bindings mocked (`vi.mock("./api")`; see `KeptSamples.test.ts`).
- `npm run smoke` (in `desktop/frontend`) runs the app's main paths in Edge: it builds the frontend and the server build, starts the demo team (`desktop/cmd/r3v-demo`: storage in memory, no network, no keys) on its own folder and port, and goes through opening a project, the graph, a version, a set's preview, getting a teammate's version, committing, the shortcuts and the settings, failing on any error in the page (`desktop/frontend/smoke`). Run it after changes to the app's screens or flows.
- Interruptions (see below): `internal/project/crash_test.go` cuts a share off after each of its writes in turn; `resume_test.go` cuts updates and clones off at each of their reads, and resumes cut uploads; `killed_test.go` kills R3V (a child process: no deferred cleanup runs) in the middle of a commit, an update, a clone and a background upload. The fake S3 (`internal/remote/s3test`) has `CutAfter` / `CutReadsAfter` for a lost connection and `OnWrite` / `OnRead` to act at a given request.
- The end-to-end run (real storage, two computers simulated; kept outside this repository) runs in full before every release.
- `internal/remote/backendtest` is a contract test every storage backend must pass. It runs against an in-memory bucket and a fake S3; to run it against a real bucket:

  ```
  set R3V_TEST_STORAGE=<connection code>
  go test ./internal/remote -run Live -v
  ```

  It has been run against Versity S3 Gateway and Cloudflare R2.
- Diff and merge must keep producing `testdata/golden` exactly (`go test ./internal/merge`). The golden data pins their output byte for byte; change it only on purpose.

`go test ./internal/merge` compares Go merge/diff/validate output byte-for-byte against the golden data (skipped when absent).

### Interruptions

The connection can drop and R3V can be closed or crash at any moment. Every step that writes to the team's storage or to the project (commit, share, update, clone, switch, background upload) is tested both ways, failing (a lost connection: every request fails from some point) and killed (the process ends: nothing after runs), at the start, the end and points between. After each, a test checks that:

1. the team's data is whole: a teammate gets a whole version, the one before or the new one;
2. the project's files are as they were, or complete (a switch that stopped half-way says so and can be put back: the app offers it, and the next command line command that gets the lock does it itself, unless a tool has the project open or a file changed since; `cli/recover.go`. A file changed since is never replaced without asking: the app lists them first. Until the files are put back no commit takes them: `ErrSwitchUnfinished`);
3. what the app offers next is safe and finishes the job (no commit offered on a download that didn't finish, say), and doing it again works;
4. doing it again doesn't send again what already went up (a few small records aside);
5. nothing is left behind for good: temporary copies, registrations, locks.

A new step lists its states in between (in its design note or pull request): where it can stop, what is on disk and in storage then, and what the app shows and allows. Reviews ask of each write: what if it stops here?

## Lanes

Work goes in lanes, each a session of its own; only Core merges into `main`.

| Lane | What | Owns | Where in this repository |
|---|---|---|---|
| Core | this repository: the command line, the app, what is stored, releases | `main`, the version, tags, releases, the end-to-end run | the main checkout, short branches `feat/…`, `fix/…`, `ui/…`, `docs/…` |
| Cloud | the private R3V-Cloud service, and its client here (`internal/cloud`, the broker in `internal/remote`) | the R3V-Cloud repository (its `main`, its deployments) | `feat/cloud` only, in `../R3V.wt/cloud` |
| Web | what this repository gives R3V Cloud's web version: the formats' test data and notes (`testdata/formats`, `docs/design/formats.md`), the app's `r3v://` links | its branches | `feat/web-…`, in `../R3V.wt/web` |
| Experiments | a direction being tried | its branch | `exp/<name>`, in `../R3V.wt/<name>`, one worktree each |

### Rules

1. **Only Core merges into `main`**, changes the version, tags and releases
   (after the full end-to-end run). Other lanes hand over; they don't merge,
   not even a small fix in their own package: a change that looks like one
   lane's can reach Stable or the settings both channels share.
2. **New things arrive behind Nightly**: a preset imported only by Nightly
   builds, a build tag, or a switch set only in a `nightly` file (as
   `project.MoveProjects` is), with a Stable test that shows Stable doesn't reach
   it. Moving one into Stable takes the gate away and turns its Stable test
   into one that Stable has it. Stable and
   Nightly share the settings folder (teams, sessions): what Nightly writes
   there, Stable must be able to ignore safely.
3. **What must not break** (AGENTS.md) is Core's: stored formats, content
   hashes, chunk boundaries, what a team stores, the CLI's `--json` and
   error codes. A lane needing to change one says so in its hand-over;
   Core decides (and whether a release must force updating).
4. **A lane's worktree is its own.** Don't edit another lane's worktree or
   its uncommitted files (generated noise included): tell its session.
5. **Every report names the repository** (R3V or R3V-Cloud), the branch
   and the commit.

### Handing over to Core

1. The lane merges `main` into its branch, then runs `go vet` and
   `go test` both plain and with `-tags nightly`, and, for UI changes,
   `npx svelte-check`, `npm test` and `node scripts/i18n-check.mjs`.
2. It sends Core a message (between sessions) saying:
   - what changed, and why;
   - where the risks are (Stable, shared settings, storage, interruptions);
   - whether it touches anything on the must-not-break list;
   - the tests run, and their results;
   - the R3V-Cloud commit or deployment it goes with, if any.
3. Core reviews it (see How Core reviews): correctness, the
   must-not-break list, the interruption checks (see Interruptions), and
   that Stable stays as it was.
4. Core fixes what it finds on `fix/<lane>-review` on top of the lane's
   branch and merges both with `--no-ff`; something that needs rethinking
   goes back to the lane instead.
5. Core tells the lane, which merges `main` back and reviews Core's fixes
   (it knows its code best).
6. Releasing stays Core's, after the full end-to-end run.

### How Core reviews

A lane can run the same checks before handing over.

1. **The hand-over**: the five points above are there (else Core asks
   first); the branch has `main` in; `git log main..BRANCH` and
   `git diff --stat main...BRANCH` say what it holds.
2. **The checks**, in a worktree of Core's own (`../R3V.wt/review-<lane>`,
   never the lane's): `go build`, `go vet` and `gofmt -l`; `go test
   -timeout 30m ./...` plain and `-tags nightly`; for UI changes
   `npx svelte-check`, `npm test`, `node scripts/i18n-check.mjs` and
   `npm run smoke`; bindings with only real changes (`git diff -w`).
3. **By hand, the riskiest first**:
   - *Stable as it was*: what's new is behind Nightly, with a Stable test;
     Stable's `r3v -h` and app look the same.
   - *What must not break* (AGENTS.md): stored formats, hashes, chunk
     boundaries, what a team stores, the CLI's `--json` (fields added,
     never renamed or removed) and error codes, the settings folder both
     channels share (new fields safe to ignore).
   - *Interruptions*: a new step that writes to storage or the project
     has its kill tests and says what the app shows in between.
   - *Secrets and outside input*: no keys, codes or sessions in logs,
     errors or test output; what comes from outside (a link, a file, the
     service) is checked before it's used.
   - *The code*: as the code around it; words as docs/design/ux-principles.md;
     colours and sizes from the tokens; every locale.
   - Correctness: a code review of the whole diff (several reviewers in
     parallel), weighed with the above.
4. **The outcome**: small things fixed on `fix/<lane>-review`, both merged
   `--no-ff`; what needs rethinking goes back to the lane with the list.
   Then the version, a Nightly to try, and the lane told (it merges
   `main` back and reviews Core's fixes). Every review is reported with
   the repository, the branch and the commit: found, fixed, sent back.

For the Web lane in particular:

- `testdata/formats` is in a public repository: files whose licence and
  source are known, no one's personal data, small (made by a program
  where possible, not big binaries).
- `docs/design/formats.md` is what R3V Cloud's readers (TypeScript) and
  this repository (Go) both follow: a Go test reads the same
  `testdata/formats`, so the two can't drift apart.
- `r3v://` links come from outside (a web page, another program): they
  only show (a project, a version), never act (download, update, change
  files); what they carry is checked strictly (no paths of their own, no
  commands); registered for the user only; passed to the R3V already
  running; behind Nightly, with a Stable test that Stable doesn't
  register them.

### Between this repository and R3V-Cloud

- The service's API is R3V-Cloud's `docs/api.md`. A change to it is said
  in the hand-over, and keeps released Nightlies working (or ships with
  them).
- Tests here use fake services; a test against the test service runs only
  when asked (a build tag or an environment variable).
- This repository is public: the client only. The service's code, accounts
  and keys stay in R3V-Cloud. Secrets (sessions, presigned addresses,
  invitation tokens, storage keys) never go into logs, errors or test
  output.

### Experiments

- A branch `exp/<name>` from `main`, in `../R3V.wt/<name>`. It can build
  Nightly installers to try; it doesn't publish them.
- To keep it: rename it `feat/<name>`, put what it adds behind Nightly,
  and hand it over.
- To stop it: say why in its design note (parked, and what would bring it
  back), then remove its worktree; the branch can stay.

### Files every lane touches

- Translations: add keys at the end of every locale; never reorder or
  rewrite others'. Conflicts are Core's to settle at the merge.
- Bindings: commit only the files with real changes (`git diff -w`).
- Notes for one moment (a review's notes): delete them, don't commit them.
  Decisions go in `docs/design/`.

## Design notes

In `docs/design/`. Each says its status at the top.

How to work:

- [ux-principles.md](design/ux-principles.md) — how R3V treats the people using it; decides what no note covers
- [channels.md](design/channels.md) — Stable and Nightly, team features
- [extending.md](design/extending.md) — builds with extensions (`ext`): presets, merges, backends
- [agent-field-test.md](design/agent-field-test.md) — checking by hand that an AI agent finds its own way with R3V

What is stored:

- [formats.md](design/formats.md) — what R3V writes in a team's storage, for readers outside R3V
- [storage-backends.md](design/storage-backends.md) — the `Backend` interface: a team's own bucket, R3V Cloud
- [tree-manifests.md](design/tree-manifests.md) — versions as folder trees
- [chunked-files.md](design/chunked-files.md) — big files stored in pieces
- [preupload.md](design/preupload.md) — big files up before the commit
- [storage-cleanup.md](design/storage-cleanup.md) — deleting what no version uses: a team's own storage, R3V Cloud project by project
- [als-format-notes.md](design/als-format-notes.md) — findings about Live's `.als` format

Versions and branches:

- [branch-tree.md](design/branch-tree.md) — every version keeps its branch: the history as a tree
- [branches.md](design/branches.md) — branch names, colours, deletes and milestones
- [parking.md](design/parking.md) — changes kept when you switch
- [take-back.md](design/take-back.md) — Undo commit
- [git-export.md](design/git-export.md) — a project's history as a Git repository (planned)

Teams:

- [team-settings.md](design/team-settings.md) — team and project settings: General, Workflow, Activity, Usage
- [locks.md](design/locks.md) — file locks (R3V Cloud teams)
- [backup.md](design/backup.md) — team backups and restores
- [moving.md](design/moving.md) — a project to another team, a team to R3V Cloud
- [sections.md](design/sections.md) — named groups of a team's projects
- [archive.md](design/archive.md) — archiving a project for the whole team
- [looks.md](design/looks.md) — pictures, icons and colours of members and projects

AI agents:

- [agent-workspaces.md](design/agent-workspaces.md) — several agents on one project: workspaces, agent locks, results
- [agent-identity.md](design/agent-identity.md) — which agent made a version
- [steps.md](design/steps.md) — an agent's moves, to go back to

Parked:

- [resolve.md](design/resolve.md) — DaVinci Resolve projects
