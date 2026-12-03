# Plan: fix verified bugs, make output agent-safe, add the missing Inngest API features

## Goal
Fix every bug from the investigation, make output and exit codes consistent (a breaking change the user approved), and add the missing v2 features. The user picked every group: run/function control, envs/apps/keys/webhooks, Insights, debugging extras, and sessions/experiments/scores. Every request shape below was checked against Inngest's own code. Local snapshots in `~/.opensrc`: `inngest/inngest` v1.53.0 and main, which already includes v1.54.0 (`proto/api/v2/service.proto`, `pkg/api/v2/*.go`, `cmd/apiv2cli/cmd.go`), and `inngestgo` main. I also checked the published spec at https://api-docs.inngest.com/api-specs/v2.json and v1.yaml.

## Verified API facts that drive the design
- **Unknown query params or body fields get a 400. So does any body on a route that takes none.**
  - Pause/resume must send **no body**.
  - Cancel and rerun take `{}`.
- **`include=output` replaces `includeOutput`**, which is deprecated. Trace input/output only come back with `include=output`.
- **Event runs:** at most 40 per page. We send 100, so every Cloud `events get` gets a 400.
- **Runs filters:**
  - `functionId` needs `appId`, otherwise 400. Both IDs are SDK IDs, not UUIDs.
  - Statuses add SKIPPED and PAUSED. SKIPPED is final.
  - New params: `query` (CEL), `isDeferred`, `include=deferredFrom`.
- **Rerun** body: `{"fromStep":{"stepId","input":[...]}}`. `--input` must be a JSON array; `--input` without `--from-step` is an error (same as the official CLI).
- **Cancel** can return 409 `run_already_cancelled` or `run_already_ended`.
- **Some 4xx responses carry a `data` body we currently throw away:**
  - A 409 on invoke has the earlier run's `data.runId`.
  - A 422 on sync has the sync result.
- **v2 events:**
  - `GET /v2/events`: `from`/`until` default to the last hour; repeat `name` for up to 20 names; `include=payload`; `limit` up to 50, or 5 with payload.
  - `GET /v2/events/{id}` uses the same ULID as v1.
  - Event fields: `id, name, receivedAt, occurredAt, idempotencyKey, version, source, payload`.
  - API keys work on v2 only, so the v1 endpoints (signals, run jobs, cancellation list/delete) need a signing key.
- **Event API:**
  - A batch is a JSON array, up to 5,000 events / 3 MiB.
  - The SDK seed header is `x-inngest-event-id-seed: <unixMillis>,<base64(10 random bytes)>`.
  - Host resolution in inngestgo: `INNGEST_EVENT_API_BASE_URL`, then `INNGEST_BASE_URL`, then `https://inn.gs`.
- **Dev server ≥ v1.50.0** serves all of `/api/v2` (runs, apps, functions, invoke, pause, events, cancellations, replays) and ignores auth.
  - In dev, the app ID is the app name and the function ID is the slug.
  - These return 501 in dev: app sync, sync history, env create/patch, webhooks, schemas, insights query, account usage.
  - GraphQL is turned off under `inngest dev --no-ui`.
- **Other shapes:**
  - App SDK fields exist only under `latestSync`.
  - An env with an empty `type` is PRODUCTION.
  - Keys come back as unmasked secrets.
  - Webhooks live at `/v2/webhooks`; update is `POST /v2/webhooks/{id}`.
  - Insights returns `{columns, rows[{values}], diagnostics, info}`.
  - Sessions, experiments and scores follow `service.proto` lines 3205-3316 and 4371-5072. The scores request body is a bare array of at most 100 items.

## Design decisions (breaking; ship as one release)
- **Output contract**
  - Lists: `{"data":[...],"page":{"cursor":"…","hasMore":bool}}`.
  - Single objects: printed bare.
  - All keys camelCase. FunctionRun keys become `functionId`, `appId`, `eventIds`, `batchId`. Events use the v2 shape.
  - Result renames:
    - `events send` → `{name, ids}`
    - `invoke` → `{runId}`
    - `replay` → `{originalRunId, runId}`
    - `auth status`, `auth login`, `env use` → camelCase keys
  - `metrics` rates and percentiles become numbers (`successRate`, `p50Ms`, …).
  - An unknown `-o` value is a usage error.
