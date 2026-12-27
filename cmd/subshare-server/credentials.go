package main

import (
	"context"
	"flag"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/config"
	"github.com/AliyahZombie/SubShare/internal/oauthbroker"
	"github.com/AliyahZombie/SubShare/internal/privatefs"
	"github.com/AliyahZombie/SubShare/internal/provider"
	"github.com/AliyahZombie/SubShare/internal/quota"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/upstream"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

const credentialsHelp = `Usage: subshare-server credentials login --provider agy --group default --alias NAME --egress direct
  --actor USER          existing local root actor (default root)
  --alias-email EMAIL    public synthetic email (default shared@subshare.invalid)
  --agy /absolute/agy    official CLI 1.5.27/1.5.28 executable
  --egress direct|http|https|socks5   explicit account egress
  --proxy-file FILE      private 0600 file containing proxy URL; never a secret argument
Explicit reuse of an already-authorized file:
  subshare-server credentials import-profile --file /private/native-profile --alias NAME --egress direct
The source is read only. File must be owned and 0600/0400; server storage is encrypted.
login requires a real private terminal. Official agy login --no-browser owns OAuth.
Open its URL privately and paste the authorization code directly into that terminal.
Never put the URL query, code or real tokens in chat, logs, evidence or CSV.
The native login profile is encrypted into the configured database; temp HOME is removed.
`

func credentials(args []string, in *os.File, out, errout io.Writer) error {
	if len(args) < 1 || (args[0] != "login" && args[0] != "import-profile") {
		return fmt.Errorf("unsupported_credentials_command: subshare-server credentials requires subcommand \"login\" or \"import-profile\" (got %v)", args)
	}
	for _, a := range args[1:] {
		if a == "--help" || a == "-h" {
			fmt.Fprint(out, credentialsHelp)
			return nil
		}
	}
	fs := flag.NewFlagSet("credentials "+args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	profileFile := fs.String("file", "", "explicit private native profile file")
	providerID := fs.String("provider", "agy", "provider")
	group := fs.String("group", "default", "group")
	alias := fs.String("alias", "", "public alias")
	email := fs.String("alias-email", "shared@subshare.invalid", "public alias email")
	actor := fs.String("actor", "root", "local root actor")
	path := fs.String("agy", os.Getenv("SUBSHARE_AGY"), "native executable")
	egress := fs.String("egress", "", "explicit account egress")
	proxy := fs.String("proxy-file", "", "private proxy URL file")
	if err := fs.Parse(args[1:]); err != nil || len(fs.Args()) != 0 {
		return fmt.Errorf("invalid_credentials_arguments: failed parsing flags for credentials %s (err=%v, extra_args=%v)", args[0], err, fs.Args())
	}
	if _, err := provider.Resolve(*providerID); err != nil {
		return err
	}
	if *alias == "" || *egress == "" {
		return fmt.Errorf("alias_and_explicit_egress_required: credentials %s requires non-empty --alias and --egress (got alias=%q, egress=%q)", args[0], *alias, *egress)
	}
	proxyURL := ""
	if *proxy != "" {
		b, e := privatefs.ReadFile(*proxy, 4096)
		if e != nil {
			return fmt.Errorf("invalid_proxy_file: failed reading --proxy-file %q: %w", *proxy, e)
		}
		proxyURL = strings.TrimSpace(string(b))
		clear(b)
	}
	c, e := config.Load()
	if e != nil {
		return e
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	setup, stop := context.WithTimeout(ctx, 15*time.Second)
	s, e := store.Open(setup, c.Driver, c.DSN)
	if e != nil {
		stop()
		return fmt.Errorf("credentials_database_connection_failed: failed opening %s store: %w", c.Driver, e)
	}
	defer s.Close()
	if err := s.Ready(setup); err != nil {
		stop()
		return fmt.Errorf("credentials_database_not_ready_run_migrate: %w", err)
	}
	keyPath := os.Getenv("SUBSHARE_CREDENTIAL_KEY_FILE")
	keys, e := upstream.LoadKeyring(keyPath)
	if e != nil {
		stop()
		return fmt.Errorf("credentials_invalid_key_file: failed loading SUBSHARE_CREDENTIAL_KEY_FILE=%q: %w", keyPath, e)
	}
	var actorID string
	if e = s.QueryRow(setup, "SELECT id FROM users WHERE username=? AND role='root' AND disabled=0", *actor).Scan(&actorID); e != nil {
		stop()
		return fmt.Errorf("active_root_actor_required: active root user --actor %q not found: %w", *actor, e)
	}
	stop()
	repo := &upstream.Repository{Store: s, Keys: keys, DiscoverModels: upstream.DiscoverAvailableModels}
	sampler := &quota.Sampler{Store: s, Reader: &oauthbroker.Broker{Repo: repo, NativePath: *path, StateDir: os.Getenv("SUBSHARE_BROKER_STATE_DIR")}}
	repo.AfterSave = sampler.Trigger
	importer := oauthbroker.Importer{Repo: repo}
	options := oauthbroker.ImportOptions{NativePath: *path, Actor: actorID, Group: *group, Alias: *alias, AliasEmail: *email, Egress: *egress, ProxyURL: proxyURL}
	var result upstream.Credential
	if args[0] == "import-profile" {
		if *profileFile == "" {
			return fmt.Errorf("explicit_profile_file_required: credentials import-profile requires --file /path/to/native-profile")
		}
		result, e = importer.ImportProfile(ctx, options, *profileFile)
	} else {
		if *profileFile != "" {
			return fmt.Errorf("profile_file_is_for_explicit_import_only: --file %q is only valid with credentials import-profile, not login", *profileFile)
		}
		result, e = importer.Login(ctx, options, in, out, errout)
	}
	if e != nil {
		return e
	}
	fmt.Fprintf(out, "\ncredential_imported id=%s provider=%s version=%d alias=%s\n", result.ID, result.Provider, result.Version, result.AliasName)
	return nil
}
