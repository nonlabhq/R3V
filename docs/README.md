# R3V documentation

The guides for using R3V, also published at [r3v.so/docs](https://r3v.so/docs).

## Using R3V

- [Getting started](getting-started.md): setting R3V up for yourself or a team, and using it every day (Windows). Also in Traditional Chinese: [入門指南](zh-TW/getting-started.md).
- [R3V for Git users](git-users.md): where R3V differs from Git, and why.

## AI agents

- [R3V for AI agents](agents.md): how an AI agent (Claude Code, Codex, Cursor…) uses R3V in a user's project.

## Reference

- [Command line tool](cli.md): the r3v command, for scripts, AI agents and a few advanced tasks.
- [Project rules](profiles.md): which files a project's versions leave out, and how its files merge.
- [Glossary](glossary.md): the words R3V uses, and how each compares with Git's.

## For contributors

Building R3V and how it is tested: [development.md](development.md). The
design notes in [design/](design/) are for the people working on R3V: they
stay here and are not part of the website.

### How the website is made

The R3V Cloud web app builds r3v.so/docs from this folder at the Stable
release it pins, so the pages here are the only copy: change them here.
[nav.json](nav.json) is the website's navigation:

- `sections`: the sections in order, each a `title` and its `pages` in
  order. A page is its `path` (from the repository's root), `slug` (its
  address under /docs), `title` and `summary` (word for word the page's
  first paragraph).
- `languages`: `en` is the sections above. Another language lists the
  pages it has in its own words (`pages`, as above); the website shows the
  `fallback` language's page for the rest.
- `external`: files the pages link to that aren't pages (design notes,
  say): the website links them to GitHub, at the same release.
- `internal`: files and folders (ending in `/`) under docs/ that aren't on
  the website.

Every page starts with its title (`# …`) and a one-line summary. A link
between files is always a relative path to the `.md` file, with an
`#anchor` when it points into a page (GitHub's anchors: the heading in
lower case, spaces as `-`, punctuation left out): the website turns a link
to a page into its address, and a link to anything else into its GitHub
address, which it finds in `external`. So a page links into design/ only
through `external`.

A translation keeps its English page's headings, one for one, and says at
the top which page to trust if they differ.

`go test ./docs` checks all of it: every file under docs/ is a page or
internal, every page has its title and summary, every link and anchor
exists, every link out of the pages is a page or external, a translation
has its English page's headings, and this list follows nav.json.
