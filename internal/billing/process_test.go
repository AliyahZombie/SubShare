package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/AliyahZombie/SubShare/internal/metering"
	"github.com/AliyahZombie/SubShare/internal/pricing"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/testutil"
	"github.com/AliyahZombie/SubShare/internal/wallet"
)

func TestBillingProcessHelper(t *testing.T) {
	if os.Getenv("SUBSHARE_BILLING_CHILD") != "1" {
		return
	}
	ctx := context.Background()
	s, e := store.Open(ctx, os.Getenv("SUBSHARE_BILLING_DIALECT"), os.Getenv("SUBSHARE_BILLING_DSN"))
	if e != nil {
		t.Fatal("child DB unavailable")
	}
	defer s.Close()
	b := New(s)
	mode := os.Getenv("SUBSHARE_BILLING_PHASE")
	if mode == "reserve" {
		var p pricing.Snapshot
		var in metering.Input
		if e := json.Unmarshal([]byte(os.Getenv("SUBSHARE_BILLING_PRICE")), &p); e != nil {
			t.Fatal("price")
		}
		if e := json.Unmarshal([]byte(os.Getenv("SUBSHARE_BILLING_INPUT")), &in); e != nil {
			t.Fatal("input")
		}
		for i := 0; i < 10; i++ {
			id := fmt.Sprintf("child-%s-%d", os.Getenv("SUBSHARE_BILLING_SLOT"), i)
			if _, e = b.Reserve(ctx, id, 1, p, in); e != nil && !errors.Is(e, ErrBalance) {
				t.Fatal("reserve child error")
			}
		}
		return
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM)
	defer signal.Stop(stop)
	if e = os.WriteFile(os.Getenv("SUBSHARE_BILLING_READY"), []byte("ready"), 0600); e != nil {
		t.Fatal("ready marker")
	}
	select {
	case <-stop:
		if _, e = b.Settle(ctx, "crash", SettleInput{Reason: "shutdown", Dispatched: true}); e != nil {
			t.Fatal("shutdown settle")
		}
	case <-time.After(time.Minute):
		t.Fatal("parent did not stop helper")
	}
}
func processDSN(t *testing.T, s *store.Store) string {
	t.Helper()
	if s.Dialect == "sqlite" {
		var seq int
		var name, path string
		if e := s.QueryRow(context.Background(), "PRAGMA database_list").Scan(&seq, &name, &path); e != nil {
			t.Fatal(e)
		}
		return path
	}
	var schema string
	if e := s.QueryRow(context.Background(), "SELECT current_schema()").Scan(&schema); e != nil {
		t.Fatal(e)
	}
	dsn := os.Getenv("SUBSHARE_TEST_POSTGRES")
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		u, _ := url.Parse(dsn)
		q := u.Query()
		q.Set("search_path", schema)
		u.RawQuery = q.Encode()
		return u.String()
	}
	return dsn + " search_path=" + schema
}
func checkCrashProcess(t *testing.T, d string) {
	for _, graceful := range []bool{false, true} {
		t.Run(fmt.Sprintf("sigterm=%v", graceful), func(t *testing.T) {
			b, p, in := fixture(t, d)
			reserve(t, b, p, in, "crash")
			binary, e := os.Executable()
			if e != nil {
				t.Fatal(e)
			}
			ready := filepath.Join(t.TempDir(), "ready")
			cmd := exec.Command(binary, "-test.run=^TestBillingProcessHelper$")
			cmd.Env = append(os.Environ(), "SUBSHARE_BILLING_CHILD=1", "SUBSHARE_BILLING_DIALECT="+d, "SUBSHARE_BILLING_DSN="+processDSN(t, b.Store), "SUBSHARE_BILLING_PHASE=streaming", "SUBSHARE_BILLING_READY="+ready)
			if e = cmd.Start(); e != nil {
				t.Fatal("child start")
			}
			t.Cleanup(func() { _ = cmd.Process.Kill() })
			deadline := time.Now().Add(10 * time.Second)
			for {
				if _, e = os.Stat(ready); e == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("child did not reach ready")
				}
				time.Sleep(5 * time.Millisecond)
			}
			if graceful {
				e = cmd.Process.Signal(syscall.SIGTERM)
			} else {
				e = cmd.Process.Kill()
			}
			if e != nil {
				t.Fatal(e)
			}
			e = cmd.Wait()
			if graceful && e != nil {
				t.Fatal("SIGTERM child failed")
			}
			if !graceful && e == nil {
				t.Fatal("kill did not terminate")
			}
			if !graceful {
				future := time.Now().Add(time.Hour)
				b.Now = func() time.Time { return future }
			}
			var wg sync.WaitGroup
			for i := 0; i < 8; i++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					if e := b.Recover(context.Background()); e != nil {
						t.Error(e)
					}
				}()
			}
			wg.Wait()
			r, events, e := b.Bill(context.Background(), "user", "crash")
			if e != nil || r.Phase != "settled" || len(events) != 1 || events[0].Charge != 100000 {
				t.Fatal("recovery not single", e, events)
			}
			reconcile(t, b.Store)
		})
	}
}
func TestCrashRecoveryProcessMatrix(t *testing.T)         { checkCrashProcess(t, "sqlite") }
func TestPostgresCrashRecoveryProcessMatrix(t *testing.T) { checkCrashProcess(t, "postgres") }
func checkAdmissionProcess(t *testing.T, d string) {
	b, p, in := fixture(t, d)
	if _, _, e := (&wallet.Service{Store: b.Store}).Adjust(context.Background(), wallet.Adjustment{ActorID: "root", UserID: "user", Delta: -999000000, Currency: "CNY", Reason: "fixture process budget", Key: "process-budget"}); e != nil {
		t.Fatal(e)
	}
	for c := 0; c < 3; c++ {
		for i := 0; i < 10; i++ {
			testutil.AddAttempt(t, b.Store, fmt.Sprintf("child-%d-%d", c, i))
		}
	}
	binary, _ := os.Executable()
	commands := []*exec.Cmd{}
	for c := 0; c < 3; c++ {
		cmd := exec.Command(binary, "-test.run=^TestBillingProcessHelper$")
		cmd.Env = append(os.Environ(), "SUBSHARE_BILLING_CHILD=1", "SUBSHARE_BILLING_DIALECT="+d, "SUBSHARE_BILLING_DSN="+processDSN(t, b.Store), "SUBSHARE_BILLING_PHASE=reserve", "SUBSHARE_BILLING_SLOT="+fmt.Sprint(c), "SUBSHARE_BILLING_PRICE="+encode(p), "SUBSHARE_BILLING_INPUT="+encode(in))
		if e := cmd.Start(); e != nil {
			t.Fatal(e)
		}
		commands = append(commands, cmd)
	}
	for _, cmd := range commands {
		if e := cmd.Wait(); e != nil {
			t.Fatal("admission child failed")
		}
	}
	var count int
	if e := b.Store.QueryRow(context.Background(), "SELECT count(*) FROM billing_reservations").Scan(&count); e != nil || count != 2 {
		t.Fatal("cross-process overspend", count, e)
	}
	_, holds := posted(t, b.Store)
	if holds != 800000 {
		t.Fatal("hold mismatch")
	}
	reconcile(t, b.Store)
}
func TestConcurrentAdmissionProcess(t *testing.T)         { checkAdmissionProcess(t, "sqlite") }
func TestPostgresConcurrentAdmissionProcess(t *testing.T) { checkAdmissionProcess(t, "postgres") }
