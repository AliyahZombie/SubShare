// Package estimator computes conditional gateway-observable subscription values.
package estimator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/AliyahZombie/SubShare/internal/billing"
	"github.com/AliyahZombie/SubShare/internal/metering"
	"github.com/AliyahZombie/SubShare/internal/modelname"
	"github.com/AliyahZombie/SubShare/internal/pricing"
	"github.com/AliyahZombie/SubShare/internal/quota"
	"github.com/AliyahZombie/SubShare/internal/store"
)

const Meaning = "conditional gateway-observable value; external direct use contamination unknown; not subscription price, wallet balance or multiplier revenue"

type Source struct {
	Attempt        string           `json:"attempt_id"`
	Revision       int64            `json:"revision"`
	Group          string           `json:"quota_group"`
	BindingVersion int64            `json:"binding_version"`
	Price          billing.Snapshot `json:"frozen_snapshot"`
	Usage          metering.Usage   `json:"usage"`
	USD            string           `json:"usd_base"`
	Reason         string           `json:"reason"`
	Start, End     int64
}

type Sample struct {
	Sequence      int64    `json:"sequence"`
	Credential    string   `json:"credential_id"`
	Group         string   `json:"quota_group"`
	Limit         string   `json:"limit_id"`
	WindowKind    string   `json:"window_kind"`
	Window        string   `json:"window_id"`
	From, To      string
	FromAt        int64    `json:"from_at_ms,omitempty"`
	At            int64    `json:"observed_at_ms"`
	Delta         string   `json:"delta_u"`
	USD           string   `json:"usd_base"`
	Value         *string  `json:"window_value_usd"`
	PerUnit       *string  `json:"unit_value_usd"`
	Reason        string   `json:"exclusion_reason"`
	Mix           string   `json:"model_mix"`
	PriceVersion  string   `json:"price_version"`
	Sources       []Source `json:"sources"`
	Contamination string   `json:"external_use"`
}

