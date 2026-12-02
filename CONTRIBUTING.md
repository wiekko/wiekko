# Contributing

## License and sign-off

Wiekko is licensed under the [European Union Public Licence v1.2](LICENSE) (`EUPL-1.2`).

Wiekko does not accept outside contributions at this time: the public repository on GitHub is a read-only
mirror, and pull requests and issues there are not reviewed. The rules below apply to every commit in the
development repository and to any contribution accepted in the future, which is licensed under the same
terms.

Every commit must be signed off under the [Developer Certificate of Origin 1.1](DCO): the sign-off states
that you wrote the change or otherwise have the right to submit it under the project's licence. Add it with
`git commit -s`, which appends a line with your name and email from `git config`:

```text
Signed-off-by: Jane Doe <jane@example.org>
```

Use your real name. Commits without a sign-off are not merged; to add one afterwards, run
`git commit --amend -s` for the last commit or `git rebase --signoff main` for a branch.

Every source file starts with an SPDX header naming its copyright holder and licence:

```go
// SPDX-FileCopyrightText: 2026 Jesco Freund (daemotron)
// SPDX-License-Identifier: EUPL-1.2
```

Add it to new files with the comment syntax of their language (`#` for shell, PowerShell and config files,
`/* */` for CSS, `<!-- -->` for HTML, after a shebang or doctype line). Released database migrations are
the exception: they must never change, so they carry no header. Third-party files (the vendored
`*.min.js` libraries and the fonts) keep their own licences.

## Building

Wiekko needs Go 1.26 or newer (the `go` line in `go.mod`); the `toolchain` line names the release it is
built and tested with. Older distribution packages work as well: since Go 1.21, `go` reads that line,
fetches the named toolchain once (from the Go module proxy, verified against the Go checksum database)
and uses it for this repository, `gopls` included. This needs automatic toolchain switching, which some
distributions turn off:

```sh
go env GOTOOLCHAIN              # "auto" or "path+auto": nothing to do
go env -w GOTOOLCHAIN=auto      # if it prints "local"
```

Local builds need `just` and the Tailwind CSS v4 standalone CLI (`tailwindcss`) on the `PATH`. The templ
generator needs no install: the `justfile` runs it at the version pinned in `go.mod`.

```sh
just build     # vet and build wiekkod and wiekko
just dev       # regenerate templates and CSS on change, run the server
just test      # SQLite only: PostgreSQL subtests skip without a server
just test-pg   # also PostgreSQL, on a throwaway server in a container
```

| Binary    | Source        | Purpose                                                      |
|-----------|---------------|--------------------------------------------------------------|
| `wiekkod` | `cmd/wiekkod` | The server: web UI and REST API                              |
| `wiekko`  | `cmd/wiekko`  | The command line client, talking to the server via REST only |

For release binaries, `just container-build [os] [arch]` builds in a container (podman, else docker;
override with `CONTAINER_ENGINE`) with Go, templ and Tailwind pinned in the `Dockerfile`, and
writes the binaries to `build/<os>-<arch>/`. The host needs only the container engine and `just`.
The CLI release archives for every platform come from `just dist` (see "Download site" below).

## Releasing

The version lives in `internal/buildinfo/VERSION`, so every build has it, with or without `.git` and
without access to the repository's tags. It holds either a release (`v0.9.1`), on the commit tagged
with it, or the release the work is based on, marked `+dev` (`v0.9.1+dev`), on every commit after it.
Builds between releases add the commit when they know it (`v0.9.1+dev.4161949abcde`, `.dirty` for a
modified tree). The `+dev` marks what a build is based on, not what comes next: whether the next release
is a patch or a minor one is decided when it is made.

```sh
just release v0.9.2          # check, test, commit, tag; push nothing
just release v0.9.2 push     # the same, then push both commits and the tag
```

The recipe refuses to run outside `main` or a `release/*` branch, with uncommitted changes, for an
existing tag or for a version not higher than the one in `VERSION`. It runs `go vet` and the tests
(SQLite only; run `just test-pg` first for SQL changes), then makes two commits: "bump version to
v0.9.2", tagged `v0.9.2`, and "start development after v0.9.2", which sets `VERSION` to `v0.9.2+dev`.

