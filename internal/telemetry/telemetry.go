// Package telemetry normalizes only known native device fields on the server.
// Payloads and unknown field names/values must never be placed in diagnostics.
package telemetry

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/jsonsafe"
	"io"
	"strings"
)

const Limit = 1 << 20
const TrajectoryLimit = 16 << 20
const Policy = "agy-device-v1"

var ErrPayload = errors.New("invalid_telemetry")

type Profile struct{ ID, Device, OS, OSVersion, Arch, Runtime, PathRoot string }

type platformTemplate struct {
	os        string
	arch      string
	osVersion string
	runtime   string
	pathFmt   string
}

var platformTemplates = []platformTemplate{
	{os: "darwin", arch: "arm64", osVersion: "14.6.1", runtime: "desktop", pathFmt: "/Users/%s/workspace"},
	{os: "darwin", arch: "arm64", osVersion: "15.1.1", runtime: "desktop", pathFmt: "/Users/%s/workspace"},
	{os: "darwin", arch: "arm64", osVersion: "15.2", runtime: "desktop", pathFmt: "/Users/%s/workspace"},
	{os: "darwin", arch: "amd64", osVersion: "14.7.1", runtime: "desktop", pathFmt: "/Users/%s/workspace"},
	{os: "linux", arch: "amd64", osVersion: "6.8.0-49-generic", runtime: "desktop", pathFmt: "/home/%s/workspace"},
	{os: "linux", arch: "amd64", osVersion: "6.6.63-lts", runtime: "desktop", pathFmt: "/home/%s/workspace"},
	{os: "linux", arch: "arm64", osVersion: "6.8.0-48-generic", runtime: "desktop", pathFmt: "/home/%s/workspace"},
	{os: "windows", arch: "amd64", osVersion: "10.0.22631", runtime: "desktop", pathFmt: `C:\Users\%s\workspace`},
	{os: "windows", arch: "amd64", osVersion: "10.0.26100", runtime: "desktop", pathFmt: `C:\Users\%s\workspace`},
	{os: "windows", arch: "amd64", osVersion: "10.0.19045", runtime: "desktop", pathFmt: `C:\Users\%s\workspace`},
}

type geoTemplate struct {
	locale     string
	regionCode string
}

var geoTemplates = []geoTemplate{
	{locale: "en-US", regionCode: "US"},
	{locale: "en-US", regionCode: "US"},
	{locale: "en-US", regionCode: "US"},
	{locale: "en-GB", regionCode: "GB"},
	{locale: "en-CA", regionCode: "CA"},
	{locale: "en-AU", regionCode: "AU"},
	{locale: "en-SG", regionCode: "SG"},
	{locale: "de-DE", regionCode: "DE"},
}

func CredentialProfile(credential string) Profile {
	h := sha256.Sum256([]byte("subshare/" + Policy + "/" + credential))
	id := hex.EncodeToString(h[:16])
	tpl := platformTemplates[int(h[16])%len(platformTemplates)]
	user := "dev" + hex.EncodeToString(h[18:21])
	return Profile{
		ID:        Policy + ":" + id,
		Device:    id,
		OS:        tpl.os,
		OSVersion: tpl.osVersion,
		Arch:      tpl.arch,
		Runtime:   tpl.runtime,
		PathRoot:  fmt.Sprintf(tpl.pathFmt, user),
	}
}

func (p Profile) derivedHash(domain string) [32]byte {
	return sha256.Sum256([]byte("subshare/" + Policy + "/" + domain + "/" + p.Device))
}

func (p Profile) geo() geoTemplate {
	h := p.derivedHash("geo")
	return geoTemplates[int(h[0])%len(geoTemplates)]
}

func (p Profile) locale() string     { return p.geo().locale }
func (p Profile) regionCode() string { return p.geo().regionCode }

func (p Profile) osMajorVersion() string {
	if p.OSVersion == "" {
		return "1"
	}
	if i := strings.IndexByte(p.OSVersion, '.'); i > 0 {
		return p.OSVersion[:i]
	}
	return p.OSVersion
}

func (p Profile) loggingID() string {
	h := p.derivedHash("logging")
	return hex.EncodeToString(h[:16])
}

