# Durable inference billing

Production inference requires a versioned exact model mapping (or configured custom price/alias) before a request can pass. No inference is retried to recover usage.

Response handling preserves absent `cachedContentTokenCount` as
unknown. Since Google's `promptTokenCount` includes cached input, uncached input
is also unknown until cache is observed. A final stream can therefore have only
partial billable usage: charge only known buckets with `observed/partial/last_known`.
No missing bucket is estimated after reliable observed usage. The narrowly scoped
root-only `RepairMissingCache` maintenance method repairs historical settlements
created by the old omitted-cache derivation. It reads the immutable checkpoint,
uses frozen request prices/group/FX, and appends one idempotent refund settlement
and wallet delta; it never rewrites the original event or replays inference.

## Price catalog and admission

`GET /api/pricing` exposes the official source, immutable content SHA256, last
successful fetch time, age and stale flag (>24h). Server startup and every six
hours attempt a fixed `https://models.dev/api.json` sync (30 seconds, no redirect,
16MiB expanded maximum). A root can also `POST /api/pricing/sync`. Failed or
invalid responses retain last-good. Each successful fetch is append-only even
when content is unchanged; raw/parsed catalogs deduplicate by SHA256. Only
manufacturer google/anthropic/openai records are ingested, never reseller costs.
Only google mappings are currently runnable. Missing prices remain absent;
explicit zero prices are valid. New/unknown cost rules fail closed. Compatible
`tiers` and `context_over_200k` represent one replacement rule, not two charges.
All rates are exact decimal USD per million tokens.

Root `POST /api/model-mappings` accepts `native`, increasing `version`, exact
`canonical` (`google/<models.dev ID>`), nonempty `evidence`, `fixture`, explicit
`response_models`, `max_output`, and verified inclusion flags `cache_in_input`
(missing cache price may use input price) / `thoughts_in_output` (missing reasoning
price may use output price). These flags must be supported by the cited protocol
and manufacturer evidence. There is no typo correction or fuzzy effort alias.
The append-only version key prevents rewriting a mapping. `fixture:true` is
excluded from production. `GET /api/models` returns only supported, mapped and
priced entries plus the actual gateway output budget. Request bodies are never
silently shortened. Native model catalogs/IDs remain a later real validation gate.

The user-defined `agy-exact-effort-suffix-v1` rule accepts a native directory ID
whose final `-<effort>` matches an effort declared by the exact same-provider
Google models.dev parent. For example, `gemini-4-hydrogen-low` resolves to
`google/gemini-4-hydrogen` with effort `low`. Provider, parent ID and declared
effort must all match; unknown suffixes and similar names reject. Root supplies
the native-directory evidence, `rule`, `effort`, and `mapping_catalog_hash` with
the mapping. The repository validates the derivation and pins that immutable
catalog for the mapping version. New prices require a new mapping version.
Schema7 preserves these fields across both database backends and backup/restore.
This rule permits an empty `response_models`: actual response labels are stored
as observations, never invented in advance. Recognized conflicting response
model/effort identities reject reconciliation; unknown labels do not establish
new aliases. Manual/fixture mappings continue to require exact response allowlists.

Forwarding requires one
positive integer effective `request.generationConfig.maxOutputTokens`, a live
request attempt lease, exact model authorization, one immutable verified price/mapping
snapshot and sufficient available funds. A valid explicit budget stays unchanged;
only a genuinely absent key receives the service mapping.MaxOutput, also
published in the model directory. Provider inserts that one budget into the
actual outgoing JSON, never just a parsed field. Null, noninteger, overflow,
nonobject parent, duplicate or policy alias conflict rejects. There is no recursive
inspection/rewrite of user content or tool JSON. The gateway reads/decompresses
once, forwards the effective JSON and discards stale length/digest/signature.

