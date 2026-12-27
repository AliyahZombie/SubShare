package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/testutil"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func keys() *Keyring {
	return &Keyring{Active: "v1", Keys: map[string][]byte{"v1": bytes.Repeat([]byte{3}, 32), "v2": bytes.Repeat([]byte{7}, 32)}}
}
func fixture(t *testing.T, dialect string) (*Repository, string) {
	t.Helper()
	s := testutil.Open(t, dialect)
	ctx := context.Background()
	if e := s.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	if e := s.Configure(ctx, "CNY"); e != nil {
		t.Fatal(e)
	}
	e := s.Write(ctx, func(tx *store.Tx) error {
		for _, id := range []string{"root", "user", "other"} {
			role := "user"
			if id == "root" {
				role = "root"
			}
			if _, e := tx.Exec(ctx, "INSERT INTO users(id,username,password_hash,role,created_at) VALUES(?,?,'not-a-password',?,0)", id, id, role); e != nil {
				return e
			}
			if _, e := tx.Exec(ctx, "INSERT INTO wallets(user_id,balance_nanos) VALUES(?,1000000000)", id); e != nil {
				return e
			}
			if _, e := tx.Exec(ctx, "INSERT INTO api_keys(id,user_id,key_hash,prefix,label,created_at) VALUES(?,?,?,?,?,0)", id, id, id+"hash", id, "fixture"); e != nil {
				return e
			}
		}
		return nil
	})
	if e != nil {
		t.Fatal(e)
	}
	return &Repository{Store: s, Keys: keys()}, "root"
}
func input() CredentialInput {
	return CredentialInput{Credential: Credential{Provider: "agy", Status: "active", AliasEmail: "alias@example.invalid", AliasName: "Alias", EgressMode: "direct", MaxConcurrency: 2, Models: []string{"stub-model"}}, Secret: Secret{AccessToken: "fictional-upstream-secret", RefreshToken: "fictional-refresh-secret", NativeProfile: []byte(`{"email":"fictional-private@example.invalid"}`)}}
}
func TestCrypto(t *testing.T) {
	k := keys()
	id, c, e := k.Seal("one", 1, input().Secret)
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(c, "fictional") {
		t.Fatal("plaintext")
	}
	for _, a := range []struct {
		id, key string
		v       int64
		c       string
	}{{"two", id, 1, c}, {"one", id, 2, c}, {"one", "v2", 1, c}, {"one", id, 1, c[:len(c)-4] + "AAAA"}} {
		if _, e = k.Open(a.id, a.key, a.v, a.c); e == nil {
			t.Fatal("tamper accepted")
		}
	}
	if _, e = k.Open("one", id, 1, c); e != nil {
		t.Fatal(e)
	}
	k.Keys[id] = bytes.Repeat([]byte{9}, 32)
	if _, e = k.Open("one", id, 1, c); e == nil {
		t.Fatal("wrong key")
	}
}
func checkCredential(t *testing.T, dialect string) {
	r, root := fixture(t, dialect)
	ctx := context.Background()
	c, e := r.Save(ctx, root, "", input())
	if e != nil {
		t.Fatal(e)
	}
	if c.GroupID != "default" || c.Subject == "" {
		t.Fatal(c)
	}
	var encrypted string
	r.Store.QueryRow(ctx, "SELECT secret_cipher FROM upstream_credentials WHERE id=?", c.ID).Scan(&encrypted)
	if strings.Contains(encrypted, input().Secret.AccessToken) {
		t.Fatal("plaintext")
	}
	if _, e = r.Save(ctx, "user", "", input()); e == nil {
		t.Fatal("RBAC")
	}
	bad := input()
	bad.GroupID = "missing"
	if _, e = r.Save(ctx, root, "", bad); e == nil {
		t.Fatal("group")
	}
	if _, e = r.Store.DB.ExecContext(ctx, "DELETE FROM billing_groups WHERE id='default'"); e == nil {
		t.Fatal("default deleted")
	}
	in := input()
	in.Credential = c
	in.AliasName = "new"
	r.Keys.Active = "v2"
	var wg sync.WaitGroup
	var success int
	var mu sync.Mutex
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, e := r.Save(ctx, root, c.ID, in); e == nil {
				mu.Lock()
				success++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if success != 1 {
		t.Fatal("CAS", success)
	}
	now, e := r.Get(ctx, c.ID)
	if e != nil || now.Version != 2 || now.Subject != c.Subject {
		t.Fatal(now, e)
	}
	if _, e = r.Secret(ctx, now); e != nil {
		t.Fatal(e)
	}
	if e = r.Delete(ctx, root, now.ID, now.Version); e != nil {
		t.Fatal(e)
	}
	if _, e = r.Secret(ctx, now); e == nil {
		t.Fatal("deleted secret")
	}
}
func TestCredentialVersionGroupForeignKey(t *testing.T) { checkCredential(t, "sqlite") }
func TestPostgresCredential(t *testing.T)               { checkCredential(t, "postgres") }
func TestCredentialKeyFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "key.json")
	b, e := json.Marshal(keys())
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(p, b, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = LoadKeyring(p); e != nil {
		t.Fatal(e)
	}
	if e = os.Chmod(p, 0644); e != nil {
		t.Fatal(e)
	}
	if _, e = LoadKeyring(p); e == nil {
		t.Fatal("insecure mode")
	}
	os.Chmod(p, 0600)
	os.WriteFile(p, append(b, []byte(` {}`)...), 0600)
	if _, e = LoadKeyring(p); e == nil {
		t.Fatal("trailing data")
	}
	os.WriteFile(p, []byte(`{}`), 0600)
	if _, e = LoadKeyring(p); e == nil {
		t.Fatal("invalid key")
	}
}

