package upstream

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/billing"
	"github.com/AliyahZombie/SubShare/internal/metering"
	"github.com/AliyahZombie/SubShare/internal/provider"
	"github.com/AliyahZombie/SubShare/internal/store"
)

func TestStaleHoldRemainsRecoverable(t *testing.T) {
	for _, d := range []string{"sqlite", "postgres"} {
		t.Run(d, func(t *testing.T) {
			ctx := context.Background()
			g, principal := billedGateway(t, d, func(http.ResponseWriter, *http.Request) {
				t.Error("must not dispatch")
			})
			price, e := g.Pricing.ResolveConfigured(ctx, "stub-model", true)
			if e != nil {
				t.Fatal(e)
			}
			c, rel, e := g.Pool.Acquire(ctx, "agy", "stub-model")
			if e != nil {
				t.Fatal(e)
			}
			defer rel()
			in := metering.Input{Tokens: 100, Upper: 100, Method: "local-bytes-v1", Version: "local-bytes-v1", MaxOutput: 50}
			id := store.ID()
			r, e := g.Billing.ReserveAttempt(ctx, billing.ReserveRequest{
				AttemptID:         id,
				UserID:            principal.User.ID,
				APIKeyID:          principal.APIKeyID,
				CredentialID:      c.ID,
				CredentialVersion: c.Version,
				Model:             "stub-model",
				Route:             "inference:/v1internal:generateContent",
				ProfileVersion:    "test",
				Price:             price,
				Input:             in,
			})
			if e != nil || r.Hold <= 0 {
				t.Fatal("reserve", r, e)
			}
			var balance, holds int64
			if e = g.Pool.Repo.Store.QueryRow(ctx, "SELECT balance_nanos,open_holds_nanos FROM wallets WHERE user_id='user'").Scan(&balance, &holds); e != nil || holds != int64(r.Hold) {
				t.Fatal("hold missing", holds, e)
			}
			g.Billing.Now = func() time.Time { return time.Unix(r.Expires, 0) }
			for n := 0; n < 2; n++ {
				if e = g.Billing.Recover(ctx); e != nil {
					t.Fatal(e)
				}
			}
			r, events, e := g.Billing.Bill(ctx, "user", id)
			if e != nil || r.Phase != "settled" || len(events) != 1 || events[0].Charge != 100000 {
				t.Fatal("recovery did not release stale hold", r, events, e)
			}
			var after int64
			if e = g.Pool.Repo.Store.QueryRow(ctx, "SELECT balance_nanos,open_holds_nanos FROM wallets WHERE user_id='user'").Scan(&after, &holds); e != nil || after != balance-100000 || holds != 0 {
				t.Fatal("wallet or hold mismatch", after, holds, e)
			}
		})
	}
}

