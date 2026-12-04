---
name: update-aqua-deps
description: >
  Update the aqua-managed CLI tools in aqua.yaml (buf, GoReleaser), the aqua-registry
  ref, and the aqua version in scripts/setup-aqua.sh; refresh aqua-checksums.json;
  reformat and regenerate code when buf changes. Applies a 72-hour embargo and a
  security review of the upstream diffs. Pass tool names to update only those tools
  (e.g. `/update-aqua-deps buf`). Use this skill whenever the user asks to update,
  upgrade, or bump aqua, aqua-managed tools, buf, GoReleaser, or the aqua registry.
  Triggers on phrases like "update aqua", "bump buf", "update goreleaser",
  "refresh aqua checksums".
argument-hint: "[tool ...]"
---

# Update Aqua Dependencies

By default, update every package in `aqua.yaml`, the `aquaproj/aqua-registry` ref,
and `AQUA_VERSION` in `scripts/setup-aqua.sh`, then refresh `aqua-checksums.json`.
Each update goes through a 72-hour embargo and a supply-chain review.

## Scope

Arguments given: `$ARGUMENTS`. Empty means a full update.

- **Full update.** Every package, the registry ref, and `AQUA_VERSION`.
- **Scoped update.** The arguments are tool names as `aqua update` expects them
  (`buf`, `goreleaser`). Only those packages change: skip 3b, 4b and 4c, and leave
  the registry ref and `scripts/setup-aqua.sh` alone.

The names go into a shell command. Check that each matches
`^[A-Za-z0-9][A-Za-z0-9._-]*$` first; this also rejects flags such as `-i`. If one
does not, or `aqua update` says `command is not found`, stop and ask the user.

The embargo and the security review are the same in both modes. The embargo is hard:
never use a release published less than 72 hours ago, even if the user asks.

## Step 1: Branch setup

```bash
git fetch origin main
BRANCH="aqua-dep-update-$(date +%Y-%m-%d)"
branch_exists() {
  git rev-parse --verify "$1" >/dev/null 2>&1 || \
  git ls-remote --exit-code --heads origin "$1" >/dev/null 2>&1
}
if branch_exists "$BRANCH"; then
  N=2
  while branch_exists "${BRANCH}-${N}"; do N=$((N+1)); done
  BRANCH="${BRANCH}-${N}"
fi
git checkout -b "$BRANCH" origin/main
```

## Step 2: Inventory

Record the current version of each pin:

1. `aqua.yaml`: the `registries[].ref` of the standard registry, and each
   `packages[].name` (`owner/repo@version`).
2. `scripts/setup-aqua.sh`: the `AQUA_VERSION=vX.Y.Z` line.

## Step 3: Bump to the latest eligible versions

The **cutoff** is 72 hours before now, in UTC.

### 3a: aqua.yaml packages and registry

From the repository root, in one shell:

```bash
scripts/setup-aqua.sh                               # install the pinned aqua and tools
export PATH="$(scripts/setup-aqua.sh --path):$PATH" # put that aqua first on PATH
aqua update                 # full update
aqua update buf             # scoped update: only the named tools
```

The script installs aqua outside any directory on PATH, and the `export` does not
carry over to another shell. A full update bumps the registry ref and every package
to the latest; a scoped update bumps only the named packages. Neither downloads
binaries or refreshes checksums yet.

Diff `aqua.yaml` to see every version change, and look up each release time:

```bash
gh api "repos/OWNER/REPO/releases/tags/TAG" --jq '{published_at, draft, prerelease}'
```

If a new version was published after the cutoff, or is a draft or prerelease, find
the newest stable release on or before the cutoff:

```bash
gh api "repos/OWNER/REPO/releases?per_page=30" \
  --jq '.[] | select(.prerelease == false and .draft == false) | "\(.tag_name)\t\(.published_at)"'
```

Edit `aqua.yaml` to that version, or revert the line if none qualifies. Stay within
the current major version: a new major version (for example GoReleaser v3) needs a
person to read its migration notes, so report it and keep the current major. Use the
same check for `aquaproj/aqua-registry`.

**Finalize every version before touching the checksums** (Step 5).

### 3b: AQUA_VERSION in setup-aqua.sh

Skip in a scoped update.

```bash
gh api "repos/aquaproj/aqua/releases?per_page=20" \
  --jq '.[] | select(.prerelease == false and .draft == false) | "\(.tag_name)\t\(.published_at)"'
```

