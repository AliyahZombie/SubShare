package quota

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/upstream"
)

var ErrBusy = errors.New("quota_sampler_busy")
var ErrFence = errors.New("quota_sampler_lease_lost")

type Reader interface {
	Read(context.Context, string, bool) (upstream.NativeSnapshot, error)
}
type Observation struct {
	AutoGroups    *SyncResult `json:"auto_groups,omitempty"`
	Sequence      int64       `json:"sequence"`
	ID            string      `json:"id"`
	Credential    string      `json:"credential_id"`
	Version       int64       `json:"credential_version"`
	Slot          string      `json:"slot"`
	ObservedAt    int64       `json:"observed_at_ms"`
	SourceAt      int64       `json:"source_at_ms"`
	Status        string      `json:"status"`
	Error         string      `json:"error_code"`
	NativeVersion string      `json:"native_version"`
	Structure     Structure   `json:"structure"`
	Snapshots     []Snapshot  `json:"snapshots"`
}
type Sampler struct {
	Store            *store.Store
	Reader           Reader
	Interval, Jitter time.Duration
	Now              func() time.Time
	AfterSample      func(context.Context, string) error
}

func (s *Sampler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}
func (s *Sampler) interval() time.Duration {
	if s.Interval > 0 {
		return s.Interval
	}
	return 10 * time.Minute
}

type lease struct {
	Owner, ID, Slot string
	Fence, Version  int64
}

