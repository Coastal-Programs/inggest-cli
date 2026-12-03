# Inngest CLI — Architecture

## Overview

Inngest CLI is a command-line tool for monitoring, debugging, and managing Inngest functions. It communicates with both the Inngest Cloud API and the local dev server, returning structured output (JSON, text, or table) suitable for AI agents, shell scripts, and CI/CD pipelines.

---

## Project Structure

```
inngest-cli/
│
├── cmd/inngest/
│   └── main.go                  # Entry point. Injects version via ldflags.
│
├── internal/
│   ├── cli/
│   │   ├── root.go              # Root command: global flags, -o/--fields validation,
│   │   │                        # usage-error wrapping, error printing + exit codes
│   │   ├── clierr/clierr.go     # Exit-code table; Usage/Conflict/CheckFailed wrappers; ExitCode(err)
│   │   └── commands/
│   │       ├── helpers.go       # client factory, list printing, input/time parsing, confirm/--dry-run
│   │       ├── auth.go          # auth login/logout/status
│   │       ├── functions.go     # functions list/get/config/invoke/pause/resume/replay/cancel-runs
│   │       ├── runs.go          # runs list/get/wait/trace/cancel/replay/watch/jobs/score
│   │       ├── events.go        # events send/send-batch/get/list/types
│   │       ├── cancellations.go # cancellations list/delete, signals send (REST v1)
│   │       ├── apps.go          # apps list/get/sync/syncs
│   │       ├── env.go           # env list/get/use/create/archive/unarchive
│   │       ├── account.go       # account get/usage
│   │       ├── keys.go          # keys list
│   │       ├── webhooks.go      # webhooks list/create/update
│   │       ├── insights.go      # insights tables/query/ask
│   │       ├── sessions.go      # sessions keys/list/runs, experiments list/get
│   │       ├── metrics.go       # health/metrics/backlog
│   │       ├── dev.go           # dev status/functions/runs/send/invoke/events
│   │       ├── api.go           # api — raw REST passthrough
│   │       ├── commands.go      # commands — JSON command/flag tree
│   │       ├── config.go        # config show/get/set/path
│   │       └── version.go       # version
│   │
│   ├── inngest/
│   │   ├── client.go            # HTTP core: auth, retries, plaintext guard, event host
│   │   ├── restv2.go            # v2 envelope/error decoding (APIError incl. Data), pagination helpers
│   │   ├── rest.go              # v1 requests (signing key only)
│   │   ├── runs.go / functions.go / apps.go / environments.go / events.go
│   │   ├── account.go           # account, usage, keys, webhooks
│   │   ├── insights.go / sessions.go / cancellations.go
│   │   ├── devserver.go         # GET /dev probe
│   │   ├── raw.go               # RawRequest for `inngest api`
│   │   └── types.go             # v2-shaped types (camelCase JSON)
│   │
│   └── common/
│       └── config/
│           └── config.go        # Config load/save, env var fallbacks, Path()
│
├── pkg/
│   └── output/
│       └── output.go            # JSON / text / table, list envelope, --fields, errors, NDJSON
│
├── bin/inngest.js               # npm shim: runs the platform binary, forwards signals
└── scripts/
    └── release.sh               # Cross-platform release build
```

---

## API Client Architecture

| Mode | Auth Mechanism | Used For |
|------|---------------|----------|
| API key | `Authorization: Bearer <key>` (sent as-is) | REST API v2 — recommended for CLI, CI and agents |
| Signing key | `Authorization: Bearer <sha256 of key bytes>` | REST API v2 and v1 (hashed per the SDK convention; the raw key never leaves the machine) |
| Event key | In the Event API URL path | Event API (`{host}/e/<key>`); optional for single events — `POST /v2/events` works without it |
| No auth | None | Local dev server (never sent credentials) |

Credentials are only attached to `https://` requests or loopback hosts. A 401 is
retried once with the fallback signing key.

### REST v2, v1, the Event API and the dev server

