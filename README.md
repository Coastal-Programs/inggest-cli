<div align="center">
<pre>
██╗███╗   ██╗███╗   ██╗ ██████╗ ███████╗███████╗████████╗     ██████╗██╗     ██╗
██║████╗  ██║████╗  ██║██╔════╝ ██╔════╝██╔════╝╚══██╔══╝    ██╔════╝██║     ██║
██║██╔██╗ ██║██╔██╗ ██║██║  ███╗█████╗  ███████╗   ██║       ██║     ██║     ██║
██║██║╚██╗██║██║╚██╗██║██║   ██║██╔══╝  ╚════██║   ██║       ██║     ██║     ██║
██║██║ ╚████║██║ ╚████║╚██████╔╝███████╗███████║   ██║       ╚██████╗███████╗██║
╚═╝╚═╝  ╚═══╝╚═╝  ╚═══╝ ╚═════╝ ╚══════╝╚══════╝   ╚═╝        ╚═════╝╚══════╝╚═╝
</pre>

<p align="center">
  <a href="https://go.dev/">
    <img src="https://img.shields.io/badge/go-%3E%3D1.27-00ADD8.svg" alt="Go Version">
  </a>
  <a href="https://github.com/Coastal-Programs/inggest-cli/blob/main/LICENSE">
    <img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="License">
  </a>
</p>
</div>

**IMPORTANT NOTICE:**

This is an independent, unofficial command-line tool for working with Inngest's API.
This project is not affiliated with, endorsed by, or sponsored by Inngest, Inc.
"Inngest" is a registered trademark of Inngest, Inc.

> Inngest CLI for AI Agents & Automation -- a single Go binary, no runtime dependencies.