Branches: `main` can always be deployed, and releases are made from it. A version that needs fixes
after newer releases gets a `release/<major>.<minor>` branch from its last tag when that need arises,
not before; fixes are cherry-picked onto it and released there with the same recipe.

`stable` points to the newest final release: a release from `main` without pre-release suffix moves it
to the release commit (the tagged one, not the `+dev` commit after it), in the same atomic push as the
commits and the tag. Deployments track `stable`, so they get releases only; pre-releases and releases
from `release/*` branches leave it alone. The push only fast-forwards `stable`: never commit to it or
move it by hand, or the next release's push fails.

Moving `stable` also publishes the release's CLI binaries on wiekko.net (see "Download site" below);
releases from `release/*` branches are published there by hand.

The tags still matter: the documentation site publishes one version per tag (see below). The
`VERSION` build argument of the `Dockerfile` overrides the version from the source tree, for special
builds only.

## Testing

Integration tests run on both SQLite and PostgreSQL to catch dialect differences. The PostgreSQL runs need
a server named by `WIEKKO_TEST_POSTGRES_DSN` (a `postgres://` URL whose role may create databases);
`just test-pg` starts one with podman or docker and removes it afterwards. Without a server those subtests
are skipped, not failed; set `WIEKKO_TEST_POSTGRES=required` where PostgreSQL coverage must not be
skipped silently, such as CI.

