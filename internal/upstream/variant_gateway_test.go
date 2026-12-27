package upstream

import (
	"context"
	"encoding/json"
	"github.com/AliyahZombie/SubShare/internal/auth"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestVariantGatewayAdmissionAndOriginalForwardedModel(t *testing.T) {
	for _, tc := range []struct {
		whitelist, run, request string
		status                  int
	}{
		{"gemini-4-neon", "gemini-4-neon", "gemini-4-neon-low", 200},
		{"gemini-4-neon", "", "gemini-4-neon-medium", 200},
		{"gemini-4-neon-low", "", "gemini-4-neon-high", 200},
		{"google/gemini-4-neon", "gemini-4-neon-low", "gemini-4-neon-xhigh", 200},
		{"gemini-4-neon-low", "gemini-4-neon-high", "gemini-4-neon", 200},
		{"gemini-4-neon", "gemini-4-neon", "gemini-4-hydrogen-low", 409},
		{"gemini-4-neon", "", "unknown-foo-low", 409},
		{"unknown-foo", "unknown-foo", "unknown-foo-low", 422},
	} {
		t.Run(tc.whitelist+"/"+tc.run+"/"+tc.request, func(t *testing.T) {
			calls := 0
			g, _ := billedGateway(t, "sqlite", func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path == "/v1internal:countTokens" {
					var count struct {
						Request json.RawMessage `json:"request"`
					}
					if err := json.NewDecoder(r.Body).Decode(&count); err != nil || len(count.Request) == 0 {
						t.Error("invalid native count request", err)
					}
					io.WriteString(w, `{"totalTokens":100}`)
					return
				}
				var body struct {
					Model string `json:"model"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Model != tc.request {
					t.Error("forwarded model changed", body.Model, err)
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"response":{"modelVersion":"gemini-4-neon","candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":20,"candidatesTokenCount":8,"thoughtsTokenCount":2,"totalTokenCount":110}}}`)
			})
			ctx := context.Background()
			if _, err := g.Pricing.Save(ctx, []byte(strings.ReplaceAll(catalogFixture, "gemini-fixture", "gemini-4-neon")), time.Now()); err != nil {
				t.Fatal(err)
			}
			credentials, err := g.Pool.Repo.List(ctx, "root")
			if err != nil {
				t.Fatal(err)
			}
			credential := credentials[0]
			credential.Models = []string{tc.whitelist}
			secret, err := g.Pool.Repo.Secret(ctx, credential)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := g.Pool.Repo.Save(ctx, "root", credential.ID, CredentialInput{Credential: credential, Secret: secret}); err != nil {
				t.Fatal(err)
			}
			run := auth.Principal{User: auth.User{ID: "user", Username: "user"}, APIKeyID: "user", Mode: "bearer"}
			w := forwardRecorder(g, run, "https://cloudcode-pa.googleapis.com/v1internal:generateContent", strings.ReplaceAll(inferenceBody, "stub-model", tc.request))
			if w.Code != tc.status {
				t.Fatal(w.Code, w.Body.String())
			}
			if tc.status == 422 && !strings.Contains(w.Body.String(), "model_unpriced") {
				t.Fatal(w.Body.String())
			}
			if tc.status != 200 && calls != 0 {
				t.Fatal("rejected request dispatched")
			}
		})
	}
}
