package agy

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/AliyahZombie/SubShare/internal/provider"
)

func TestAppRoutes(t *testing.T) {
	for _, raw := range []string{
		"https://aicode.googleapis.com/v1alpha:fetchConfig?platform=linux",
		"https://cloudcode-pa.googleapis.com/v1internal/buildWithGooglePlugins?page_size=1000&page_token=next123",
		"https://cloudcode-pa.googleapis.com/v1internal/agentPlugins?page_size=1000",
		"https://aicode.googleapis.com/v1alpha/remote:searchExtensions?platform=linux-x64",
		"https://cloudcode-pa.googleapis.com/v1internal/cascadeNuxes",
		"https://cloudcode-pa.googleapis.com/v1internal/buildWithGooglePlugins?platform=linux",
		"https://www.googleapis.com/oauth2/v3/tokeninfo?access_token=synthetic-run",
	} {
		expected, _ := url.Parse(raw)
		target, e := CanonicalTarget("GET", raw)
		if e != nil || target.Query != expected.Query().Encode() {
			t.Fatalf("needed route denied %s: %v", raw, e)
		}
		if _, e = CanonicalTarget("POST", raw); e == nil {
			t.Fatal("method open")
		}
	}
	for _, raw := range []string{
		"https://aicode.googleapis.com/v1alpha:fetchConfig?platform=linux&access_token=secret",
		"https://aicode.googleapis.com/v1alpha:fetchConfig?platform=linux&platform=win32",
		"https://www.googleapis.com/oauth2/v3/tokeninfo?access_token=run&platform=linux",
		"https://generativelanguage.googleapis.com/v1/models",
		"https://cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels?platform=linux",
		"https://www.googleapis.com/oauth2/v3/tokeninfo?access_token=a&access_token=b",
		"https://www.googleapis.com/oauth2/v3/tokeninfo?key=anything",
	} {
		if _, e := CanonicalTarget("GET", raw); e == nil {
			t.Fatalf("unexpected route accepted: %s", raw)
		}
	}
}

func TestAppIdentityModelCatalogFilter(t *testing.T) {
	fixture := `{"models":{"fixture":{"displayName":"Fixture Model","maxOutputTokens":8192,"supportsToolCalls":true,"supportsThinking":true,"email":"fictional-private@example.invalid","newField":42},"disallowed":{"displayName":"Hidden"}},"defaultAgentModelId":"fixture"}`
	var compressed bytes.Buffer
	z := gzip.NewWriter(&compressed)
	z.Write([]byte(fixture))
	z.Close()
	u, _ := url.Parse("https://cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels")
	r := &http.Response{StatusCode: 200, Body: io.NopCloser(&compressed), Header: http.Header{"Content-Encoding": {"gzip"}, "ETag": {"invalid"}, "Digest": {"invalid"}}, Request: &http.Request{URL: u}}
	e := provider.ProjectResponse(r, provider.Identity{Subject: "virtual", AliasEmail: "alias@example.invalid", DisplayName: "Alias", AllowedModels: map[string]bool{"fixture": true}})
	if e != nil {
		t.Fatal(e)
	}
	b, _ := io.ReadAll(r.Body)
	got := string(b)
	if strings.Contains(got, "fictional-private") || strings.Contains(got, "disallowed") || !strings.Contains(got, `"maxOutputTokens":8192`) || !strings.Contains(got, `"newField":42`) || !strings.Contains(got, `"supportsToolCalls":true`) || r.Header.Get("Content-Encoding") != "" || r.Header.Get("ETag") != "" {
		t.Fatalf("catalog projection unexpected: %s", got)
	}
}