func checkGroupRevision(t *testing.T, d string) {
	r, root := fixture(t, d)
	ctx := context.Background()
	c, e := r.Save(ctx, root, "", input())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Store.DB.ExecContext(ctx, "INSERT INTO billing_groups(id,name,multiplier,version) VALUES('special','special','1.5',7)"); e != nil {
		t.Fatal(e)
	}
	in := input()
	in.Credential = c
	in.GroupID = "special"
	c, e = r.Save(ctx, root, c.ID, in)
	if e != nil {
		t.Fatal(e)
	}
	var group, multiplier, actor string
	var version int64
	e = r.Store.QueryRow(ctx, "SELECT billing_group_id,group_version,multiplier,actor_id FROM credential_revisions WHERE credential_id=? AND version=2", c.ID).Scan(&group, &version, &multiplier, &actor)
	if e != nil || group != "special" || version != 7 || multiplier != "1.5" || actor != root {
		t.Fatal("group snapshot", e)
	}
	r.Store.QueryRow(ctx, "SELECT billing_group_id FROM credential_revisions WHERE credential_id=? AND version=1", c.ID).Scan(&group)
	if group != "default" {
		t.Fatal("prior group lost")
	}
	if _, e = r.Store.DB.ExecContext(ctx, r.Store.SQL("UPDATE credential_revisions SET multiplier='0' WHERE credential_id=?"), c.ID); e == nil {
		t.Fatal("revision mutable")
	}
	if _, e = r.Store.DB.ExecContext(ctx, "DELETE FROM billing_groups WHERE id='special'"); e == nil {
		t.Fatal("orphaned group")
	}
	if _, e = r.Store.DB.ExecContext(ctx, r.Store.SQL("UPDATE upstream_credentials SET billing_group_id=NULL WHERE id=?"), c.ID); e == nil {
		t.Fatal("null group")
	}
}
func TestCredentialGroupRevision(t *testing.T)         { checkGroupRevision(t, "sqlite") }
func TestPostgresCredentialGroupRevision(t *testing.T) { checkGroupRevision(t, "postgres") }

func TestSavePreAllocatedCredentialID(t *testing.T) {
	r, root := fixture(t, "sqlite")
	ctx := context.Background()

	preID := store.ID()
	var discoveredID string
	r.DiscoverModels = func(_ context.Context, c Credential, _ Secret) ([]string, error) {
		discoveredID = c.ID
		return nil, ErrModels
	}
	in := input()
	in.ID = preID
	in.Models = nil
	saved, err := r.Save(ctx, root, "", in)
	if err != nil {
		t.Fatal(err)
	}
	if saved.ID != preID || saved.Version != 1 || saved.Subject == "" {
		t.Fatalf("pre-allocated save mismatch: got=%+v wantID=%q", saved, preID)
	}
	if discoveredID != preID {
		t.Fatalf("DiscoverModels received ID=%q, want pre-allocated %q", discoveredID, preID)
	}
	if secret, err := r.Secret(ctx, saved); err != nil || secret.AccessToken != in.Secret.AccessToken {
		t.Fatalf("failed decrypting secret for pre-allocated ID: %v", err)
	}

	// Duplicate create with the same pre-allocated ID must fail with ErrConflict (never overwrite).
	dup := input()
	dup.ID = preID
	dup.GroupID = "default"
	dup.QuotaState = "unknown"
	if _, err := r.Save(ctx, root, "", dup); !errors.Is(err, auth.ErrConflict) {
		t.Fatalf("duplicate pre-allocated ID expected ErrConflict, got %v", err)
	}
	if err := r.CheckImport(ctx, root, dup.Credential, dup.Secret); !errors.Is(err, auth.ErrConflict) {
		t.Fatalf("CheckImport duplicate pre-allocated ID expected ErrConflict, got %v", err)
	}

	// Invalid pre-allocated ID must fail with ErrInput.
	for _, badID := range []string{"../escape", "bad/slash", "has space", strings.Repeat("a", 65)} {
		bad := input()
		bad.ID = badID
		bad.GroupID = "default"
		bad.QuotaState = "unknown"
		if _, err := r.Save(ctx, root, "", bad); !errors.Is(err, auth.ErrInput) {
			t.Fatalf("invalid pre-allocated ID %q expected ErrInput, got %v", badID, err)
		}
		if err := r.CheckImport(ctx, root, bad.Credential, bad.Secret); !errors.Is(err, auth.ErrInput) {
			t.Fatalf("CheckImport invalid ID %q expected ErrInput, got %v", badID, err)
		}
	}

	// Normal update semantics using id != "" still work and increment Version.
	upd := input()
	upd.Credential = saved
	upd.AliasName = "Updated PreAllocated"
	updated, err := r.Save(ctx, root, saved.ID, upd)
	if err != nil || updated.ID != preID || updated.Version != 2 || updated.AliasName != "Updated PreAllocated" {
		t.Fatalf("update after pre-allocated create failed: %+v err=%v", updated, err)
	}
}

