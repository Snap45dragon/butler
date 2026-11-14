// Package web serves the call page and its API: live call status as
// Server-Sent Events, answer and hang-up, and the WebRTC offer that connects
// a browser to the bridge.
package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"

	"github.com/sailesh/butler/internal/call"
)

//go:embed static
var static embed.FS

const cookieName = "butler"

// MinTokenLength keeps the household token from being guessable.
const MinTokenLength = 16

// Calls is what the web layer needs from the call manager (*call.Manager).
type Calls interface {
	State() call.State
	Subscribe() (updates <-chan call.State, stop func())
	Answer(ctx context.Context, client string, peer call.Peer) error
	Hangup(ctx context.Context, client string) error
	Talk(client string, frame []byte)
	PeerGone(client string)
}

// Session is one browser's WebRTC connection (*bridge.Session).
type Session interface {
	call.Peer
	Connected() <-chan struct{}
	Done() <-chan struct{}
	Close() error
}

// NewSessionFunc answers a browser's WebRTC offer. onTalk receives the
// browser's microphone as 40 ms PCMU frames.
type NewSessionFunc func(ctx context.Context, offer webrtc.SessionDescription, onTalk func(frame []byte)) (Session, webrtc.SessionDescription, error)

// Config holds the server's dependencies.
type Config struct {
	Calls      Calls
	NewSession NewSessionFunc
	// Token is the shared secret in the link printed at start-up. Phase 1
	// has one token for the household; per-person tokens come with the app.
	Token string
	// TokenHint, if set, stands in for the token in the start-up link, so a
	// token kept in a settings file doesn't also sit in the server's logs.
	TokenHint  string
	MaxClients int // open call pages at once; default 8
	Log        *slog.Logger
}

// Server is the HTTP side of butler.
type Server struct {
	cfg Config
	log *slog.Logger

	mu      sync.Mutex
	clients map[string]client // secret client id -> page
	pending int               // connects in progress, counted against MaxClients
}

// client is one open call page. The page proves who it is with the secret
// id; the call manager and every other page only ever see the handle, so
// one page can't act as another.
type client struct {
	handle string
	sess   Session
}

