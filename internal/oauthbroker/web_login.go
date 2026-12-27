package oauthbroker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/AliyahZombie/SubShare/internal/native"
	"github.com/AliyahZombie/SubShare/internal/privatefs"
	"github.com/AliyahZombie/SubShare/internal/store"
	"github.com/AliyahZombie/SubShare/internal/upstream"
	"github.com/creack/pty"
)

// WebLoginManager keeps short-lived interactive state only in memory. The
// authorization URL and submitted code are deliberately never persisted.
type WebLoginManager struct {
	Importer          *Importer
	NativePath, Base  string
	Timeout           time.Duration
	proxyFn           nativeProxyFunc
	mu                sync.Mutex
	jobs              map[string]*WebLoginJob
	wg                sync.WaitGroup
	maintenanceCancel context.CancelFunc
}

type WebLoginJob struct {
	ID, Owner, Session, Alias, Group, Egress string
	CredentialID                             string
	State, URL                               string
	Created, Expires                         int64
	mu                                       sync.Mutex
	input                                    *os.File
	cancel                                   context.CancelFunc
	codeSubmitted                            bool
	Store                                    *store.Store
}

var authorizationURL = regexp.MustCompile(`https://[^\s<>"']+`)
var ansiSequence = regexp.MustCompile("\\x1b\\[[0-?]*[ -/]*[@-~]")

func (m *WebLoginManager) Start(ctx context.Context, owner, session string, o ImportOptions) (*WebLoginJob, error) {
	if m.Importer == nil || m.Importer.Repo == nil || owner == "" || session == "" {
		return nil, fmt.Errorf("oauth_unavailable: web OAuth manager lacks configured importer/repository or owner/session context")
	}
	o.Actor = owner
	credID := strings.TrimSpace(o.CredentialID)
	if credID == "" {
		credID = store.ID()
	}
	o.CredentialID = credID
	if err := m.Importer.checkWebLogin(ctx, o); err != nil {
		return nil, err
	}
	timeout := m.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	jobCtx, cancel := context.WithTimeout(context.Background(), timeout)
	job := &WebLoginJob{ID: store.ID(), Owner: owner, Session: session, Alias: o.Alias, Group: o.Group, Egress: o.Egress, CredentialID: credID, State: "starting", Created: time.Now().Unix(), Expires: time.Now().Add(timeout + 10*time.Minute).Unix(), cancel: cancel, Store: m.Importer.Repo.Store}
	if err := m.Importer.Repo.Store.Write(ctx, func(tx *store.Tx) error {
		_, e := tx.Exec(ctx, "INSERT INTO oauth_login_jobs(id,owner_id,session_id,alias_name,billing_group_id,egress_mode,state,created_at,expires_at) VALUES(?,?,?,?,?,?,?,?,?)", job.ID, owner, session, job.Alias, job.Group, job.Egress, job.State, job.Created, job.Expires)
		return e
	}); err != nil {
		cancel()
		return nil, fmt.Errorf("oauth_unavailable: failed persisting web OAuth job %s: %w", job.ID, err)
	}
	m.mu.Lock()
	if m.jobs == nil {
		m.jobs = map[string]*WebLoginJob{}
	}
	for id, old := range m.jobs {
		if time.Now().Unix() >= old.Expires {
			old.Cancel(old.Owner, old.Session)
			delete(m.jobs, id)
		}
	}
	m.jobs[job.ID] = job
	m.wg.Add(1)
	m.mu.Unlock()
	go func() { defer m.wg.Done(); m.run(jobCtx, job, o) }()
	return job, nil
}

