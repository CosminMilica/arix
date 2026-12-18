# arix plan

One CI/CD framework for ariguard and crashr.xyz, for Go, Rust, Python and Node.

## Decisions

- arix is a Go CLI; repos declare units in `arix.yaml`; repo-specific gates stay in their Makefiles and arix runs them.
- GitHub Actions only executes: one reusable workflow with fixed stages `check → build → verify → publish → gate`, each a dynamic matrix from `arix plan`.
- Services (Postgres) are started by arix with docker, not `services:`, so they work the same locally.
- Tools pinned in `tools.lock` (version + sha256 per platform); actions pinned by SHA.
- Consumers pin arix by **commit SHA**; dependabot bumps it.
- On PRs only changed units run; on `main` everything runs. One version per repo from Conventional Commits.
- crashr.xyz: forge owns `quality.yml` and it stays outside arix. The arix workflow keeps the file name `ci.yml`, which forge only writes when absent.

## Phases

| Phase | Builds | Migrates |
|---|---|---|
| P0 | CLI, `arix.yaml`, unit detection, `tools.lock`, `action.yml`, signed self-release | — |
| P1 | commits check, PR title, next version, GitHub release | both repos: `commits.sh`, `commits.yml`, `pr-title.yml`, version + release steps |
| P2 | Go + Node, Postgres via docker, changed units, `pipeline.yml` stages, gate table | crashr.xyz `ci.yml` |
| P3 | images: buildx multi-arch, trivy, syft, cosign, attest, tag by digest | crashr.xyz `release.yml`; ariguard images |
| P4 | Rust + Python, custom jobs (needs, matrix, artifacts, summary) | ariguard `ci.yml` |
| P5 | Helm chart, release assets, approval environment | ariguard `release.yml`, `.github/actions/setup` |
| P6 | `arix ci` locally = CI, caches, docs | — |

Each migration runs the arix workflow next to the old one as a non-required check until about 5 green runs
agree, then the required check moves to arix and the old workflows are deleted in the same PR.

## Status

- P0, P1: done.
- P2: done. `pipeline.yml` checks out arix at `job.workflow_sha` (the reusable workflow's own commit) and builds
  it with the action. Rust and Python defaults and custom jobs (needs, matrix, artifacts, summary) from P4 are
  in as well.
- P3: done. Images build per platform on native runners, are pushed by digest, then merged, gated by
  trivy, given SBOMs, signed and attested before their tags. The plan job computes the release version.
- P4: done. Matrices as lists of combinations, `history`, `lang:dir` toolchains, `.tar.zst` tools and the
  tools ariguard's gates use; [examples/ariguard.yaml](examples/ariguard.yaml) plans all 21 of its jobs.
- P5: done. Charts are pushed, signed and attested; the release job checksums, signs and attests its
  assets before it tags; a release waits once in `publish.environment`. The ariguard example covers its
  release.yml.
- P6: done. `arix ci` plans against the merge base with the default branch plus uncommitted files, warns
  when the local Go or Node differs from CI and gives uv the job's Python; CI caches the pinned tools per
  set of versions and image layers in the registry. The README covers running locally and moving a
  repository to arix.
- Security: a `security` job on every pipeline (gitleaks, trivy config, zizmor, gosec, bandit) fails at
  `security.severity`, high by default, as do the image scans.
- Like shipyard: a `commits` job on pull requests, workflow outputs (`success`, `version`, `released`,
  `images`) and [config-reference.md](config-reference.md), one table per section.
- Limits: at most 256 jobs per stage matrix; four fixed stages, enough for ariguard's graph.
