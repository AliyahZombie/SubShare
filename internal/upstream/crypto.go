// Package upstream owns server-only encrypted account material and egress.
package upstream

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
)

var ErrSecret = errors.New("credential_secret_unavailable")
var keyIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

type Keyring struct {
	Active string            `json:"active"`
	Keys   map[string][]byte `json:"keys"`
}

func LoadKeyring(path string) (*Keyring, error) {
	if path == "" {
		return nil, fmt.Errorf("%w: credential keyring file path is empty (set SUBSHARE_CREDENTIAL_KEY_FILE)", ErrSecret)
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, fmt.Errorf("%w: open credential keyring %q failed: %v", ErrSecret, path, e)
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return nil, fmt.Errorf("%w: stat credential keyring %q failed: %v", ErrSecret, path, e)
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: credential keyring %q must be a regular file (mode=%s)", ErrSecret, path, st.Mode())
	}
	if st.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("%w: credential keyring %q has insecure permissions %04o (expected 0600 or 0400)", ErrSecret, path, st.Mode().Perm())
	}
	if st.Size() > 16384 {
		return nil, fmt.Errorf("%w: credential keyring %q size %d exceeds 16384-byte limit", ErrSecret, path, st.Size())
	}
	var k Keyring
	d := json.NewDecoder(f)
	d.DisallowUnknownFields()
	if e = d.Decode(&k); e != nil {
		return nil, fmt.Errorf("%w: decode credential keyring JSON %q failed: %v", ErrSecret, path, e)
	}
	if e = k.Validate(); e != nil {
		return nil, fmt.Errorf("%w: credential keyring %q failed validation: %v", ErrSecret, path, e)
	}
	if d.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("%w: credential keyring %q contains unexpected trailing JSON data", ErrSecret, path)
	}
	return &k, nil
}
func (k *Keyring) Validate() error {
	if k == nil {
		return fmt.Errorf("%w: keyring is nil", ErrSecret)
	}
	if !keyIDRe.MatchString(k.Active) || len(k.Keys[k.Active]) != 32 {
		return fmt.Errorf("%w: keyring active key id %q is invalid or not a 32-byte AES-256 key", ErrSecret, k.Active)
	}
	for id, v := range k.Keys {
		if !keyIDRe.MatchString(id) || len(v) != 32 {
			return fmt.Errorf("%w: keyring entry %q has invalid key id or non-32-byte key length (%d)", ErrSecret, id, len(v))
		}
	}
	return nil
}
func (k Keyring) String() string   { return "[keyring redacted]" }
func (k Keyring) GoString() string { return "[keyring redacted]" }
func aad(id, key string, v int64) []byte {
	return []byte(fmt.Sprintf("subshare:credential:%s:key:%s:version:%d:envelope:1", id, key, v))
}
func (k *Keyring) Seal(id string, v int64, s Secret) (string, string, error) {
	if e := k.Validate(); e != nil {
		return "", "", e
	}
	b, e := json.Marshal(s)
	if e != nil {
		return "", "", fmt.Errorf("%w: marshal credential secret envelope for %s v%d failed", ErrSecret, id, v)
	}
	defer clear(b)
	block, _ := aes.NewCipher(k.Keys[k.Active])
	g, _ := cipher.NewGCM(block)
	nonce := make([]byte, g.NonceSize())
	if _, e = rand.Read(nonce); e != nil {
		return "", "", fmt.Errorf("%w: generate AES-GCM nonce for credential %s v%d failed: %v", ErrSecret, id, v, e)
	}
	out := g.Seal(nonce, nonce, b, aad(id, k.Active, v))
	return k.Active, base64.StdEncoding.EncodeToString(out), nil
}
func (k *Keyring) Open(id, key string, v int64, encrypted string) (Secret, error) {
	var s Secret
	if k == nil || len(k.Keys[key]) != 32 {
		return s, fmt.Errorf("%w: decryption key id %q not loaded in keyring for credential %s v%d", ErrSecret, key, id, v)
	}
	b, e := base64.StdEncoding.DecodeString(encrypted)
	if e != nil {
		return s, fmt.Errorf("%w: base64 decode ciphertext for credential %s v%d failed", ErrSecret, id, v)
	}
	block, _ := aes.NewCipher(k.Keys[key])
	g, _ := cipher.NewGCM(block)
	if len(b) < g.NonceSize()+g.Overhead() {
		return s, fmt.Errorf("%w: ciphertext too short (%d bytes) for credential %s v%d", ErrSecret, len(b), id, v)
	}
	plain, e := g.Open(nil, b[:g.NonceSize()], b[g.NonceSize():], aad(id, key, v))
	if e != nil {
		return s, fmt.Errorf("%w: AES-GCM authentication failed for credential %s v%d with key %q", ErrSecret, id, v, key)
	}
	defer clear(plain)
	if json.Unmarshal(plain, &s) != nil {
		return s, fmt.Errorf("%w: decrypted secret JSON for credential %s v%d is malformed", ErrSecret, id, v)
	}
	return s, nil
}