- **Errors** go to stderr as `{"error":{"message","code","status","exitCode"}}`. With `-o text` it's a single `Error: …` line.
- **Exit codes**

  | Code | Meaning |
  |---|---|
  | 0 | ok |
  | 1 | error |
  | 2 | interrupted |
  | 3 | usage |
  | 4 | auth |
  | 5 | not found |
  | 6 | conflict (409) |
  | 7 | rate limited |
  | 8 | network or timeout |
  | 9 | check failed (health/status failed, or a `--wait` run ended not COMPLETED) |

- **`--dev` moves fully to REST v2** at `{dev}/api/v2`, and `devgraphql.go` is deleted.
  - The minimum dev server becomes v1.50.0.
  - A route-level 404 (no error code) in dev mode gets the hint "upgrade: npx inngest-cli@latest dev".
  - Dev mode never sends credentials.
- **Stdin is read only with `--data-file -`.** Implicit stdin reads hang agent harnesses.
- **Retries:**
  - 5xx and network errors retry only for GET, and for Event API sends that carry the seed header.
  - Retry-After is capped at 30s and bounded by the context.
  - When 429 retries run out, return `APIError{429, rate_limited}`.
- **Global `--fields a,b`** projects the JSON/text output of each item.
- **New `inngest commands`** prints the command and flag tree as JSON.
- **Out of scope**, to be noted in the final reply:
  - the binary name clash with Inngest's official CLI
  - `--jq`
  - an update check
  - npm provenance and signed checksums
  - builds, deploys and sandboxes
  - a version bump. The CHANGELOG gets an `[Unreleased]` entry; `.claude/rules/release.md` calls a breaking output change a MAJOR bump.

## Files
- **Core:**
  - `internal/cli/root.go` (exit codes, error printing, `--fields`, `-o` validation, usage-error wrapping, register commands)
  - new `internal/cli/clierr/clierr.go` (Usage, CheckFailed, Conflict wrappers + `ExitCode(err)`)
  - `pkg/output/output.go` (List envelope, nested values, fields, NDJSON line)
  - `internal/inngest/client.go`, `restv2.go` (APIError.Data, `v2Patch`, no-body POST, retries, event host, seed, v1-needs-signing-key guard)
  - `rest.go` (v1 POST/DELETE)
