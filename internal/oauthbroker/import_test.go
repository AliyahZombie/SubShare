package oauthbroker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/AliyahZombie/SubShare/internal/pricing"
	"github.com/AliyahZombie/SubShare/internal/testutil"
	"github.com/AliyahZombie/SubShare/internal/upstream"
	"github.com/creack/pty"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestProfileImportAutomaticallyConfiguresModels(t *testing.T) {
	for _, mode := range []string{"detected", "explicit", "failed", "empty"} {
		t.Run(mode, func(t *testing.T) {
			repo := repoFixture(t, "sqlite")
			if _, err := (pricing.Repository{Store: repo.Store}).Save(context.Background(), []byte(`{"google":{"id":"google","models":{"gemini-fallback":{"id":"gemini-fallback","limit":{"context":10000,"output":100},"cost":{"input":1,"output":2,"cache_read":0.1}}}}}`), time.Now()); err != nil {
				t.Fatal(err)
			}
			calls := 0
			repo.DiscoverModels = func(_ context.Context, c upstream.Credential, s upstream.Secret) ([]string, error) {
				calls++
				if c.GroupID != "default" || len(s.NativeProfile) == 0 || s.AccessToken != "fictional-access" {
					t.Fatal("new OAuth profile not used")
				}
				if mode == "failed" {
					return nil, upstream.ErrModels
				}
				if mode == "empty" {
					return nil, nil
				}
				return []string{"gemini-fallback-low"}, nil
			}
			options := ImportOptions{Actor: "root", Group: "default", Alias: "Shared", Egress: "direct"}
			want := []string{"gemini-fallback-low"}
			if mode == "explicit" {
				options.Models = []string{"explicit-model"}
				want = options.Models
			}
			if mode == "failed" || mode == "empty" {
				want = []string{"gemini-fallback"}
			}
			c, err := (&Importer{Repo: repo}).ImportProfileBytes(context.Background(), options, []byte(fixtureProfile))
			if err != nil || !reflect.DeepEqual(c.Models, want) {
				t.Fatal(c.Models, err)
			}
			if mode == "explicit" && calls != 0 {
				t.Fatal("explicit OAuth whitelist probed")
			}
		})
	}
}

const fixtureProfile = `{"auth_method":"consumer","id_token_email":"fictional-private@example.invalid","token":{"access_token":"fictional-access","refresh_token":"fictional-refresh","token_type":"Bearer","expiry":"2030-01-01T00:00:00Z","expires_in":3600}}`

