# CI Integration

`wiekko utest` records automated test results in the product's active testing campaign (FR-24, FR-118). It reads a test report from stdin or from files, maps each test to an automatic test case by its **test identifier**, and uploads the run in one request.

```sh
go test -json ./... | wiekko utest --env linux-amd64
go test -v ./...    | wiekko utest --identifier-style name   # format auto-detected
wiekko utest --format junit reports/*.xml
```

## What happens to a run

| Situation | Effect |
|---|---|
| Test passes / is skipped | Its campaign result is set to `passed` / `skipped`; defects on the result are cleared |
| Test fails | Result set to `failed`. Open defects already on the result are reused and closed ones dropped; without an open one, a defect *Automated test failed: \<identifier\>* is created with the run metadata and the test's output (last 64 KiB), linked to the test case |
| Status unchanged since the last run | Nothing is written, so repeated CI runs do not flood the result history |
| Subtests (`TestX/case`) without their own test case | Rolled up into `TestX`: any failure fails it, the failing subtests' output goes into the defect |
| Test case runs per environment | Needs `--env NAME` matching a runtime environment of the product; other environments' results are untouched |
| No automatic test case has the identifier, or the test case is not in the campaign | Not recorded, no defect; failures are still listed in the build log |
| **No active campaign** | The upload is accepted, nothing is written (no results, events or defects), and the CLI prints `no active campaign — results not recorded` |

The FR-123 loop works with automation: closing the last open defect of a result moves it to re-test, and the next green run marks it passed. A later failure files a new defect, since the old one is closed.

Each status change is recorded in the result history with the token's user, the report format (`go-test`, `junit`), and the revision and branch.

## Setting up

1. **Create a token for CI** under *API Tokens* in the user menu (`/user/tokens`) with the *CI ingestion* preset (`tests:write` only), restricted to the product, and with a role cap of *tester*. The job then cannot touch anything but test results, even with a token from a product owner. A dedicated CI user with the *tester* role works as well.
2. **Register the tests** as automatic test cases with a test identifier. `wiekko test sync` creates the missing ones from a report (developer role):
   ```sh
   go test -json ./... | wiekko test sync --dry-run   # review first
   go test -json ./... | wiekko test sync
   ```
   `--component` or `--capability` files the new test cases in the product structure, `--pyramid-level unit`
   sets their level and `--req FR-12` links them to the requirement they verify; all options are checked
   before anything is created. Subtests (`TestX/case`) get no test case of their own when their parent is
   in the report, since results roll up into the parent. Use the same `--identifier-style` here as for
   `wiekko utest`. New test cases join campaigns created afterwards; an active campaign keeps the scope it
   was created with.
