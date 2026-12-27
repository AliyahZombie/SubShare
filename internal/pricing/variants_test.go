package pricing

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/AliyahZombie/SubShare/internal/testutil"
)

const variantCatalog = `{"google":{"id":"google","models":{"gemini-4-neon":{"id":"gemini-4-neon","limit":{"context":10000,"output":100},"cost":{"input":1,"output":2,"cache_read":0.1}},"gemini-4-neon-low":{"id":"gemini-4-neon-low","limit":{"context":10000,"output":100},"cost":{"input":8,"output":9,"cache_read":0.2}}}}}`

func TestAutomaticVariantPricing(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			ctx := context.Background()
			r := Repository{Store: testutil.Attempt(t, dialect)}
			// Start with only the base model, then introduce an exact directory price.
			baseCatalog := strings.Replace(variantCatalog, `,"gemini-4-neon-low":{"id":"gemini-4-neon-low","limit":{"context":10000,"output":100},"cost":{"input":8,"output":9,"cache_read":0.2}}`, "", 1)
			if _, err := r.Save(ctx, []byte(baseCatalog), time.Now()); err != nil {
				t.Fatal(err)
			}
			for _, suffix := range []string{"minimal", "low", "medium", "high", "xhigh", "max", "thinking", "none"} {
				name := "gemini-4-neon-" + suffix
				snap, err := r.ResolveConfigured(ctx, name, false)
				if err != nil || snap.Mapping.Native != name || snap.Model.Canonical != "google/gemini-4-neon" || snap.Model.Prices["input"] != "1" {
					t.Fatal(name, snap, err)
				}
				view, err := r.PriceDetails(ctx, name)
				if err != nil || view.Source != "automatic" || view.AutoMatchedTo != "gemini-4-neon" || view.Original == nil || view.Original.Prices["input"] != "1" {
					t.Fatal(view, err)
				}
			}
			for _, name := range []string{"unknown-foo-low", "gemini-4-neon-LOW", "gemini-4-neon-low-low", "gemini-4-neon-20260101", "gemini-4-neon-v2", "anthropic/gemini-4-neon-low"} {
				if _, err := r.ResolveConfigured(ctx, name, false); err == nil {
					t.Fatal("unpriced admitted", name)
				}
			}
			save := func(name, input string) {
				t.Helper()
				if err := r.SaveCustomPrice(ctx, "root", CustomPrice{ModelName: name, Context: 10000, Output: 100, Prices: Prices{"input": input, "output": "3", "cache_read": "1", "reasoning": "1"}}); err != nil {
					t.Fatal(err)
				}
			}
			check := func(want string) {
				t.Helper()
				snap, err := r.ResolveConfigured(ctx, "gemini-4-neon-low", false)
				if err != nil || snap.Model.Prices["input"] != want {
					t.Fatal(snap, err, "want", want)
				}
			}
			save("gemini-4-neon", "3")
			check("3")
			save("priced-target", "4")
			if err := r.SaveNameMapping(ctx, "root", NameMapping{Source: "gemini-4-neon", Target: "priced-target"}); err != nil {
				t.Fatal(err)
			}
			check("3") // Base custom wins over base alias.
			if err := r.DeleteCustomPrice(ctx, "root", "gemini-4-neon"); err != nil {
				t.Fatal(err)
			}
			check("4")
			if _, err := r.Save(ctx, []byte(variantCatalog), time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			check("8") // Exact request directory wins over all base configuration.
			if err := r.SaveNameMapping(ctx, "root", NameMapping{Source: "gemini-4-neon-low", Target: "priced-target"}); err != nil {
				t.Fatal(err)
			}
			check("4")
			save("gemini-4-neon-low", "5")
			check("5")
			view, err := r.PriceDetails(ctx, "gemini-4-neon-low")
			if err != nil || view.AutoMatchedTo != "" || view.Source != "custom" || view.Original.Prices["input"] != "8" {
				t.Fatal(view, err)
			}
			if err := r.DeleteCustomPrice(ctx, "root", "gemini-4-neon-low"); err != nil {
				t.Fatal(err)
			}
			// Explicit invalid aliases do not silently fall back to base pricing.
			if err := r.SaveNameMapping(ctx, "root", NameMapping{Source: "gemini-4-neon-low", Target: "unknown"}); err != nil {
				t.Fatal(err)
			}
			if _, err := r.ResolveConfigured(ctx, "gemini-4-neon-low", false); err == nil {
				t.Fatal("explicit alias ignored")
			}
		})
	}
}
func TestAliasSelectionAndCycles(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			ctx := context.Background()
			r := Repository{Store: testutil.Attempt(t, dialect)}
			if _, err := r.Save(ctx, []byte(variantCatalog), time.Now()); err != nil {
				t.Fatal(err)
			}
			save := func(from, to string, valid bool) {
				t.Helper()
				err := r.SaveNameMapping(ctx, "root", NameMapping{from, to})
				if valid && err != nil || !valid && !errors.Is(err, ErrPrice) {
					t.Fatal(from, to, err)
				}
			}
			save("alias-*", "google/gemini-4-neon", true)
			save("alias-v*", "google/gemini-4-neon-low", true)
			save("alias-v2", "google/gemini-4-neon", true)
			for _, tc := range [][3]string{{"alias-x", "alias-*", "1"}, {"alias-v1", "alias-v*", "8"}, {"alias-v2", "alias-v2", "1"}} {
				v, err := r.PriceDetails(ctx, tc[0])
				if err != nil || v.MatchedRule != tc[1] || v.Effective == nil || v.Effective.Prices["input"] != tc[2] {
					t.Fatal(tc, v, err)
				}
			}
			dir, err := r.Directory(ctx, false)
			if err != nil || len(dir) != 1 || dir[0].Mapping.Native != "alias-v2" {
				t.Fatal(dir, err)
			}
			save("gemini-*", "gemini-base", false)
			save("bad", "bad-*", false)
			save("foo", "bar-high", true)
			save("bar", "foo", false)
			save("bar-high", "priced", true)
			save("bar", "foo", true)
			save("x-a", "priced", true)
			save("x-*", "y-high", true)
			save("y", "x-a", true)
			for _, name := range []string{"bar-high", "x-a"} {
				if err := r.DeleteNameMapping(ctx, "root", name); !errors.Is(err, ErrPrice) {
					t.Fatal(name, err)
				}
				if v, err := r.PriceDetails(ctx, name); err != nil || v.MappedTo != "priced" {
					t.Fatal(v, err)
				}
			}
		})
	}
}