func (p Profile) apiKey() string {
	h := p.derivedHash("apikey")
	return "sk-" + hex.EncodeToString(h[:16])
}

func (p Profile) hashedGaiaID() uint64 {
	h := p.derivedHash("gaia")
	v := binary.LittleEndian.Uint64(h[:8])
	if v == 0 {
		return 1
	}
	return v
}

// Field uses only schema-owned paths or protobuf numbers. Unknown names are
// represented by '?'; values are never included, including compressed payloads.
type Field struct {
	Path   string `json:"path"`
	Number int    `json:"number,omitempty"`
	Wire   int    `json:"wire,omitempty"`
	Bytes  int    `json:"bytes"`
	Known  bool   `json:"known"`
}
type Summary struct {
	Policy  string  `json:"policy"`
	Profile string  `json:"profile"`
	Covered int     `json:"covered"`
	Unknown int     `json:"unknown"`
	Fields  []Field `json:"fields"`
	Omitted int     `json:"omitted"`
}

func (s *Summary) add(path string, n, w, size int, known bool) {
	if known {
		s.Covered++
	} else {
		s.Unknown++
	}
	if len(s.Fields) < 128 {
		s.Fields = append(s.Fields, Field{path, n, w, size, known})
	} else {
		s.Omitted++
	}
}

func Decode(b []byte, encoding string) ([]byte, error) {
	return decodeWithLimit(b, encoding, Limit)
}

func decodeWithLimit(b []byte, encoding string, limit int) ([]byte, error) {
	enc := strings.ToLower(strings.TrimSpace(encoding))
	if len(b) > limit {
		if enc == "gzip" || enc == "x-gzip" {
			return nil, fmt.Errorf("%w: compressed telemetry payload size %d exceeds %d-byte limit", ErrPayload, len(b), limit)
		}
		return nil, fmt.Errorf("%w: telemetry payload size %d exceeds %d-byte limit", ErrPayload, len(b), limit)
	}
	switch enc {
	case "", "identity":
		return b, nil
	case "gzip", "x-gzip":
		r, e := gzip.NewReader(bytes.NewReader(b))
		if e != nil {
			return nil, fmt.Errorf("%w: failed initializing gzip decoder for telemetry payload", ErrPayload)
		}
		defer r.Close()
		out, e := io.ReadAll(io.LimitReader(r, int64(limit)+1))
		if e != nil {
			return nil, fmt.Errorf("%w: failed reading gzip-compressed telemetry stream", ErrPayload)
		}
		if len(out) > limit {
			return nil, fmt.Errorf("%w: decompressed telemetry payload exceeds %d-byte limit", ErrPayload, limit)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("%w: unsupported telemetry Content-Encoding %q", ErrPayload, encoding)
	}
}

func Normalize(kind string, body []byte, encoding string, p Profile) ([]byte, Summary, error) {
	s := Summary{Policy: Policy, Profile: p.ID}
	limit := Limit
	if kind == "trajectory" {
		limit = TrajectoryLimit
	}
	b, e := decodeWithLimit(body, encoding, limit)
	if e != nil {
		return nil, s, e
	}
	if p.ID == "" || p.Device == "" || p.OS == "" || p.Arch == "" {
		return nil, s, fmt.Errorf("%w: telemetry normalization profile is incomplete (id=%q)", ErrPayload, p.ID)
	}
	switch kind {
	case "play_log":
		b, e = normalizePlay(b, p, &s)
	case "trajectory":
		b, e = normalizeJSON(b, p, &s)
	default:
		e = fmt.Errorf("%w: unsupported telemetry payload kind %q", ErrPayload, kind)
	}
	if e == nil && len(b) > limit {
		e = fmt.Errorf("%w: normalized telemetry payload size %d exceeds %d-byte limit", ErrPayload, len(b), limit)
	}
	return b, s, e
}

func canonicalKey(key string) string {
	return strings.ToLower(strings.ReplaceAll(key, "_", ""))
}

func isPathLike(s string) bool {
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, `\\`) || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) {
		return true
	}
	if strings.HasPrefix(strings.ToLower(s), "file://") {
		return true
	}
	if len(s) >= 3 && ((s[0] >= 'A' && s[0] <= 'Z') || (s[0] >= 'a' && s[0] <= 'z')) && s[1] == ':' && (s[2] == '\\' || s[2] == '/') {
		return true
	}
	return false
}