func repoFixture(t *testing.T, d string) *upstream.Repository {
	t.Helper()
	s := testutil.Open(t, d)
	ctx := context.Background()
	if e := s.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	if e := s.Configure(ctx, "CNY"); e != nil {
		t.Fatal(e)
	}
	if _, e := s.DB.Exec(`INSERT INTO users(id,username,password_hash,role,created_at) VALUES('root','root','fixture','root',0),('user','user','fixture','user',0)`); e != nil {
		t.Fatal(e)
	}
	return &upstream.Repository{Store: s, Keys: &upstream.Keyring{Active: "v1", Keys: map[string][]byte{"v1": bytes.Repeat([]byte{7}, 32)}}}
}
func nativeFixture(t *testing.T, mode string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "agy-fixture")
	script := `#!/bin/sh
if [ "$1" = --version ]; then printf '1.5.27\n'; exit; fi
test "$1" = login && test "$2" = --no-browser || exit 9
test -t 0 && test -t 1 && test -t 2 || exit 10
read code
` + mode + "\n"
	if e := os.WriteFile(p, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	return p
}
func TestTokenProfileValidation(t *testing.T) {
	if _, e := ValidateProfile([]byte(fixtureProfile)); e != nil {
		t.Fatal(e)
	}
	for _, raw := range []string{`{}`, strings.Replace(fixtureProfile, `"consumer"`, `"adc"`, 1), strings.Replace(fixtureProfile, `"refresh_token":"fictional-refresh"`, `"refresh_token":""`, 1), strings.Replace(fixtureProfile, `"token":`, `"token":{},"token":`, 1), strings.Replace(fixtureProfile, `"expiry":"2030-01-01T00:00:00Z"`, `"expiry":"invalid"`, 1), strings.Replace(fixtureProfile, `"auth_method":`, `"client_secret":"unsupported","auth_method":`, 1)} {
		if _, e := ValidateProfile([]byte(raw)); e == nil {
			t.Fatal("invalid schema accepted")
		}
	}
}
func TestImportPTYAndCleanup(t *testing.T) {
	for _, mode := range []string{"success", "invalid", "symlink", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			repo := repoFixture(t, "sqlite")
			base := t.TempDir()
			write := `umask 077; cat > "$HOME/.gemini/antigravity-cli/antigravity-oauth-token" <<'PROFILE'
` + fixtureProfile + "\nPROFILE\n"
			switch mode {
			case "invalid":
				write = `printf '{}' > "$HOME/.gemini/antigravity-cli/antigravity-oauth-token"`
			case "symlink":
				outside := filepath.Join(t.TempDir(), "outside")
				os.WriteFile(outside, []byte(fixtureProfile), 0600)
				write = `ln -s '` + outside + `' "$HOME/.gemini/antigravity-cli/antigravity-oauth-token"`
			case "cancel":
				write = `while :; do sleep 1; done`
			}
			path := nativeFixture(t, write)
			master, slave, e := pty.Open()
			if e != nil {
				t.Fatal(e)
			}
			defer master.Close()
			defer slave.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			go func() {
				time.Sleep(100 * time.Millisecond)
				master.Write([]byte("fixture-authorization-code\n"))
				if mode == "cancel" {
					time.Sleep(100 * time.Millisecond)
					cancel()
				}
			}()
			var out bytes.Buffer
			i := Importer{Repo: repo}
			c, e := i.Login(ctx, ImportOptions{NativePath: path, Base: base, Actor: "root", Group: "default", Alias: "Shared", Egress: "direct"}, slave, &out, io.Discard)
			if mode == "success" {
				if e != nil {
					t.Fatal(e)
				}
				secret, se := repo.Secret(context.Background(), c)
				if se != nil || secret.RefreshToken != "fictional-refresh" {
					t.Fatal("encrypted import")
				}
				encoded, _ := json.Marshal(c)
				if bytes.Contains(encoded, []byte("fictional-private")) || bytes.Contains(encoded, []byte("fictional-refresh")) {
					t.Fatal("unsafe summary")
				}
			} else if e == nil {
				t.Fatal("unsafe/aborted import accepted")
			}
			entries, _ := os.ReadDir(base)
			if len(entries) != 0 {
				t.Fatal("temporary import state remains")
			}
			var n int
			repo.Store.QueryRow(context.Background(), "SELECT count(*) FROM upstream_credentials").Scan(&n)
			if mode != "success" && n != 0 {
				t.Fatal("failed import saved")
			}
		})
	}
}
func TestImportRequiresTerminalAndValidConfig(t *testing.T) {
	repo := repoFixture(t, "sqlite")
	i := Importer{Repo: repo}
	in, _ := os.Open(os.DevNull)
	defer in.Close()
	if _, e := i.Login(context.Background(), ImportOptions{}, in, io.Discard, io.Discard); e == nil {
		t.Fatal("pipe OAuth login allowed")
	}
	master, slave, _ := pty.Open()
	defer master.Close()
	defer slave.Close()
	for _, o := range []ImportOptions{{Actor: "user", Group: "default", Alias: "Shared", Egress: "direct"}, {Actor: "root", Group: "missing", Alias: "Shared", Egress: "direct"}, {Actor: "root", Group: "default", Alias: "Shared", Egress: "direct", ProxyURL: "http://secret@127.0.0.1:3"}} {
		if _, e := i.Login(context.Background(), o, slave, io.Discard, io.Discard); e == nil {
			t.Fatal("config was not rejected before native login")
		}
	}
}
func TestExplicitProfileImportReadOnly(t *testing.T) {
	repo := repoFixture(t, "sqlite")
	path := filepath.Join(t.TempDir(), "authorized-profile")
	if e := os.WriteFile(path, []byte(fixtureProfile), 0600); e != nil {
		t.Fatal(e)
	}
	i := Importer{Repo: repo}
	c, e := i.ImportProfile(context.Background(), ImportOptions{Actor: "root", Group: "default", Alias: "Explicit alias", Egress: "direct", Models: []string{"gemini-3-pro-high"}}, path)
	if e != nil {
		t.Fatal(e)
	}
	if len(c.Models) != 1 || c.Models[0] != "gemini-3-pro-high" {
		t.Fatal("import lost whitelist", c.Models)
	}
	source, e := os.ReadFile(path)
	if e != nil || string(source) != fixtureProfile {
		t.Fatal("source changed")
	}
	secret, e := repo.Secret(context.Background(), c)
	if e != nil || secret.RefreshToken != "fictional-refresh" {
		t.Fatal("encrypted profile not retained")
	}
	os.Chmod(path, 0644)
	if _, e = i.ImportProfile(context.Background(), ImportOptions{Actor: "root", Group: "default", Alias: "Alias", Egress: "direct"}, path); e == nil {
		t.Fatal("public file accepted")
	}
}

