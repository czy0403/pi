package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type tlsManager struct {
	externalDir string
	caCert      *x509.Certificate
	caKey       *ecdsa.PrivateKey
	caDER       []byte
	caPEM       []byte

	mu     sync.Mutex
	leaves map[string]*tls.Certificate
}

func newTLSManager(stateDir, externalDir string) (*tlsManager, error) {
	m := &tlsManager{
		externalDir: externalDir,
		leaves:      make(map[string]*tls.Certificate),
	}
	if externalDir != "" {
		return m, nil
	}
	if stateDir == "" {
		// In-memory ephemeral CA for unit tests without stateDir.
		if err := m.generateCA(); err != nil {
			return nil, err
		}
		return m, nil
	}
	tlsDir := filepath.Join(stateDir, "tls")
	if err := os.MkdirAll(tlsDir, 0700); err != nil {
		return nil, fmt.Errorf("mkdir tls dir: %w", err)
	}
	certPath := filepath.Join(tlsDir, "ca.crt")
	keyPath := filepath.Join(tlsDir, "ca.key")
	if err := m.loadCA(certPath, keyPath); err == nil {
		return m, nil
	}
	if err := m.generateCA(); err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(m.caKey)
	if err != nil {
		return nil, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := atomicWriteFile(keyPath, keyPEM, 0600); err != nil {
		return nil, err
	}
	if err := atomicWriteFile(certPath, m.caPEM, 0644); err != nil {
		return nil, err
	}
	return m, nil
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

func (m *tlsManager) generateCA() error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	now := time.Now()
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName:   "Vi Roam Local Workspace CA",
			Organization: []string{"Vi Roam"},
		},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(10 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		return err
	}
	m.caCert = parsed
	m.caKey = key
	m.caDER = der
	m.caPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return nil
}

func (m *tlsManager) loadCA(certPath, keyPath string) error {
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return err
	}
	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return err
	}
	cb, _ := pem.Decode(certPEM)
	kb, _ := pem.Decode(keyPEM)
	if cb == nil || kb == nil {
		return fmt.Errorf("invalid CA PEM")
	}
	cert, err := x509.ParseCertificate(cb.Bytes)
	if err != nil || !cert.IsCA || time.Now().Add(30*24*time.Hour).After(cert.NotAfter) {
		return fmt.Errorf("invalid or expiring CA")
	}
	key, err := x509.ParseECPrivateKey(kb.Bytes)
	if err != nil {
		return err
	}
	m.caCert = cert
	m.caKey = key
	m.caDER = cb.Bytes
	m.caPEM = certPEM
	return nil
}

func (m *tlsManager) caCertPEM() []byte {
	if m == nil {
		return nil
	}
	return m.caPEM
}

func (m *tlsManager) getCertificate(allowed func(dnsName string) bool) func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
		sni := strings.ToLower(strings.TrimSpace(hello.ServerName))
		if sni == "" || net.ParseIP(sni) != nil || !allowed(sni) {
			return nil, fmt.Errorf("unexpected workspace SNI")
		}
		if m.externalDir != "" {
			pair, err := tls.LoadX509KeyPair(filepath.Join(m.externalDir, "tls.crt"), filepath.Join(m.externalDir, "tls.key"))
			if err != nil {
				return nil, err
			}
			leaf, err := x509.ParseCertificate(pair.Certificate[0])
			now := time.Now()
			if err != nil || leaf.VerifyHostname(sni) != nil || now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
				return nil, fmt.Errorf("invalid workspace certificate")
			}
			return &pair, nil
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		now := time.Now()
		if cached := m.leaves[sni]; cached != nil && cached.Leaf != nil && now.Add(24*time.Hour).Before(cached.Leaf.NotAfter) {
			return cached, nil
		}
		leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, err
		}
		serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
		if err != nil {
			return nil, err
		}
		tmpl := &x509.Certificate{
			SerialNumber: serial,
			Subject:      pkix.Name{CommonName: sni},
			DNSNames:     []string{sni},
			NotBefore:    now.Add(-5 * time.Minute),
			NotAfter:     now.Add(7 * 24 * time.Hour),
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			KeyUsage:     x509.KeyUsageDigitalSignature,
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, m.caCert, &leafKey.PublicKey, m.caKey)
		if err != nil {
			return nil, err
		}
		parsed, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, err
		}
		cert := &tls.Certificate{
			Certificate: [][]byte{der, m.caDER},
			PrivateKey:  leafKey,
			Leaf:        parsed,
		}
		m.leaves[sni] = cert
		return cert, nil
	}
}
