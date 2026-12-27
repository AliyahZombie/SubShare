package main

import (
	"context"
	"os"

	"github.com/AliyahZombie/SubShare/internal/cli"
	"github.com/AliyahZombie/SubShare/internal/core"
)

func main() {
	if handled, code := core.RunWorker(os.Args[1:], os.Stdin, os.Stdout); handled {
		os.Exit(code)
	}
	os.Exit(cli.Execute(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
