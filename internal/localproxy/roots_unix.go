//go:build !windows

package proxy

import (
	"bytes"
	"io"
	"os"
)

var systemCABundlePaths = []string{
	"/etc/ssl/certs/ca-certificates.crt",                // Debian/Ubuntu/Gentoo
	"/etc/pki/tls/certs/ca-bundle.crt",                  // Fedora/RHEL 6
	"/etc/ssl/ca-bundle.pem",                            // OpenSUSE
	"/etc/pki/tls/cacert.pem",                           // OpenELEC
	"/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem", // CentOS/RHEL 7+
	"/etc/ssl/cert.pem",                                 // Alpine / macOS
}

func platformSystemCABundle(maxBytes int64) []byte {
	for _, p := range systemCABundlePaths {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		b, readErr := io.ReadAll(io.LimitReader(f, maxBytes+1))
		f.Close()
		if readErr == nil && len(b) > 0 && int64(len(b)) <= maxBytes && bytes.Contains(b, []byte("BEGIN CERTIFICATE")) {
			return b
		}
	}
	return nil
}