- **REST v2** (`api.inngest.com/v2/`, [OpenAPI](https://api-docs.inngest.com/api-specs/v2.json)) — runs, traces, cancel/rerun, scores, apps and syncs, functions (get, invoke, pause/resume, replays, cancellations), events (list/get/runs), envs, account, keys, webhooks, Insights, sessions, experiments. Responses are `{data, page{cursor,hasMore}, metadata}`; errors `{errors:[{code,message}], data?}` become `*APIError` (keeping `data`, e.g. the earlier run of a 409 invoke). Unknown query params or body fields are a 400, so request shapes match the spec exactly; routes that take no body (pause/resume) send none.
- **REST v1** (`api.inngest.com/v1/`) — run jobs, bulk cancellation list/delete, signals. API keys are rejected here, so v1 calls require a signing key.
- **Event API** (`INNGEST_EVENT_API_BASE_URL` > config `event_api_base_url` > custom `--api-url` > `https://inn.gs`) — sends carry an `x-inngest-event-id-seed` header so retried sends are deduplicated.
- **Dev Server** (`localhost:8288`, v1.50.0+) — the same v2 API under `/api/v2`, v1 under `/v1`, the Event API under `/e/`, and `GET /dev`. In dev the app ID is the app name. A route-level 404 (no error code) means an older server and becomes an upgrade hint.

### Retries

| Failure | GET | Other methods | Event API |
|---------|-----|---------------|-----------|
| 429 | retried (Retry-After, capped at 30s and bounded by the context) | retried | retried |
| 5xx / network error | retried | not retried | retried (seeded) |

When 429 retries run out the client returns `APIError{429, rate_limited}` (exit 7).

---

## Exit codes and errors

`internal/cli/clierr` owns the exit-code table (0 ok, 1 error, 2 interrupted,
3 usage, 4 auth, 5 not found, 6 conflict, 7 rate limited, 8 network/timeout,
9 check failed). `ExitCode(ctx, err)` maps `*APIError` statuses, network and
timeout errors, context cancellation and explicit `clierr.Usage`/`Conflict`/
`CheckFailed` wrappers. `root.go` turns cobra's flag/argument/required-flag errors
into usage errors and prints every error once to stderr as
`{"error":{"message","code","status","exitCode"}}` (or `Error: …` in text mode).

---

## Config System

Config file: OS config dir — `~/.config/inngest/cli.json` (Linux), `~/Library/Application Support/inngest/cli.json` (macOS) — 0600 permissions.
`INNGEST_CLI_CONFIG` overrides it (absolute `.json` path; anything else is an error).

### Environment Variable Fallbacks

| Config Key | Env Var | Description |
|-----------|---------|-------------|
| `api_key` | `INNGEST_API_KEY` | API key for the REST API |
| `signing_key` | `INNGEST_SIGNING_KEY` | Signing key (REST v2 and v1) |
| `signing_key_fallback` | `INNGEST_SIGNING_KEY_FALLBACK` | Tried on 401 during key rotation |
| `event_key` | `INNGEST_EVENT_KEY` | Event key for the Event API |
| `event_api_base_url` | `INNGEST_EVENT_API_BASE_URL` | Event API host |
| _(file path)_ | `INNGEST_CLI_CONFIG` | Override config file location |

Environment variables take precedence over config file values.

---

## Output System

`pkg/output` normalises every value through `encoding/json` into ordered generic
JSON, so all three formats use the same camelCase keys and `--fields` applies to
each of them.

| Format | Description | Use Case |
|--------|-------------|----------|
| `json` | Structured JSON (default); lists are `{"data": [...], "page": {...}}` | Piping to `jq`, AI agents, scripts |
| `text` | `key: value` lines, nested values as compact JSON | Quick terminal inspection |
| `table` | Columns with headers | Dashboard-style viewing |

Commands call `output.Print` / `output.PrintList` (or the `printList` helper) and
never hard-code a format; `runs watch` uses `output.PrintLine` for NDJSON.

---

## Technology Stack

| Layer | Technology | Why |
|-------|-----------|-----|
| Language | Go 1.27 | Fast binary, easy cross-compilation, strong stdlib |
| CLI framework | Cobra v1.10.2 | Standard Go CLI framework, subcommand support |
| Output format | JSON (default) | Machine-readable for AI agent consumption |
| Config | `os.UserConfigDir()/inngest/cli.json` | Standard per-OS location, 0600 permissions |
| Build injection | Go ldflags | Embeds version at compile time |