func (s *Sampler) acquire(ctx context.Context, id, key string, manual bool) (lease, error) {
	l := lease{Owner: store.ID(), ID: id}
	now := s.now().UnixMilli()
	e := s.Store.Write(ctx, func(tx *store.Tx) error {
		var status string
		if e := tx.Row(ctx, "SELECT version,status FROM upstream_credentials WHERE id=? AND provider='agy'", id).Scan(&l.Version, &status); e != nil {
			return e
		}
		if status != "active" {
			return fmt.Errorf("%w: credential %q status is %q (expected active) for quota sampling", ErrBusy, id, status)
		}
		if _, e := tx.Exec(ctx, "INSERT INTO quota_schedules(credential_id) VALUES(?) ON CONFLICT(credential_id) DO NOTHING", id); e != nil {
			return e
		}
		var expires, due int64
		if e := tx.Row(ctx, "SELECT fence,expires_at,due_at FROM quota_schedules WHERE credential_id=?", id).Scan(&l.Fence, &expires, &due); e != nil {
			return e
		}
		if manual {
			if len(key) < 8 || len(key) > 128 {
				return fmt.Errorf("quota.acquire: manual sample idempotency_key length %d must be between 8 and 128", len(key))
			}
			h := sha256.Sum256([]byte(key))
			l.Slot = "manual:" + strconv.FormatUint(binary.BigEndian.Uint64(h[:8]), 16)
		} else {
			l.Slot = "scheduled:" + strconv.FormatInt(due, 10)
		}
		var n int
		if e := tx.Row(ctx, "SELECT count(*) FROM quota_observations WHERE credential_id=? AND slot=?", id, l.Slot).Scan(&n); e != nil {
			return e
		}
		if n != 0 {
			return fmt.Errorf("%w: quota sample slot %q already recorded for credential %q", ErrBusy, l.Slot, id)
		}
		if expires > now || (!manual && due > now) {
			return fmt.Errorf("%w: quota sampler lease already active or not yet due for credential %q", ErrBusy, id)
		}
		// Crashed owner left no result: preserve its failed observation before takeover.
		if expires != 0 {
			var owner string
			if e := tx.Row(ctx, "SELECT owner FROM quota_schedules WHERE credential_id=?", id).Scan(&owner); e != nil {
				return e
			}
			_, e := tx.Exec(ctx, "INSERT INTO quota_observations(id,credential_id,credential_version,slot,observed_at,source_at,status,error_code,native_version,structure_json,snapshots_json) VALUES(?,?,?,?,?,0,'failed','lease_expired','','{}','[]') ON CONFLICT(credential_id,slot) DO NOTHING", store.ID(), id, l.Version, "abandoned:"+owner, now)
			if e != nil {
				return e
			}
		}
		l.Fence++
		_, e := tx.Exec(ctx, "UPDATE quota_schedules SET owner=?,fence=?,expires_at=? WHERE credential_id=?", l.Owner, l.Fence, now+90000, id)
		return e
	})
	return l, e
}
func enc(v any) string { b, _ := json.Marshal(v); return string(b) }
func (s *Sampler) Sample(ctx context.Context, id, key string, manual bool) (Observation, error) {
	if manual {
		if len(key) < 8 || len(key) > 128 {
			return Observation{}, fmt.Errorf("quota.Sample: idempotency_key length %d must be between 8 and 128", len(key))
		}
		h := sha256.Sum256([]byte(key))
		slot := "manual:" + strconv.FormatUint(binary.BigEndian.Uint64(h[:8]), 16)
		if old, e := bySlot(ctx, s.Store, id, slot); e == nil {
			return old, nil
		} else if !errors.Is(e, sql.ErrNoRows) {
			return Observation{}, e
		}
	}
	l, e := s.acquire(ctx, id, key, manual)
	if e != nil {
		return Observation{}, e
	}
	o := Observation{ID: store.ID(), Credential: id, Version: l.Version, Slot: l.Slot, Status: "failed", Error: "native_quota_unavailable", Snapshots: []Snapshot{}}
	call, stop := context.WithTimeout(ctx, 65*time.Second)
	defer stop()
	if s.Reader != nil {
		v, err := s.Reader.Read(call, id, true)
		if v.CredentialVersion > 0 {
			o.Version = v.CredentialVersion
		}
		o.SourceAt = v.ObservedAt
		o.NativeVersion = v.NativeVersion
		if err == nil {
			srcAt := o.SourceAt
			if srcAt <= 0 {
				srcAt = s.now().UnixMilli()
			}
			o.Snapshots, o.Structure, err = NormalizeAt(v.Data, srcAt)
			if err == nil {
				o.Status = "success"
				o.Error = ""
			} else {
				o.Status = "unknown"
				o.Error = "unknown_quota_structure"
			}
		}
		// A broker error can carry a bounded type-only diagnostic, never native text.
		var diagnostic interface{ QuotaStructure() []byte }
		if errors.As(err, &diagnostic) {
			_ = json.Unmarshal(diagnostic.QuotaStructure(), &o.Structure)
		}
	}
	o.ObservedAt = s.now().UnixMilli()
	persist, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	e = s.Store.Write(persist, func(tx *store.Tx) error {
		var n int
		if e := tx.Row(persist, "SELECT count(*) FROM quota_schedules WHERE credential_id=? AND owner=? AND fence=? AND expires_at>?", id, l.Owner, l.Fence, o.ObservedAt).Scan(&n); e != nil {
			return e
		}
		if n != 1 {
			return fmt.Errorf("%w: quota sampler lease fence %d expired or superseded for credential %q", ErrFence, l.Fence, id)
		}
		// A concurrent OAuth token refresh bumps version while status remains active;
		// keep the valid observation under the refreshed active version. Only mark
		// failed if the credential was revoked, disabled, or deleted.
		var current int64
		var status string
		err := tx.Row(persist, "SELECT version,status FROM upstream_credentials WHERE id=?", id).Scan(&current, &status)
		if errors.Is(err, sql.ErrNoRows) {
			o.Status = "failed"
			o.Error = "credential_unavailable"
			o.Snapshots = []Snapshot{}
		} else if err != nil {
			return err
		} else if status != "active" {
			o.Status = "failed"
			o.Error = "credential_not_active"
			o.Snapshots = []Snapshot{}
		} else if current != o.Version {
			o.Version = current
		}
		if _, e := tx.Exec(persist, "INSERT INTO quota_observations(id,credential_id,credential_version,slot,observed_at,source_at,status,error_code,native_version,structure_json,snapshots_json) VALUES(?,?,?,?,?,?,?,?,?,?,?)", o.ID, id, o.Version, o.Slot, o.ObservedAt, o.SourceAt, o.Status, o.Error, o.NativeVersion, enc(o.Structure), enc(o.Snapshots)); e != nil {
			return e
		}
		if e := tx.Row(persist, "SELECT sequence FROM quota_observations WHERE id=?", o.ID).Scan(&o.Sequence); e != nil {
			return e
		}
		var failures int64
		if e := tx.Row(persist, "SELECT failures FROM quota_schedules WHERE credential_id=?", id).Scan(&failures); e != nil {
			return e
		}
		delay := s.interval()
		if o.Status != "success" {
			failures = min(failures+1, 6)
			delay *= time.Duration(int64(1) << failures)
		} else {
			failures = 0
		}
		jitter := time.Duration(0)
		if s.Jitter > 0 {
			h := sha256.Sum256([]byte(o.ID))
			jitter = time.Duration(binary.BigEndian.Uint64(h[:8]) % uint64(s.Jitter+1))
		}
		_, e := tx.Exec(persist, "UPDATE quota_schedules SET owner='',expires_at=0,due_at=?,failures=? WHERE credential_id=?", o.ObservedAt+(delay+jitter).Milliseconds(), failures, id)
		return e
	})
	if e == nil && o.Status == "success" {
		result, err := (Bindings{Store: s.Store}).Sync(persist, id, false)
		o.AutoGroups = &result
		if err != nil && !errors.Is(err, ErrUnproven) {
			slog.Warn("quota group sync failed", "error_code", "quota_sync_failed")
		}
	}
	if e == nil && s.AfterSample != nil {
		if err := s.AfterSample(persist, id); err != nil {
			slog.Warn("quota estimator refresh failed", "error_code", "estimate_refresh_failed")
		}
	}
	return o, e
}

