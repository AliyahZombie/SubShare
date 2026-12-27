export interface UserInfo {
  id: string;
  username: string;
  role: 'root' | 'user' | string;
  disabled?: boolean;
}

export interface WalletBalance {
  user_id: string;
  currency: string;
  posted_nanos: string;
  open_holds_nanos: string;
  available_nanos: string;
  version: string;
}

export interface LedgerEntry {
  id: string;
  user_id: string;
  actor_id: string;
  delta_nanos: string;
  before_nanos: string;
  after_nanos: string;
  currency: string;
  reason: string;
  idempotency_key: string;
  version: string;
  created_at: number;
}

export interface GatewayAttempt {
  id: string;
  user_id?: string;
  profile_version: string;
  api_key_id: string | null;
  credential_id: string;
  credential_version: number;
  model: string | null;
  route: string;
  state: string;
  error_code: string;
  metering_state: string;
  source: string;
  completeness: string;
  basis: string;
  bytes_received: number;
}

export interface AdminUserRow {
  id: string;
  username: string;
  role: string;
  disabled: boolean;
  posted_nanos: string;
  currency: string;
}

export interface BillingGroupRow {
  id: string;
  name: string;
  multiplier: string;
  version: number;
}

export interface CredentialRow {
  id: string;
  provider?: string;
  alias_name: string;
  alias_email: string;
  subject?: string;
  group_id: string;
  status: string;
  egress_mode: string;
  version: number;
  max_concurrency: number;
  priority?: number;
  backoff_until?: number;
  quota_state?: string;
  models: string[];
  latest_quota?: QuotaObservation | null;
}

export interface AttemptBillResponse {
  reservation: {
    attempt_id: string;
    user_id: string;
    state: string;
    reserved_nanos: string;
    settled_nanos: string;
    currency: string;
    model?: string;
    billing_group_id?: string;
    multiplier?: string;
    created_at?: number;
  };
  settlements: Array<{
    id: string;
    kind: string;
    amount_nanos: string;
    reason?: string;
    created_at?: number;
  }>;
  output_estimator_version: string;
}

export interface PricingCatalogStatus {
  hash: string;
  source: string;
  fetched_at: number;
  age_seconds?: number;
  stale?: boolean;
}

export interface AuditPageResponse {
  events: Array<{
    id: string;
    actor_id: string | null;
    action: string;
    target_id: string;
    created_at: number;
  }>;
  next_before: string;
}

export interface AuditRow {
  actor_id: string;
  action: string;
  target_id: string;
  created_at: number;
}

export interface ConsoleState {
  authenticated: boolean;
  registration: boolean;
  user?: UserInfo;
  csrf?: string;
  balance?: WalletBalance;
  pool?: number;
  ledger?: LedgerEntry[];
  attempts?: GatewayAttempt[];
  users?: AdminUserRow[];
  groups?: BillingGroupRow[];
  credentials?: CredentialRow[];
  audit?: AuditRow[];
  oauth_available?: boolean;
  sampler_available?: boolean;
}

export interface QuotaObservation {
  credential_version: number;
  sequence: number;
  id: string;
  credential_id: string;
  observed_at_ms: number;
  status: string;
  error_code: string;
  structure: {
    objects?: number;
    arrays?: number;
    strings?: number;
    numbers?: number;
    Objects?: number;
    Arrays?: number;
    Strings?: number;
    Numbers?: number;
  };
  snapshots: Array<{
    group?: string;
    quota_group?: string;
    limit?: string;
    limit_id?: string;
    window?: string;
    window_kind?: string;
    window_id?: string;
    remaining?: string;
    total?: string;
    unit?: string;
    reset_at?: string;
    disabled?: boolean;
  }>;
}

export interface QuotaHistoryResponse {
  observations: QuotaObservation[];
  next_before?: number;
  has_more?: boolean;
}

