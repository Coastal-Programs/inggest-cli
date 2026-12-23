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
make check          # fmt-check + vet + lint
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

Read the current version into `CURRENT`:

```bash
CURRENT=$(grep '"version"' package.json | head -1 | sed -E 's/.*"([0-9]+\.[0-9]+\.[0-9]+)".*/\1/')
```

Before computing `NEXT_VERSION`, check `CHANGELOG.md`. If `## [Unreleased]`
mentions a MAJOR bump or a breaking release, **stop and ask the user which
version to publish** rather than auto-incrementing. Use the confirmed version
as `NEXT_VERSION`; breaking flag or output changes require a higher major
version (see `.claude/rules/release.md`).

Otherwise, compute `NEXT_VERSION` by incrementing only the patch number
(e.g. `0.3.1` → `0.3.2`). Derive the `MAJOR.MINOR` prefix from the current
version; hardcoding it can produce a downgrade.

```bash
PREFIX="${CURRENT%.*}"   # e.g. 0.3
N="${CURRENT##*.}"      # e.g. 1
NEXT_VERSION="${PREFIX}.$((N + 1))"
```

In either case, the new version must be **greater** than the current version
in SemVer order. If it is not, stop and ask rather than publishing: npm
versions can never be reused. Once the version is set and validated:

```bash
echo "Bumping ${CURRENT} -> ${NEXT_VERSION}"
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

Add the new section directly below `# Changelog`. Preserve historical entries.

```markdown
## [X.Y.Z] - YYYY-MM-DD

### Added/Changed/Fixed
- Description of changes
```

The CI release workflow (`release.yml`) extracts only the matching version
section for the GitHub Release notes, stopping at the next `## [` heading.

If the major or minor version changes, update the **Supported Versions**
table in `SECURITY.md` to reflect the new current release series and which
older series are still supported.

---

## Step 7 — Commit Version Bump and Tag

```bash
git add package.json npm/darwin-arm64/package.json npm/darwin-x64/package.json \
        npm/linux-arm64/package.json npm/linux-x64/package.json npm/windows-x64/package.json \
        CHANGELOG.md
# If Step 6 updated the support table, also run: git add SECURITY.md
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
| Version mismatch after install | A platform `package.json` not bumped | Rerun `./scripts/bump-version.sh <version>` |
| Release notes blank | CHANGELOG heading format wrong | Must be exactly `## [X.Y.Z] - YYYY-MM-DD` |
