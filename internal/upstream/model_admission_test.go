package upstream

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRequestModelAdmission(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		for _, mode := range []string{"empty-run", "multi-list", "fixed-run", "fixed-mismatch", "empty-list", "unmapped", "stale", "no-balance", "bad-gzip", "nested-model"} {
			for _, encoding := range []string{"json", "gzip"} {
				t.Run(dialect+"/"+mode+"/"+encoding, func(t *testing.T) {
					var sent atomic.Int32
					g, old := billedGateway(t, dialect, func(w http.ResponseWriter, r *http.Request) {
						sent.Add(1)
						io.Copy(io.Discard, r.Body)
						w.Header().Set("Content-Type", "application/json")
						if r.URL.Path == "/v1internal:countTokens" {
							io.WriteString(w, `{"totalTokens":100}`)
							return
						}
						io.WriteString(w, `{"response":{"modelVersion":"fixture-version","candidates":[{"content":{"parts":[{"text":"fixture"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":20,"candidatesTokenCount":8,"thoughtsTokenCount":2,"totalTokenCount":110}}}`)
					})
					ctx := context.Background()
					credential, e := g.Pool.Repo.Get(ctx, credentialID(t, g))
					if e != nil {
						t.Fatal(e)
					}
					secret, e := g.Pool.Repo.Secret(ctx, credential)
					if e != nil {
						t.Fatal(e)
					}
					credential.Models = []string{"stub-model"}
					if mode == "multi-list" {
						credential.Models = append(credential.Models, "second-model")
					}
					if mode == "empty-list" {
						credential.Models = []string{}
					}
					if mode == "unmapped" || mode == "fixed-mismatch" {
						credential.Models = append(credential.Models, "unmapped-model")
					}
					credential, e = g.Pool.Repo.Save(ctx, "root", credential.ID, CredentialInput{Credential: credential, Secret: secret})
					if e != nil {
						t.Fatal(e)
					}
					run := old
					model := "stub-model"
					if mode == "unmapped" || mode == "fixed-mismatch" {
						model = "unmapped-model"
					}
					body := strings.ReplaceAll(inferenceBody, "stub-model", model)
					if mode == "duplicate" {
						body = strings.Replace(body, `"model":`, `"model":"other","model":`, 1)
					}
					if mode == "nested-model" {
						body = `{"request":{"model":"stub-model","contents":[{}]}}`
					}
					if mode == "stale" {
						if _, e = g.Pool.Repo.Save(ctx, "root", credential.ID, CredentialInput{Credential: credential, Secret: secret}); e != nil {
							t.Fatal(e)
						}
					}
					if mode == "no-balance" {
						g.Pool.Repo.Store.DB.Exec(g.Pool.Repo.Store.SQL("UPDATE wallets SET balance_nanos=0 WHERE user_id=?"), "user")
					}
					for _, action := range []string{"generateContent", "countTokens"} {
						before := sent.Load()
						raw := []byte(body)
						header := ""
						if encoding == "gzip" {
							var packed bytes.Buffer
							z := gzip.NewWriter(&packed)
							z.Write(raw)
							z.Close()
							raw = packed.Bytes()
							header = "gzip"
						}
						if mode == "bad-gzip" {
							raw = []byte("bad")
							header = "gzip"
						}
						req := httptest.NewRequest("POST", "/forward", bytes.NewReader(raw))
						req.Header.Set("Content-Encoding", header)
						w := httptest.NewRecorder()
						g.Forward(w, req, run, "https://cloudcode-pa.googleapis.com/v1internal:"+action)
						allowed := mode == "empty-run" || mode == "multi-list" || mode == "fixed-run" || mode == "stale"
						// countTokens is a normal unbilled pass-through route (H1); only bad-gzip and empty-list reject it.
						if action == "countTokens" && mode != "bad-gzip" && mode != "empty-list" {
							allowed = true
						}
						if allowed {
							if w.Code != 200 || sent.Load() <= before {
								t.Fatalf("legal %s status=%d body=%s", action, w.Code, w.Body.String())
							}
						} else {
							if w.Code < 400 {
								t.Fatal("rejected model admitted", mode, action)
							}
							if mode != "no-balance" && sent.Load() != before {
								t.Fatal("rejected model dispatched", mode, action)
							}
						}
					}
					if mode == "empty-run" || mode == "multi-list" || mode == "fixed-run" || mode == "stale" {
						attempts, e := g.Attempts(ctx, "user")
						if e != nil {
							t.Fatal(e)
						}
						for _, attempt := range attempts {
							if !strings.Contains(attempt.Route, "generateContent") {
								continue
							}
							reservation, events, e := g.Billing.Bill(ctx, "user", attempt.ID)
							if e != nil || reservation.Phase != "settled" || len(events) != 1 || events[0].Charge != 122000 {
								t.Fatal("legal model money chain did not settle")
							}
						}
					}
				})
			}
		}
	}
}
