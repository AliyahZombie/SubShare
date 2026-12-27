package upstream

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AliyahZombie/SubShare/internal/pricing"
	"github.com/AliyahZombie/SubShare/internal/provider"
)

func TestNewCredentialDefaultModels(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			repo, root := fixture(t, dialect)
			ctx := context.Background()
			prices := pricing.Repository{Store: repo.Store}
			if _, err := prices.Save(ctx, []byte(catalogFixture), time.Now()); err != nil {
				t.Fatal(err)
			}
			if err := prices.SaveNameMapping(ctx, root, pricing.NameMapping{Source: "neon-*", Target: "gemini-fixture"}); err != nil {
				t.Fatal(err)
			}
			calls := 0
			repo.DiscoverModels = func(ctx context.Context, c Credential, s Secret) ([]string, error) {
				calls++
				if _, ok := ctx.Deadline(); !ok || c.ID == "" || c.EgressMode != "direct" || s.AccessToken != input().Secret.AccessToken {
					t.Fatal("incorrect probe context")
				}
				return []string{"gemini-fixture", " gemini-fixture ", "neon-blue", "unpriced", "*", "bad model"}, nil
			}
			in := input()
			in.Models = nil
			if _, err := repo.Save(ctx, "user", "", in); err == nil || calls != 0 {
				t.Fatal("unauthorized discovery")
			}
			for _, models := range [][]string{nil, {}} {
				in.Models = models
				c, err := repo.Save(ctx, root, "", in)
				want := []string{"gemini-fixture", "neon-blue"}
				if err != nil || !reflect.DeepEqual(c.Models, want) {
					t.Fatal(c.Models, err)
				}
				stored, _ := repo.Get(ctx, c.ID)
				if !reflect.DeepEqual(stored.Models, want) {
					t.Fatal("not persisted")
				}
				c.Models = nil
				c, err = repo.Save(ctx, root, c.ID, CredentialInput{Credential: c, Secret: in.Secret})
				if err != nil || !reflect.DeepEqual(c.Models, want) {
					t.Fatal("edit omission", c, err)
				}
				c.Models = []string{}
				c, err = repo.Save(ctx, root, c.ID, CredentialInput{Credential: c, Secret: in.Secret})
				if err != nil || len(c.Models) != 0 {
					t.Fatal("edit clear", c, err)
				}
			}
			before := calls
			in.Models = []string{"my-explicit-model"}
			c, err := repo.Save(ctx, root, "", in)
			if err != nil || !reflect.DeepEqual(c.Models, in.Models) || calls != before {
				t.Fatal("explicit overwritten", c, err)
			}
			repo.DiscoverModels = func(context.Context, Credential, Secret) ([]string, error) {
				return []string{"unpriced"}, nil
			}
			in.Models = nil
			if c, err := repo.Save(ctx, root, "", in); err != nil || len(c.Models) != 0 {
				t.Fatal("unpriced discovery", c.Models, err)
			}
			for _, empty := range []bool{false, true} {
				repo.DiscoverModels = func(context.Context, Credential, Secret) ([]string, error) {
					if empty {
						return []string{}, nil
					}
					return nil, ErrModels
				}
				in.Models = nil
				c, err := repo.Save(ctx, root, "", in)
				if err != nil || !reflect.DeepEqual(c.Models, []string{"gemini-fixture"}) {
					t.Fatal("fallback", c.Models, err)
				}
			}
		})
	}
	t.Run("no known models stays deny all", func(t *testing.T) {
		repo, root := fixture(t, "sqlite")
		in := input()
		in.Models = nil
		c, err := repo.Save(context.Background(), root, "", in)
		if err != nil || len(c.Models) != 0 {
			t.Fatal(c, err)
		}
		if _, _, err := NewPool(repo).Acquire(context.Background(), "agy", "unknown-low"); !errors.Is(err, ErrPool) {
			t.Fatal(err)
		}
	})
}

