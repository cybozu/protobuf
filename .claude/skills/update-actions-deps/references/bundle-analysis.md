# Analyzing Bundled dist/ Files

Most GitHub Actions bundle their code into `dist/index.js` using `@vercel/ncc`. Unlike
heavily obfuscated webpack bundles, ncc output is concatenated JavaScript that is
readable once formatted. When `dist/` changes look disproportionate to source changes,
or when source is unavailable, analyze the bundle directly.

## How to decompile and analyze

1. **Fetch the entry points at both refs.** Do not assume `dist/index.js`: read
   `main`, `pre` and `post` from `action.yml` at each ref (for example,
   `actions/setup-go` runs `dist/setup/index.js` and `dist/cache-save/index.js`).
   `curl -f` makes an HTTP error fail instead of saving an error page, which would
   otherwise compare equal and hide the code:
   ```bash
   repo=OWNER/REPO
   sub=""   # the action's directory inside the repository, e.g. "restore/" for actions/cache/restore
   work=$(mktemp -d)
   for ref in CURRENT_REF TARGET_REF; do
     # Keep the repository layout under $work/$ref, so that an entry point such as
     # ../dist/restore-only/index.js stays inside this ref's directory.
     mkdir -p "$work/$ref/$sub"
     curl -fsSL "https://raw.githubusercontent.com/$repo/$ref/${sub}action.yml" -o "$work/$ref/${sub}action.yml" \
       || curl -fsSL "https://raw.githubusercontent.com/$repo/$ref/${sub}action.yaml" -o "$work/$ref/${sub}action.yml" \
       || echo "FAILED: action.yml at $ref" >&2
     for f in $(grep -E '^[[:space:]]+(main|pre|post):' "$work/$ref/${sub}action.yml" | awk '{print $2}' | tr -d "\"'"); do
       # The path comes from the action under review: it must stay inside the
       # repository, so that it cannot write outside $work.
       path=$(python3 -c 'import os, sys; print(os.path.normpath(sys.argv[1]))' "$sub$f")
       case "$path" in
         /* | .. | ../*) echo "FAILED: $f leaves the repository at $ref" >&2; continue ;;
       esac
       mkdir -p "$(dirname "$work/$ref/$path")"
       curl -fsSL "https://raw.githubusercontent.com/$repo/$ref/$path" -o "$work/$ref/$path" \
         || echo "FAILED: $f at $ref" >&2
     done
   done
   grep -E '^[[:space:]]+(using|main|pre|post):' "$work"/*/"${sub}action.yml"
   ```
   Any `FAILED` line stops the analysis: find out why before going on. If the entry
   points differ between the refs, that is itself a Critical pattern to explain. A
   composite or Docker action has no bundle: review its `action.yml` steps or
   `Dockerfile` instead.

2. **Format** (optional; improves the diff, but grep works without it):
   ```bash
   if command -v prettier >/dev/null 2>&1; then
     find "$work" -name '*.js' -exec prettier --write {} +
   elif command -v js-beautify >/dev/null 2>&1; then
     find "$work" -name '*.js' -exec js-beautify -r {} +
   fi
   ```

3. **Diff the entry points**:
   ```bash
   # -N compares a file that exists at only one ref with an empty file, so a new or
   # renamed entry point shows up as added lines instead of "Only in ...".
   diff -rN "$work/CURRENT_REF" "$work/TARGET_REF" > "$work/dist.diff"
   wc -l "$work/dist.diff"   # check the size
   grep '^>' "$work/dist.diff" > "$work/additions.txt"
   ```

4. **Search the additions for suspicious patterns.** Searching the whole new bundle
   gives false positives from existing code, so look at what changed:
   ```bash
   # Every host in a new URL. There is no allow-list: an allowed name can hide
   # inside an attacker's host (github.com.attacker.example), and one line can
   # hold a legitimate URL and a malicious one. Review each host.
   grep -oE 'https?://[^"'"'"'`<>[:space:])]+' "$work/additions.txt" \
     | sed -E 's|^https?://([^/:?#]+).*|\1|' | sort | uniq -c | sort -rn
   # Secret access
   grep 'GITHUB_TOKEN\|ACTIONS_RUNTIME_TOKEN\|process\.env' "$work/additions.txt"
   # Obfuscation indicators
   grep 'eval(\|new Function(\|atob(\|Buffer\.from(' "$work/additions.txt"
   # Process spawning
   grep 'child_process\|\.exec(\|\.spawn(' "$work/additions.txt"
   ```
   If the diff is too large, also compare counts between the two refs:
   ```bash
   for ref in CURRENT_REF TARGET_REF; do
     echo "$ref: $(grep -rhoE 'https?://' "$work/$ref" | wc -l) URLs, $(grep -rho 'process\.env' "$work/$ref" | wc -l) env reads"
   done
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