A command-line interface for monitoring, debugging, and managing [Inngest](https://www.inngest.com) functions from the terminal. Built in Go with Cobra, optimized for AI coding assistants, shell scripts, and CI/CD pipelines.

**Key Features:**
- **Single binary**: zero runtime dependencies, instant startup
- **AI-first design**: JSON by default, one list envelope, structured errors, distinct exit codes, `--fields` projection and a machine-readable command tree (`inngest commands`)
- **Non-interactive**: never reads stdin unless asked (`--data-file -`); destructive commands need `--yes` when there is no terminal
- **Flexible output**: JSON, text, or table formats
- **Cloud + local**: works with Inngest Cloud and the local dev server (v1.50.0+)
- **Debugging**: run traces, waits, reruns from a step, bulk replays and cancellations, Insights SQL, sessions and experiments
- **Near-zero supply chain risk**: 2 direct Go dependencies (cobra, `golang.org/x/term`)

## Quick Start

### Installation

**Option 1: Go install**
```bash
go install github.com/Coastal-Programs/inggest-cli/cmd/inngest@latest
```

Requires Go 1.27+.

**Option 2: npm** (members of the `@coastal-programs` npm org; Node.js 22+)
```bash
npm install -g @coastal-programs/inggest
```

**Option 3: Build from source**
```bash
git clone https://github.com/Coastal-Programs/inggest-cli.git
cd inggest-cli
make build      # → ./build/inngest
make install    # → $GOPATH/bin/inngest
```

The binary is called `inngest`, the same name as Inngest's official CLI. If both
are installed, the one earlier on your `PATH` wins.

### Setup

```bash
# Authenticate with an API key (recommended) or a signing key
inngest auth login --api-key <key>

# Check the credential against the API (exits 4 if it is rejected)
inngest auth status

# List your functions and recent runs
inngest functions list
inngest runs list --since 1h
```

## Output contract

- **Lists** print `{"data": [...], "page": {"cursor": "…", "hasMore": true}}`. Pass
  `page.cursor` back with `--after` for the next page; `--all` follows every page
  where supported.
- **Single objects** print bare. All keys are camelCase (`functionId`, `appId`,
  `eventIds`, `runId`).
- **Errors** go to stderr as one line of JSON,
  `{"error": {"message": "…", "code": "not_found", "status": 404, "exitCode": 5}}`,
  or `Error: …` with `-o text`/`-o table`.
- **`--fields id,status`** keeps only those keys in each item (all formats).
- **`-o text`** prints `key: value` lines; **`-o table`** prints columns. Nested
  values are shown as compact JSON. An unknown `-o` value is a usage error.
- **`runs watch`** prints one JSON object per line (NDJSON) in JSON mode.

```bash
inngest runs list --status FAILED | jq -r '.data[].id'
inngest runs list --fields id,status,functionId -o table
```

## Exit Codes

| Code | Meaning |
|------|---------|
| `0` | Success |
| `1` | Error |
| `2` | Interrupted (Ctrl+C / SIGTERM) |
| `3` | Usage error: bad flags, arguments or input |
| `4` | Required credential missing or rejected by the API (401/403) |
| `5` | Not found (404) |
| `6` | Conflict (409), e.g. the run already ended or was already cancelled |
| `7` | Rate limited after retries (429) |
| `8` | Network failure or timeout (including `--wait-timeout`) |
| `9` | Check failed: `health`/`dev status` failed, or a waited-on run ended in a status other than `COMPLETED` |

A rejected credential never produces an empty result with exit 0.

## Commands

Run `inngest commands` for the full command and flag tree as JSON.

### Authentication

```bash
inngest auth login --api-key <key>      # API key (Settings → API keys)
inngest auth login                      # signing key: prompt or --signing-key
inngest auth status                     # validates against GET /v2/account
inngest auth logout
```

Credential precedence for the API: `INNGEST_API_KEY` > `INNGEST_SIGNING_KEY` >
config `api_key` > config `signing_key`. API keys work with the v2 API only; the
v1 commands (`runs jobs`, `cancellations`, `signals`) need a signing key.

### Functions

| Command | Description |
|---------|-------------|
| `inngest functions list [--app <app>]` | List functions with triggers and status |
| `inngest functions get <fn> [--app <app>]` | Function details; `--app` reads it directly (an app-prefixed slug is accepted) |
| `inngest functions config <fn> [--app <app>]` | Flow control, singleton, cancellation triggers, failure handler |
| `inngest functions invoke <fn> [--data|--data-file] [--idempotency-key] [--wait]` | Invoke and print the run ID; a reused key returns the earlier run with `"duplicate": true` |
| `inngest functions pause <fn>... --app <app>` | Pause one function, or several with per-function results |
| `inngest functions resume <fn>... --app <app>` | Resume functions |
| `inngest functions replay <fn> --app <app> --since <t> [--until --status --name]` | Bulk-replay runs from a time range |
| `inngest functions cancel-runs <fn> --app <app> --since <t> [--until --if --name]` | Bulk-cancel runs from a time range |

Function and app IDs are the SDK IDs. Pause, resume, replay and cancel-runs ask
for confirmation on a terminal, need `--yes` in scripts and support `--dry-run`.

```bash
inngest functions invoke process-order --app shop --data '{"orderId": "abc"}' --wait
inngest functions replay process-order --app shop --since 2h --status FAILED --dry-run
inngest functions pause process-order send-email --app shop --yes
```

### Runs

| Command | Description |
|---------|-------------|
| `inngest runs list` | List runs: `--status`, `--app`, `--function` (needs `--app`), `--since/--until`, `--query` (CEL), `--deferred`, `--order`, `--time-field`, `--output-data`, `--after`, `--all` |
| `inngest runs get <run-id> [--wait] [--wait-timeout 10m]` | Run details, output and trace |
| `inngest runs wait <run-id>...` | Block until runs finish (exit 9 if any did not complete) |
| `inngest runs trace <run-id>` | Step-by-step trace with step input/output |
| `inngest runs cancel <run-id> [--yes] [--dry-run]` | Cancel a run (exit 6 if it already ended) |
| `inngest runs replay <run-id> [--from-step <id> [--input '[...]']] [--yes] [--dry-run]` | Rerun, optionally from a step with new input |
| `inngest runs watch [--app --function --status --interval]` | Stream new runs and status changes |
| `inngest runs jobs <run-id>` | Queue items scheduled for a run (v1) |
| `inngest runs score <run-id> --name <n> --value <v>` | Record a score (or `--file` with up to 100) |

`runs cancel` and `runs replay` prompt on a terminal, need `--yes` in scripts,
and support `--dry-run` without calling the API.

Statuses: `QUEUED`, `RUNNING`, `COMPLETED`, `FAILED`, `CANCELLED`, `SKIPPED`, `PAUSED`.

```bash
inngest runs list --status FAILED,CANCELLED --since 1h --limit 50
inngest runs list --app shop --function process-order --query 'event.data.orderId == "abc"'
inngest runs replay 01HXYZ... --from-step charge-card --input '[{"amount": 100}]' --dry-run
inngest runs get 01HXYZ... --wait || echo "run did not complete"
```

### Events

| Command | Description |
|---------|-------------|
| `inngest events send <name> [--data|--data-file] [--id --ts --event-version]` | Send an event (Event API with an event key, otherwise the REST API) |
| `inngest events send-batch --file <path|->` | Send up to 5 000 events in one request (needs an event key) |
| `inngest events get <event-id>` | Event payload and the runs it triggered |
| `inngest events list` | Events, newest first: `--name` (up to 20), `--since/--until` (default last hour), `--payload`, `--limit`, `--after`, `--all` |
| `inngest events types [--schema]` | Event names seen in the environment |

Event data must be a JSON object. Stdin is only read with `--data-file -`.

```bash
inngest events send app/user.signup --data '{"userId": "123"}'
echo '{"userId": "456"}' | inngest events send app/user.signup --data-file -
inngest events list --name app/user.signup --since 24h --payload --limit 5
```

### Bulk cancellations and signals

| Command | Description |
|---------|-------------|
| `inngest cancellations list` | List bulk cancellations (v1) |
| `inngest cancellations delete <id>` | Delete one (prompts for confirmation; supports `--yes` and `--dry-run`) |
| `inngest signals send <signal> [--data]` | Resume the run waiting on `step.waitForSignal` (exit 5 if none) |

### Apps and environments

| Command | Description |
|---------|-------------|
| `inngest apps list [--archived]` | Apps (SDK info comes from each app's latest sync) |
| `inngest apps get <app-id>` | App details |
| `inngest apps sync <app-id> --url <serve-url>` | Re-sync an app; a failed sync prints the result and exits 1 |
| `inngest apps syncs <app-id> [sync-id]` | Sync history, or one sync |
| `inngest env list` / `env get <name-or-id>` | Environments |
| `inngest env use <name>` | Set the active environment locally. With Cloud credentials and without `--dev`, exit 5 without saving if the list succeeds but has no match; warn on stderr and save if the list is unavailable. |
| `inngest env create <name> [--id]` | Create an environment |
| `inngest env archive <name-or-id> [--yes] [--dry-run]` | Archive an environment; prompts for confirmation |
| `inngest env unarchive <name-or-id> [--yes] [--dry-run]` | Restore an environment without prompting; `--yes` is accepted but not required |

### Account, keys and webhooks

| Command | Description |
|---------|-------------|
| `inngest account get` / `account usage` | Account and billing-period usage |
| `inngest keys list [--type event|signing] [--reveal]` | Event and signing keys (masked unless `--reveal`) |
| `inngest webhooks list` | Webhooks |
| `inngest webhooks create --name <n> --transform-file <f> [--response-file --events --filter allow|deny]` | Create a webhook |
| `inngest webhooks update <id> [--name] [--transform-file] [--yes] [--dry-run]` | Update a webhook; prompts on a terminal and needs `--yes` in scripts |

### Insights, sessions and experiments

| Command | Description |
|---------|-------------|
| `inngest insights tables` | Queryable tables and columns |
| `inngest insights query "<sql>"` / `--file` | Run Insights SQL; text/table output renders the rows |
| `inngest insights ask "<question>"` | Generate SQL from plain language |
| `inngest sessions keys` / `sessions list <key>` / `sessions runs <key> <id>` | Runs grouped by session |
| `inngest experiments list [--app --function]` | Experiments |
| `inngest experiments get <id> --app <app> --function <fn> [--variant]` | Per-variant metrics |

### Monitoring

| Command | Description |
|---------|-------------|
| `inngest health` | Credential, event key, API and dev server checks (exit 9 on failure) |
| `inngest metrics [--since --app --function --status]` | Counts per status, success/failure rates (percent of finished runs) and `p50Ms`/`p90Ms`/`p99Ms` |
| `inngest backlog [--since --app --function]` | Queued and running runs per function |

### Dev server

Requires the Inngest dev server **v1.50.0 or later** (`npx inngest-cli@latest dev`).
Older servers lack `/api/v2`; the CLI then reports an upgrade hint. No credentials
are ever sent to the dev server.

| Command | Description |
|---------|-------------|
| `inngest dev status` | Is the dev server running? (exit 9 when it is not) |
| `inngest dev functions` / `dev runs` / `dev events` | Functions, runs and events |
| `inngest dev send <event-name>` | Send an event |
| `inngest dev invoke <function> [--app <app-name>]` | Invoke a function |

Use the global `--dev` flag to target the dev server (e.g. `inngest runs get <id> --dev`).
In dev mode, the app ID is the app name. Some commands behave differently:

- `webhooks list`, `webhooks create`, `webhooks update`, `cancellations list`, and
  `cancellations delete` require Inngest Cloud. With `--dev`, they exit 3 without
  making a request.
- `apps sync`, `apps syncs`, `env create`, `env archive`, `env unarchive`,
  `experiments`, and `insights ask` return HTTP 501. `account usage` is also unavailable.
- `sessions` subcommands and `insights query` return HTTP 501 unless the dev
  server was started with `--duckdb`. `insights tables` works without it.
- `keys list` returns an empty list. `events types --schema` lists event types
  from the last week of events without their inferred schemas.
- `signals send` works in dev mode and exits 5 if no run is waiting for the signal.

### Raw API access

`inngest api` calls any endpoint of the [Inngest REST API](https://api-docs.inngest.com) with your credentials:

```bash
inngest api /v2/runs?limit=5
inngest api /v2/runs/<run-id>/cancel -X post --body '{}'
```

### Config

| Command | Description |
|---------|-------------|
| `inngest config show` | All values with their source (`env (VAR)`, `config` or `default`) |
| `inngest config get <key> [--raw]` | One value |
| `inngest config set <key> <value>` | Set a value |
| `inngest config path` | The config file in use (honours `INNGEST_CLI_CONFIG`) |

Keys: `api_key`, `signing_key`, `signing_key_fallback`, `event_key`, `active_env`,
`api_base_url`, `dev_server_url`, `event_api_base_url`.

## Global Flags

| Flag | Default | Description |
|------|---------|-------------|
| `--env`, `-e` | `production` | Target environment by name or ID |
| `--output`, `-o` | `json` | Output format: `json`, `text`, `table` |
| `--fields` | | Keep only these comma-separated keys in each output item |
| `--dev` | `false` | Route requests to the local dev server |
| `--api-url` | | Override API base URL (self-hosted; credentials are only sent over `https://` or to localhost) |
| `--dev-url` | | Override dev server URL |
| `--timeout` | `30s` | Per-request timeout |

GET requests are retried on 5xx and network errors; 429s are retried for every
request, honouring `Retry-After` (capped at 30s). Mutations are never retried.

## Configuration

Config is stored in the OS config directory (0600 permissions): `~/.config/inngest/cli.json` on Linux,
`~/Library/Application Support/inngest/cli.json` on macOS, `%AppData%\inngest\cli.json` on Windows.
`inngest config path` prints the resolved location.

### Environment Variables

| Variable | Description |
|----------|-------------|
| `INNGEST_API_KEY` | API key for the REST API (recommended) |
| `INNGEST_SIGNING_KEY` | Signing key (REST API; required for v1 commands) |
| `INNGEST_SIGNING_KEY_FALLBACK` | Fallback signing key, tried on 401 during key rotation |
| `INNGEST_EVENT_KEY` | Event key for the Event API |
| `INNGEST_EVENT_API_BASE_URL` | Event API host (default `https://inn.gs`; a custom `--api-url` is used otherwise) |
| `INNGEST_CLI_CONFIG` | Config file path: an absolute path ending in `.json` (anything else is an error) |

Environment variables take precedence over config file values.

### Shell completion

```bash
inngest completion zsh > "${fpath[1]}/_inngest"      # zsh
inngest completion bash > /etc/bash_completion.d/inngest
inngest completion fish > ~/.config/fish/completions/inngest.fish
```

## Architecture

Built in Go with a focus on simplicity, reliability, and minimal dependencies.

- **CLI framework**: [Cobra](https://github.com/spf13/cobra) for command parsing and flag handling
- **HTTP client**: Raw `net/http` — no SDK dependency
- **API**: Inngest [REST API v2](https://api-docs.inngest.com) for nearly everything (the dev server serves the same API under `/api/v2`), v1 for run jobs, bulk cancellations and signals, and the Event API for sending events
- **Config**: Environment variables + JSON config file
- **Output**: JSON / text / table via `pkg/output`
- **Dependencies**: 2 direct Go modules (cobra, `golang.org/x/term`) — 5 in `go.mod` including indirect, near-zero supply chain risk

## Contributing

```bash
make check      # fmt-check + vet + lint — non-mutating, run before every commit
make fmt-check  # verify formatting without modifying files
make fmt        # auto-format Go source files
make fix        # auto-fix formatting + lint issues
make test       # run all tests with race detector
make build      # build binary to ./build/inngest
make hooks      # install git hooks via lefthook (opt-in)
```

Git hooks are managed with [lefthook](https://lefthook.dev) and are **opt-in**.
Run `make hooks` (after installing lefthook) to enable a `pre-commit` gate
(`gofmt` + `go vet`) and a `pre-push` test run.

See [CONTRIBUTING.md](CONTRIBUTING.md) for setup, code style, testing
requirements and the pull request process.

## Security

Found a vulnerability? Please do **not** open a public issue — see
[SECURITY.md](SECURITY.md) for how to report it privately, and for how the CLI
stores and redacts your credentials.

## License

[MIT](LICENSE)
