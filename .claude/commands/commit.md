---
name: commit
description: Run checks, commit, push, and create a versioned release tag that triggers npm publishing via CI
---

## npm Publishing

- The wrapper and all five platform packages are public. Keep `--access public`
  in both workflow publish commands and `publishConfig.access` set to `public`
  in all six manifests. Explicit access can also expose older versions.
- The Release workflow uses the existing `NPM_TOKEN` secret. Token-based
  publishing requires a granular token with write access to the
  `@coastal-programs` scope and Bypass 2FA enabled. See [npm's token documentation](https://docs.npmjs.com/about-access-tokens).
  No local npm login is needed. Do not change the secret during a release.

---

## Step 1 — Pre-flight Checks

Run ALL checks first. Fix every error before continuing.

```bash
go vet ./...
go test -race ./...
```

Verify you are on `main` with a clean working tree:

```bash
git status
git branch --show-current
```

---

## Step 2 — Review Changes

```bash
git status
git diff --staged
git diff
```

---

## Step 3 — Stage Relevant Files

Stage specific files — never `git add -A`:

```bash
git add <file1> <file2> ...
```

---

## Step 4 — Write a High-Quality Commit Message

Generate a commit message from the actual diff:

- Subject line: one line, starts with `Add`, `Update`, `Fix`, `Remove`, or `Refactor`
- Body: short bullets grouped under `Added:`, `Updated:`, `Fixed:`, `Docs:`. Omit empty sections.
- Bullets name concrete files, functions, or behaviours. No vague text.

```bash
subject="your generated one-line subject"
{
  echo "$subject"
  echo
  echo "Added:"
  echo "- ..."
  echo
  echo "Updated:"
  echo "- ..."
  echo
  echo "Fixed:"
  echo "- ..."
  echo
  echo "Docs:"
  echo "- ..."
} > /tmp/inggest_commit_msg.txt

git commit -F /tmp/inggest_commit_msg.txt
git push
```

---

## Step 5 — Bump Version in ALL Package Files

**All 6 `package.json` files must carry the same version. Missing one causes install failures.**

Read current version:

```bash
grep '"version"' package.json | head -1
```

Decide the bump type:
- **patch** (0.1.0 → 0.1.1): bug fixes only
- **minor** (0.1.0 → 0.2.0): new features, backwards compatible
- **major** (0.1.0 → 1.0.0): breaking changes

Compute `NEXT_VERSION` (e.g. `0.1.1`), then run the helper script:

```bash
NEXT_VERSION="0.1.1"   # ← set this
./scripts/bump-version.sh "${NEXT_VERSION}"
```

The script updates all 6 files atomically:
1. `package.json` (root — `version` AND all `optionalDependencies` versions)
2. `npm/darwin-arm64/package.json`
3. `npm/darwin-x64/package.json`
4. `npm/linux-arm64/package.json`
5. `npm/linux-x64/package.json`
6. `npm/windows-x64/package.json`

Verify all six match:

```bash
grep '"version"' package.json npm/*/package.json
```

---

## Step 6 — Update CHANGELOG.md

Add a new section at the top (below `# Changelog`):

```markdown
## [X.Y.Z] - YYYY-MM-DD

### Added/Changed/Fixed
- Description of changes
```

The CI release workflow (`release.yml`) extracts this section as GitHub Release notes — the heading format `## [X.Y.Z]` must match exactly.

---

## Step 7 — Commit Version Bump and Tag

```bash
git add package.json npm/darwin-arm64/package.json npm/darwin-x64/package.json \
        npm/linux-arm64/package.json npm/linux-x64/package.json npm/windows-x64/package.json \
        CHANGELOG.md
git commit -m "chore: release v${NEXT_VERSION}"
git push origin main
# Wait for CI on this commit. Show the version and changelog and get approval
# before tagging or publishing.
git tag -a "v${NEXT_VERSION}" -m "Release v${NEXT_VERSION}"
git push origin "refs/tags/v${NEXT_VERSION}"
```

Pushing the tag triggers `.github/workflows/release.yml`, which:

1. Cross-compiles 5 binaries via `scripts/release.sh`
2. Copies binaries into each `npm/<platform>/` directory
3. Publishes the 5 platform packages to npm (`--access public`)
4. Publishes the root `@coastal-programs/inggest` wrapper package (`--access public`)
5. Creates a GitHub Release with `dist/*` artefacts and CHANGELOG notes

---

### If publishing fails

Record the exact npm error and which packages landed, then stop. Do not retry
blindly, unpublish, or move or delete the tag.

## Step 8 — Verify (after CI completes)

Watch the Release run for the exact tag. Verify all six npm versions without
logging in; allow about ten minutes for public registry visibility. Time a
clean install of the pinned wrapper in a scratch directory, run
`./node_modules/.bin/inngest version`, and record the install time and package
sizes. Confirm the GitHub Release has five platform archives and verify them
against `checksums.txt`.

## Troubleshooting

| Problem | Cause | Fix |
|---------|-------|-----|
| CI publish returns 401, 403, 404, or an OTP error | Authentication or access may be wrong | Record the exact error and stop; do not change the secret |
| Version mismatch after install | A platform `package.json` not bumped | Rerun `./scripts/bump-version.sh X.Y.Z` |
| Release notes blank | CHANGELOG heading format wrong | Must be exactly `## [X.Y.Z] - YYYY-MM-DD` |
