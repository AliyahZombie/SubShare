package pricing

import (
	"context"
	"github.com/AliyahZombie/SubShare/internal/testutil"
	"os"
	"strings"
	"testing"
	"time"
)

const fixture = `{"google":{"id":"google","models":{"gemini-fixture":{"id":"gemini-fixture","limit":{"context":1000000,"output":1000},"cost":{"input":1,"output":4,"cache_read":0,"tiers":[{"tier":{"type":"context","size":200000},"input":2,"output":8}],"context_over_200k":{"input":2,"output":8}}}}}}`

func TestCatalogUnitsTiersMissingPrice(t *testing.T) {
	c, e := Parse([]byte(fixture), time.Now())
	if e != nil {
		t.Fatal(e)
	}
	m := c.Models["google/gemini-fixture"]
	if len(m.Tiers) != 1 {
		t.Fatal("duplicated tier")
	}
	p, tier := m.At(200001)
	if tier != 200000 || p["input"] != "2" || p["cache_read"] != "0" {
		t.Fatal(p, tier)
	}
	if _, ok := p["cache_write"]; ok {
		t.Fatal("missing became zero")
	}
	p, _ = m.At(200000)
	if p["input"] != "1" {
		t.Fatal(p)
	}
	for _, bad := range []string{strings.Replace(fixture, `"input":1`, `"input":-1`, 1), strings.Replace(fixture, `"input":1`, `"input":null`, 1), strings.Replace(fixture, `"input":1`, `"input":NaN`, 1), strings.Repeat("x", CatalogLimit+1)} {
		if _, e := Parse([]byte(bad), time.Now()); e == nil {
			t.Fatal("bad accepted")
		}
	}
}
func TestLastGoodPriceSnapshot(t *testing.T) {
	s := testutil.Open(t, "sqlite")
	if e := s.Migrate(context.Background()); e != nil {
		t.Fatal(e)
	}
	r := Repository{s}
	c, e := r.Save(context.Background(), []byte(fixture), time.Unix(10, 0))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Save(context.Background(), []byte(`{}`), time.Now()); e == nil {
		t.Fatal("bad accepted")
	}
	old, e := r.Latest(context.Background())
	if e != nil || old.Hash != c.Hash || old.Age(time.Unix(20, 0)) != 10 {
		t.Fatal(old, e)
	}
	if _, e = s.DB.Exec("UPDATE pricing_catalogs SET source='changed'"); e == nil {
		t.Fatal("mutable snapshot")
	}
}
func TestOfficialCatalog(t *testing.T) {
	p := os.Getenv("SUBSHARE_PUBLIC_CATALOG")
	if p == "" {
		t.Skip("optional public network capture")
	}
	b, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	c, e := Parse(b, time.Now())
	if e != nil {
		t.Fatal(e)
	}
	t.Logf("official bytes=%d hash=%s manufacturers models=%d", len(b), c.Hash, len(c.Models))
}
func TestSyncOfficial(t *testing.T) {
	if os.Getenv("SUBSHARE_PUBLIC_CATALOG") == "" {
		t.Skip("optional public network sync")
	}
	s := testutil.Open(t, "sqlite")
	if e := s.Migrate(context.Background()); e != nil {
		t.Fatal(e)
	}
	c, e := (Repository{s}).Sync(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	t.Logf("live Sync hash=%s models=%d source=%s", c.Hash, len(c.Models), c.Source)
}
func TestRefreshSameHashAndMultipleTiers(t *testing.T) {
	s := testutil.Open(t, "sqlite")
	ctx := context.Background()
	if e := s.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	r := Repository{s}
	if _, e := r.Save(ctx, []byte(fixture), time.Unix(1, 0)); e != nil {
		t.Fatal(e)
	}
	if _, e := r.Save(ctx, []byte(fixture), time.Unix(20, 0)); e != nil {
		t.Fatal(e)
	}
	c, e := r.Latest(ctx)
	if e != nil || c.Age(time.Unix(21, 0)) != 1 {
		t.Fatal("refresh age", e, c.FetchedAt)
	}
	multi := strings.Replace(fixture, `"tiers":[`, `"tiers":[{"tier":{"type":"context","size":500000},"input":3,"output":9},`, 1)
	c, e = Parse([]byte(multi), time.Now())
	if e != nil {
		t.Fatal(e)
	}
	p, tier := c.Models["google/gemini-fixture"].At(500001)
	if tier != 500000 || p["input"] != "3" {
		t.Fatal(p, tier)
	}
	unknown := strings.Replace(fixture, `"input":1`, `"input":1,"new_billable_bucket":3`, 1)
	if _, e = Parse([]byte(unknown), time.Now()); e == nil {
		t.Fatal("unknown cost schema")
	}
}
func TestCatalogMalformedAndBoundedExponents(t *testing.T) {
	for _, price := range []string{`"1"`, `1e999999999`, `1e99`, `-1`, `null`} {
		b := strings.Replace(fixture, `"input":1`, `"input":`+price, 1)
		if _, e := Parse([]byte(b), time.Now()); e == nil {
			t.Fatal("invalid price accepted")
		}
	}
	b := strings.Replace(fixture, `"context_over_200k":{"input":2`, `"context_over_200k":{"input":2.0`, 1)
	if _, e := Parse([]byte(b), time.Now()); e != nil {
		t.Fatal("equivalent tier rejected", e)
	}
	dup := strings.Replace(fixture, `"input":1`, `"input":1,"input":0`, 1)
	if _, e := Parse([]byte(dup), time.Now()); e == nil {
		t.Fatal("duplicate keys")
	}
}
