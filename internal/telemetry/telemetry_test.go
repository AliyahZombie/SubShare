package telemetry

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func pb(n int, v []byte) []byte { return replacement(field{number: n}, v) }
func pv(n int, v uint64) []byte {
	b := binary.AppendUvarint(nil, uint64(n<<3))
	return binary.AppendUvarint(b, v)
}
func cat(bs ...[]byte) []byte { return bytes.Join(bs, nil) }
func fixture() []byte {
	extra := func(k, v string) []byte { return pb(2, cat(pb(1, []byte(k)), pb(2, []byte(v)))) }
	runtime := pb(4, cat(pb(1, []byte("private-host")), pb(2, []byte("/private/bin/app")), pb(5, []byte("client-os")), pb(6, []byte("client-runtime")), pb(7, []byte("consumer"))))
	analytics := pb(6, cat(extra("machineId", "private-machine"), extra("workingDirectory", "/private/project"), extra("ideVersion", "2.39.0"), extra("consent", "false"), extra("secret@example.invalid", "secret@example.invalid"), runtime))
	ext := cat(pb(17, []byte("2.39.0")), pb(18, []byte("client-os")), pb(19, []byte("client-arch")), pb(34, []byte("private-host")), analytics, pb(120, []byte("unknown-sensitive")))
	return cat(pv(2, 2747), pb(3, cat(pv(1, 1234), pb(6, ext))), []byte{0xab, 6, 8, 1, 0xac, 6})
}

func TestProtobufCoverageAndPreservation(t *testing.T) {
	p := CredentialProfile("fixed-credential")
	b := fixture()
	out, s, e := Normalize("play_log", b, "", p)
	if e != nil {
		t.Fatal(e)
	}
	for _, private := range []string{"private-host", "private-machine", "/private/", "client-os", "client-arch", "client-runtime"} {
		if bytes.Contains(out, []byte(private)) {
			t.Fatal("known device retained")
		}
	}
	for _, keep := range []string{"2.39.0", "false", "consumer", "secret@example.invalid", "unknown-sensitive"} {
		if !bytes.Contains(out, []byte(keep)) {
			t.Fatal("protocol field removed")
		}
	}
	if !bytes.Contains(out, []byte(p.Device)) || s.Covered == 0 || s.Unknown == 0 {
		t.Fatal("normalization summary")
	}
	if !bytes.HasSuffix(out, []byte{0xab, 6, 8, 1, 0xac, 6}) {
		t.Fatal("unknown group")
	}
	// Verify idempotency
	out2, _, e := Normalize("play_log", out, "", p)
	if e != nil || !bytes.Equal(out, out2) {
		t.Fatal("play_log normalization is not idempotent")
	}
	other := cat(pv(2, 999), pb(3, cat(pb(6, []byte("not-jetski-schema")))))
	out, _, e = Normalize("play_log", other, "", p)
	if e != nil || !bytes.Equal(out, other) {
		t.Fatal("different source changed")
	}
}

func TestMalformedMixedDuplicateAndGzip(t *testing.T) {
	p := CredentialProfile("cred")
	for _, b := range [][]byte{cat(pv(2, 2747), pv(2, 12)), cat(pv(2, 2747), pv(2, 2747)), cat(pv(2, 2747), pb(3, pb(6, cat(pb(18, []byte("a")), pb(18, []byte("b")))))), cat(pv(2, 2747), pb(3, pb(6, pv(18, 4)))), {0x0e}, {0x0f}, {0x0a, 0xff}, {0xab, 6, 8, 1}, bytes.Repeat([]byte{0xff}, 11)} {
		if _, _, e := Normalize("play_log", b, "", p); e == nil {
			t.Fatal("invalid protobuf accepted")
		}
	}
	var z bytes.Buffer
	w := gzip.NewWriter(&z)
	w.Write(fixture())
	w.Close()
	a, _, e := Normalize("play_log", z.Bytes(), "gzip", p)
	b, _, _ := Normalize("play_log", fixture(), "", p)
	if e != nil || !bytes.Equal(a, b) {
		t.Fatal("gzip")
	}
	for _, tc := range []struct {
		b        []byte
		encoding string
	}{{[]byte("bad"), "gzip"}, {fixture(), "br"}, {make([]byte, Limit+1), ""}} {
		if _, _, e := Normalize("play_log", tc.b, tc.encoding, p); e == nil {
			t.Fatal("encoding/limit")
		}
	}
	z.Reset()
	w = gzip.NewWriter(&z)
	w.Write(make([]byte, Limit+1))
	w.Close()
	if _, _, e = Normalize("play_log", z.Bytes(), "gzip", p); e == nil {
		t.Fatal("expansion limit")
	}
}

