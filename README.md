<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="logo.png">
    <img src="logo-light.png" alt="arix" width="440">
  </picture>
</p>

# arix

Clean, code-first CI/CD pipeline runner. The pipeline logic lives in a Go CLI with tests, not in workflow
YAML; the same commands run on a laptop and in GitHub Actions. Supports Go, Rust, Python and Node repositories.

## The pipeline

One workflow runs a repository's whole pipeline from its `arix.yaml`. Pin it by commit SHA; dependabot keeps
the pin current.

```yaml
name: CI
on:
  pull_request:
  push:
    branches: [main]
concurrency:
  group: ci-${{ github.event.pull_request.number || github.ref }}
  cancel-in-progress: ${{ github.event_name == 'pull_request' }}
jobs:
  arix:
    uses: CosminMilica/arix/.github/workflows/pipeline.yml@<sha> # vX.Y.Z
```

- **Plan**: arix lists the jobs once: a check job per unit and the jobs of `arix.yaml`. On a pull request
  only the jobs whose files changed run, with the jobs they need; a change to `arix.yaml` or `.github/` runs
  everything. Pull requests leave out the publish stage.
- **Stages**: `check → build → verify → publish`, each a matrix of its jobs. A stage starts when the one
  before it passed.
- **Gate**: the last job puts every job's result in one table and fails unless every planned job passed.
  Make `arix / Gate` the required check.

Each job runs `arix run <job>`, which works the same way on a laptop: `arix ci` runs the whole plan locally.

## arix.yaml

Optional; without it every unit gets its language's defaults.

```yaml
version: 1
commits:
  types: [build, chore, ci, docs, feat, fix, perf, refactor, revert, style, test]  # default
  scope: "[^)]+"            # what goes inside the parentheses; default
ignore: [examples]          # paths left out of unit detection
global: [go.work]           # files whose change runs every job, besides arix.yaml and .github/

units:                      # a path or a glob; an exact path overrides a glob
  services/*:
    test: go test -count=1 ./tests/unit/...   # replace a default step
    audit: false                              # or turn it off
    paths: [packages/shared]                  # more paths that make the unit changed
    env: { CGO_ENABLED: "0" }
  apps/frontend: { lang: node }               # declare a unit, or set its language

services:                   # containers a job starts with docker, on 127.0.0.1
  postgres:
    image: postgres:17
    env: { POSTGRES_PASSWORD: postgres, POSTGRES_DB: "{name}" }
    ports: [5432]
    health: pg_isready -U postgres

jobs:
  tenant-isolation:
    stage: verify           # check | build | verify (default) | publish
    for_each: services/*    # one job per matching unit: {name} and {path}
    dir: "{path}"
    services: [postgres]
    setup: [go]             # toolchains (go, node, python, rust) and tools from tools.lock
    run: go test -run '^TestRLS' ./tests/integration/...
  bpf:
    stage: build
    run: make ci-bpf
    artifacts: [bin/*.bpf.o]    # handed to the jobs that need this one, paths kept
    paths: [bpf]                # run only when these change (default: always)
  kernel:
    needs: [bpf]
    matrix: { kernel: ["6.1", "6.6"] }   # one job per value: {kernel}
    runner: ubuntu-latest
    timeout: 20
    run: make ci-kernel KERNEL={kernel}
    summary: "bin/verifier/{kernel}.md"  # markdown the job adds to the run summary

gate:
  summary: testdata/scripts/verifier-table.sh bin/verifier/*.json   # output added to the gate table
```

Quote a value with `{placeholder}` inside a YAML flow list: `artifacts: ["out/{arch}.txt"]`.

Units are found from `go.mod`, `Cargo.toml`, `pyproject.toml` and `package.json`; members of a Cargo, npm or
uv workspace belong to the workspace's unit. The default steps of a unit:

| | install | lint | build | test | audit |
|---|---|---|---|---|---|
| Go | | gofmt, `go mod verify`, vet, golangci-lint | `go build ./...` | `go test -race` | govulncheck |
| Node | `npm ci` / pnpm / yarn from the lockfile | `lint`, `typecheck` scripts | `build` script | `test` script | `npm audit --omit=dev` |
| Rust | | `cargo fmt --check`, clippy `-D warnings` | `cargo build --locked` | `cargo test --locked` | cargo-deny, with `deny.toml` |
| Python | `uv sync`, or a venv with the project | ruff check + format | | pytest | pip-audit |

## Commands

| Command | Does |
|---|---|
| `arix doctor` | validates `arix.yaml`, lists the units found |
| `arix plan [--base <sha>]` | the jobs of a run; with `--base`, only those whose files changed |
| `arix run <job>` | runs one job of the plan |
| `arix ci [--base <sha>] [--stage s]` | runs the whole plan here, stage by stage, and prints the gate table |
| `arix gate --plan f --results dir` | the gate table of a run's results |
| `arix commits check <range>` | every non-merge commit in range is a Conventional Commit |
| `arix commits title <title>` | a PR title is a Conventional Commit header |
| `arix commits next-version` | the next version from the commits since the last `vX.Y.Z` tag |
| `arix release version [--force X.Y.Z]` | the version to release, checked; sets the `version` and `sha` outputs |
| `arix release create --version X.Y.Z --target <sha> [files...]` | tags and publishes the GitHub release |
| `arix tools install <name>...` | installs tools pinned in `tools.lock`, checked against their sha256 |
| `arix tools pin <name>...` | records the sha256 of each platform's download in `tools.lock` |

`-C <dir>` runs any command in another directory.

## The action

For a single command in a workflow of your own:

```yaml
- uses: CosminMilica/arix@<sha> # vX.Y.Z
- run: arix commits check "$BASE..$HEAD"
```

The action builds arix from the pinned source with its own Go caches, so it does not change the job's Go
setup, and caches the binary per SHA. `arix tools install` there puts the tools on PATH from the next step;
inside `arix run` they are on PATH at once.

## Releases

Every feat, fix, perf, revert or breaking change merged to `main` releases arix: binaries for linux and darwin
(amd64, arm64), `checksums.txt` signed with cosign and a build provenance attestation.

```sh
gh attestation verify arix-linux-amd64 --repo CosminMilica/arix
```

See [docs/plan.md](docs/plan.md) for what comes next.

## License

[MIT](LICENSE)
