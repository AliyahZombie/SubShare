//go:build windows

package native

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
)

// Command creates a command for a native target. Windows package managers
// commonly install CLI entry points as .cmd or .bat files, which CreateProcess
// cannot launch directly. Invoke those through PowerShell and pass the target
// path and arguments as base64 encoded JSON so shell metacharacters remain data.
func Command(path string, args ...string) *exec.Cmd {
	return CommandContext(context.Background(), path, args...)
}

func CommandContext(ctx context.Context, path string, args ...string) *exec.Cmd {
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".cmd" && ext != ".bat" {
		return exec.CommandContext(ctx, path, args...)
	}

	argv := append([]string{path}, args...)
	data, _ := json.Marshal(argv)
	json64 := base64.StdEncoding.EncodeToString(data)
	script := "$a=@([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" + json64 + "')) | ConvertFrom-Json); " +
		"$rest=@(); if ($a.Length -gt 1) { $rest=$a[1..($a.Length-1)] }; " +
		"& $a[0] @rest; exit $LASTEXITCODE"
	encoded := base64.StdEncoding.EncodeToString(utf16LE(script))
	return exec.CommandContext(ctx, "powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", encoded)
}

func utf16LE(s string) []byte {
	words := make([]uint16, 0, len(s))
	for _, r := range s {
		if r <= 0xffff {
			words = append(words, uint16(r))
		} else {
			r -= 0x10000
			words = append(words, uint16(0xd800+(r>>10)), uint16(0xdc00+(r&0x3ff)))
		}
	}
	out := make([]byte, len(words)*2)
	for i, word := range words {
		binary.LittleEndian.PutUint16(out[i*2:], word)
	}
	return out
}
