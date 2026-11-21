# Exporting a project as a Git repository

Status: agreed (2026-11-21); built in the Nightly build (`r3v export-git`), the app's part to come.

A project's history written as a Git repository: its versions as commits,
its branches as Git branches, its milestones as tags. For two uses with one
command:

- **Once:** leaving R3V, handing a project over, keeping an archive in a
  format everyone reads. The whole history, not only the files of one
  version (`r3v export` writes one version's files).
- **Again and again:** a code project worked on with R3V and mirrored to
  GitHub (CI, people outside the team). Run again, it adds what is new;
  what it wrote before never changes, so `git push` works without force.

Git back into R3V (commits coming back as versions) is not part of this.

## The command

```
r3v export-git <folder> [--full] [--archived] [--branch NAME… | --line BRANCH]
               [--no-lfs | --no-large] [--large-at SIZE] [--json]
```

- `<folder>`: a new folder (made a Git repository), or one this command
  wrote before (it goes on from there). Any other non-empty folder is
  refused.
- `--full`: every version a commit of its own (default: tidied, below).
- `--archived`: archived branches too, under `refs/archive/<key>`.
- `--branch`: only these branches (and what they come from).
- `--line BRANCH`: only that branch's line (`--line main`): down its first
  parents, each merge one commit with one parent, no other branch. The
  shortest history; tidied as the rest unless `--full`.
- Large files: Git LFS by default (below); `--large-at SIZE` changes the
  size (50MB), `--no-lfs` writes them into Git, `--no-large` leaves them out.
- Contents not on this computer are downloaded first, all in one go;
  the result says how much (`downloaded`).

In the app, later: project Settings → Export → "As a Git repository", the
same choices.

## What becomes what

| R3V | Git |
|---|---|
| a version | a commit: author, time, message, parents as they are |
| a merge | a merge commit, its parents in the same order |
| a branch | a branch of the same key (its name in the commit trailer) |
| an archived branch | `refs/archive/<key>`, with `--archived` (merged ones are in the merges either way) |
| a milestone | an annotated tag (its name, made safe for Git) |
| the agent that made it | trailers: `R3V-Agent: claude-code`, `R3V-Model: …`, `R3V-Step: <session>` |
| the version itself | trailer `R3V-Version: <id>` (or `R3V-Versions: <oldest>..<newest>`) |
| check results | git notes under `refs/notes/r3v-checks` |
| the project's files | what R3V tracks in that version, `.r3v.yaml` included; never `.r3v/` |

Authors: `Name <member-id@users.r3v.invalid>`, the member's id kept so the
same person is the same author everywhere. Later: a mailmap (`--authors
FILE`, member id → name and email) for real addresses.

## Tidied (the default)

Agents commit often: a project can have thousands of versions, most of
them an agent's small moves. By default these are tidied with the rules the
version graph folds segments by (graphSegments.ts), so the two read alike:

- **One commit** for a run of an agent's versions on one branch, in one
  step: its files are the run's newest version's; its message lists each
  version's title; `R3V-Versions` says which versions it holds.
- **Always a commit of its own:** a person's version, every merge (a merge
  commit needs its own parents), a milestone, a version whose checks
  failed, where a branch starts, each branch's newest.

`--full` writes every version.

**Only steps that are over are tidied.** A step still going grows; a commit
made of it now would differ the next time, and a mirror would need a force
push. So the runs of a step not over yet wait, and are written once it is:
another step's version on the branch after it, its end recorded
(`r3v step end`, a tool's hooks), or 30 minutes without a version. What
was written never changes.

## Large files

Git keeps every version of every file in every clone: textures, sounds,
`.blend` and engine assets make a repository too big to clone, and GitHub
refuses files over 100 MB.

- **Default: Git LFS** for files of 50 MB or more, and for binary files
  (as Git tells them: a zero byte in their first 8000): a pointer in Git,
  the file in `.git/lfs/objects`,
  pushed with `git lfs push` to an LFS server (GitHub's, or any). A
  `.gitattributes` says which.
- `--no-lfs`: everything in Git (small projects, or a Git server without
  LFS).
- `--no-large`: large files left out, a line in each commit message saying
  which (the code to GitHub, the assets kept in R3V).

## How

- **`git fast-import`:** R3V writes the stream, the user's `git` writes the
  repository: fast, every Git reads it, no Git library in R3V. `git` must be
  installed (said plainly when it isn't); `git lfs` only for LFS pushes.
- **The same history, the same commits:** times, authors, messages and
  trees fixed by the versions, so the same history exported twice gives the
  same commit ids, on any computer. (Tidied, which steps are over depends
  on when it runs: two exports at different times may wait for different
  runs; each folder's own commits never change.)
- **Going on:** `.git/r3v-export.json` keeps what was written (version →
  commit, the options used). A run with other options than the folder was
  made with is refused (the commits would differ): a new folder for them.
- **Files only on the team's storage** are downloaded as a version needs
  them, each file once (Git keeps each content once too).

## Stopping half-way

Only the Git folder is written; the project, its history and the team's
storage are only read.

| Stopped | Then | Next run |
|---|---|---|
| downloading | some files here | goes on, nothing fetched twice |
| writing commits | fast-import moves no ref before the end: none moved | writes them again (the same commits; Git keeps each once) |
| commits written, `r3v-export.json` not | the refs moved | a folder with commits and no record is refused (export to a new one); a record older than the commits: the versions not in it written again, the same commits |
| moving the refs | some branches at their new commits | moves the rest |

The five checks of development.md: the team's data whole (only read), the
project as it was (only read), what the app offers next safe (export
again), nothing sent twice (nothing sent), nothing left behind (fast-import's
temporary files in `.git`, removed by Git).

## Channels

New, so Nightly first (channels.md): `export-git` in the Nightly build, a
Stable test showing Stable doesn't have it. Nothing a team stores changes:
no team feature.

## Tests

- A history with branches, merges, a milestone, an agent's steps (one over,
  one going on), an archived branch: tidied and `--full`, the commits and
  refs as above.
- Run twice: the same commit ids; run after new versions: only those added,
  nothing before changed (the step going on written once over).
- LFS: a large file a pointer and its object; `--no-large` leaves it out.
- Stopped at each row of the table above, then run again: the same result
  as one run.
- `git fsck` clean on every result.

## Built

`internal/project/gitexport.go` (`ExportGit`), `cli/gitexport.go`;
on in Nightly (`gitexport_nightly.go`), Stable's tests show it's off. Checks
go in as notes saying `R3V checks: pass|fail` (the results' names and notes:
later). The app's Export: next.

## Open

- The default size for LFS (50 MB) and the binary kinds: checked against a
  few real projects.
- Whether the app also offers "mirror to a Git remote" (a remote and a
  push after each export), or leaves pushing to the user.
