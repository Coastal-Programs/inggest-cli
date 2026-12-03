---
paths:
  - "**/*.go"
---

# Go Conventions

## Errors
- Wrap with `fmt.Errorf("context: %w", err)` — never discard or swallow errors
- Commands return errors; `root.go` prints them once to stderr and maps them to exit codes
- Bad flags/arguments/input: return `clierr.Usage(...)`/`clierr.Usagef(...)` (exit 3)
- A failed check or a waited-on run that did not complete: `clierr.CheckFailed` (exit 9)
- Keep `*inngest.APIError` in the chain (`%w`) so 401/403/404/409/429 map to exits 4/5/6/7

## HTTP
- Always set an explicit timeout — never use `http.DefaultClient` bare
- Inngest API layer uses the shared transport in `internal/inngest/client.go`
- Only GETs (and seeded Event API sends) are retried on 5xx/network errors; never add retries to mutations

## URLs
- Query params: always `url.Values{}` and `.Encode()` — never string concatenation
- Path segments: `url.PathEscape(id)` for any user-supplied ID in a URL path (`escapePath` for `**` route params)

## Output
- Lists: `printList(items, page, tableRows)` → `{"data": [...], "page": {...}}`; single objects: `output.Print(obj, outFormat())`
- JSON keys are camelCase; never hard-code a format inside a command
- Never read stdin implicitly — only for `--data-file -` / `--file -`
- Mutating bulk/destructive commands use `addConfirmFlags` + `confirm` + `printDryRun`

## Inngest API
- REST v2 at `api.inngest.com/v2/` — almost everything; unknown params/body fields are a 400, so match the spec exactly (`include=output`, not `includeOutput`)
- REST v1 at `api.inngest.com/v1/` — run jobs, bulk cancellations, signals; signing key only (API keys are rejected)
- Event API at `inn.gs/e/{eventKey}` (host overridable) — sends carry `x-inngest-event-id-seed`
- Dev server at `localhost:8288` (v1.50.0+) — same v2 API under `/api/v2`; no credentials are ever sent; app ID = app name
- Reference: `proto/api/v2/service.proto` in inngest/inngest and https://api-docs.inngest.com/api-specs/v2.json

## Adding a New Command
1. `internal/inngest/<resource>.go` — API client methods (or add to `client.go`)
2. `internal/cli/commands/<resource>.go` — Cobra command(s)
3. Register in `internal/cli/root.go`
4. Add to Commands section of `README.md`
5. Add `[Unreleased]` entry to `CHANGELOG.md`
