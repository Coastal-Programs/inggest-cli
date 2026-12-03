# Changelog

## [1.0.0] - 2026-12-03

This breaking release makes output and exit codes consistent for
agents and scripts, moves `--dev` fully onto the dev server's REST v2 API, fixes
several request-shape bugs against the Cloud API, and adds the missing v2
features: run and function control, environments, keys, webhooks, Insights,
sessions, experiments and scores.

### Added
- `runs wait <id...>`, `runs jobs <id>` (v1), `runs score <id>` (`--name/--value` or `--file`).
- `runs list`: `--query` (CEL filter), `--deferred true|false`, `--all`; `SKIPPED` and `PAUSED` statuses.
- `runs replay --from-step <step> [--input '[...]']`; `runs get --wait-timeout` (default 10m).
- `runs watch`: NDJSON output in JSON mode, `--app`, status changes (polls queued/started/ended windows).
- `functions pause|resume <fn...> --app` (bulk with per-function results), `functions replay`,
  `functions cancel-runs`; `functions get|config|invoke --app` for a direct lookup.
- `cancellations list|delete`, `signals send` (REST v1).
- `events send-batch --file` (up to 5 000 events), `events send --ts --event-version`,
  `events list --payload --until --all` with multiple `--name`s.
- `apps syncs <app> [sync-id]`; `env create|archive|unarchive`.
- `keys list [--type] [--reveal]`, `webhooks list|create|update`, `account get|usage`.
- `insights tables|query|ask`, `sessions keys|list|runs`, `experiments list|get`.
- `inngest commands`: the full command and flag tree as JSON.
- Global `--fields a,b` to keep only some keys of each output item.
- `runs cancel`, `runs replay`, `functions pause`, `functions resume`,
  `functions replay`, `functions cancel-runs`, `cancellations delete`,
  `env archive`, and `webhooks update` prompt for confirmation on a terminal,
  require `--yes` (alias `--force`) in scripts, and support `--dry-run`.
  `env unarchive` supports `--dry-run` and accepts `--yes` without prompting.
- Config keys `api_key`, `signing_key_fallback` and `event_api_base_url`
  (`INNGEST_EVENT_API_BASE_URL`); `config set` warns when an env var overrides the value.

### Fixed
- `events get` failed on Cloud with a 400: event runs were requested 100 per page
  (the maximum is 40).
- Run and trace output was requested with the deprecated `includeOutput`; traces
  now include step input and output (`include=output`).
- `runs list --function` without `--app` was a 400; it is now a usage error.
- `events list`/`get` used REST v1, which rejects API keys; they now use REST v2.
- Retries: 5xx and network errors are retried for GET requests only (mutations
  are never retried); `Retry-After` is capped at 30s and bounded by the deadline;
  exhausting 429 retries returned a closed response body and now returns a
  `rate_limited` error (exit 7).
- Event API sends now carry the SDK's event-ID seed so a retried send is not
  duplicated, and honour `INNGEST_EVENT_API_BASE_URL` / a self-hosted `--api-url`.
- The 409 body of a duplicate `invoke` and the 422 body of a failed `apps sync`
  were thrown away; the earlier run ID and the sync result are now shown.
- App SDK details were read from fields the API no longer returns; they come from `latestSync`.
- An environment with no type now shows `PRODUCTION`.
- `env use` warns and saves locally if Cloud verification is unavailable.
- `config set` can repair invalid saved URLs.
- `runs watch` no longer retains run IDs beyond the polling window.
- Backlog only accepts queued and running statuses, and text metrics now show paused runs.
- `--dev` sent your Cloud credential to the dev server; it never does now.
- `runs wait` / `invoke --wait` under `--dev` ended early on a sleeping run: the
  dev server (v1.53, v1.54) reports it `COMPLETED` with no `endedAt`. Such a run
  now reads as `RUNNING` (or `QUEUED`) until it really ends.
- `functions get --app` printed the app as `{"name":"","functionCount":0}`
  because the API returns only its ID there; the full app is now fetched.
- `health --dev` warned that an event key was missing; the dev server needs none.
- Reading from stdin implicitly could hang agent harnesses; stdin is read only with `--data-file -`.
- `config show` labelled env-var values as `config` when both were set; env vars win and are labelled so.
- `config path` ignored `INNGEST_CLI_CONFIG`; an invalid `INNGEST_CLI_CONFIG` was silently ignored and is now an error.
- `auth login --api-key ... --signing-key <bad>` saved an invalid signing key.
- `api -X post` failed (methods are now case-insensitive) and invalid JSON bodies are rejected up front.
- `dev runs --limit` was unbounded; it is now 1–100.
- The npm wrapper did not forward Ctrl+C/SIGTERM to the CLI and lost signal exit codes.
- The release workflow now runs `go vet` and the tests before building, and no
  longer uploads LICENSE/notices loose next to the archives.

