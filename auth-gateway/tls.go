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
	"log"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// CertReloader loads an X.509 certificate/key pair from disk and hot-reloads it
// whenever either file's mtime or size changes.
type CertReloader struct {
	certPath string
	keyPath  string
	logger   *log.Logger

	mu          sync.RWMutex
	cert        *tls.Certificate
	certModTime time.Time
	certSize    int64
	keyModTime  time.Time
	keySize     int64
}

// ResolveOrCreateTLS resolves the TLS certificate/key pair in priority order:
// 1) Explicit SELKIES_HTTPS_CERT + SELKIES_HTTPS_KEY
// 2) Existing ${XDG_STATE_HOME:-$HOME/.local/state}/selkies/selkies.{pem,key}
// 3) Auto-generated self-signed ECDSA P-256 cert in state dir (fallback: ${XDG_RUNTIME_DIR}/gateway-tls/)
func ResolveOrCreateTLS(cfg *Config, logger *log.Logger) (*CertReloader, error) {
	if logger == nil {
		logger = log.Default()
	}

	// 1. Explicit cert & key
	if cfg.HTTPSCert != "" && cfg.HTTPSKey != "" {
		return NewCertReloader(cfg.HTTPSCert, cfg.HTTPSKey, logger)
	}

	// 2. Existing Selkies state cert & key
	stateDir := filepath.Join(cfg.StateHome, "selkies")
	stateCert := filepath.Join(stateDir, "selkies.pem")
	stateKey := filepath.Join(stateDir, "selkies.key")
	if fileExists(stateCert) && fileExists(stateKey) {
		if reloader, err := NewCertReloader(stateCert, stateKey, logger); err == nil {
			return reloader, nil
		} else {
			logger.Printf("auth-gateway: existing state TLS cert unusable (%v); generating self-signed certificate", err)
		}
	}

	// 3. Generate self-signed cert in state dir; fall back to runtime dir if unwritable.
	if err := generateSelfSignedCert(stateCert, stateKey); err == nil {
		return NewCertReloader(stateCert, stateKey, logger)
	} else {
		logger.Printf("auth-gateway: state TLS dir unavailable (%v); falling back to runtime TLS dir", err)
	}

	runtimeDir := filepath.Join(cfg.RuntimeDir, "gateway-tls")
	runtimeCert := filepath.Join(runtimeDir, "selkies.pem")
	runtimeKey := filepath.Join(runtimeDir, "selkies.key")
	if err := generateSelfSignedCert(runtimeCert, runtimeKey); err != nil {
		return nil, fmt.Errorf("failed to generate self-signed TLS certificate in fallback dir: %w", err)
	}
	return NewCertReloader(runtimeCert, runtimeKey, logger)
}

// NewCertReloader loads the initial certificate pair and returns a hot-reloading CertReloader.
func NewCertReloader(certPath, keyPath string, logger *log.Logger) (*CertReloader, error) {
	if logger == nil {
		logger = log.Default()
	}
	r := &CertReloader{
		certPath: certPath,
		keyPath:  keyPath,
		logger:   logger,
	}
	if err := r.reload(true); err != nil {
		return nil, err
	}
	return r, nil
}

// CertPaths returns the active certificate and private key file paths.
func (r *CertReloader) CertPaths() (string, string) {
	return r.certPath, r.keyPath
}

// TLSConfig builds a tls.Config wired to GetCertificate for automatic mtime hot-reloading.
func (r *CertReloader) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion:     tls.VersionTLS12,
		GetCertificate: r.GetCertificate,
	}
}

// GetCertificate implements tls.Config.GetCertificate with mtime-based hot reload.
func (r *CertReloader) GetCertificate(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
	certStat, cerr := os.Stat(r.certPath)
	keyStat, kerr := os.Stat(r.keyPath)
	if cerr != nil || kerr != nil {
		r.mu.RLock()
		cached := r.cert
		r.mu.RUnlock()
		if cached != nil {
			return cached, nil
		}
		if cerr != nil {
			return nil, cerr
		}
		return nil, kerr
	}

	r.mu.RLock()
	unchanged := r.cert != nil &&
		certStat.ModTime().Equal(r.certModTime) &&
		certStat.Size() == r.certSize &&
		keyStat.ModTime().Equal(r.keyModTime) &&
		keyStat.Size() == r.keySize
	cached := r.cert
	r.mu.RUnlock()

	if unchanged {
		return cached, nil
	}

	if err := r.reload(false); err != nil {
		r.logger.Printf("auth-gateway: TLS certificate hot-reload failed for %s: %v (keeping previous cert)", r.certPath, err)
		r.mu.RLock()
		fallback := r.cert
		r.mu.RUnlock()
		if fallback != nil {
			return fallback, nil
		}
		return nil, err
	}

	r.mu.RLock()
	updated := r.cert
	r.mu.RUnlock()
	return updated, nil
}

func (r *CertReloader) reload(initial bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	certStat, err := os.Stat(r.certPath)
	if err != nil {
		return fmt.Errorf("stat TLS cert %s: %w", r.certPath, err)
	}
	keyStat, err := os.Stat(r.keyPath)
	if err != nil {
		return fmt.Errorf("stat TLS key %s: %w", r.keyPath, err)
	}

	if !initial && r.cert != nil &&
		certStat.ModTime().Equal(r.certModTime) &&
		certStat.Size() == r.certSize &&
		keyStat.ModTime().Equal(r.keyModTime) &&
		keyStat.Size() == r.keySize {
		return nil
	}

	pair, err := tls.LoadX509KeyPair(r.certPath, r.keyPath)
	if err != nil {
		return fmt.Errorf("load TLS keypair: %w", err)
	}
	if len(pair.Certificate) > 0 {
		if leaf, perr := x509.ParseCertificate(pair.Certificate[0]); perr == nil {
			pair.Leaf = leaf
		}
	}

	r.cert = &pair
	r.certModTime = certStat.ModTime()
	r.certSize = certStat.Size()
	r.keyModTime = keyStat.ModTime()
	r.keySize = keyStat.Size()
	if !initial {
		r.logger.Printf("auth-gateway: reloaded TLS certificate from %s", r.certPath)
	}
	return nil
}

func generateSelfSignedCert(certPath, keyPath string) error {
	dir := filepath.Dir(certPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}

	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return err
	}

	dnsNames := []string{"localhost"}
	ipAddrs := []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}
	if hostname, herr := os.Hostname(); herr == nil && hostname != "" && hostname != "localhost" {
		if ip := net.ParseIP(hostname); ip != nil {
			ipAddrs = append(ipAddrs, ip)
		} else {
			dnsNames = append(dnsNames, hostname)
		}
	}

	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName: "wechat-selkies",
		},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.Add(10 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dnsNames,
		IPAddresses:           ipAddrs,
	}

	derBytes, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		return err
	}

	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return err
	}

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	if err := writeFileAtomic(keyPath, keyPEM, 0o600); err != nil {
		return err
	}
	if err := writeFileAtomic(certPath, certPEM, 0o644); err != nil {
		_ = os.Remove(keyPath)
		return err
	}
	return nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tls-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
