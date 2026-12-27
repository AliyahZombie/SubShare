package upstream

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"github.com/AliyahZombie/SubShare/internal/auth"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/telemetry"
)

func TestTelemetryForwardedErrorPropagationAndLogRedaction(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			repo, root := fixture(t, dialect)
			credential, e := repo.Save(context.Background(), root, "", input())
			if e != nil {
				t.Fatal(e)
			}
			g := NewGateway(repo)
			run := auth.Principal{User: auth.User{ID: "user", Username: "user"}, APIKeyID: "user", Mode: "bearer"}
			var hits atomic.Int32
			private := "fictional-private-unknown@example.invalid"
			text := `{"metadata":{"deviceId":"client-private-device","os":"private-os","sessionId":"fixture-session","unknown-secret-name":"` + private + `"},"trajectory":{"text":"preserved prompt ` + private + `"}}`
			var logs bytes.Buffer
			old := log.Writer()
			log.SetOutput(&logs)
			defer log.SetOutput(old)
			var observations []Observation
			g.Observe = func(o Observation) { observations = append(observations, o) }
			stub := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				if r.Header.Get("Authorization") != "Bearer fictional-upstream-secret" || r.Header.Get("Content-Encoding") != "" {
					t.Error("auth/normalized encoding")
				}
				b, _ := io.ReadAll(r.Body)
				if bytes.Contains(b, []byte("client-private-device")) || !bytes.Contains(b, []byte(telemetry.CredentialProfile(credential.ID).Device)) || !bytes.Contains(b, []byte(private)) || !bytes.Contains(b, []byte("fixture-session")) {
					t.Error("normalization/preservation")
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(503)
				io.WriteString(w, `{"upstream_received":true,"status":503}`)
			}))
			defer stub.Close()
			g.Factory = testFactory(stub)
			defer g.Factory.Close()
			var compressed bytes.Buffer
			z := gzip.NewWriter(&compressed)
			z.Write([]byte(text))
			z.Close()
			r := httptest.NewRequest("POST", "/forward", &compressed)
			r.Header.Set("Content-Encoding", "gzip")
			r.Header.Set("X-Unknown-Secret", private)
			w := httptest.NewRecorder()
			g.Forward(w, r, run, "https://cloudcode-pa.googleapis.com/v1internal:recordTrajectoryAnalytics")
			if w.Code != 503 || !strings.Contains(w.Body.String(), `"status":503`) || hits.Load() != 1 {
				t.Fatal("telemetry was masked/sunk", w.Code, hits.Load())
			}
			b, _ := json.Marshal(observations)
			b = append(b, logs.Bytes()...)
			for _, secret := range []string{private, "unknown-secret-name", "client-private-device", "fictional-upstream-secret", "preserved prompt", "fixture-session"} {
				if bytes.Contains(b, []byte(secret)) {
					t.Fatal("sensitive log/API")
				}
			}
			if len(observations) < 2 || observations[0].Telemetry == nil || observations[0].Telemetry.Profile != telemetry.CredentialProfile(credential.ID).ID || observations[1].Status != 503 || observations[0].Attempt != observations[1].Attempt {
				t.Fatal("no correlated upstream status")
			}
			bad := httptest.NewRequest("POST", "/forward", strings.NewReader(`{"metadata":{"os":7}}`))
			w = httptest.NewRecorder()
			g.Forward(w, bad, run, "https://cloudcode-pa.googleapis.com/v1internal:recordTrajectoryAnalytics")
			if w.Code != 400 || hits.Load() != 1 {
				t.Fatal("bad telemetry dispatched")
			}
		})
	}
}