func TestTrajectoryPreserveInferenceAndConsent(t *testing.T) {
	body := []byte(`{"metadata":{"deviceId":"private-device","os":"client-os","hardware":"client-hardware","sessionId":"session-unchanged","disableTelemetry":true,"ideVersion":"2.39.0","runtimeEnvironment":{"host":"private-host","binary":"/private/bin","os":"client-os","environmentType":"native"},"unknown-sensitive-key":"private-unknown"},"trajectory":{"text":"platform/tool prompt /private/source and client-os stay"}}`)
	out, s, e := Normalize("trajectory", body, "", CredentialProfile("cred"))
	if e != nil {
		t.Fatal(e)
	}
	var before, after map[string]json.RawMessage
	json.Unmarshal(body, &before)
	json.Unmarshal(out, &after)
	if !bytes.Equal(before["trajectory"], after["trajectory"]) {
		t.Fatal("inference body changed")
	}
	for _, keep := range []string{"session-unchanged", "2.39.0", "private-unknown", `"disableTelemetry":true`} {
		if !bytes.Contains(out, []byte(keep)) {
			t.Fatal("preserved field missing")
		}
	}
	safe, _ := json.Marshal(s)
	for _, secret := range []string{"private-unknown", "unknown-sensitive-key", "private-host", "session-unchanged"} {
		if bytes.Contains(safe, []byte(secret)) {
			t.Fatal("unsafe summary")
		}
	}
	for _, bad := range []string{`{"metadata":{"os":"a","os":"b"}}`, `{"metadata":{"os":7}}`, `{"metadata":[]}`, `{"metadata":{}} trailing`, strings.Repeat("[", 70) + strings.Repeat("]", 70)} {
		if _, _, e := Normalize("trajectory", []byte(bad), "", CredentialProfile("cred")); e == nil {
			t.Fatal("bad JSON accepted")
		}
	}
}

func TestSafeTelemetryLogUnknownValueRedaction(t *testing.T) {
	_, s, e := Normalize("play_log", fixture(), "", CredentialProfile("cred"))
	if e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(s)
	for _, secret := range []string{"secret@example.invalid", "unknown-sensitive", "private-host", "2.39.0"} {
		if bytes.Contains(b, []byte(secret)) {
			t.Fatal("value in log")
		}
	}
	if len(s.Fields) > 128 {
		t.Fatal("summary unbounded")
	}
}

// --- RC-5 tests ---

func TestPlayLogClientInfoNormalization(t *testing.T) {
	p := CredentialProfile("client-info-cred")
	desktop := pb(3, cat(
		pb(1, []byte("raw-client-id")),
		pb(2, []byte("raw-logging-id")),
		pb(3, []byte("raw-desktop-os")),
		pb(4, []byte("99")),
		pb(5, []byte("99.8.7-raw")),
		pb(6, []byte("app-build-2.39.0")),
		pb(7, []byte("CN")),
	))
	clientInfo := pb(1, cat(
		pv(1, 2), // DESKTOP
		desktop,
		pb(6, []byte("192.168.1.42")),
		pb(7, []byte("2001:db8::1")),
	))
	req := cat(clientInfo, pv(2, 2747), pb(3, cat(pv(1, 5555), pb(6, pb(18, []byte("raw-os"))))))

	out, _, err := Normalize("play_log", req, "", p)
	if err != nil {
		t.Fatal(err)
	}
	for _, leaked := range []string{"raw-client-id", "raw-logging-id", "raw-desktop-os", "99.8.7-raw", "192.168.1.42", "2001:db8::1", "raw-os"} {
		if bytes.Contains(out, []byte(leaked)) {
			t.Fatalf("leaked raw client_info value %q", leaked)
		}
	}
	for _, want := range []string{p.Device, p.loggingID(), p.OS, p.OSVersion, p.regionCode(), "app-build-2.39.0"} {
		if !bytes.Contains(out, []byte(want)) {
			t.Fatalf("expected normalized/retained value %q in output", want)
		}
	}
	// Idempotent
	out2, _, err := Normalize("play_log", out, "", p)
	if err != nil || !bytes.Equal(out, out2) {
		t.Fatal("client_info normalization is not idempotent")
	}
}

