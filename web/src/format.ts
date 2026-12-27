const NANO_DECIMALS = 9;
const INT_PATTERN = /^-?\d+$/;
const DEC_PATTERN = /^(-?)(\d+)(?:\.(\d+))?$/;

function formatZero(decimals: number, currency?: string): string {
  const base = decimals > 0 ? `0.${'0'.repeat(decimals)}` : '0';
  return currency ? `${base} ${currency}` : base;
}

/**
 * Format exact int64 nanos string (10^-9) into a human-friendly decimal string
 * without any floating-point arithmetic, keeping full precision (min 2 decimals).
 */
export function formatNanos(raw: string | number | undefined, currency?: string): string {
  if (raw === undefined || raw === null || raw === '') return formatZero(2, currency);
  const str = String(raw).trim();
  if (!INT_PATTERN.test(str)) return formatZero(2, currency);
  const neg = str.startsWith('-');
  const digits = (neg ? str.slice(1) : str).replace(/^0+/, '') || '0';
  const padded = digits.padStart(NANO_DECIMALS + 1, '0');
  const intPart = padded.slice(0, -NANO_DECIMALS);
  const fracRaw = padded.slice(-NANO_DECIMALS);
  let frac = fracRaw.replace(/0+$/, '');
  if (frac.length < 2) frac = fracRaw.slice(0, 2);
  const formatted = `${neg && digits !== '0' ? '-' : ''}${intPart}.${frac}`;
  return currency ? `${formatted} ${currency}` : formatted;
}

/**
 * Format exact int64 nanos string (10^-9) rounded half-up to a fixed number of
 * decimal places (0..9) using pure BigInt arithmetic.
 */
export function formatNanosFixed(
  raw: string | number | undefined,
  currency?: string,
  decimals = 2
): string {
  const d = Math.max(0, Math.min(NANO_DECIMALS, Math.trunc(decimals)));
  if (raw === undefined || raw === null || raw === '') return formatZero(d, currency);
  const str = String(raw).trim();
  if (!INT_PATTERN.test(str)) return formatZero(d, currency);
  const val = BigInt(str);
  const neg = val < 0n;
  const abs = neg ? -val : val;
  const scale = 10n ** BigInt(NANO_DECIMALS - d);
  const rounded = d === NANO_DECIMALS ? abs : (abs + scale / 2n) / scale;
  const sign = neg && rounded > 0n ? '-' : '';
  let formatted: string;
  if (d === 0) {
    formatted = `${sign}${rounded.toString()}`;
  } else {
    const padded = rounded.toString().padStart(d + 1, '0');
    const intPart = padded.slice(0, -d);
    const fracPart = padded.slice(-d);
    formatted = `${sign}${intPart}.${fracPart}`;
  }
  return currency ? `${formatted} ${currency}` : formatted;
}

/**
 * Format signed int64 nanos rounded half-up to fixed decimals, prefixing '+'
 * for positive non-zero rounded values and avoiding '-0.00' / '+0.00'.
 */
export function formatSignedNanosFixed(
  raw: string | number | undefined,
  currency?: string,
  decimals = 2
): string {
  const formatted = formatNanosFixed(raw, currency, decimals);
  if (formatted.startsWith('-')) return formatted;
  const numeric = currency ? formatted.slice(0, -(currency.length + 1)) : formatted;
  if (/^0(?:\.0+)?$/.test(numeric)) return formatted;
  return `+${formatted}`;
}

/**
 * Convert exact int64 nanos (divide by 1e9) and format as a rounded integer
 * currency amount (e.g. "120 CNY"), never exposing raw nanos.
 */
export function formatNanosInteger(raw: string | number | undefined, currency?: string): string {
  return formatNanosFixed(raw, currency, 0);
}

export interface Rational {
  num: bigint;
  den: bigint;
}

/**
 * Parse an exact integer, decimal, or Go big.Rat fraction string ("a/b") into
 * a normalized BigInt rational with positive denominator.
 */
