package oauthbroker

import (
	"context"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/native"
	"github.com/AliyahZombie/SubShare/internal/privatefs"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/upstream"
	"golang.org/x/term"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type ImportOptions struct {
	NativePath, Base, Actor, Group, Alias, AliasEmail, Egress, ProxyURL, CredentialID string
	Models                                                                            []string
}
type Importer struct {
	Repo    *upstream.Repository
	Factory *upstream.Factory
	proxyFn nativeProxyFunc
}

// Login requires the operator's real terminal. Output belongs to that private
// terminal, never a server logger, trace file or HTTP response.
func (i *Importer) Login(ctx context.Context, o ImportOptions, in *os.File, out, errout io.Writer) (upstream.Credential, error) {
	if !term.IsTerminal(int(in.Fd())) {
		return upstream.Credential{}, fmt.Errorf("native_login_requires_terminal: interactive credentials login requires a real TTY stdin (fd=%d)", in.Fd())
	}
	return i.login(ctx, o, in, out, errout)
}
func (i *Importer) login(ctx context.Context, o ImportOptions, in *os.File, out, errout io.Writer) (upstream.Credential, error) {
	if o.Alias == "" || o.Actor == "" || o.Group == "" {
		return upstream.Credential{}, fmt.Errorf("import_requires_actor_group_alias: missing required import parameter (actor=%q, group=%q, alias=%q)", o.Actor, o.Group, o.Alias)
	}
	if o.Egress == "" {
		return upstream.Credential{}, fmt.Errorf("explicit_egress_required: credentials login requires explicit --egress (direct|http|https|socks5)")
	}
	email := o.AliasEmail
	if email == "" {
		email = "shared@subshare.invalid"
	}
	credID := strings.TrimSpace(o.CredentialID)
	if credID == "" {
		credID = store.ID()
	}
	candidate := upstream.Credential{ID: credID, Provider: "agy", Status: "active", GroupID: o.Group, AliasName: o.Alias, AliasEmail: email, EgressMode: o.Egress, QuotaState: "unknown", MaxConcurrency: 1, Models: append([]string{}, o.Models...)}
	if e := i.Repo.CheckImport(ctx, o.Actor, candidate, upstream.Secret{AccessToken: "native-pending", ProxyURL: o.ProxyURL}); e != nil {
		return upstream.Credential{}, e
	}
	path, e := native.Resolve(o.NativePath)
	if e != nil {
		return upstream.Credential{}, e
	}
	h, e := native.New(native.Options{Base: o.Base})
	if e != nil {
		return upstream.Credential{}, e
	}
	defer h.Close()
	if e = native.CheckVersion(ctx, path, h); e != nil {
		return upstream.Credential{}, e
	}
	c := upstream.Credential{ID: credID, Version: 1, Provider: "agy", Status: "active", EgressMode: o.Egress, MaxConcurrency: 1}
	f := upstream.NewFactory()
	defer f.Close()
	proxyFn := i.proxyFn
	if proxyFn == nil {
		proxyFn = nativeProxy
	}
	p, ca, e := proxyFn(h.Path, f, c, upstream.Secret{ProxyURL: o.ProxyURL})
	if e != nil {
		return upstream.Credential{}, e
	}
	defer p.Close()
	network, e := native.New(native.Options{Base: h.Path, Proxy: p.URL(), CA: ca})
	if e != nil {
		return upstream.Credential{}, e
	}
	defer network.Close()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.Command(path, "login", "--no-browser")
	cmd.Env = network.Env
	cmd.Dir = filepath.Join(network.Path, "workspace")
	code, e := native.Run(ctx, cmd, in, out, errout)
	if e != nil || code != 0 || ctx.Err() != nil {
		return upstream.Credential{}, fmt.Errorf("native_login_cancelled_or_failed: %q login --no-browser exited with code %d (err=%v, ctx_err=%v)", path, code, e, ctx.Err())
	}
	raw, e := network.ReadProfile()
	if e != nil {
		return upstream.Credential{}, fmt.Errorf("%w: failed reading native token profile after interactive login in %q: %v", ErrProfile, network.Path, e)
	}
	defer clear(raw)
	profile, e := ValidateProfile(raw)
	if e != nil {
		return upstream.Credential{}, fmt.Errorf("%w: interactive login produced invalid native token profile: %v", ErrProfile, e)
	}
	if !profile.Expiry().After(time.Now()) {
		return upstream.Credential{}, fmt.Errorf("%w: interactive login produced already-expired native token (expiry=%s)", ErrProfile, profile.Token.Expiry)
	}

	c.Version = 0
	c.GroupID = o.Group
	c.Models = append([]string{}, o.Models...)
	c.AliasName = o.Alias
	c.AliasEmail = email
	return i.Repo.Save(context.WithoutCancel(ctx), o.Actor, "", upstream.CredentialInput{Credential: c, Secret: upstream.Secret{AccessToken: profile.Token.Access, RefreshToken: profile.Token.Refresh, NativeProfile: append([]byte(nil), raw...), ProxyURL: o.ProxyURL}})
}

// ImportProfile is an explicit local operator action for an already-authorized
// owned file. It reads the source once and writes only encrypted server state.
func (i *Importer) ImportProfile(ctx context.Context, o ImportOptions, path string) (upstream.Credential, error) {
	raw, e := privatefs.ReadFile(path, 65536)
	if e != nil {
		return upstream.Credential{}, fmt.Errorf("%w: failed reading native profile file %q: %v", ErrProfile, path, e)
	}
	defer clear(raw)
	return i.ImportProfileBytes(ctx, o, raw)
}

// ImportProfileBytes validates a profile produced by the official native CLI
// and immediately stores it in the encrypted credential repository. Callers
// must clear the supplied buffer after return; this method never persists it
// outside the repository's encrypted secret store.
func (i *Importer) ImportProfileBytes(ctx context.Context, o ImportOptions, raw []byte) (upstream.Credential, error) {
	p, e := ValidateProfile(raw)
	if e != nil {
		return upstream.Credential{}, e
	}
	if !p.Expiry().After(time.Now()) {
		return upstream.Credential{}, fmt.Errorf("%w: imported native token profile is already expired (expiry=%s)", ErrProfile, p.Token.Expiry)
	}
	email := o.AliasEmail
	if email == "" {
		email = "shared@subshare.invalid"
	}
	c := upstream.Credential{ID: strings.TrimSpace(o.CredentialID), Provider: "agy", GroupID: o.Group, Status: "active", AliasName: o.Alias, AliasEmail: email, EgressMode: o.Egress, MaxConcurrency: 1, QuotaState: "unknown", Models: append([]string{}, o.Models...)}
	secret := upstream.Secret{AccessToken: p.Token.Access, RefreshToken: p.Token.Refresh, NativeProfile: append([]byte(nil), raw...), ProxyURL: o.ProxyURL}
	if e = i.Repo.CheckImport(ctx, o.Actor, c, secret); e != nil {
		return upstream.Credential{}, e
	}
	return i.Repo.Save(ctx, o.Actor, "", upstream.CredentialInput{Credential: c, Secret: secret})
}

func (i *Importer) checkWebLogin(ctx context.Context, o ImportOptions) error {
	if o.Alias == "" || o.Actor == "" || o.Group == "" || o.Egress == "" {
		return fmt.Errorf("invalid_import_options: web OAuth import requires non-empty actor, group, alias, and egress (got group=%q, alias=%q, egress=%q)", o.Group, o.Alias, o.Egress)
	}
	if len(o.Alias) > 128 || strings.ContainsAny(o.Alias, "\r\n\x00") || len(o.AliasEmail) > 254 || strings.ContainsAny(o.AliasEmail, "\r\n\x00") {
		return fmt.Errorf("invalid_import_options: web OAuth alias or alias_email exceeds length bounds or contains control characters")
	}
	if o.Egress != "direct" && o.Egress != "http" && o.Egress != "https" && o.Egress != "socks5" {
		return fmt.Errorf("invalid_import_options: web OAuth egress %q must be direct, http, https, or socks5", o.Egress)
	}
	email := o.AliasEmail
	if email == "" {
		email = "shared@subshare.invalid"
	}
	candidate := upstream.Credential{ID: strings.TrimSpace(o.CredentialID), Provider: "agy", Status: "active", GroupID: o.Group, AliasName: o.Alias, AliasEmail: email, EgressMode: o.Egress, QuotaState: "unknown", MaxConcurrency: 1, Models: append([]string{}, o.Models...)}
	return i.Repo.CheckImport(ctx, o.Actor, candidate, upstream.Secret{AccessToken: "native-pending", ProxyURL: o.ProxyURL})
}