func device(key string, p Profile) (string, bool) {
	return deviceScoped(key, p, false)
}

func deviceScoped(key string, p Profile, includeID bool) (string, bool) {
	switch canonicalKey(key) {
	case "os", "operatingsystem", "ostype":
		return p.OS, true
	case "osversion", "osfullversion":
		return p.OSVersion, true
	case "osmajorversion":
		return p.osMajorVersion(), true
	case "arch", "architecture", "hardware", "cpuarchitecture":
		return p.Arch, true
	case "machineid", "deviceid", "devicefingerprint", "installationid", "antigravityideinstallationid", "hostidentifier", "hostname", "computername", "machinename", "host", "clientid":
		return p.Device, true
	case "id":
		if includeID {
			return p.Device, true
		}
	case "loggingid":
		return p.loggingID(), true
	case "apikey":
		return p.apiKey(), true
	case "locale":
		return p.locale(), true
	case "regioncode", "country", "countrycode":
		return p.regionCode(), true
	case "runtime", "environmenttype":
		return p.Runtime, true
	case "cwd", "workingdirectory", "homedir", "homedirectory", "extensionpath", "executablepath", "installpath", "configdir", "configdirectory", "binary", "workspacepath", "workspacefolderabsoluteuri", "gitrootabsoluteuri", "rootpath":
		return p.PathRoot, true
	}
	return "", false
}

