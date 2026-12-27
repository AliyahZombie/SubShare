// Package web serves the embedded React console and its cookie-authenticated endpoints.
package web

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/AliyahZombie/SubShare/internal/apierr"
	"github.com/AliyahZombie/SubShare/internal/auth"
	"github.com/AliyahZombie/SubShare/internal/httpapi"
	"github.com/AliyahZombie/SubShare/internal/oauthbroker"
)

type UI struct {
	api   *httpapi.API
	oauth *oauthbroker.WebLoginManager
}

func New(a *httpapi.API) *UI {
	u := &UI{api: a}
	if a.Credentials != nil {
		u.oauth = &oauthbroker.WebLoginManager{Importer: &oauthbroker.Importer{Repo: a.Credentials}, NativePath: os.Getenv("SUBSHARE_AGY"), Base: os.Getenv("SUBSHARE_OAUTH_STATE_DIR")}
		if err := u.oauth.Prepare(context.Background()); err != nil {
			u.oauth = nil
		}
	}
	return u
}
func (u *UI) Close() {
	if u.oauth != nil {
		u.oauth.Close()
	}
}
func (u *UI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/" && r.Method == http.MethodGet:
		http.Redirect(w, r, "/ui/", http.StatusFound)
	case strings.HasPrefix(r.URL.Path, "/ui/api/"):
		u.serveJSON(w, r)

	case (r.URL.Path == "/ui" || r.URL.Path == "/ui/" || r.URL.Path == "/ui/index.html" || r.URL.Path == "/ui/favicon.svg" || strings.HasPrefix(r.URL.Path, "/ui/assets/")) && r.Method == http.MethodGet:
		u.serveSPA(w, r)
	default:
		http.NotFound(w, r)
	}
}
func (u *UI) principal(w http.ResponseWriter, r *http.Request) (auth.Principal, string, bool) {
	token := cookie(r, "ss_access")
	if token == "" {
		return auth.Principal{}, "", false
	}
	p, e := u.api.Auth.Authenticate(r.Context(), token, "cookie")
	if e != nil {
		return p, "", false
	}
	return p, cookie(r, "ss_csrf"), true
}
func cookie(r *http.Request, n string) string {
	c, e := r.Cookie(n)
	if e != nil {
		return ""
	}
	return c.Value
}
func (u *UI) csrf(w http.ResponseWriter, r *http.Request, p auth.Principal, csrf string) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if r.Header.Get("Origin") != u.api.Options.Origin || r.ParseForm() != nil || r.Form.Get("csrf") != csrf || !auth.CSRFMatches(csrf, p.CSRFHash) {
		apierr.Write(w, r, 403, apierr.Error{
			Code:    "csrf_rejected",
			Message: fmt.Sprintf("web form CSRF/Origin validation failed on %s %s (origin=%q)", r.Method, r.URL.Path, r.Header.Get("Origin")),
			Source:  "web.form_csrf",
		})
		return false
	}
	return true
}
