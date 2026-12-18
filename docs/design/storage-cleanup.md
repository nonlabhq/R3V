# Storage cleanup

Status: built. A team's own storage as one store; R3V Cloud teams project
by project, for their owners and admins, in Nightly (`remote.HostedCleanup`:
Stable refuses it, `ErrHostedCleanupNotInBuild`, and offers neither it nor
early uploads to R3V Cloud teams).

Deleted projects, uploads that stopped and big files that went up early
([preupload.md](preupload.md)) and were deleted before any commit leave
files in a team's storage that no version uses. Storage cleanup finds them
and deletes them, and must never delete a file a version, a share in
progress or a big file's list of pieces relies on. When in doubt it keeps
the file, or stops and says why.

## The rules

The same everywhere (`internal/remote/gc.go`):

- **Used** are the files the versions name, their folder lists (trees),
  the files every lease names (a share writes `gc/leases/<id>` before it
  uploads and removes it once done; an early upload's lease is never
  removed and lasts 14 days), and the pieces of every stored chunk list,
  used or not.
- A version, a folder list or a chunk list that can't be read stops the
  cleanup: what it uses can't be told, so nothing is taken.
- A file written in the last week is kept: a share uploads files before
  the version that names them.
- An unused file is first **marked**, with when, and **taken** only by a
  cleanup at least a day later, if still unused.
- Taking a file **moves it to the trash** (copied there, then deleted: a
  copy that fails deletes nothing), where it stays two weeks. Reading the
  file brings it back from there (`GetObject`), and `r3v verify --repair`
  does so for a whole project.

## A team's own storage

One store: the versions of every project (also being created or
deleted), the team's `objects/` and `chunked/`; marks in
`gc/candidates.json`, the trash in `gc/trash/`. Anyone with the team's key
may run it (`r3v storage-cleanup`, Team settings › **Storage cleanup**).

## R3V Cloud (Nightly)

The service keeps each project's contents apart (`projects/<pid>/objects/`,
`chunked/`, `snapshots/`), and nobody deletes them but through its cleanup
calls, which are the team's owners' and admins' only:

- `GET …/projects/<pid>/contents?after=` lists a project's contents and
  its trash, with when each was written;
- `POST …/contents/copy {src, dst}` copies within them (to and from
  `trash/`), in storage;
- `POST …/contents/delete {keys}` deletes up to 1,000 of them.

So the cleanup goes project by project (`CollectProjectGarbage`; the whole
team: `CollectProjectsGarbage`), each on its own:

- **Used**: that project's versions and their folder lists, the pieces of
  its stored chunk lists, and every lease of the team (a lease doesn't say
  which project it is for, so all count everywhere: at worst a file is
  kept a while longer).
- **Stored**: that project's `objects/`.
- Marks in `gc/candidates/<pid>.json` (the team's `gc/` keys are the
  owners' and admins'; leases anyone who writes may write).
- The trash is the project's own: `projects/<pid>/trash/objects/…`. Read
  back by an owner or admin, a taken file comes back from it; for anyone
  else it stays missing (the service copies contents for owners and admins
  only), as any missing file: an admin's read or `verify --repair` brings
  it back.
- A project whose version or list can't be read is left as it is, named in
  the report with why; the others go on. A member who isn't an owner or
  admin is told cleanup is theirs (`ErrCleanupAdminsOnly`) and nothing is
  changed.
- Deleted projects aren't listed (the service keeps them 30 days to
  restore, then removes them whole), so they aren't touched.

The storage teams' `CollectGarbage` still refuses an R3V Cloud team
(`ErrCleanupPerProject`): read as one store, one project's files would
look unused to another's versions.

## Stopping half-way

A cleanup can stop at any point (the connection lost, R3V closed). On R3V
Cloud it writes in this order, per project: the copies into the trash, the
deletes of what was copied (in batches), the trash's old files and stale
chunk markers, then the marks. (On a team's own storage each file is
copied, then deleted, in turn; the rest is the same.) Where it can stop,
what is there, and what the app shows:

| Stopped | In storage | The app |
|---|---|---|
| While reading (versions, lists, leases) | nothing changed | the error; **Find unused files** again |
| During the copies | some files both in place and in the trash; nothing deleted | the error; the next cleanup copies them again and goes on |
| During the deletes (a batch failed) | the taken files in the trash, some still in place too | the error; the next cleanup takes the rest (still marked, still unused) |
| Before the marks are written | files taken; the marks as the cleanup before left them | the error; the next cleanup marks afresh (what is gone isn't listed) |
| Between projects | earlier projects done, later ones untouched | the error (or the report, with the projects left named) |

In none of them is a file a version uses missing: those are never copied
or deleted. Nothing is left behind for good: copies in the trash go after
two weeks, and a mark of a file no longer there is dropped by the next
cleanup. `internal/remote/gc_hosted_test.go` stops a cleanup at the
copies, the deletes and the marks and checks this.

## In the app

Team settings › General › **Storage cleanup**, on a team's own storage for
everyone, on R3V Cloud (Nightly) for its owners and admins (`TeamSummary.CanCleanUp`,
known once the team is asked). **Find unused files** counts them (and when
they can go); **Delete N files** takes those due. On R3V Cloud the counts
are the projects' summed, and a project left as it was is named with why.

## Not yet

- Cleanup run by the service itself (no admin's computer needed).
- Leases saying which project they are for.