func TestDiscoverAvailableModels(t *testing.T) {
	for _, mode := range []string{"success", "second-host", "empty", "all-disabled", "bad-json", "redirect", "oversize", "http-error"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				body, _ := io.ReadAll(r.Body)
				if r.Method != "POST" || r.URL.Path != "/v1internal:fetchAvailableModels" || r.Header.Get("Authorization") != "Bearer "+input().Secret.AccessToken || string(body) != `{}` || !strings.HasPrefix(r.Header.Get("User-Agent"), "antigravity/") {
					t.Errorf("unexpected discovery request: method=%s path=%s ua=%q body=%q", r.Method, r.URL.Path, r.Header.Get("User-Agent"), string(body))
				}
				switch mode {
				case "empty":
					io.WriteString(w, `{"models":{}}`)
				case "all-disabled":
					io.WriteString(w, `{"models":{"gemini-4-neon-disabled":{},"claude-opus-5-5-high":{"disabled":true},"gemini-4-carbon-high":{"isDisabled":true}}}`)
				case "bad-json":
					io.WriteString(w, `{"models":[]}`)
				case "redirect":
					w.Header().Set("Location", stubURLForRedirect)
					w.WriteHeader(302)
				case "oversize":
					io.WriteString(w, strings.Repeat("x", (1<<20)+1))
				case "http-error":
					w.WriteHeader(403)
				case "second-host":
					if calls == 1 {
						w.WriteHeader(503)
						return
					}
					fallthrough
				default:
					io.WriteString(w, `{"models":{"gemini-4-neon-low":{"model":123},"claude-sonnet-4-thinking":{},"gemini-4-neon-disabled":{},"gemini-4-carbon-high":{"disabled":true},"*":{}}}`)
				}
			}))
			defer stub.Close()
			factory := testFactory(stub)
			factory.testOrigins["daily-cloudcode-pa.googleapis.com"] = stub.URL
			defer factory.Close()
			names, err := discoverAvailableModels(context.Background(), factory, input().Credential, input().Secret)
			if mode == "success" || mode == "second-host" {
				if err != nil || !reflect.DeepEqual(names, []string{"claude-sonnet-4-thinking", "gemini-4-neon-low"}) {
					t.Fatal(names, err)
				}
			} else if !errors.Is(err, ErrModels) || len(names) != 0 {
				t.Fatal(names, err)
			}
			if calls > 2 {
				t.Fatal("redirect followed")
			}
		})
	}
}

const stubURLForRedirect = "https://untrusted.invalid/models"

