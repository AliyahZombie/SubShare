# Authentication, wallet and gateway API use

[OpenAPI](../api/openapi.yaml) is the JSON contract. Errors use a structured
envelope `{"error":{"code":"...","message":"...","source":"...","route":"...",...}}`
where every distinct error path emits a unique, actionable diagnostic message
plus optional correlation metadata (`attempt_id`, `upstream_status`, `status`,
`detail`, `field`). Raw secrets (passwords, plaintext API keys, OAuth tokens,
encryption keys) and upstream account emails are never exposed. Monetary nanos
and wallet versions are decimal strings.

Initialize with `subshare-server migrate`, local `bootstrap --username root`, then
`serve`. Registration creates an ordinary user with a zero wallet. Root creation
is local and single use. Password login accepts only `mode="cookie"`: exact Origin,
HttpOnly ss_access/ss_refresh and readable ss_csrf. Cookie mutations require exact
Origin and matching X-CSRF-Token/header/cookie/session. Cookie refresh rotates the
family and detects replay. Login rate limits and last active root protection remain.
Password bearer login and bearer refresh/logout are disabled.

The API Keys console creates, lists and revokes Keys. A Key is high-entropy random,
SHA-256 stored, returned in plaintext once, and has no TTL or session anchor.
Malformed, unknown, revoked Keys and disabled owners each return HTTP 401 with
distinct diagnostic messages (and only safe key prefixes, never plaintext keys). All Keys, including
root-owned Keys, are client_only. They may access own identity, wallet, ledger,
attempts/bills/cancellation, model/pricing/pool reads and gateway forwarding.
Management requires a Cookie login. Revoking browser sessions does not revoke Keys;
disable the account or explicitly revoke its Keys to stop client access.

| Cookie endpoint | Purpose |
| --- | --- |
| GET/POST /api/me/api-keys | List safe metadata / create own Key with `{"label":"CLI"}` |
| DELETE /api/me/api-keys/{key} | Revoke only that own Key |
| GET/POST /api/users/{id}/api-keys | Root lists/creates target user's Keys |
| DELETE /api/users/{id}/api-keys/{key} | Root revokes target user's Key |

Create returns 201 with `{key: metadata, api_key: secret}`. Lists contain only id,
owner, prefix, label, scope, creation and revocation time. No hash or secret appears.
The [client guide](CLIENTS.md) covers server profiles and shell integration.
The [API Keys panel](../web/src/panels/ApiKeysPanel.tsx) is the console entry
point. `status` reports the CLI selection. `balance` and `requests` query the
selected server.

Use `subshare login --server https://gateway.example --name work` (`--name` is
required with no default fallback), then paste the Key into the
hidden prompt (or supply one stdin line from a private secret source). The copied
console command contains no Key. Client logout removes local credentials; remote
revocation uses this console.

`GET|POST /api/gateway/forward` requires `Authorization: Bearer <API Key>` and one
X-Subshare-Target. It accepts no managed Cookie or Origin. Every managed upstream
request selects a credential and owns its own attempt/30-second lease. See
[GATEWAY.md](GATEWAY.md) and [BILLING.md](BILLING.md). Run/bootstrap/ZIP endpoints
are removed. A Key is never sent to the upstream account.

Root Cookie users may POST /api/users (even with public registration disabled),
PUT /api/users/{id}, POST /api/users/{id}/revoke-sessions, and post idempotent manual
wallet adjustments. Usernames normalize to lowercase ASCII, 3–32 characters;
passwords require 12–72 UTF-8 bytes and no NUL. New users have no email field.
Own wallet and descending ledger reads retain pagination with before_version and
limit 1–100. Root may read target wallets/ledgers through Cookie authentication.
Negative balance blocks new inference, while real dispatched usage settles in full.

GET /healthz reports liveness; /readyz requires the current schema/configuration.
No API diagnostic exposes DSNs, upstream tokens, passwords or payloads.

# Console, quota and estimator APIs

The OpenAPI contract is `api/openapi.yaml`. Run a migrated server with a
private credential key file and its already configured native CLI path. The
embedded React console is served at `/ui/`; it uses the same authentication, wallet,
quota and credential services as the JSON API. Browser mutations require the
configured exact Origin and session CSRF cookie/header pair. Set
`SUBSHARE_QUOTA_INTERVAL` (default `10m`, accepted `1m`–`24h`) and
`SUBSHARE_QUOTA_JITTER` (default `0s`, maximum `1h`) for sample timing. Native
failures back off exponentially, capped at 64× the interval.

Use the Cookie console for root quota operations. API Keys cannot call root
quota routes. Own read-only wallet/attempt/pool views are also available through
`subshare balance`, `subshare requests` and the documented API Key routes.

Confirmed bindings come from explicit upstream model attribution, guarded AGY
single-pool auto sync, or root confirmation through
`POST /api/credentials/{id}/quota/groups`. Ambiguous candidates remain pending.
The estimator accepts only complete final observed native usage priced with the
frozen official USD catalog. `USD_base` is the upstream-value basis; it excludes
the SubShare multiplier and display FX. Estimated, partial, unpriced, group
unknown, reset and unattributable boundary rows remain visible with a reason and
do not enter N, mean or variance. Empty means serialize as null with N=0.

