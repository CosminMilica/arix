<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="logo.png">
    <img src="logo-light.png" alt="arix" width="440">
  </picture>
</p>

# arix

Clean, code-first CI/CD pipeline runner. The pipeline logic lives in a Go CLI with tests, not in workflow
YAML; the same commands run on a laptop and in GitHub Actions. Supports Go, Rust, Python and Node repositories.

## Use it in a workflow

Pin the action by commit SHA; dependabot keeps the pin current.

```yaml
- uses: actions/checkout@<sha> # v7
  with:
    fetch-depth: 0
- uses: CosminMilica/arix@<sha> # vX.Y.Z
- env:
    TITLE: ${{ github.event.pull_request.title }}
    BASE: ${{ github.event.pull_request.base.sha }}
    HEAD: ${{ github.event.pull_request.head.sha }}
  run: |
    arix commits title "$TITLE"
    arix commits check "$BASE..$HEAD"
```

The action builds arix from the pinned source with its own Go caches, so it does not change the job's Go
setup, and caches the binary per SHA.

## Commands

| Command | Does |
|---|---|
| `arix doctor` | validates `arix.yaml`, lists the units found |
| `arix commits check <range>` | every non-merge commit in range is a Conventional Commit |
| `arix commits title <title>` | a PR title is a Conventional Commit header |
| `arix commits next-version` | the next version from the commits since the last `vX.Y.Z` tag |
| `arix release version [--force X.Y.Z]` | the version to release, checked; sets the `version` and `sha` outputs |
| `arix release create --version X.Y.Z --target <sha> [files...]` | tags and publishes the GitHub release |
| `arix tools install <name>...` | installs tools pinned in `tools.lock`, checked against their sha256 |
| `arix tools pin <name>...` | records the sha256 of each platform's download in `tools.lock` |

`-C <dir>` runs any command in another directory. In GitHub Actions, `arix tools install` puts the tools on
PATH from the next step, so run them in a step of their own.

## arix.yaml

Optional; without it the defaults apply.

```yaml
version: 1
commits:
  types: [build, chore, ci, docs, feat, fix, perf, refactor, revert, style, test]  # default
  scope: "[^)]+"          # regex for what goes inside the parentheses; default
  max_header: 100         # default
ignore: [examples, deploy/lab/*]   # paths left out of unit detection
units:
  scripts: { lang: python }        # declare or override a unit's language
```

Units are found from `go.mod`, `Cargo.toml`, `pyproject.toml` and `package.json`; members of a Cargo, npm or uv
workspace belong to the workspace's unit.

## Releases

Every feat, fix, perf, revert or breaking change merged to `main` releases arix: binaries for linux and darwin
(amd64, arm64), `checksums.txt` signed with cosign and a build provenance attestation.

```sh
gh attestation verify arix-linux-amd64 --repo CosminMilica/arix
```

See [docs/plan.md](docs/plan.md) for what comes next.
