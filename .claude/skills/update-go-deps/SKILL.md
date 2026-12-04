---
name: update-go-deps
description: >
  Update direct Go module dependencies in go.mod with a 72-hour release embargo and
  a security review, regenerate the *.pb.go files when google.golang.org/protobuf
  changes, and open a pull request. Use this skill whenever the user asks to update,
  upgrade, or bump Go dependencies or Go modules, check for outdated Go modules, or
  review Go dependency security. Triggers on phrases like "update go.mod",
  "bump deps", "update Go modules", "check for vulnerable dependencies".
---

# Update Go Dependencies

Update the direct requirements of `go.mod`, with release-date filtering and a
security review. The `go` and `toolchain` lines belong to the `update-go` skill: this
skill keeps them, except as described in Phase 3.

## Arguments

The user may name modules to update. By default, update every direct requirement.

The embargo is 72 hours and hard: never use a version published less than 72 hours
ago, even if the user asks.

## Phase 1: Branch setup

```bash
git fetch origin main
BRANCH="go-dep-update-$(date +%Y-%m-%d)"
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

## Phase 2: Discovery

```bash
go list -m -u -json all | jq -c 'select(.Indirect != true and .Main != true and .Update != null) | {Path, Version, Update: .Update.Version}'
```

`go list -m -u` stays within each module's major version. A new major version has a
different module path (`/v2`) and needs code changes: mention it to the user, but do
not update it here. Skip modules with a `replace` directive unless the user asks.

## Phase 3: Date and Go version filtering

The **cutoff** is 72 hours before now, in UTC.

1. List candidate versions newer than the current one, newest first:
   ```bash
   go list -m -json -versions "<module>" | jq -r '.Versions | reverse | .[:20][]'
   ```
   Skip pre-release versions (any version with `-`, such as `-rc.1`) and
   `+incompatible` versions.

2. Find each candidate's publication time:
   - **A GitHub release of the tag**, if the module's repository is on GitHub. GitHub
     sets `published_at` when the release is published, so its author cannot
     backdate it:
     ```bash
     gh api "repos/OWNER/REPO/releases/tags/<tag>" --jq '{published_at, draft, prerelease}'
     ```
     Never use a draft or a prerelease. For a module in a subdirectory of its
     repository, the tag is `<dir>/<version>`.
   - **Otherwise, the commit time**, with the Go module index check of step 3:
     ```bash
     go list -m -json "<module>@<version>" | jq -r .Time
     ```
     The commit time must be at or before the cutoff.

   **Accepted risk:** without a GitHub release, there is no proof that a version
   was public before the cutoff. The author sets the commit time, and a new tag can
   point to an old commit; step 3 catches such a tag only once the module index has
   seen it. The maintainers accept this risk for Go modules. The report and the pull
   request mark every version dated this way.

3. Check the Go module index for versions dated by their commit time.
   `index.golang.org` records when the proxy first saw each version, so a version it
   first saw after the cutoff is too new even if its commit is older:
   ```bash
   since=<cutoff, RFC 3339 in UTC, e.g. 2026-12-01T05:00:00Z>
   while :; do
     page=$(curl -sf "https://index.golang.org/index?since=$since&limit=2000") || { echo "index fetch failed at $since" >&2; break; }
     printf '%s\n' "$page" | jq -r '"\(.Path)@\(.Version) \(.Timestamp)"'
     [ "$(printf '%s\n' "$page" | grep -c .)" -lt 2000 ] && break
     next=$(printf '%s\n' "$page" | tail -1 | jq -r .Timestamp)
     # A full page with one timestamp would return the same page forever.
     [ "$next" = "$since" ] && { echo "index stuck at $since" >&2; break; }
     since=$next
   done > "$(git rev-parse --git-dir)/go-index-since-cutoff.txt"
   ```
   72 hours are about 200 pages, so this takes some minutes: run it in the background.
   If it prints `index fetch failed` or `index stuck`, the file is incomplete: run it
   again. If it cannot complete, tell the user and skip every version without a
   GitHub release.

   A target in the file is too new: pick an older version. Match the whole
   `<module>@<version>`, not a substring:
   ```bash
   awk -v t="<module>@<version>" '$1 == t' "$(git rev-parse --git-dir)/go-index-since-cutoff.txt"
   ```

4. Check the Go version each target needs:
   ```bash
   gomod=$(go mod download -json "<module>@<version>" | jq -r .GoMod)
   grep -E '^(go|toolchain) ' "$gomod"
   ```
   - A `go` line in a **newer minor release** than ours is not allowed: skip that
     version and pick an older one. The go line follows the `update-go` rule only.
   - A newer **patch** release of our minor release (we have `go 1.26.0`, it needs
     `go 1.26.3`) is allowed only when that Go release was published at least 72 hours
     ago (see the `update-go` skill for the dates). `go get` will then raise our go
     line; note it in the plan.
   - It must not need a Go newer than our `toolchain` line: then update Go first with
     the `update-go` skill.

5. Categorize each dependency:
   - **Eligible**: a target outside the embargo. If the latest was too new but an
     older version qualifies, use the older one and note the newer version.
   - **Skipped**: no acceptable version, with the reason (too new, needs a newer Go).

## Phase 4: Security analysis

Run these in parallel:

1. **govulncheck** on the current code, with the version the `Makefile` pins:
   ```bash
   make vulncheck
   ```
   Never run `govulncheck@latest`: it would run an unreviewed release on your machine.
   `GOVULNCHECK_VERSION` in the `Makefile` is a dependency like the others: check
   `golang.org/x/vuln` with Phase 3 too, and when a newer version qualifies, add it to
   the plan and update the `Makefile` in Phase 6.
2. **Source diff review** of each eligible update, including `golang.org/x/vuln` when
   its pin moves. Known-vulnerability checks cannot find newly injected code, so read
   what changed between the two versions:
   ```
   https://github.com/OWNER/REPO/compare/CURRENT_TAG...TARGET_TAG.diff
   ```
   `golang.org/x/*` modules are mirrored at `github.com/golang/<name>`. Use WebFetch,
   or `curl -sL` as a fallback. For a diff over 10,000 lines, tell the user that a full
   review was not possible, and focus on:
   - `go.mod` (new dependencies; review each new module too),
   - `init` functions, `os/exec`, network access, file writes outside the caller's
     paths, and environment variable reads,
   - `unsafe`, cgo, assembly, `//go:linkname`, and `//go:generate`,
   - new binary or encoded blobs, and build or release scripts.

   Classify each update as **Safe**, **Suspicious** or **Critical**, as the
   `update-aqua-deps` review guide does. Never use a Suspicious or Critical version,
   even if the user asks: keep the current version and report why.
3. **Web searches** for CVEs and GHSAs of each eligible update:
   `"<module>" CVE OR GHSA OR vulnerability <current_version> <target_version>`
4. **Release notes** of each update, from its GitHub releases or changelog. Read them
   in full for `google.golang.org/protobuf`: a new protoc-gen-go changes the
   generated `*.pb.go` files that users of this module compile.
5. Classify each update as **Security-critical** (fixes a known vulnerability, or
   govulncheck flagged the current version) or **Routine**, and note breaking changes.
   Only a Safe update (step 2) can be either.

## Phase 5: Report and plan

Present a report:

- **Security findings**: vulnerabilities fixed by the updates, and those that remain.
- **Security-critical updates**: Module, Current, Target, Released (and the evidence:
  GitHub release, or commit time, which is the accepted risk), Diff verdict, Security
  note
- **Routine updates**: Module, Current, Target, Released (and the evidence), Diff
  verdict, Note
- **Skipped**: Module, Latest, Released, Reason

Wait for the user's approval. Then write the approved plan to
`$(git rev-parse --git-dir)/go-dep-update-plan.md`, with the Security-critical and
Routine tables exactly as approved. Phases 8 and 9 read this file, not the
conversation, which can be compacted during a long Phase 7.

## Phase 6: Execute the updates

> **Hard rule: exact versions from the plan only.** Every `go get` uses the exact
> `<module>@<version>` strings in the plan file. Never use another version query:
> not `@latest`, `@master`, a commit SHA, or a different tag found mid-flight. They
> all bypass the embargo and the user's approval.

```bash
go get <module1>@<version1> <module2>@<version2> ...
go mod tidy
grep -E '^(go|toolchain) ' go.mod
```

Do not pipe `go get` into `tail` or `grep`: the pipe hides its exit code. Check that
`go.mod` has the planned versions, that the go line changed only as the plan says, and
that the `toolchain` line did not change. One exception: when the go line rises to
exactly the toolchain's version (`go 1.26.11` with `toolchain go1.26.11`), the go
command removes the toolchain line, because the go line then selects the same Go.
That removal is correct.

If `go get` fails on a version conflict, update the conflicting modules together in
one `go get`, still with planned versions only.

### Check every new module version before building

The planned updates can add or raise indirect dependencies, and building or testing
runs their code. Before Phase 7, list every module version that is new on this
branch and whose code was downloaded (`go.sum` lines without `/go.mod`):

```bash
git diff origin/main -- go.sum | grep '^+[^+]' | grep -v '/go.mod ' \
  | awk '{ sub(/^\+/, ""); print $1 "@" $2 }' | sort -u
```

For each version that the plan does not already cover, apply the date check of
Phase 3 (steps 1 to 3) and the source diff review of Phase 4 (step 2), from the
version on `origin/main` (if any) to the new one. If any of them is too new or not
Safe, the direct update that brought it cannot go in: tell the user, drop it from
the plan file with their approval, restore `go.mod` and `go.sum`
(`git checkout origin/main -- go.mod go.sum`), and run Phase 6 again. List the
reviewed indirect versions in the plan file.

## Phase 7: Regenerate and verify

> The Phase 6 rule still applies. If a build error tempts you to try another version
> of anything, stop and ask the user, and update the plan file if they approve.

1. **Regenerate.** protoc-gen-go follows `google.golang.org/protobuf` in go.mod
   (`Makefile` installs it per version), so after an update of that module run:
   ```bash
   make all
   ```
   Commit the regenerated `*.pb.go` files in a separate commit (Phase 9). They must
   be exactly the output of `make all`, with no hand edits.
2. **Check:**
   ```bash
   git add -A            # check-generate compares the tree with the index
   make lint
   make check-generate
   make test
   ```
   `make check-generate` regenerates the code and fails on any change that is not
   staged, so stage everything first. Read `git status` afterwards: nothing unexpected
   may be staged.
   If a test fails because of an API change, fix the code in this pull request.
3. **`make vulncheck`** again, to confirm the vulnerabilities are resolved. Report
   what remains.

## Phase 8: Review

### 8a. Pseudo-versions

Go pseudo-versions (`vX.0.0-YYYYMMDDHHMMSS-<hash>` and two related forms) all end in
14 digits, a dash, and 12 hex digits. Any pseudo-version new on this branch must be
deliberate:

```bash
diff <(git show origin/main:go.mod | grep -E '[0-9]{14}-[0-9a-f]{12}([^0-9a-f]|$)' | sort) \
     <(grep -E '[0-9]{14}-[0-9a-f]{12}([^0-9a-f]|$)' go.mod | sort) | grep '^>'
```

Any output stops the work, unless the module has no tagged release and the plan
lists the pseudo-version. Otherwise roll it back to a planned tagged version.

### 8b. Diff against the plan

```bash
git diff origin/main -- go.mod | grep -E '^[-+]([[:space:]]+|require )[a-zA-Z0-9./_-]+ v' | sort
git diff origin/main -- Makefile | grep -E '^[-+]GOVULNCHECK_VERSION'
```

The `GOVULNCHECK_VERSION` lines are the `golang.org/x/vuln` row of the plan.

Pair each `-` line with its `+` line by module path, and reconcile both directions:

- a `+` not in the plan is a slip-in,
- a `-` without a `+` is a direct dependency that silently disappeared,
- a `+` whose version differs from the plan is a slip-in.

An indirect change is fine when it follows from a planned update (minimum version
selection) and passed the check before building. Justify each other anomaly in the
pull request, or roll it back.

### 8c. Visual review

Read the whole `git diff origin/main`. Look for unintended changes, leftover debug
code, and files that do not belong in the commit.

## Phase 9: Commit and pull request

1. Build the update table from the actual diff (8b), not from the plan: the
   **direct** requirements (without `// indirect` lines), plus a
   `golang.org/x/vuln (govulncheck in Makefile)` row if `GOVULNCHECK_VERSION`
   changed. It must match the plan exactly; if not, go back to Phase 8.
2. Make two commits. Phase 7 staged everything, so unstage it first:
   ```bash
   git reset -q
   git add go.mod go.sum            # plus the Makefile if GOVULNCHECK_VERSION changed,
                                    # and any code fixed for an API change
   git status                       # the regenerated *.pb.go files must not be staged
   git commit                       # the update table and the security summary
   git add -A
   git status                       # only the regenerated files
   git commit -m "Regenerate code with protoc-gen-go v1.36.12"
   ```
   The first message has the table (Module, From, To), the indirect versions reviewed
   before building, and the security summary. End both with the `Co-Authored-By`
   trailer that `git log` uses, and match the style of `git log --oneline -5`.
3. **Ask the user before pushing and creating the pull request.** Then:
   ```bash
   git push -u origin HEAD
   gh pr create --base main --title "Update Go dependencies (YYYY-MM-DD)" --body "..."
   ```
   The body has the update table, the indirect versions reviewed before building, the
   security findings, the versions dated by their commit time (the accepted risk of
   Phase 3), the skipped modules with reasons, any change of the go line, and the
   checks that ran. End it with
   `🤖 Generated with [Claude Code](https://claude.com/claude-code)`.