func (m *WebLoginManager) Get(id, owner, session string) (*WebLoginJob, bool) {
	m.mu.Lock()
	job := m.jobs[id]
	m.mu.Unlock()
	if job == nil && m.Importer != nil && m.Importer.Repo != nil {
		var persisted WebLoginJob
		if err := m.Importer.Repo.Store.QueryRow(context.Background(), "SELECT id,owner_id,session_id,alias_name,billing_group_id,egress_mode,state,created_at,expires_at FROM oauth_login_jobs WHERE id=? AND owner_id=? AND session_id=?", id, owner, session).Scan(&persisted.ID, &persisted.Owner, &persisted.Session, &persisted.Alias, &persisted.Group, &persisted.Egress, &persisted.State, &persisted.Created, &persisted.Expires); err == nil {
			job = &persisted
		}
	}
	if job == nil || job.Owner != owner || job.Session != session || time.Now().Unix() >= job.Expires {
		return nil, false
	}
	return job, true
}
func (j *WebLoginJob) SubmitCode(code, owner, session string) error {
	if j.Owner != owner || j.Session != session {
		return fmt.Errorf("oauth_job_not_found: OAuth job %s does not belong to current user session for code submission", j.ID)
	}
	code = strings.TrimSpace(code)
	if len(code) < 4 || len(code) > 4096 || strings.ContainsAny(code, "\r\n\x00") {
		return fmt.Errorf("invalid_code: submitted OAuth authorization code must be 4-4096 chars without CR/LF/NUL")
	}
	j.mu.Lock()
	if j.codeSubmitted {
		j.mu.Unlock()
		return nil
	}
	if j.State != "awaiting_code" || j.input == nil {
		state := j.State
		j.mu.Unlock()
		return fmt.Errorf("job_not_waiting: OAuth job %s is in state %q (expected awaiting_code with active PTY)", j.ID, state)
	}
	if err := store.UpdateOAuthJobCode(context.Background(), j.Store, j.ID); err != nil {
		j.mu.Unlock()
		return fmt.Errorf("job_not_waiting: persisting code submission for OAuth job %s failed: %w", j.ID, err)
	}
	j.codeSubmitted = true
	j.State = "code_submitted"
	input := j.input
	j.mu.Unlock()
	_, err := io.WriteString(input, code+"\n")
	return err
}
func (j *WebLoginJob) Cancel(owner, session string) error {
	if j.Owner != owner || j.Session != session {
		return fmt.Errorf("oauth_job_not_found: OAuth job %s does not belong to current user session for cancellation", j.ID)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.State == "complete" || j.State == "failed" || j.State == "cancelled" || j.State == "timed_out" {
		return nil
	}
	j.State = "cancelled"
	if j.Store != nil {
		_ = store.SetOAuthJobState(context.Background(), j.Store, j.ID, "cancelled")
	}
	if j.input != nil {
		j.input.Close()
		j.input = nil
	}
	if j.cancel != nil {
		j.cancel()
	}
	return nil
}
func (j *WebLoginJob) Snapshot() (string, string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.State, j.URL
}

func (m *WebLoginManager) Recover(ctx context.Context) error {
	if m.Importer == nil || m.Importer.Repo == nil {
		return nil
	}
	return store.RecoverOAuthJobs(ctx, m.Importer.Repo.Store)
}

func (m *WebLoginManager) Prepare(ctx context.Context) error {
	if m.Importer == nil || m.Importer.Repo == nil {
		return fmt.Errorf("oauth_prepare_unavailable: web OAuth Prepare called without initialized importer/repository")
	}
	if m.Base == "" {
		hash := sha256.Sum256([]byte(m.Importer.Repo.Store.DSN))
		m.Base = filepath.Join(os.TempDir(), "subshare-oauth-"+hex.EncodeToString(hash[:12]))
	}
	dir, err := privatefs.Open(m.Base)
	if err != nil {
		return fmt.Errorf("oauth_prepare_unavailable: failed opening private OAuth state directory %q: %w", m.Base, err)
	}
	defer dir.Close()
	root, err := dir.Root.Open(".")
	if err != nil {
		return fmt.Errorf("oauth_prepare_unavailable: failed opening root handle for OAuth state directory %q: %w", m.Base, err)
	}
	entries, err := root.ReadDir(-1)
	_ = root.Close()
	if err != nil {
		return fmt.Errorf("oauth_prepare_unavailable: failed listing OAuth state directory %q: %w", m.Base, err)
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "subshare-native-") {
			continue
		}
		info, e := entry.Info()
		if e == nil && time.Since(info.ModTime()) > 20*time.Minute {
			_ = dir.Root.RemoveAll(entry.Name())
		}
	}
	if err = m.Recover(ctx); err != nil {
		return err
	}
	cleanupCtx, cancel := context.WithCancel(context.Background())
	m.maintenanceCancel = cancel
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-cleanupCtx.Done():
				return
			case <-ticker.C:
				m.cleanupStaleHomes()
			}
		}
	}()
	return nil
}

func (m *WebLoginManager) cleanupStaleHomes() {
	dir, err := privatefs.Open(m.Base)
	if err != nil {
		return
	}
	defer dir.Close()
	root, err := dir.Root.Open(".")
	if err != nil {
		return
	}
	entries, err := root.ReadDir(-1)
	_ = root.Close()
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "subshare-native-") {
			continue
		}
		info, e := entry.Info()
		if e == nil && time.Since(info.ModTime()) > 20*time.Minute {
			_ = dir.Root.RemoveAll(entry.Name())
		}
	}
}
func (m *WebLoginManager) Close() {
	if m.maintenanceCancel != nil {
		m.maintenanceCancel()
	}
	m.mu.Lock()
	for _, job := range m.jobs {
		_ = job.Cancel(job.Owner, job.Session)
	}
	m.mu.Unlock()
	m.wg.Wait()
}

type urlWriter struct {
	job *WebLoginJob
	mu  sync.Mutex
	buf string
}

