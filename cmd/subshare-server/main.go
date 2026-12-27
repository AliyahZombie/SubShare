package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/buildinfo"
	"github.com/AliyahZombie/SubShare/internal/config"
	"github.com/AliyahZombie/SubShare/internal/httpapi"
	"github.com/AliyahZombie/SubShare/internal/oauthbroker"
	"github.com/AliyahZombie/SubShare/internal/quota"
	"github.com/AliyahZombie/SubShare/internal/server"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/upstream"
	"github.com/AliyahZombie/SubShare/internal/web"
	"golang.org/x/term"
)

func main() {
	if e := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); e != nil {
		fmt.Fprintln(os.Stderr, e.Error())
		os.Exit(1)
	}
}
func run(args []string, input *os.File, out, errout io.Writer) error {
	if len(args) == 1 && (args[0] == "--version" || args[0] == "version") {
		fmt.Fprintln(out, "subshare-server", buildinfo.Version)
		return nil
	}
	if len(args) == 0 || (len(args) == 1 && (args[0] == "--help" || args[0] == "help")) {
		fmt.Fprintln(out, "Usage: subshare-server serve | migrate | bootstrap --username NAME | backup --output PRIVATE_PATH | restore --input PRIVATE_PATH | credentials login --help\nBootstrap reads a password from terminal (hidden) or one stdin line. No password argument/env.\nConfiguration: SUBSHARE_DB_DRIVER, SUBSHARE_DB_DSN, SUBSHARE_LISTEN, SUBSHARE_CURRENCY, SUBSHARE_ORIGIN, SUBSHARE_REGISTRATION, SUBSHARE_SECURE_COOKIES, SUBSHARE_QUOTA_INTERVAL, SUBSHARE_QUOTA_JITTER, SUBSHARE_CREDENTIAL_KEY_FILE")
		return nil
	}
	if args[0] == "credentials" {
		return credentials(args[1:], input, out, errout)
	}
	command := args[0]
	if command != "serve" && command != "migrate" && command != "bootstrap" && command != "backup" && command != "restore" {
		return fmt.Errorf("unsupported_command: unknown subshare-server command %q (supported: serve, migrate, bootstrap, backup, restore, credentials)", command)
	}
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	username := fs.String("username", "", "root username")
	output := fs.String("output", "", "private SQLite backup output")
	inputPath := fs.String("input", "", "private SQLite restore input")
	if e := fs.Parse(args[1:]); e != nil || len(fs.Args()) > 0 {
		return fmt.Errorf("invalid_arguments: failed parsing flags for subshare-server %s (err=%v, extra_args=%v)", command, e, fs.Args())
	}
	if command != "bootstrap" && *username != "" {
		return fmt.Errorf("invalid_arguments: --username flag is only valid for subshare-server bootstrap (not %s)", command)
	}
	if command == "bootstrap" && *username == "" {
		return fmt.Errorf("bootstrap_requires_username: subshare-server bootstrap requires --username NAME")
	}
	if command == "backup" && *output == "" || command == "restore" && *inputPath == "" || command != "backup" && *output != "" || command != "restore" && *inputPath != "" {
		return fmt.Errorf("invalid_backup_arguments: subshare-server %s requires --output for backup or --input for restore", command)
	}
	c, e := config.Load()
	if e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	s, e := store.Open(ctx, c.Driver, c.DSN)
	if e != nil {
		cancel()
		return fmt.Errorf("database_connection_failed: subshare-server %s failed connecting to %s database: %w", command, c.Driver, e)
	}
	defer s.Close()
	if command == "migrate" {
		defer cancel()
		if e = s.Migrate(ctx); e != nil {
			return fmt.Errorf("migration_failed: %w", e)
		}
		if e = s.Configure(ctx, c.Currency); e != nil {
			return fmt.Errorf("configuration_conflict: %w", e)
		}
		fmt.Fprintln(out, "migration_complete")
		return nil
	}
	if command == "restore" {
		defer cancel()
		if c.Driver != "sqlite" {
			return fmt.Errorf("restore_requires_sqlite_use_offline_pg_restore: restore subcommand does not support driver %q", c.Driver)
		}
		if e = s.RestoreSQLite(ctx, *inputPath); e != nil {
			return fmt.Errorf("restore_failed: restoring SQLite backup %q failed: %w", *inputPath, e)
		}
		if e = s.Ready(ctx); e != nil {
			return fmt.Errorf("restored_database_not_ready: database restored from %q failed readiness check: %w", *inputPath, e)
		}
		fmt.Fprintln(out, "restore_complete")
		return nil
	}
	if e = s.Ready(ctx); e != nil {
		cancel()
		return fmt.Errorf("database_not_ready_run_migrate: %w", e)
	}
	settings, e := s.Settings(ctx)
	cancel()
	if e != nil {
		return fmt.Errorf("database_configuration_mismatch: failed loading installation_config settings: %w", e)
	}
	if settings.Currency != c.Currency {
		return fmt.Errorf("database_configuration_mismatch: database currency %q does not match SUBSHARE_CURRENCY=%q", settings.Currency, c.Currency)
	}
	if command == "bootstrap" {
		var bytes []byte
		if term.IsTerminal(int(input.Fd())) {
			fmt.Fprint(errout, "Root password: ")
			bytes, e = term.ReadPassword(int(input.Fd()))
			fmt.Fprintln(errout)
		} else {
			line, readErr := bufio.NewReader(io.LimitReader(input, 1024)).ReadString('\n')
			if readErr != nil && readErr != io.EOF {
				return fmt.Errorf("password_read_failed: reading bootstrap password from stdin pipe failed: %w", readErr)
			}
			bytes = []byte(strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"))
		}
		if e != nil {
			return fmt.Errorf("password_read_failed: reading bootstrap password from terminal failed: %w", e)
		}
		_, e = auth.New(s).Bootstrap(context.Background(), *username, string(bytes))
		for i := range bytes {
			bytes[i] = 0
		}
		switch {
		case e == nil:
			fmt.Fprintln(out, "bootstrap_complete")
			return nil
		case errors.Is(e, auth.ErrInput):
			return fmt.Errorf("invalid_bootstrap_input: %w", e)
		case errors.Is(e, auth.ErrConflict):
			return fmt.Errorf("bootstrap_already_completed: %w", e)
		default:
			return fmt.Errorf("bootstrap_failed: %w", e)
		}
	}
	if command == "backup" {
		defer cancel()
		if c.Driver != "sqlite" {
			return fmt.Errorf("backup_requires_sqlite_use_pg_dump: backup subcommand does not support driver %q", c.Driver)
		}
		if e = s.BackupSQLite(ctx, *output); e != nil {
			return fmt.Errorf("backup_failed: writing SQLite backup to %q failed: %w", *output, e)
		}
		fmt.Fprintln(out, "backup_complete")
		return nil
	}
	var keys *upstream.Keyring
	if path := os.Getenv("SUBSHARE_CREDENTIAL_KEY_FILE"); path != "" {
		keys, e = upstream.LoadKeyring(path)
		if e != nil {
			return fmt.Errorf("invalid_credential_key_file: failed loading SUBSHARE_CREDENTIAL_KEY_FILE=%q: %w", path, e)
		}
	}
	listener, e := net.Listen("tcp", c.Listen)
	if e != nil {
		return fmt.Errorf("listen_failed: failed binding TCP listener on %q: %w", c.Listen, e)
	}
	api := httpapi.New(s, httpapi.Options{Keys: keys, Origin: c.Origin, Registration: c.Registration, SecureCookies: c.SecureCookies})
	if api.Credentials != nil {
		api.NativeBroker = &oauthbroker.Broker{Repo: api.Credentials, Factory: api.Gateway.Factory, NativePath: os.Getenv("SUBSHARE_AGY"), StateDir: os.Getenv("SUBSHARE_BROKER_STATE_DIR")}
		api.Sampler = &quota.Sampler{Store: s, Reader: api.NativeBroker, Interval: c.QuotaInterval, Jitter: c.QuotaJitter, AfterSample: api.Estimator.Refresh}
	}
	api.Web = web.New(api)
	lifecycle, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	slog.Info("server_started", "address", listener.Addr().String(), "version", buildinfo.Version)
	if e = server.Serve(lifecycle, listener, api); e != nil {
		return fmt.Errorf("server_shutdown_failed: HTTP server on %q exited with error: %w", c.Listen, e)
	}
	slog.Info("server_stopped")
	return nil
}