func bySlot(ctx context.Context, s *store.Store, id, slot string) (Observation, error) {
	var o Observation
	var structure, snapshots string
	e := s.QueryRow(ctx, "SELECT sequence,id,credential_id,credential_version,slot,observed_at,source_at,status,error_code,native_version,structure_json,snapshots_json FROM quota_observations WHERE credential_id=? AND slot=?", id, slot).Scan(&o.Sequence, &o.ID, &o.Credential, &o.Version, &o.Slot, &o.ObservedAt, &o.SourceAt, &o.Status, &o.Error, &o.NativeVersion, &structure, &snapshots)
	if e != nil {
		return o, e
	}
	if json.Unmarshal([]byte(structure), &o.Structure) != nil || json.Unmarshal([]byte(snapshots), &o.Snapshots) != nil {
		return o, fmt.Errorf("%w: stored quota observation slot %q for credential %q contains corrupt JSON", ErrStructure, slot, id)
	}
	backfillObservationWindowKinds(&o)
	return o, nil
}

func backfillObservationWindowKinds(o *Observation) {
	for i := range o.Snapshots {
		if o.Snapshots[i].Window != "" && o.Snapshots[i].Window != "unknown" {
			continue
		}
		var resetAt int64
		if o.Snapshots[i].ResetAt != "" {
			if t, err := time.Parse(time.RFC3339Nano, o.Snapshots[i].ResetAt); err == nil {
				resetAt = t.UnixMilli()
			}
		}
		o.Snapshots[i].Window = InferWindowKind(o.Snapshots[i].Window, o.Snapshots[i].Limit, "", o.SourceAt, resetAt)
	}
}
func (s *Sampler) Tick(ctx context.Context) error {
	rows, e := s.Store.Query(ctx, "SELECT c.id FROM upstream_credentials c LEFT JOIN quota_schedules q ON q.credential_id=c.id WHERE c.provider='agy' AND c.status='active' AND c.backoff_until<=? AND (q.due_at IS NULL OR q.due_at<=?) ORDER BY c.id LIMIT 100", s.now().Unix(), s.now().UnixMilli())
	if e != nil {
		return e
	}
	var ids []string
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			break
		}
		ids = append(ids, id)
	}
	if e == nil {
		e = rows.Err()
	}
	rows.Close()
	if e != nil {
		return e
	}
	for _, id := range ids {
		if _, e = s.Sample(ctx, id, "", false); e != nil && !errors.Is(e, ErrBusy) {
			return e
		}
	}
	return nil
}
func (s *Sampler) Run(ctx context.Context) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		_ = s.Tick(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
func History(ctx context.Context, s *store.Store, id string, before int64, limit int) ([]Observation, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("quota.History: limit %d out of allowed range [1, 200]", limit)
	}
	if before == 0 {
		before = 1<<63 - 1
	}
	return readHistory(ctx, s, " AND sequence<? ORDER BY sequence DESC LIMIT ?", id, before, limit)
}

func OrderedHistory(ctx context.Context, s *store.Store, id string) ([]Observation, error) {
	return readHistory(ctx, s, " ORDER BY sequence", id)
}

func readHistory(ctx context.Context, s *store.Store, suffix string, args ...any) ([]Observation, error) {
	rows, e := s.Query(ctx, "SELECT sequence,id,credential_id,credential_version,slot,observed_at,source_at,status,error_code,native_version,structure_json,snapshots_json FROM quota_observations WHERE credential_id=?"+suffix, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Observation{}
	for rows.Next() {
		var o Observation
		var a, b string
		if e = rows.Scan(&o.Sequence, &o.ID, &o.Credential, &o.Version, &o.Slot, &o.ObservedAt, &o.SourceAt, &o.Status, &o.Error, &o.NativeVersion, &a, &b); e != nil {
			return nil, e
		}
		if json.Unmarshal([]byte(a), &o.Structure) != nil || json.Unmarshal([]byte(b), &o.Snapshots) != nil {
			return nil, fmt.Errorf("%w: quota history observation %s has corrupt JSON", ErrStructure, o.ID)
		}
		backfillObservationWindowKinds(&o)
		out = append(out, o)
	}
	return out, rows.Err()
}

var _ = sql.ErrNoRows

// Trigger never delays a credential save. Errors contain no native response data.
func (s *Sampler) Trigger(id string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		o, e := s.Sample(ctx, id, "save:"+store.ID(), true)
		if errors.Is(e, ErrBusy) {
			return
		}
		if e != nil || o.Status != "success" {
			slog.Warn("quota background sample deferred", "error_code", "quota_sample_unavailable")
		}
	}()
}
