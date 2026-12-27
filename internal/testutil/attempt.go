package testutil

import (
	"context"
	"github.com/AliyahZombie/SubShare/internal/store"
	"testing"
	"time"
)

// Attempt seeds fictional protocol-independent records for durable billing tests.
func Attempt(t *testing.T, d string) *store.Store {
	t.Helper()
	s := Open(t, d)
	ctx := context.Background()
	if e := s.Migrate(ctx); e != nil {
		t.Fatal(e)
	}
	if e := s.Configure(ctx, "CNY"); e != nil {
		t.Fatal(e)
	}
	now := time.Now().Unix()
	e := s.Write(ctx, func(tx *store.Tx) error {
		queries := []string{
			"INSERT INTO users VALUES('root','root','fictional','root',0,0)", "INSERT INTO users VALUES('user','user','fictional','user',0,0)", "INSERT INTO users VALUES('other','other','fictional','user',0,0)",
			"INSERT INTO wallets(user_id,balance_nanos,version) VALUES('root',0,0),('user',1000000000,1),('other',0,0)",
			"INSERT INTO wallet_entries VALUES('funding','user','root',1000000000,0,1000000000,'CNY','fixture funding','fixture-funding','fixture',1,0)",
			"INSERT INTO upstream_credentials VALUES('credential','agy','default','active',1,'alias@example.invalid','Alias','synthetic-subject','direct','[\"fixture-model\"]',2,0,0,'unknown','fixture','encrypted',0)",
			"INSERT INTO credential_revisions VALUES('credential',1,'default',1,'1.0','active','root',0)",
		}
		for _, q := range queries {
			if _, e := tx.Exec(ctx, q); e != nil {
				return e
			}
		}
		_, e := tx.Exec(ctx, "INSERT INTO api_keys(id,user_id,key_hash,prefix,label,created_at) VALUES('key','user','hash','prefix','fixture',?)", now)
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func AddAttempt(t *testing.T, s *store.Store, id string) {
	t.Helper()
	_, e := s.DB.Exec(s.SQL("INSERT INTO request_attempts(id,user_id,api_key_id,credential_id,credential_version,model,lease_expires_at,route,profile_version,state,error_code,metering_state,bytes_received,created_at) VALUES(?,'user','key','credential',1,'fixture-model',?,'inference','agy-v1','prepared','','pending',0,0)"), id, time.Now().Add(30*time.Second).Unix())
	if e != nil {
		t.Fatal(e)
	}
}