func TestWebOAuthPTYJobLifecycleAndRedaction(t *testing.T) {
	repo := repoFixture(t, "sqlite")
	ctx := context.Background()
	if _, err := repo.Store.DB.Exec(`INSERT INTO sessions(id,family_id,user_id,mode,access_hash,refresh_hash,csrf_hash,access_expires_at,refresh_expires_at,created_at) VALUES('session-fixture','family-fixture','root','cookie','access-fixture','refresh-fixture','csrf-fixture',9999999999,9999999999,1)`); err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	staleHome := filepath.Join(base, "subshare-native-stale")
	if err := os.Mkdir(staleHome, 0700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(staleHome, old, old); err != nil {
		t.Fatal(err)
	}
	cli := filepath.Join(t.TempDir(), "agy-web-fixture")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = --version ]; then printf '1.5.27\\n'; exit 0; fi\n" +
		"test \"$1\" = login && test \"$2\" = --no-browser || exit 9\n" +
		"test -t 0 && test -t 1 && test -t 2 || exit 10\n" +
		"printf 'Open https://accounts.google.com/o/oauth2/auth?state=fixture-state\\n'\n" +
		"read code\n" +
		"test \"$code\" = fixture-code || exit 11\n" +
		"umask 077\n" +
		"cat > \"$HOME/.gemini/antigravity-cli/antigravity-oauth-token\" <<'PROFILE'\n" + fixtureProfile + "\nPROFILE\n"
	if err := os.WriteFile(cli, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	manager := &WebLoginManager{Importer: &Importer{Repo: repo}, NativePath: cli, Base: base}
	if err := manager.Prepare(ctx); err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	if _, err := os.Stat(staleHome); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stale native HOME was not cleaned", err)
	}
	if _, err := manager.Start(ctx, "root", "session-fixture", ImportOptions{Actor: "root", Group: "default", Alias: "invalid models", Egress: "direct", Models: []string{"*"}}); err == nil {
		t.Fatal("invalid whitelist started native login")
	}
	job, err := manager.Start(ctx, "root", "session-fixture", ImportOptions{Actor: "root", Group: "default", Alias: "web alias", Egress: "direct", Models: []string{"gemini-3-pro-high"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := manager.Get(job.ID, "intruder", "session-fixture"); ok {
		t.Fatal("job leaked to another owner")
	}
	if _, ok := manager.Get(job.ID, "root", "other-session"); ok {
		t.Fatal("job leaked to another session")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state, _ := job.Snapshot()
		if state == "awaiting_code" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	state, authURL := job.Snapshot()
	if state != "awaiting_code" || !strings.Contains(authURL, "accounts.google.com") || strings.Contains(authURL, "fixture-code") {
		t.Fatalf("state=%s URL=%q", state, authURL)
	}
	if err = job.SubmitCode("fixture-code", "intruder", "session-fixture"); err == nil {
		t.Fatal("foreign owner submitted a code")
	}
	if err = job.SubmitCode("fixture-code", "root", "other-session"); err == nil {
		t.Fatal("foreign session submitted a code")
	}
	if err = job.SubmitCode("fixture-code", "root", "session-fixture"); err != nil {
		t.Fatal(err)
	}
	if err = job.SubmitCode("fixture-code", "root", "session-fixture"); err != nil {
		t.Fatal("retry was not idempotent", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state, _ = job.Snapshot()
		if state == "complete" || state == "failed" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if state != "complete" {
		t.Fatalf("native job state %s", state)
	}
	var persisted string
	if err = repo.Store.QueryRow(ctx, "SELECT state FROM oauth_login_jobs WHERE id=?", job.ID).Scan(&persisted); err != nil || persisted != "complete" {
		t.Fatalf("durable job state=%s err=%v", persisted, err)
	}
	if _, err = repo.Store.DB.Exec("INSERT INTO oauth_login_jobs(id,owner_id,session_id,alias_name,billing_group_id,egress_mode,state,created_at,expires_at) VALUES('stale-job','root','session-fixture','stale alias','default','direct','awaiting_code',1,9999999999)"); err != nil {
		t.Fatal(err)
	}
	if err = manager.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if err = repo.Store.QueryRow(ctx, "SELECT state FROM oauth_login_jobs WHERE id='stale-job'").Scan(&persisted); err != nil || persisted != "interrupted" {
		t.Fatalf("restart recovery state=%s err=%v", persisted, err)
	}
	secretRows, err := repo.Store.Query(ctx, "SELECT name FROM pragma_table_info('oauth_login_jobs')")
	if err != nil {
		t.Fatal(err)
	}
	defer secretRows.Close()
	for secretRows.Next() {
		var name string
		if err = secretRows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(name, "code") && name != "code_submitted" || strings.Contains(name, "url") {
			t.Fatalf("secret field persisted: %s", name)
		}
	}
	credentials, err := repo.List(ctx, "root")
	if err != nil || len(credentials) != 1 || credentials[0].AliasName != "web alias" || len(credentials[0].Models) != 1 || credentials[0].Models[0] != "gemini-3-pro-high" {
		t.Fatalf("credential import: %+v %v", credentials, err)
	}
	stored, err := repo.Secret(ctx, credentials[0])
	if err != nil || stored.RefreshToken != "fictional-refresh" {
		t.Fatal("native profile did not reach encrypted repository", err)
	}
	cancelCLI := filepath.Join(t.TempDir(), "agy-cancel-fixture")
	cancelScript := strings.Replace(script, "read code\n", "while :; do sleep 1; done\n", 1)
	if err = os.WriteFile(cancelCLI, []byte(cancelScript), 0700); err != nil {
		t.Fatal(err)
	}
	manager.NativePath = cancelCLI
	cancelJob, err := manager.Start(ctx, "root", "session-fixture", ImportOptions{Actor: "root", Group: "default", Alias: "cancel alias", Egress: "direct"})
	if err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state, _ := cancelJob.Snapshot()
		if state == "awaiting_code" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if state, _ := cancelJob.Snapshot(); state != "awaiting_code" {
		t.Fatalf("cancel job did not reach URL state: %s", state)
	}
	if err = cancelJob.Cancel("root", "session-fixture"); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state, _ := cancelJob.Snapshot()
		if state == "cancelled" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if state, _ := cancelJob.Snapshot(); state != "cancelled" {
		t.Fatalf("cancel state=%s", state)
	}
	manager.Timeout = 150 * time.Millisecond
	timeoutJob, err := manager.Start(ctx, "root", "session-fixture", ImportOptions{Actor: "root", Group: "default", Alias: "timeout alias", Egress: "direct"})
	if err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state, _ := timeoutJob.Snapshot()
		if state == "timed_out" || state == "failed" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if state, _ := timeoutJob.Snapshot(); state != "timed_out" {
		t.Fatalf("timeout state=%s", state)
	}
}

func TestImportProfileBytesRejectsExpiredNativeTokens(t *testing.T) {
	repo := repoFixture(t, "sqlite")
	importer := Importer{Repo: repo}
	expired := strings.Replace(fixtureProfile, "2030-01-01T00:00:00Z", "2020-01-01T00:00:00Z", 1)
	if _, err := importer.ImportProfileBytes(context.Background(), ImportOptions{Actor: "root", Group: "default", Alias: "expired", Egress: "direct"}, []byte(expired)); !errors.Is(err, ErrProfile) {
		t.Fatalf("expired profile accepted: %v", err)
	}
	rows, err := repo.List(context.Background(), "root")
	if err != nil || len(rows) != 0 {
		t.Fatalf("expired credential persisted: %v %v", rows, err)
	}
}
