package provider

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestCatalogFiltersConcreteModelsAndPreservesUnknownFields(t *testing.T) {
	var catalog map[string]any
	raw := `{"models":{"allowed-low":{"maxOutputTokens":1000,"customFutureField":"preserved"},"allowed-high":{"maxOutputTokens":100},"allowed-*":{},"unpriced":{},"forbidden":{}},"defaultAgentModelId":"forbidden","defaultModel":"allowed-low","agentModelSorts":[{"displayName":"sort","groups":[{"displayName":"mixed","modelIds":["allowed-low","allowed-high","forbidden","missing","unpriced","allowed-*"]},{"displayName":"empty","modelIds":["forbidden"]}]},{"groups":[{"modelIds":["missing"]}]}]}`
	d := json.NewDecoder(bytes.NewBufferString(raw))
	d.UseNumber()
	if e := d.Decode(&catalog); e != nil {
		t.Fatal(e)
	}
	if e := filterCatalog(catalog, Identity{AllowedModels: map[string]bool{"allowed-low": true, "allowed-high": true, "allowed-*": true}}); e != nil {
		t.Fatal(e)
	}
	models := catalog["models"].(map[string]any)
	if len(models) != 2 || models["allowed-low"].(map[string]any)["customFutureField"] != "preserved" {
		t.Fatal(models)
	}
	if catalog["defaultAgentModelId"] != nil || catalog["defaultModel"] != "allowed-low" {
		t.Fatal(catalog)
	}
	sorts := catalog["agentModelSorts"].([]any)
	if len(sorts) != 1 {
		t.Fatal(sorts)
	}
	groups := sorts[0].(map[string]any)["groups"].([]any)
	if len(groups) != 1 || len(groups[0].(map[string]any)["modelIds"].([]any)) != 2 {
		t.Fatal(groups)
	}
	if e := filterCatalog(catalog, Identity{AllowedModels: map[string]bool{}}); e != nil || len(catalog["models"].(map[string]any)) != 0 || len(catalog["agentModelSorts"].([]any)) != 0 {
		t.Fatal("deny all", catalog, e)
	}
}

func TestMergeCatalogsHeterogeneousPool(t *testing.T) {
	hydrogenOnly := []byte(`{"models":{"gemini-4-hydrogen-high":{"maxOutputTokens":8192,"tag":"from-a"},"gemini-4-hydrogen-low":{"maxOutputTokens":4096,"extra":"kept-from-a"}},"defaultAgentModelId":"gemini-4-hydrogen-high","groupedModels":{"hydrogen":["gemini-4-hydrogen-high"]},"agentModelSorts":[{"displayName":"Recommended","groups":[{"displayName":"","modelIds":["gemini-4-hydrogen-high","gemini-4-hydrogen-low"]}]}]}`)
	richPro := []byte(`{"models":{"gemini-4-neon-high":{"maxOutputTokens":65536},"gemini-4-carbon-high":{"maxOutputTokens":65536},"gemini-4-hydrogen-high":{"maxOutputTokens":8192,"tag":"from-b"}},"defaultAgentModelId":"gemini-4-neon-high","groupedModels":{"pro":["gemini-4-neon-high"]},"agentModelSorts":[{"displayName":"Recommended","groups":[{"displayName":"","modelIds":["gemini-4-neon-high","gemini-4-carbon-high","gemini-4-hydrogen-high"]}]}]}`)

	mergedRaw, err := MergeCatalogs([][]byte{hydrogenOnly, richPro})
	if err != nil {
		t.Fatal(err)
	}
	var merged map[string]any
	d := json.NewDecoder(bytes.NewReader(mergedRaw))
	d.UseNumber()
	if err := d.Decode(&merged); err != nil {
		t.Fatal(err)
	}
	if merged["defaultAgentModelId"] != "gemini-4-neon-high" {
		t.Fatalf("expected richest defaultAgentModelId, got %v", merged["defaultAgentModelId"])
	}
	models := merged["models"].(map[string]any)
	if len(models) != 4 {
		t.Fatalf("expected 4 union models, got %d: %v", len(models), models)
	}
	if models["gemini-4-hydrogen-high"].(map[string]any)["tag"] != "from-b" {
		t.Fatalf("expected richest base definition to win collision, got %v", models["gemini-4-hydrogen-high"])
	}
	if models["gemini-4-hydrogen-low"].(map[string]any)["extra"] != "kept-from-a" {
		t.Fatalf("expected unique model from cred A to be unioned, got %v", models["gemini-4-hydrogen-low"])
	}
	grouped := merged["groupedModels"].(map[string]any)
	if grouped["pro"] == nil || grouped["hydrogen"] == nil {
		t.Fatalf("expected groupedModels union, got %v", grouped)
	}
	sorts := merged["agentModelSorts"].([]any)
	if len(sorts) != 1 {
		t.Fatalf("expected 1 merged sort, got %d: %v", len(sorts), sorts)
	}
	groups := sorts[0].(map[string]any)["groups"].([]any)
	if len(groups) != 1 {
		t.Fatalf("expected 1 merged group, got %d: %v", len(groups), groups)
	}
	ids := groups[0].(map[string]any)["modelIds"].([]any)
	wantOrder := []string{"gemini-4-neon-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high", "gemini-4-hydrogen-low"}
	if len(ids) != len(wantOrder) {
		t.Fatalf("got modelIds=%v want=%v", ids, wantOrder)
	}
	for i, want := range wantOrder {
		if ids[i] != want {
			t.Fatalf("modelIds[%d]=%v want=%q (all=%v)", i, ids[i], want, ids)
		}
	}

	if _, err := MergeCatalogs(nil); err == nil {
		t.Fatal("expected error merging empty slice")
	}
	single, err := MergeCatalogs([][]byte{richPro})
	if err != nil || !bytes.Equal(single, richPro) {
		t.Fatalf("single passthrough failed: %v", err)
	}
}