3. **Check the mapping** before wiring CI: `go test -json ./... | wiekko utest --dry-run` shows how each test maps to a test case and what would change.
4. **Install the CLI** in the job with the install script (see [Setup](setup.md#installing)), pinned to a version so a new release never changes a build unannounced: `curl -fsSL https://wiekko.net/install.sh | WIEKKO_VERSION=v1.0.0 sh`. As root (most CI containers) it installs into `/usr/local/bin`, otherwise into `~/.local/bin`, which may need adding to the job's `PATH`. The update notice stays off in CI.
5. **Configure the job** with `WIEKKO_SERVER`, `WIEKKO_PRODUCT` and the secret `WIEKKO_TOKEN`. The product may be an alias, or come from a committed `.wiekko.json` instead (see [Setup](setup.md#configuration)), but set the server in the job: the token goes to whatever server is configured, and a branch that changes the file must not be able to send it elsewhere. The CLI prints a warning when it sends `WIEKKO_TOKEN` to a server taken from `.wiekko.json`.

## Options

| Flag | Meaning |
|---|---|
| `--format auto\|go-json\|go-text\|junit` | Report format; `auto` sniffs the input (JSON events → `go-json`, XML → `junit`, else `go test -v` text) |
| `--identifier-style package\|name` | `package` (default): `pkg/path.TestName` for Go, `classname.name` for JUnit; `name`: the bare test name. Match whatever your test cases use |
| `--env NAME` | Runtime environment of this run (case-insensitive); unknown names are rejected |
| `--campaign NAME` | Record in this campaign instead of the active one (must be active) |
| `--revision`, `--branch` | Default from `GITHUB_SHA`/`GITHUB_REF_NAME`, `CI_COMMIT_SHA`/`CI_COMMIT_REF_NAME`, … or `git rev-parse` |
| `--dry-run` | Evaluate and print the mapping; write nothing |
| `--exit-code` | Exit 4 if any test (or a package build) failed |
| `--quiet` | Do not copy stdin to stdout |

When reading stdin, `utest` copies its input to stdout so the test log stays in the build output, then prints a summary. With `-o json` it prints only the JSON report.

**Exit status.** In `go test -json ./... | wiekko utest`, the shell reports the exit status of `wiekko`, not of `go test`. Either let `wiekko` fail the job with `--exit-code`, or use `set -o pipefail` (bash) so a failing `go test` still fails it. Without either, the job passes even when tests fail.

## GitHub Actions

```yaml
name: test
on: [push, pull_request]
jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          go-version: stable
      - name: Install wiekko
        run: |
          curl -fsSL https://wiekko.net/install.sh | WIEKKO_VERSION=v1.0.0 sh
          echo "$HOME/.local/bin" >> "$GITHUB_PATH"
      - name: Test
        env:
          WIEKKO_SERVER: https://wiekko.example.com
          WIEKKO_PRODUCT: ${{ vars.WIEKKO_PRODUCT }}
          WIEKKO_TOKEN: ${{ secrets.WIEKKO_TOKEN }}
        run: go test -json ./... | wiekko utest --env linux-amd64 --exit-code
```

For a build matrix, pass the matrix value: `--env ${{ matrix.os }}`, with one runtime environment per OS in the product.

## GitLab CI

```yaml
test:
  image: golang:1.26
  variables:
    WIEKKO_SERVER: https://wiekko.example.com
    WIEKKO_PRODUCT: "<product id>"
    # WIEKKO_TOKEN: set as a masked CI/CD variable
  script:
    - curl -fsSL https://wiekko.net/install.sh | WIEKKO_VERSION=v1.0.0 sh
    - go test -json ./... | wiekko utest --env linux-amd64 --exit-code
```

## Forgejo / Gitea Actions

Forgejo Actions sets the same `GITHUB_*` variables, so revision and branch are picked up automatically.

```yaml
on: [push]
jobs:
  test:
    runs-on: docker
    container:
      image: golang:1.26
    steps:
      - uses: https://code.forgejo.org/actions/checkout@v4
      - run: curl -fsSL https://wiekko.net/install.sh | WIEKKO_VERSION=v1.0.0 sh
      - env:
          WIEKKO_SERVER: https://wiekko.example.com
          WIEKKO_PRODUCT: ${{ vars.WIEKKO_PRODUCT }}
          WIEKKO_TOKEN: ${{ secrets.WIEKKO_TOKEN }}
        run: go test -json ./... | wiekko utest --env linux-amd64 --exit-code
```

## Other ecosystems

Anything that writes JUnit XML works: pytest (`--junitxml=report.xml`), jest (`jest-junit`), Maven Surefire (`target/surefire-reports/*.xml`), gotestsum (`--junitfile`).

```sh
pytest --junitxml=report.xml; status=$?
wiekko utest --format junit report.xml
exit $status
```

With the default `package` style, pytest identifiers look like `tests.test_calc.test_add` and Surefire ones like `com.example.CalcTest.testAdd`; jest-junit's default (classname equal to name) yields the test title.

The upload endpoint behind `wiekko utest` is described in the [REST API reference](../api/rest.md#test-runs).