export interface BucketSummary {
  quota_group: string;
  limit_id: string;
  window_kind: 'weekly' | '5h' | 'unknown' | string;
  n: number;
  excluded_count: number;
  total_usd: string;
  total_delta_u: string;
  pooled_value_usd: string;
  mean_usd: string;
  median_usd: string;
  variance: string;
  latest_from_at: number;
  latest_to_at: number;
}

export interface EstimateSummary {
  n: number;
  mean_usd: string | null;
  population_variance_usd_squared?: string | null;
  pooled_value_usd?: string | null;
  buckets?: BucketSummary[];
  meaning?: string;
}

export interface EstimateSample {
  sequence: number;
  credential_id: string;
  quota_group: string;
  limit_id: string;
  window_kind?: string;
  window_id: string;
  from_at_ms?: number;
  observed_at_ms: number;
  delta_u: string;
  usd_base: string;
  window_value_usd: string | null;
  unit_value_usd: string | null;
  exclusion_reason: string;
  model_mix: string;
  price_version: string;
  source_count?: number;
  external_use?: string;
}

export interface EstimatesResponse {
  samples: EstimateSample[];
  next_before?: number;
  has_more?: boolean;
  n: number;
  total?: number;
  mean: string | null;
  pooled_value_usd?: string | null;
  variance: string | null;
  buckets?: BucketSummary[];
  summary?: EstimateSummary;
  exclusion_counts?: Record<string, number>;
  valid_points?: EstimateSample[];
}

export interface OAuthJobStatus {
  id: string;
  state: string;
  url: string;
}

export class ApiError extends Error {
  code: string;
  status: number;
  constructor(status: number, code: string) {
    super(code);
    this.status = status;
    this.code = code;
  }
}

function readCSRFCookie(): string {
  const match = document.cookie.match(/(?:^|;\s*)ss_csrf=([^;]+)/);
  return match ? decodeURIComponent(match[1]) : '';
}

async function requestJSON<T>(
  url: string,
  options: {
    method?: 'GET' | 'POST' | 'PUT' | 'DELETE';
    body?: unknown;
    csrf?: string;
    signal?: AbortSignal;
  } = {}
): Promise<T> {
  const method = options.method ?? 'GET';
  const headers: Record<string, string> = {
    Accept: 'application/json',
  };
  if (options.body !== undefined) {
    headers['Content-Type'] = 'application/json';
  }
  if (method !== 'GET') {
    const token = options.csrf || readCSRFCookie();
    if (token) {
      headers['X-CSRF-Token'] = token;
    }
  }
  const res = await fetch(url, {
    method,
    credentials: 'same-origin',
    headers,
    body: options.body !== undefined ? JSON.stringify(options.body) : undefined,
    signal: options.signal,
  });
  const text = await res.text();
  let parsed: unknown = null;
  try {
    parsed = text ? JSON.parse(text) : null;
  } catch {
    parsed = null;
  }
  if (!res.ok) {
    const errCode =
      (parsed as { error?: { code?: string } } | null)?.error?.code ??
      (text.trim() || `http_${res.status}`);
    throw new ApiError(res.status, errCode);
  }
  return parsed as T;
}

