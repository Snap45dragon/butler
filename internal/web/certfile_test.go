package web

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeCertFiles writes a fresh self-signed certificate and key as PEM files,
// with the given modification time, and returns the certificate.
func writeCertFiles(t *testing.T, certPath, keyPath string, mod time.Time) tls.Certificate {
	t.Helper()
	cert, err := SelfSignedCert("192.0.2.20")
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	for path, data := range map[string][]byte{certPath: certPEM, keyPath: keyPEM} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	return cert
}

func certPaths(t *testing.T) (string, string) {
	dir := t.TempDir()
	return filepath.Join(dir, "butler.crt"), filepath.Join(dir, "butler.key")
}

// served returns the certificate that a TLS handshake would get now.
func served(t *testing.T, c *CertFiles) []byte {
	t.Helper()
	got, err := c.GetCertificate(&tls.ClientHelloInfo{})
	if err != nil {
		t.Fatal(err)
	}
	return got.Certificate[0]
}

func TestCertFilesLoadsAndReloads(t *testing.T) {
	certPath, keyPath := certPaths(t)
	start := time.Now().Add(-time.Hour)
	first := writeCertFiles(t, certPath, keyPath, start)

	c, err := LoadCertFiles(certPath, keyPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.every = 0 // look at the files on every handshake
	if !bytes.Equal(served(t, c), first.Certificate[0]) {
		t.Fatal("not serving the certificate from the files")
	}

	// A renewal replaces both files.
	renewed := writeCertFiles(t, certPath, keyPath, start.Add(time.Minute))
	if !bytes.Equal(served(t, c), renewed.Certificate[0]) {
		t.Fatal("the renewed certificate was not picked up")
	}
}

func TestCertFilesKeepsServingThroughABadRenewal(t *testing.T) {
	certPath, keyPath := certPaths(t)
	start := time.Now().Add(-time.Hour)
	good := writeCertFiles(t, certPath, keyPath, start)

	var logs bytes.Buffer
	c, err := LoadCertFiles(certPath, keyPath, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	c.every = 0

	// Half-way through a renewal: a new certificate next to the old key.
	other := t.TempDir()
	writeCertFiles(t, filepath.Join(other, "c"), filepath.Join(other, "k"), start)
	newCert, err := os.ReadFile(filepath.Join(other, "c"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(certPath, newCert, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(certPath, start.Add(time.Minute), start.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if !bytes.Equal(served(t, c), good.Certificate[0]) {
			t.Fatal("a broken renewal replaced the working certificate")
		}
	}
	if n := strings.Count(logs.String(), "level=ERROR"); n != 1 {
		t.Fatalf("logged the bad files %d times, want once:\n%s", n, logs.String())
	}

	// The renewal finishes: both files match again.
	renewed := writeCertFiles(t, certPath, keyPath, start.Add(2*time.Minute))
	if !bytes.Equal(served(t, c), renewed.Certificate[0]) {
		t.Fatal("the finished renewal was not picked up")
	}
}

func TestCertFilesWarnsWhenAnyoneCanReadTheKey(t *testing.T) {
	tests := []struct {
		perm os.FileMode
		warn bool
	}{
		{perm: 0o600, warn: false},
		{perm: 0o640, warn: false}, // readable by butler's group: the deploy hook's choice
		{perm: 0o644, warn: true},
	}
	for _, tt := range tests {
		certPath, keyPath := certPaths(t)
		writeCertFiles(t, certPath, keyPath, time.Now())
		if err := os.Chmod(keyPath, tt.perm); err != nil {
			t.Fatal(err)
		}
		var logs bytes.Buffer
		if _, err := LoadCertFiles(certPath, keyPath, slog.New(slog.NewTextHandler(&logs, nil))); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(logs.String(), "can read the TLS key"); got != tt.warn {
			t.Errorf("key mode %o: warned=%v, want %v:\n%s", tt.perm, got, tt.warn, logs.String())
		}
	}
}

func TestLoadCertFilesErrors(t *testing.T) {
	certPath, keyPath := certPaths(t)
	if _, err := LoadCertFiles(certPath, keyPath, nil); err == nil {
		t.Fatal("missing files: want an error")
	}
	writeCertFiles(t, certPath, keyPath, time.Now())
	if err := os.WriteFile(keyPath, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCertFiles(certPath, keyPath, nil); err == nil {
		t.Fatal("bad key: want an error")
	}
}

func TestCertFilesWarnsBeforeExpiry(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name      string
		expiresIn time.Duration
		looks     []time.Duration // when renewal is checked, after now
		want      int             // warnings
	}{
		{name: "plenty of time", expiresIn: 60 * 24 * time.Hour, looks: []time.Duration{0}, want: 0},
		{name: "once a day", expiresIn: 5 * 24 * time.Hour, looks: []time.Duration{0, time.Minute, time.Hour}, want: 1},
		{name: "again the next day", expiresIn: 5 * 24 * time.Hour, looks: []time.Duration{0, 25 * time.Hour}, want: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			c := &CertFiles{
				log:  slog.New(slog.NewTextHandler(&logs, nil)),
				cert: &tls.Certificate{Leaf: &x509.Certificate{NotAfter: now.Add(tt.expiresIn)}},
			}
			for _, d := range tt.looks {
				c.warnIfExpiring(now.Add(d))
			}
			if got := strings.Count(logs.String(), "expires soon"); got != tt.want {
				t.Fatalf("%d warnings, want %d:\n%s", got, tt.want, logs.String())
			}
		})
	}
}

func TestStartLink(t *testing.T) {
	tests := []struct {
		name, scheme, host, port, token, want string
	}{
		{name: "default HTTPS port", scheme: "https", host: "butler.example.com", port: "443", token: "abc", want: "https://butler.example.com/?t=abc"},
		{name: "other port", scheme: "https", host: "butler.example.com", port: "8443", token: "abc", want: "https://butler.example.com:8443/?t=abc"},
		{name: "default HTTP port", scheme: "http", host: "127.0.0.1", port: "80", token: "abc", want: "http://127.0.0.1/?t=abc"},
		{name: "HTTP on 443 keeps the port", scheme: "http", host: "127.0.0.1", port: "443", token: "abc", want: "http://127.0.0.1:443/?t=abc"},
		{name: "IPv6", scheme: "https", host: "::1", port: "8443", token: "abc", want: "https://[::1]:8443/?t=abc"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := startLink(tt.scheme, tt.host, tt.port, tt.token); got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLinkHost(t *testing.T) {
	tests := []struct {
		name, listenHost, linkHost, want string
	}{
		{name: "all interfaces, LAN IP", listenHost: "::", linkHost: "192.0.2.20", want: "192.0.2.20"},
		{name: "loopback only", listenHost: "127.0.0.1", linkHost: "192.0.2.20", want: "127.0.0.1"},
		{name: "all interfaces, certificate name", listenHost: "::", linkHost: "butler.example.com", want: "butler.example.com"},
		{name: "one IP, certificate name", listenHost: "192.0.2.20", linkHost: "butler.example.com", want: "butler.example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := linkHostFor(tt.listenHost, tt.linkHost); got != tt.want {
				t.Fatalf("linkHostFor(%q, %q) = %q, want %q", tt.listenHost, tt.linkHost, got, tt.want)
			}
		})
	}
}

func TestCertFilesHost(t *testing.T) {
	tests := []struct {
		names []string
		want  string
	}{
		{names: []string{"butler.example.com"}, want: "butler.example.com"},
		{names: []string{"*.example.com", "butler.example.com"}, want: "butler.example.com"},
		{names: []string{"*.example.com"}, want: ""},
		{names: nil, want: ""},
	}
	for _, tt := range tests {
		c := &CertFiles{cert: &tls.Certificate{Leaf: &x509.Certificate{DNSNames: tt.names}}}
		if got := c.Host(); got != tt.want {
			t.Errorf("Host() with %v = %q, want %q", tt.names, got, tt.want)
		}
	}
}
