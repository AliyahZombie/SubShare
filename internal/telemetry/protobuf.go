package telemetry

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/jsonsafe"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type field struct {
	number, wire int
	raw, value   []byte
}

func varint(b []byte, pos *int) (uint64, error) {
	v, n := binary.Uvarint(b[*pos:])
	if n <= 0 {
		return 0, fmt.Errorf("%w: invalid protobuf varint at byte offset %d", ErrPayload, *pos)
	}
	*pos += n
	return v, nil
}

func parse(b []byte, depth int) ([]field, error) {
	if depth > 32 {
		return nil, fmt.Errorf("%w: protobuf message nesting depth exceeds 32", ErrPayload)
	}
	var out []field
	pos := 0
	var skip func(int, int, int) (int, error)
	skip = func(number, wire, depth int) (int, error) {
		start := pos
		if depth > 32 {
			return 0, fmt.Errorf("%w: protobuf group skip depth exceeds 32 at field %d", ErrPayload, number)
		}
		switch wire {
		case 0:
			if _, e := varint(b, &pos); e != nil {
				return 0, e
			}
		case 1:
			pos += 8
		case 2:
			n, e := varint(b, &pos)
			if e != nil || n > uint64(len(b)-pos) {
				return 0, fmt.Errorf("%w: protobuf length-delimited field %d exceeds remaining payload bytes", ErrPayload, number)
			}
			start = pos
			pos += int(n)
		case 3:
			closed := false
			for pos < len(b) {
				tag, e := varint(b, &pos)
				n, w := int(tag>>3), int(tag&7)
				if e != nil || n < 1 || n > 0x1fffffff {
					return 0, fmt.Errorf("%w: invalid protobuf tag inside group field %d", ErrPayload, number)
				}
				if w == 4 {
					if n != number {
						return 0, fmt.Errorf("%w: mismatched protobuf end-group tag %d (expected %d)", ErrPayload, n, number)
					}
					closed = true
					break
				}
				if _, e = skip(n, w, depth+1); e != nil {
					return 0, e
				}
			}
			if !closed {
				return 0, fmt.Errorf("%w: unterminated protobuf group field %d", ErrPayload, number)
			}
		case 5:
			pos += 4
		default:
			return 0, fmt.Errorf("%w: unsupported protobuf wire type %d on field %d", ErrPayload, wire, number)
		}
		if pos > len(b) {
			return 0, fmt.Errorf("%w: truncated protobuf field %d (wire=%d)", ErrPayload, number, wire)
		}
		return start, nil
	}
	for pos < len(b) {
		if len(out) >= 100000 {
			return nil, fmt.Errorf("%w: protobuf field count exceeds limit of 100000", ErrPayload)
		}
		start := pos
		tag, e := varint(b, &pos)
		n, w := int(tag>>3), int(tag&7)
		if e != nil || n < 1 || n > 0x1fffffff {
			return nil, fmt.Errorf("%w: invalid protobuf field tag number %d at offset %d", ErrPayload, n, start)
		}
		value, e := skip(n, w, depth)
		if e != nil {
			return nil, e
		}
		out = append(out, field{n, w, b[start:pos], b[value:pos]})
	}
	return out, nil
}

func replacement(f field, b []byte) []byte {
	out := binary.AppendUvarint(nil, uint64(f.number<<3|2))
	out = binary.AppendUvarint(out, uint64(len(b)))
	return append(out, b...)
}

func varintReplacement(f field, v uint64) []byte {
	out := binary.AppendUvarint(nil, uint64(f.number<<3))
	return binary.AppendUvarint(out, v)
}

func singular(fields []field, known map[int]int) error {
	seen := map[int]bool{}
	for _, f := range fields {
		if w, ok := known[f.number]; ok {
			if f.wire != w {
				return fmt.Errorf("%w: protobuf field %d has wire type %d (expected %d)", ErrPayload, f.number, f.wire, w)
			}
			if seen[f.number] {
				return fmt.Errorf("%w: duplicate singular protobuf field %d", ErrPayload, f.number)
			}
			seen[f.number] = true
		}
	}
	return nil
}

func isPrintableText(b []byte) bool {
	if !utf8.Valid(b) {
		return false
	}
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		if r == utf8.RuneError && size == 1 {
			return false
		}
		if r != '\n' && r != '\r' && r != '\t' && !unicode.IsPrint(r) {
			return false
		}
		b = b[size:]
	}
	return true
}