func TestPlayLogNon2747AndSourceName(t *testing.T) {
	p := CredentialProfile("non-2747-cred")
	// Non-2747 LogRequest carrying client_info, zwieback_cookie, timezone, JSON payload, and opaque source_extension.
	desktop := pb(3, cat(pb(1, []byte("raw-non2747-client")), pb(3, []byte("raw-non2747-os")), pb(7, []byte("ZZ"))))
	eventJSON := `{"deviceId":"raw-json-device","cwd":"/Users/alice/secret-repo","timezone_offset_seconds":28800,"keepField":"preserve-me"}`
	ev := pb(3, cat(
		pv(1, 9999),
		pb(6, []byte("opaque-other-source-payload")),
		pv(14, 57600), // timezone_offset_seconds
		pb(15, []byte(eventJSON)),
		pb(28, []byte("raw-event-zwieback")),
	))
	req := cat(pb(1, cat(pv(1, 2), desktop)), pv(2, 1234), ev, pb(7, []byte("raw-req-zwieback")))

	out, _, err := Normalize("play_log", req, "", p)
	if err != nil {
		t.Fatal(err)
	}
	for _, leaked := range []string{"raw-non2747-client", "raw-non2747-os", "raw-json-device", "/Users/alice/secret-repo", "raw-event-zwieback", "raw-req-zwieback", "28800"} {
		if bytes.Contains(out, []byte(leaked)) {
			t.Fatalf("non-2747 request leaked %q", leaked)
		}
	}
	for _, keep := range []string{"opaque-other-source-payload", "preserve-me", p.Device, p.PathRoot} {
		if !bytes.Contains(out, []byte(keep)) {
			t.Fatalf("non-2747 request missing expected value %q", keep)
		}
	}

	// log_source_name="JETSKI" without numeric log_source should normalize JetskiTelemetryExtension
	byName := cat(pb(6, []byte("JETSKI")), pb(3, cat(pv(1, 100), pb(6, cat(pb(18, []byte("raw-name-os")), pb(34, []byte("raw-name-host")))))))
	outName, _, err := Normalize("play_log", byName, "", p)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(outName, []byte("raw-name-os")) || bytes.Contains(outName, []byte("raw-name-host")) {
		t.Fatal("log_source_name=JETSKI was not normalized")
	}
	if !bytes.Contains(outName, []byte(p.Device)) {
		t.Fatal("log_source_name=JETSKI missing profile device")
	}

	// Conflicting log_source and log_source_name must be rejected
	conflict := cat(pv(2, 999), pb(6, []byte("JETSKI")), pb(3, cat(pv(1, 1))))
	if _, _, err := Normalize("play_log", conflict, "", p); err == nil {
		t.Fatal("conflicting log_source and log_source_name should be rejected")
	}
}

