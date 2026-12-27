package testutil

import (
	"context"
	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/store"
	"testing"
)

func APIKey(t *testing.T, s *store.Store, user string) string {
	t.Helper()
	_, secret, e := auth.New(s).CreateAPIKey(context.Background(), user, user, "fixture")
	if e != nil {
		t.Fatal(e)
	}
	return secret
}
