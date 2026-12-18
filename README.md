<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="logo.png">
    <img src="logo-light.png" alt="arix" width="480">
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
    permissions:
      contents: write       # write only to create releases
      packages: write       # the next three only for images and charts
      id-token: write
      attestations: write
```

A run goes through its stages in this order. A stage starts once the one before it passed or had no jobs;
the gate runs whatever happened.

```mermaid
flowchart TD
    trigger(["pull request · push to main · manual run"]) --> plan
    plan["<b>plan</b><br/>arix.yaml → the jobs of this run<br/>a pull request: only what its files touch"]
    plan --> check
    subgraph check ["check"]
        direction LR
        units["check, one per unit<br/>lint · build · test · audit"]
        commits["commits<br/>title + every commit"]
        security["security<br/>secrets · config · workflows · go · python"]
        own["your jobs<br/>stage: check"]
    end
    check --> build["<b>build</b><br/>your jobs, stage: build<br/>artifacts for the jobs that need them"]
    build --> verify["<b>verify</b><br/>your jobs, stage: verify (the default)<br/>one job per matrix entry"]
    verify --> approve{{"<b>approve</b><br/>waits in publish.environment"}}
    approve --> publish["<b>publish</b><br/>each image built per platform<br/>on its own runner, pushed by digest"]
    publish --> images["<b>images</b><br/>platforms merged · trivy · SBOM · cosign · provenance · tags<br/>charts on a release"]
    images --> release["<b>release</b><br/>checksums.txt signed · tag vX.Y.Z · GitHub release"]
    release --> gate[["<b>gate</b><br/>every job's result in one table<br/>the required check"]]

    classDef every fill:#e8f5e9,stroke:#2e7d32,color:#1b5e20
    classDef main fill:#e3f2fd,stroke:#1565c0,color:#0d47a1
    classDef rel fill:#fff3e0,stroke:#ef6c00,color:#e65100
    class plan,build,verify,gate,units,commits,security,own every
    class publish,images main
    class approve,release rel
```

| Stage | Runs on | ariguard's run, for example |
|---|---|---|
| plan | every run | 34 jobs on `main`; 23 on a pull request (commits added, publish and images left out) |
| check | every run (`commits` on pull requests) | G0 lint, G1 unit, G2 contracts, G6 audit, G7 console, G8 helm, G9 compiler, G11 lab, commits, security |
| build | every run | G3 build BPF: the BPF objects and the agent binaries |
| verify | every run | G4 kernel ×7 (5.15 … stable, host), G4 kernel arm64, G8 helm install ×2, G10 rule-gen, G5 e2e |
| approve | a release | waits for a reviewer in `release` |
| publish | the default branch | 4 images × 2 platforms |
| images | the default branch | 4 images: `sha-<short>` → trivy → signed → `edge` (and `X.Y.Z`, `X.Y` on a release); the chart on a release |
| release | a release | agent binaries, chart, SBOMs, signed `checksums.txt`, tag `vX.Y.Z` |
| gate | every run | the table; fails unless every planned job passed |

Green: every run. Blue: the default branch. Orange: a release only.

- **Plan**: arix lists the jobs once: a check job per unit and the jobs of `arix.yaml`. On a pull request
  only the jobs whose files changed run, with the jobs they need; a change to `arix.yaml` or `.github/` runs
  everything. Pull requests leave out the publish stage.
- **Stages**: `check → build → verify → publish → images → release`, each a matrix of its jobs. A stage
  starts when the one before it passed. Only the publish, images and release jobs get the write
  permissions; every other job reads only.
- **Release**: on the default branch, a feat, fix, perf, revert or breaking change since the last `vX.Y.Z`
  tag makes the run a release of the next version; the `version` input forces one, `release: false` turns
  releases off. With `publish.environment`, the release waits there once for approval before it
  publishes anything. Jobs see the version in `$ARIX_VERSION`, empty when the run releases nothing.
- **Commits**: on a pull request, the `commits` job checks its title and every commit against
  Conventional Commits and `commits` in `arix.yaml`.
- **Security**: a `security` job runs in every pipeline, one step per scanner, and fails on a finding at
  `security.severity` (default high) or worse. See [Security](#security).
- **Gate**: the last job puts every job's result in one table and fails unless every planned job passed.
  Make `arix / Gate` the required check.
- **Outputs**: `success`, `version`, `released` and `images` (`{"<name>": "<repository>@<digest>"}`) for the
  caller's later jobs, such as a deploy.
- **Caches**: Go, Node and Rust dependencies through their setup actions, the pinned tools per set of
  versions, and image layers in the image's repository under a `buildcache-<arch>` tag.

## Running it locally

Each job runs `arix run <job>`, which works the same way on a laptop. `arix ci` runs the jobs a pull request
from this checkout would run, one after another in stage order, and prints the gate table:

```sh
arix ci                 # jobs whose files changed since this branch left origin's default branch, uncommitted files included
arix ci --all           # every job
arix ci --base <sha>    # jobs whose files changed since <sha>
arix ci --stage check   # one stage
arix ci --publish       # the publish and images stages too: it pushes to publish.registry
```

- The steps, services, `env` and pinned tools are the ones CI runs. The tools are checked against their
  sha256 and kept in `~/.cache/arix` (`$ARIX_CACHE`).
- The toolchains are the machine's own: arix warns when its Go or Node is not the version CI sets up for a
  job, and points uv at the job's Python. Services need Docker.
- The jobs share the checkout, so artifacts need no packing.

## Moving a repository to arix

1. Write `arix.yaml`: `arix doctor` lists the units arix finds; add the services and a job for each gate the
   old workflows run. [docs/examples/ariguard.yaml](docs/examples/ariguard.yaml) covers a whole repository.
2. Check it here: `arix plan`, then `arix ci --all`.
3. Add the pipeline workflow next to the old ones, with `release: false` and without `publish`, so only the
   old workflows publish while both run.
4. Once it passes, make `arix / Gate` the required check, delete the old workflows and their composite
   actions, then add `publish` and drop `release: false`.

## arix.yaml

Optional; without it every unit gets its language's defaults. Every key, its type and default:
[docs/config-reference.md](docs/config-reference.md).

```yaml
version: 1
commits:
  types: [build, chore, ci, docs, feat, fix, perf, refactor, revert, style, test]  # default
  scope: "[^)]+"            # what goes inside the parentheses; default
