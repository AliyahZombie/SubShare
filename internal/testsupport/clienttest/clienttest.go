// Package clienttest supplies a local HTTP fixture and an isolated in-memory
// keyring for client tests. No test needs an installed or running SubShare.
package clienttest

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
)

var Key = base64.RawURLEncoding.EncodeToString(make([]byte, 32))

// Let privatefs create the child with mode 0700 on Unix. A TempDir itself
// may be 0755 depending on umask.
func StateDir(t *testing.T) string { t.Helper(); return filepath.Join(t.TempDir(), "state") }

type Vault struct {
	mu     sync.Mutex
	items  map[[2]string]string
	Locked bool
}

func (v *Vault) Get(s, a string) (string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	key, ok := v.items[[2]string{s, a}]
	if !ok || v.Locked {
		return "", errors.New("test item unavailable")
	}
	return key, nil
}
func (v *Vault) Set(s, a, k string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.Locked {
		return errors.New("test keyring locked")
	}
	if v.items == nil {
		v.items = make(map[[2]string]string)
	}
	v.items[[2]string{s, a}] = k
	return nil
}
func (v *Vault) Delete(s, a string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.items, [2]string{s, a})
	return nil
}
func (v *Vault) Count() int { v.mu.Lock(); defer v.mu.Unlock(); return len(v.items) }

func Server(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	get := func(pattern, data string) {
		mux.HandleFunc("GET "+pattern, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, data) })
	}
	get("/api/me", `{"id":"customer-1","username":"sample-user","role":"user","disabled":false}`)
	get("/api/me/wallet", `{"currency":"USD","available_nanos":"9223372036854775806","posted_nanos":"9223372036854775807","open_holds_nanos":"1","version":"9007199254740993"}`)
	mux.HandleFunc("GET /api/me/ledger", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("limit") != "100" {
			t.Errorf("wrong page size %s", r.URL.RawQuery)
		}
		if r.URL.Query().Get("before_version") == "9" {
			fmt.Fprint(w, `{"entries":null,"next_before_version":""}`)
			return
		}
		fmt.Fprint(w, `{"entries":[{"id":"posting-9","delta_nanos":"-11","after_nanos":"1000","before_nanos":"1011","currency":"USD","reason":"billing:attempt-1","version":"9","created_at":1775000000}],"next_before_version":"9"}`)
	})
	get("/api/attempts", `{"attempts":[{"id":"attempt-1","model":"test-model","route":"completion","state":"streaming","bytes_received":23,"credential_id":"hidden-field"}]}`)
	get("/api/attempts/attempt-1/bill", `{"reservation":{"attempt_id":"attempt-1","hold_nanos":"100","charge_nanos":"11","phase":"settled","snapshot":{"currency":"USD","multiplier":"1.00"}},"settlements":[{"revision":1,"charge_nanos":"11","delta_nanos":"11","usage":{"input":8,"output":9,"total":17}}]}`)
	get("/api/pool/status", `{"available_credentials":3}`)
	get("/api/models", `{"models":[{"mapping":{"native":"test-model"}}]}`)
	mux.HandleFunc("POST /api/attempts/attempt-1/cancel", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(202)
		fmt.Fprint(w, `{"cancel_requested":true}`)
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+Key {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":{"message":"private server detail"}}`)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return server.URL
}
