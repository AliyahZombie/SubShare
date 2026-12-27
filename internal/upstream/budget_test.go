package upstream

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AliyahZombie/SubShare/internal/auth"
)

func TestUnmodifiedInferenceForwardingAndAdmission(t *testing.T) {
	for _, d := range []string{"sqlite", "postgres"} {
		for _, mode := range []string{"default", "explicit-gzip", "no-price", "unauthorized", "balance", "partial"} {
			t.Run(d+"/"+mode, func(t *testing.T) {
				var generates atomic.Int32
				var g *Gateway
				var run auth.Principal
				var generated []byte
				g, run = billedGateway(t, d, func(w http.ResponseWriter, r *http.Request) {
					b, _ := io.ReadAll(r.Body)
					generates.Add(1)
					generated = b
					w.Header().Set("Content-Type", "application/json")
					if mode == "partial" {
						fmt.Fprint(w, `{"response":{"candidates":[{"content":{"parts":[{"text":"abcdefgh"}]}}]}}`)
					} else {
						fmt.Fprint(w, `{"response":{"modelVersion":"fixture-version","candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":100,"cachedContentTokenCount":20,"candidatesTokenCount":8,"thoughtsTokenCount":2,"totalTokenCount":110}}}`)
					}
				})
				if mode == "no-price" {
					if _, err := g.Pricing.Save(context.Background(), []byte(strings.Replace(catalogFixture, `"output":4,`, "", 1)), time.Now().Add(time.Second)); err != nil {
						t.Fatal(err)
					}
				}
				if mode == "balance" {
					_, _ = g.Pool.Repo.Store.DB.Exec("UPDATE wallets SET balance_nanos=1 WHERE user_id='user'")
				}
				config := ""
				expectedMax := int64(100)
				if mode == "explicit-gzip" {
					config = `,"generationConfig":{"maxOutputTokens":8}`
					expectedMax = 8
				}
				model := "stub-model"
				if mode == "unauthorized" {
					model = "other"
				}
				plain := []byte(`{"model":"` + model + `","request":{"contents":[{"parts":[{"text":"platform Linux preserved"}]}],"sessionId":"fixed-session"` + config + `}}`)
				body := plain
				encoding := ""
				if mode == "explicit-gzip" {
					var z bytes.Buffer
					writer := gzip.NewWriter(&z)
					_, _ = writer.Write(plain)
					_ = writer.Close()
					body = z.Bytes()
					encoding = "gzip"
				}
				r := httptest.NewRequest("POST", "/forward", bytes.NewReader(body))
				r.Header.Set("Content-Encoding", encoding)
				w := httptest.NewRecorder()
				g.Forward(w, r, run, "https://cloudcode-pa.googleapis.com/v1internal:generateContent")
				rejected := mode == "no-price" || mode == "unauthorized" || mode == "balance"
				if rejected {
					if w.Code < 400 || generates.Load() != 0 {
						t.Fatal("rejection dispatched", w.Code, generates.Load())
					}
					var open int
					_ = g.Pool.Repo.Store.QueryRow(context.Background(), "SELECT count(*) FROM billing_reservations WHERE phase<>'settled'").Scan(&open)
					if open != 0 {
						t.Fatal("rejection hold")
					}
					return
				}
				// Client inference body must be forwarded completely unmodified (no budget splicing).
				if w.Code != 200 || generates.Load() != 1 || !bytes.Equal(generated, plain) {
					t.Fatalf("body modified or not dispatched: code=%d gen=%d got=%s want=%s", w.Code, generates.Load(), generated, plain)
				}
				reservation, settlement := gatewayBill(t, g)
				if reservation.Input.MaxOutput != expectedMax || (mode != "partial" && settlement.Charge != 122000) || (mode == "partial" && settlement.Basis != "estimate_no_cache") {
					t.Fatal("terminal bill", reservation, settlement)
				}
			})
		}
	}
}