Pick the newest release on or before the cutoff, within aqua v2, and edit
`AQUA_VERSION=vX.Y.Z` in `scripts/setup-aqua.sh`. Update the version in the schema URL
on the `yaml-language-server` line of `aqua.yaml` to the same release
(`.../aquaproj/aqua/vX.Y.Z/json-schema/aqua-yaml.json`), so that editors validate
`aqua.yaml` against the aqua that runs it. The script installs aqua with
`go install` and `GOTOOLCHAIN=auto`, so a release that needs a newer Go than
`go.mod` still installs: the go command fetches that Go, verified by the checksum
database.

### 3c: Categorize

| Source | Item | Old | New | Released | Status |
|--------|------|-----|-----|----------|--------|
| aqua.yaml | aquaproj/aqua-registry | v4.596.0 | v4.600.0 | YYYY-MM-DD | Eligible |
| aqua.yaml | bufbuild/buf | v1.75.0 | v1.76.0 | YYYY-MM-DD | Eligible |
| setup-aqua.sh | aquaproj/aqua | v2.66.1 | v2.67.0 | YYYY-MM-DD | Eligible |
| ... | ... | ... | ... | ... | Skipped (too new) |

## Step 4: Security review of the diffs

The most important step. Read `references/security-review-guide.md` first.

### 4a: aqua.yaml packages

```
https://github.com/OWNER/REPO/compare/CURRENT_TAG...TARGET_TAG.diff
```

Use WebFetch, or `curl -sL` as a fallback. For a large diff, focus on build and
release scripts, new dependencies, unusual commit messages, and known CVEs or GHSAs.
Read the release notes of every release in between for changes that affect this
repository: for buf, `buf format`, `buf lint`, `buf generate` and the config files;
for GoReleaser, deprecations in `.goreleaser.yaml`.

### 4b: aquaproj/aqua-registry ref

Skip in a scoped update. Diff the definition of each package in `aqua.yaml` between
the two refs. Do not use the compare API for this: it lists at most 300 files, and a
month of registry releases changes far more.

```bash
dir=$(mktemp -d)
for pkg in bufbuild/buf goreleaser/goreleaser; do   # the packages in aqua.yaml
  for ref in CURRENT_REF TARGET_REF; do
    gh api -H "Accept: application/vnd.github.raw" \
      "repos/aquaproj/aqua-registry/contents/pkgs/$pkg/registry.yaml?ref=$ref" \
      > "$dir/${pkg//\//_}-$ref.yaml" || echo "FAILED: $pkg at $ref" >&2
  done
  echo "=== $pkg"
  diff "$dir/${pkg//\//_}-CURRENT_REF.yaml" "$dir/${pkg//\//_}-TARGET_REF.yaml"
done
```

A `FAILED` line (for example, a package moved to another path) is not "no change":
stop and find out why. Read every difference. Look for repository path changes, asset
URL or checksum changes, removed cosign, SLSA or attestation settings, and new package
types.

### 4c: aqua itself

Skip in a scoped update.

```
https://github.com/aquaproj/aqua/compare/CURRENT...TARGET.diff
```

aqua is the trust root of everything else. Review changes to checksum verification,
package install and extraction, new package types or asset URL patterns, and any
weaker cosign, SLSA or attestation verification.

### Verdicts

Classify each item as **Safe**, **Suspicious** or **Critical**:

- **Critical**: secret exfiltration, obfuscated code, removed verification. Do not use
  that version; revert the line.
- **Suspicious**: new network calls, new dependencies, unexpected file writes.
  Investigate; if not benign, revert.
- **Safe**: docs, tests, refactoring, ordinary version bumps.

**Suspicious versions must never be used, even if the user asks.** Report each review:

```
### OWNER/REPO: CURRENT -> TARGET
- Released: YYYY-MM-DD
- Diff: URL
- Verdict: Safe / Suspicious (details) / Critical (blocked)
- Summary: one line
```

## Step 5: Refresh the checksums

After every version edit, and only then:

```bash
scripts/setup-aqua.sh --update-checksum
```

It runs `aqua update-checksum -prune`: it downloads each package for every
`supported_envs` entry, records its SHA-256, and removes entries of versions no longer
pinned. Read `git diff aqua-checksums.json`: every added or removed entry must belong
to a changed package or the registry. CI fails when this file is out of date.

## Step 6: Reformat and regenerate when buf changes