Smaller native output bounds are persisted by credential/version/model across
restarts. The directory preserves the smaller cap; a missing budget rejects until
a revised verified mapping agrees, and explicit requests cannot exceed it. No
mapping or native directory is raised to mask a mismatch. The effective budget
and safe source (`client`/`mapping_default`) enter the durable reservation and
safe observation. Contents, systemInstruction, tools, session/platform prompt
and other generation parameters remain unchanged. The server calls the same account's fixed
`countTokens` route through its own egress/credential factory (5-second bound,
64KiB result, no redirects/replay). The count is an input estimate, not observed
consumed usage. A failed/cancelled countTokens preflight terminates the unsent
attempt without a reservation. The reusable metering package retains its bounded
text/tokenizer estimators for historical data; gateway admission requires successful
native preflight. Stored text-v1 output estimates use
`ceil(ASCII_UTF8_bytes/4) + non_ASCII_Unicode_runes`. The
request's input and output budget must fit the mapped context limit.

Opaque cached context, media input/output, built-in priced search tools, multiple
generation candidates and unknown inference-content shapes currently fail before
inference dispatch. They are not priced as ordinary free text. Function declarations,
text, thought history and function-call/response JSON are counted. Native schema
expansion requires evidence and pricing before enabling new shapes.

## Wallet transaction and sources

Under the database installation lock, admission checks
`available = posted_balance - open_holds`, adds the unique attempt's hold and
freezes native/canonical/model mapping, original catalog/model/all tier prices,
credential group ID/current version/multiplier, currency and FX/version, input
estimate/method and output budget. Credential revision stays fixed. Group,
FX, catalog or mapping updates cannot change the stored snapshot. The reserve
uses the maximum relevant no-cache input/output/reasoning rates and ceiling nanos.
This favors bounded conservative prepayment; it does not define final consumption.
A repeat of the identical reservation returns the original; conflicting facts fail.
No user token quota or user-to-upstream binding exists.

Google JSON and SSE metadata are cumulative snapshots, not token deltas. Prompt
includes cache; uncached input is prompt minus reported cache. Negative, overflowing,
overlapping, decreasing or inconsistent counters never overwrite a reliable prior
snapshot. Missing raw fields remain null. An omitted Google proto3 cache scalar
means no reported cache, so the native prompt is input-priced; its raw cache field
stays null. Candidates and thoughts are separate mutually exclusive billable buckets;
public output is their sum, and thinking is never charged twice. Missing thinking
price uses normal output only when the mapping verifies inclusion. All-zero canonical
metadata is not a settlement source. A native terminal plus consistent final total
establishes final usage; a STOP alone with prompt-only metadata stays partial.

Each complete SSE event (including ignored protocol markers) gets a monotonic
sequence and synchronous durable checkpoint **before** downstream bytes. The
checkpoint contains numeric usage, response-model identifier and ASCII/Unicode
counters for received text/thought/functionCall JSON, never inference plaintext,
tokens, tool argument values or prompt content. Google SSE content parts are deltas;
JSON is one complete snapshot. Duplicate durable sequences are idempotent and
usage snapshots replace, never sum. Events are bounded to 1MiB; a response is
bounded to 32MiB expanded. Incomplete events are not delivered. Checkpoint failure
aborts forwarding; any durable earlier progress remains recoverable. If the DB
is unavailable during finalization, recovery runs after storage returns and lease
expiry. No uncommitted event is reported as a delivered checkpoint.

The single `billing.Finish` transaction appends settlement/ledger, releases the hold
and closes the durable phase. Its source policy is:

| Evidence | source | completeness | basis |
| --- | --- | --- | --- |
| Native consistent final usage | observed | final | upstream_final |
| Reliable native partial snapshot | observed | partial | last_known |
| No reliable native usage, dispatch may have happened | estimated | partial | estimate_no_cache |
| Durable prepared, never dispatched | none | final | not_sent |

Observed partial bills charge only known buckets and never add an estimate to unknown
ones. Estimates use the stored input count and only durable received output (text-v1);
cache read/write are zero, input uses ordinary input and output uses ordinary output.
Unseen output is never filled to maxOutputTokens. Output estimates cap at the declared
budget; native reliable usage remains authoritative even above it, with an anomaly
audit. A mismatched response model is audited and retains the locked price rather
than silently choosing a cheaper model. Original raw nulls and source are visible. Each checkpoint retains last_raw_usage before cumulative merging, including explicit all-zero metadata; this never replaces the last reliable billing source.

