# Git & Release

## Commit Messages (Conventional Commits)

```
feat: add aged-payables report command
fix: correct 1-indexed pagination in bank transactions
docs: update README installation section
chore: bump cobra to v1.9.0
refactor: extract pagination helper into client.go
ci: add arm64 build target
```

Format: `type: description` — imperative, lowercase, no trailing period

| Type | Semver | When |
|------|--------|------|
| `feat` | MINOR | New command or behaviour |
| `fix` | PATCH | Bug fix |
| `feat!` / `BREAKING CHANGE:` | MAJOR | Incompatible change |
| `docs`, `chore`, `refactor`, `test`, `ci` | none | Everything else |

## Branches
- `main` — always stable, always releasable
- `feat/add-budgets-command`
- `fix/pagination-bank-transactions`

## Before Every Commit
```bash
make check   # formatting, vet, and lint
```

## Cutting a Release

Semver: `vMAJOR.MINOR.PATCH`
- Bug fix → PATCH (`v0.1.1`)
- New command → MINOR (`v0.2.0`)
- Breaking flag/output change → MAJOR (`v1.0.0`)

### Version Files — ALL 6 must match

When bumping, use the helper (updates all 6 atomically):
```bash
./scripts/bump-version.sh X.Y.Z
```

Files managed:
1. `package.json` — `version` AND all `optionalDependencies` versions
2. `npm/darwin-arm64/package.json`
3. `npm/darwin-x64/package.json`
4. `npm/linux-x64/package.json`
5. `npm/linux-arm64/package.json`
6. `npm/windows-x64/package.json`

### CHANGELOG.md format

The CHANGELOG entry is extracted by CI and becomes the GitHub Release description — write it well.

Each version block must have:
- A one or two sentence **summary** at the top describing what this release is about
- `### Added` — new commands, features, endpoints
- `### Fixed` — bug fixes
- `### Security` — any security improvements (if applicable)
- `### Changed` — breaking changes or behaviour changes (if applicable)

Example:
```markdown
## [0.3.0] - 2026-03-01

This release adds run-replay and backlog commands, and fixes GraphQL pagination.

### Added
- `inngest runs replay` — replay a function run
- `inngest backlog` — show queued and running runs per function

### Fixed
- GraphQL cursor pagination no longer skips the last page
```

### Release Steps

1. Review changes since the last tag and add the new `CHANGELOG.md` entry.
2. Run the version bump helper; verify all six versions and all five optional dependency pins.
3. Run `make check`, `make test`, and `go test -tags integration -race ./internal/cli/...`.
4. Run `make release VERSION=vX.Y.Z` in a scratch copy. Copy `LICENSE` and `THIRD_PARTY_NOTICES.md` into each platform package as CI does; run `npm pack --dry-run` in each of the six package directories.
5. Stage and commit only the intended release files. Push `main` and wait for CI to pass on that commit.
6. Show the version and changelog and get approval before tagging or publishing.
7. Create an annotated tag (`git tag -a vX.Y.Z -m "Release vX.Y.Z"`) and push only that tag (`git push origin refs/tags/vX.Y.Z`).
8. Watch the Release run. Verify all six versions anonymously on npm, time a clean install, record package sizes, and check all five GitHub archives against `checksums.txt`.

Pushing the tag triggers `.github/workflows/release.yml`. If publishing fails,
record the exact npm error and which packages landed, then stop. Do not retry
blindly, unpublish, or delete or move the tag.

### npm Publishing Notes

- **Access**: all six packages use `--access public` and `publishConfig.access: public`.
  This can make previously private versions public too.
- **Publish order**: the five platform packages first, then the root wrapper.
- **Authentication**: the Release workflow uses the existing `NPM_TOKEN` secret.
  Direct CI publishing needs a granular token with write access to the scope and
  Bypass 2FA enabled. See [npm's token documentation](https://docs.npmjs.com/about-access-tokens).
  Do not change the secret during a release.
