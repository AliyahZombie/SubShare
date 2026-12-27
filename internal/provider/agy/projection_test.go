package agy

import (
	"bytes"
	"compress/gzip"
	"context"
	"github.com/AliyahZombie/SubShare/internal/provider"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestAliasUserInfoIdentityProjectionResponseHeaders(t *testing.T) {
	body := `{"email":"fictional-real@example.invalid","id":"real-subject","name":"Private name","userInfo":{"email":"fictional-real@example.invalid","userId":"real-subject","profile":{"displayName":"Private name","refresh_token":"private-token"}},"currentTier":{"id":"premium","name":"Tier name","eligible":true},"cloudaicompanionProject":"projects/protocol-required","futureField":{"enabled":true},"id_token":"signed.private.token","access_token":"private-token"}`
	for _, encoding := range []string{"", "gzip"} {
		var b bytes.Buffer
		if encoding == "gzip" {
			z := gzip.NewWriter(&b)
			z.Write([]byte(body))
			z.Close()
		} else {
			b.WriteString(body)
		}
		r, _ := http.NewRequest("GET", "https://www.googleapis.com/oauth2/v2/userinfo", nil)
		res := &http.Response{StatusCode: 200, Request: r, Body: io.NopCloser(&b), Header: http.Header{"Content-Encoding": []string{encoding}, "Etag": []string{"old"}, "Digest": []string{"old"}, "Signature": []string{"old"}, "Content-Length": []string{"2"}}}
		e := (&Adapter{}).RewriteResponse(context.Background(), res, provider.Identity{Subject: "virtual-sub", AliasEmail: "alias@example.invalid", DisplayName: "Alias"})
		if e != nil {
			t.Fatal(e)
		}
		got, _ := io.ReadAll(res.Body)
		for _, secret := range []string{"fictional-real", "real-subject", "Private name", "private-token", "signed.private"} {
			if strings.Contains(string(got), secret) {
				t.Fatal("identity leak")
			}
		}
		for _, s := range []string{"virtual-sub", "alias@example.invalid", "projects/protocol-required", "eligible", "futureField"} {
			if !strings.Contains(string(got), s) {
				t.Fatal("protocol data missing", s)
			}
		}
		for _, k := range []string{"Content-Encoding", "ETag", "Digest", "Signature"} {
			if res.Header.Get(k) != "" {
				t.Fatal("invalidated header retained", k)
			}
		}
		if res.ContentLength != int64(len(got)) || res.Header.Get("Cache-Control") != "no-store" {
			t.Fatal("length/cache")
		}
	}
}
func TestTokenInfo(t *testing.T) {
	for _, q := range []string{"access_token=x&access_token=y", "access_token=x&%61ccess_token=y", "id_token=x", "access_token=x&alt=json"} {
		if _, e := CanonicalTarget("GET", "https://www.googleapis.com/oauth2/v3/tokeninfo?"+q); e == nil {
			t.Fatal("query bypass")
		}
	}
}
func TestIdentityProjectionErrors(t *testing.T) {
	res := &http.Response{StatusCode: 403, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"fictional-real@example.invalid private-token"}}`)), Header: http.Header{}}
	if e := provider.ProjectResponse(res, provider.Identity{Subject: "v", AliasEmail: "alias@example.invalid", DisplayName: "Alias"}); e != nil {
		t.Fatal(e)
	}
	b, _ := io.ReadAll(res.Body)
	if strings.Contains(string(b), "private") || strings.Contains(string(b), "fictional-real") {
		t.Fatal("error identity leaked")
	}
}