The final value is the sum of each exclusive token bucket times its locked USD rate
/1e6, multiplied by the frozen credential group multiplier and FX. It is rounded
half-even once to int64 currency nanos. USD/CNY installation FX defaults to 1.0;
it is configuration, not a live exchange rate. Arithmetic overflow rolls back the
entire mutation; no saturation or float conversion is allowed. Each real inference
attempt, including background titles or explicit native retries, is separate.
Duplicate terminal calls for one attempt return the same settlement. The internal
trusted late-usage reconciliation entry appends an idempotent delta event when
stronger native evidence becomes available; it never overwrites the old bill or
repeats a whole debit. There is no public endpoint to submit invented usage.

Final actual costs can exceed the hold and put posted balance below zero. Existing
in-flight requests still settle fully; debt blocks new admission, not bill reads or
root recharge. Funding that covers the debt restores admission. Ledger entries carry
requester actor, server-owned reason, unique event key and before/after amounts;
audit and settlement history are append-only. The equality of posted balance with
the sum of ledger deltas, and open holds with unsettled reservations, is tested.

## Cancellation, recovery and APIs

`POST /api/attempts/{id}/cancel` is owner/root only and returns 202 with a durable
cancel flag. Gateway polling cancels the actual account request. Disconnect,
timeout, API Key revocation or user disable, credential replacement and service SIGTERM use
the same finalization. SIGTERM cancels gateway traffic while draining already
accepted manual wallet operations. No request automatically changes account.

The funding phase is `prepared → dispatching → streaming → settled` in
billing_reservations; request_attempts retain their public completed/cancelled/
interrupted outcome. Dispatch is persisted before any inference network send;
prepared can be proved unsent. A crash in dispatching exposes `dispatch_uncertain`,
with an estimated/last-known charge, never a claim that upstream did nothing.
The 30-second request lease is renewed only by the shared attempt renewal every 5 seconds. Recovery
starts on server boot and every second, rechecks attempt lease expiry under the settlement transaction, and settles once across competing processes.
A recovered or cancelled stream cannot checkpoint again. Recovery never emits
an inference request. SQLite remains a single-service-process backend; separate
processes in tests verify database atomicity, not distributed deployment support.

`GET /api/attempts` includes source/completeness/basis/error codes. Owner/root
`GET /api/attempts/{id}/bill` exposes immutable snapshots, reservation state, all
settlement revisions/deltas, safe progress with last raw nullable buckets and estimator explanation. Nanos
are JSON decimal strings. Values may be pending while a live request finishes.

PostgreSQL tests must run with
`SUBSHARE_REQUIRE_POSTGRES=1` and a private disposable DSN; skips do not pass.

Schema 13 reservations copy user/key/credential/version from the finally confirmed
attempt. These fields and frozen input/price/hold are immutable. Transaction 1
creates only a prepared attempt; NativeBroker.Ensure and countTokens run outside
transactions; transaction 2 checks Key/lease/final version/model/funds and creates
the hold atomically. Advance and Checkpoint never extend a lease. Recovery accepts
legacy NULL Key ownership, ignores current Key validity and also terminates expired
attempts without reservations. Normal EOF and recovery arbitrate under the same
installation lock. API Key clients can access only their own bills, including root.

Upgrade: back up the database and stop the old binary before migration 013 and the
new binary switch. SQLite rebuilds the referenced attempt table with foreign_keys
off on one dedicated connection before BEGIN, checks foreign_key_check before
commit and restores enforcement. PostgreSQL alters request_attempts in place,
retaining incoming historical foreign keys. Historic model uses frozen native
price mapping, then the old run model, otherwise NULL. Old active leases expire
immediately. Historical checkpoints, settlements, wallet entries, estimator samples
and quota observations retain their values and unique constraints. Downgrading an
old binary onto schema 13 is unsupported.