### Changed
- **`--dev` uses the dev server's REST API (`/api/v2`)**, not GraphQL. The
  minimum dev server is now **v1.50.0** (`npx inngest-cli@latest dev`); older
  servers get an upgrade hint. In the dev server the app ID is the app name.
- **Lists** print `{"data": [...], "page": {"cursor", "hasMore"}}`; single objects print bare.
- **All JSON keys are camelCase.**
- **Errors** print to stderr as one JSON line,
  `{"error": {"message", "code", "status", "exitCode"}}` (`Error: …` with `-o text`).
- **Exit codes**: 3 usage, 5 not found, 6 conflict, 7 rate limited, 8 network or
  timeout, 9 check failed (in addition to 0, 1, 2 and 4). An unknown `-o` is a usage error.
- `health` and `auth status` check the credential with `GET /v2/account`;
  `auth status` exits 4 on a rejected key, `dev status` exits 9 when offline,
  `runs get --wait`/`functions invoke --wait` exit 9 unless the run completed.
- `metrics` rates and percentiles are numbers (`successRate` is a percent of
  finished runs; `p50Ms`, `p90Ms`, `p99Ms`); it also counts queued, paused and skipped runs.
- `backlog` takes `--since` and groups by function ID.
- `runs cancel` needs `--yes` when not on a terminal.
- `events list` defaults to the last hour (the API default) and `--after` takes `page.cursor`.
- Event and invoke data must be a JSON object.
- Node.js 22+ for the npm package.

#### Migrating scripts

| Before | Now |
|--------|-----|
| `runs list` → `{"runs": [...], "page": {...}}` | `{"data": [...], "page": {...}}` |
| `functions list`, `apps list`, `env list`, `events list`, `events types`, `dev …` lists → bare arrays | `{"data": [...], "page": {...}}` |
| run `functionID`, `appID`, `eventIDs`, `batchID` | `functionId`, `appId`, `eventIds`, `batchId` |
| run `app` object | `appId` only |
| event `internal_id`, `received_at`, `data`, `ts` | `id`, `receivedAt`, `payload` (with `--payload`), `occurredAt` |
| app `sdkLanguage`, `sdkVersion`, `url` | `latestSync.sdkLanguage`, `latestSync.sdkVersion`, `latestSync.url` |
| `events send` → `{"event_name", "event_ids"}` | `{"name", "ids"}` |
| `dev invoke` → `{"function_slug", "run_id"}` | `{"runId", …}` (same as `functions invoke`) |
| `runs replay` → `{"originalRunID", "newRunID"}` | `{"originalRunId", "runId"}` |
| `runs cancel` → `{"id", "status"}` | `{"runId", "status"}` |
| `env use` → `{"active_env"}` | `{"activeEnv"}` |
| `auth status` snake_case keys (`api_base_url`, `signing_key_source`, `api_validation`) | camelCase (`apiBaseUrl`, `signingKeySource`, `apiValidation`) |
| `auth login` → `api_key`, `signing_key`, … | `apiKey`, `signingKey`, … |
| `metrics` → `"successRate": "95.2%"`, `"p50": "1.2s"` | `"successRate": 95.2`, `"p50Ms": 1200` |
| `backlog` → `{"entries": [...]}` grouped by function name | `{"data": [...]}` with `functionId`, `appId` |
| `config get` → `{"key", "value"}` | `{"key", "value", "source"}` |
| errors → `{"error": "msg", "detail": "..."}` (indented) | `{"error": {"message", "code", "status", "exitCode"}}` |
| piped stdin read automatically | `--data-file -` |
| `runs cancel --force` | still works (alias of `--yes`) |

## [0.3.1] - 2026-09-10

### Added
- Test coverage for the REST v2 client and command paths: cursor pagination
  guards, transport and body-read failures, rejected credentials, the dev
  GraphQL invoke flow, API credential precedence, global flag precedence and
  the raw `api` passthrough.
- `internal/inngest`, `internal/common/config`, `internal/cli` and `pkg/output`
  are now at 100% statement coverage; `internal/cli/commands` at 99.9%.

### Fixed
- Two flaky tests that failed depending on timing and ordering: one raced a
  poll against its own context timeout, the other reused a cached config path.