func TestPlayLogBatchedLogRequest(t *testing.T) {
	p := CredentialProfile("batched-cred")
	req1 := cat(
		pb(1, cat(pv(1, 2), pb(3, pb(2, []byte("batch-logging-1"))))),
		pv(2, 2747),
		pb(3, cat(pv(1, 1001), pb(6, cat(pb(18, []byte("batch-os-1")), pb(34, []byte("batch-host-1")))))),
	)
	req2 := cat(
		pv(2, 2747),
		pb(3, cat(pv(1, 1002), pb(6, cat(pb(19, []byte("batch-arch-2")), pb(25, []byte("XX")))))),
	)

	// Single-item BatchedLogRequest must NOT bypass normalization!
	singleBatch := pb(1, req1)
	outSingle, sSingle, err := Normalize("play_log", singleBatch, "", p)
	if err != nil {
		t.Fatalf("single BatchedLogRequest failed: %v", err)
	}
	for _, leaked := range []string{"batch-logging-1", "batch-os-1", "batch-host-1"} {
		if bytes.Contains(outSingle, []byte(leaked)) {
			t.Fatalf("single BatchedLogRequest bypassed normalization for %q", leaked)
		}
	}
	if !bytes.Contains(outSingle, []byte(p.Device)) || sSingle.Covered == 0 {
		t.Fatal("single BatchedLogRequest missing normalized device")
	}
	outSingle2, _, err := Normalize("play_log", outSingle, "", p)
	if err != nil || !bytes.Equal(outSingle, outSingle2) {
		t.Fatal("single BatchedLogRequest is not idempotent")
	}

	// Multi-item BatchedLogRequest must normalize all entries
	multiBatch := cat(pb(1, req1), pb(1, req2))
	outMulti, _, err := Normalize("play_log", multiBatch, "", p)
	if err != nil {
		t.Fatalf("multi BatchedLogRequest failed: %v", err)
	}
	for _, leaked := range []string{"batch-logging-1", "batch-os-1", "batch-host-1", "batch-arch-2", "XX"} {
		if bytes.Contains(outMulti, []byte(leaked)) {
			t.Fatalf("multi BatchedLogRequest leaked %q", leaked)
		}
	}
	outMulti2, _, err := Normalize("play_log", outMulti, "", p)
	if err != nil || !bytes.Equal(outMulti, outMulti2) {
		t.Fatal("multi BatchedLogRequest is not idempotent")
	}

	// Bare LogRequest containing only client_info(1) must still normalize client_info
	bareClientInfo := pb(1, cat(pv(1, 2), pb(3, pb(1, []byte("bare-client-id")))))
	outBare, _, err := Normalize("play_log", bareClientInfo, "", p)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(outBare, []byte("bare-client-id")) || !bytes.Contains(outBare, []byte(p.Device)) {
		t.Fatal("bare client_info not normalized")
	}
}