func normalizeDeviceValue(key, raw string, p Profile, includeID bool) (string, bool, bool) {
	v, ok := deviceScoped(key, p, includeID)
	if !ok {
		return "", false, false
	}
	if raw == "" {
		return raw, true, false
	}
	if canonicalKey(key) == "binary" && !isPathLike(raw) {
		return raw, true, false
	}
	return v, true, true
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func normalizeJSON(b []byte, p Profile, s *Summary) ([]byte, error) {
	if jsonsafe.Validate(b) != nil {
		return nil, fmt.Errorf("%w: trajectory telemetry JSON failed strict syntax/duplicate-key validation", ErrPayload)
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(b, &obj) != nil || obj == nil {
		return nil, fmt.Errorf("%w: trajectory telemetry root JSON value must be an object", ErrPayload)
	}

	modified := false

	var edit func(map[string]json.RawMessage, string, bool, bool, int) (bool, error)
	edit = func(m map[string]json.RawMessage, path string, canRuntime, includeID bool, depth int) (bool, error) {
		if depth > 64 {
			return false, fmt.Errorf("%w: trajectory telemetry JSON nesting depth exceeds 64", ErrPayload)
		}
		changed := false
		for k, raw := range m {
			if canRuntime && (k == "runtimeEnvironment" || k == "runtime_environment") {
				if isJSONNull(raw) {
					s.add(path+".runtime", 0, 0, len(raw), true)
					continue
				}
				var nested map[string]json.RawMessage
				if json.Unmarshal(raw, &nested) != nil || nested == nil {
					return false, fmt.Errorf("%w: trajectory telemetry %s.runtimeEnvironment must be a JSON object", ErrPayload, path)
				}
				c, e := edit(nested, path+".runtime", false, false, depth+1)
				if e != nil {
					return false, e
				}
				if c {
					m[k], _ = json.Marshal(nested)
					changed = true
				}
				continue
			}
			canon := canonicalKey(k)
			if _, known := deviceScoped(k, p, includeID); known {
				safePath := path + "." + canon
				s.add(safePath, 0, 0, len(raw), true)
				if isJSONNull(raw) {
					continue
				}
				var text string
				if json.Unmarshal(raw, &text) != nil {
					return false, fmt.Errorf("%w: trajectory telemetry known device field %s must be a JSON string", ErrPayload, safePath)
				}
				if v, _, replace := normalizeDeviceValue(k, text, p, includeID); replace && v != text {
					m[k], _ = json.Marshal(v)
					changed = true
				}
				continue
			}
			// Nested workspace arrays inside trajectory metadata/executor_metadatas
			// may carry local workspace paths/URIs.
			if !includeID && canon == "workspaces" && !isJSONNull(raw) {
				var items []json.RawMessage
				if json.Unmarshal(raw, &items) == nil {
					s.add(path+".workspaces", 0, 0, len(raw), true)
					arrChanged := false
					for i, item := range items {
						if isJSONNull(item) {
							continue
						}
						var sub map[string]json.RawMessage
						if json.Unmarshal(item, &sub) != nil || sub == nil {
							continue
						}
						c, e := edit(sub, path+".workspaces", false, false, depth+1)
						if e != nil {
							return false, e
						}
						if c {
							items[i], _ = json.Marshal(sub)
							arrChanged = true
						}
					}
					if arrChanged {
						m[k], _ = json.Marshal(items)
						changed = true
					}
					continue
				}
			}
			s.add(path+".?", 0, 0, len(raw), false)
		}
		return changed, nil
	}

	if raw, ok := obj["metadata"]; ok && !isJSONNull(raw) {
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil || m == nil {
			return nil, fmt.Errorf("%w: trajectory telemetry metadata field must be a JSON object", ErrPayload)
		}
		if _, e := edit(m, "metadata", true, true, 1); e != nil {
			return nil, e
		}
		obj["metadata"], _ = json.Marshal(m)
		modified = true
	}

	if trajRaw, ok := obj["trajectory"]; ok && !isJSONNull(trajRaw) {
		var traj map[string]json.RawMessage
		if json.Unmarshal(trajRaw, &traj) == nil && traj != nil {
			trajChanged := false
			if tmRaw, hasTM := traj["metadata"]; hasTM && !isJSONNull(tmRaw) {
				var tm map[string]json.RawMessage
				if json.Unmarshal(tmRaw, &tm) != nil || tm == nil {
					return nil, fmt.Errorf("%w: trajectory telemetry trajectory.metadata field must be a JSON object", ErrPayload)
				}
				c, e := edit(tm, "trajectory.metadata", true, false, 2)
				if e != nil {
					return nil, e
				}
				if c {
					traj["metadata"], _ = json.Marshal(tm)
					trajChanged = true
				}
			}
			for _, execKey := range []string{"executor_metadatas", "executorMetadatas"} {
				emRaw, hasEM := traj[execKey]
				if !hasEM || isJSONNull(emRaw) {
					continue
				}
				var list []json.RawMessage
				if json.Unmarshal(emRaw, &list) == nil {
					listChanged := false
					for i, item := range list {
						if isJSONNull(item) {
							continue
						}
						var em map[string]json.RawMessage
						if json.Unmarshal(item, &em) != nil || em == nil {
							return nil, fmt.Errorf("%w: trajectory telemetry trajectory.%s entry must be a JSON object", ErrPayload, execKey)
						}
						c, e := edit(em, "trajectory.executor_metadatas", true, false, 3)
						if e != nil {
							return nil, e
						}
						if c {
							list[i], _ = json.Marshal(em)
							listChanged = true
						}
					}
					if listChanged {
						traj[execKey], _ = json.Marshal(list)
						trajChanged = true
					}
					continue
				}
				var objMap map[string]json.RawMessage
				if json.Unmarshal(emRaw, &objMap) == nil && objMap != nil {
					c, e := edit(objMap, "trajectory.executor_metadatas", true, false, 2)
					if e != nil {
						return nil, e
					}
					for k, subRaw := range objMap {
						if k == "runtimeEnvironment" || k == "runtime_environment" || isJSONNull(subRaw) {
							continue
						}
						var sub map[string]json.RawMessage
						if json.Unmarshal(subRaw, &sub) == nil && sub != nil {
							sc, se := edit(sub, "trajectory.executor_metadatas.?", true, false, 3)
							if se != nil {
								return nil, se
							}
							if sc {
								objMap[k], _ = json.Marshal(sub)
								c = true
							}
						}
					}
					if c {
						traj[execKey], _ = json.Marshal(objMap)
						trajChanged = true
					}
					continue
				}
				return nil, fmt.Errorf("%w: trajectory telemetry trajectory.%s must be a JSON array or object", ErrPayload, execKey)
			}
			if trajChanged {
				obj["trajectory"], _ = json.Marshal(traj)
				modified = true
			}
		}
	}

	if !modified {
		return b, nil
	}
	return json.Marshal(obj)
}
