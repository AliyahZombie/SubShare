package httpapi_test

import (
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestOpenAPI(t *testing.T) {
	data, e := os.ReadFile("../../api/openapi.yaml")
	if e != nil {
		t.Fatal(e)
	}
	var doc map[string]any
	if e = yaml.Unmarshal(data, &doc); e != nil {
		t.Fatal(e)
	}
	if doc["openapi"] != "3.1.0" {
		t.Fatal("OpenAPI version")
	}
	f := setup(t, "sqlite")
	actual := map[string]bool{}
	for _, route := range f.api.Routes() {
		actual[route] = true
	}
	paths := doc["paths"].(map[string]any)
	for path, raw := range paths {
		for method, operation := range raw.(map[string]any) {
			if method == "parameters" {
				continue
			}
			key := strings.ToUpper(method) + " " + path
			if !actual[key] {
				t.Fatal("documented route not implemented:", key)
			}
			if operation.(map[string]any)["responses"] == nil {
				t.Fatal("missing responses", key)
			}
			delete(actual, key)
		}
	}
	if len(actual) != 0 {
		t.Fatal("undocumented routes:", actual)
	}
	// Resolve every local component reference to prevent dangling API contracts.
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, v := range x {
				if k == "$ref" {
					ref := v.(string)
					if !strings.HasPrefix(ref, "#/") {
						t.Fatal("external ref", ref)
					}
					var node any = doc
					for _, p := range strings.Split(ref[2:], "/") {
						m, ok := node.(map[string]any)
						if !ok || m[p] == nil {
							t.Fatal("dangling ref", ref)
						}
						node = m[p]
					}
				} else {
					walk(v)
				}
			}
		case []any:
			for _, v := range x {
				walk(v)
			}
		}
	}
	walk(doc)
	// Every route must document at least one successful response schema or
	// state payload, not merely an empty description placeholder.
	for path, raw := range paths {
		for method, operation := range raw.(map[string]any) {
			if method == "parameters" {
				continue
			}
			responses := operation.(map[string]any)["responses"].(map[string]any)
			if responses["200"] == nil && responses["201"] == nil && responses["202"] == nil {
				t.Fatal("missing success response", strings.ToUpper(method), path)
			}
		}
	}
}
