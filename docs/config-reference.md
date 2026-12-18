# Configuration reference

Everything a repository sets for arix: the inputs and outputs of `pipeline.yml`, and every key of
`arix.yaml`. `arix doctor` validates the file; an unknown key is an error.

- [Workflow inputs](#workflow-inputs) · [Workflow outputs](#workflow-outputs) · [Job environment](#job-environment)
- `arix.yaml`: [top level](#top-level) · [commits](#commits) · [units](#units) · [services](#services) ·
  [jobs](#jobs) · [security](#security) · [gate](#gate) · [publish](#publish) · [images](#images) ·
  [charts](#charts)

## Workflow inputs

`uses: CosminMilica/arix/.github/workflows/pipeline.yml@<sha>`, `with:`

| Input | Type | Default | Description |
|---|---|---|---|
| `runner` | string | `ubuntu-latest` | Runner of the plan and gate jobs; each job's own runner is set in `arix.yaml` |
| `version` | string | `""` | Version to release, `X.Y.Z`; empty takes it from the commits on the default branch |
| `release` | boolean | `true` | Release from the default branch when the commits call for it; `false` never releases |

Permissions the caller grants: `contents: write` to release, `packages: write`, `id-token: write` and
`attestations: write` for images and charts. Only the publish, images and release jobs get them.

## Workflow outputs

`needs.<job>.outputs.<name>` in the calling workflow.

| Output | Type | Description |
|---|---|---|
| `success` | `"true"` / `"false"` | Every planned job passed: the gate's result |
| `version` | string | The version this run releases, `X.Y.Z`; empty when it releases nothing |
| `released` | `"true"` / `"false"` | The release was published |
| `images` | JSON object | The images this run published: `{"<name>": "<repository>@<digest>"}`, `{}` for none |

```yaml
jobs:
  arix:
    uses: CosminMilica/arix/.github/workflows/pipeline.yml@<sha> # vX.Y.Z
  deploy:
    needs: arix
    if: needs.arix.outputs.released == 'true'
    steps:
      - run: ./deploy.sh "$API"
        env:
          API: ${{ fromJSON(needs.arix.outputs.images).api }}
```

## Job environment

What a job's commands see, in CI and in `arix ci`.

| Variable | Description |
|---|---|
| `ARIX_VERSION` | The version this run releases; empty when it releases nothing |
| `ARIX_ROOT` | The repository's root, absolute |
| `ARIX_JOB` | The job's id |
| `ARIX_PLAN` | The plan file, for arix commands inside the job |
| `ARIX_BASE`, `ARIX_HEAD`, `ARIX_PR_TITLE` | The commits job only: the pull request's base, last commit and title |
| `ARIX_CACHE` | Where pinned tools are kept; default `~/.cache/arix` (`~/Library/Caches/arix` on macOS) |

## Top level

| Key | Type | Default | Description |
|---|---|---|---|
| `version` | int | required | `1` |
| `ignore` | list of globs | `[]` | Paths left out of unit detection; `[".", "*"]` turns detection off |
| `global` | list of globs | `[]` | Files whose change runs every job, besides `arix.yaml` and `.github/` |

## commits

Conventional Commits: the PR title and every commit of a pull request, and the next version on the
default branch.

| Key | Type | Default | Description |
|---|---|---|---|
| `commits.types` | list | `build chore ci docs feat fix perf refactor revert style test` | Allowed types |
| `commits.scope` | regex | `[^)]+` | What goes inside the parentheses |
| `commits.max_header` | int | `100` | Longest header, in characters |
| `commits.check` | bool | `true` | The `commits` job of a pull request; `false` turns it off |

The `commits` job checks the title when the pipeline runs. A title edited later is checked again on the
next push; add `edited` to the caller's `pull_request` types to check it at once (that runs the whole
pipeline again).

## units

A unit is a directory with a `go.mod`, `Cargo.toml`, `pyproject.toml` or `package.json`; each gets a check
job of its language's steps ([defaults](../README.md#language-defaults)). Keys are a path or a glob; an exact path
overrides a glob.

| Key | Type | Default | Description |
|---|---|---|---|
| `units.<path>.lang` | `go` / `rust` / `python` / `node` | detected | Declares a unit, or sets its language |
| `units.<path>.install` · `lint` · `build` · `test` · `audit` | command or `false` | the language's | Replaces a default step, or turns it off |
| `units.<path>.env` | map | `{}` | Environment of every step |
| `units.<path>.services` | list | `[]` | [Services](#services) the job starts |
| `units.<path>.setup` | list | `[]` | More toolchains (`go`, `lang:dir`) and tools from `tools.lock` |
| `units.<path>.paths` | list of globs | `[]` | More paths that make the unit changed |
| `units.<path>.runner` | string | `ubuntu-latest` | Runner of the job |
| `units.<path>.timeout` | int | `15` | Minutes |

## services

Containers a job starts with docker, on `127.0.0.1`. `{name}` is the unit's name in a `for_each` job.

| Key | Type | Default | Description |
|---|---|---|---|
| `services.<name>.image` | string | required | Image |
| `services.<name>.env` | map | `{}` | Container environment |
| `services.<name>.ports` | list of ints | `[]` | Ports published on `127.0.0.1` |
| `services.<name>.health` | command | none | Run in the container until it succeeds, for up to 2 minutes, before the steps |

## jobs

Jobs of the repository's own. `{name}`, `{path}` (with `for_each`) and the matrix keys are replaced in
their strings; quote such a value inside a YAML flow list.

| Key | Type | Default | Description |
|---|---|---|---|
| `jobs.<id>.run` | script | required | Run with bash, `-eo pipefail` |
| `jobs.<id>.name` | string | the id | Name in the checks and the gate table |
| `jobs.<id>.stage` | `check` / `build` / `verify` / `publish` | `verify` | Stage; `publish` runs only outside pull requests |
| `jobs.<id>.needs` | list | `[]` | Jobs of an earlier stage it waits for and gets the artifacts of |
| `jobs.<id>.for_each` | glob | none | One job per matching unit |
| `jobs.<id>.matrix` | map of lists, or list of maps | none | One job per combination |
| `jobs.<id>.dir` | path | `.` | Working directory |
| `jobs.<id>.env` | map | `{}` | Environment |
| `jobs.<id>.services` | list | `[]` | [Services](#services) |
| `jobs.<id>.setup` | list | `[]` | Toolchains (`go`, `node`, `python`, `rust`, `lang:dir`) and tools from `tools.lock` |
| `jobs.<id>.runner` | string | `ubuntu-latest` | Runner |
| `jobs.<id>.timeout` | int | `15` | Minutes |
| `jobs.<id>.paths` | list of globs | none | Runs only when these change; without them it runs with its unit (`for_each`), with the jobs it needs, or always |
| `jobs.<id>.artifacts` | list | `[]` | Files handed to the jobs that need this one, paths kept |
| `jobs.<id>.summary` | path | none | Markdown the job adds to the run summary |
| `jobs.<id>.history` | bool | `false` | Check out the whole history |

`commits` and `security` are the ids of arix's own jobs.

## security

The `security` job ([how it works](../README.md#security)).

| Key | Type | Default | Description |
|---|---|---|---|
| `security` | `false` or map | on | `false` turns the job off |
| `security.severity` | `low` / `medium` / `high` / `critical` | `high` | The lowest severity that fails the job; image scans fail at it too |
| `security.ignore` | list of globs | `[]` | Paths whose findings are left out; a glob without `/` matches at any depth |
| `security.scanners.<scanner>` | `true` / `false` / map | `true` | `secrets`, `config`, `workflows`, `go`, `python` |
| `security.scanners.<scanner>.severity` | severity | `security.severity` | Its own threshold |
| `security.scanners.<scanner>.fail` | bool | `true` | `false` reports without failing |
| `security.scanners.<scanner>.args` | list | `[]` | More arguments for the tool; quote one with a comma |

## gate

| Key | Type | Default | Description |
|---|---|---|---|
| `gate.summary` | script | none | Its output is added to the gate table; its failure fails the gate |

## publish

Images are built outside pull requests; releases come from the default branch.

| Key | Type | Default | Description |
|---|---|---|---|
| `publish.registry` | string | `ghcr.io/<owner>` | Registry and namespace of the images and charts |
| `publish.platforms` | list | `linux/amd64, linux/arm64` | Each built on its own runner |
| `publish.tags` | list | `[]` | Tags on every run on the default branch, besides `sha-<short>` |
| `publish.release_tags` | list | `[]` | Tags on a release, besides `X.Y.Z` and `X.Y` |
| `publish.release_only` | bool | `false` | Build the images only when the run releases |
| `publish.environment` | string | none | GitHub environment a release waits in for approval |
| `publish.assets` | list of globs | `[]` | Files the release attaches, from the jobs' artifacts |

## images

| Key | Type | Default | Description |
|---|---|---|---|
| `images.<name>.for_each` | glob | none | One image per matching unit; `{name}` and `{path}` in its strings |
| `images.<name>.context` | path | `.` | Build context |
| `images.<name>.file` | path | `<context>/Dockerfile` | Dockerfile, from the repository root |
| `images.<name>.contexts` | map | `{}` | Extra build contexts |
| `images.<name>.args` | map | `{}` | Build arguments |
| `images.<name>.needs` | list | `[]` | Jobs whose artifacts are in the build context |
| `images.<name>.timeout` | int | `30` | Minutes, per platform |

## charts

| Key | Type | Default | Description |
|---|---|---|---|
| `charts.<name>.path` | path | required | The chart's directory; `<name>` is its name in `Chart.yaml`. Pushed to `<registry>/charts` on a release |
