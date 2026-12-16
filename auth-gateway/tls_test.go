package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestResolveOrCreateTLSSelfSignedAndFallback(t *testing.T) {
	t.Parallel()

	t.Run("generates ECDSA P-256 cert with expected SANs and 0600 key", func(t *testing.T) {
		t.Parallel()
		stateHome := filepath.Join(t.TempDir(), "state")
		runtimeDir := filepath.Join(t.TempDir(), "runtime")

		cfg := &Config{
			StateHome:  stateHome,
			RuntimeDir: runtimeDir,
		}
		var logBuf bytes.Buffer
		reloader, err := ResolveOrCreateTLS(cfg, log.New(&logBuf, "", 0))
		if err != nil {
			t.Fatalf("ResolveOrCreateTLS failed: %v", err)
		}

		certPath, keyPath := reloader.CertPaths()
		wantCert := filepath.Join(stateHome, "selkies", "selkies.pem")
		wantKey := filepath.Join(stateHome, "selkies", "selkies.key")
		if certPath != wantCert || keyPath != wantKey {
			t.Fatalf("unexpected cert paths: got (%s, %s), want (%s, %s)", certPath, keyPath, wantCert, wantKey)
		}

		keyInfo, err := os.Stat(keyPath)
		if err != nil {
			t.Fatalf("stat key: %v", err)
		}
		if perm := keyInfo.Mode().Perm(); perm != 0o600 {
			t.Fatalf("expected private key mode 0600, got %04o", perm)
		}

		cert, err := reloader.GetCertificate(nil)
		if err != nil || cert == nil || cert.Leaf == nil {
			t.Fatalf("GetCertificate failed: cert=%v err=%v", cert, err)
		}
		pub, ok := cert.Leaf.PublicKey.(*ecdsa.PublicKey)
		if !ok || pub.Curve != elliptic.P256() {
			t.Fatalf("expected ECDSA P-256 public key, got %T", cert.Leaf.PublicKey)
		}
		if !slices.Contains(cert.Leaf.DNSNames, "localhost") {
			t.Fatalf("expected SAN DNS:localhost, got %v", cert.Leaf.DNSNames)
		}
		hasV4 := false
		hasV6 := false
		for _, ip := range cert.Leaf.IPAddresses {
			if ip.Equal(net.ParseIP("127.0.0.1")) {
				hasV4 = true
			}
			if ip.Equal(net.ParseIP("::1")) {
				hasV6 = true
			}
		}
		if !hasV4 || !hasV6 {
			t.Fatalf("expected IP SANs 127.0.0.1 and ::1, got %v", cert.Leaf.IPAddresses)
		}

		// Calling ResolveOrCreateTLS a second time should reuse the same certificate.
		reloader2, err := ResolveOrCreateTLS(cfg, log.New(&logBuf, "", 0))
		if err != nil {
			t.Fatalf("second ResolveOrCreateTLS failed: %v", err)
		}
		cert2, _ := reloader2.GetCertificate(nil)
		if cert2.Leaf.SerialNumber.Cmp(cert.Leaf.SerialNumber) != 0 {
			t.Fatalf("expected existing state certificate to be reused")
		}
	})

	t.Run("falls back to runtime dir when state dir is unwritable", func(t *testing.T) {
		t.Parallel()
		// Place a regular file where StateHome would be so MkdirAll fails cleanly even as root.
		tmp := t.TempDir()
		blocker := filepath.Join(tmp, "not-a-dir")
		if err := os.WriteFile(blocker, []byte("block"), 0o444); err != nil {
			t.Fatalf("write blocker: %v", err)
		}
		runtimeDir := filepath.Join(tmp, "runtime")

		cfg := &Config{
			StateHome:  blocker,
			RuntimeDir: runtimeDir,
		}
		var logBuf bytes.Buffer
		reloader, err := ResolveOrCreateTLS(cfg, log.New(&logBuf, "", 0))
		if err != nil {
			t.Fatalf("expected fallback generation to succeed, got: %v", err)
		}
		certPath, keyPath := reloader.CertPaths()
		if filepath.Dir(certPath) != filepath.Join(runtimeDir, "gateway-tls") {
			t.Fatalf("expected cert in runtime fallback dir, got %s", certPath)
		}
		keyInfo, err := os.Stat(keyPath)
		if err != nil || keyInfo.Mode().Perm() != 0o600 {
			t.Fatalf("expected fallback key mode 0600, err=%v mode=%v", err, keyInfo.Mode().Perm())
		}
	})
}

func TestCertReloaderHotReloadOverLiveTLS(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "cert.key")

	writeTestCert := func(cn string, serial int64, modTime time.Time) {
		t.Helper()
		priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(serial),
			Subject:      pkix.Name{CommonName: cn},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(24 * time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
		if err != nil {
			t.Fatal(err)
		}
		keyDER, err := x509.MarshalECPrivateKey(priv)
		if err != nil {
			t.Fatal(err)
		}
		certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
		if err := writeFileAtomic(certPath, certPEM, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := writeFileAtomic(keyPath, keyPEM, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(certPath, modTime, modTime); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(keyPath, modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}

	t0 := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	writeTestCert("cert-v1", 101, t0)

	var logBuf bytes.Buffer
	reloader, err := NewCertReloader(certPath, keyPath, log.New(&logBuf, "", 0))
	if err != nil {
		t.Fatalf("NewCertReloader: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("ok"))
		}),
		TLSConfig: reloader.TLSConfig(),
	}
	go func() {
		_ = srv.ServeTLS(ln, "", "")
	}()
	defer srv.Close()

	fetchPeerCert := func() *x509.Certificate {
		t.Helper()
		client := &http.Client{
			Transport: &http.Transport{
				TLSClientConfig:   &tls.Config{InsecureSkipVerify: true},
				DisableKeepAlives: true,
			},
		}
		resp, err := client.Get("https://" + ln.Addr().String())
		if err != nil {
			t.Fatalf("TLS GET failed: %v", err)
		}
		defer resp.Body.Close()
		_, _ = io.ReadAll(resp.Body)
		if resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 {
			t.Fatalf("missing peer certificate")
		}
		return resp.TLS.PeerCertificates[0]
	}

	peer1 := fetchPeerCert()
	if peer1.Subject.CommonName != "cert-v1" || peer1.SerialNumber.Int64() != 101 {
		t.Fatalf("unexpected initial cert: cn=%s serial=%v", peer1.Subject.CommonName, peer1.SerialNumber)
	}

	// Rotate cert on disk with newer mtime.
	writeTestCert("cert-v2", 202, t0.Add(5*time.Second))

	peer2 := fetchPeerCert()
	if peer2.Subject.CommonName != "cert-v2" || peer2.SerialNumber.Int64() != 202 {
		t.Fatalf("expected hot-reloaded cert-v2 (202), got cn=%s serial=%v", peer2.Subject.CommonName, peer2.SerialNumber)
	}

	// Simulate transient broken key during rotation: reloader should keep serving cert-v2.
	if err := os.WriteFile(keyPath, []byte("corrupt-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	t2 := t0.Add(10 * time.Second)
	_ = os.Chtimes(keyPath, t2, t2)

	peer3 := fetchPeerCert()
	if peer3.Subject.CommonName != "cert-v2" {
		t.Fatalf("expected cached cert-v2 to survive failed hot-reload, got %s", peer3.Subject.CommonName)
	}
}
