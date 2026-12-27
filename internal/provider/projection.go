package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"

	"github.com/AliyahZombie/SubShare/internal/modelname"
)

var userObjectKeys = map[string]bool{
	"user": true, "userInfo": true, "user_info": true, "profile": true, "account": true,
}

// maskPII replaces known upstream account PII fields in place while preserving
// all other fields untouched so new AGY response fields do not break.
func maskPII(v any, i Identity, inUserObj bool, depth int) {
	if depth > 64 {
		return
	}
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			switch k {
			case "email", "emailAddress", "userEmail":
				if i.AliasEmail != "" {
					x[k] = i.AliasEmail
				} else {
					delete(x, k)
				}
			case "userId", "user_id", "accountId", "sub", "subject":
				x[k] = i.Subject
			case "given_name", "family_name":
				x[k] = i.DisplayName
			case "access_token", "refresh_token", "id_token":
				delete(x, k)
			case "id":
				if inUserObj {
					x[k] = i.Subject
				}
			case "name", "displayName":
				if inUserObj {
					x[k] = i.DisplayName
				}
			default:
				maskPII(val, i, userObjectKeys[k], depth+1)
			}
		}
	case []any:
		for _, elem := range x {
			maskPII(elem, i, inUserObj, depth+1)
		}
	}
}

// filterCatalog filters fetchAvailableModels in place to allowed/priced model
// IDs and prunes agentModelSorts referencing removed IDs while preserving all
// fields inside each allowed model object untouched.
func filterCatalog(v map[string]any, i Identity) error {
	allowed := map[string]bool{}
	if raw, ok := v["models"]; ok {
		models, ok := raw.(map[string]any)
		if !ok {
			return fmt.Errorf("%w: fetchAvailableModels response field \"models\" is not a JSON object", ErrRoute)
		}
		for id := range models {
			keep := modelname.Valid(id)
			if keep && i.AllowedModels != nil {
				keep = i.AllowedModels[id]
			}
			if !keep {
				delete(models, id)
			} else {
				allowed[id] = true
			}
		}
	}
	for _, k := range []string{"defaultAgentModelId", "defaultModel"} {
		if s, ok := v[k].(string); ok && !allowed[s] {
			delete(v, k)
		}
	}
	if sorts, ok := v["agentModelSorts"].([]any); ok {
		keptSorts := make([]any, 0, len(sorts))
		for _, rawSort := range sorts {
			sortObj, ok := rawSort.(map[string]any)
			if !ok {
				continue
			}
			if groups, ok := sortObj["groups"].([]any); ok {
				keptGroups := make([]any, 0, len(groups))
				for _, rawGroup := range groups {
					groupObj, ok := rawGroup.(map[string]any)
					if !ok {
						continue
					}
					if ids, ok := groupObj["modelIds"].([]any); ok {
						keptIDs := make([]any, 0, len(ids))
						for _, rawID := range ids {
							if id, ok := rawID.(string); ok && allowed[id] {
								keptIDs = append(keptIDs, id)
							}
						}
						groupObj["modelIds"] = keptIDs
						if len(keptIDs) > 0 {
							keptGroups = append(keptGroups, groupObj)
						}
					} else {
						keptGroups = append(keptGroups, groupObj)
					}
				}
				sortObj["groups"] = keptGroups
				if len(keptGroups) > 0 {
					keptSorts = append(keptSorts, sortObj)
				}
			} else {
				keptSorts = append(keptSorts, sortObj)
			}
		}
		v["agentModelSorts"] = keptSorts
	}
	maskPII(v, i, false, 0)
	return nil
}

