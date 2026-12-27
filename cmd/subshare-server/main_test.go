package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrateBootstrapCommands(t *testing.T) {
	t.Setenv("SUBSHARE_DB_DRIVER", "sqlite")
	t.Setenv("SUBSHARE_DB_DSN", filepath.Join(t.TempDir(), "command.db"))
	t.Setenv("SUBSHARE_CURRENCY", "CNY")
	in, e := os.CreateTemp(t.TempDir(), "stdin")
	if e != nil {
		t.Fatal(e)
	}
	defer in.Close()
	in.WriteString("Test-only long password 83!\n")
	in.Seek(0, 0)
	var out, errout bytes.Buffer
	if e = run([]string{"bootstrap", "--username", "root"}, in, &out, &errout); e == nil || !strings.Contains(e.Error(), "database_not_ready_run_migrate") {
		t.Fatal(e)
	}
	if e = run([]string{"migrate"}, in, &out, &errout); e != nil {
		t.Fatal(e)
	}
	if e = run([]string{"bootstrap", "--username", "root"}, in, &out, &errout); e != nil {
		t.Fatal(e)
	}
	in.Seek(0, 0)
	e = run([]string{"bootstrap", "--username", "second"}, in, &out, &errout)
	if e == nil || !strings.Contains(e.Error(), "bootstrap_already_completed") {
		t.Fatal(e)
	}
	if strings.Contains(out.String(), "password") || strings.Contains(errout.String(), "Test-only") {
		t.Fatal("password echoed")
	}
	if e = run([]string{"bootstrap", "--username", "root", "--password", "secret"}, in, &out, &errout); e == nil {
		t.Fatal("password arg accepted")
	}
}
