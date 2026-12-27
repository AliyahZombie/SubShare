//go:build windows

package native

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommandBatchFileEncodesPathAndArguments(t *testing.T) {
	want := []string{`C:\Users\me\App Data\agy.cmd`, `quote"`, `100%`, `x&y`, `中文`}
	cmd := Command(want[0], want[1:]...)
	if !strings.EqualFold(filepath.Base(cmd.Path), "powershell.exe") || len(cmd.Args) != 6 || cmd.Args[1] != "-NoLogo" || cmd.Args[4] != "-EncodedCommand" {
		t.Fatalf("unexpected command: %#v", cmd.Args)
	}
	encoded, err := base64.StdEncoding.DecodeString(cmd.Args[5])
	if err != nil {
		t.Fatal(err)
	}
	var script strings.Builder
	for i := 0; i < len(encoded); i += 2 {
		script.WriteRune(rune(binary.LittleEndian.Uint16(encoded[i:])))
	}
	marker := "FromBase64String('"
	start := strings.Index(script.String(), marker)
	if start < 0 {
		t.Fatalf("encoded argument payload missing from script: %s", script.String())
	}
	start += len(marker)
	end := strings.IndexByte(script.String()[start:], '\'')
	if end < 0 {
		t.Fatal("encoded argument payload is unterminated")
	}
	payload, err := base64.StdEncoding.DecodeString(script.String()[start : start+end])
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("argv=%q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("argv=%q, want %q", got, want)
		}
	}
}