func TestRequestAdmissionFences(t *testing.T) {
	for _, d := range []string{"sqlite", "postgres"} {
		for _, mode := range []string{"normal", "ensure-rotate", "ensure-fail", "revoke", "disable", "cancel"} {
			t.Run(d+"/"+mode, func(t *testing.T) {
				ctx := context.Background()
				requestCtx, requestCancel := context.WithCancel(ctx)
				defer requestCancel()
				var g *Gateway
				var sent, ensures atomic.Int32
				expectedToken := "fictional-upstream-secret"
				if mode == "ensure-rotate" {
					expectedToken = "rotated-upstream-secret"
				}
				g, principal := billedGateway(t, d, func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get("Authorization") != "Bearer "+expectedToken {
						t.Error("credential version mismatch")
					}
					if ensures.Load() != 1 {
						t.Error("Ensure missing before network dispatch")
					}
					sent.Add(1)
					fmt.Fprint(w, `{"response":{"modelVersion":"fixture-version","candidates":[],"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":20,"candidatesTokenCount":8,"thoughtsTokenCount":2,"totalTokenCount":110}}}`)
				})
				g.EnsureNative = func(ctx context.Context, id string) error {
					ensures.Add(1)
					switch mode {
					case "ensure-fail":
						return errors.New("fixture")
					case "ensure-rotate":
						rotateCredential(t, g, expectedToken)
					case "revoke":
						_, _ = g.Pool.Repo.Store.DB.Exec("UPDATE api_keys SET revoked_at=1 WHERE id='user'")
					case "disable":
						_, _ = g.Pool.Repo.Store.DB.Exec("UPDATE users SET disabled=1 WHERE id='user'")
					case "cancel":
						requestCancel()
					}
					return nil
				}
				req := httptest.NewRequest("POST", "/", strings.NewReader(inferenceBody)).WithContext(requestCtx)
				result := httptest.NewRecorder()
				g.Forward(result, req, principal, "https://cloudcode-pa.googleapis.com/v1internal:generateContent")
				success := mode == "normal" || mode == "ensure-rotate"
				if success {
					if result.Code != 200 || sent.Load() != 1 {
						t.Fatal(result.Code, result.Body.String(), sent.Load())
					}
					reservation, event := gatewayBill(t, g)
					if event.Charge != 122000 || reservation.APIKey == nil || *reservation.APIKey != "user" {
						t.Fatal("ownership", reservation, event)
					}
					version := int64(1)
					if mode == "ensure-rotate" {
						version = 2
					}
					if reservation.CredentialVersion != version {
						t.Fatal("final version", reservation.CredentialVersion)
					}
				} else {
					if result.Code < 400 || sent.Load() != 0 {
						t.Fatal("fence dispatched", result.Code, sent.Load())
					}
					var res, active, settled int
					for q, p := range map[string]*int{
						"SELECT count(*) FROM billing_reservations":                                                  &res,
						"SELECT count(*) FROM request_attempts WHERE state IN('prepared','dispatching','streaming')": &active,
						"SELECT count(*) FROM billing_settlements":                                                   &settled,
					} {
						if e := g.Pool.Repo.Store.QueryRow(ctx, q).Scan(p); e != nil {
							t.Fatal(e)
						}
					}
					if res != 0 || active != 0 || settled != 0 {
						t.Fatal("failed admission leaked slot or money", res, active, settled)
					}
				}
			})
		}
	}
}

func rotateCredential(t *testing.T, g *Gateway, token string) {
	t.Helper()
	ctx := context.Background()
	c, e := g.Pool.Repo.Get(ctx, credentialID(t, g))
	if e != nil {
		t.Error(e)
		return
	}
	secret, e := g.Pool.Repo.Secret(ctx, c)
	if e != nil {
		t.Error(e)
		return
	}
	secret.AccessToken = token
	if _, e = g.Pool.Repo.Save(ctx, "root", c.ID, CredentialInput{Credential: c, Secret: secret}); e != nil {
		t.Error(e)
	}
}

func TestRequestRouteMatrix(t *testing.T) {
	g, principal, stub := gatewayFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "fetchAvailableModels") {
			fmt.Fprint(w, `{"models":{}}`)
			return
		}
		fmt.Fprint(w, `{}`)
	})
	for _, route := range provider.Routes() {
		g.Factory.testOrigins[route.Host] = stub.URL
	}
	for _, route := range provider.Routes() {
		t.Run(route.Host+route.Path, func(t *testing.T) {
			target := "https://" + route.Host + route.Path
			if route.Kind == "tokeninfo" {
				target += "?access_token=any-placeholder"
			}
			body := "{}"
			if route.Host == "play.googleapis.com" {
				body = string([]byte{0x10, 0xbb, 0x15})
			}
			if route.Inference || route.Kind == "count" {
				body = inferenceBody
			}
			req := httptest.NewRequest(route.Method, "/forward", strings.NewReader(body))
			if route.Kind == "local_refresh" {
				req = httptest.NewRequest(route.Method, "/forward", strings.NewReader("grant_type=refresh_token&refresh_token=ignored"))
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
			w := httptest.NewRecorder()
			g.Forward(w, req, principal, target)
			want := 200
			if route.Kind == "acl" {
				want = 403
			}
			if w.Code != want {
				t.Fatal(route.Kind, w.Code, w.Body.String())
			}
			missing := httptest.NewRecorder()
			g.Forward(missing, httptest.NewRequest(route.Method, "/forward", strings.NewReader(body)), auth.Principal{}, target)
			if missing.Code != 401 {
				t.Fatal("missing Key admitted", route.Name, missing.Code)
			}
		})
	}
}