Users see their own wallet/ledger/request attempts and aggregate anonymous pool
status. Root sees credential aliases/metadata and safe request events; secret
fields, prompts, query values and unknown native values never appear in the UI
or history. Negative balances block new inference. Root can fund accounts through
idempotent ledger adjustments and import native OAuth through the isolated PTY.

The React console uses JSON POST paths `/ui/api/oauth/start`,
`/ui/api/oauth/code`, `/ui/api/oauth/cancel`; job status is read at
`/ui/api/oauth?id=JOB_ID`. Creation accepts alias, alias_email, group, explicit
egress, proxy_url and `models` (an array of native model IDs or prefix rules). The metadata
POST `/ui/api/credential` accepts id, alias_name, alias_email, group_id, status,
egress_mode, proxy_url and `models`; explicit `[]` clears the whitelist, while
omission/null preserves it. See [frontend capability status](FRONTEND_STATUS.md)
for validation and admission semantics. These endpoints use cookie sessions,
exact Origin and `X-CSRF-Token`. `/ui/api/state` supplies role-filtered console
data. API Keys management uses the Cookie endpoints above; ZIP download is retired.
Old template routes and the debug query switch are retired.

Whitelist entries and alias sources accept one optional trailing `*` after
a nonempty literal prefix. Matching is case-sensitive on the native ID.
`gemini-4-neon-*` matches `gemini-4-neon-high`. Bare, repeated and internal
stars are invalid. Entries are limited to 256 characters including the star.
Patterns never create quota bindings, unbound IDs, directory entries or output
limits. The gateway projects only observed, authorized and priced IDs, filtering
default and sort references and dropping empty groups.

Creating a credential through `POST /api/credentials`, browser OAuth, terminal
OAuth login, or explicit native profile import automatically configures `models`
when it is omitted, null, or `[]`. A nonempty explicit list is preserved. After
root/group/input validation, the new account's access token and configured egress
query the read-only Antigravity `fetchAvailableModels` endpoint (daily host, then
standard host; five seconds total). Only validated model-map keys are retained;
opaque numeric backend enums are not interpreted as model names. Lists are trimmed,
deduplicated and sorted. More than 100 distinct valid IDs in discovery or
fallback fails creation with HTTP 400 `model_limit_exceeded`. Verified native
model mappings are used during matching, so equivalent upstream names need not
be added as duplicate whitelist entries.

Probe failure or an empty/invalid response never blocks import: creation uses
configured billable native mappings, custom prices/aliases, and priced exact
Google Gemini / Anthropic Claude catalog names. No model prices are invented.
If this set is empty, the whitelist stays empty and model-bearing requests are
denied; a warning records the credential ID and fallback count without tokens,
profile data, upstream response bodies, or proxy credentials. Repository callers
without a discovery dependency use the same fallback. Editing never probes:
omitted/null `models` preserves the list and an explicit `[]` clears it.
PTY jobs have a ten-minute deadline; status rows remain available for another
ten minutes. Startup marks unfinished jobs interrupted. The durable row has no
authorization URL, code, process output, or credential material.

All money values in API responses are signed int64 nano-currency strings; `1`
currency unit is `1,000,000,000` nanos. Observation timestamps are UTC Unix
milliseconds and account-native reset times are RFC3339 UTC. Each list has a
bounded page size/cursor. Read [BILLING.md](BILLING.md), [GATEWAY.md](GATEWAY.md),
and the deployment/backup sections in [README.md](../README.md) for settlement,
route, backup and key recovery contracts.

### Model pricing and aliases

GET /api/model-prices?model=... returns original_default, custom, effective,
source (default, custom, mapped, automatic, or unpriced), matched_rule and mapped_to when an
explicit alias exists, and auto_matched_to for an automatic base-model match.
Automatic matches include the base model's original_default and effective prices.
Root can PUT /api/model-prices with model_name, prices, context, and output;
DELETE /api/model-prices/{model} clears the override. Prices are USD per million
tokens and stored as decimal strings. Missing billable buckets remain missing and
inference admission rejects a model unless all required buckets resolve. For a
catalog model, custom bucket prices replace its base prices while directory
context tiers remain in force. A custom only model must provide context/output.

Root manages aliases with GET/PUT /api/model-name-mappings and
DELETE /api/model-name-mappings/{source}. PUT accepts source_model and target_model.
Concrete names use 1–256 ASCII letters, digits, dot, underscore, at sign,
colon, slash or hyphen. Targets must be concrete. For example,
`gemini-4-neon-* -> gemini-4-neon` is valid. Writes reject self-matching
rules. Both save and delete reject cycles including implicit effort fallback.
The request-name custom price takes priority, followed by the exact alias,
longest matching prefix alias, directory price and finally the effort base.
A selected alias resolves recursively. An unpriced target leaves inference
unpriced (HTTP 422 `model_unpriced`). Aliases grant no credential access.
Exact native-to-canonical mappings retain their existing catalog snapshot
rules. Exact manufacturer-family IDs may resolve to their qualified catalog key
(for example `gemini-4-neon` to `google/gemini-4-neon`); there is no fuzzy or
cross-provider search. Manufacturer output prices include reasoning unless a
separate reasoning bucket exists; required cache prices are still enforced.
The resolved model and price are frozen into the
precharge snapshot and reused by streaming, non-streaming, and settlement paths.
/api/models includes configured custom and alias names resolving to a billable price.