export function parseRational(raw: string | number | null | undefined): Rational | null {
  if (raw === undefined || raw === null) return null;
  const str = String(raw).trim();
  if (str === '') return null;
  const slash = str.indexOf('/');
  if (slash !== -1) {
    const numStr = str.slice(0, slash).trim();
    const denStr = str.slice(slash + 1).trim();
    if (!INT_PATTERN.test(numStr) || !INT_PATTERN.test(denStr)) return null;
    let num = BigInt(numStr);
    let den = BigInt(denStr);
    if (den === 0n) return null;
    if (den < 0n) {
      num = -num;
      den = -den;
    }
    return { num, den };
  }
  const m = DEC_PATTERN.exec(str);
  if (!m) return null;
  const sign = m[1] === '-' ? -1n : 1n;
  const intPart = m[2];
  const fracPart = m[3] ?? '';
  const den = 10n ** BigInt(fracPart.length);
  const num = sign * BigInt(intPart + fracPart);
  return { num, den };
}

/**
 * Format an exact rational/decimal string rounded half-up to fixed decimals.
 * Returns '—' when null/empty/unparseable.
 */
export function formatRationalFixed(
  raw: string | number | null | undefined,
  decimals = 2,
  currency?: string
): string {
  const r = parseRational(raw);
  if (!r) return '—';
  const d = Math.max(0, Math.trunc(decimals));
  const neg = r.num < 0n;
  const absNum = neg ? -r.num : r.num;
  const scaledNum = absNum * 10n ** BigInt(d);
  // Exact half-up rounding: floor((scaledNum / den) + 1/2) = (2*scaledNum + den) / (2*den)
  const rounded = (scaledNum * 2n + r.den) / (r.den * 2n);
  const sign = neg && rounded > 0n ? '-' : '';
  let formatted: string;
  if (d === 0) {
    formatted = `${sign}${rounded.toString()}`;
  } else {
    const padded = rounded.toString().padStart(d + 1, '0');
    const intPart = padded.slice(0, -d);
    const fracPart = padded.slice(-d);
    formatted = `${sign}${intPart}.${fracPart}`;
  }
  return currency ? `${formatted} ${currency}` : formatted;
}

/**
 * Format an estimator currency value (exact rational or decimal) as a rounded
 * integer currency amount (e.g. "120 USD"), returning '—' when unavailable.
 */
export function formatEstimateInteger(
  raw: string | number | null | undefined,
  currency?: string
): string {
  return formatRationalFixed(raw, 0, currency);
}

/**
 * Format a rational value as a compact decimal with up to maxDecimals digits
 * (trailing zeros stripped).
 */
export function formatRationalDecimal(
  raw: string | number | null | undefined,
  maxDecimals = 4
): string {
  const fixed = formatRationalFixed(raw, maxDecimals);
  if (fixed === '—' || !fixed.includes('.')) return fixed;
  return fixed.replace(/\.?0+$/, '');
}

/**
 * Convert an exact rational ("a/b") or decimal string into a JS number for
 * visualization (charts, progress bars, standard deviation). Returns null on invalid input.
 */
export function rationalToNumber(raw: string | number | null | undefined): number | null {
  const r = parseRational(raw);
  if (!r) return null;
  // Scale to 6 decimal places via BigInt before Number conversion to avoid overflow on huge fractions.
  const scaled = (r.num * 1_000_000n) / r.den;
  const val = Number(scaled) / 1_000_000;
  return Number.isFinite(val) ? val : null;
}

/**
 * Format a [0, 1] fraction rational string as a human-friendly percentage (e.g. "92.6%").
 */
export function formatPercentFromFraction(
  raw: string | number | null | undefined,
  decimals = 1
): string {
  const n = rationalToNumber(raw);
  if (n === null) return '—';
  const pct = Math.max(0, Math.min(100, n * 100));
  return `${pct.toFixed(decimals)}%`;
}

/**
 * Format a cumulative fraction rational string (which may exceed 1.0 across
 * multiple windows, e.g. "6/5" -> "120.0%") without clamping to 100%.
 */
export function formatCumulativePercent(
  raw: string | number | null | undefined,
  decimals = 1
): string {
  const n = rationalToNumber(raw);
  if (n === null) return '—';
  const pct = Math.max(0, n * 100);
  return `${pct.toFixed(decimals)}%`;
}