A new buf can format `.proto` files differently or generate different code. If
`bufbuild/buf` changed:

```bash
make all              # buf format -w, then buf generate with the new buf
```

Reformatted `.proto` files and regenerated `*.pb.go` files are the expected output of
the bump, not a failure. Check that the `.proto` changes are formatting only: no
change of names, numbers, options or comment text. Commit them as a separate commit
(Step 9), so that the mechanical diff stays apart from the version bumps.

The release workflow reads the buf version from `aqua.yaml` for `buf-action`, so it
follows automatically.

## Step 7: Verify

```bash
scripts/setup-aqua.sh            # installs the new pins
git add -A                       # check-generate compares the tree with the index
make lint
make check-generate
make test
PATH="$(scripts/setup-aqua.sh --path):$PATH" goreleaser check   # if GoReleaser changed
```

If GoReleaser changed, also build a snapshot locally:
`PATH="$(scripts/setup-aqua.sh --path):$PATH" goreleaser release --snapshot --clean`,
then `rm -rf dist`.

`make check-generate` fails on any change that is not staged, so stage everything
first, and read `git status` afterwards: nothing unexpected may be staged.

If a tool's CLI changed (a renamed flag, a removed subcommand), either adapt the
`Makefile` or workflow, or revert that package and report it as skipped.

## Step 8: Review the changes

```bash
git status
git --no-pager diff origin/main
```

- `aqua.yaml`: version changes only, including the schema URL when aqua changed
- `aqua-checksums.json`: only entries of changed packages
- `scripts/setup-aqua.sh`: the `AQUA_VERSION` line only (scoped update: unchanged)
- `.proto` and `*.pb.go`: only if buf changed, exactly the output of `make all`
- any adaptation to a changed CLI

## Step 9: Commit

Match the style of `git log --oneline -5`. A scoped update uses the title
`Update <tool> to <version>`.

Commit the version bumps, plus any `Makefile` or workflow change from Step 7, but not
the files Step 6 regenerated:

```bash
git reset -q                         # unstage what Step 7 staged
git add aqua.yaml aqua-checksums.json scripts/setup-aqua.sh
git add Makefile .github/workflows   # only if Step 7 changed them
git status                           # the regenerated files must not be staged yet
git commit -m "$(cat <<'EOF'
Update aqua dependencies

Update N packages to the latest eligible versions (72-hour embargo, cutoff
YYYY-MM-DDTHH:MM:SSZ).

| Source | Item | Old | New | Verdict |
|--------|------|-----|-----|---------|
| aqua.yaml | bufbuild/buf | v1.75.0 | v1.76.0 | Safe |

Security review: <summary>

Skipped: <items with reasons, or "none">

Code changes: <adaptations to changed CLIs, or "none">

Co-Authored-By: Claude <noreply@anthropic.com>
EOF
)"
```

Use the `Co-Authored-By` trailer that `git log` uses.

If Step 6 changed files, commit them on top, for example
`Reformat and regenerate code with buf v1.76.0`.

## Step 10: Create the pull request

**Ask the user before pushing and creating the pull request.**

```bash
git push -u origin HEAD
gh pr create --base main --title "Update aqua dependencies (YYYY-MM-DD)" --body "$(cat <<'EOF'
## Summary
Update the aqua-managed tools, the registry and aqua to the latest eligible versions
(72-hour embargo).

## Updates
| Source | Item | Old | New | Verdict |
|--------|------|-----|-----|---------|

## Security review
<per-item reports from Step 4>

## Skipped
- <items not updated, with reasons>

## Verification
- [x] `scripts/setup-aqua.sh` installs every package
- [x] `make lint`, `make check-generate` and `make test` pass
- [x] `goreleaser check` and a snapshot build (if GoReleaser changed)

🤖 Generated with [Claude Code](https://claude.com/claude-code)
EOF
)"
```

## Edge cases

- **Checksum download fails in a scoped update**: the registry ref may not know the
  new version's assets. Do not edit the ref by hand; report it and run a full update.
- **Packages without GitHub releases**: do not update them. Tagger and commit dates
  are set by the author, and a new tag can point to an old commit, so a tag alone does
  not show when a version became public. Report the package as skipped (no verifiable
  publication time).
- **Renamed packages in the registry**: `aqua update` does not follow renames. Keep
  the old version and report it.
- **Cosign or attestation verification fails**: never bypass it. Investigate and
  report.
