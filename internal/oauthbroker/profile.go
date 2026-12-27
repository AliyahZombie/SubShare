// Package oauthbroker delegates authentication and renewal to the installed CLI.
// It never implements OAuth authorization-code or refresh-token exchange.
package oauthbroker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/provider"
	"io"
	"strings"
	"time"
)

var ErrProfile = errors.New("invalid_native_token_profile")
var ErrReauth = errors.New("reauth_required")

type Profile struct {
	Token struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		Type    string `json:"token_type"`
		Expiry  string `json:"expiry"`
		Expires int64  `json:"expires_in"`
	} `json:"token"`
	Method string `json:"auth_method"`
	Email  string `json:"id_token_email"`
}

func (Profile) String() string   { return "[native profile redacted]" }
func (Profile) GoString() string { return "[native profile redacted]" }
func ValidateProfile(raw []byte) (Profile, error) {
	var p Profile
	if len(raw) > 65536 {
		return p, fmt.Errorf("%w: native token profile size %d exceeds 65536-byte limit", ErrProfile, len(raw))
	}
	if err := provider.ValidateJSON(raw); err != nil {
		return p, fmt.Errorf("%w: native token profile failed strict JSON validation: %v", ErrProfile, err)
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return p, fmt.Errorf("%w: native token profile JSON schema decode failed: %v", ErrProfile, err)
	}
	if d.Decode(new(any)) != io.EOF {
		return p, fmt.Errorf("%w: native token profile contains unexpected trailing JSON tokens", ErrProfile)
	}
	if p.Method != "consumer" || p.Token.Type != "Bearer" {
		return p, fmt.Errorf("%w: native token profile requires auth_method=\"consumer\" and token_type=\"Bearer\" (got %q/%q)", ErrProfile, p.Method, p.Token.Type)
	}
	if p.Email == "" || len(p.Email) > 254 || strings.ContainsAny(p.Email, "\r\n\x00") {
		return p, fmt.Errorf("%w: native token profile id_token_email is missing or violates length/character rules", ErrProfile)
	}
	for _, s := range []string{p.Token.Access, p.Token.Refresh} {
		if len(s) < 1 || len(s) > 16384 || strings.ContainsAny(s, "\r\n\t \x00") {
			return p, fmt.Errorf("%w: native token profile access_token or refresh_token is empty, oversized, or contains whitespace", ErrProfile)
		}
	}
	if _, e := time.Parse(time.RFC3339Nano, p.Token.Expiry); e != nil || p.Token.Expires < 0 || p.Token.Expires > 86400 {
		return p, fmt.Errorf("%w: native token profile expiry (%q) or expires_in (%d) is invalid", ErrProfile, p.Token.Expiry, p.Token.Expires)
	}
	return p, nil
}
func (p Profile) Expiry() time.Time { t, _ := time.Parse(time.RFC3339Nano, p.Token.Expiry); return t }
