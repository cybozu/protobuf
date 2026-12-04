---
name: update-go
description: >
  Update the `go` and `toolchain` lines of go.mod under this repository's Go
  version rule: the go line follows the minor release before the latest Go, and
  the toolchain is the latest patch release of that minor release, with a 72-hour
  embargo. Use this skill whenever the user asks to update Go, the Go version,
  the Go toolchain, or the go line. Triggers on phrases like "update Go",
  "bump the Go toolchain", "new Go release", "update the go directive".
---

# Update the Go version

`go.mod` has two Go versions:

- The **`go` line** is the minimum Go version for users of this module.
- The **`toolchain` line** is the Go release that CI and releases use:
  `actions/setup-go` reads it through `go-version-file: go.mod`.

No other file names a Go version. Never write one in a workflow.

## The rule

Let 1.N be the latest Go minor release, counting only releases published at least
72 hours ago.

- The go line is at least `go 1.(N-1).0`. When it is below that, raise it to exactly
  `1.(N-1).0`, in the `.0` form that `go mod tidy` writes. Otherwise leave it alone:
  within its minor release it changes only when a dependency requires it
  (see `update-go-deps`).
- The toolchain is the latest patch release of the go line's minor release that was
  published at least 72 hours ago.
- Neither line is ever lowered.

For example, when the latest releases are Go 1.27.4 and 1.26.11, the go line is
`go 1.26.0` and the toolchain is `toolchain go1.26.11`.

The embargo is hard: never use a release inside it, even if the user asks.

## Step 1: Branch setup

```bash
git fetch origin main
BRANCH="go-update-$(date +%Y-%m-%d)"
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

## Step 2: Find the releases and their dates

List the stable Go releases:

```bash
curl -fsS 'https://go.dev/dl/?mode=json&include=all' \
  | jq -r '.[] | select(.stable) | .version' | head -40
```

The release dates are on the [release history](https://go.dev/doc/devel/release).
It gives a date without a time, such as `go1.26.11 (released 2026-11-10)`, so a
release counts from the end of that day in UTC: it becomes eligible 72 hours after
`YYYY-MM-DDT23:59:59Z`.

```bash
# The page breaks lines inside an entry, so join them before matching.
curl -fsS https://go.dev/doc/devel/release | tr -s ' \t\n' ' ' \
  | grep -oE 'go1\.[0-9]+(\.[0-9]+)? \(released [0-9]{4}-[0-9]{2}-[0-9]{2}\)' \
  | sort -uV | tail -40
```

A release missing from the history has no date yet: it is not eligible.

Record the current lines:

```bash
grep -E '^(go|toolchain) ' go.mod
```

## Step 3: Apply the rule

Work out the target go line and toolchain with the rule above, and tell the user:

| Line | Current | Target | Released |
|------|---------|--------|----------|
| go | 1.26.0 | 1.26.0 | (unchanged) |
| toolchain | go1.26.10 | go1.26.11 | 2026-11-10 |

If neither line changes, tell the user and stop: no empty pull request.

If a newer release exists but is inside the embargo, say when the embargo ends.

## Step 4: Review the release notes and verify the release

Do this before Step 5, which downloads and runs the target toolchain.

- **Toolchain:** read the release history entries for every patch release between the
  current and the target toolchain. Note the security fixes; they are the main reason
  for the update.
- **Integrity:** check that the target release's archive matches the SHA-256 that
  go.dev publishes. The Go source itself is not reviewed: a release has too many
  changes, and the Go project's release process is trusted instead.
  ```bash
  v=go1.26.11   # the target toolchain
  line=$(curl -fsS 'https://go.dev/dl/?mode=json&include=all' \
    | jq -r --arg v "$v" --arg os "$(go env GOHOSTOS)" --arg arch "$(go env GOHOSTARCH)" \
      '.[] | select(.version == $v) | .files[] | select(.os == $os and .arch == $arch and .kind == "archive") | "\(.sha256) \(.filename)"')
  want=${line%% *}; file=${line#* }
  dir=$(mktemp -d)
  curl -fsSL "https://go.dev/dl/$file" -o "$dir/$file"
  got=$(python3 -c 'import hashlib, sys; print(hashlib.sha256(open(sys.argv[1], "rb").read()).hexdigest())' "$dir/$file")
  [ -n "$want" ] && [ "$got" = "$want" ] && echo "OK: $file" || echo "MISMATCH: $file" >&2
  rm -rf "$dir"
  ```
  An empty `$line` (the release or the platform is missing) or a mismatch is
  Critical: stop and report it to the user. The go command's own toolchain download
  (`GOTOOLCHAIN=go1.26.11`) is also verified by the Go checksum database.
- **Go line:** when the go line moves to a new minor release, read the release notes
  of that minor release (`https://go.dev/doc/go1.N`). Raising the go line drops
  support for older Go versions for every user of this module, so the pull request
  must say so. Check the language and library changes that the go line enables, such
  as changes to loop variables or to `go vet`, against this repository.

## Step 5: Edit go.mod

```bash
go mod edit -go=1.26.0 -toolchain=go1.26.11   # the targets from Step 3
GOTOOLCHAIN=go1.26.11 go mod tidy             # the target toolchain
grep -E '^(go|toolchain) ' go.mod
```

The go command removes the toolchain line when it equals the go line; that is
correct, because the go line then selects the same Go. `go mod tidy` must not change
any requirement. If it does, stop and report it to the user.

## Step 6: Verify

Run the checks with the target toolchain:

```bash
export GOTOOLCHAIN=go1.26.11   # the target toolchain
go version
git add -A                     # check-generate compares the tree with the index
make lint
make check-generate
make test
```

`make check-generate` fails on any change that is not staged, so stage everything
first, and read `git status` afterwards: nothing unexpected may be staged. If a new
`go vet` check fails in `make test`, fix the code in this pull request.

If the go line moved to a new minor release, also check that the dependencies still
resolve: `go list -m all` must succeed without changing go.mod.

## Step 7: Commit

Match the repository's commit message style (`git log --oneline -5`).

```bash
git add go.mod go.sum
git commit -m "$(cat <<'EOF'
Update Go to 1.26.11

| Line | Old | New | Released |
|------|-----|-----|----------|
| toolchain | go1.26.10 | go1.26.11 | 2026-11-10 |

<Security fixes in the new patch releases, and for a new go line, what changes for
users of this module.>

Co-Authored-By: Claude <noreply@anthropic.com>
EOF
)"
```

Adjust the `Co-Authored-By` to the convention in `git log`.

## Step 8: Create the pull request

**Ask the user for confirmation before pushing and creating the pull request.**

```bash
git push -u origin HEAD
gh pr create --base main --title "Update Go to 1.26.11" --body "$(cat <<'EOF'
## Summary
Update the Go version under the rule in `.claude/skills/update-go/SKILL.md`
(72-hour embargo).

## Updates
| Line | Old | New | Released |
|------|-----|-----|----------|
| toolchain | go1.26.10 | go1.26.11 | 2026-11-10 |

## Release notes
<security fixes; for a new go line, the minimum Go version for users of this module>

## Verification
- [x] `make lint`, `make check-generate` and `make test` pass with go1.26.11

🤖 Generated with [Claude Code](https://claude.com/claude-code)
EOF
)"
```

When the go line moves to a new minor release, start the summary with that: users of
this module then need that Go version or later.
