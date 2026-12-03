# Inngest CLI

Go CLI for the Inngest platform. Monitor, debug, and manage Inngest functions from the terminal.
Built for AI agents, shell scripts, and CI/CD pipelines.

- **Module:** `github.com/Coastal-Programs/inggest-cli`
- **Binary:** `inngest`
- **Config:** OS config dir (`~/.config/inngest/cli.json` on Linux, `~/Library/Application Support/inngest/cli.json` on macOS); `inngest config path` prints it
- **External deps:** `github.com/spf13/cobra v1.10.2`, `golang.org/x/term` — prefer stdlib for everything else

## Commands

```bash
make build      # → ./build/inngest
make install    # → $GOPATH/bin
make check      # fmt-check + vet + lint — run before every commit
make fix        # gofmt -w + golangci-lint --fix (mutating auto-fixer)
make clean      # remove build/dist artifacts
```

```bash
./build/inngest auth status
./build/inngest functions list
./build/inngest runs list --status COMPLETED --since 1h
./build/inngest commands             # full command/flag tree as JSON
./build/inngest events send test/user.signup --data '{"userId": "123"}'
./build/inngest dev status
```

## Structure

```
cmd/inngest/main.go                  # entry point, ldflags: version
internal/cli/root.go                 # root Cobra command, global flags, error printing + exit codes
internal/cli/clierr/                 # exit-code table and usage/conflict/check-failed wrappers
internal/cli/commands/               # one file per command group; shared helpers in helpers.go
internal/inngest/                    # Inngest API client (REST v2 + v1 + Event API; dev server via /api/v2)
internal/common/config/config.go     # config load/save, env var fallbacks
pkg/output/output.go                 # JSON / text / table formatter
scripts/release.sh                   # cross-platform release builder
```

## Detailed Rules

@.claude/rules/go.md
@.claude/rules/security.md
@.claude/rules/release.md

## Environment

- Platform: darwin