/**
 * Format an exact rational/decimal USD value as "$120.00" (or "-$12.34"),
 * returning '—' when null/empty/unparseable.
 */
export function formatUsd(
  raw: string | number | null | undefined,
  decimals = 2
): string {
  const fixed = formatRationalFixed(raw, decimals);
  if (fixed === '—') return '—';
  if (fixed.startsWith('-')) return `-$${fixed.slice(1)}`;
  return `$${fixed}`;
}

export type NormalizedWindowKind = 'weekly' | '5h' | 'unknown';

export function normalizeWindowKind(kind: string | null | undefined): NormalizedWindowKind {
  const norm = (kind ?? '').trim().toLowerCase();
  if (norm === 'weekly') return 'weekly';
  if (norm === '5h') return '5h';
  return 'unknown';
}

export function makeBucketKey(b: {
  quota_group: string;
  limit_id: string;
  window_kind?: string | null;
}): string {
  return `${b.quota_group}\0${b.limit_id}\0${normalizeWindowKind(b.window_kind)}`;
}

/**
 * Pick the default bucket to focus in estimator views: prefer the first bucket
 * with valid samples (n > 0) and window_kind === 'weekly', then any bucket with
 * n > 0, then the first bucket overall.
 */
export function pickDefaultBucketKey<
  T extends {
    quota_group: string;
    limit_id: string;
    window_kind?: string | null;
    n: number;
  },
>(buckets: readonly T[]): string | null {
  if (buckets.length === 0) return null;
  const weeklyValid = buckets.find(
    (b) => b.n > 0 && normalizeWindowKind(b.window_kind) === 'weekly'
  );
  if (weeklyValid) return makeBucketKey(weeklyValid);
  const anyValid = buckets.find((b) => b.n > 0);
  if (anyValid) return makeBucketKey(anyValid);
  return makeBucketKey(buckets[0]);
}

/**
 * Format standard deviation derived from a rational variance string (e.g. "±12 USD").
 */
export function formatStdDevFromVariance(
  varianceRaw: string | number | null | undefined,
  currency?: string
): string {
  const v = rationalToNumber(varianceRaw);
  if (v === null || v < 0) return '—';
  const sd = Math.round(Math.sqrt(v));
  return currency ? `±${sd} ${currency}` : `±${sd}`;
}

/**
 * Format an ISO reset timestamp into a concise relative countdown.
 */
export function formatResetCountdown(
  resetAtIso: string | undefined,
  nowMs: number,
  locale: 'zh' | 'en'
): string {
  if (!resetAtIso) return '—';
  const ts = Date.parse(resetAtIso);
  if (Number.isNaN(ts)) return resetAtIso;
  const diffMs = ts - nowMs;
  if (diffMs <= 0) return locale === 'zh' ? '即将重置' : 'Reset due';
  const totalMinutes = Math.floor(diffMs / 60_000);
  const days = Math.floor(totalMinutes / (60 * 24));
  const hours = Math.floor((totalMinutes % (60 * 24)) / 60);
  const mins = totalMinutes % 60;
  if (locale === 'zh') {
    if (days > 0) return `${days}天 ${hours}小时后重置`;
    if (hours > 0) return `${hours}小时 ${mins}分钟后重置`;
    return `${Math.max(1, mins)}分钟后重置`;
  }
  if (days > 0) return `Resets in ${days}d ${hours}h`;
  if (hours > 0) return `Resets in ${hours}h ${mins}m`;
  return `Resets in ${Math.max(1, mins)}m`;
}

/**
 * Format a unix millisecond timestamp into compact local "MM-DD HH:mm".
 */
export function formatShortLocalTime(unixMs: number): string {
  if (!unixMs) return '—';
  const d = new Date(unixMs);
  if (Number.isNaN(d.getTime())) return '—';
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

export const COMPACT_MODEL_PREVIEW_LIMIT = 2;

export function partitionCompactModels(
  models: readonly string[],
  limit = COMPACT_MODEL_PREVIEW_LIMIT
): { preview: string[]; rest: string[] } {
  const safeLimit = Math.max(0, Math.trunc(limit));
  return {
    preview: models.slice(0, safeLimit),
    rest: models.slice(safeLimit),
  };
}