ignore: [examples]          # paths left out of unit detection; [".", "*"] turns it off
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
    setup: [go, rust:bpf, helm]   # toolchains (go, node, python, rust; lang:dir finds the version from dir)
                                  # and tools from tools.lock
    run: go test -run '^TestRLS' ./tests/integration/...
  bpf:
    stage: build
    run: make ci-bpf
    artifacts: [bin/*.bpf.o]    # handed to the jobs that need this one, paths kept
    paths: [bpf]                # run only when these change (default: always)
  kernel:
    needs: [bpf]
    matrix: { kernel: ["6.1", "6.6"] }   # one job per combination: {kernel}
    runner: ubuntu-latest
    timeout: 20
    run: make ci-kernel KERNEL={kernel}
    summary: "bin/verifier/{kernel}.md"  # markdown the job adds to the run summary
  helm-install:
    matrix:                     # or the combinations themselves
      - { arch: amd64, runner: ubuntu-latest }
      - { arch: arm64, runner: ubuntu-24.04-arm }
    runner: "{runner}"
    history: true               # check out the whole history, not the last commit
    run: make ci-helm-install

security:                   # on by default; security: false turns the job off
  severity: high            # the lowest that fails: low | medium | high | critical; image scans too
  ignore: [testdata, "deploy/lab/**"]   # paths whose findings are left out
  scanners:                 # each one true (default), false, or its settings
    workflows: false
    config: { severity: critical }
    go: { fail: false, args: ["-exclude=G115"] }   # fail: false reports without failing

gate:
  summary: testdata/scripts/verifier-table.sh bin/verifier/*.json   # output added to the gate table

publish:
  registry: ghcr.io/cosminmilica        # default: ghcr.io/<owner>
  platforms: [linux/amd64, linux/arm64] # default
  tags: [edge]                          # on every run on the default branch
  release_tags: [latest]                # on a release, besides X.Y.Z and X.Y
  release_only: false                   # true: build the images only when the run releases
  environment: release                  # a release waits for approval in this environment
  assets: [dist/*]                      # files the release attaches, from the jobs' artifacts

images:
  shop-{name}:
    for_each: services/*
    context: "{path}"                   # default .
    file: "{path}/Dockerfile"           # default <context>/Dockerfile, from the repository root
    contexts: { packages: packages }    # extra build contexts
    args: { SERVICE: "{name}" }
  ariguard-agent:
    file: deploy/docker/Dockerfile
    needs: [bpf]                        # their artifacts are in the build context

charts:
  ariguard:                             # the chart's name in Chart.yaml
    path: deploy/helm/ariguard          # pushed to <registry>/charts on a release
```

Quote a value with `{placeholder}` inside a YAML flow list: `artifacts: ["out/{arch}.txt"]`.
[docs/examples/ariguard.yaml](docs/examples/ariguard.yaml) is a whole repository's CI as jobs.

Tools in `tools.lock`: bpf-linker, buf, cargo-deny, cosign, gitleaks, golangci-lint, gosec, helm, kind,
kubeconform, kubectl, ruff, shellcheck, syft, tofu, trivy, vimto (linux only), zizmor.

Images are published only from runs that are not pull requests:

1. **publish**: each platform is built on its own runner (`ubuntu-latest`, `ubuntu-24.04-arm`), without
   emulation, and pushed by digest, with no tag.
2. **images**: the platforms are merged into one image tagged `sha-<short>`. trivy fails it on a fixable
   vulnerability at `security.severity` or worse; syft writes an SBOM per platform; cosign signs it and
   attests each SBOM; GitHub attests its build provenance. Only then it gets its other tags, each checked to point at that digest.

```sh
cosign verify ghcr.io/cosminmilica/shop-api:1.4.2 \
  --certificate-identity-regexp 'https://github.com/CosminMilica/arix/' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
gh attestation verify oci://ghcr.io/cosminmilica/shop-api:1.4.2 --owner CosminMilica
```

A release then, in the images stage, packages each chart at the version, pushes it to
`oci://<registry>/charts`, signs it and attests its provenance. Last, the release job puts the assets, the
SBOMs and the charts in `checksums.txt`, signs it with cosign, attests it and tags `vX.Y.Z` with a GitHub
release of those files.

### Language defaults

Units are found from `go.mod`, `Cargo.toml`, `pyproject.toml` and `package.json`; members of a Cargo, npm or
uv workspace belong to the workspace's unit. The default steps of a unit:

| | install | lint | build | test | audit |
|---|---|---|---|---|---|
| Go | | gofmt, `go mod verify`, vet, golangci-lint | `go build ./...` | `go test -race` | govulncheck |
| Node | `npm ci` / pnpm / yarn from the lockfile | `lint`, `typecheck` scripts | `build` script | `test` script | `npm audit --omit=dev` |
| Rust | | `cargo fmt --check`, clippy `-D warnings` | `cargo build --locked` | `cargo test --locked` | cargo-deny, with `deny.toml` |
| Python | `uv sync`, or a venv with the project | ruff check + format | | pytest | pip-audit |

## Security

The `security` job runs every scanner that has something to scan, each at a pinned version, and turns
their SARIF into one table:

| Scanner | Tool | Scans | Its own ignore file |
|---|---|---|---|
| `secrets` | gitleaks | the pull request's commits; the whole history elsewhere | `.gitleaksignore`, `.gitleaks.toml` |
| `config` | trivy config | Dockerfiles, Kubernetes, Helm, Terraform/OpenTofu | `.trivyignore` |
| `workflows` | zizmor, offline | `.github/` workflows and actions | `# zizmor: ignore[rule]`, `zizmor.yml` |
| `go` | gosec | every Go unit | `#nosec G123` |
| `python` | bandit | every Python unit | `# nosec B123` |

- A finding at `security.severity` or worse fails its step; every scanner still runs. A secret is always
  critical.
- Turn a scanner off, give it its own severity, make it report only (`fail: false`) or pass it arguments
  (`args`) under `security.scanners`; `security.ignore` leaves paths out of every scanner.
- The findings are printed, those that fail are marked on the pull request's lines, and the SARIF files
  are the job's artifact.
- Dependency vulnerabilities are each unit's `audit` step: govulncheck, npm audit, pip-audit, cargo-deny.
- Adding a scanner is a row in [internal/security/scanners.go](internal/security/scanners.go), its name in
  `config.Scanners` and its tool in `tools.lock`.

## Commands

| Command | Does |
|---|---|
| `arix doctor` | validates `arix.yaml`, lists the units found |
| `arix plan [--base <sha>]` | the jobs of a run; with `--base`, only those whose files changed |
| `arix run <job>` | runs one job of the plan |
| `arix ci [--base <sha> \| --all] [--publish] [--stage s]` | runs the plan here, stage by stage, and prints the gate table |
| `arix image build <name> <platform>` | builds one platform of an image and pushes it by digest |
| `arix image publish <name>` | merges its platforms, trivy gate, SBOMs, cosign signature and SBOM attestations |
| `arix image tag <name>` | adds the image's other tags to the published digest |
| `arix security scan <scanner>` | runs one scanner of the security job and fails at `security.severity` |
| `arix security summary <scanner>...` | the table of the scanners' results |
| `arix chart publish <name>` | packages, pushes and signs a chart at the release version |
| `arix release assets` | the release's files, `checksums.txt` and its cosign signature |
| `arix release publish` | tags and publishes the plan's release with those files |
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
