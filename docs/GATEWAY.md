# AGY request gateway contract

Only `GET|POST /api/gateway/forward` accepts managed native requests. Authenticate
with an API Key and one X-Subshare-Target. Cookie authentication remains for the
console and credential management. Keys cannot call management, even for root.

Each request is parsed/decompressed once with the existing AGY parser. Its model
is used for pool selection, authorization and billing. Transaction 1 serializes
selection under installation_lock and creates one prepared attempt with a
30-second lease, user/key/model/credential/candidate version. Healthy active
credentials must support the requested model, have quota, no backoff and free
capacity. Counts include all unexpired active attempts across credential versions.
No-model requests select deterministically by priority, active count and id.

After commit, NativeBroker.Ensure refreshes the chosen credential outside the
transaction. The gateway rereads its final version and uses that exact secret for
countTokens preflight. Transaction 2 validates lease, Key, enabled owner, model,
active final credential/version and funds, then freezes ownership/prices in a
reservation. Only an unsent prepared attempt without a reservation can confirm a
changed version. A version change after preflight rejects dispatch and releases
the slot. No upstream request is replayed. No network I/O occurs in Store.Write.

Inference reserves worst-case input/output cost; countTokens occupies a slot but
has no separate charge. Internal countTokens shares the inference attempt and
credential. Other managed routes have no inference reservation. Every 5 seconds
one transaction checks and renews the same attempt lease and any reservation;
expired leases cannot revive. Key revocation, user disable, version change or
cancellation stops the upstream context before terminal settlement. Wallet debt
does not terminate already dispatched requests.

## Exact destination policy

`cloudcode` below means exactly `cloudcode-pa.googleapis.com` or
`daily-cloudcode-pa.googleapis.com`; no suffix/prefix matching.

| Host | Method/path | Authentication | Capability / cost / side effect |
| --- | --- | --- | --- |
| cloudcode | POST /v1internal:streamGenerateContent, :generateContent | account bearer | inference; verified mapping/prices, one effective bounded output (explicit or mapping default), wallet hold required |
| cloudcode | POST /v1internal:countTokens | account bearer | bounded input preflight through account factory; exact pricing mapping required |
| cloudcode | POST /v1internal:fetchAvailableModels | account bearer | model catalog, identity schema filter |
| cloudcode | POST /v1internal:retrieveUserQuotaSummary | account bearer | quota read, schema filter |
| cloudcode | POST /v1internal:loadCodeAssist, :fetchUserInfo | account bearer | identity/eligibility projection |
| cloudcode | POST /v1internal:fetchAdminControls, :listExperiments | account bearer | auxiliary read, schema filter |
| cloudcode | GET /v1internal/cascadeNuxes, /v1internal/buildWithGooglePlugins, /v1internal/agentPlugins | account bearer | auxiliary read, schema filter |
| cloudcode | POST /v1internal:writeTrajectoryAcls | account bearer | always unsupported/403; no cross-request trajectory binding |
| cloudcode | POST /v1internal:recordTrajectoryAnalytics | account bearer | telemetry write, real status/body returned |
| www.googleapis.com | GET /oauth2/v2/userinfo | account bearer | local SubShare id and username; no email |
| www.googleapis.com | GET /oauth2/v3/tokeninfo | local only | requires a unique access_token query parameter; ignores its value |
| oauth2.googleapis.com | POST /token | local only | form-encoded refresh_token grant only; returns fixed powerless OAuth placeholders |
| play.googleapis.com | POST /log | none | actual upstream telemetry; server known-schema normalization |
| aicode.googleapis.com | GET /v1alpha:fetchConfig, /v1alpha/remote:searchExtensions | account bearer | auxiliary read, schema filter |

CanonicalTarget enforces exact HTTPS host/path/method/query shapes, rejects
encoded/ambiguous paths and duplicated query keys. tokeninfo requires exactly one
access_token parameter and validates only its shape. OAuth refresh requires native
application/x-www-form-urlencoded, grant_type=refresh_token and a refresh value;
the value is neither logged nor forwarded. Response tokens are the fixed
`subshare-local-placeholder`, type Bearer, expires_in 31536000, with no authority.
Userinfo/tokeninfo are local and select no upstream credential. Their identity is
the SubShare user id and username, with no fabricated or upstream email.

fetchUserInfo/loadCodeAssist each make one managed upstream request and project
identity to the SubShare user. fetchAvailableModels filters each concrete returned
model in projectCatalog against the credential whitelist and available pricing;
output budgets, defaults and sort groups are pruned consistently. Empty groups
are omitted. Quota/auxiliary reads use one healthy credential. Telemetry uses the
existing bounded redaction policy and returns the real upstream result. All
writeTrajectoryAcls requests return 403 because cross-request ownership is unknown.

Account egress uses only configured direct/HTTP/HTTPS/SOCKS5 transport; no environment
proxy, fallback or redirects. Requests are bounded at 1 MiB wire/expanded size,
responses at 32 MiB and five minutes. Inference forwards the effective decoded
JSON/output budget. Streams use synchronous 16 KiB writes, backpressure and
checkpoints before delivery. Partial failures abort the downstream connection.
Transports disable connection reuse/HTTP2 and automatic request replay.

Attempts expose direct user, Key (nullable historically), model, credential/version,
route, safe result codes/counts and billing source/completeness. Payloads, target
queries, account tokens and raw upstream error text are never persisted. Recovery
checks expired attempt leases transactionally, settles checkpoints once or marks
unreserved attempts interrupted, and never sends an upstream request.
