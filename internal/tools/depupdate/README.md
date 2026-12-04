# Monthly dependency updates

`.github/workflows/update-dependencies.yml` runs at 12:17 JST (03:17 UTC) on the
first day of each month, or manually with `workflow_dispatch`. It runs this
command, `depupdate`, with the built-in `GITHUB_TOKEN`: no GitHub App, PAT,
repository secret, Dependabot or Renovate. It opens a draft pull request, which
people review and merge like any other.

## What it updates

| Dependency | Pinned in | Publication time from |
|---|---|---|
| Go `go` line and `toolchain` | `go.mod` | the [Go release history](https://go.dev/doc/devel/release) |
| Direct Go modules | `go.mod`, `go.sum` | GitHub release, git tag or commit, Go proxy |
| aqua | `AQUA_VERSION` in `scripts/setup-aqua.sh` | GitHub release |
| aqua standard registry and packages (buf, GoReleaser) | `aqua.yaml`, `aqua-checksums.json` | GitHub release |
| protoc-gen-go and generated code | follows `google.golang.org/protobuf`; `*.pb.go` | — |

GitHub Actions are updated manually; see [below](#github-actions).

## Policy

- **72-hour embargo.** A version is used only when it was published at least 72
  hours ago. Drafts, prereleases, versions without a publication time, and
  times in the future are never used. The Go release history gives dates only;
  a release counts from the end of its day.
- **Go version.** Let 1.N be the latest Go minor release. The `go` line is
  at least `go 1.(N-1).0`: the minimum Go version for users of this module.
  When the policy raises the minor release, it writes the `.0` form, as
  `go mod tidy` does when a dependency requires `1.(N-1).0`. Within the minor
  release, the go line changes only when the go command raises it for a
  dependency, and only to a Go release outside the embargo. The `toolchain`
  line is the latest patch release of that minor release, used by CI and
  releases through `setup-go`. Neither is ever lowered or removed, and the
  toolchain is never below the go line. The go command removes the toolchain
  line when a dependency raises the go line to the same release; that is
  allowed, because the go line then selects the same Go.
- **Go modules.** Only direct requirements are upgraded, one by one, with
  `go get module@version` and `go mod tidy`; never `go get -u`. They stay
  within their major version, and `+incompatible` versions count as a different
  major version; new major versions are held for a person. An update is held
  back, and `go.mod` and `go.sum` are restored, when:
  - it needs a Go version above the go line's minor release,
  - it brings a new version of any module, direct or indirect, that is under
    embargo, is a prerelease, or has no publication time, or
  - `go get` or `go mod tidy` fails.
- **Module publication times.** A GitHub release of the exact tag wins, with its
  draft and prerelease flags. Without one, the tagger date of an annotated tag,
  or the committer date of the commit of a lightweight tag. Modules without a
  known GitHub repository use the Go proxy's time. Without a GitHub release, a
  version with a prerelease suffix (`v1.2.3-rc.1`) is a prerelease. A
  pseudo-version (`v0.0.0-20260101000000-abcdef123456`) names a commit, not a
  prerelease, and is dated by the Go proxy's time, which is the commit time.
  **Accepted risk:** git dates can be backdated, and a new tag can point to an
  old commit. The pull request lists every version dated this way.
- **aqua.** aqua, its registry and its packages stay within their major
  version; new major versions are held for a person. New entries of
  `aqua-checksums.json` must match the SHA-256 digests GitHub publishes for the
  release assets (or of the downloaded assets), and the registry file.
- **Checksums.** No existing checksum in `go.sum` or `aqua-checksums.json` may
  change. The go command also checks the Go checksum database.
- **Scope.** The patch can only modify these files: `go.mod` (the go and
  toolchain lines and requirement versions), `go.sum`, `aqua.yaml` (versions),
  `aqua-checksums.json`, `AQUA_VERSION` in `scripts/setup-aqua.sh`, generated
  `*.pb.go` files, and `.proto` files that a new buf formats differently.
  Anything else fails the run, for example a new file that a new plugin
  generates.
- **Formatting.** A `.proto` file may change only in whitespace and in where its
  comments are placed and indented: `verify` splits both versions into tokens and
  requires the same tokens, with the same text in every comment. So the schema
  and its documentation stay the same. The pull request lists these files.

## How the workflow runs

The `prepare` job has read-only permissions. It skips the run while a
`deps/monthly-*` pull request is open. It builds `depupdate` from `main` before
changing anything, then:

1. `stage` selects the versions and writes them to `go.mod`, `aqua.yaml` and
   `scripts/setup-aqua.sh`, without running package managers.
2. `setup-go` activates the staged toolchain.
3. `finish` updates the Go modules one by one, refreshes the aqua checksums,
   runs `make all` to format the protos with `buf format` and regenerate code,
   and runs `go mod tidy`.
4. `verify` checks the scope, the publication times and the checksums.
5. `make lint`, `make check-generate` and `make test` run on the candidate, and
   regenerating the aqua checksums must change nothing.
6. `verify` runs again, and the patch is uploaded as an artifact. The run
   summary has the report, including held updates.

Failures stop the run for a person to investigate; do not weaken the checks to
make a run pass.

The `publish` job has `contents`, `pull-requests` and `actions` write
permissions. It checks out the exact base commit, builds `depupdate` from it,
and only then downloads the artifact. `publish` checks again for an open update
pull request, applies the patch, runs `verify` again, pushes a new
`deps/monthly-<run>-<attempt>` branch, and opens a draft pull request whose
description `report` generates from the actual changes. It never force-pushes,
approves or merges. Pull requests and pushes made with `GITHUB_TOKEN` start no
workflow, so it dispatches `ci.yaml` on the branch. If that fails after the pull
request is created, run CI on the branch manually.

### Enabling the workflow

**Settings → Actions → General → Workflow permissions → Allow GitHub Actions to
create and approve pull requests** must be on. GitHub has no create-only
setting; the workflow never approves. Then run the workflow manually on `main`
and check its draft pull request and CI.

## Running it locally

From the repository root, with `GH_TOKEN` set to avoid GitHub API rate limits:

```sh
go build -o bin/depupdate ./internal/tools/depupdate
export GH_TOKEN=$(gh auth token)
base=$(git rev-parse HEAD)
bin/depupdate plan       # print the selection; writes .depupdate/plan.json
bin/depupdate stage
# Use the staged toolchain, as setup-go does in CI.
export GOTOOLCHAIN=$(sed -n 's/^toolchain //p' go.mod)
bin/depupdate finish
bin/depupdate verify "$base"
bin/depupdate report "$base"
```

`.depupdate/` is ignored by git. `check` and `publish` are for GitHub Actions.

## GitHub Actions

Workflow files can only be pushed with the `workflows` permission, which
`GITHUB_TOKEN` cannot have. So Actions are updated from an interactive Claude Code
session with the [`update-github-actions`](../../../.claude/skills/update-github-actions/SKILL.md)
skill, which uses:

```sh
bin/depupdate actions plan                                  # .depupdate/actions/plan.md
bin/depupdate actions apply actions/checkout actions/setup-go
```

`actions plan` requires every remote action to be pinned to a commit SHA with
its version in a comment, checks that the tag still points at that SHA, and
selects the highest stable release outside the embargo, across major versions.
`actions apply` rewrites only the pins of the named actions, after checking that
the workflow files, the releases and the tags did not change since the plan.
