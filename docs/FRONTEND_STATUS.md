# Frontend capability status

This page covers the server administration console. The independent Wails desktop application is documented in [CLIENTS.md](CLIENTS.md).

The `/ui/` interface is the React console in `web/`, embedded in the Go server.
`/` redirects there; `/ui` serves the same app with or without an HTML Accept
header. The old Go HTML template, debug query switch and form action routes have
been removed. Browser mutations use the existing cookie session, configured
exact Origin, and CSRF token. API Keys management uses Cookie authentication and the same Origin/CSRF protections.

| Capability | Current user path | Status |
| --- | --- | --- |
| User accounts | Registration when enabled, login, own wallet/ledger/request attempts; root creates/lists users independently of public registration and posts wallet adjustments | Available, including role/disable/session controls |
| Root credential management | List aliases and metadata, edit metadata/egress/model whitelist, create via official native OAuth PTY with a whitelist | Available; no upstream token is rendered |
| Quota and subscription estimate | Root credential quota history and conditional observed-value estimate dialogs, manual quota sample | Available with the documented partial/unknown-data limits |
| Token consumption and request logs | User sees own request attempts; root sees safe attempts and metering fields | Available; no prompts, bearer values or upstream profile values |
| API Keys | Own Keys or root managing a selected user | Available; create once-visible plaintext, list prefix/label/time and revoke; client_only even for root |

## API Keys

The shadcn/ui API Keys panel replaces ZIP downloads. Plaintext appears once after
creation and stays only in component memory until dismissal or target change.
Lists contain safe metadata, with revocation controls. The default copied command
is `subshare login --server <origin> --name <name>`; paste the Key into the hidden prompt after
running it. No Key is embedded in a copied shell command. The server stores only
a SHA-256 hash and display prefix, without TTL, last-used writes or session anchors.
All Key principals are client_only; management uses a Cookie login. Browser Cookie
refresh/replay protection remains. Root may manage target users' Keys. Disabling an
account blocks its Keys; revoking one Key affects only that Key. The old ZIP and
client-bootstrap routes and generators have been removed.

## Native OAuth console path

Root submits alias, billing group, model whitelist and explicit egress. The server starts the
configured official AGY executable in a private HOME and PTY, with a per-job
proxy and a ten-minute deadline. Status rows are retained for ten additional
minutes. The console exposes the HTTPS authorization
URL from that CLI output and accepts one code submission tied to the root user
and browser session. URL and code exist only in memory and are not logged or
stored in the job row. Durable job rows contain owner/session IDs, alias, group,
egress, status, a code-submitted bit and expiry. The profile is schema and
expiry-validated and saved using the encrypted credential repository. Cancel,
timeout, failure and success are visible to the owning session. Fixture tests
cover the PTY and encrypted import path; no live provider OAuth was run.
Temporary native homes use the mode-0700 `SUBSHARE_OAUTH_STATE_DIR` (private
per-install temp-root default). Normal completion, cancellation, timeout and
server shutdown remove them; homes left by a crash are reaped after 20 minutes.

## Model whitelist

The credential list displays exact native model IDs or an explicit no-model-access
state. Editing and native OAuth creation accept comma/whitespace-separated IDs;
remove individual IDs in the text box or use Clear whitelist. Optional suggestions
come from `GET /api/models` (`models[].mapping.native`), which lists resolvable,
non-fixture price mappings. Empty/unavailable suggestions do not prevent manual
entry. Pricing and provider admission are still validated separately by the gateway.

Both forms submit `models` as a JSON string array, for example
`{"models":["gemini-3-pro-high"]}`. There are at most 100 IDs, each matching
`^[A-Za-z0-9._@:/-]{1,256}$`; the console JSON endpoint also retains its 16 KiB
total request-body limit. Empty `[]` clears the list: it permits catalog/quota
reads without a model ID but denies model-bearing requests. Matching is exact
and case-sensitive, with no wildcards or automatic aliases. The backend also
accepts null/omitted models on direct credential creation as no allowed models.
For the console metadata patch, omitted/null `models` preserves the current list;
explicit `[]` clears it. Updates preserve encrypted secrets, subject, concurrency,
priority, backoff and quota state and use the repository's versioned save path.

## Retired console feature parity

| Previous feature | React location |
| --- | --- |
| Registration, login, logout | Authentication view and header; `/api/auth/*` |
| Wallet, anonymous pool, own ledger | Overview and Ledger |
| Own/root safe attempts and cancellation | Requests |
| Root funding, users and group versioning | Users and Billing groups |
| Credential aliases, status, group and egress | Credentials edit dialog |
| Native OAuth start, code, cancel and status refresh | Native OAuth, including automatic polling |
| Quota history and manual sample | Credentials; full safe structure counts, window kind/ID and reset time |
| Conditional estimates, summary and sample exclusions | Credentials; sample mix and price version retained |
| Audit events | Audit |
| Root target-user or own-user Keys | API Keys panel; once-visible Key, safe metadata and revocation |

No legacy console capability remains dependent on server-side HTML templates.

## Build and embedding

Install the locked frontend dependencies with `bun install --frozen-lockfile` in
`web/`, then run `npm run build` (TypeScript check followed by Vite). Vite writes
`internal/web/dist/` with base `/ui/`. These generated files are tracked, matching
prior frontend commits; commit rebuilt assets together with source changes.
`internal/web/spa.go` embeds them with `//go:embed all:dist`. Rebuild the Go server
after rebuilding the frontend. Runtime deployment needs only the Go binary, not a
Node process. Index responses use no-store; hashed assets use immutable caching.
Missing assets and retired routes return 404 instead of falling back to HTML.
