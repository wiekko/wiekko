#!/usr/bin/env just --justfile

set dotenv-load

TAILWIND := if os_family() == "windows" { "tailwindcss.exe" } else { "tailwindcss" }

# The templ generator must match the templ runtime library pinned in go.mod;
# generated code from a different version does not compile against it.
TEMPL_VERSION := `go list -m -f '{{.Version}}' github.com/a-h/templ`
TEMPL := "go run github.com/a-h/templ/cmd/templ@" + TEMPL_VERSION

# Container engine for the container-* recipes: podman if installed, else
# docker. Override with CONTAINER_ENGINE.
CONTAINER := env("CONTAINER_ENGINE", `command -v podman >/dev/null 2>&1 && echo podman || echo docker`)

DIST := "web/dist"
STATIC := "web/static"

default:
    @just --list

all: clean generate copy-assets css build

build: generate css
    go vet ./...
    go build ./cmd/wiekkod
    go build ./cmd/wiekko

clean:
    go clean
    rm -f wiekko wiekko.exe wiekkod wiekkod.exe
    /usr/bin/find . -name '*_templ.go' -delete
    rm -rf {{ DIST }}

css: copy-assets
    {{ TAILWIND }} -i {{ STATIC }}/css/input.css -o {{ DIST }}/css/styles.css --minify

copy-assets:
    @mkdir -p {{ DIST }}/css {{ DIST }}/fonts {{ DIST }}/js {{ DIST }}/img
    cp {{ STATIC }}/fonts/* {{ DIST }}/fonts/
    cp {{ STATIC }}/js/* {{ DIST }}/js/
    cp {{ STATIC }}/img/* {{ DIST }}/img/

# Watches templates and CSS while the server runs; the watchers stop with the
# server, also when it fails to start (DF-10). templ is installed into
# build/tools first so that the watcher is the process the trap stops: killing
# `go run` would leave the templ it started running.
dev:
    GOBIN="$PWD/build/tools" go install github.com/a-h/templ/cmd/templ@{{ TEMPL_VERSION }}
    build/tools/templ generate --watch & templ=$!; \
        {{ TAILWIND }} -i {{ STATIC }}/css/input.css -o {{ DIST }}/css/styles.css --watch & tailwind=$!; \
        trap 'kill $templ $tailwind 2>/dev/null' EXIT; trap 'exit 130' INT TERM; \
        go run ./cmd/wiekkod

generate:
    {{ TEMPL }} generate

test:
    go test -v ./...

# PostgreSQL image for test-pg; override with WIEKKO_TEST_POSTGRES_IMAGE.
PG_IMAGE := env("WIEKKO_TEST_POSTGRES_IMAGE", "docker.io/library/postgres:18")

# Run the tests with the PostgreSQL runs included, on a throwaway server in a
# container (scripts/test-pg.sh). Extra arguments go to `go test` (default ./...).
[positional-arguments]
test-pg *args:
    ENGINE={{ CONTAINER }} PG_IMAGE={{ PG_IMAGE }} sh scripts/test-pg.sh "$@"

# From main or a release/* branch: checks and tests, commits VERSION as the
# release and tags it, then commits "<version>+dev" for the work after it.
# Pass `push` as second argument to also push both commits and the tag.
# See scripts/release.sh and CONTRIBUTING.md, "Releasing".
# Release a version, e.g. `just release v0.9.1` or `just release v0.9.1 push`
[positional-arguments]
release version push="":
    sh scripts/release.sh "$@"

# Build release binaries in a container with the pinned Go toolchain, templ and
# Tailwind; nothing but a container engine is needed on the host. Binaries land
# in build/<os>-<arch>/.
# (The binaries are copied out of a stopped container rather than with
# `build --output`, which podman's remote client on Windows and macOS lacks.)
container-build os="linux" arch="amd64":
    {{ CONTAINER }} build -f Dockerfile --target export -t wiekko-build:{{ os }}-{{ arch }} \
        --build-arg GOOS={{ os }} --build-arg GOARCH={{ arch }} .
    mkdir -p build/{{ os }}-{{ arch }}
    id=`{{ CONTAINER }} create wiekko-build:{{ os }}-{{ arch }} /none` && \
        {{ CONTAINER }} cp "$id:/out/." build/{{ os }}-{{ arch }}/; rc=$?; \
        {{ CONTAINER }} rm "$id" >/dev/null; exit $rc

# Build the CLI release archives for every platform into build/dist/<version>/,
# as the download site does (site/Dockerfile). Without a version, the tree
# must be a release (a tagged commit); `just dist v9.9.9` makes a test build.
dist version="":
    {{ CONTAINER }} build -f site/Dockerfile --target export -t wiekko-dist \
        --build-arg VERSION={{ version }} .
    mkdir -p build/dist
    id=`{{ CONTAINER }} create wiekko-dist /none` && \
        {{ CONTAINER }} cp "$id:/dist/." build/dist/; rc=$?; \
        {{ CONTAINER }} rm "$id" >/dev/null; exit $rc

# Stop it with Ctrl+C. Releases live in the container only, unless you mount a
# volume at /data. As with dist, a +dev tree needs a test version.
# The imprint details come from SITE_LEGAL_NAME, SITE_LEGAL_STREET,
# SITE_LEGAL_CITY, SITE_LEGAL_EMAIL and SITE_LEGAL_PHONE in the environment;
# the build fails without them (site/legal.sh).
# Build the download site image and serve it on http://localhost:8080
site-container version="":
    {{ CONTAINER }} build -f site/Dockerfile -t wiekko-site --build-arg VERSION={{ version }} \
        --build-arg SITE_LEGAL_NAME --build-arg SITE_LEGAL_STREET --build-arg SITE_LEGAL_CITY \
        --build-arg SITE_LEGAL_EMAIL --build-arg SITE_LEGAL_PHONE .
    {{ CONTAINER }} run --rm -p 8080:8080 wiekko-site

# Needs mdbook on the PATH. Shows the working tree only, without other versions.
# Serve the documentation with live reload on http://localhost:3000
docs:
    mdbook serve docs-site

# Needs git and mdbook on the PATH; the result equals the docs container's.
# Build the documentation site with all versions into build/docs-site
docs-build:
    sh docs-site/build.sh

# Stop it with Ctrl+C.
# Build the documentation site image and serve it on http://localhost:8080
docs-container:
    {{ CONTAINER }} build -f docs-site/Dockerfile -t wiekko-docs .
    {{ CONTAINER }} run --rm -p 8080:8080 wiekko-docs
