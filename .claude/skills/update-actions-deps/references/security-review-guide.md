# Security Review Guide for GitHub Actions

When reviewing diffs between action versions, look for these categories of suspicious changes.

## Critical (block the update)

- **Secret exfiltration**: Code that reads `GITHUB_TOKEN`, `ACTIONS_RUNTIME_TOKEN`, or any `secrets.*` value and sends it to an external URL (curl, fetch, http.request, XMLHttpRequest to non-GitHub domains)
- **Obfuscated code**: Base64-encoded strings that get decoded and executed, `eval()` on dynamic strings, `new Function()` constructors, hex-encoded payloads
- **Action entry point changes**: Modifications to `action.yml` fields `main`, `pre`, or `post` that point to new/different JS files — always verify what those new files do
- **Dockerfile tampering** (for Docker-based actions): New base images from untrusted registries, `RUN curl/wget` to unknown URLs, added packages that don't match the action's purpose, or multi-stage builds that pull from suspicious sources
- **Environment variable manipulation**: Writing to `GITHUB_ENV` or `GITHUB_PATH` with values derived from untrusted input, or overwriting existing env vars
- **Artifact/cache poisoning**: Changes that write to or read from GitHub Actions cache or artifacts in unexpected ways

## Suspicious (investigate further)

- **New external network calls**: Any new HTTP/HTTPS requests to domains other than `api.github.com`, `github.com`, or the action's own documented endpoints
- **New dependencies**: New entries in `package.json`, `package-lock.json`, or other dependency files — check what the new packages do
- **File system writes outside expected directories**: Writing to `/tmp`, home directories, or other locations outside the workspace
- **Process spawning**: New `child_process.exec/spawn` calls, especially with string interpolation
- **Encoded strings**: Even if not executed, large base64 or hex strings that weren't there before warrant investigation

## Benign (typically safe)

- Dependency version bumps in lock files with no new packages
- Documentation updates, comment changes, README edits
- Test additions or modifications
- Refactoring that maintains the same behavior (same entry points, same network calls)
- TypeScript/build output regeneration where `dist/` changes are proportional to and
  consistent with the source changes (exact verification is impractical — focus on whether
  the scope of `dist/` changes makes sense given the source diff)
- Adding new optional inputs to action.yml without changing existing behavior

## Known supply-chain incidents

### tj-actions/changed-files (CVE-2025-30066, March 2025)

This action was compromised via a stolen PAT. The attacker modified the action to dump CI/CD secrets to workflow logs. When reviewing updates to this action:
1. Verify the commit is signed by a known maintainer
2. Check that no code reads or logs `process.env` broadly
3. Ensure the action.yml entry points haven't been redirected
4. Cross-reference the tag's commit with the release notes

## Review process

1. Fetch the diff: `https://github.com/OWNER/REPO/compare/CURRENT_REF...TARGET_REF.diff`
2. **Check the diff size first.** If the diff is large (>10,000 lines), flag the update
   to the user as potentially suspicious due to the sheer volume — thorough review is
   not possible at that scale. For large diffs, narrow the review scope to:
   - `action.yml` / `action.yaml` changes
   - New files (especially entry points)
   - Changes to files referenced in `action.yml`'s `main`, `pre`, `post`
   - `package.json` / `Dockerfile` changes
   - Ignore lock file churn and `dist/` regeneration unless source changes don't explain it
   Report the diff size to the user.
3. Scan for the critical patterns first — if any are found, STOP and report
4. Check for suspicious patterns — investigate each one
5. Check that `dist/` changes are proportional to source changes. If they look
   disproportionate, read `references/bundle-analysis.md` and perform the analysis
6. Report findings: safe / suspicious (with details) / malicious (block)
