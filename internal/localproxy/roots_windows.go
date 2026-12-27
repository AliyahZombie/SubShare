//go:build windows

package proxy

import (
	"bytes"
	"encoding/pem"
	"syscall"
	"unsafe"
)

// platformSystemCABundle exports trusted root certificates from the Windows ROOT
// system store into PEM format so ca-bundle.pem preserves public HTTPS trust alongside
// the SubShare local CA without requiring OpenSSL or external tools.
func platformSystemCABundle(maxBytes int64) []byte {
	storeName, err := syscall.UTF16PtrFromString("ROOT")
	if err != nil {
		return nil
	}
	store, err := syscall.CertOpenSystemStore(0, storeName)
	if err != nil {
		return nil
	}
	defer syscall.CertCloseStore(store, 0)

	var buf bytes.Buffer
	var cert *syscall.CertContext
	for {
		cert, err = syscall.CertEnumCertificatesInStore(store, cert)
		if err != nil || cert == nil {
			break
		}
		if cert.Length == 0 || cert.EncodedCert == nil {
			continue
		}
		der := unsafe.Slice(cert.EncodedCert, cert.Length)
		block := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		if int64(buf.Len()+len(block)) > maxBytes {
			break
		}
		buf.Write(block)
	}
	if buf.Len() == 0 {
		return nil
	}
	return buf.Bytes()
}
