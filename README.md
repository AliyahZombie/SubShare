# SubShare

[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](LICENSE)
[![LinuxDO Community](https://img.shields.io/badge/LinuxDO-Community-FFB003?style=flat-square&labelColor=1C1C1C)](https://linux.do)

English | [简体中文](README.zh-CN.md)

SubShare has a Go server with a React administration console and two independently installable clients. The CLI and Desktop share the Go library in `internal/core`. Each executable calls the library in process. The desktop application embeds its own web UI and runs without the CLI, a daemon or a local HTTP control port.

**[中文 README](README.zh-CN.md)** · **[客户端使用与技术栈指南 (中文)](docs/CLIENTS.md)** · [Server API](docs/API.md) · [Gateway](docs/GATEWAY.md) · [Billing](docs/BILLING.md) · [Telemetry](docs/TELEMETRY.md) · [Web Console](docs/FRONTEND_STATUS.md) · [Dependencies](docs/DEPENDENCIES.md)

## Clients

| Program | Entry point | Interface | Build |
| --- | --- | --- | --- |
| CLI / TUI | `cmd/subshare` | Go, Cobra, Bubble Tea v2, Bubbles v2, Huh v2, Lip Gloss v2 | `go build -o dist/cli/subshare ./cmd/subshare` |
| Desktop | `cmd/subshare-desktop` | Wails v3, React 19, TypeScript, shadcn/ui, Tailwind CSS 4 | `wails3 task desktop` |

The CLI needs Go 1.27.5 to build. Desktop builds also use Wails CLI 3.1.0, Bun 1.4.5, Node 24 and the native webview development libraries listed in the [build guide](docs/CLIENTS.md#本地构建). Run `wails3 task check` to check client dependencies, tests, Go vet, TypeScript and lint. Run `wails3 task package` to create a desktop archive in `dist/packages`.

Create a SubShare API key from the [API Keys panel](web/src/panels/ApiKeysPanel.tsx) at `/ui/`. In Desktop, enter the server name, server URL and API key on the overview page. In the CLI, enter the key at the hidden prompt.

```sh
subshare login --server https://gateway.example --name work
subshare profile list
subshare status --json
subshare balance
subshare requests --json
subshare billing
subshare models
subshare apps --json
subshare --app agy config get
subshare use local
subshare tui
```

### Interactive TUI (`subshare tui`)

Run `subshare tui` in an interactive terminal (minimum 64×18, recommended 120×38) to open the full-screen terminal dashboard styled after Desktop's dark theme (respects `--no-color` and `NO_COLOR`):

- **Pages (`1`–`7`, `Tab` / `←` `→`)**: Overview, Usage (7/30-day exact net spend & model distribution), Requests (search, state filter, bill/token detail, cancel), Billing (wallet breakdown, ledger search & pagination), Servers (add, re-verify edit, select, remove), Environment & Diagnostics (CLI path & candidate detection, `agy` Shell Shim & shell RC management, allowlisted diagnostic JSON export, legacy & interrupted session recovery), and Models (advertised catalog & pool availability).
- **Controls**: Mouse click & scroll wheel, full cursor editing and paste in forms (`Tab` to switch fields, `Ctrl+U` to clear, `Esc` to dismiss, masked API keys), `r` to refresh, `q` to quit. Native CLI execution accepts optional arguments and pauses before returning to the dashboard.
- **Scripting**: Non-interactive and piped workflows continue to use the subcommands above with `--json --non-interactive`.

Both clients share the saved server list in `~/.subshare/profiles-v2.json` and use the OS keyring for keys. Each remembers its own selection. `subshare use local` only deselects the CLI account. `subshare logout` removes the CLI's current server and its saved key from both clients.

SubShare account operations use the selected server. When a server is selected, the native CLI and Antigravity launcher prepare a temporary local profile and forward supported requests through that server. Multiple CLI and TUI sessions can run concurrently without a single-instance restriction; temporary native profile swaps are reference-counted with OS-enforced per-session locks and restored once the final active session exits. Local mode uses the application's own sign-in. A running session stays pinned to the server chosen at launch. Sign in to each SubShare server once to make it available to both clients.

The [local application registry](docs/CLIENTS.md#扩展本地应用) currently includes Antigravity (`agy`). Use `subshare apps` to list supported applications, `subshare --app agy run` for its CLI and `subshare --app agy run-app` for its graphical application. Desktop shows an application selector when multiple graphical adapters are registered. Application paths and running state are isolated by ID.

## Server and administration console

The Go server supports PostgreSQL and SQLite, API keys, an append-only wallet ledger, price snapshots and recoverable billing. The embedded administration console at `/ui/` is built with React 19, TypeScript, Tailwind CSS 4 and shadcn/ui. The server build targets Linux. Server deployment, client packaging and the web console have independent entry points. Go versions and checksums are pinned in `go.mod` and `go.sum`. This project is licensed under the [MIT License](LICENSE).

```sh
go mod verify
go build -o dist/subshare-server ./cmd/subshare-server
```

The React bundle is tracked in `internal/web/dist` and embedded into the server.
After frontend edits, run `cd web && bun install --frozen-lockfile && npm run build`
(TypeScript and Vite), commit the rebuilt assets, then rebuild the Go binary.
The server serves only this frontend at `/ui/`; no Node runtime is needed.

For a local SQLite instance, use a private working directory and terminal bootstrap. The password is hidden; it may instead be supplied as a single line on stdin from a secure secret source. It is never accepted via a command flag or environment variable.

```sh
umask 077
mkdir -p .runtime
# Generate an installation AES-256 keyring (mode 0600) to enable credentials and gateway forwarding
KEY_B64=$(openssl rand -base64 32)
printf '{"active":"k1","keys":{"k1":"%s"}}\n' "$KEY_B64" > .runtime/credential-keyring.json
chmod 600 .runtime/credential-keyring.json

export SUBSHARE_DB_DRIVER=sqlite
export SUBSHARE_DB_DSN="$PWD/.runtime/subshare.db"
export SUBSHARE_ORIGIN=http://127.0.0.1:8080
export SUBSHARE_SECURE_COOKIES=false  # loopback HTTP development only
export SUBSHARE_REGISTRATION=true    # default false
export SUBSHARE_CREDENTIAL_KEY_FILE="$PWD/.runtime/credential-keyring.json"
./dist/subshare-server migrate
./dist/subshare-server bootstrap --username root
./dist/subshare-server serve
```

For PostgreSQL, set `SUBSHARE_DB_DRIVER=postgres` and `SUBSHARE_DB_DSN` from a protected file or secret manager, then run the same migrate/bootstrap/serve sequence. Do not put a password-bearing DSN in shell history or logs. Create a dedicated DB/role with schema migration privileges. Server startup requires a matching migrated schema and currency; it does not migrate automatically. PostgreSQL migrations take an advisory lock; SQLite uses WAL, foreign keys, busy timeout and immediate write transactions. SQLite supports a single service process, not distributed deployment. All auth/funds mutations acquire a DB installation lock, favoring correctness over write throughput.

Backup and restore helper scripts for both SQLite and PostgreSQL are provided in `scripts/backup-*.sh` and `scripts/restore-*.sh`.

Configuration names and defaults:

| Variable | Default | Meaning |
| --- | --- | --- |
| `SUBSHARE_DB_DRIVER` | `sqlite` | `sqlite` or `postgres` |
| `SUBSHARE_DB_DSN` | `subshare.db` | Protected DSN or SQLite path |
| `SUBSHARE_LISTEN` | `127.0.0.1:8080` | HTTP listen address |
| `SUBSHARE_ORIGIN` | `http://127.0.0.1:8080` | Exact browser origin, no path |
| `SUBSHARE_SECURE_COOKIES` | `true` | False allowed only with loopback HTTP origin |
| `SUBSHARE_REGISTRATION` | `false` | Public username/password registration |
| `SUBSHARE_CURRENCY` | `CNY` | Installation base currency, CNY or USD |
| `SUBSHARE_CREDENTIAL_KEY_FILE` | *(unset)* | Path to mode-0600 AES-256 keyring JSON; required for credentials, OAuth and gateway forwarding |
| `SUBSHARE_AGY` | *(PATH lookup)* | Absolute path to official `agy` CLI executable used for OAuth and quota sampling |
| `SUBSHARE_OAUTH_STATE_DIR` | private per-install directory under the OS temp root | Isolated native OAuth homes; must be owned by the service user and mode 0700 |
| `SUBSHARE_BROKER_STATE_DIR` | `subshare-broker-state` | Isolated native token renewal and quota broker state directory |

Use HTTPS at the deployment edge and secure cookies for browser access. Bind to loopback by default. Login limits use socket IP, ignoring untrusted forwarding headers; behind a reverse proxy the shared IP limit is conservative. No CORS is enabled. Application errors are structured codes; DSNs/passwords/token values/request payloads are not logged. Bootstrap requires trusted local filesystem/DB access and has no HTTP route.

[OpenAPI](api/openapi.yaml) documents the JSON API routes. The HTML console's OAuth and API Key management paths are documented in [API examples and security](docs/API.md). Root can update role/disabled status and revoke sessions, with an active-last-root invariant enforced under the DB lock. Any disable or role change revokes target sessions. Root bootstrap is single use across restarts.

Money uses signed int64 nanos (`10^-9` base currency). API nanos and versions are JSON strings. Adjustments take a signed decimal string with at most nine fractional places, explicit currency, reason and idempotency key. The key binds actor/target/amount/currency/reason. Posted balance and append-only entry/audit commit atomically. `available = posted − open_holds`; inference atomically reserves unique holds. Actual inference charges can produce debt; new inference requires sufficient available balance. Final charge arithmetic uses exact rationals and one half-even rounding; reservations use ceiling. No float currency arithmetic. Initial USD-to-base FX is **1.0**, a versioned configuration value, not market FX. Currency can change only through migrate before any ledger entry and with empty balances/holds. Default billing group is immutable at 1.0; credentials must reference an existing group.

`GET /healthz` reports liveness, `GET /readyz` checks the real DB/schema/config/default group. SIGINT/SIGTERM marks draining, rejects new work and allows up to ten seconds for active requests before closing. Committed adjustments persist through restart. Keep filesystem permissions private and back up DB files; actual DB/server runtime is excluded from Git.

```sh
go test ./...
# Supply a disposable real PostgreSQL DSN privately, then require it:
SUBSHARE_REQUIRE_POSTGRES=1 go test ./internal/store/... ./internal/wallet/... ./internal/httpapi/... -run TestPostgres -count=1
go test -race ./internal/wallet/... ./internal/auth/...
```

Without `SUBSHARE_TEST_POSTGRES`, PostgreSQL tests explicitly skip; with `SUBSHARE_REQUIRE_POSTGRES=1`, absence fails. Skips are never PostgreSQL acceptance. Tests create/drop random schemas in the supplied disposable DB.

See the [gateway policy](docs/GATEWAY.md) and [OpenAPI definitions](api/openapi.yaml) for the server API. Production inference requires exact verified mapping, complete prices and funded bounded reservation.

## Docker deployment

The Compose deployment runs PostgreSQL 17 and SubShare as separate containers. The database is only on the private Compose network; the app binds to host loopback port 8080 behind a reverse proxy serving your HTTPS origin (for example `https://gateway.example`). Persistent database and OAuth state live in Docker volumes. Compose files are in `deploy/`; server credentials and keyring are provisioned separately under `./secrets` with mode 0600.

Build the Linux/amd64 server binary, then build and start the app after the PostgreSQL health check. The first install also requires `migrate` and one-time `bootstrap --username root`; keep that account password in a password manager. Do not commit deployment secrets or expose PostgreSQL's port publicly. The root DB password is random and the credential encryption key is installation-specific; preserve secure backups of both alongside database backups.

## Security and privacy boundaries

- **Credentials**: Client API keys are stored exclusively in the OS keyring (macOS Keychain, Windows Credential Manager, Linux Secret Service) with no plaintext file fallback; headless environments can use `--server` with `--key-stdin`. Server-side API keys are stored only as SHA-256 hashes, and upstream OAuth credentials are encrypted at rest with a dedicated installation key file.
- **State isolation**: Client state directories use mode `0700` (or user/SYSTEM ACLs on Windows). Native gateway sessions coordinate reference-counted per-session locks and journal temporary credential swaps under `~/.subshare/native-runtime-<app>`, restoring the original file byte-for-byte once the final active session exits.
- **Diagnostics & logs**: Diagnostic exports use a strict allowlist (version, platform, client, storage, app ID and installation status) and never overwrite existing files (`O_EXCL`). Logs, error envelopes and exports never include API keys, passwords, DSNs, upstream tokens, user prompts or local file paths.

## License

This project is licensed under the [MIT License](LICENSE).