func ProjectResponse(r *http.Response, i Identity) error {
	if i.Subject == "" || i.DisplayName == "" {
		return fmt.Errorf("%w: identity projection requires non-empty subject and display name", ErrRoute)
	}
	b, e := ReadBounded(r.Body, r.Header.Get("Content-Encoding"))
	r.Body.Close()
	if e != nil {
		return e
	}
	var projected any
	if r.StatusCode >= 400 {
		projected = map[string]any{"error": map[string]any{
			"code":            "upstream_error",
			"message":         fmt.Sprintf("upstream returned HTTP %d on projected endpoint", r.StatusCode),
			"source":          "provider.project_response",
			"upstream_status": r.StatusCode,
		}}
	} else {
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		var v any
		if err := d.Decode(&v); err != nil {
			return fmt.Errorf("%w: upstream projected response is not valid JSON: %v", ErrRoute, err)
		}
		if d.Decode(new(any)) != io.EOF {
			return fmt.Errorf("%w: upstream projected response contains trailing data after JSON object", ErrRoute)
		}
		obj, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("%w: upstream projected response root value is not a JSON object", ErrRoute)
		}
		routePath := ""
		if r.Request != nil {
			routePath = r.Request.URL.Path
		}
		switch routePath {
		case "/v1internal:fetchAvailableModels":
			if err := filterCatalog(obj, i); err != nil {
				return err
			}
		case "/oauth2/v2/userinfo":
			maskPII(obj, i, true, 0)
			obj["id"] = i.Subject
			obj["sub"] = i.Subject
			obj["email"] = i.AliasEmail
			obj["name"] = i.DisplayName
		case "/oauth2/v3/tokeninfo":
			maskPII(obj, i, true, 0)
			obj["user_id"] = i.Subject
			obj["email"] = i.AliasEmail
		case "/v1internal:fetchUserInfo":
			maskPII(obj, i, true, 0)
		default:
			maskPII(obj, i, false, 0)
		}
		projected = obj
	}
	b, e = json.Marshal(projected)
	if e != nil {
		return fmt.Errorf("%w: failed encoding projected response JSON: %v", ErrRoute, e)
	}
	r.Body = io.NopCloser(bytes.NewReader(b))
	r.ContentLength = int64(len(b))
	r.Uncompressed = true
	r.TransferEncoding = nil
	r.Trailer = nil
	for _, k := range []string{"Content-Encoding", "Transfer-Encoding", "Trailer", "ETag", "Last-Modified", "Content-MD5", "Digest", "Content-Digest", "Repr-Digest", "Signature", "Signature-Input", "Set-Cookie", "WWW-Authenticate", "Location", "Expires", "Vary"} {
		r.Header.Del(k)
	}
	r.Header.Set("Content-Length", strconv.Itoa(len(b)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Cache-Control", "no-store")
	return nil
}

// MergeCatalogs unions multiple already-projected fetchAvailableModels JSON
// payloads from a heterogeneous credential pool. It chooses the richest valid
// payload as base (preserving defaultAgentModelId and metadata), unions the
// models map and groupedModels map, and cleanly merges and deduplicates
// agentModelSorts while preserving display order.
func MergeCatalogs(payloads [][]byte) ([]byte, error) {
	if len(payloads) == 0 {
		return nil, fmt.Errorf("%w: cannot merge empty fetchAvailableModels catalog list", ErrRoute)
	}
	if len(payloads) == 1 {
		return payloads[0], nil
	}
	type parsedCatalog struct {
		obj            map[string]any
		models         map[string]any
		sortModelCount int
		hasDefault     bool
		index          int
	}
	parsed := make([]parsedCatalog, 0, len(payloads))
	for i, raw := range payloads {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		var v any
		if err := d.Decode(&v); err != nil {
			return nil, fmt.Errorf("%w: projected catalog payload #%d is not valid JSON: %v", ErrRoute, i, err)
		}
		if d.Decode(new(any)) != io.EOF {
			return nil, fmt.Errorf("%w: projected catalog payload #%d contains trailing JSON tokens", ErrRoute, i)
		}
		obj, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: projected catalog payload #%d root is not a JSON object", ErrRoute, i)
		}
		models, _ := obj["models"].(map[string]any)
		sortSeen := map[string]bool{}
		if sorts, ok := obj["agentModelSorts"].([]any); ok {
			for _, rawSort := range sorts {
				sortObj, ok := rawSort.(map[string]any)
				if !ok {
					continue
				}
				groups, _ := sortObj["groups"].([]any)
				for _, rawGroup := range groups {
					groupObj, ok := rawGroup.(map[string]any)
					if !ok {
						continue
					}
					ids, _ := groupObj["modelIds"].([]any)
					for _, rawID := range ids {
						if id, ok := rawID.(string); ok && models[id] != nil {
							sortSeen[id] = true
						}
					}
				}
			}
		}
		defID, _ := obj["defaultAgentModelId"].(string)
		parsed = append(parsed, parsedCatalog{
			obj:            obj,
			models:         models,
			sortModelCount: len(sortSeen),
			hasDefault:     defID != "" && models[defID] != nil,
			index:          i,
		})
	}

	sort.SliceStable(parsed, func(i, j int) bool {
		if len(parsed[i].models) != len(parsed[j].models) {
			return len(parsed[i].models) > len(parsed[j].models)
		}
		if parsed[i].sortModelCount != parsed[j].sortModelCount {
			return parsed[i].sortModelCount > parsed[j].sortModelCount
		}
		if parsed[i].hasDefault != parsed[j].hasDefault {
			return parsed[i].hasDefault
		}
		return parsed[i].index < parsed[j].index
	})

	base := parsed[0].obj
	merged := make(map[string]any, len(base))
	for k, v := range base {
		merged[k] = v
	}

	// Union models, preferring higher-richness definitions on collisions.
	mergedModels := map[string]any{}
	hasModelsField := false
	for _, p := range parsed {
		if p.models != nil {
			hasModelsField = true
			for id, meta := range p.models {
				if _, exists := mergedModels[id]; !exists {
					mergedModels[id] = meta
				}
			}
		}
	}
	if hasModelsField {
		merged["models"] = mergedModels
	}

	// Union groupedModels map entries when present as JSON objects.
	if baseGrouped, ok := base["groupedModels"].(map[string]any); ok {
		mergedGrouped := make(map[string]any, len(baseGrouped))
		for k, v := range baseGrouped {
			mergedGrouped[k] = v
		}
		for _, p := range parsed[1:] {
			if otherGrouped, ok := p.obj["groupedModels"].(map[string]any); ok {
				for k, v := range otherGrouped {
					if _, exists := mergedGrouped[k]; !exists {
						mergedGrouped[k] = v
					}
				}
			}
		}
		merged["groupedModels"] = mergedGrouped
	}

	// Merge and deduplicate agentModelSorts by sort displayName -> group displayName.
	type mergedGroup struct {
		obj      map[string]any
		modelIDs []any
	}
	type mergedSort struct {
		obj        map[string]any
		groups     []*mergedGroup
		groupIndex map[string]int
		seenModels map[string]bool
	}
	var sortsOut []*mergedSort
	sortIndex := map[string]int{}
	hasSortsField := false

	for _, p := range parsed {
		sorts, ok := p.obj["agentModelSorts"].([]any)
		if !ok {
			continue
		}
		hasSortsField = true
		for _, rawSort := range sorts {
			sortObj, ok := rawSort.(map[string]any)
			if !ok {
				continue
			}
			sortKey, _ := sortObj["displayName"].(string)
			sIdx, exists := sortIndex[sortKey]
			if !exists {
				clonedSort := make(map[string]any, len(sortObj))
				for k, v := range sortObj {
					clonedSort[k] = v
				}
				ms := &mergedSort{
					obj:        clonedSort,
					groupIndex: map[string]int{},
					seenModels: map[string]bool{},
				}
				sIdx = len(sortsOut)
				sortIndex[sortKey] = sIdx
				sortsOut = append(sortsOut, ms)
			}
			ms := sortsOut[sIdx]
			groups, ok := sortObj["groups"].([]any)
			if !ok {
				continue
			}
			for _, rawGroup := range groups {
				groupObj, ok := rawGroup.(map[string]any)
				if !ok {
					continue
				}
				groupKey, _ := groupObj["displayName"].(string)
				gIdx, gExists := ms.groupIndex[groupKey]
				if !gExists {
					clonedGroup := make(map[string]any, len(groupObj))
					for k, v := range groupObj {
						clonedGroup[k] = v
					}
					mg := &mergedGroup{obj: clonedGroup}
					gIdx = len(ms.groups)
					ms.groupIndex[groupKey] = gIdx
					ms.groups = append(ms.groups, mg)
				}
				mg := ms.groups[gIdx]
				ids, ok := groupObj["modelIds"].([]any)
				if !ok {
					continue
				}
				for _, rawID := range ids {
					id, ok := rawID.(string)
					if !ok || mergedModels[id] == nil || ms.seenModels[id] {
						continue
					}
					ms.seenModels[id] = true
					mg.modelIDs = append(mg.modelIDs, id)
				}
			}
		}
	}
	if hasSortsField {
		finalSorts := make([]any, 0, len(sortsOut))
		for _, ms := range sortsOut {
			finalGroups := make([]any, 0, len(ms.groups))
			for _, mg := range ms.groups {
				if len(mg.modelIDs) == 0 {
					continue
				}
				mg.obj["modelIds"] = mg.modelIDs
				finalGroups = append(finalGroups, mg.obj)
			}
			if len(finalGroups) == 0 {
				continue
			}
			ms.obj["groups"] = finalGroups
			finalSorts = append(finalSorts, ms.obj)
		}
		merged["agentModelSorts"] = finalSorts
	}

	// Ensure defaultAgentModelId and defaultModel point to valid models in the union.
	for _, k := range []string{"defaultAgentModelId", "defaultModel"} {
		if s, ok := merged[k].(string); ok && mergedModels[s] != nil {
			continue
		}
		delete(merged, k)
		for _, p := range parsed {
			if s, ok := p.obj[k].(string); ok && mergedModels[s] != nil {
				merged[k] = s
				break
			}
		}
	}

	out, err := json.Marshal(merged)
	if err != nil {
		return nil, fmt.Errorf("%w: failed encoding merged fetchAvailableModels catalog JSON: %v", ErrRoute, err)
	}
	return out, nil
}