export interface QuotaBinding {
  credential_id: string;
  native: string;
  normalized_native: string;
  quota_group: string;
  source: 'manual' | 'auto';
  confidence: 'confirmed' | 'pending';
  active: boolean;
  version: number;
  evidence_json: {
    reason?: string;
    candidates?: string[];
    legacy_evidence?: string;
  };
  created_at: number;
}
export interface QuotaGroupView {
  credential_id: string;
  bindings: QuotaBinding[];
  pending: QuotaBinding[];
  unbound: string[];
  available_groups: string[];
  observation: QuotaObservation | null;
  estimate_summary: EstimateSummary | null;
  estimate_buckets?: BucketSummary[];
  estimates?: EstimateSample[];
}
export type QuotaGroupsResponse = QuotaGroupView;
export interface QuotaGroupResult {
  sampling_status: string;
  summary: {
    bound: number;
    pending: number;
    skipped: number;
    items: Array<{ native: string; status: string; reason: string }>;
  };
}
export const api = {
  getQuotaGroups: (id: string) =>
    requestJSON<QuotaGroupView>(
      `/ui/api/quota-groups?id=${encodeURIComponent(id)}`,
    ),
  bindQuotaGroup: (
    credential_id: string,
    native: string,
    quota_group: string,
    csrf: string,
  ) =>
    requestJSON<QuotaBinding>('/ui/api/quota-group', {
      method: 'POST',
      body: { credential_id, native, quota_group },
      csrf,
    }),
  deleteQuotaGroup: (credential_id: string, native: string, csrf: string) =>
    requestJSON<QuotaBinding>('/ui/api/quota-group', {
      method: 'DELETE',
      body: { credential_id, native },
      csrf,
    }),
  syncQuotaGroups: (credential_id: string, reprobe: boolean, csrf: string) =>
    requestJSON<QuotaGroupResult>(
      `/ui/api/quota-groups/${reprobe ? 'reprobe' : 'sync'}`,
      { method: 'POST', body: { credential_id }, csrf },
    ),
  getModels: () =>
    requestJSON<{
      models: Array<{
        mapping: { native: string; catalog?: string; provider?: string };
        prices?: Record<string, string>;
        context?: number;
        output?: number;
        source?: string;
      }>;
    }>('/api/models'),
  getPricingStatus: () => requestJSON<PricingCatalogStatus>('/api/pricing'),
  syncPricing: (csrf?: string) =>
    requestJSON<PricingCatalogStatus>('/api/pricing/sync', { method: 'POST', csrf }),
  getAttemptBill: (id: string) =>
    requestJSON<AttemptBillResponse>(`/api/attempts/${encodeURIComponent(id)}/bill`),
  getAdminAudit: (before?: string, limit = 100) => {
    const qs = new URLSearchParams({ limit: String(limit) });
    if (before) qs.set('before', before);
    return requestJSON<AuditPageResponse>(`/api/admin/audit?${qs.toString()}`);
  },

  getModelPrice: (model: string) => requestJSON<ModelPriceView>(`/api/model-prices?model=${encodeURIComponent(model)}`),
  saveModelPrice: (body: CustomModelPrice, csrf?: string) => requestJSON<{ saved: boolean }>('/api/model-prices', { method: 'PUT', body, csrf }),
  deleteModelPrice: (model: string, csrf?: string) => requestJSON<{ deleted: boolean }>(`/api/model-prices/${encodeURIComponent(model)}`, { method: 'DELETE', csrf }),
  getModelNameMappings: () => requestJSON<{ mappings: ModelNameMapping[] }>('/api/model-name-mappings'),
  saveModelNameMapping: (body: ModelNameMapping, csrf?: string) => requestJSON<ModelNameMapping>('/api/model-name-mappings', { method: 'PUT', body, csrf }),
  deleteModelNameMapping: (source: string, csrf?: string) => requestJSON<{ deleted: boolean }>(`/api/model-name-mappings/${encodeURIComponent(source)}`, { method: 'DELETE', csrf }),

  getState: () => requestJSON<ConsoleState>('/ui/api/state'),

  login: (username: string, password: string) =>
    requestJSON<{ user: UserInfo; csrf_token?: string }>('/api/auth/login', {
      method: 'POST',
      body: { username, password, mode: 'cookie' },
    }),

  register: (username: string, password: string) =>
    requestJSON<UserInfo>('/api/auth/register', {
      method: 'POST',
      body: { username, password },
    }),

  logout: (csrf?: string) =>
    requestJSON<{ revoked: boolean }>('/api/auth/logout', {
      method: 'POST',
      csrf,
    }),

  cancelAttempt: (id: string, csrf?: string) =>
    requestJSON<{ cancel_requested: boolean }>(`/api/attempts/${encodeURIComponent(id)}/cancel`, {
      method: 'POST',
      csrf,
    }),

  adjustWallet: (
    userId: string,
    payload: { delta: string; currency: string; reason: string; idempotency_key: string },
    csrf?: string
  ) =>
    requestJSON<{ entry: LedgerEntry; replayed: boolean }>(
      `/api/users/${encodeURIComponent(userId)}/adjustments`,
      { method: 'POST', body: payload, csrf }
    ),

  createUser: (username: string, password: string, csrf: string) =>
    requestJSON<UserInfo>('/ui/api/users', {
      method: 'POST', body: { username, password }, csrf,
    }),

  updateUser: (userId: string, payload: { role: string; disabled: boolean }, csrf?: string) =>
    requestJSON<UserInfo>(`/api/users/${encodeURIComponent(userId)}`, {
      method: 'PUT',
      body: payload,
      csrf,
    }),

  revokeUserSessions: (userId: string, csrf?: string) =>
    requestJSON<{ revoked: boolean }>(
      `/api/users/${encodeURIComponent(userId)}/revoke-sessions`,
      { method: 'POST', csrf }
    ),

  saveGroup: (payload: { id: string; name: string; multiplier: string }, csrf?: string) =>
    requestJSON<{ ok: boolean }>('/ui/api/group', {
      method: 'POST',
      body: payload,
      csrf,
    }),

  saveCredential: (
    payload: {
      version: number;
      id: string;
      alias_name: string;
      alias_email: string;
      group_id: string;
      status: string;
      egress_mode: string;
      proxy_url: string;
      max_concurrency?: number;
      priority?: number;
      models: string[];
    },
    csrf?: string
  ) =>
    requestJSON<CredentialRow>('/ui/api/credential', {
      method: 'POST',
      body: payload,
      csrf,
    }),

  createCredentialManual: (
    payload: {
      provider: string;
      billing_group_id: string;
      status: string;
      alias_name: string;
      alias_email: string;
      egress_mode: string;
      max_concurrency: number;
      priority: number;
      models: string[];
      secret: {
        access_token: string;
        refresh_token?: string;
        proxy_url?: string;
      };
    },
    csrf?: string
  ) =>
    requestJSON<CredentialRow>('/api/credentials', {
      method: 'POST',
      body: payload,
      csrf,
    }),

  batchCredentials: (
    payload: {
      action: 'enable' | 'disable' | 'set_group';
      ids: string[];
      group_id?: string;
    },
    csrf?: string
  ) =>
    requestJSON<{ updated: number; failed: string[] }>('/ui/api/credentials/batch', {
      method: 'POST',
      body: payload,
      csrf,
    }),

  deleteCredential: (id: string, version: number, csrf?: string) =>
    requestJSON<{ revoked: boolean }>(`/api/credentials/${encodeURIComponent(id)}`, {
      method: 'DELETE',
      body: { version },
      csrf,
    }),

  runQuotaSample: (id: string, key: string, csrf?: string) =>
    requestJSON<QuotaObservation>('/ui/api/sample', {
      method: 'POST',
      body: { id, key },
      csrf,
    }),

  getQuotaHistory: (
    id: string,
    opts?: { before?: number; limit?: number; signal?: AbortSignal }
  ) => {
    const qs = new URLSearchParams({ id });
    if (opts?.before && opts.before > 0) qs.set('before', String(opts.before));
    if (opts?.limit && opts.limit > 0) qs.set('limit', String(opts.limit));
    return requestJSON<QuotaHistoryResponse>(`/ui/api/quota?${qs.toString()}`, {
      signal: opts?.signal,
    });
  },

  getEstimates: (
    id: string,
    opts?: {
      before?: number;
      limit?: number;
      validOnly?: boolean;
      group?: string;
      limitId?: string;
      windowKind?: string;
      signal?: AbortSignal;
    }
  ) => {
    const qs = new URLSearchParams({ id });
    if (opts?.before && opts.before > 0) qs.set('before', String(opts.before));
    if (opts?.limit && opts.limit > 0) qs.set('limit', String(opts.limit));
    if (opts?.validOnly) qs.set('valid_only', '1');
    if (opts?.group) qs.set('group', opts.group);
    if (opts?.limitId) qs.set('limit_id', opts.limitId);
    if (opts?.windowKind) qs.set('window_kind', opts.windowKind);
    return requestJSON<EstimatesResponse>(`/ui/api/estimates?${qs.toString()}`, {
      signal: opts?.signal,
    });
  },

  startOAuth: (
    payload: {
      alias: string;
      alias_email: string;
      group: string;
      egress: string;
      proxy_url: string;
      models: string[];
    },
    csrf?: string
  ) =>
    requestJSON<OAuthJobStatus>('/ui/api/oauth/start', {
      method: 'POST',
      body: payload,
      csrf,
    }),

  getOAuthJob: (id: string) =>
    requestJSON<OAuthJobStatus>(`/ui/api/oauth?id=${encodeURIComponent(id)}`),

  submitOAuthCode: (id: string, code: string, csrf?: string) =>
    requestJSON<OAuthJobStatus>('/ui/api/oauth/code', {
      method: 'POST',
      body: { id, code },
      csrf,
    }),

  cancelOAuthJob: (id: string, csrf?: string) =>
    requestJSON<OAuthJobStatus>('/ui/api/oauth/cancel', {
      method: 'POST',
      body: { id },
      csrf,
    }),

  getAPIKeys: (user?: string) => requestJSON<{ keys: APIKey[] }>(keyPath(user)),
  createAPIKey: (label: string, csrf: string, user?: string) => requestJSON<{ key: APIKey; api_key: string }>(keyPath(user), { method: 'POST', body: { label }, csrf }),
  revokeAPIKey: (key: string, csrf: string, user?: string) => requestJSON<{ revoked: boolean }>(`${keyPath(user)}/${encodeURIComponent(key)}`, { method: 'DELETE', csrf }),

};