No user-facing behaviour changed in this release; it contains no production
code changes.

## [0.3.0] - 2026-09-09

### Fixed
- Inngest Cloud commands were broken: the undocumented dashboard GraphQL API
  the CLI depended on had drifted (`Cannot query field "recent" on type
  "Event"`), so `runs list|get|watch`, `events list|get|types`, `metrics`
  and `backlog` failed with a 422. All Cloud calls now use the documented
  [REST API v2](https://api-docs.inngest.com) (runs, functions, apps, envs,
  invoke, trace) and v1 (events).
- A rejected credential returned `[]` with exit 0 (GraphQL answered 200 with
  an empty workspace). Bad keys now surface as a 401 `APIError` and exit 4.
- `runs watch` re-printed the same runs every tick (cursor never advanced).
- `metrics`/`backlog` paginated on `hasNextPage`, which the old client never
  set, so results were capped at 50 runs. They now follow real cursors and
  filter server-side; `backlog` is one query instead of two.
- `runs get` scanned up to 500 recent runs to find one ID; it is now a single
  request. `functions get` no longer lists every function first only to
  filter client-side by slug.
- `env list` no longer degrades to a local-config fallback on auth errors.
- `--dev` with cloud commands (`runs list --dev`) 422'd against the dev
  server; every cloud command now routes to the dev server's API under `--dev`.
- `events send --dev` without an event key posted to `/e/` and failed.
- `dev invoke` / `functions invoke --dev` posted to a non-existent dev-server
  route and got the UI's HTML back. They now use the dev server's
  `invokeFunction` mutation (what the dev UI uses) and return the real run ID.
- `events get --dev` and `events types --dev` work: the dev server lacks the
  v2 event-runs and schema endpoints, so they use its GraphQL / recent events.
- `-o text` map output had random key order.

### Added
- `runs trace <id>` — step-by-step trace tree (text) or full spans (JSON).
- `functions invoke <slug-or-id> [--data|--data-file|stdin] [--idempotency-key] [--wait]`.
- `apps list [--archived]`, `apps get <id>`, `apps sync <id> --url <serve-url>`.
- `api <path> [-X METHOD] [--body|--body-file] [--raw]` — authenticated
  passthrough to any REST endpoint (modelled on `gh api` / `inngest api`).
- `runs list`: `--app`, `--until`, `--after` cursor, `--order`, `--time-field`,
  `--output-data`; statuses/IDs accept comma-separated lists; `--since`
  accepts RFC3339 timestamps. JSON output is `{runs, page{cursor,hasMore}}`.
- `runs get --wait` / `--no-trace`; `metrics --app`; `events list --since|--after`;
  `events types --schema`; `events send --id`; `--data-file` on send/invoke.
- API-key auth: `auth login --api-key`, `INNGEST_API_KEY`, config `api_key`
  (precedence: `INNGEST_API_KEY` > `INNGEST_SIGNING_KEY` > config). API keys
  are sent as-is; signing keys stay hashed.
- Global `--timeout` (default 30s). Ctrl+C / SIGTERM now cancel in-flight
  requests and rate-limit backoff.
- Distinct exit codes: 1 error, 2 interrupted, 4 credential rejected.
- `auth status` and `health` validate the credential with an authenticated
  call instead of an anonymous GraphQL probe.

### Security
- Credentials are never sent over plaintext `http://` to a non-loopback host
  (`--api-url http://...` is refused); mirrors the official Inngest CLI.
- Response bodies are capped at 25 MB; user-supplied path segments are
  URL-escaped.

### Changed
- `runs cancel` no longer needs `--env-id`. `events send --async` (a no-op)
  was removed. `Environment` output no longer includes `slug` /
  `isAutoArchiveEnabled` (not exposed by the API); it gains `isArchived`.
- `FunctionRun` JSON: `output` is embedded JSON instead of an encoded string;
  adds `eventIDs`, `durationMs`, `appID`. Trace spans use the v2 field names
  (`id`, `stepId`, `durationMs`, `children`).
- The dev server v1.17 ignores the runs `status` filter; the CLI filters
  client-side in `--dev` mode so `backlog --dev` and `--status` are correct.

## [0.2.25] - 2026-09-09

### Security
- Bumped the `go` directive from 1.26.1 to 1.26.8, clearing 13 standard
  library vulnerabilities reported by `govulncheck` in `crypto/tls`,
  `crypto/x509` and `net/http`.

