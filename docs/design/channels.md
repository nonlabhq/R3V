# Stable and Nightly

Status: built.

One repository, one `main`, two release lines:

- **Nightly** is `main` as it is, built with the `nightly` build tag:
  whatever is behind the tag. Today that is moving projects between teams
  (`project.MoveProjects`, [moving.md](moving.md)), R3V Cloud teams'
  storage cleanup and early uploads (`remote.HostedCleanup`,
  [storage-cleanup.md](storage-cleanup.md)) and the app's style lab;
  a project kind still in testing would come in the same way, through a
  Nightly-only import in `presets/` (there is none now).
- **Stable** is cut from `main` when it is ready, built without the tag:
  every project kind (Live, Unity, Unreal, Godot, design files, code), on
  a team's own storage or R3V Cloud. A fix for a Stable release that can't
  wait goes on a `release/x.y` branch and back to `main`.

A feature graduates by moving out from behind the tag, not by moving code
between branches.

## Builds and versions

```
scripts\build-windows.ps1 -MinVersion 0.1.0                    # Stable  0.1.0
scripts\build-windows.ps1 -MinVersion 0.1.0 -Channel nightly   # Nightly 0.1.0-nightly.202610061200
```

`internal/version.Version` is the release a Nightly leads up to; the build
script adds `-nightly.<UTC time>` (`version.Build`, set with `-ldflags -X`),
and `version.Channel` comes from the build tag. Versions sort as semver:
`0.1.0-nightly.x` < `0.1.0-nightly.y` < `0.1.0` < `0.2.0-nightly.x`. So
right after cutting a Stable release, `main` moves to the next version.

Windows file properties only take numbers: the installer and `R3V.exe`
carry `0.1.0.0` (`NUMVER`), the installer's name the full version.

## Updates: one app, two feeds

The channel is a setting (Settings → Updates → Channel, kept in teams.json
as `channel`; empty means the build's own). Stable and Nightly are the same
app: same install folder, same settings, so both must read what either
writes.

| Chosen | Feed | Notes |
|---|---|---|
| Stable | GitHub releases (`update.json`) | From a Nightly: it stays until a Stable release sorts after it (0.1.0 after 0.1.0-nightly.x). Never back to an older version. |
| Nightly | `nightly.json` in the releases bucket (`update.NightlyFeed`), published with `go run ./cmd/publish <installer> <version> -min 0.1.0` | From Stable, the latest Nightly is offered even when it sorts before this version (`update.SwitchTo`). |

Both feeds are signed with the release key.

## Teams with Stable and Nightly members

Stored data is forever, and a team can mix channels. So a Nightly feature
that changes what a team stores is a **team feature**: the build registers
it (`ext.RegisterTeamFeature`), and it is only used once the team turns it
on (`remote.EnableFeature`, listed in team.json as `features`). From then
on, a R3V that doesn't know it stops before working with the team
(`remote.CheckFeatures`, from `Repo.Client` and the team overview) and says
to update or switch to Nightly (CLI: `team_needs_features`, exit 6).

Not every addition needs one. Data that every R3V since 0.1.0 already
keeps and ignores safely (a new field in a record, which every R3V
rewrites whole with the fields it doesn't know; new keys outside what
storage cleanup looks at) only adds: older builds work with the team as
before and just don't show it. Members' and projects' looks are such data
([looks.md](looks.md)), and so are sections and archived projects
([sections.md](sections.md), [archive.md](archive.md): an older R3V shows
the projects ungrouped, archived ones too). A team feature is for what an older R3V would
misread, lose or delete.

The agents' features (in every build since 0.3: workspaces, steps, agent
locks, results, undo-merge) need none either. What they keep is this
computer's (`.r3v/steps/`, the store's `results/`, `.r3v/agent-locks`, a
workspace's link and the main copy's list of them), never the team's;
steps are local versions that every R3V's local cleanup already keeps.
What reaches the team is what any R3V writes: versions (an agent's
`actor`, an undo-merge an ordinary version), branches, and branch records
whose `kind` and `owner` (an agent's branch) every R3V since 0.1.80
keeps when it rewrites one. The agents' Workflow settings are the
`workflow` team feature already.

Parked changes (in every build since 0.3, [parking.md](parking.md)) need
none: a parked set is a version never shared, named by a record in
`.r3v/parked/` on this computer, whose contents every R3V since 0.1.34
keeps when it tidies (local pruning and the kept-work cleanup leave them
alone). The team sees only a copy's workspace record naming the branches
it has changes parked on (`parked`), a field older R3Vs ignore.

Project kinds a Stable build doesn't know say so too: a `.r3v.yaml` naming a
preset only Nightly has fails with "needs R3V's Nightly channel" (CLI:
`needs_nightly`, exit 6). Unity, Unreal, Godot, code and design files are in
every build since 0.2; one still in testing would be such a preset.