func TestPlayLogJetskiExtensionGaiaRegionAndPathSubmessages(t *testing.T) {
	p1 := CredentialProfile("jetski-ext-1")
	p2 := CredentialProfile("jetski-ext-2")

	rawGaia := uint64(987654321012345)
	errTrace := pb(15, cat(
		pb(1, []byte("panic in /Users/alice/secret/main.go:42\n\tat C:/Users/alice/repo/lib.go:10")),
		pb(2, pb(1, []byte(`\\corp-nas\users\alice\project\file.go`))),
	))
	obsData := pb(26, cat(
		pb(1, pb(2, []byte("/home/alice/my-secret-workspace"))),
		pb(2, []byte("https://play.googleapis.com/log")),
	))
	sandboxSummary := pb(43, cat(
		pb(1, []byte(`C:\Users\alice\AppData\Local\Antigravity\proxy.exe`)),
		pb(2, []byte("/log")),
		pb(3, []byte("file:///Users/alice/code/index.ts")),
	))
	ext := cat(
		pv(20, rawGaia),
		pb(25, []byte("CN")),
		pb(18, []byte("raw-os")),
		errTrace,
		obsData,
		sandboxSummary,
	)
	req := cat(pv(2, 2747), pb(3, cat(pv(1, 4242), pb(6, ext))))

	out1, _, err := Normalize("play_log", req, "", p1)
	if err != nil {
		t.Fatal(err)
	}
	out2, _, err := Normalize("play_log", req, "", p2)
	if err != nil {
		t.Fatal(err)
	}
	for _, leaked := range []string{"/Users/alice", "C:/Users/alice", `\\corp-nas`, "/home/alice", `C:\Users\alice`, "file:///Users/alice", "CN", "raw-os"} {
		if bytes.Contains(out1, []byte(leaked)) {
			t.Fatalf("path/region leaked in JetskiTelemetryExtension: %q", leaked)
		}
	}
	// Verify raw gaia varint was replaced with deterministic per-credential value
	rawGaiaBytes := pv(20, rawGaia)
	if bytes.Contains(out1, rawGaiaBytes) {
		t.Fatal("raw hashed_gaia_id retained")
	}
	if !bytes.Contains(out1, pv(20, p1.hashedGaiaID())) {
		t.Fatal("expected deterministic hashed_gaia_id for p1")
	}
	if bytes.Equal(pv(20, p1.hashedGaiaID()), pv(20, p2.hashedGaiaID())) {
		t.Fatal("different credentials produced identical hashed_gaia_id")
	}
	// Verify HTTP URLs and relative routes were NOT corrupted
	for _, keep := range []string{"https://play.googleapis.com/log", "/log", ":42", ":10"} {
		if !bytes.Contains(out1, []byte(keep)) {
			t.Fatalf("legitimate non-path content corrupted: missing %q", keep)
		}
	}
	// Verify idempotency
	out1Again, _, err := Normalize("play_log", out1, "", p1)
	if err != nil || !bytes.Equal(out1, out1Again) {
		t.Fatal("JetskiTelemetryExtension normalization is not idempotent")
	}
	if bytes.Equal(out1, out2) {
		t.Fatal("different credentials produced identical normalized output")
	}
}

func TestPlayLogEventTimezoneAndProto3JSON(t *testing.T) {
	p := CredentialProfile("tz-json-cred")
	jsonProto3 := `{"os":"darwin","regionCode":"JP","nested":{"workingDirectory":"C:/Users/bob/proj","hashed_gaia_id":"55555","keep":"yes"}}`
	req := cat(
		pv(2, 2747),
		pb(3, cat(
			pv(1, 777),
			pv(14, 57600), // timezone_offset_seconds (field 14)
			pb(29, []byte(jsonProto3)),
		)),
	)
	out, _, err := Normalize("play_log", req, "", p)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out, pv(14, 57600)) {
		t.Fatal("timezone_offset_seconds(14) was not normalized")
	}
	if !bytes.Contains(out, pv(14, 0)) {
		t.Fatal("expected timezone_offset_seconds(14) to be normalized to 0")
	}
	for _, leaked := range []string{"JP", "C:/Users/bob/proj", "55555"} {
		if bytes.Contains(out, []byte(leaked)) {
			t.Fatalf("source_extension_json_proto3 leaked %q", leaked)
		}
	}
	if !bytes.Contains(out, []byte(`"keep":"yes"`)) {
		t.Fatal("unknown field in source_extension_json_proto3 lost")
	}
	// Malformed JSON in field 29 must reject
	bad := cat(pv(2, 2747), pb(3, cat(pv(1, 1), pb(29, []byte(`{"os":"a","os":"b"}`)))))
	if _, _, err := Normalize("play_log", bad, "", p); err == nil {
		t.Fatal("duplicate-key JSON in LogEvent field 29 accepted")
	}
}

