package core

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/AliyahZombie/SubShare/internal/core/nativeprofile"
	"github.com/AliyahZombie/SubShare/internal/core/targets"
	proxy "github.com/AliyahZombie/SubShare/internal/localproxy"
	"github.com/AliyahZombie/SubShare/internal/provider"
)

type gatewayRun struct {
	requests   atomic.Int64
	lastStatus atomic.Int32
	lease      *nativeprofile.Lease
	proxy      *proxy.Proxy
	env        []string
	profile    string
}

func (r *gatewayRun) Close() error {
	var proxyErr error
	if r.proxy != nil {
		proxyErr = r.proxy.Close()
	}
	return errors.Join(proxyErr, r.lease.Close())
}

func (c *Core) launchSelection(revision string) (Profiles, *Session, error) {
	p, err := c.Profiles()
	if err != nil {
		return p, nil, err
	}
	if (revision == Local && p.Active != Local) || (revision != "" && revision != Local && p.Revision != revision) {
		return p, nil, errors.New("launch_selection_changed: the selected server changed before native launch")
	}
	if p.Active == Local {
		return p, nil, nil
	}
	session, err := c.Session(p.Revision)
	return p, session, err
}

func (c *Core) prepareGateway(ctx context.Context, t *targets.Target, kind, revision string) (*gatewayRun, error) {
	selected, session, err := c.launchSelection(revision)
	if err != nil {
		return nil, err
	}
	plan, ok := t.Gateway(kind)
	if !ok {
		if session == nil {
			return nil, nil
		}
		return nil, errors.New("native_gateway_unsupported: this application has no gateway adapter, select local mode to start it")
	}
	var adapter provider.Adapter
	if session != nil {
		if _, err := session.Me(ctx); err != nil {
			return nil, err
		}
		adapter, err = provider.Resolve(plan.Provider)
		if err != nil {
			return nil, err
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	allowed := []string{}
	for _, k := range []string{targets.TargetKindCLI, targets.TargetKindApp} {
		if p, ok := t.Gateway(k); ok {
			allowed = append(allowed, p.TokenRelative)
		}
	}
	lease, err := nativeprofile.Acquire(home, t.Info().ID, allowed)
	if err != nil {
		return nil, err
	}
	ok = false
	defer func() {
		if !ok {
			lease.Close()
		}
	}()
	if session == nil {
		active, err := lease.ActiveJournal()
		if err != nil {
			return nil, err
		}
		if active {
			return nil, errors.New("native_session_busy: another SubShare gateway session is active for this application")
		}
		ok = true
		return &gatewayRun{lease: lease, env: os.Environ()}, nil
	}
	ca, err := proxy.NewCA(home + "/.subshare/native-runtime-" + t.Info().ID + "/proxy-ca")
	if err != nil {
		return nil, err
	}
	run := &gatewayRun{lease: lease, profile: selected.Active}
	local, err := proxy.Start(proxy.Options{CA: ca, Adapter: adapter, Forward: session.forward(adapter, func(_ string, status int) {
		run.requests.Add(1)
		run.lastStatus.Store(int32(status))
	})})
	if err != nil {
		return nil, err
	}
	defer func() {
		if !ok {
			local.Close()
		}
	}()
	env := map[string]string{}
	for _, e := range os.Environ() {
		key, value, found := strings.Cut(e, "=")
		if found {
			env[key] = value
		}
	}
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		env[key] = local.URL()
	}
	for _, key := range []string{"NO_PROXY", "no_proxy"} {
		env[key] = "localhost,127.0.0.1,::1"
	}
	env["SSL_CERT_FILE"] = ca.BundlePath
	env["AGY_CA_CERT"] = ca.Path
	env["NODE_EXTRA_CA_CERTS"] = ca.Path
	for key, value := range plan.Environment {
		env[key] = value
	}
	all := make([]string, 0, len(env))
	for key, value := range env {
		all = append(all, key+"="+value)
	}
	if err = lease.Prepare(plan.TokenRelative, plan.Profile); err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	ok = true
	run.proxy = local
	run.env = all
	return run, nil
}

// CLIRun owns the proxy and profile while a foreground native CLI runs.
type CLIRun struct{ run *gatewayRun }

func (r *CLIRun) Environment() []string { return slices.Clone(r.run.env) }
func (r *CLIRun) Close() error          { return r.run.Close() }
func (c *Core) PrepareCLI(ctx context.Context, id string) (*CLIRun, error) {
	target, err := c.Targets.Get(id)
	if err != nil {
		return nil, err
	}
	run, err := c.prepareGateway(ctx, target, targets.TargetKindCLI, "")
	if err != nil || run == nil {
		return nil, err
	}
	return &CLIRun{run: run}, nil
}

func (c *Core) NativeRecovery(id string) (nativeprofile.Status, error) {
	target, err := c.Targets.Get(id)
	if err != nil {
		return nativeprofile.Status{}, err
	}
	if _, a := target.Gateway(targets.TargetKindApp); !a {
		if _, b := target.Gateway(targets.TargetKindCLI); !b {
			return nativeprofile.Status{}, nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nativeprofile.Status{}, err
	}
	return nativeprofile.Inspect(home, id)
}
func (c *Core) RecoverNative(ctx context.Context, id string) (nativeprofile.Status, error) {
	target, err := c.Targets.Get(id)
	if err != nil {
		return nativeprofile.Status{}, err
	}
	if len(target.RunningAppPIDs()) > 0 {
		return nativeprofile.Status{}, errors.New("native_recovery_running: close the native application before restoring its profile")
	}
	if err := ctx.Err(); err != nil {
		return nativeprofile.Status{}, err
	}
	allowed := []string{}
	for _, kind := range []string{targets.TargetKindCLI, targets.TargetKindApp} {
		if plan, ok := target.Gateway(kind); ok {
			allowed = append(allowed, plan.TokenRelative)
		}
	}
	if len(allowed) == 0 {
		return nativeprofile.Status{}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nativeprofile.Status{}, err
	}
	lease, err := nativeprofile.AcquireExclusive(home, id, allowed)
	if err != nil {
		return nativeprofile.Status{}, err
	}
	if err := lease.Close(); err != nil {
		return nativeprofile.Status{}, err
	}
	return nativeprofile.Inspect(home, id)
}
