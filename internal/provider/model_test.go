package provider

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"strings"
	"testing"
)

func TestAGYExactModelIdentity(t *testing.T) {
	adapter, _ := Resolve("agy")
	model := func(route Route, b []byte, encoding string) (string, error) {
		r, _ := http.NewRequest("POST", "/", bytes.NewReader(b))
		r.Header.Set("Content-Encoding", encoding)
		p, e := adapter.ParseRequest(r.Context(), route, r)
		return p.Model, e
	}
	route, e := CanonicalTarget("POST", "https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse")
	if e != nil {
		t.Fatal(e)
	}
	cases := []struct {
		name, body, want string
		bad              bool
	}{
		{"native envelope", `{"project":"fixture","requestId":"id","request":{"contents":[{"role":"user","parts":[{"text":"x"}]}],"generationConfig":{"maxOutputTokens":12}},"model":"gemini-4-hydrogen-low"}`, "gemini-4-hydrogen-low", false},
		{"model only in request", `{"request":{"model":"gemini-4-hydrogen-low","contents":[{}]}}`, "", true},
		{"conflicting model identities", `{"model":"gemini-4-hydrogen-low","request":{"model":"fixture","contents":[{}]}}`, "", true},
		{"non native field", `{"model":"gemini-4-hydrogen-low evil","request":{"contents":[{}]}}`, "", true},
		{"missing model", `{"request":{"contents":[{}]}}`, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, e := model(route.Route, []byte(tc.body), "")
			if tc.bad {
				if e == nil {
					t.Fatal("invalid model identity accepted")
				}
				return
			}
			if e != nil || got != tc.want {
				t.Fatalf("model=%q error=%v", got, e)
			}
		})
	}
	for _, body := range []string{`{"model":null,"request":{"contents":[{}]}}`, `{"model":1,"request":{"contents":[{}]}}`, `{"model":"","request":{"contents":[{}]}}`, `{"model":"stub-model","request":{"contents":[{}]}} {}`} {
		if _, e := model(route.Route, []byte(body), ""); e == nil {
			t.Fatal("malformed/ambiguous identity accepted")
		}
	}
	if _, e := model(route.Route, []byte("bad gzip"), "gzip"); e == nil {
		t.Fatal("bad gzip accepted")
	}
	var oversized bytes.Buffer
	bigzip := gzip.NewWriter(&oversized)
	bigzip.Write(bytes.Repeat([]byte{'x'}, BodyLimit+1))
	bigzip.Close()
	if _, e := model(route.Route, oversized.Bytes(), "gzip"); e == nil {
		t.Fatal("expanded body limit")
	}
	var packed bytes.Buffer
	z := gzip.NewWriter(&packed)
	z.Write([]byte(cases[0].body))
	z.Close()
	if got, e := model(route.Route, packed.Bytes(), "gzip"); e != nil || got != "gemini-4-hydrogen-low" {
		t.Fatalf("gzip model=%q error=%v", got, e)
	}
	if _, e = model(route.Route, packed.Bytes(), "br"); e == nil {
		t.Fatal("unsupported encoding")
	}
	if _, e = model(route.Route, []byte(strings.Repeat("x", BodyLimit+1)), ""); e == nil {
		t.Fatal("oversized body")
	}
	nonInference, _ := CanonicalTarget("POST", "https://daily-cloudcode-pa.googleapis.com/v1internal:fetchAvailableModels")
	if m, e := model(nonInference.Route, []byte(`{}`), ""); e != nil || m != "" {
		t.Fatal(m, e)
	}
	request, _ := http.NewRequest("POST", "https://daily-cloudcode-pa.googleapis.com/v1internal:generateContent", nil)
	r, e := CanonicalTarget(request.Method, request.URL.String())
	if e != nil || r.Route.Kind != "inference" {
		t.Fatal(e)
	}
}