Automatic variants strip exactly one lowercase terminal suffix: `-none`,
`-minimal`, `-low`, `-medium`, `-high`, `-xhigh`, `-max`, or `-thinking`.
Stacked suffixes, dates, versions, spelling and case are not repaired. Thus
`gemini-4-neon-low` inherits a priced `gemini-4-neon` unless an exact override
exists; `unknown-foo-low` with no priced base still returns `422 model_unpriced`.
The price panel identifies the matched base and still allows an exact custom price
or explicit mapping for the requested variant.

Credential selection, request model checks and billing authorization share the same
variant and verified native-mapping comparison. A whitelist base or variant
permits the equivalent family variants and manufacturer-qualified names, while
different models remain isolated. Pricing-only admin aliases do not widen access.
Observed smaller output limits continue to apply across equivalent variants.
The original request model is retained in the attempt, pricing snapshot's native name,
and upstream request; normalization never rewrites the upstream model field.

### Quota group management (root only)

Schema 011 preserves immutable historical bindings and migrates them to manual,
confirmed, active records, retaining legacy evidence in `evidence_json`. New
binding changes append versions; DELETE appends a manual inactive tombstone.

| REST endpoint | Result |
| --- | --- |
| `GET /api/quota/groups?credential_id=…` | Latest manual and auto decisions (optional credential filter) |
| `GET /api/credentials/{id}/quota/groups` | Effective bindings, pending candidates, unbound models, latest successful observation, available groups, estimator summary/status |
| `GET /api/credentials/{id}/quota/groups/unbound` | Same management view including unbound models and observed choices |
| `POST /api/credentials/{id}/quota/groups` | Manual binding: `{"native":"google/gemini-4-neon","quota_group":"Gemini Models"}` |
| `PUT /api/credentials/{id}/quota/groups/{native}` | Append manual binding; native may include URL-encoded slashes |
| `DELETE /api/credentials/{id}/quota/groups/{native}` | Append manual tombstone; body may be omitted or an empty JSON object |
| `POST /api/credentials/{id}/quota/groups/sync` | Sync latest successful current-version observation; optional `{"force":true}` explicitly permits a proven manual rebind after deletion |
| `POST /api/credentials/{id}/quota/reprobe` | Sample quota immediately and return sampling status plus bound/pending/skipped summary |

Group names match observations exactly. Unobserved groups return 422, invalid
parameters/unknown JSON fields return 400, and non-root callers receive 403.
All mutations create audit events. Legacy `evidence` remains accepted (maximum
1000 characters), but new records store only safe machine evidence metadata.

SPA equivalents use cookie authentication, Origin checks, strict JSON decoding,
and `X-CSRF-Token` for every mutation (including DELETE):

- `GET /ui/api/quota-groups?id=…`
- `POST /ui/api/quota-group` with `credential_id`, `native`, `quota_group`
- `DELETE /ui/api/quota-group` with `credential_id`, `native`
- `POST /ui/api/quota-groups/sync` with `credential_id` and optional `force`
- `POST /ui/api/quota-groups/reprobe` with `credential_id`

Resolution uses exact native records first, explicit verified `model_mappings`
next, then shared `modelname.Matcher`/single known effort suffix rules. It never
uses arbitrary model prefixes. The latest manual record takes precedence over
auto records; an inactive manual record blocks automatic resurrection. Ambiguous
or pending bindings remain `quota_group_unproven` in estimator output.

Saving credentials through REST, OAuth or profile import schedules quota work
durably and starts an eight-second background sample when a sampler is present;
upstream failures never delay the successful save. The scheduled sampler retries.
Native broker refresh also triggers sampling. Every successful sample runs auto
sync. Auto sync requires a successful observation for the current credential
version and a nonempty whitelist. Explicit upstream group `models` attribution
is authoritative; conflicts remain pending. AGY observations with one enabled
**group** (including multiple windows) bind automatically only when the name is
generic or its family matches the model. `Gemini Models` plus `claude-*` becomes
pending with `family_mismatch`; multiple enabled groups without attribution
become pending with `multiple_quota_groups`. Pending records are inactive and
never enter estimates. Repeated identical current auto decisions append no
version. Admin confirmation writes a manual binding.

The root-only Quota Groups panel in the admin console exposes these operations and links from
each credential. Management responses contain no token, profile or email.
Estimator re-evaluations remain append-only; summaries select the latest
assessment of each observation/window pair after binding changes. Conservative
partial usage, reset, quantization, and nonpositive-delta exclusions still apply.