var localUnixPathPrefixes = []string{
	"/Users/",
	"/home/",
	"/root/",
	"/private/",
	"/var/",
	"/tmp/",
	"/opt/",
	"/etc/",
	"/usr/",
	"/Applications/",
	"/Library/",
	"/mnt/",
	"/Volumes/",
	"/srv/",
	"/workspace/",
}

func isPathDelimBefore(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', '"', '\'', '`', '(', '[', '{', '<', ',', ';', '=':
		return true
	}
	return false
}

func isPathStopChar(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', '"', '\'', '`', ')', ']', '}', '>', ',', ';':
		return true
	}
	return false
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func scanPathEnd(s string, start int, allowColonAt int) int {
	i := start
	for i < len(s) {
		c := s[i]
		if isPathStopChar(c) {
			break
		}
		if c == ':' && i != allowColonAt {
			break
		}
		i++
	}
	return i
}

func hasLocalUnixPrefix(s string) bool {
	for _, pfx := range localUnixPathPrefixes {
		if strings.HasPrefix(s, pfx) {
			return true
		}
	}
	return false
}

func isLocalFSPath(s string) bool {
	if s == "" {
		return false
	}
	if hasLocalUnixPrefix(s) || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) {
		return true
	}
	if strings.HasPrefix(strings.ToLower(s), "file://") {
		return true
	}
	if strings.HasPrefix(s, `\\`) && len(s) > 4 && strings.Contains(s[2:], `\`) {
		return true
	}
	if len(s) >= 3 && isASCIIAlpha(s[0]) && s[1] == ':' && (s[2] == '\\' || s[2] == '/') {
		return true
	}
	return false
}

// sanitizeEmbeddedPaths replaces standalone or embedded local filesystem paths
// (Unix, Windows backslash/forward-slash, UNC, file://) with p.PathRoot.
// The replacement is idempotent.
func sanitizeEmbeddedPaths(s string, p Profile) (string, bool) {
	if s == "" || p.PathRoot == "" {
		return s, false
	}
	// Standalone local filesystem path (may contain spaces if single-line and not a stack trace).
	if isLocalFSPath(s) && !strings.ContainsAny(s, "\r\n") && !strings.Contains(s, ": ") {
		if !strings.Contains(s, " ") {
			colonAllow := -1
			if len(s) >= 3 && isASCIIAlpha(s[0]) && s[1] == ':' && (s[2] == '\\' || s[2] == '/') {
				colonAllow = 1
			} else if strings.HasPrefix(strings.ToLower(s), "file://") {
				colonAllow = 4
			}
			end := scanPathEnd(s, 0, colonAllow)
			if end == len(s) {
				if s == p.PathRoot {
					return s, false
				}
				return p.PathRoot, true
			}
		} else if !strings.ContainsAny(s, "\"'()[]{};") {
			// Single-line path with spaces (e.g. C:\Program Files\App\bin.exe or /Users/John Doe/proj)
			if s == p.PathRoot {
				return s, false
			}
			return p.PathRoot, true
		}
	}

	var b strings.Builder
	changed := false
	i := 0
	for i < len(s) {
		atBoundary := i == 0 || isPathDelimBefore(s[i-1])

		// 1. file:// URI
		if atBoundary && len(s)-i >= 8 && strings.EqualFold(s[i:i+7], "file://") {
			end := i + 7
			driveColon := -1
			if end+2 < len(s) && s[end] == '/' && isASCIIAlpha(s[end+1]) && s[end+2] == ':' {
				driveColon = end + 2
			}
			end = scanPathEnd(s, end, driveColon)
			if end > i+7 {
				b.WriteString(p.PathRoot)
				if s[i:end] != p.PathRoot {
					changed = true
				}
				i = end
				continue
			}
		}

		// 2. UNC path \\host\share...
		if atBoundary && i+4 < len(s) && s[i] == '\\' && s[i+1] == '\\' && s[i+2] != '\\' && !isPathStopChar(s[i+2]) {
			end := scanPathEnd(s, i+2, -1)
			if strings.Contains(s[i+2:end], `\`) {
				b.WriteString(p.PathRoot)
				if s[i:end] != p.PathRoot {
					changed = true
				}
				i = end
				continue
			}
		}

		// 3. Windows drive path C:\... or C:/...
		if atBoundary && i+2 < len(s) && isASCIIAlpha(s[i]) && s[i+1] == ':' && (s[i+2] == '\\' || s[i+2] == '/') {
			end := scanPathEnd(s, i, i+1)
			b.WriteString(p.PathRoot)
			if s[i:end] != p.PathRoot {
				changed = true
			}
			i = end
			continue
		}

		// 4. Known Unix local path prefixes (/Users/..., /home/..., etc.)
		if atBoundary && s[i] == '/' {
			matched := false
			for _, pfx := range localUnixPathPrefixes {
				if strings.HasPrefix(s[i:], pfx) {
					end := scanPathEnd(s, i, -1)
					b.WriteString(p.PathRoot)
					if s[i:end] != p.PathRoot {
						changed = true
					}
					i = end
					matched = true
					break
				}
			}
			if matched {
				continue
			}
		}

		b.WriteByte(s[i])
		i++
	}
	if !changed {
		return s, false
	}
	return b.String(), true
}

func sanitizeNestedProtoPaths(b []byte, depth int, p Profile) ([]byte, bool) {
	if len(b) == 0 || depth > 16 {
		return b, false
	}
	fs, err := parse(b, depth)
	if err != nil || len(fs) == 0 {
		return b, false
	}
	// Avoid misinterpreting arbitrary binary blobs as protobuf messages.
	for _, f := range fs {
		if f.number > 100000 || f.wire == 3 || f.wire == 4 {
			return b, false
		}
	}
	var out []byte
	changed := false
	for _, f := range fs {
		val := f.raw
		if f.wire == 2 && len(f.value) > 0 {
			if isPrintableText(f.value) {
				if sanitized, c := sanitizeEmbeddedPaths(string(f.value), p); c {
					val = replacement(f, []byte(sanitized))
					changed = true
				} else if nested, c := sanitizeNestedProtoPaths(f.value, depth+1, p); c {
					val = replacement(f, nested)
					changed = true
				}
			} else if nested, c := sanitizeNestedProtoPaths(f.value, depth+1, p); c {
				val = replacement(f, nested)
				changed = true
			}
		}
		out = append(out, val...)
	}
	if !changed {
		return b, false
	}
	return out, true
}

func normalizeEventJSON(b []byte, path string, p Profile, s *Summary) ([]byte, error) {
	if !utf8.Valid(b) {
		return nil, fmt.Errorf("%w: protobuf log event JSON field %s is not valid UTF-8", ErrPayload, path)
	}
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 {
		return b, nil
	}
	if trimmed[0] != '{' && trimmed[0] != '[' {
		if sanitized, changed := sanitizeEmbeddedPaths(string(b), p); changed {
			return []byte(sanitized), nil
		}
		return b, nil
	}
	if jsonsafe.Validate(trimmed) != nil {
		return nil, fmt.Errorf("%w: protobuf log event JSON field %s failed strict validation", ErrPayload, path)
	}
	var walk func(raw json.RawMessage, pth string, depth int) (json.RawMessage, bool, error)
	walk = func(raw json.RawMessage, pth string, depth int) (json.RawMessage, bool, error) {
		if depth > 64 {
			return nil, false, fmt.Errorf("%w: protobuf log event JSON depth exceeds 64 at %s", ErrPayload, pth)
		}
		t := bytes.TrimSpace(raw)
		if len(t) == 0 || bytes.Equal(t, []byte("null")) {
			return raw, false, nil
		}
		switch t[0] {
		case '{':
			var obj map[string]json.RawMessage
			if json.Unmarshal(t, &obj) != nil || obj == nil {
				return raw, false, nil
			}
			changed := false
			for k, v := range obj {
				canon := canonicalKey(k)
				if canon == "timezoneoffsetseconds" {
					s.add(pth+"."+canon, 0, 0, len(v), true)
					if !isJSONNull(v) && !bytes.Equal(bytes.TrimSpace(v), []byte("0")) {
						obj[k] = json.RawMessage("0")
						changed = true
					}
					continue
				}
				if canon == "hashedgaiaid" {
					s.add(pth+"."+canon, 0, 0, len(v), true)
					if !isJSONNull(v) {
						vt := bytes.TrimSpace(v)
						var want json.RawMessage
						if len(vt) > 0 && vt[0] == '"' {
							want, _ = json.Marshal(strconv.FormatUint(p.hashedGaiaID(), 10))
						} else {
							want = json.RawMessage(strconv.FormatUint(p.hashedGaiaID(), 10))
						}
						if !bytes.Equal(vt, want) {
							obj[k] = want
							changed = true
						}
					}
					continue
				}
				if _, known := deviceScoped(k, p, false); known {
					safePath := pth + "." + canon
					s.add(safePath, 0, 0, len(v), true)
					if isJSONNull(v) {
						continue
					}
					var text string
					if json.Unmarshal(v, &text) == nil {
						if nv, _, replace := normalizeDeviceValue(k, text, p, false); replace && nv != text {
							obj[k], _ = json.Marshal(nv)
							changed = true
						}
						continue
					}
				}
				nv, c, err := walk(v, pth+".?", depth+1)
				if err != nil {
					return nil, false, err
				}
				if c {
					obj[k] = nv
					changed = true
				}
			}
			if !changed {
				return raw, false, nil
			}
			out, _ := json.Marshal(obj)
			return out, true, nil
		case '[':
			var arr []json.RawMessage
			if json.Unmarshal(t, &arr) != nil {
				return raw, false, nil
			}
			changed := false
			for i, elem := range arr {
				nv, c, err := walk(elem, pth, depth+1)
				if err != nil {
					return nil, false, err
				}
				if c {
					arr[i] = nv
					changed = true
				}
			}
			if !changed {
				return raw, false, nil
			}
			out, _ := json.Marshal(arr)
			return out, true, nil
		case '"':
			var text string
			if json.Unmarshal(t, &text) == nil {
				if sanitized, changed := sanitizeEmbeddedPaths(text, p); changed {
					out, _ := json.Marshal(sanitized)
					return out, true, nil
				}
			}
		}
		return raw, false, nil
	}
	out, changed, err := walk(trimmed, path, 1)
	if err != nil {
		return nil, err
	}
	if !changed {
		return b, nil
	}
	return out, nil
}

func rewrite(b []byte, path string, depth int, p Profile, s *Summary, kind string) ([]byte, error) {
	fields, e := parse(b, depth)
	if e != nil {
		return nil, e
	}
	known := map[int]int{}
	switch kind {
	case "client_info":
		known = map[int]int{1: 0, 2: 2, 3: 2, 6: 2, 7: 2, 9: 2, 11: 2, 13: 2, 14: 2}
	case "desktop_client_info":
		known = map[int]int{1: 2, 2: 2, 3: 2, 4: 2, 5: 2, 6: 2, 7: 2, 8: 0, 9: 0}
	case "mac_client_info":
		known = map[int]int{1: 2, 2: 2, 3: 2, 7: 2}
	case "windows_client_info":
		known = map[int]int{1: 2, 2: 2, 3: 2, 4: 2, 5: 2}
	case "js_client_info":
		known = map[int]int{1: 2, 2: 2, 3: 2, 4: 2, 5: 2, 6: 0, 7: 2}
	case "browser_info":
		known = map[int]int{1: 2, 2: 2, 3: 2, 4: 2}
	case "android_client_info":
		known = map[int]int{1: 0, 2: 2, 4: 2, 5: 2, 6: 2, 7: 2, 8: 2, 12: 2, 13: 2, 14: 2, 15: 2}
	case "event", "event_generic":
		known = map[int]int{1: 0, 6: 2, 28: 2, 29: 2}
	case "extension":
		known = map[int]int{6: 2, 15: 2, 16: 2, 17: 2, 18: 2, 19: 2, 20: 0, 22: 2, 24: 0, 25: 2, 26: 2, 27: 2, 31: 2, 34: 2, 43: 2}
	case "analytics":
		known = map[int]int{1: 2, 4: 2}
	case "extra":
		known = map[int]int{1: 2, 2: 2}
	case "runtime":
		known = map[int]int{1: 2, 2: 2, 3: 2, 4: 2, 5: 2, 6: 2, 7: 2}
	}
	if e = singular(fields, known); e != nil {
		return nil, e
	}
	// Reject duplicate singular event fields that may use either wire 0 or wire 2 across Clearcut versions.
	if kind == "event" || kind == "event_generic" {
		seenEvent := map[int]bool{}
		for _, f := range fields {
			if f.number == 13 || f.number == 14 || f.number == 15 {
				if seenEvent[f.number] {
					return nil, fmt.Errorf("%w: duplicate singular protobuf event field %d", ErrPayload, f.number)
				}
				seenEvent[f.number] = true
			}
		}
	}

	var extraName string
	extraKnown := false
	if kind == "extra" {
		for _, g := range fields {
			if g.number == 1 {
				if !utf8.Valid(g.value) {
					return nil, fmt.Errorf("%w: protobuf extra key at %s.1 is not valid UTF-8", ErrPayload, path)
				}
				extraName = string(g.value)
				_, extraKnown = device(extraName, p)
				break
			}
		}
	}

	var out []byte
	for _, f := range fields {
		next := ""
		key := ""
		scrubEmpty := false
		replaceVarint := false
		var targetVarint uint64
		inspectJSON := false
		knownField := false
		switch kind {
		case "client_info":
			switch f.number {
			case 2:
				next = "android_client_info"
			case 3:
				next = "desktop_client_info"
			case 6, 7:
				scrubEmpty = true
			case 9:
				next = "browser_info"
			case 11:
				next = "js_client_info"
			case 13:
				next = "mac_client_info"
			case 14:
				next = "windows_client_info"
			}
			knownField = next != "" || scrubEmpty || f.number == 1
		case "desktop_client_info":
			switch f.number {
			case 1:
				key = "clientId"
			case 2:
				key = "loggingId"
			case 3:
				key = "os"
			case 4:
				key = "osMajorVersion"
			case 5:
				key = "osFullVersion"
			case 7:
				key = "country"
			}
			knownField = f.number >= 1 && f.number <= 9
		case "mac_client_info":
			switch f.number {
			case 1:
				key = "osMajorVersion"
			case 2:
				key = "osFullVersion"
			case 7:
				key = "country"
			}
			knownField = key != "" || f.number == 3
		case "windows_client_info":
			switch f.number {
			case 1:
				key = "loggingId"
			case 2:
				key = "osMajorVersion"
			case 3:
				key = "osFullVersion"
			case 5:
				key = "country"
			}
			knownField = f.number >= 1 && f.number <= 5
		case "js_client_info":
			switch f.number {
			case 1:
				key = "os"
			case 2:
				key = "osVersion"
			case 4:
				key = "country"
			case 5:
				key = "locale"
			}
			knownField = f.number >= 1 && f.number <= 7
		case "browser_info":
			if f.number == 1 {
				key = "locale"
			}
			knownField = f.number >= 1 && f.number <= 4
		case "android_client_info":
			switch f.number {
			case 1:
				pos := 0
				if v, err := varint(f.value, &pos); err == nil && v != 0 {
					replaceVarint = true
					targetVarint = p.hashedGaiaID()
				}
			case 2:
				key = "loggingId"
			case 4:
				key = "deviceId"
			case 5:
				key = "osVersion"
			case 6, 8:
				key = "arch"
			case 13:
				key = "deviceFingerprint"
			case 14:
				key = "locale"
			case 15:
				key = "country"
			}
			knownField = key != "" || f.number == 1 || f.number == 7 || f.number == 12
		case "event", "event_generic":
			switch f.number {
			case 6:
				if kind == "event" {
					next = "extension"
				}
				knownField = true
			case 14:
				if f.wire == 0 {
					replaceVarint = true
					targetVarint = 0
					knownField = true
				}
			case 15:
				if f.wire == 0 {
					replaceVarint = true
					targetVarint = 0
					knownField = true
				} else if f.wire == 2 {
					inspectJSON = true
					knownField = true
				}
			case 13:
				if f.wire == 2 {
					inspectJSON = true
					knownField = true
				}
			case 29:
				inspectJSON = true
				knownField = true
			case 28:
				scrubEmpty = true
				knownField = true
			case 1:
				knownField = true
			}
		case "extension":
			switch f.number {
			case 6:
				next = "analytics"
			case 15, 26, 43:
				next = "path_scrub"
			case 18:
				key = "os"
			case 19:
				key = "arch"
			case 20:
				pos := 0
				if v, err := varint(f.value, &pos); err == nil && v != 0 {
					replaceVarint = true
					targetVarint = p.hashedGaiaID()
				}
			case 25:
				key = "regionCode"
			case 34:
				key = "hostIdentifier"
			}
			knownField = key != "" || next != "" ||
				f.number == 16 || f.number == 17 || f.number == 20 ||
				f.number == 22 || f.number == 23 || f.number == 24 ||
				f.number == 27 || f.number == 31 || f.number == 35 || f.number == 36
		case "analytics":
			if f.number == 2 {
				if f.wire != 2 {
					return nil, fmt.Errorf("%w: protobuf analytics extra field 2 has wire type %d (expected 2)", ErrPayload, f.wire)
				}
				next = "extra"
			}
			if f.number == 4 {
				next = "runtime"
			}
			knownField = next != "" || f.number == 1 || f.number == 3
		case "extra":
			knownField = extraKnown && (f.number == 1 || f.number == 2)
		case "runtime":
			switch f.number {
			case 1:
				key = "host"
			case 2:
				key = "binary"
			case 5:
				key = "os"
			case 6:
				key = "runtime"
			}
			knownField = f.number >= 1 && f.number <= 7
		case "path_scrub":
			// Inner field descriptors of error_trace_metadata/observability_data/sandbox_proxy_summary
			// are not enumerated; scrub local paths conservatively and mark scrubbed fields covered.
		}

		fieldPath := path + "." + strconv.Itoa(f.number)
		value := f.raw
		if kind == "path_scrub" {
			scrubbed := false
			if f.wire == 2 && len(f.value) > 0 {
				if isPrintableText(f.value) {
					if sanitized, c := sanitizeEmbeddedPaths(string(f.value), p); c {
						value = replacement(f, []byte(sanitized))
						scrubbed = true
					} else if nested, c := sanitizeNestedProtoPaths(f.value, depth+1, p); c {
						value = replacement(f, nested)
						scrubbed = true
					}
				} else if nested, c := sanitizeNestedProtoPaths(f.value, depth+1, p); c {
					value = replacement(f, nested)
					scrubbed = true
				}
			}
			s.add(fieldPath, f.number, f.wire, len(f.value), scrubbed)
			out = append(out, value...)
			continue
		}

		s.add(fieldPath, f.number, f.wire, len(f.value), knownField)
		if kind == "extra" {
			if f.number == 2 && extraKnown {
				if !utf8.Valid(f.value) {
					return nil, fmt.Errorf("%w: protobuf extra value at %s is not valid UTF-8", ErrPayload, fieldPath)
				}
				if v, _, replace := normalizeDeviceValue(extraName, string(f.value), p, false); replace {
					value = replacement(f, []byte(v))
				}
			}
		} else if scrubEmpty {
			if f.wire != 2 || !utf8.Valid(f.value) {
				return nil, fmt.Errorf("%w: protobuf scrubbed field %s must be UTF-8 wire type 2", ErrPayload, fieldPath)
			}
			if len(f.value) > 0 {
				value = replacement(f, nil)
			}
		} else if replaceVarint {
			value = varintReplacement(f, targetVarint)
		} else if inspectJSON {
			nv, err := normalizeEventJSON(f.value, fieldPath, p, s)
			if err != nil {
				return nil, err
			}
			if !bytes.Equal(nv, f.value) {
				value = replacement(f, nv)
			}
		} else if key != "" {
			if f.wire != 2 || !utf8.Valid(f.value) {
				return nil, fmt.Errorf("%w: protobuf known device field %s (%s) must be UTF-8 wire type 2", ErrPayload, fieldPath, key)
			}
			if v, _, replace := normalizeDeviceValue(key, string(f.value), p, false); replace {
				value = replacement(f, []byte(v))
			}
		} else if next != "" {
			nested, e := rewrite(f.value, fieldPath, depth+1, p, s, next)
			if e != nil {
				return nil, e
			}
			value = replacement(f, nested)
		}
		out = append(out, value...)
	}
	return out, nil
}

func isJetskiSourceName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.Contains(lower, "jetski") || strings.Contains(lower, "antigravity")
}

func isBatchedLogRequest(fs []field) bool {
	if len(fs) == 0 {
		return false
	}
	for _, f := range fs {
		if f.number != 1 || f.wire != 2 {
			return false
		}
	}
	if len(fs) > 1 {
		return true
	}
	inner, err := parse(fs[0].value, 1)
	if err != nil || len(inner) == 0 {
		return false
	}
	for _, f := range inner {
		// ClientInfo-only wire types: client_type(1:0), android_client_info(2:2), ios_client_info(4:2).
		if (f.number == 1 && f.wire == 0) || (f.number == 2 && f.wire == 2) || (f.number == 4 && f.wire == 2) {
			return false
		}
		// LogRequest-only wire types: client_info(1:2), log_source(2:0), request_time_ms(4:0), serialized_log_events(5:2).
		if (f.number == 1 && f.wire == 2) || (f.number == 2 && f.wire == 0) || (f.number == 4 && f.wire == 0) || (f.number == 5 && f.wire == 2) {
			return true
		}
		if f.number == 6 && f.wire == 2 && utf8.Valid(f.value) && isJetskiSourceName(string(f.value)) {
			return true
		}
	}
	// Disambiguate inner field 3 (LogRequest.log_events vs ClientInfo.desktop_client_info).
	for _, f := range inner {
		if f.number == 3 && f.wire == 2 {
			ev, err := parse(f.value, 2)
			if err != nil {
				continue
			}
			hasLogEvent := false
			hasDesktop := false
			for _, ef := range ev {
				if (ef.number == 1 && ef.wire == 2) || (ef.number == 5 && ef.wire == 2) {
					hasDesktop = true
				}
				if (ef.number == 1 && ef.wire == 0) || (ef.number == 6 && ef.wire == 2) || ((ef.number == 14 || ef.number == 15) && ef.wire == 0) || ef.number == 29 {
					hasLogEvent = true
				}
			}
			if hasLogEvent && !hasDesktop {
				return true
			}
		}
	}
	return false
}

func normalizeLogRequest(b []byte, path string, depth int, p Profile, s *Summary) ([]byte, error) {
	fs, e := parse(b, depth)
	if e != nil {
		return nil, e
	}
	if e = singular(fs, map[int]int{1: 2, 2: 0, 4: 0, 6: 2, 7: 2}); e != nil {
		return nil, e
	}
	source := uint64(0)
	foundSource := false
	sourceName := ""
	foundName := false
	for _, f := range fs {
		switch f.number {
		case 2:
			pos := 0
			source, e = varint(f.value, &pos)
			if e != nil {
				return nil, e
			}
			foundSource = true
		case 6:
			if !utf8.Valid(f.value) {
				return nil, fmt.Errorf("%w: protobuf log_source_name field 6 is not valid UTF-8", ErrPayload)
			}
			sourceName = string(f.value)
			foundName = true
		}
	}
	isJetskiByID := foundSource && source == 2747
	isJetskiByName := foundName && isJetskiSourceName(sourceName)
	if foundSource && foundName && (isJetskiByID != isJetskiByName) {
		return nil, fmt.Errorf("%w: conflicting log_source (%d) and log_source_name", ErrPayload, source)
	}
	isJetski := isJetskiByID || isJetskiByName

	var out []byte
	for _, f := range fs {
		known := f.number == 1 || f.number == 2 || f.number == 3 || f.number == 4 || f.number == 5 || f.number == 6 || f.number == 7
		fieldPath := path + "." + strconv.Itoa(f.number)
		s.add(fieldPath, f.number, f.wire, len(f.value), known)
		switch f.number {
		case 1:
			v, e := rewrite(f.value, fieldPath, depth+1, p, s, "client_info")
			if e != nil {
				return nil, e
			}
			out = append(out, replacement(f, v)...)
			continue
		case 3, 5:
			if f.wire != 2 {
				return nil, fmt.Errorf("%w: protobuf play_log field %d has wire type %d (expected 2)", ErrPayload, f.number, f.wire)
			}
			evKind := "event_generic"
			if isJetski {
				evKind = "event"
			}
			v, e := rewrite(f.value, fieldPath, depth+1, p, s, evKind)
			if e != nil {
				return nil, e
			}
			out = append(out, replacement(f, v)...)
			continue
		case 7:
			if !utf8.Valid(f.value) {
				return nil, fmt.Errorf("%w: protobuf zwieback_cookie field 7 is not valid UTF-8", ErrPayload)
			}
			if len(f.value) > 0 {
				out = append(out, replacement(f, nil)...)
				continue
			}
		}
		out = append(out, f.raw...)
	}
	return out, nil
}

func normalizePlay(b []byte, p Profile, s *Summary) ([]byte, error) {
	fs, e := parse(b, 0)
	if e != nil {
		return nil, e
	}
	if isBatchedLogRequest(fs) {
		var out []byte
		for _, f := range fs {
			s.add("play.batch.1", f.number, f.wire, len(f.value), true)
			v, e := normalizeLogRequest(f.value, "play.batch.1", 1, p, s)
			if e != nil {
				return nil, e
			}
			out = append(out, replacement(f, v)...)
		}
		return out, nil
	}
	return normalizeLogRequest(b, "play", 0, p, s)
}
