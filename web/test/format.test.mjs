import assert from 'node:assert/strict';
import test from 'node:test';
import {
  COMPACT_MODEL_PREVIEW_LIMIT,
  formatCumulativePercent,
  formatEstimateInteger,
  formatNanos,
  formatNanosFixed,
  formatNanosInteger,
  formatPercentFromFraction,
  formatRationalDecimal,
  formatRationalFixed,
  formatResetCountdown,
  formatSignedNanosFixed,
  formatStdDevFromVariance,
  formatUsd,
  makeBucketKey,
  normalizeWindowKind,
  partitionCompactModels,
  pickDefaultBucketKey,
  rationalToNumber,
} from '../src/format.ts';

test('formatNanosFixed rounds balances to 2 decimal places without raw nanos or long tails', () => {
  assert.equal(formatNanosFixed('99912345678', 'CNY', 2), '99.91 CNY');
  assert.equal(formatNanosFixed('99915000000', 'CNY', 2), '99.92 CNY');
  assert.equal(formatNanosFixed('100000000000', 'CNY', 2), '100.00 CNY');
  assert.equal(formatNanosFixed('-99915000000', 'CNY', 2), '-99.92 CNY');
  assert.equal(formatNanosFixed('-1000', 'CNY', 2), '0.00 CNY');
  assert.equal(formatNanosFixed('0', 'USD', 2), '0.00 USD');
  assert.equal(formatNanosFixed(undefined, 'CNY', 2), '0.00 CNY');
  assert.equal(formatNanos('99912345678', 'CNY'), '99.912345678 CNY');
});

test('formatSignedNanosFixed applies signs cleanly without +0.00 or -0.00', () => {
  assert.equal(formatSignedNanosFixed('10000000000', 'CNY', 2), '+10.00 CNY');
  assert.equal(formatSignedNanosFixed('-87654321', 'CNY', 2), '-0.09 CNY');
  assert.equal(formatSignedNanosFixed('-1000', 'CNY', 2), '0.00 CNY');
  assert.equal(formatSignedNanosFixed('1000', 'CNY', 2), '0.00 CNY');
  assert.equal(formatSignedNanosFixed('0', 'CNY', 2), '0.00 CNY');
});

test('formatNanosInteger converts nanos by 1e9 into rounded integer amounts', () => {
  assert.equal(formatNanosInteger('120000000000', 'CNY'), '120 CNY');
  assert.equal(formatNanosInteger('120499999999', 'CNY'), '120 CNY');
  assert.equal(formatNanosInteger('120500000000', 'CNY'), '121 CNY');
  assert.equal(formatNanosInteger('-120500000000', 'CNY'), '-121 CNY');
  assert.equal(formatNanosInteger('-400000000', 'CNY'), '0 CNY');
});

test('formatEstimateInteger formats exact rational/decimal estimator values as rounded integers', () => {
  assert.equal(formatEstimateInteger('77/10', 'USD'), '8 USD');
  assert.equal(formatEstimateInteger('120375617/1000000', 'USD'), '120 USD');
  assert.equal(formatEstimateInteger('12050/100', 'USD'), '121 USD');
  assert.equal(formatEstimateInteger('120.49', 'CNY'), '120 CNY');
  assert.equal(formatEstimateInteger('0', 'USD'), '0 USD');
  assert.equal(formatEstimateInteger(null, 'USD'), '—');
  assert.equal(formatEstimateInteger(undefined, 'USD'), '—');
});

test('formatRationalFixed and formatRationalDecimal avoid raw rational strings', () => {
  assert.equal(formatRationalFixed('77/20', 2, 'USD'), '3.85 USD');
  assert.equal(formatRationalFixed('1234567/1000000000', 2, 'USD'), '0.00 USD');
  assert.equal(formatRationalFixed(null, 2, 'USD'), '—');
  assert.equal(formatRationalDecimal('1/2', 4), '0.5');
  assert.equal(formatRationalDecimal('1/3', 4), '0.3333');
  assert.equal(formatRationalDecimal('0', 4), '0');
});