export interface ModelNameMapping { source_model: string; target_model: string }
export interface CustomModelPrice { model_name: string; prices: Record<string,string>; context: number; output: number }
export interface ModelPriceView { model_name: string; original_default?: { prices: Record<string,string>; context:number; output:number }; custom?: CustomModelPrice; effective?: { prices: Record<string,string>; context:number; output:number }; source: string; matched_rule?: string; mapped_to?: string; auto_matched_to?: string }

export {
  formatCumulativePercent,
  formatEstimateInteger,
  formatNanos,
  formatNanosFixed,
  formatNanosInteger,
  formatPercentFromFraction,
  formatRationalDecimal,
  formatRationalFixed,
  formatResetCountdown,
  formatShortLocalTime,
  formatSignedNanosFixed,
  formatStdDevFromVariance,
  formatUsd,
  makeBucketKey,
  normalizeWindowKind,
  parseRational,
  pickDefaultBucketKey,
  rationalToNumber,
  type NormalizedWindowKind,
} from './format';

export function formatUtcTime(unixSeconds: number): string {
  if (!unixSeconds) return '—';
  return new Date(unixSeconds * 1000).toISOString().replace('T', ' ').slice(0, 19) + ' UTC';
}

export function formatUtcMs(unixMs: number): string {
  if (!unixMs) return '—';
  return new Date(unixMs).toISOString().replace('T', ' ').slice(0, 19) + ' UTC';
}

export function randomKey(prefix = 'ui'): string {
  const bytes = new Uint8Array(6);
  crypto.getRandomValues(bytes);
  const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
  return `${prefix}-${Date.now().toString(36)}-${hex}`;
}

export interface APIKey { id: string; user_id: string; prefix: string; label: string; scope: 'client_only'; created_at: number; revoked_at: number | null }
function keyPath(user?: string) { return user ? `/api/users/${encodeURIComponent(user)}/api-keys` : '/api/me/api-keys'; }