func (w *urlWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.job.mu.Lock()
	urlFound := w.job.URL != ""
	w.job.mu.Unlock()
	if urlFound {
		return len(p), nil
	}
	w.buf += ansiSequence.ReplaceAllString(string(p), "")
	if len(w.buf) > 8192 {
		w.buf = w.buf[len(w.buf)-8192:]
	}
	for _, raw := range authorizationURL.FindAllString(w.buf, -1) {
		raw = strings.TrimRight(raw, ".,)]}")
		u, err := url.Parse(raw)
		if err == nil && u.Scheme == "https" && u.Hostname() == "accounts.google.com" {
			w.job.mu.Lock()
			if w.job.URL == "" && w.job.State != "cancelled" {
				w.job.URL = raw
				w.job.State = "awaiting_code"
				if w.job.Store != nil {
					_ = store.SetOAuthJobState(context.Background(), w.job.Store, w.job.ID, "awaiting_code")
				}
				w.buf = ""
			}
			w.job.mu.Unlock()
			break
		}
	}
	return len(p), nil
}

func (m *WebLoginManager) run(ctx context.Context, job *WebLoginJob, o ImportOptions) {
	watchDone := make(chan struct{})
	go func() { defer close(watchDone); m.watchSession(ctx, job) }()
	defer func() { job.cancel(); <-watchDone }()
	finish := func(state string) {
		job.mu.Lock()
		if job.State != "cancelled" {
			job.State = state
		}
		job.mu.Unlock()
		if job.Store != nil {
			_ = store.SetOAuthJobState(context.Background(), job.Store, job.ID, state)
		}
	}
	path, err := native.Resolve(m.NativePath)
	if err != nil {
		finish("failed")
		return
	}
	h, err := native.New(native.Options{Base: m.Base})
	if err != nil {
		finish("failed")
		return
	}
	defer h.Close()
	if native.CheckVersion(ctx, path, h) != nil {
		finish("failed")
		return
	}
	credID := strings.TrimSpace(o.CredentialID)
	if credID == "" {
		credID = store.ID()
		o.CredentialID = credID
	}
	cred := upstream.Credential{ID: credID, Version: 1, Provider: "agy", Status: "active", EgressMode: o.Egress, MaxConcurrency: 1}
	factory := upstream.NewFactory()
	defer factory.Close()
	proxyFn := m.proxyFn
	if proxyFn == nil {
		proxyFn = nativeProxy
	}
	proxy, ca, err := proxyFn(h.Path, factory, cred, upstream.Secret{ProxyURL: o.ProxyURL})
	if err != nil {
		finish("failed")
		return
	}
	defer proxy.Close()
	network, err := native.New(native.Options{Base: h.Path, Proxy: proxy.URL(), CA: ca})
	if err != nil {
		finish("failed")
		return
	}
	defer network.Close()
	cmd := exec.CommandContext(ctx, path, "login", "--no-browser")
	cmd.Env = append([]string(nil), network.Env...)
	if !hasEnv(cmd.Env, "TERM") {
		cmd.Env = append(cmd.Env, "TERM=xterm-256color")
	}
	cmd.Dir = network.Path + "/workspace"
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	master, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: 80})
	if err != nil {
		finish("failed")
		return
	}
	job.mu.Lock()
	if job.State == "cancelled" {
		job.mu.Unlock()
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = master.Close()
		_ = cmd.Wait()
		return
	}
	job.input = master
	job.mu.Unlock()
	out := &urlWriter{job: job}
	outputDone := make(chan struct{})
	go func() { _, _ = io.Copy(out, master); close(outputDone) }()
	runErr := cmd.Wait()
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = master.Close()
	<-outputDone
	job.mu.Lock()
	job.input = nil
	cancelled := job.State == "cancelled"
	job.mu.Unlock()
	if cancelled {
		return
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		finish("timed_out")
		return
	}
	if runErr != nil || ctx.Err() != nil {
		finish("failed")
		return
	}
	if !m.sessionActive(context.Background(), job) {
		_ = job.Cancel(job.Owner, job.Session)
		return
	}
	raw, err := network.ReadProfile()
	if err != nil {
		finish("failed")
		return
	}
	defer clear(raw)
	if _, err = m.Importer.ImportProfileBytes(context.WithoutCancel(ctx), o, raw); err != nil {
		finish("failed")
		return
	}
	finish("complete")
}

func hasEnv(env []string, key string) bool {
	for _, entry := range env {
		if strings.HasPrefix(entry, key+"=") {
			return true
		}
	}
	return false
}

func (m *WebLoginManager) watchSession(ctx context.Context, job *WebLoginJob) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !m.sessionActive(ctx, job) {
				_ = job.Cancel(job.Owner, job.Session)
				return
			}
		}
	}
}

func (m *WebLoginManager) sessionActive(ctx context.Context, job *WebLoginJob) bool {
	var n int
	err := m.Importer.Repo.Store.QueryRow(ctx, "SELECT count(*) FROM sessions s JOIN users u ON u.id=s.user_id WHERE s.id=? AND s.user_id=? AND s.revoked_at IS NULL AND s.access_expires_at>? AND u.role='root' AND u.disabled=0", job.Session, job.Owner, time.Now().Unix()).Scan(&n)
	return err == nil && n == 1
}
