package web

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	certCheckEvery = 30 * time.Second    // how often handshakes look for a renewal
	certWarnBefore = 14 * 24 * time.Hour // warn when the certificate is this close to expiring
)

// CertFiles serves a certificate from PEM files, such as the ones a Let's
// Encrypt client keeps renewed, and picks up a renewal without a restart.
// Put its GetCertificate method in a tls.Config.
type CertFiles struct {
	certPath, keyPath string
	log               *slog.Logger
	every             time.Duration // how often to look at the files

	mu      sync.Mutex
	cert    *tls.Certificate
	loaded  fileState // the files cert came from
	checked time.Time // when the files were last looked at
	problem string    // the last error logged, so a stuck renewal logs once
	warned  time.Time // the last "expires soon" warning
}

// fileState tells versions of the two files apart.
type fileState struct {
	certMod, keyMod   int64 // modification times, in Unix nanoseconds
	certSize, keySize int64
	keyPerm           fs.FileMode
}

// LoadCertFiles loads the certificate and its key. It fails if they are
// missing, don't match, or the certificate has expired. log may be nil.
func LoadCertFiles(certPath, keyPath string, log *slog.Logger) (*CertFiles, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	c := &CertFiles{certPath: certPath, keyPath: keyPath, log: log, every: certCheckEvery}
	st, err := c.stat()
	if err != nil {
		return nil, err
	}
	if err := c.load(st, time.Now()); err != nil {
		return nil, err
	}
	c.checked = time.Now()
	return c, nil
}

// GetCertificate returns the current certificate. Every so often it first
// checks whether the files changed and, if they did, loads them.
func (c *CertFiles) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if now := time.Now(); now.Sub(c.checked) >= c.every {
		c.checked = now
		c.refresh(now)
	}
	return c.cert, nil
}

// Host returns the first exact name the certificate is for, for the link
// butler prints at start-up. It returns "" if there are only wildcard names.
func (c *CertFiles) Host() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, name := range c.cert.Leaf.DNSNames {
		if !strings.HasPrefix(name, "*.") {
			return name
		}
	}
	return ""
}

// refresh loads the files if they changed. If they can't be used, the
// current certificate stays: a renewal may be half-written (new certificate,
// old key), and the next look tries again.
func (c *CertFiles) refresh(now time.Time) {
	st, err := c.stat()
	if err == nil && st != c.loaded {
		err = c.load(st, now)
	}
	switch {
	case err == nil:
		c.problem = ""
	case err.Error() != c.problem:
		c.problem = err.Error()
		c.log.Error("the certificate files changed but can't be used; still serving the previous certificate", "err", err)
	}
	c.warnIfExpiring(now)
}

func (c *CertFiles) stat() (fileState, error) {
	ci, err := os.Stat(c.certPath)
	if err != nil {
		return fileState{}, fmt.Errorf("certificate file: %w", err)
	}
	ki, err := os.Stat(c.keyPath)
	if err != nil {
		return fileState{}, fmt.Errorf("key file: %w", err)
	}
	return fileState{
		certMod: ci.ModTime().UnixNano(), keyMod: ki.ModTime().UnixNano(),
		certSize: ci.Size(), keySize: ki.Size(),
		keyPerm: ki.Mode().Perm(),
	}, nil
}

func (c *CertFiles) load(st fileState, now time.Time) error {
	cert, err := tls.LoadX509KeyPair(c.certPath, c.keyPath)
	if err != nil {
		return fmt.Errorf("load certificate: %w", err)
	}
	leaf := cert.Leaf // filled in by LoadX509KeyPair since Go 1.23
	if leaf == nil {
		return errors.New("load certificate: no parsed certificate")
	}
	if now.After(leaf.NotAfter) {
		return fmt.Errorf("the certificate expired on %s", leaf.NotAfter.Format(time.DateOnly))
	}
	c.cert, c.loaded = &cert, st
	c.log.Info("certificate loaded", "names", leaf.DNSNames, "expires", leaf.NotAfter.Format(time.DateOnly))
	// Group read is fine: on the server the key is root:butler, mode 640.
	if st.keyPerm&0o007 != 0 {
		c.log.Warn("anyone can read the TLS key file; run chmod 640 or 600 on it", "file", c.keyPath)
	}
	c.warnIfExpiring(now)
	return nil
}

// warnIfExpiring warns, at most once a day, when the certificate is close to
// expiring: renewal should have replaced it by then.
func (c *CertFiles) warnIfExpiring(now time.Time) {
	left := c.cert.Leaf.NotAfter.Sub(now)
	if left > certWarnBefore || now.Sub(c.warned) < 24*time.Hour {
		return
	}
	c.warned = now
	c.log.Warn("the TLS certificate expires soon; check that renewal is running",
		"expires", c.cert.Leaf.NotAfter.Format(time.DateOnly), "days_left", int(left.Hours()/24))
}