func rat(s string) *big.Rat { r, _ := new(big.Rat).SetString(s); return r }
func encoded(v any) string  { b, _ := json.Marshal(v); return string(b) }
func hash(s string) string  { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func USD(p pricing.Snapshot, u metering.Usage) (*big.Rat, error) {
	if !u.Final {
		return nil, errors.New("estimator.USD: usage snapshot is not marked final")
	}
	return usdFromCounts(p, u)
}

func usdObserved(p pricing.Snapshot, u metering.Usage) (*big.Rat, error) {
	if u.Prompt == nil || u.Input == nil || u.Cache == nil {
		return nil, errors.New("estimator.usdObserved: usage snapshot is missing required prompt/input/cache fields")
	}
	normalized := u
	if normalized.Candidates == nil {
		normalized.Candidates = metering.Ptr(0)
	}
	if normalized.Thoughts == nil {
		normalized.Thoughts = metering.Ptr(0)
	}
	if normalized.Total == nil {
		total := *normalized.Prompt + *normalized.Candidates + *normalized.Thoughts
		normalized.Total = &total
	}
	return usdFromCounts(p, normalized)
}

func usdFromCounts(p pricing.Snapshot, u metering.Usage) (*big.Rat, error) {
	if u.Prompt == nil || u.Input == nil || u.Cache == nil || u.Candidates == nil || u.Thoughts == nil || u.Total == nil {
		return nil, errors.New("estimator.usdFromCounts: usage snapshot is missing required token count fields")
	}
	if *u.Prompt < 0 || *u.Input < 0 || *u.Cache < 0 || *u.Candidates < 0 || *u.Thoughts < 0 || *u.Total < 0 ||
		*u.Prompt != *u.Input+*u.Cache || *u.Prompt+*u.Candidates+*u.Thoughts > *u.Total {
		return nil, errors.New("estimator.usdFromCounts: usage token counts are negative or fail prompt/total consistency")
	}
	if err := pricing.Required(p.Model, p.Mapping); err != nil {
		return nil, fmt.Errorf("estimator.usdFromCounts: model %q missing required pricing configuration: %w", p.Model.Canonical, err)
	}
	prices, _ := p.Model.At(*u.Prompt)
	if _, ok := prices["cache_read"]; !ok && p.Mapping.CacheInInput {
		prices["cache_read"] = prices["input"]
	}
	if _, ok := prices["reasoning"]; !ok && p.Mapping.ThoughtsInOutput {
		prices["reasoning"] = prices["output"]
	}
	sum := new(big.Rat)
	for k, n := range map[string]*int64{"input": u.Input, "cache_read": u.Cache, "output": u.Candidates, "reasoning": u.Thoughts} {
		r := rat(prices[k])
		if r == nil || r.Sign() < 0 {
			return nil, fmt.Errorf("estimator.usdFromCounts: missing or negative price rate for bucket %q on model %q", k, p.Model.Canonical)
		}
		sum.Add(sum, new(big.Rat).Mul(r, new(big.Rat).SetInt64(*n)))
	}
	return sum.Quo(sum, big.NewRat(1000000, 1)), nil
}

func isFullStart(x quota.Snapshot) bool {
	if x.WindowID != "unknown" || x.Total == "" || x.Remaining == "" {
		return false
	}
	rem, tot := rat(x.Remaining), rat(x.Total)
	return rem != nil && tot != nil && tot.Sign() > 0 && rem.Cmp(tot) == 0
}

func parseResetAt(resetAt, windowID string) int64 {
	for _, raw := range []string{resetAt, windowID} {
		if raw == "" || raw == "unknown" {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

func inferSampleWindowKind(windowKind, limit, windowID string, at int64) string {
	return quota.InferWindowKind(windowKind, limit, "", at, parseResetAt("", windowID))
}

func Compute(a, b quota.Observation, x, y quota.Snapshot, sources []Source) Sample {
	windowKind := quota.InferWindowKind(y.Window, y.Limit, "", b.SourceAt, parseResetAt(y.ResetAt, y.WindowID))
	s := Sample{
		Credential:    b.Credential,
		Group:         y.Group,
		Limit:         y.Limit,
		WindowKind:    windowKind,
		Window:        y.WindowID,
		From:          a.ID,
		To:            b.ID,
		FromAt:        a.SourceAt,
		At:            b.SourceAt,
		USD:           "0",
		Sources:       sources,
		Contamination: "unknown",
	}
	reject := func(reason string) Sample { s.Reason = reason; return s }
	if a.Status != "success" || b.Status != "success" {
		return reject("observation_failed")
	}
	if a.Credential != b.Credential {
		return reject("credential_changed")
	}
	if x.Disabled || y.Disabled {
		return reject("disabled")
	}
	if x.Group != y.Group || x.Limit != y.Limit || x.Unit != y.Unit || x.Total != y.Total {
		return reject("group_or_limit_changed")
	}
	if a.SourceAt >= b.SourceAt {
		return reject("non_increasing_time")
	}
	freshFullStart := isFullStart(x) && y.WindowID != "unknown" && y.WindowID != ""
	if y.WindowID == "unknown" || y.WindowID == "" || (x.WindowID == "unknown" && !freshFullStart) {
		return reject("window_generation_unknown")
	}
	if !freshFullStart && x.WindowID != y.WindowID {
		return reject("window_reset")
	}
	// An observed reset must still be in the future at the end of this interval.
	if y.ResetAt != "" {
		t, e := time.Parse(time.RFC3339Nano, y.ResetAt)
		if e != nil || t.UnixMilli() <= b.SourceAt {
			return reject("window_boundary_unattributable")
		}
	}
	d := new(big.Rat).Sub(rat(x.Remaining), rat(y.Remaining))
	s.Delta = d.RatString()
	if d.Sign() <= 0 {
		return reject("nonpositive_delta_or_replenishment")
	}
	q := rat(y.Quantum)
	if q == nil || d.Cmp(q) <= 0 {
		return reject("quantization")
	}
	sum := new(big.Rat)
	mix := map[string]bool{}
	prices := map[string]bool{}
	valid := 0
	for _, v := range sources {
		if v.Reason == "different_group" || v.Reason == "unbilled_zero_cost" {
			continue
		}
		if v.Reason != "" {
			return reject(v.Reason)
		}
		r := rat(v.USD)
		if r == nil {
			return reject("invalid_usd")
		}
		sum.Add(sum, r)
		valid++
		mix[v.Price.Price.Mapping.Native+"@"+strconv.FormatInt(v.Price.Price.Mapping.Version, 10)] = true
		prices[v.Price.Price.CatalogHash] = true
	}
	if valid == 0 || sum.Sign() <= 0 {
		return reject("no_gateway_usage")
	}
	s.USD = sum.RatString()
	keys := func(m map[string]bool) string {
		var v []string
		for k := range m {
			v = append(v, k)
		}
		sort.Strings(v)
		return strings.Join(v, ",")
	}
	s.Mix = keys(mix)
	s.PriceVersion = keys(prices)
	value := new(big.Rat).Quo(sum, d)
	unit := value.RatString()
	s.PerUnit = &unit
	if y.Total != "" {
		value.Mul(value, rat(y.Total))
		v := value.RatString()
		s.Value = &v
	}
	return s
}

type BucketSummary struct {
	Group          string `json:"quota_group"`
	Limit          string `json:"limit_id"`
	WindowKind     string `json:"window_kind"`
	N              int    `json:"n"`
	ExcludedCount  int    `json:"excluded_count"`
	TotalUSD       string `json:"total_usd"`
	TotalDeltaU    string `json:"total_delta_u"`
	PooledValueUSD string `json:"pooled_value_usd"`
	MeanUSD        string `json:"mean_usd"`
	MedianUSD      string `json:"median_usd"`
	Variance       string `json:"variance"`
	LatestFromAt   int64  `json:"latest_from_at"`
	LatestToAt     int64  `json:"latest_to_at"`
}

type Summary struct {
	N              int             `json:"n"`
	Mean           *string         `json:"mean_usd"`
	Variance       *string         `json:"population_variance_usd_squared"`
	PooledValueUSD *string         `json:"pooled_value_usd"`
	Buckets        []BucketSummary `json:"buckets"`
	Meaning        string          `json:"meaning"`
}

type bucketKey struct {
	group, limit, windowKind string
}

type bucketAcc struct {
	key            bucketKey
	n              int
	excluded       int
	vals           []*big.Rat
	sumVal         *big.Rat
	sumSq          *big.Rat
	totalUSD       *big.Rat
	totalDelta     *big.Rat
	totalNormDelta *big.Rat
	hasValidTime   bool
	validFromAt    int64
	validToAt      int64
	hasAnyTime     bool
	anyFromAt      int64
	anyToAt        int64
}

type bucketCollector struct {
	byKey map[bucketKey]*bucketAcc
}

func newBucketCollector() *bucketCollector {
	return &bucketCollector{byKey: map[bucketKey]*bucketAcc{}}
}

func (c *bucketCollector) add(group, limit, windowKind string, fromAt, toAt int64, reason string, deltaStr, usdStr string, valuePtr, perUnitPtr *string) bool {
	k := bucketKey{group: group, limit: limit, windowKind: windowKind}
	acc, ok := c.byKey[k]
	if !ok {
		acc = &bucketAcc{
			key:            k,
			sumVal:         new(big.Rat),
			sumSq:          new(big.Rat),
			totalUSD:       new(big.Rat),
			totalDelta:     new(big.Rat),
			totalNormDelta: new(big.Rat),
		}
		c.byKey[k] = acc
	}
	if !acc.hasAnyTime || toAt > acc.anyToAt {
		acc.hasAnyTime = true
		acc.anyFromAt = fromAt
		acc.anyToAt = toAt
	}
	if reason != "" || valuePtr == nil {
		acc.excluded++
		return false
	}
	val := rat(*valuePtr)
	if val == nil {
		acc.excluded++
		return false
	}
	acc.n++
	acc.vals = append(acc.vals, val)
	acc.sumVal.Add(acc.sumVal, val)
	acc.sumSq.Add(acc.sumSq, new(big.Rat).Mul(val, val))
	if !acc.hasValidTime || toAt > acc.validToAt {
		acc.hasValidTime = true
		acc.validFromAt = fromAt
		acc.validToAt = toAt
	}
	usd := rat(usdStr)
	delta := rat(deltaStr)
	if usd != nil && delta != nil && delta.Sign() > 0 {
		acc.totalUSD.Add(acc.totalUSD, usd)
		acc.totalDelta.Add(acc.totalDelta, delta)
		total := big.NewRat(1, 1)
		if perUnitPtr != nil {
			if pu := rat(*perUnitPtr); pu != nil && pu.Sign() > 0 {
				total = new(big.Rat).Quo(val, pu)
			}
		}
		if total.Sign() > 0 {
			acc.totalNormDelta.Add(acc.totalNormDelta, new(big.Rat).Quo(delta, total))
		}
	}
	return true
}

func windowKindRank(kind string) int {
	switch kind {
	case "weekly":
		return 0
	case "5h":
		return 1
	default:
		return 2
	}
}

func (c *bucketCollector) finalize() ([]BucketSummary, Summary) {
	buckets := make([]BucketSummary, 0, len(c.byKey))
	for _, acc := range c.byKey {
		bs := BucketSummary{
			Group:         acc.key.group,
			Limit:         acc.key.limit,
			WindowKind:    acc.key.windowKind,
			N:             acc.n,
			ExcludedCount: acc.excluded,
			TotalUSD:      "0",
			TotalDeltaU:   "0",
		}
		if acc.hasValidTime {
			bs.LatestFromAt = acc.validFromAt
			bs.LatestToAt = acc.validToAt
		} else if acc.hasAnyTime {
			bs.LatestFromAt = acc.anyFromAt
			bs.LatestToAt = acc.anyToAt
		}
		if acc.n > 0 {
			nRat := big.NewRat(int64(acc.n), 1)
			mean := new(big.Rat).Quo(acc.sumVal, nRat)
			variance := new(big.Rat).Sub(new(big.Rat).Quo(acc.sumSq, nRat), new(big.Rat).Mul(mean, mean))
			bs.MeanUSD = mean.RatString()
			bs.Variance = variance.RatString()

			sorted := append([]*big.Rat(nil), acc.vals...)
			sort.Slice(sorted, func(i, j int) bool { return sorted[i].Cmp(sorted[j]) < 0 })
			if len(sorted)%2 == 1 {
				bs.MedianUSD = sorted[len(sorted)/2].RatString()
			} else {
				mid := new(big.Rat).Add(sorted[len(sorted)/2-1], sorted[len(sorted)/2])
				mid.Quo(mid, big.NewRat(2, 1))
				bs.MedianUSD = mid.RatString()
			}

			bs.TotalUSD = acc.totalUSD.RatString()
			bs.TotalDeltaU = acc.totalDelta.RatString()
			if acc.totalNormDelta.Sign() > 0 {
				bs.PooledValueUSD = new(big.Rat).Quo(acc.totalUSD, acc.totalNormDelta).RatString()
			} else {
				bs.PooledValueUSD = bs.MeanUSD
			}
		}
		buckets = append(buckets, bs)
	}
	sort.Slice(buckets, func(i, j int) bool {
		if buckets[i].Group != buckets[j].Group {
			return buckets[i].Group < buckets[j].Group
		}
		ri, rj := windowKindRank(buckets[i].WindowKind), windowKindRank(buckets[j].WindowKind)
		if ri != rj {
			return ri < rj
		}
		return buckets[i].Limit < buckets[j].Limit
	})

	sum := Summary{Buckets: buckets, Meaning: Meaning}
	var validBuckets []BucketSummary
	for _, b := range buckets {
		if b.N > 0 {
			sum.N += b.N
			validBuckets = append(validBuckets, b)
		}
	}
	// Never mix distinct buckets (e.g. weekly + 5h or different groups/limits) into
	// a single scalar estimate. Populate legacy scalar fields only when all valid
	// samples belong to one bucket.
	if len(validBuckets) == 1 {
		b := validBuckets[0]
		mean, variance, pooled := b.MeanUSD, b.Variance, b.PooledValueUSD
		sum.Mean = &mean
		sum.Variance = &variance
		sum.PooledValueUSD = &pooled
	}
	return buckets, sum
}

type spanRange struct {
	fromAt, toAt int64
}

func isSupersededSpan(seen map[bucketKey][]spanRange, bk bucketKey, fromAt, toAt int64) bool {
	if fromAt <= 0 || toAt <= fromAt {
		return false
	}
	for _, r := range seen[bk] {
		if r.fromAt <= fromAt && toAt <= r.toAt {
			return true
		}
	}
	return false
}

func recordValidSpan(seen map[bucketKey][]spanRange, bk bucketKey, fromAt, toAt int64) {
	if fromAt > 0 && toAt > fromAt {
		seen[bk] = append(seen[bk], spanRange{fromAt: fromAt, toAt: toAt})
	}
}

func (r Repository) Summary(ctx context.Context, id string, f Filter) (Summary, error) {
	q, args := r.filteredBaseQuery(id, f)
	rows, e := r.Store.Query(ctx, q, args...)
	if e != nil {
		return Summary{}, e
	}
	defer rows.Close()
	seen := map[dedupKey]struct{}{}
	validSpans := map[bucketKey][]spanRange{}
	col := newBucketCollector()
	for rows.Next() {
		var seq int64
		var raw string
		if e = rows.Scan(&seq, &raw); e != nil {
			return Summary{}, e
		}
		var ls liteSample
		if json.Unmarshal([]byte(raw), &ls) != nil {
			return Summary{}, fmt.Errorf("estimator.Summary: corrupt sample JSON at sequence %d for credential %s", seq, id)
		}
		ls.WindowKind = inferSampleWindowKind(ls.WindowKind, ls.Limit, ls.Window, ls.At)
		key := dedupKey{ls.Group, ls.Limit, ls.From, ls.To}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		if f.WindowKind != "" && !strings.EqualFold(ls.WindowKind, f.WindowKind) {
			continue
		}
		if f.Mix != "" && ls.Mix != f.Mix || f.Price != "" && ls.PriceVersion != f.Price {
			continue
		}
		bk := bucketKey{ls.Group, ls.Limit, ls.WindowKind}
		if ls.Reason == "" && ls.Value != nil && isSupersededSpan(validSpans, bk, ls.FromAt, ls.At) {
			continue
		}
		if col.add(ls.Group, ls.Limit, ls.WindowKind, ls.FromAt, ls.At, ls.Reason, ls.Delta, ls.USD, ls.Value, ls.PerUnit) {
			recordValidSpan(validSpans, bk, ls.FromAt, ls.At)
		}
	}
	if e = rows.Err(); e != nil {
		return Summary{}, e
	}
	_, out := col.finalize()
	return out, nil
}

func Average(samples []Sample) Summary {
	col := newBucketCollector()
	for _, s := range samples {
		wk := inferSampleWindowKind(s.WindowKind, s.Limit, s.Window, s.At)
		col.add(s.Group, s.Limit, wk, s.FromAt, s.At, s.Reason, s.Delta, s.USD, s.Value, s.PerUnit)
	}
	_, out := col.finalize()
	return out
}

type Repository struct{ Store *store.Store }

// Sources joins immutable prices and actual settlement, never wallet income.
// Include +1s tolerance on finished_at to account for whole-second truncation.
const sourceRange = ` FROM request_attempts a JOIN billing_reservations b ON b.attempt_id=a.id LEFT JOIN billing_settlements s ON s.attempt_id=a.id AND s.revision=b.revision WHERE a.credential_id=? AND a.created_at*1000<? AND (a.finished_at IS NULL OR (a.finished_at+1)*1000>?) ORDER BY a.id`

type revision struct {
	Attempt              string
	Start, End, Revision int64
	Code                 string
}

type attemptRecord struct {
	src      Source
	source   string
	complete string
}

func sourceBelongsToOtherGroup(v Source, group string, matcher modelname.Matcher) bool {
	if v.Group != "" {
		return v.Group != group
	}
	yFams := quota.GroupFamilies(group)
	if len(yFams) == 0 {
		return false
	}
	vf := quota.ModelFamily(v.Price.Price.Mapping.Native, matcher)
	if vf == "" && v.Price.Price.Model.Canonical != "" {
		vf = quota.ModelFamily(v.Price.Price.Model.Canonical, matcher)
	}
	if vf == "" {
		return false
	}
	for _, f := range yFams {
		if f == vf {
			return false
		}
	}
	return true
}

func sameCycle(a, b quota.Snapshot) bool {
	if a.Disabled || b.Disabled || a.Unit != b.Unit || a.Total != b.Total {
		return false
	}
	if a.WindowID == b.WindowID && a.WindowID != "unknown" && a.WindowID != "" {
		return true
	}
	if isFullStart(a) && (isFullStart(b) || (b.WindowID != "unknown" && b.WindowID != "")) {
		return true
	}
	return false
}

func (r Repository) Refresh(ctx context.Context, id string) error {
	return r.refresh(ctx, id, nil)
}

func (r Repository) refresh(ctx context.Context, id string, beforeCommit func()) error {
	history, e := quota.OrderedHistory(ctx, r.Store, id)
	if e != nil || len(history) < 2 {
		return e
	}
	var from, to int64
	successCount := 0
	for _, o := range history {
		if o.Status != "success" || o.SourceAt <= 0 {
			continue
		}
		if successCount == 0 {
			from, to = o.SourceAt, o.SourceAt
		} else {
			from = min(from, o.SourceAt)
			to = max(to, o.SourceAt)
		}
		successCount++
	}
	if successCount < 2 {
		return nil
	}
	bindings, e := quota.LoadBindings(ctx, r.Store.Query, id)
	if e != nil {
		return e
	}
	matcher, e := modelname.LoadMatcher(ctx, r.Store.Query)
	if e != nil {
		return e
	}
	rows, e := r.Store.Query(ctx, `SELECT a.id,a.created_at,COALESCE(a.finished_at,0),b.snapshot_json,COALESCE(s.revision,0),COALESCE(s.source,''),COALESCE(s.completeness,''),COALESCE(s.usage_json,'{}'),a.error_code`+sourceRange, id, to, from)
	if e != nil {
		return e
	}
	var versions []revision
	attempts := []attemptRecord{}
	for rows.Next() {
		var v Source
		var snap, usage, source, complete, code string
		if e = rows.Scan(&v.Attempt, &v.Start, &v.End, &snap, &v.Revision, &source, &complete, &usage, &code); e != nil {
			break
		}
		versions = append(versions, revision{v.Attempt, v.Start, v.End, v.Revision, code})
		v.Start *= 1000
		v.End *= 1000
		if json.Unmarshal([]byte(snap), &v.Price) != nil || json.Unmarshal([]byte(usage), &v.Usage) != nil {
			e = fmt.Errorf("estimator.Refresh: corrupt billing snapshot or usage JSON for attempt %s", v.Attempt)
			break
		}
		switch {
		case source == "none":
			// Unbilled 0-cost 4xx/5xx/pre-upstream error: never fail the interval.
			v.USD = "0"
			v.Reason = "unbilled_zero_cost"
		case source == "observed" && (complete == "final" || complete == "partial"):
			usd, err := usdObserved(v.Price.Price, v.Usage)
			if err != nil {
				v.Reason = err.Error()
			} else {
				v.USD = usd.RatString()
			}
		default:
			v.Reason = "estimated_or_unsettled"
		}
		attempts = append(attempts, attemptRecord{src: v, source: source, complete: complete})
	}
	if e == nil {
		e = rows.Err()
	}
	rows.Close()
	if e != nil {
		return e
	}

	for i := range attempts {
		att := &attempts[i]
		if att.src.Reason == "unbilled_zero_cost" {
			continue
		}
		b, err := quota.Resolve(bindings, matcher, att.src.Price.Price.Mapping.Native)
		if err != nil && b.Source != "manual" && att.src.Price.Price.Model.Canonical != "" {
			if b2, err2 := quota.Resolve(bindings, matcher, att.src.Price.Price.Model.Canonical); err2 == nil {
				b, err = b2, nil
			}
		}
		att.src.Group, att.src.BindingVersion = b.Group, b.Version
		if err != nil {
			att.src.Reason = "quota_group_unproven"
		}
	}

	type groupLimitKey struct {
		group, limit string
	}
	type obsPoint struct {
		obs  quota.Observation
		snap quota.Snapshot
	}
	bySeries := map[groupLimitKey][]obsPoint{}
	var seriesKeys []groupLimitKey
	for _, o := range history {
		if o.Status != "success" {
			continue
		}
		for _, snap := range o.Snapshots {
			k := groupLimitKey{snap.Group, snap.Limit}
			if _, exists := bySeries[k]; !exists {
				seriesKeys = append(seriesKeys, k)
			}
			bySeries[k] = append(bySeries[k], obsPoint{obs: o, snap: snap})
		}
	}
	sort.Slice(seriesKeys, func(i, j int) bool {
		if seriesKeys[i].group != seriesKeys[j].group {
			return seriesKeys[i].group < seriesKeys[j].group
		}
		return seriesKeys[i].limit < seriesKeys[j].limit
	})

	hasMidFlight := func(group string, at int64) bool {
		for _, att := range attempts {
			if att.src.Reason == "unbilled_zero_cost" {
				continue
			}
			if sourceBelongsToOtherGroup(att.src, group, matcher) {
				continue
			}
			// Unsettled / still-running request overlapping at:
			if att.src.End == 0 || att.source == "" {
				if att.src.Start < at && (att.src.End == 0 || att.src.End+1000 > at) {
					return true
				}
				continue
			}
			// Completed request genuinely straddling at (outside 1s truncation tolerance):
			if att.src.Start+1000 <= at && at < att.src.End {
				return true
			}
		}
		return false
	}

	hasRelevantUsage := func(group string, spanFrom, spanTo int64) bool {
		for _, att := range attempts {
			if att.src.Reason == "unbilled_zero_cost" {
				continue
			}
			if sourceBelongsToOtherGroup(att.src, group, matcher) {
				continue
			}
			if att.src.End > 0 && att.src.End > spanFrom && att.src.End <= spanTo {
				return true
			}
		}
		return false
	}

	buildSources := func(group string, spanFrom, spanTo int64) []Source {
		var ss []Source
		for _, att := range attempts {
			v := att.src
			if att.src.End == 0 || att.source == "" {
				// Still unsettled / in-flight overlapping the span:
				if v.Start < spanTo && (v.End == 0 || v.End+1000 > spanFrom) {
					if v.Reason == "unbilled_zero_cost" {
						ss = append(ss, v)
					} else if sourceBelongsToOtherGroup(v, group, matcher) {
						v.Reason = "different_group"
						ss = append(ss, v)
					} else {
						v.Reason = "boundary_unattributable"
						ss = append(ss, v)
					}
				}
				continue
			}
			// Completed & settled request: attribute cleanly by finished_at in (spanFrom, spanTo].
			if v.End > spanFrom && v.End <= spanTo {
				if v.Reason != "unbilled_zero_cost" && sourceBelongsToOtherGroup(v, group, matcher) {
					v.Reason = "different_group"
				}
				ss = append(ss, v)
			}
		}
		return ss
	}

	type evaluation struct {
		key    string
		sample Sample
	}
	var pending []evaluation
	emit := func(aObs, bObs quota.Observation, x, y quota.Snapshot) {
		ss := buildSources(y.Group, aObs.SourceAt, bObs.SourceAt)
		sample := Compute(aObs, bObs, x, y, ss)
		key := hash(aObs.ID + bObs.ID + y.Group + y.Limit + encoded(ss))
		pending = append(pending, evaluation{key, sample})
	}

	for _, k := range seriesKeys {
		pts := bySeries[k]
		if len(pts) < 2 {
			continue
		}
		anchor := 0
		for cur := 1; cur < len(pts); cur++ {
			aObs, x := pts[anchor].obs, pts[anchor].snap
			bObs, y := pts[cur].obs, pts[cur].snap

			if aObs.SourceAt >= bObs.SourceAt || x.Disabled || y.Disabled ||
				x.Unit != y.Unit || x.Total != y.Total || !sameCycle(x, y) {
				emit(aObs, bObs, x, y)
				anchor = cur
				continue
			}

			d := new(big.Rat).Sub(rat(x.Remaining), rat(y.Remaining))
			if d.Sign() < 0 {
				// Replenishment: record exclusion and advance anchor.
				emit(aObs, bObs, x, y)
				anchor = cur
				continue
			}

			hasNextInCycle := cur+1 < len(pts) &&
				pts[cur+1].obs.SourceAt > bObs.SourceAt &&
				sameCycle(y, pts[cur+1].snap) &&
				sameCycle(x, pts[cur+1].snap)

			if hasNextInCycle && hasMidFlight(y.Group, bObs.SourceAt) {
				// Intermediate observation has mid-flight request(s): merge forward.
				continue
			}

			q := rat(y.Quantum)
			measurableDrop := d.Sign() > 0 && q != nil && d.Cmp(q) > 0
			if !measurableDrop {
				if hasNextInCycle && hasRelevantUsage(y.Group, aObs.SourceAt, bObs.SourceAt) {
					// Upstream accounting lag (Δu == 0 despite gateway usage): merge forward.
					continue
				}
				emit(aObs, bObs, x, y)
				anchor = cur
				continue
			}

			emit(aObs, bObs, x, y)
			anchor = cur
		}
	}

	if len(pending) == 0 {
		return nil
	}
	if beforeCommit != nil {
		beforeCommit()
	}
	return r.Store.Write(ctx, func(tx *store.Tx) error {
		// Re-read the whole range to include attempts added while computing.
		current, e := tx.Rows(ctx, `SELECT a.id,a.created_at,COALESCE(a.finished_at,0),COALESCE(s.revision,0),a.error_code`+sourceRange, id, to, from)
		if e != nil {
			return e
		}
		defer current.Close()
		i := 0
		for current.Next() {
			var v revision
			if e = current.Scan(&v.Attempt, &v.Start, &v.End, &v.Revision, &v.Code); e != nil {
				return e
			}
			if i >= len(versions) || versions[i] != v {
				return nil
			}
			i++
		}
		if e = current.Err(); e != nil || i != len(versions) {
			return e
		}
		latest, e := quota.LoadBindings(ctx, tx.Rows, id)
		if e != nil || !reflect.DeepEqual(latest, bindings) {
			return e
		}
		m, e := modelname.LoadMatcher(ctx, tx.Rows)
		if e != nil || !reflect.DeepEqual(m, matcher) {
			return e
		}
		for _, p := range pending {
			s := p.sample
			if _, e = tx.Exec(ctx, "INSERT INTO estimator_samples(pair_key,credential_id,quota_group,limit_id,window_id,observed_at,sample_json) VALUES(?,?,?,?,?,?,?) ON CONFLICT(pair_key) DO NOTHING", p.key, id, s.Group, s.Limit, s.Window, s.At, encoded(s)); e != nil {
				return e
			}
		}
		return nil
	})
}

type Filter struct {
	Group, Limit, Window, WindowKind, Mix, Price string
	From, To, Before                             int64
	LimitRows                                    int
}

type dedupKey struct {
	group, limit, from, to string
}

type liteSample struct {
	Sequence      int64             `json:"sequence"`
	Credential    string            `json:"credential_id"`
	Group         string            `json:"quota_group"`
	Limit         string            `json:"limit_id"`
	WindowKind    string            `json:"window_kind"`
	Window        string            `json:"window_id"`
	From, To      string
	FromAt        int64             `json:"from_at_ms,omitempty"`
	At            int64             `json:"observed_at_ms"`
	Delta         string            `json:"delta_u"`
	USD           string            `json:"usd_base"`
	Value         *string           `json:"window_value_usd"`
	PerUnit       *string           `json:"unit_value_usd"`
	Reason        string            `json:"exclusion_reason"`
	Mix           string            `json:"model_mix"`
	PriceVersion  string            `json:"price_version"`
	Sources       []json.RawMessage `json:"sources"`
	Contamination string            `json:"external_use"`
}

// UISample is a lightweight projection of Sample without the large per-attempt
// billing snapshot payload, suitable for console display and pagination.
type UISample struct {
	Sequence      int64   `json:"sequence"`
	Credential    string  `json:"credential_id"`
	Group         string  `json:"quota_group"`
	Limit         string  `json:"limit_id"`
	WindowKind    string  `json:"window_kind"`
	Window        string  `json:"window_id"`
	FromAt        int64   `json:"from_at_ms,omitempty"`
	At            int64   `json:"observed_at_ms"`
	Delta         string  `json:"delta_u"`
	USD           string  `json:"usd_base"`
	Value         *string `json:"window_value_usd"`
	PerUnit       *string `json:"unit_value_usd"`
	Reason        string  `json:"exclusion_reason"`
	Mix           string  `json:"model_mix"`
	PriceVersion  string  `json:"price_version"`
	SourceCount   int     `json:"source_count"`
	Contamination string  `json:"external_use"`
}

// UIReport bundles the aggregate summary, per-bucket summaries, exclusion
// breakdown, chart points, and one cursor-paginated slice of lightweight
// samples in a single DB pass.
type UIReport struct {
	Samples         []UISample      `json:"samples"`
	NextBefore      int64           `json:"next_before"`
	HasMore         bool            `json:"has_more"`
	Summary         Summary         `json:"summary"`
	Buckets         []BucketSummary `json:"buckets"`
	Total           int             `json:"total"`
	ExclusionCounts map[string]int  `json:"exclusion_counts"`
	ValidPoints     []UISample      `json:"valid_points"`
}

func (ls liteSample) toUI() UISample {
	return UISample{
		Sequence:      ls.Sequence,
		Credential:    ls.Credential,
		Group:         ls.Group,
		Limit:         ls.Limit,
		WindowKind:    ls.WindowKind,
		Window:        ls.Window,
		FromAt:        ls.FromAt,
		At:            ls.At,
		Delta:         ls.Delta,
		USD:           ls.USD,
		Value:         ls.Value,
		PerUnit:       ls.PerUnit,
		Reason:        ls.Reason,
		Mix:           ls.Mix,
		PriceVersion:  ls.PriceVersion,
		SourceCount:   len(ls.Sources),
		Contamination: ls.Contamination,
	}
}

func (r Repository) filteredBaseQuery(id string, f Filter) (string, []any) {
	q := `SELECT sequence,sample_json FROM estimator_samples WHERE credential_id=?`
	args := []any{id}
	for _, v := range []struct{ key, val string }{{"quota_group", f.Group}, {"limit_id", f.Limit}, {"window_id", f.Window}} {
		if v.val != "" {
			q += " AND " + v.key + "=?"
			args = append(args, v.val)
		}
	}
	if f.From > 0 {
		q += " AND observed_at>=?"
		args = append(args, f.From)
	}
	if f.To > 0 {
		q += " AND observed_at<=?"
		args = append(args, f.To)
	}
	q += " ORDER BY sequence DESC"
	return q, args
}

func (r Repository) UIReport(ctx context.Context, id string, before int64, limit int, validOnly bool) (UIReport, error) {
	return r.UIReportFiltered(ctx, id, Filter{Before: before, LimitRows: limit}, validOnly)
}

func (r Repository) UIReportFiltered(ctx context.Context, id string, f Filter, validOnly bool) (UIReport, error) {
	limit := f.LimitRows
	if limit == 0 {
		limit = 20
	}
	if limit < 1 || limit > 200 {
		return UIReport{}, fmt.Errorf("estimator.UIReport: page_size %d out of allowed range [1, 200]", limit)
	}
	q, args := r.filteredBaseQuery(id, f)
	rows, e := r.Store.Query(ctx, q, args...)
	if e != nil {
		return UIReport{}, e
	}
	defer rows.Close()
	report := UIReport{
		Samples:         []UISample{},
		Summary:         Summary{Buckets: []BucketSummary{}, Meaning: Meaning},
		Buckets:         []BucketSummary{},
		ExclusionCounts: map[string]int{},
		ValidPoints:     []UISample{},
	}
	seen := map[dedupKey]struct{}{}
	validSpans := map[bucketKey][]spanRange{}
	col := newBucketCollector()
	perBucketPoints := map[bucketKey]int{}
	const maxValidChartPointsPerBucket = 60
	for rows.Next() {
		var seq int64
		var raw string
		if e = rows.Scan(&seq, &raw); e != nil {
			return UIReport{}, e
		}
		var ls liteSample
		if json.Unmarshal([]byte(raw), &ls) != nil {
			return UIReport{}, fmt.Errorf("estimator.UIReport: corrupt sample JSON at sequence %d for credential %s", seq, id)
		}
		ls.Sequence = seq
		ls.WindowKind = inferSampleWindowKind(ls.WindowKind, ls.Limit, ls.Window, ls.At)
		key := dedupKey{ls.Group, ls.Limit, ls.From, ls.To}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		if f.WindowKind != "" && !strings.EqualFold(ls.WindowKind, f.WindowKind) {
			continue
		}
		if f.Mix != "" && ls.Mix != f.Mix || f.Price != "" && ls.PriceVersion != f.Price {
			continue
		}
		bk := bucketKey{ls.Group, ls.Limit, ls.WindowKind}
		if ls.Reason == "" && ls.Value != nil && isSupersededSpan(validSpans, bk, ls.FromAt, ls.At) {
			continue
		}
		report.Total++
		isValid := col.add(ls.Group, ls.Limit, ls.WindowKind, ls.FromAt, ls.At, ls.Reason, ls.Delta, ls.USD, ls.Value, ls.PerUnit)
		if ls.Reason != "" {
			report.ExclusionCounts[ls.Reason]++
		} else if isValid {
			recordValidSpan(validSpans, bk, ls.FromAt, ls.At)
			if perBucketPoints[bk] < maxValidChartPointsPerBucket {
				perBucketPoints[bk]++
				report.ValidPoints = append(report.ValidPoints, ls.toUI())
			}
		}
		if validOnly && !isValid {
			continue
		}
		if f.Before > 0 && seq >= f.Before {
			continue
		}
		if len(report.Samples) < limit {
			report.Samples = append(report.Samples, ls.toUI())
		} else {
			report.HasMore = true
		}
	}
	if e = rows.Err(); e != nil {
		return UIReport{}, e
	}
	if report.HasMore && len(report.Samples) > 0 {
		report.NextBefore = report.Samples[len(report.Samples)-1].Sequence
	}
	report.Buckets, report.Summary = col.finalize()
	return report, nil
}

func (r Repository) List(ctx context.Context, id string, f Filter) ([]Sample, error) {
	if f.LimitRows == 0 {
		f.LimitRows = 100
	}
	if f.LimitRows < 1 || f.LimitRows > 200 {
		return nil, fmt.Errorf("estimator.List: page_size %d out of allowed range [1, 200]", f.LimitRows)
	}
	q, args := r.filteredBaseQuery(id, f)
	rows, e := r.Store.Query(ctx, q, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	seen := map[dedupKey]struct{}{}
	out := []Sample{}
	for rows.Next() {
		var seq int64
		var raw string
		if e = rows.Scan(&seq, &raw); e != nil {
			return nil, e
		}
		var s Sample
		if json.Unmarshal([]byte(raw), &s) != nil {
			return nil, fmt.Errorf("estimator.List: corrupt sample JSON at sequence %d for credential %s", seq, id)
		}
		s.Sequence = seq
		s.WindowKind = inferSampleWindowKind(s.WindowKind, s.Limit, s.Window, s.At)
		key := dedupKey{s.Group, s.Limit, s.From, s.To}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		if f.Before > 0 && seq >= f.Before {
			continue
		}
		if f.WindowKind != "" && !strings.EqualFold(s.WindowKind, f.WindowKind) {
			continue
		}
		if f.Mix != "" && s.Mix != f.Mix || f.Price != "" && s.PriceVersion != f.Price {
			continue
		}
		out = append(out, s)
		if len(out) >= f.LimitRows {
			break
		}
	}
	return out, rows.Err()
}