test('partitionCompactModels caps inline preview and places extra models in expandable rest', () => {
  assert.equal(COMPACT_MODEL_PREVIEW_LIMIT, 2);
  assert.deepEqual(partitionCompactModels([]), { preview: [], rest: [] });
  assert.deepEqual(partitionCompactModels(['m1', 'm2']), {
    preview: ['m1', 'm2'],
    rest: [],
  });
  const many = Array.from({ length: 12 }, (_, i) => `model-${i + 1}`);
  const partitioned = partitionCompactModels(many);
  assert.deepEqual(partitioned.preview, ['model-1', 'model-2']);
  assert.equal(partitioned.rest.length, 10);
  assert.equal(partitioned.rest[0], 'model-3');
  assert.equal(partitioned.rest[9], 'model-12');
});

test('quota percentage, std dev, and reset countdown formatters handle exact rationals cleanly', () => {
  assert.equal(formatPercentFromFraction('9255592226982117/10000000000000000', 1), '92.6%');
  assert.equal(formatPercentFromFraction('1', 1), '100.0%');
  assert.equal(formatPercentFromFraction('0', 1), '0.0%');
  assert.equal(formatPercentFromFraction(null, 1), '—');
  assert.equal(rationalToNumber('1/4'), 0.25);
  assert.equal(formatStdDevFromVariance('144', 'USD'), '±12 USD');
  assert.equal(formatStdDevFromVariance(null, 'USD'), '—');
  const now = Date.parse('2026-12-13T10:00:00Z');
  assert.equal(formatResetCountdown('2026-12-18T15:00:00Z', now, 'zh'), '5天 5小时后重置');
  assert.equal(formatResetCountdown('2026-12-18T15:00:00Z', now, 'en'), 'Resets in 5d 5h');
  assert.equal(formatResetCountdown('2026-12-13T09:00:00Z', now, 'zh'), '即将重置');
});

test('bucket rational helpers format USD, cumulative percent (>100%), and pick default bucket', () => {
  assert.equal(formatUsd('120', 2), '$120.00');
  assert.equal(formatUsd('12000/100', 2), '$120.00');
  assert.equal(formatUsd('77/20', 2), '$3.85');
  assert.equal(formatUsd('-5/2', 2), '-$2.50');
  assert.equal(formatUsd('', 2), '—');
  assert.equal(formatUsd(null, 2), '—');

  assert.equal(formatCumulativePercent('1/5', 1), '20.0%');
  assert.equal(formatCumulativePercent('6/5', 1), '120.0%');
  assert.equal(formatCumulativePercent('0', 1), '0.0%');
  assert.equal(formatCumulativePercent('', 1), '—');

  assert.equal(normalizeWindowKind('weekly'), 'weekly');
  assert.equal(normalizeWindowKind('WEEKLY'), 'weekly');
  assert.equal(normalizeWindowKind('5h'), '5h');
  assert.equal(normalizeWindowKind('5H'), '5h');
  assert.equal(normalizeWindowKind(''), 'unknown');
  assert.equal(normalizeWindowKind('daily'), 'unknown');

  assert.equal(pickDefaultBucketKey([]), null);

  const b5h = { quota_group: 'Gemini', limit_id: 'gemini-5h', window_kind: '5h', n: 5 };
  const bWeekly = { quota_group: 'Gemini', limit_id: 'gemini-weekly', window_kind: 'weekly', n: 2 };
  const bWeeklyEmpty = { quota_group: 'Gemini', limit_id: 'gemini-weekly', window_kind: 'weekly', n: 0 };

  // Prefer valid weekly bucket even if 5h comes first
  assert.equal(pickDefaultBucketKey([b5h, bWeekly]), makeBucketKey(bWeekly));
  // Fall back to valid 5h bucket if weekly has n == 0
  assert.equal(pickDefaultBucketKey([bWeeklyEmpty, b5h]), makeBucketKey(b5h));
  // Fall back to first bucket when none have valid samples
  assert.equal(
    pickDefaultBucketKey([bWeeklyEmpty, { ...b5h, n: 0 }]),
    makeBucketKey(bWeeklyEmpty)
  );
});
