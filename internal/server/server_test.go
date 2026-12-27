package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/httpapi"
	"github.com/AliyahZombie/SubShare/internal/server"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/testutil"
	"github.com/AliyahZombie/SubShare/internal/wallet"
)

func TestShutdownDrainsAcceptedAdjustment(t *testing.T) {
	ctx := context.Background()
	s := testutil.Open(t, "sqlite")
	if e := s.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	if e := s.Configure(ctx, "CNY"); e != nil {
		t.Fatal(e)
	}
	a := auth.New(s)
	root, e := a.Bootstrap(ctx, "root", "Test-only long password 83!")
	if e != nil {
		t.Fatal(e)
	}
	_, tokens, e := a.Login(ctx, "root", "Test-only long password 83!", "cookie", "local")
	if e != nil {
		t.Fatal(e)
	}
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	api := httpapi.New(s, httpapi.Options{Origin: "http://127.0.0.1"})
	go func() { done <- server.Serve(life, listener, api) }()
	locked := make(chan struct{})
	release := make(chan struct{})
	blocker := make(chan error, 1)
	go func() { blocker <- s.Write(ctx, func(tx *store.Tx) error { close(locked); <-release; return nil }) }()
	<-locked
	baseline := s.DB.Stats().WaitCount
	body, _ := json.Marshal(map[string]any{"delta": "5.000000001", "currency": "CNY", "reason": "shutdown drain", "idempotency_key": "drain-key-0001"})
	req, e := http.NewRequest("POST", "http://"+listener.Addr().String()+"/api/users/"+root.ID+"/adjustments", bytes.NewReader(body))
	if e != nil {
		t.Fatal(e)
	}
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "ss_access", Value: tokens.Access})
	req.AddCookie(&http.Cookie{Name: "ss_csrf", Value: tokens.CSRF})
	req.Header.Set("X-CSRF-Token", tokens.CSRF)
	req.Header.Set("Origin", "http://127.0.0.1")
	response := make(chan *http.Response, 1)
	requestErr := make(chan error, 1)
	go func() {
		c := &http.Client{Timeout: 15 * time.Second}
		r, e := c.Do(req)
		response <- r
		requestErr <- e
	}()
	deadline := time.Now().Add(5 * time.Second)
	for s.DB.Stats().WaitCount == baseline && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s.DB.Stats().WaitCount == baseline {
		close(release)
		t.Fatal("request never entered database")
	}
	cancel()
	close(release)
	if e = <-blocker; e != nil {
		t.Fatal(e)
	}
	r := <-response
	if e = <-requestErr; e != nil {
		t.Fatal(e)
	}
	defer r.Body.Close()
	data, _ := io.ReadAll(r.Body)
	if r.StatusCode != 201 {
		t.Fatalf("request not drained: %d %s", r.StatusCode, data)
	}
	if e = <-done; e != nil {
		t.Fatal(e)
	}
	b, e := (&wallet.Service{Store: s}).Get(ctx, root.ID, root.ID)
	if e != nil || b.Posted != 5_000_000_001 {
		t.Fatal("committed adjustment lost", b, e)
	}
}