func TestDeleteHardeningAndEviction(t *testing.T) {
	r, root := fixture(t, "sqlite")
	ctx := context.Background()

	factory := NewFactory()
	defer factory.Close()

	var deletedIDs []string
	r.AfterDelete = func(id string) {
		deletedIDs = append(deletedIDs, id)
		factory.Evict(id)
	}

	// Evicting an absent credential is a safe no-op.
	factory.Evict("nonexistent")

	in := input()
	c, err := r.Save(ctx, root, "", in)
	if err != nil {
		t.Fatal(err)
	}
	cl1, err := factory.Client(c, in.Secret)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := factory.pools[c.ID]; !ok {
		t.Fatal("expected transport pool entry to be populated before delete")
	}

	// Version mismatch must fail with auth.ErrConflict and not invoke AfterDelete or evict.
	if err := r.Delete(ctx, root, c.ID, c.Version+1); !errors.Is(err, auth.ErrConflict) {
		t.Fatalf("version mismatch expected ErrConflict, got %v", err)
	}
	if len(deletedIDs) != 0 {
		t.Fatalf("AfterDelete must not fire on version conflict, got %v", deletedIDs)
	}
	if _, ok := factory.pools[c.ID]; !ok {
		t.Fatal("transport pool entry should remain after failed delete")
	}

	// Valid delete revokes the credential, invokes AfterDelete, and evicts the transport pool.
	if err := r.Delete(ctx, root, c.ID, c.Version); err != nil {
		t.Fatalf("valid delete failed: %v", err)
	}
	if len(deletedIDs) != 1 || deletedIDs[0] != c.ID {
		t.Fatalf("AfterDelete calls = %v, want [%q]", deletedIDs, c.ID)
	}
	if _, ok := factory.pools[c.ID]; ok {
		t.Fatal("expected transport pool entry to be evicted after delete")
	}
	cl2, err := factory.Client(c, in.Secret)
	if err != nil {
		t.Fatal(err)
	}
	if cl2 == cl1 {
		t.Fatal("expected new http.Client after Factory.Evict")
	}

	revoked, err := r.Get(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if revoked.Status != "revoked" || revoked.Version != c.Version+1 {
		t.Fatalf("unexpected revoked credential state: %+v", revoked)
	}

	// Double-delete with either the stale or the current revoked version must fail with auth.ErrConflict.
	for _, ver := range []int64{c.Version, revoked.Version} {
		if err := r.Delete(ctx, root, c.ID, ver); !errors.Is(err, auth.ErrConflict) {
			t.Fatalf("double-delete at v%d expected ErrConflict, got %v", ver, err)
		}
	}
	if len(deletedIDs) != 1 {
		t.Fatalf("AfterDelete must not fire on double-delete, got %v", deletedIDs)
	}

	// Version must not increment further and only one credential_deleted audit row may exist.
	after, err := r.Get(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.Version != revoked.Version || after.Status != "revoked" {
		t.Fatalf("double-delete mutated credential: %+v", after)
	}
	var auditCount int
	if err := r.Store.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE action='credential_deleted' AND target_id=?", c.ID).Scan(&auditCount); err != nil {
		t.Fatal(err)
	}
	if auditCount != 1 {
		t.Fatalf("credential_deleted audit count = %d, want 1", auditCount)
	}
}