func TestPlayLogExtraMetadataSummaryAccounting(t *testing.T) {
	p := CredentialProfile("extra-summary-cred")
	extra := func(k, v string) []byte { return pb(2, cat(pb(1, []byte(k)), pb(2, []byte(v)))) }
	// Only known ExtraMetadata fields -> Unknown must be 0!
	onlyKnown := cat(
		pv(2, 2747),
		pb(3, cat(pv(1, 10), pb(6, pb(6, cat(
			extra("machineId", "priv-machine"),
			extra("workingDirectory", "/Users/alice/ws"),
		))))),
	)
	_, sKnown, err := Normalize("play_log", onlyKnown, "", p)
	if err != nil {
		t.Fatal(err)
	}
	if sKnown.Unknown != 0 {
		t.Fatalf("expected 0 unknown fields for normalized ExtraMetadata, got %d (covered=%d)", sKnown.Unknown, sKnown.Covered)
	}
	if sKnown.Covered == 0 {
		t.Fatal("expected covered > 0")
	}
	// Add an unknown ExtraMetadata key -> Unknown should become 2 (key + value)
	withUnknown := cat(
		pv(2, 2747),
		pb(3, cat(pv(1, 10), pb(6, pb(6, cat(
			extra("machineId", "priv-machine"),
			extra("customKey", "customVal"),
		))))),
	)
	_, sMixed, err := Normalize("play_log", withUnknown, "", p)
	if err != nil {
		t.Fatal(err)
	}
	if sMixed.Unknown != 2 {
		t.Fatalf("expected exactly 2 unknown fields for one unknown ExtraMetadata entry, got %d", sMixed.Unknown)
	}
}

func TestPathDetectionAndBinaryUnification(t *testing.T) {
	p := CredentialProfile("path-unify-cred")
	extra := func(k, v string) []byte { return pb(2, cat(pb(1, []byte(k)), pb(2, []byte(v)))) }

	pathCases := []string{
		"/usr/local/bin/antigravity",
		`C:\Users\alice\AppData\Local\app.exe`,
		"C:/Users/alice/AppData/Local/app.exe",
		`\\fileserver\share\bin\app.exe`,
		"file:///Users/alice/bin/app",
	}
	for _, rawPath := range pathCases {
		// RuntimeEnvironment.binary(2)
		rt := pb(4, pb(2, []byte(rawPath)))
		// ExtraMetadata key="binary"
		ex := extra("binary", rawPath)
		req := cat(pv(2, 2747), pb(3, cat(pv(1, 1), pb(6, pb(6, cat(rt, ex))))))
		out, _, err := Normalize("play_log", req, "", p)
		if err != nil {
			t.Fatalf("path %q failed: %v", rawPath, err)
		}
		if bytes.Contains(out, []byte(rawPath)) {
			t.Fatalf("path %q leaked in protobuf binary field", rawPath)
		}
		// JSON metadata.runtimeEnvironment.binary
		jBody, _ := json.Marshal(map[string]any{
			"metadata": map[string]any{
				"binary":             rawPath,
				"runtimeEnvironment": map[string]any{"binary": rawPath},
			},
		})
		jOut, _, err := Normalize("trajectory", jBody, "", p)
		if err != nil {
			t.Fatalf("JSON path %q failed: %v", rawPath, err)
		}
		if bytes.Contains(jOut, []byte(rawPath)) {
			t.Fatalf("path %q leaked in JSON binary field", rawPath)
		}
	}

	// Bare binary name (not a path) must be consistently preserved across runtime, extra, and JSON
	bareName := "language_server"
	reqBare := cat(pv(2, 2747), pb(3, cat(pv(1, 1), pb(6, pb(6, cat(pb(4, pb(2, []byte(bareName))), extra("binary", bareName)))))))
	outBare, _, err := Normalize("play_log", reqBare, "", p)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(outBare, []byte(bareName)) != 2 {
		t.Fatalf("expected bare binary name preserved in both runtime and extra, count=%d", bytes.Count(outBare, []byte(bareName)))
	}
	jBare := []byte(`{"metadata":{"binary":"language_server","runtimeEnvironment":{"binary":"language_server"}}}`)
	jBareOut, _, err := Normalize("trajectory", jBare, "", p)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Count(jBareOut, []byte(bareName)) != 2 {
		t.Fatalf("expected bare binary name preserved in JSON, got %s", string(jBareOut))
	}
}

// --- RC-9 tests ---

