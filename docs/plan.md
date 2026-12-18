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

## Open for P2

- A reusable workflow cannot reliably read its own SHA: no documented context gives it, and the OIDC claim
  `job_workflow_sha` needs `id-token: write`. P1 uses the composite action instead; `pipeline.yml` needs a
  test run of `job.workflow_sha` or the OIDC route before it is built.
- At most 256 jobs per matrix and a fixed number of stages; ariguard's graph fits in four.