### Changed
- Updated `golang.org/x/term` 0.41.0 -> 0.46.0 and `golang.org/x/sys`
  0.42.0 -> 0.48.0.

### Added
- Test coverage for previously untested paths: `truncateBody`, `doEvent`
  header handling and body-read errors, `ListRuns` deduplication and limit
  truncation, the `CancelRun` missing-envID hint, `Save` write failures,
  `validateSigningKey` cloud-format errors, `printEnvDetail` timestamps,
  `printFunctionsTable` status precedence, and metrics truncation flags.
- `pkg/output`, `internal/inngest` and `internal/common/config` are now at
  100% statement coverage.

## [0.2.24] - 2026-05-21

### Fixed
- Release notes extraction in `release.yml` now matches the CHANGELOG
  heading exactly, so tagging `v0.2.2` no longer prefix-matches the
  `[0.2.23]` section and pulls the wrong notes.
- `scripts/release.sh` validates that the release version is semver
  before embedding it in the binary, mirroring `bump-version.sh`.
- `scripts/release.sh` parses the built binary's JSON version output with
  `python3` instead of a fragile `grep`/`sed` pipeline.

### Changed
- CI `test.yml` now runs the integration-tagged test suite
  (`go test -tags integration ./internal/cli/...`), so the version
  injection regression test runs on every push.

## [0.2.23] - 2026-05-21

### Fixed
- Release tooling: the published binary reported `version: "dev"` because
  `scripts/release.sh` and the `Makefile` built `LDFLAGS` with a fragile
  backslash-newline inside a quoted string. The `-X main.version` ldflag is
  now a single-line string, so the real release version is embedded.
- `scripts/release.sh` aborts on an empty or `dev` version and verifies
  version injection by running the freshly built host binary.
- CI `release.yml` adds a "Verify version injection" step that fails the
  job before publishing if the built binary reports a `dev`/mismatched
  version.
- Integration test `TestBinary_Version` now builds with an explicit
  `-ldflags` and asserts the reported version equals the injected value.

## [0.2.22] - 2026-05-21

### Added
- `make fix` (gofmt -w + golangci-lint --fix), `make fmt-check`, and `make hooks` targets
- `lefthook.yml` with opt-in pre-commit (gofmt + go vet) and pre-push test gate
- `.editorconfig` and `AGENTS.md` for consistent editor and agent conventions
- Coverage summary step (`go tool cover -func`) in the CI test workflow

### Changed
- `make check` is now a non-mutating gate (fmt-check + vet + lint)
- `client_test.go` retry tests use `atomic.Int64` typed counters

## [0.2.2] - 2026-05-06

### Fixed
- Release workflow: publish scoped npm packages with `--access public` (was `--access restricted`, which requires a paid npm org plan and caused E402 errors)

> **Historical note:** The `--access public` switch above applied to the 0.2.2 release only.
> The release workflow was changed back to `--access restricted` shortly afterward, and the
> npm org is now on a paid plan — so the scoped `@coastal-programs/*` packages are published
> privately. See `.github/workflows/release.yml` and `.claude/rules/release.md` for the
> current, intended behaviour.

## [0.2.1] - 2026-05-06

### Fixed
- `runs list --status` flag help now shows all-caps status values (`RUNNING,COMPLETED,FAILED,CANCELLED,QUEUED`) matching the Inngest API; was showing mixed-case which caused confusion
- Cancel confirmation prompt prints `Aborted.` when the user declines, not `Cancelled.` (which implied the run was cancelled)

## [0.2.0] - 2026-05-06

This release adds npm distribution so the CLI can be installed via `npm install -g @coastal-programs/inggest`.

### Added
- npm package `@coastal-programs/inggest` with per-platform optional sub-packages (`darwin-arm64`, `darwin-x64`, `linux-x64`, `linux-arm64`, `windows-x64`)
- `bin/inngest.js` wrapper that resolves and execs the correct platform binary
- `scripts/bump-version.sh` for atomic version sync across all 6 `package.json` files
- CI: `release.yml` now publishes all 6 npm packages (`--access restricted`) on tag push

## [Unreleased]

### Added
- Initial Inngest CLI implementation
- Auth commands: login, logout, status
- Dev server commands: status, functions, runs, send, invoke, events
- Cloud commands: functions list/get, runs list/get/cancel/replay/watch, events send/get/list
- Environment commands: list, use, get
- Monitoring commands: health, metrics, backlog
- Config commands: show, get, set, path
- JSON, text, and table output formats
- Support for Inngest Cloud and local dev server