func TestTrajectoryMetadataGapsAndNestedTrajectoryFields(t *testing.T) {
	p := CredentialProfile("traj-rc9-cred")
	body := []byte(`{
		"metadata": {
			"api_key": "raw-secret-api-key",
			"locale": "zh-CN",
			"region_code": "CN",
			"id": "raw-user-machine-id",
			"os": "darwin",
			"sessionId": "keep-session"
		},
		"trajectory": {
			"steps": [{"prompt": "keep /Users/alice/prompt untouched"}],
			"metadata": {
				"workingDirectory": "/Users/alice/secret-ws",
				"os": "darwin",
				"workspaces": [
					{"workspaceFolderAbsoluteUri": "file:///Users/alice/secret-ws", "gitRootAbsoluteUri": "/Users/alice/secret-ws"}
				],
				"runtimeEnvironment": {"host": "alice-mbp", "binary": "C:/Users/alice/app.exe"}
			},
			"executor_metadatas": [
				{"hostname": "alice-mbp", "cwd": "/home/alice/exec", "os": "linux", "taskNote": "keep-note"}
			]
		}
	}`)
	out, s, err := Normalize("trajectory", body, "", p)
	if err != nil {
		t.Fatal(err)
	}
	for _, leaked := range []string{"raw-secret-api-key", "zh-CN", `"CN"`, "raw-user-machine-id", "/Users/alice/secret-ws", "alice-mbp", "C:/Users/alice/app.exe", "/home/alice/exec"} {
		if bytes.Contains(out, []byte(leaked)) {
			t.Fatalf("trajectory payload leaked %q: %s", leaked, string(out))
		}
	}
	for _, keep := range []string{"keep-session", "keep /Users/alice/prompt untouched", "keep-note", p.Device, p.apiKey(), p.locale(), p.regionCode()} {
		if !bytes.Contains(out, []byte(keep)) {
			t.Fatalf("trajectory payload missing %q", keep)
		}
	}
	if s.Covered == 0 {
		t.Fatal("expected covered fields > 0")
	}
	// Idempotent
	out2, _, err := Normalize("trajectory", out, "", p)
	if err != nil || !bytes.Equal(out, out2) {
		t.Fatal("trajectory normalization is not idempotent")
	}
}

func TestTrajectoryNullHandling(t *testing.T) {
	p := CredentialProfile("traj-null-cred")
	cases := []string{
		`{"metadata":null,"trajectory":{"text":"hello"}}`,
		`{"metadata":{"os":"darwin","runtimeEnvironment":null,"region_code":null,"api_key":null}}`,
		`{"metadata":{"os":"darwin","runtime_environment":null},"trajectory":{"metadata":null,"executor_metadatas":null,"executorMetadatas":null}}`,
		`{"metadata":null,"trajectory":null}`,
	}
	for _, tc := range cases {
		if _, _, err := Normalize("trajectory", []byte(tc), "", p); err != nil {
			t.Fatalf("null field should be gracefully skipped for %s, got err: %v", tc, err)
		}
	}
	// Non-null invalid types must still reject
	invalid := []string{
		`{"metadata":[]}`,
		`{"metadata":{"runtimeEnvironment":[]}}`,
		`{"metadata":{"os":7}}`,
		`{"trajectory":{"metadata":[]}}`,
		`{"trajectory":{"executor_metadatas":"bad"}}`,
	}
	for _, tc := range invalid {
		if _, _, err := Normalize("trajectory", []byte(tc), "", p); err == nil {
			t.Fatalf("invalid non-null JSON accepted: %s", tc)
		}
	}
}

