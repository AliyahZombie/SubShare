package httpapi_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"golang.org/x/crypto/bcrypt"
)

func checkCreateUser(t *testing.T, dialect string) {
	f := setup(t, dialect)
	f.api.Options.Registration = false
	root := browserHeaders(t, f, "root")
	user := browserHeaders(t, f, "alice")
	body := map[string]any{"username": " New.User ", "password": password}
	expect(t, request(t, f.api, "POST", "/api/auth/register", body, nil), 403)
	expect(t, request(t, f.api, "POST", "/api/users", body, map[string]string{"Origin": origin}), 401)
	expect(t, request(t, f.api, "POST", "/api/users", body, user), 403)
	w := request(t, f.api, "POST", "/api/users", body, root)
	expect(t, w, 201)
	var u auth.User
	if err := json.Unmarshal(w.Body.Bytes(), &u); err != nil {
		t.Fatal(err)
	}
	if u.Username != "new.user" || u.Role != "user" || u.Disabled || strings.Contains(w.Body.String(), "hash") || strings.Contains(w.Body.String(), password) {
		t.Fatal("unsafe user response", w.Body.String())
	}
	ctx := context.Background()
	var hash string
	var balance, holds, version int64
	if err := f.store.QueryRow(ctx, "SELECT password_hash FROM users WHERE id=?", u.ID).Scan(&hash); err != nil || bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
		t.Fatal("password not hashed", err)
	}
	if err := f.store.QueryRow(ctx, "SELECT balance_nanos,open_holds_nanos,version FROM wallets WHERE user_id=?", u.ID).Scan(&balance, &holds, &version); err != nil || balance != 0 || holds != 0 || version != 0 {
		t.Fatal("wallet defaults", err)
	}
	var audits int
	if err := f.store.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE actor_id=? AND target_id=? AND action='user_created'", f.root.ID, u.ID).Scan(&audits); err != nil || audits != 1 {
		t.Fatal("creation audit", err)
	}
	expect(t, request(t, f.api, "POST", "/api/users", body, root), 409)
	for _, invalid := range []map[string]any{
		{"username": "xy", "password": password},
		{"username": "bad@email.test", "password": password},
		{"username": "bad space", "password": password},
		{"username": strings.Repeat("a", 33), "password": password},
		{"username": "new-password", "password": "short"},
		{"username": "new-password", "password": strings.Repeat("a", 73)},
		{"username": "new-password", "password": strings.Repeat("界", 25)},
		{"username": "new-password", "password": "long-password\x00"},
		{"username": "new-password", "password": password, "role": "root"},
		{"username": "new-password", "password": password, "balance": "10"},
		{"username": "new-password", "password": password, "email": "a@example.test"},
		{"username": 123, "password": password},
		{"username": "new-password"},
	} {
		expect(t, request(t, f.api, "POST", "/api/users", invalid, root), 400)
	}
	// A newly created account is immediately usable with the normal login flow.
	expect(t, request(t, f.api, "POST", "/api/auth/login", map[string]any{"username": u.Username, "password": password, "mode": "cookie"}, map[string]string{"Origin": origin}), 200)
}
func TestAdminCreateUserRegistrationDisabled(t *testing.T)         { checkCreateUser(t, "sqlite") }
func TestPostgresAdminCreateUserRegistrationDisabled(t *testing.T) { checkCreateUser(t, "postgres") }