Every top-level Go test is a test case in Wiekko, identified as `wiekko.net/<package>.<TestName>`, with a
pyramid level (Unit; Integration for tests against a database; End-to-End for the CLI's `e2e_*` tests)
and the capability it belongs to. Register new tests with, for example,
`go test -json ./internal/service | wiekko test sync --capability Backlog --pyramid-level Unit`, and
link a test to the requirement it verifies with `wiekko test link <identifier> --req FR-12`. Name the
requirement in the test's comment, too.

## Web UI routes and forms

Register signed-in page routes with `pageAuthed` or `pageAdmin` (uploads: `pageUpload`) in
`internal/router/pages.go`; both check the CSRF token on `POST`, `PUT`, `PATCH` and `DELETE`, and
`TestPageRoutesRequireCSRF` fails for a mutating route that skips it. htmx requests send the token as a
header from the app layout. A plain HTML form (no `hx-post`) must carry it itself:
`<input type="hidden" name="_csrf" value={ props.Meta.CSRFToken }/>`.

## Specification and documentation

The specification (what Wiekko *shall* do) lives in Wiekko itself, as a product on cloud.wiekko.net that
`.wiekko.json` binds this repository to; `AGENTS.md` explains how to read it with the `wiekko` CLI or its
MCP server. Access to that product is by invitation: ask a maintainer for an account, then run
`wiekko login`. Identifiers in code, comments and docs (FR-…, AC-…, SC-…, UC-…, DOC-…) are the ones in
Wiekko. The specification used to live in `docs/spec/` with other identifiers; each item in Wiekko names
its earlier one as its legacy ID, and git history has the old files. `docs/` describes how Wiekko behaves
and how to use it, for administrators, users and CLI users; see [docs/index.md](docs/index.md).

Implementation plans live in `docs/tmp/` while their work is in progress. When a plan is done, move what
stays true (decisions, configuration, behaviour) into the permanent docs and delete the plan. Permanent
docs never link into `docs/tmp/`.

## Documentation site

The user, administrator, CLI and API documentation is published at `docs.wiekko.net`, built with
[mdBook](https://rust-lang.github.io/mdBook/). The pages stay in `docs/`; `docs-site/` holds only the site
tooling, so none of it is published.

- **What gets published:** only the pages listed in [docs/SUMMARY.md](docs/SUMMARY.md), which is also the
  site's navigation. Add new pages there. `docs/decisions/` and `docs/tmp/` are left out on purpose.
  The repository is private, so published pages must not link to it: mention such files by path
  (`docs/decisions/`, `CONTRIBUTING.md`) instead.
- **Versions:** the site serves `main` as `/latest/` (with a banner saying it may describe unreleased
  features), every release tag `v*` as `/<tag>/`, and the newest release that is not a pre-release as
  `/stable/`, where the site's root redirects. A menu in the header switches between versions. Tags from
  before the site existed (without `docs-site/book.toml`) are skipped.
- **Preview:** `just docs` serves the working tree with live reload on port 3000 (needs `mdbook`).
  `just docs-build` builds all versions into `build/docs-site/`, and `just docs-container` builds and runs
  the deployed image on port 8080.

- **Logo:** `docs-site/theme/favicon.svg` is a copy of `web/static/img/logo-icon.svg`, and
  `docs-site/theme/logo.js` inlines a copy of `web/static/img/logo.svg` at the top of the sidebar. Update
  both copies when the logo changes.

`docs-site/build.sh` builds the versions, `docs-site/Dockerfile` runs it (mdBook pinned by version and
checksum) and serves the result with nginx on port 8080.

The release tags come from git. Locally, the build uses the checkout's `.git`. Coolify, however, hands
the build only the working tree without `.git`, so there the build clones the repository over HTTPS.
The repository is private, so this needs a read-only access token, given to the container build as the
BuildKit secret `DOCS_GIT_TOKEN` (never as a build argument). Without `.git` and without a token, the
build publishes `/latest/` only and says so; with a token that fails, the build fails.

### Deployment

The site is deployed as its own Coolify application. [docs-site/DEPLOYMENT.md](docs-site/DEPLOYMENT.md)
describes the setup (Forgejo token, Coolify settings, webhook), what to check in the deployment log,
releases, and moving to another server.

## Download site

wiekko.net serves a landing page, the CLI install scripts (`install.sh`, `install.ps1`) and the CLI release
archives under `/releases/`, which `wiekko update` also reads. Everything for it lives in `site/`:

- `site/www/`: the landing page and the install scripts, served as they are. `site/www/favicon.svg` is a
  copy of `docs-site/theme/favicon.svg`, and `index.html` and the legal pages inline a copy of
  `web/static/img/logo.svg`; update them when the logo changes.
- The legal pages, served without `.html`: `impressum` and `datenschutz` (German, binding), `imprint` and
  `privacy` (English translations), styled by `legal.css`. The provider's name, address, email and phone
  are placeholders (`{{LEGAL_NAME}}` etc.) that `site/legal.sh` fills in from build arguments when the
  image is built (see `site/DEPLOYMENT.md`, "Imprint details"); never commit the real details. They cover wiekko.net, docs.wiekko.net and
  cloud.wiekko.net: the documentation links to them from its sidebar, and cloud.wiekko.net through
  `WIEKKO_IMPRINT_URL` and `WIEKKO_PRIVACY_URL`. Keep both languages in step, and update the privacy
  notice when what the sites or the server store changes (cookies, browser storage, logs, processors).
- `site/dist.sh`: builds the CLI for linux, darwin and windows on amd64 and arm64, and writes per release
  `wiekko_<version>_<os>_<arch>.tar.gz` (`.zip` for windows), `SHA256SUMS` and `release.json`
  (`{"version", "api_level"}`). Only release versions are packaged; a `+dev` tree fails.
- `site/Dockerfile`: runs `dist.sh` with the pinned Go toolchain and serves the result with nginx on port
  8080. Each image holds only the release it was built from.
- `site/publish-releases.sh`: runs when the container starts and copies the image's release to the volume
  at `/data/releases/`, where releases collect, and points `latest.json` at it.

The archive and file names are a contract with `internal/cli/update` and the install scripts; change them
together.

- **Build the archives:** `just dist` from a release tag, or `just dist v9.9.9` for a test build of the
  working tree; the result lands in `build/dist/<version>/`.
- **Preview:** `just site-container v9.9.9` serves the site on port 8080. To try an update, run a CLI with
  `WIEKKO_RELEASES_URL=http://localhost:8080/releases`.

### Deployment

The site is its own Coolify application tracking `stable`, with a volume at `/data`.
[site/DEPLOYMENT.md](site/DEPLOYMENT.md) describes the setup, publishing a release by hand, and moving to
another server.