func TestTrajectorySizeLimitWordingAndCaseInsensitiveEncoding(t *testing.T) {
	p := CredentialProfile("traj-limit-cred")

	// 2 MiB trajectory payload should succeed (> Limit 1 MiB, < TrajectoryLimit 16 MiB)
	bigText := strings.Repeat("a", 2*1024*1024)
	bigPayload := []byte(`{"metadata":{"os":"darwin"},"trajectory":{"text":"` + bigText + `"}}`)
	out, _, err := Normalize("trajectory", bigPayload, "", p)
	if err != nil {
		t.Fatalf("2 MiB trajectory payload should be allowed, got: %v", err)
	}
	if !bytes.Contains(out, []byte(p.OS)) {
		t.Fatal("2 MiB trajectory payload was not normalized")
	}

	// Uncompressed oversize play_log error wording must NOT say "compressed"
	_, _, err = Normalize("play_log", make([]byte, Limit+1), "", p)
	if err == nil {
		t.Fatal("oversize play_log should fail")
	}
	if strings.Contains(err.Error(), "compressed") {
		t.Fatalf("uncompressed oversize error has misleading wording: %v", err)
	}

	// Gzip oversize error wording SHOULD say "compressed"
	_, _, err = Normalize("play_log", make([]byte, Limit+1), "GZIP", p)
	if err == nil || !strings.Contains(err.Error(), "compressed") {
		t.Fatalf("expected compressed oversize error, got: %v", err)
	}

	// Case-insensitive Content-Encoding
	var z bytes.Buffer
	gw := gzip.NewWriter(&z)
	gw.Write([]byte(`{"metadata":{"os":"raw-os"}}`))
	gw.Close()
	for _, enc := range []string{"GZIP", " Gzip ", "X-GZIP", "gzip"} {
		outEnc, _, err := Normalize("trajectory", z.Bytes(), enc, p)
		if err != nil {
			t.Fatalf("encoding %q failed: %v", enc, err)
		}
		if bytes.Contains(outEnc, []byte("raw-os")) {
			t.Fatalf("encoding %q did not normalize payload", enc)
		}
	}
	for _, enc := range []string{"IDENTITY", " Identity ", ""} {
		if _, _, err := Normalize("trajectory", []byte(`{"metadata":{"os":"raw-os"}}`), enc, p); err != nil {
			t.Fatalf("identity encoding %q failed: %v", enc, err)
		}
	}
}

// --- RC-11 tests ---

func TestCredentialProfileRealisticAndDeterministic(t *testing.T) {
	p1 := CredentialProfile("account-alpha")
	p1Again := CredentialProfile("account-alpha")
	if p1 != p1Again {
		t.Fatalf("CredentialProfile not deterministic: %+v vs %+v", p1, p1Again)
	}
	if p1.ID != Policy+":"+p1.Device {
		t.Fatalf("unexpected profile ID format: %q", p1.ID)
	}

	osSeen := map[string]int{}
	devices := map[string]bool{}
	paths := map[string]bool{}
	for i := 0; i < 60; i++ {
		p := CredentialProfile(fmt.Sprintf("cred-%d", i))
		if p.OSVersion == "service" || p.Runtime == "service" || p.PathRoot == "/service/workspace" {
			t.Fatalf("synthetic service fingerprint retained in profile: %+v", p)
		}
		if p.Device == "" || p.OS == "" || p.Arch == "" || p.OSVersion == "" || p.Runtime == "" || p.PathRoot == "" {
			t.Fatalf("incomplete profile: %+v", p)
		}
		if devices[p.Device] || paths[p.PathRoot] {
			t.Fatalf("duplicate device/path across distinct credentials: %+v", p)
		}
		devices[p.Device] = true
		paths[p.PathRoot] = true
		osSeen[p.OS]++

		switch p.OS {
		case "darwin":
			if (p.Arch != "arm64" && p.Arch != "amd64") || !strings.HasPrefix(p.PathRoot, "/Users/") {
				t.Fatalf("inconsistent darwin profile: %+v", p)
			}
		case "linux":
			if (p.Arch != "amd64" && p.Arch != "arm64") || !strings.HasPrefix(p.PathRoot, "/home/") {
				t.Fatalf("inconsistent linux profile: %+v", p)
			}
		case "windows":
			if p.Arch != "amd64" || !strings.HasPrefix(p.PathRoot, `C:\Users\`) {
				t.Fatalf("inconsistent windows profile: %+v", p)
			}
		default:
			t.Fatalf("unexpected OS %q in profile: %+v", p.OS, p)
		}
	}
	if len(osSeen) < 3 {
		t.Fatalf("expected profiles distributed across darwin/linux/windows, saw %v", osSeen)
	}
}
