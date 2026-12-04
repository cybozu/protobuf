# Analyzing Bundled dist/ Files

Most GitHub Actions bundle their code into `dist/index.js` using `@vercel/ncc`. Unlike
heavily obfuscated webpack bundles, ncc output is concatenated JavaScript that is
readable once formatted. When `dist/` changes look disproportionate to source changes,
or when source is unavailable, analyze the bundle directly.

## How to decompile and analyze

1. **Fetch old and new bundles**:
   ```bash
   curl -sL "https://raw.githubusercontent.com/OWNER/REPO/TARGET_REF/dist/index.js" \
     -o /tmp/action-dist-new.js
   curl -sL "https://raw.githubusercontent.com/OWNER/REPO/CURRENT_REF/dist/index.js" \
     -o /tmp/action-dist-old.js
   ```

2. **Format** (optional — improves diff quality but not required):
   ```bash
   # Use whichever formatter is available; skip if none are installed
   if command -v prettier >/dev/null 2>&1; then
     prettier --write /tmp/action-dist-new.js /tmp/action-dist-old.js
   elif command -v js-beautify >/dev/null 2>&1; then
     js-beautify -f /tmp/action-dist-new.js -o /tmp/action-dist-new.js
     js-beautify -f /tmp/action-dist-old.js -o /tmp/action-dist-old.js
   fi
   # If no formatter is available, the files are still usable — ncc output is
   # concatenated JS that's readable enough for grep-based analysis
   ```

3. **Diff the bundles**:
   ```bash
   diff /tmp/action-dist-old.js /tmp/action-dist-new.js > /tmp/action-dist.diff
   wc -l /tmp/action-dist.diff  # Check the size
   ```

4. **Search for suspicious patterns** in the diff. Searching the entire new bundle
   produces false positives from pre-existing code, so focus on what changed:
   ```bash
   # Extract additions only (lines starting with >)
   grep '^>' /tmp/action-dist.diff > /tmp/action-dist-additions.txt

   # Network calls to non-standard domains
   grep 'https\?://' /tmp/action-dist-additions.txt | grep -v 'github\.com\|nodejs\.org\|npmjs\.org'
   # Secret access
   grep 'GITHUB_TOKEN\|ACTIONS_RUNTIME_TOKEN\|process\.env' /tmp/action-dist-additions.txt
   # Obfuscation indicators
   grep 'eval(\|new Function(\|atob(\|Buffer\.from(' /tmp/action-dist-additions.txt
   # Exfiltration patterns
   grep 'child_process\|\.exec(\|\.spawn(' /tmp/action-dist-additions.txt
   ```
   If the diff is too large, fall back to comparing counts between old and new:
   ```bash
   grep -c 'https\?://' /tmp/action-dist-old.js /tmp/action-dist-new.js
   grep -c 'process\.env' /tmp/action-dist-old.js /tmp/action-dist-new.js
   ```

5. **Compare against source**: If the repo has TypeScript/JS source, verify that
   functions and identifiers in `dist/` correspond to what's in `src/`. Ncc preserves
   function names and most structure — any function in `dist/` that doesn't trace back
   to `src/` or a declared dependency is suspicious.

## When to do this

- **Always**: When `dist/` changes are large but source changes are minimal or absent
- **Always**: When `action.yml` entry points changed to different files
- **Recommended**: For high-risk actions (those that handle tokens, secrets, or
  credentials)
- **Optional**: For routine updates where `dist/` changes are proportional to source

## Limitations

- Ncc may inline dependencies, so new code in `dist/` might come from updated
  sub-dependencies, not injected malware. Cross-reference with `package-lock.json`
  changes.
- Some actions use webpack or esbuild instead of ncc. Webpack output is harder to read
  but the same grep-based analysis for suspicious patterns still works.
- Minified code (variable names like `a`, `b`, `c`) is harder to review but the
  critical patterns (URLs, env access, exec calls) remain searchable.