func TestVariantPoolRoutingAndNativeMappings(t *testing.T) {
	repo, root := fixture(t, "sqlite")
	ctx := context.Background()
	in := input()
	in.Models = []string{"gemini-4-neon"}
	in.MaxConcurrency = 20
	if _, err := repo.Save(ctx, root, "", in); err != nil {
		t.Fatal(err)
	}
	pool := NewPool(repo)
	for _, suffix := range []string{"minimal", "low", "medium", "high", "xhigh", "max", "thinking"} {
		name := "gemini-4-neon-" + suffix
		c, rel, err := pool.Acquire(ctx, "agy", name)
		if err != nil || c.ID == "" {
			t.Fatal(c, err)
		}
		rel()
	}
	for _, name := range []string{"gemini-4-hydrogen-low", "unknown-foo-low", "gemini-4-neon-20260101", "gemini-4-neon-low-high"} {
		if _, _, err := pool.Acquire(ctx, "agy", name); !errors.Is(err, ErrPool) {
			t.Fatal("unrelated allowed", name, err)
		}
	}
	prices := pricing.Repository{Store: repo.Store}
	if _, err := prices.Save(ctx, []byte(strings.ReplaceAll(catalogFixture, "gemini-fixture", "gemini-4-neon")), time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := prices.AddMapping(ctx, pricing.Mapping{Native: "native-neon", Version: 1, Canonical: "google/gemini-4-neon", Evidence: "verified upstream native ID fixture", ResponseModels: []string{"neon-version"}, ThoughtsInOutput: true, MaxOutput: 100}); err != nil {
		t.Fatal(err)
	}
	if _, rel, err := pool.Acquire(ctx, "agy", "native-neon"); err != nil {
		t.Fatal(err)
	} else {
		rel()
	}
	if err := prices.SaveNameMapping(ctx, "root", pricing.NameMapping{Source: "unrelated", Target: "google/gemini-4-neon"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pool.Acquire(ctx, "agy", "unrelated"); !errors.Is(err, ErrPool) {
		t.Fatal("pricing alias widened authorization", err)
	}
}

func TestDiscoveryRejectsUnknownProvider(t *testing.T) {
	in := input()
	in.Provider = "unknown"
	if validate(in.Credential, in.Secret) == nil {
		t.Fatal("accepted unsupported credential")
	}
	if _, err := discoverAvailableModels(context.Background(), nil, in.Credential, in.Secret); !errors.Is(err, provider.ErrUnsupportedProvider) {
		t.Fatal(err)
	}
}

func TestDiscoveryLimitAndCatalogFiltering(t *testing.T) {
	repo, root := fixture(t, "sqlite")
	ctx := context.Background()
	in := input()
	in.Models = nil
	repo.DiscoverModels = func(context.Context, Credential, Secret) ([]string, error) {
		var names []string
		for i := 0; i <= 100; i++ {
			names = append(names, strconv.Itoa(i))
		}
		return names, nil
	}
	if _, err := repo.Save(ctx, root, "", in); !errors.Is(err, ErrModelLimit) {
		t.Fatal(err)
	}
	in.Models = []string{"gemini-f*"}
	c, err := repo.Save(ctx, root, "", in)
	if err != nil {
		t.Fatal(err)
	}
	g := NewGateway(repo)
	defer g.Factory.Close()
	if _, err := g.Pricing.Save(ctx, []byte(catalogFixture), time.Now()); err != nil {
		t.Fatal(err)
	}
	res := &http.Response{Header: http.Header{}, Body: io.NopCloser(bytes.NewBufferString(`{"models":{"gemini-fixture":{"maxOutputTokens":17},"gemini-f*":{"maxOutputTokens":3},"gemini-fake":{"maxOutputTokens":1},"other":{"maxOutputTokens":4}}}`))}
	allowed, err := g.allowedCatalogModels(ctx, c, res, false)
	if err != nil || len(allowed) != 1 || !allowed["gemini-fixture"] {
		t.Fatal(allowed, err)
	}
	if _, rel, err := NewPool(repo).Acquire(ctx, "agy", "gemini-fixture"); err != nil {
		t.Fatal(err)
	} else {
		rel()
	}
}

func TestDefaultModelsFallbackExcludesNonAGYFamilies(t *testing.T) {
	repo, root := fixture(t, "sqlite")
	ctx := context.Background()
	prices := pricing.Repository{Store: repo.Store}
	multiCatalog := `{
		"google":{"id":"google","models":{"gemini-4-hydrogen":{"id":"gemini-4-hydrogen","cost":{"input":1,"output":2,"cache_read":0.1},"limit":{"context":100000,"output":8192}}}},
		"anthropic":{"id":"anthropic","models":{"claude-sonnet-5-5":{"id":"claude-sonnet-5-5","cost":{"input":3,"output":15,"cache_read":0.3},"limit":{"context":100000,"output":8192}}}},
		"openai":{"id":"openai","models":{"gpt-5":{"id":"gpt-5","cost":{"input":2,"output":8,"cache_read":0.2},"limit":{"context":100000,"output":8192}}}}
	}`
	if _, err := prices.Save(ctx, []byte(multiCatalog), time.Now()); err != nil {
		t.Fatal(err)
	}
	repo.DiscoverModels = func(context.Context, Credential, Secret) ([]string, error) {
		return nil, ErrModels
	}
	in := input()
	in.Models = nil
	c, err := repo.Save(ctx, root, "", in)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"claude-sonnet-5-5", "gemini-4-hydrogen"}
	if !reflect.DeepEqual(c.Models, want) {
		t.Fatalf("fallback models=%v want=%v (must exclude openai/*)", c.Models, want)
	}
}
