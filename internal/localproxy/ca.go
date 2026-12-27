// Package proxy provides an authenticated loopback HTTPS gateway.
package proxy

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"github.com/AliyahZombie/SubShare/internal/privatefs"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

type CA struct {
	Certificate *x509.Certificate
	Key         *ecdsa.PrivateKey
	PEM         []byte
	Path        string
	BundlePath  string
}

func readSystemCABundle(dir string) []byte {
	ownCA := filepath.Clean(filepath.Join(dir, "ca.pem"))
	ownBundle := filepath.Clean(filepath.Join(dir, "ca-bundle.pem"))
	const maxSystemBundle = 4 << 20
	if envPath := os.Getenv("SSL_CERT_FILE"); envPath != "" {
		clean := filepath.Clean(envPath)
		if clean != ownCA && clean != ownBundle {
			if f, err := os.Open(clean); err == nil {
				b, readErr := io.ReadAll(io.LimitReader(f, maxSystemBundle+1))
				f.Close()
				if readErr == nil && len(b) > 0 && len(b) <= maxSystemBundle && bytes.Contains(b, []byte("BEGIN CERTIFICATE")) {
					return b
				}
			}
		}
	}
	return platformSystemCABundle(maxSystemBundle)
}

func ensureCABundle(d *privatefs.Dir, dir string, certPEM []byte) (string, error) {
	bundle := certPEM
	if sys := readSystemCABundle(dir); len(sys) > 0 {
		if bytes.Contains(sys, certPEM) {
			bundle = sys
		} else {
			buf := make([]byte, 0, len(sys)+1+len(certPEM))
			buf = append(buf, sys...)
			if sys[len(sys)-1] != '\n' {
				buf = append(buf, '\n')
			}
			buf = append(buf, certPEM...)
			bundle = buf
		}
	}
	const maxBundle = 5 << 20
	if cur, err := d.Read("ca-bundle.pem", maxBundle); err != nil || !bytes.Equal(cur, bundle) {
		if err := d.Write("ca-bundle.pem", bundle); err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, "ca-bundle.pem"), nil
}

func serial() *big.Int {
	n, e := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if e != nil {
		panic("secure random unavailable")
	}
	return n
}
func NewCA(dir string) (*CA, error) { return newCA(dir, time.Now()) }
func newCA(dir string, now time.Time) (*CA, error) {
	d, e := privatefs.Open(dir)
	if e != nil {
		return nil, e
	}
	defer d.Close()
	unlock, e := d.Lock()
	if e != nil {
		return nil, e
	}
	defer unlock()
	certPEM, ce := d.Read("ca.pem", 16384)
	keyPEM, ke := d.Read("ca-key.pem", 16384)
	defer clear(keyPEM)
	if ce != nil && !errors.Is(ce, os.ErrNotExist) {
		return nil, ce
	}
	if ke != nil && !errors.Is(ke, os.ErrNotExist) {
		return nil, ke
	}
	if ce == nil && ke == nil {
		pair, e := tls.X509KeyPair(certPEM, keyPEM)
		if e == nil && len(pair.Certificate) == 1 {
			cert, e := x509.ParseCertificate(pair.Certificate[0])
			key, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
			if e == nil && ok && cert.IsCA && cert.CheckSignatureFrom(cert) == nil && !now.Before(cert.NotBefore) && cert.NotAfter.After(now.Add(30*24*time.Hour)) {
				bundlePath, be := ensureCABundle(d, dir, certPEM)
				if be != nil {
					return nil, be
				}
				return &CA{cert, key, certPEM, filepath.Join(dir, "ca.pem"), bundlePath}, nil
			}
		}
	}
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return nil, e
	}
	template := &x509.Certificate{SerialNumber: serial(), Subject: pkix.Name{CommonName: "SubShare local CA"}, NotBefore: now.Add(-time.Minute), NotAfter: now.AddDate(10, 0, 0), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	der, e := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if e != nil {
		return nil, e
	}
	cert, e := x509.ParseCertificate(der)
	if e != nil {
		return nil, e
	}
	encoded := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	priv, e := x509.MarshalPKCS8PrivateKey(key)
	if e != nil {
		return nil, e
	}
	defer clear(priv)
	// Each replacement is fsynced and atomic. A crash between the key and
	// certificate writes leaves a detectable mismatch, regenerated on next load.
	if e = d.Write("ca-key.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: priv})); e != nil {
		return nil, e
	}
	if e = d.Write("ca.pem", encoded); e != nil {
		return nil, e
	}
	bundlePath, e := ensureCABundle(d, dir, encoded)
	if e != nil {
		return nil, e
	}
	return &CA{cert, key, encoded, filepath.Join(dir, "ca.pem"), bundlePath}, nil
}
func (c *CA) Leaf(host string) (tls.Certificate, error) {
	if !hostname(host) {
		return tls.Certificate{}, fmt.Errorf("invalid_certificate_host: cannot mint local MITM leaf certificate for invalid hostname %q", host)
	}
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return tls.Certificate{}, e
	}
	t := &x509.Certificate{SerialNumber: serial(), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host}, NotBefore: time.Now().Add(-time.Minute), NotAfter: c.Certificate.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	der, e := x509.CreateCertificate(rand.Reader, t, c.Certificate, &key.PublicKey, c.Key)
	if e != nil {
		return tls.Certificate{}, e
	}
	return tls.Certificate{Certificate: [][]byte{der, c.Certificate.Raw}, PrivateKey: key, Leaf: t}, nil
}