- **Existing features:** `internal/inngest/{runs,events,functions,apps,environments,devserver,types}.go`; delete `devgraphql.go`.
- **Existing commands:** `internal/cli/commands/{runs,events,functions,apps,env,auth,config,dev,metrics,api}.go`; `internal/common/config/config.go` (Path(), invalid `INNGEST_CLI_CONFIG` is an error, `event_api_base_url`).
- **New client files:** `internal/inngest/{account,keys,webhooks,insights,sessions,experiments,signals,cancellations}.go`.
- **New command files:** `internal/cli/commands/{account,keys,webhooks,insights,sessions,experiments,signals,cancellations,commands}.go`.
- **Tests:** the matching `_test.go` files, plus `testhelpers_test.go` (move the dev mocks from `/v0/gql` to `/api/v2`).
- **Packaging/docs:**
  - `bin/inngest.js`
  - `package.json` (engines `>=22`)
  - `scripts/release.sh` (anchored semver regex)
  - `.github/workflows/release.yml` (vet+test gate; extract the verify archive into a temp dir so LICENSE/notices aren't uploaded loose)
  - `README.md`, `ARCHITECTURE.md`, `CLAUDE.md`, `AGENTS.md`, `.claude/rules/go.md`, `CHANGELOG.md`

## New and changed commands
- **runs**
  - `list`: `--query`, `--deferred true|false`, `--all`; `--function` requires `--app`; statuses include SKIPPED and PAUSED.
  - `replay`: `--from-step`, `--input`.
  - `cancel`: `--yes` (alias `--force`); fails non-interactively without it; 409 exits 6.
  - `get` / `wait <id...>` (new): `--wait-timeout` defaults to 10m.
  - `watch`: NDJSON in json mode; `--app`; interval ≥500ms; stops on auth errors; queries queuedAt/startedAt/endedAt windows so status changes show up.
  - `jobs <id>`: v1.
  - `score <id>`: `--name --value [--step] [--experiment --variant]` or `--file`.
- **functions**
  - `get --app` (direct GET; also accepts an app-prefixed slug).
  - `pause` / `resume <fn...> --app`: one ID uses the single endpoint, several use the bulk endpoint, with per-item errors.
  - `replay <fn> --app --since --until --status --name`.
  - `cancel-runs <fn> --app --since --until --if --name`.
  - Confirmation, `--yes` and `--dry-run` on every mutating command.
  - `config` shows singleton, cancellations, failureHandler and isPlanLimit.
- **cancellations** `list|delete <id>` (v1).
- **signals** `send <signal> --data`.
- **events**
  - `list` uses v2: `--name` (CSV, up to 20), `--since`/`--until`, `--payload`, `--limit` (1–50, or 5 with payload), `--after`, `--all`.
  - `get` uses v2 with payload, plus runs (limit 40, `include=output`).
  - `send`: `--ts`, `--event-version`, object-only data.
  - `send-batch --file`.
  - `types` in dev derives names from v2 events.
- **apps**: SDK info read from `latestSync`; `syncs <app> [sync-id]`; a 422 sync prints the result and exits 1 with the error.
- **env**: `create <name> [--id]`, `archive` / `unarchive <name-or-id>`. `use` checks the env exists when a credential is set.
- **keys** `list --type event|signing`, masked unless `--reveal`.
- **webhooks** `list | create --name --transform-file [--response-file --events --filter] | update <id>`.
- **account** `get | usage`.
- **insights** `tables | query <sql>|--file | ask <prompt>`. Table output renders rows; a fatal diagnostic is an error.
- **sessions** `keys [--search] | list <key> | runs <key> <id>`.
- **experiments** `list [--app --function] | get <experiment> --app --function [--variant]`.
- **Status commands:**
  - `health` / `auth status` use `GET /v2/account`. A 403 `insufficient_scope` means the key is valid but lacks that scope.
  - `auth status` exits 4 on a rejected key.
  - `dev status` exits 9 when the server is offline.
  - `backlog` gets `--since` and groups by function ID.

## Risks
- Cloud handlers are closed source. Shapes come from the OSS server and spec, and the endpoints are beta.
  - Decode leniently: string-or-number ints, and missing zero-value fields.
  - Treat any 2xx as success.
- The breaking output change will break existing scripts. The CHANGELOG gets a migration table.
- Dropping GraphQL breaks dev servers older than v1.50.0. The hint error covers that.
- Replays and cancellations aren't idempotent, so they are never retried, need confirmation, and support `--dry-run`.
- Local golangci-lint 2.9.0 can't parse Go 1.27, so lint runs through `go run …golangci-lint@v2.15.0`.
- No live Cloud or dev-server calls are possible here. If a local dev server happens to be running, I'll smoke-test against it.

## Verification
- `go build ./... && go vet ./... && test -z "$(gofmt -l .)"`
- `go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run`
- `go test -race ./...` and `go test -tags integration -race ./internal/cli/...`
- `go test -cover ./...`: new code is covered; no package drops below 95%.
- `make build && ./build/inngest commands -o json`, `./build/inngest runs list --function x` (expect exit 3), `./build/inngest -o yaml version` (expect exit 3).
- `node --check bin/inngest.js`, `shellcheck scripts/*.sh`

## Steps
1. Add `internal/cli/clierr` (exit-code table, Usage/Conflict/CheckFailed wrappers, `ExitCode` that maps APIError 401/403/404/409/429, net/timeout errors and context cancel), plus its tests.
2. Rework `pkg/output`: list envelope helper, JSON-encoded nested values in text/table cells, `Fields` projection, `PrintError` structured payload with a text variant, NDJSON line printer, plus tests.
3. Update `internal/cli/root.go`: validate `-o`, `--fields`, flag/arg errors become usage errors, the error printer uses clierr exit codes. Update `root_test.go`.
4. Harden `internal/inngest` transport:
   - `APIError.Data` populated from error bodies
   - `v2Patch` and a nil-body POST
   - GET-only 5xx/network retry
   - capped Retry-After, and a 429 APIError when retries run out
   - no credentials in dev mode
   - event host resolution (`INNGEST_EVENT_API_BASE_URL` > config `event_api_base_url` > custom `--api-url` > inn.gs) and the seed header
   - a v1 guard that rejects API-key-only auth with a clear error
   - v1 POST/DELETE helpers
   - a dev-mode 404 upgrade hint
   - a size limit on the `/dev` read, and `eventKeyHash` removed

   Cover all of it with client tests.
5. Move `--dev` onto REST v2: delete `devgraphql.go` and its tests, route `ListRuns`/`GetRun`/trace/cancel/rerun/apps/functions/invoke/event runs through v2 in both modes, and point the test mocks at `/api/v2`.
6. Fix runs in `internal/inngest/runs.go` and `types.go`:
   - send `include=output`, including on the trace
   - add the new statuses and treat SKIPPED as final
   - add `Query`, `IsDeferred` and `deferredFrom`
   - add trace fields `stepType`, `groupKind`, `origin`, `metadata`
   - `RerunRun` takes `fromStep`
   - rename the camelCase JSON keys

   Add tests.
7. Rework `commands/runs.go`:
   - `--function` requires `--app`, and `from < until` is checked
   - `--query`, `--deferred`, `--all`
   - `cancel`: `--yes`, the non-interactive guard, 409 handling
   - `replay`: `--from-step`/`--input`
   - `--wait-timeout`, plus exit 9 when the run didn't complete
   - `runs wait`
   - `watch` rewrite (NDJSON, `--app`, interval guard, stops on auth errors, three time windows)

   Add tests.
8. Add `runs jobs` (v1) and `runs score` (v2, bare-array body), with tests.
9. Rework events in the client and commands:
   - `list` and `get` move to v2 with payload/runs limit 40
   - `send`: `--ts`, `--event-version`, object-only data, Event API error parsing (401 exits 4)
   - `send-batch`
   - dev `types` derived from v2 events
   - stdin only via `--data-file -`

   Add tests.
10. Rework functions:
    - add singleton/cancellations/failureHandler/isPlanLimit to the types
    - `get --app` direct GET and app-prefixed slug matching
    - `invoke`: object-only data, a 409 returns the earlier runId, `--wait` exit codes
    - `pause`/`resume` (single and bulk), `replay`, `cancel-runs`, with confirm/`--yes`/`--dry-run`

    Add tests.
11. Add `cancellations list|delete` and `signals send` (v1, signing key required), with tests.
12. Rework apps and env:
    - SDK info from `latestSync`
    - `apps syncs`
    - a 422 sync result is surfaced
    - `env create|archive|unarchive` through `v2Patch`
    - empty env type means PRODUCTION
    - `env use` checks the env exists

    Add tests.
13. Add `keys list` (masked, `--reveal`), `webhooks list|create|update` and `account get|usage`, with tests.
14. Add `insights tables|query|ask` with table rendering and diagnostics handling, with tests.
15. Add `sessions keys|list|runs` and `experiments list|get`, with tests.
16. Update auth, config, health, metrics, backlog and dev:
    - `/v2/account` checks and exit codes
    - camelCase output
    - config adds `api_key`, `signing_key_fallback`, `event_api_base_url`; correct source labels; `config path` honours `INNGEST_CLI_CONFIG`; an invalid path is an error
    - `auth login` validates `--signing-key` even when `--api-key` is given
    - `metrics`: numeric rates over finished runs, plus queued/skipped counts and `--app` with `--function`
    - `backlog`: `--since`, grouped by function ID
    - `dev runs --limit` limited to 1–100, and `dev status` exits 9 when offline
    - `api -X`: case-insensitive method, JSON body checked

    Update the tests.
17. Add `inngest commands` (JSON command/flag tree) and register every new group in `root.go`, with tests.
18. Packaging:
    - `bin/inngest.js` forwards signals and reports signal exits as 128+n
    - `package.json` engines `>=22`
    - `release.sh` anchored semver regex
    - `release.yml` vet+test gate, and the verify archive extracted into a temp dir
19. Docs:
    - `README.md`: commands, exit codes, output contract, env vars, completion, npm install, minimum dev server
    - `ARCHITECTURE.md`, `CLAUDE.md`, `AGENTS.md`, `.claude/rules/go.md`: the Inngest API section rewritten for v2
    - `CHANGELOG.md` `[Unreleased]`: Added/Fixed/Changed with a migration table
20. Run the verification commands; fix everything until all of them pass.