// New returns a server. Serve it with Serve or mount Handler.
func New(cfg Config) (*Server, error) {
	if len(cfg.Token) < MinTokenLength {
		return nil, fmt.Errorf("web token must be at least %d characters", MinTokenLength)
	}
	if cfg.MaxClients == 0 {
		cfg.MaxClients = 8
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	return &Server{cfg: cfg, log: cfg.Log, clients: map[string]client{}}, nil
}

// Handler returns the routes.
func (s *Server) Handler() http.Handler {
	files, err := fs.Sub(static, "static")
	if err != nil {
		panic(err) // the embedded directory is part of the binary
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.page)
	mux.Handle("GET /app.js", http.FileServerFS(files))
	mux.Handle("GET /style.css", http.FileServerFS(files))
	mux.HandleFunc("GET /api/events", s.authed(s.events))
	mux.HandleFunc("POST /api/connect", s.authed(s.connect))
	mux.HandleFunc("POST /api/answer", s.authed(s.answer))
	mux.HandleFunc("POST /api/hangup", s.authed(s.hangup))
	return securityHeaders(mux)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) validToken(t string) bool {
	return subtle.ConstantTimeCompare([]byte(t), []byte(s.cfg.Token)) == 1
}

func (s *Server) hasCookie(r *http.Request) bool {
	c, err := r.Cookie(cookieName)
	return err == nil && s.validToken(c.Value)
}

// page serves the call page. The link printed at start-up carries the token
// once (?t=...); it is swapped for a cookie and the browser is sent back to
// "/", so the token doesn't stay in the address bar or history.
func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	if t := r.URL.Query().Get("t"); t != "" {
		if !s.validToken(t) {
			http.Error(w, "This link is not valid. Use the link printed by butler.", http.StatusUnauthorized)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name: cookieName, Value: t, Path: "/", MaxAge: 30 * 24 * 3600,
			HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil,
		})
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	if !s.hasCookie(r) {
		http.Error(w, "Open the link printed by butler to use this page.", http.StatusUnauthorized)
		return
	}
	b, err := static.ReadFile("static/index.html")
	if err != nil {
		http.Error(w, "page missing", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(b) // a failed write means the browser went away
}

// authed requires the session cookie, and for POSTs the X-Butler header: a
// cross-site page can't add custom headers without a CORS preflight, which
// we never allow, so this blocks request forgery.
func (s *Server) authed(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.hasCookie(r) {
			http.Error(w, "not signed in", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost && r.Header.Get("X-Butler") != "1" {
			http.Error(w, "missing X-Butler header", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// events streams the call state as Server-Sent Events: one JSON object per
// change, starting with the current state.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	updates, stop := s.cfg.Calls.Subscribe()
	defer stop()
	// A comment line now and then keeps idle connections (and proxies) open.
	keepAlive := time.NewTicker(25 * time.Second)
	defer keepAlive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case st, ok := <-updates:
			if !ok {
				return
			}
			b, err := json.Marshal(st)
			if err != nil {
				s.log.Error("encode call state", "err", err)
				return
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
				return // the browser went away
			}
		case <-keepAlive.C:
			if _, err := fmt.Fprint(w, ": keep-alive\n\n"); err != nil {
				return
			}
		}
		flusher.Flush()
	}
}

// connect answers a page's WebRTC offer and gives the page a client id. The
// connection is made while nothing rings, so answering later is instant.
func (s *Server) connect(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Offer webrtc.SessionDescription `json:"offer"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Offer.Type != webrtc.SDPTypeOffer {
		http.Error(w, "expected an SDP offer", http.StatusBadRequest)
		return
	}
	// Reserve a slot now: answering the offer takes a while, and parallel
	// connects must not overshoot the limit.
	s.mu.Lock()
	full := len(s.clients)+s.pending >= s.cfg.MaxClients
	if !full {
		s.pending++
	}
	s.mu.Unlock()
	if full {
		http.Error(w, "too many open call pages; close one", http.StatusServiceUnavailable)
		return
	}
	defer func() {
		s.mu.Lock()
		s.pending--
		s.mu.Unlock()
	}()

	id, err := newID()
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	handle, err := newID()
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	handle = handle[:12] // public: shown to every page as "who answered"

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	sess, answer, err := s.cfg.NewSession(ctx, req.Offer, func(frame []byte) { s.cfg.Calls.Talk(handle, frame) })
	if err != nil {
		s.log.Warn("browser offer failed", "err", err)
		http.Error(w, "could not answer the offer", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	s.clients[id] = client{handle: handle, sess: sess}
	s.mu.Unlock()
	go s.watch(id, handle, sess)
	s.log.Info("call page connected", "page", handle, "remote", r.RemoteAddr)

	writeJSON(w, map[string]any{"clientId": id, "handle": handle, "answer": answer})
}

// watch forgets a client once its connection ends, closing sessions that
// never connect so they can't pile up.
func (s *Server) watch(id, handle string, sess Session) {
	select {
	case <-sess.Connected():
		<-sess.Done()
	case <-sess.Done():
	case <-time.After(30 * time.Second):
		s.log.Warn("call page never connected", "page", handle)
	}
	// pion does not close a failed connection by itself; Close frees it.
	_ = sess.Close() // closing an ended session has nothing useful to report
	s.mu.Lock()
	delete(s.clients, id)
	s.mu.Unlock()
	s.cfg.Calls.PeerGone(handle)
	s.log.Info("call page disconnected", "page", handle)
}

type clientRequest struct {
	ClientID string `json:"clientId"`
}

func (s *Server) client(w http.ResponseWriter, r *http.Request) (client, bool) {
	var req clientRequest
	if !decode(w, r, &req) {
		return client{}, false
	}
	s.mu.Lock()
	c, ok := s.clients[req.ClientID]
	s.mu.Unlock()
	if !ok {
		http.Error(w, "unknown client; reload the page", http.StatusNotFound)
		return client{}, false
	}
	return c, true
}

func (s *Server) answer(w http.ResponseWriter, r *http.Request) {
	c, ok := s.client(w, r)
	if !ok {
		return
	}
	// Answering for a page whose media can't flow would leave the visitor
	// talking to nobody.
	if !isClosed(c.sess.Connected()) || isClosed(c.sess.Done()) {
		http.Error(w, "this page is not connected yet; wait a moment or reload", http.StatusConflict)
		return
	}
	if err := s.cfg.Calls.Answer(r.Context(), c.handle, c.sess); err != nil {
		writeResult(w, err)
		return
	}
	// The connection may have dropped while the door was answering, after
	// watch already reported it gone; then hang up rather than leave the
	// call open.
	if isClosed(c.sess.Done()) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
		defer cancel()
		if err := s.cfg.Calls.Hangup(ctx, c.handle); err != nil {
			s.log.Error("hang-up after a lost connection failed", "err", err)
		}
		http.Error(w, "connection lost while answering", http.StatusConflict)
		return
	}
	writeResult(w, nil)
}

func (s *Server) hangup(w http.ResponseWriter, r *http.Request) {
	c, ok := s.client(w, r)
	if !ok {
		return
	}
	writeResult(w, s.cfg.Calls.Hangup(r.Context(), c.handle))
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// writeResult maps call errors to HTTP statuses the page can show.
func writeResult(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, call.ErrAlreadyAnswered), errors.Is(err, call.ErrNoCall):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, call.ErrNotYours):
		http.Error(w, err.Error(), http.StatusForbidden)
	default:
		http.Error(w, "the door did not respond", http.StatusBadGateway)
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(v); err != nil {
		http.Error(w, "bad JSON", http.StatusBadRequest)
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		return // the browser went away mid-response; nothing else to do
	}
}

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("random id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// NewToken returns a random token for the start-up link.
func NewToken() (string, error) { return newID() }

// linkHostFor picks the host for the start-up link. A host name (from the
// certificate) always wins: it is what the browser checks the certificate
// against. Otherwise the listening address is used, unless it is all
// interfaces, in which case linkHost (the LAN IP) is.
func linkHostFor(listenHost, linkHost string) string {
	if net.ParseIP(linkHost) == nil && linkHost != "" {
		return linkHost
	}
	if ip := net.ParseIP(listenHost); ip == nil || ip.IsUnspecified() {
		return linkHost
	}
	return listenHost
}

// startLink is the link printed at start-up, without the port when it is
// the scheme's default (https://butler.example.com/, not :443).
func startLink(scheme, host, port, token string) string {
	addr := net.JoinHostPort(host, port)
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		addr = host
		if strings.Contains(host, ":") {
			addr = "[" + host + "]" // IPv6
		}
	}
	return fmt.Sprintf("%s://%s/?t=%s", scheme, addr, token)
}

// GetCertFunc returns the certificate for a TLS handshake, as in
// tls.Config.GetCertificate.
type GetCertFunc func(*tls.ClientHelloInfo) (*tls.Certificate, error)

// Serve listens on addr until ctx ends. With getCert it serves HTTPS, which a
// phone's browser needs before it allows the microphone. It logs the link
// to open, token included: on linkHost when addr has no specific host.
func (s *Server) Serve(ctx context.Context, addr string, getCert GetCertFunc, linkHost string) error {
	hs := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       2 * time.Minute,
		// No WriteTimeout: the event stream stays open for as long as the page.
		// Request contexts end with ctx, so open event streams finish on
		// shutdown instead of holding it up.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("web listen: %w", err)
	}
	scheme := "http"
	if getCert != nil {
		hs.TLSConfig = &tls.Config{GetCertificate: getCert, MinVersion: tls.VersionTLS12}
		scheme = "https"
	}
	host, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		return fmt.Errorf("web address: %w", err)
	}
	host = linkHostFor(host, linkHost)
	if ip := net.ParseIP(host); getCert == nil && (ip == nil || !ip.IsLoopback()) {
		s.log.Warn("serving plain HTTP on the network: phones won't allow the microphone and the token can be sniffed; use -tls")
	}
	token := s.cfg.Token
	if s.cfg.TokenHint != "" {
		token = s.cfg.TokenHint
	}
	s.log.Info("open this link to use butler", "url", startLink(scheme, host, port, token))

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := hs.Shutdown(shutCtx); err != nil {
			s.log.Warn("web shutdown", "err", err) // event streams are cut off; harmless on exit
		}
	}()
	if getCert != nil {
		err = hs.ServeTLS(ln, "", "")
	} else {
		err = hs.Serve(ln)
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return fmt.Errorf("web server: %w", err)
}
