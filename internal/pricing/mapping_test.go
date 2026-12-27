package pricing

import (
	"context"
	"github.com/AliyahZombie/SubShare/internal/testutil"
	"testing"
	"time"
)

func TestModelMappingUnknownModelEffortAliasRequiredBucketsModelMismatch(t *testing.T) {
	ctx := context.Background()
	s := testutil.Open(t, "sqlite")
	if e := s.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	r := Repository{s}
	if _, e := r.Save(ctx, []byte(fixture), time.Now()); e != nil {
		t.Fatal(e)
	}
	m := Mapping{Native: "fixture-hydrogen-low", Version: 1, Canonical: "google/gemini-fixture", Evidence: "fixture only; no native directory verification", Fixture: true, ResponseModels: []string{"gemini-fixture-version"}, ThoughtsInOutput: true, MaxOutput: 100}
	if e := r.AddMapping(ctx, m); e != nil {
		t.Fatal(e)
	}
	for _, n := range []string{"geminj-4-hygrogen", "fixture-hydrogen", "fixture-hydrogen-low"} {
		_, e := r.Resolve(ctx, n, false)
		if e == nil {
			t.Fatal("unverified native mapping")
		}
	}
	v, e := r.Resolve(ctx, m.Native, true)
	if e != nil || v.Matches("other-cheaper") {
		t.Fatal(v, e)
	}
	if !v.Matches("gemini-fixture-version") {
		t.Fatal("expected version")
	}
	v.Model.Prices = Prices{"input": "1", "output": "2"}
	if Required(v.Model, m) == nil {
		t.Fatal("cache free fallback")
	}
	m.CacheInInput = true
	if e := Required(v.Model, m); e != nil {
		t.Fatal(e)
	}
	m.ThoughtsInOutput = false
	if Required(v.Model, m) == nil {
		t.Fatal("missing reasoning free")
	}
	a, _ := r.Directory(ctx, false)
	b, _ := r.Directory(ctx, true)
	if len(a) != 0 || len(b) != 1 {
		t.Fatal("directory exposure")
	}
}

func TestCustomPricesAndNameMappings(t *testing.T) {
	ctx := context.Background()
	s := testutil.Attempt(t, "sqlite")
	r := Repository{s}
	if _, e := r.Save(ctx, []byte(fixture), time.Now()); e != nil {
		t.Fatal(e)
	}
	defaultOverride := CustomPrice{ModelName: "google/gemini-fixture", Context: 10000, Output: 100, Prices: Prices{"input": "9", "output": "11", "cache_read": "1", "reasoning": "2"}}
	if e := r.SaveCustomPrice(ctx, "root", defaultOverride); e != nil {
		t.Fatal(e)
	}
	defaultView, e := r.PriceDetails(ctx, defaultOverride.ModelName)
	if e != nil || defaultView.Original == nil || defaultView.Custom == nil || defaultView.Source != "custom" || defaultView.Original.Prices["input"] != "1" || defaultView.Effective.Prices["input"] != "9" {
		t.Fatalf("view=%+v original=%+v effective=%+v err=%v", defaultView, *defaultView.Original, *defaultView.Effective, e)
	}
	if e = r.DeleteCustomPrice(ctx, "root", defaultOverride.ModelName); e != nil {
		t.Fatal(e)
	}
	defaultView, e = r.PriceDetails(ctx, defaultOverride.ModelName)
	if e != nil || defaultView.Custom != nil || defaultView.Source != "default" || defaultView.Effective.Prices["input"] != "1" {
		t.Fatal(defaultView, e)
	}
	price := CustomPrice{ModelName: "custom-model", Context: 10000, Output: 100, Prices: Prices{"input": "3", "output": "7", "cache_read": "1", "reasoning": "8"}}
	if e := r.SaveCustomPrice(ctx, "root", price); e != nil {
		t.Fatal(e)
	}
	v, e := r.PriceDetails(ctx, "custom-model")
	if e != nil || v.Original != nil || v.Source != "custom" || v.Effective.Prices["input"] != "3" {
		t.Fatal(v, e)
	}
	snap, e := r.ResolveConfigured(ctx, "custom-model", false)
	if e != nil || snap.Model.Prices["output"] != "7" {
		t.Fatal(snap, e)
	}
	if e = r.SaveNameMapping(ctx, "root", NameMapping{Source: "friendly-model", Target: "custom-model"}); e != nil {
		t.Fatal(e)
	}
	mapped, e := r.ResolveConfigured(ctx, "friendly-model", false)
	if e != nil || mapped.Mapping.Native != "friendly-model" || mapped.Model.Prices["input"] != "3" {
		t.Fatal(mapped, e)
	}
	requestOverride := CustomPrice{ModelName: "friendly-model", Context: 8000, Output: 80, Prices: Prices{"input": "5", "output": "6", "cache_read": "2", "reasoning": "9"}}
	if e = r.SaveCustomPrice(ctx, "root", requestOverride); e != nil {
		t.Fatal(e)
	}
	mapped, e = r.ResolveConfigured(ctx, "friendly-model", false)
	if e != nil || mapped.Model.Prices["input"] != "5" {
		t.Fatal("request price must take priority over alias target", mapped, e)
	}
	if e = r.DeleteCustomPrice(ctx, "root", "friendly-model"); e != nil {
		t.Fatal(e)
	}
	if e = r.SaveNameMapping(ctx, "root", NameMapping{Source: "custom-model", Target: "friendly-model"}); e == nil {
		t.Fatal("cycle accepted")
	}
	if e = r.SaveNameMapping(ctx, "root", NameMapping{Source: "self", Target: "self"}); e == nil {
		t.Fatal("self mapping accepted")
	}
	if _, e = r.ResolveConfigured(ctx, "unknown-unpriced", false); e == nil {
		t.Fatal("unpriced model admitted")
	}
	if e = r.DeleteCustomPrice(ctx, "root", "custom-model"); e != nil {
		t.Fatal(e)
	}
	v, e = r.PriceDetails(ctx, "custom-model")
	if e != nil || v.Custom != nil || v.Source != "unpriced" {
		t.Fatal(v, e)
	}
	if e = r.DeleteNameMapping(ctx, "root", "friendly-model"); e != nil {
		t.Fatal(e)
	}
}
