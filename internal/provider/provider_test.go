package provider

import (
	"errors"
	"testing"
)

func TestRoute(t *testing.T) {
	for _, r := range Routes() {
		target, e := CanonicalTarget(r.Method, "https://"+r.Host+r.Path+map[bool]string{true: "?access_token=synthetic"}[r.Kind == "tokeninfo"])
		if e != nil || target.Route.Name != r.Name {
			t.Fatal(r, e)
		}
	}
}
func TestTargetCanonicalization(t *testing.T) {
	for _, s := range []string{"https://cloudcode-pa.googleapis.com.evil/v1internal:generateContent", "https://CLOUDCODE-pa.googleapis.com/v1internal:generateContent", "https://cloudcode-pa.googleapis.com:443/v1internal:generateContent", "https://cloudcode-pa.googleapis.com/v1internal%3agenerateContent", "https://cloudcode-pa.googleapis.com/v1internal:generateContent?alt=sse&alt=json", "https://cloudcode-pa.googleapis.com/v1internal:generateContent?%61lt=sse&alt=json", "https://cloudcode-pa.googleapis.com/v1internal:generateContent?action=delete", "https://cloudcode-pa.googleapis.com/v1internal:generateContent#x", "https://generativelanguage.googleapis.com/v1beta/models", "https://api.anthropic.com/v1/messages"} {
		if _, e := CanonicalTarget("POST", s); e == nil {
			t.Fatal(s)
		}
	}
}
func TestResolve(t *testing.T) {
	if a, e := Resolve("agy"); e != nil || a.ID() != "agy" {
		t.Fatal(e)
	}
	for _, id := range []string{"", "AGY", " agy", "claude", "unknown"} {
		if _, e := Resolve(id); !errors.Is(e, ErrUnsupportedProvider) {
			t.Fatal(id, e)
		}
	}
}
