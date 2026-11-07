package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"embed"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/webrtc/v4"

	"github.com/sailesh/butler/internal/bridge"
)

// The -web mode: a browser connects over WebRTC before the door rings. When
// the probe answers, the door's audio and video go to the browser and the
// browser's microphone goes to the door. One browser at a time; a new one
// replaces the old. This is a Phase 0 spike, not the Phase 2 call UI.

//go:embed web
var webFiles embed.FS

// tokenHeader carries the random token printed at startup. Without it, anyone
// on the LAN who found the port could listen to the door.
const tokenHeader = "X-Bridge-Token"

// mediaHub connects the answered door call to the current browser session.
//
// Media is only relayed while a call is answered and only from the door's
// IP, so another host on the LAN can't inject audio or video into the
// browser, and the browser's microphone only ever goes to the door.
type mediaHub struct {
	br        *bridge.Bridge
	audioConn net.PacketConn // our audio socket: the door sends to it, we send talk from it
	doorIP    net.IP
	log       *slog.Logger

	mu      sync.Mutex
	session *bridge.Session // current browser, nil if none
	call    uint64          // id of the answered call, 0 if none
	lastID  uint64
	dest    net.Addr // the door's audio address during the call
	seq     uint16
	ts      uint32
	ssrc    uint32
	marker  bool              // set on the first talk packet of a call (RFC 3551)
	errs    map[string]string // last error logged per message, so a broken path logs once

	// Video facts we still want to confirm on the real door (decision 0001).
	maxVideoPacket int
	lastKeyframe   time.Time
	keyframesShown int
}

func newMediaHub(br *bridge.Bridge, audioConn net.PacketConn, doorIP net.IP, log *slog.Logger) *mediaHub {
	return &mediaHub{br: br, audioConn: audioConn, doorIP: doorIP, log: log, errs: map[string]string{}}
}

// talkFor returns the microphone callback for a new session, and a function
// to call once the session exists. Frames from a session that is no longer
// the current one (replaced, or not yet connected) are dropped.
func (h *mediaHub) talkFor() (onTalk func([]byte), bind func(*bridge.Session)) {
	var self atomic.Pointer[bridge.Session]
	onTalk = func(frame []byte) {
		if s := self.Load(); s != nil {
			h.talk(s, frame)
		}
	}
	return onTalk, func(s *bridge.Session) { self.Store(s) }
}

// adopt makes s the current browser once it has connected, so a new page
// can't knock out a working one by merely posting an offer. A session that
// never connects is closed after timeout.
func (h *mediaHub) adopt(s *bridge.Session, timeout time.Duration) {
	select {
	case <-s.Connected():
	case <-s.Done():
		return
	case <-time.After(timeout):
		h.log.Warn("browser never connected; dropping it")
		_ = s.Close() // never used, nothing to report
		return
	}
	h.mu.Lock()
	old := h.session
	h.session = s
	h.mu.Unlock()
	if old != nil {
		_ = old.Close() // replaced; its errors no longer matter
	}
	h.log.Info("browser connected; it will get the next answered call")

	<-s.Done()
	// pion does not close a failed connection by itself; Close frees its
	// sockets and goroutines. It is safe to call more than once.
	_ = s.Close()
	h.mu.Lock()
	current := h.session == s
	if current {
		h.session = nil
	}
	h.mu.Unlock()
	if current {
		h.log.Info("browser disconnected")
	}
}

// callStarted begins a call: the browser's microphone goes to dest, the
// door's audio address from its SDP offer, which must be the door's IP.
// It returns the call id to pass to callEnded.
func (h *mediaHub) callStarted(dest string) (uint64, error) {
	addr, err := net.ResolveUDPAddr("udp", dest)
	if err != nil {
		return 0, fmt.Errorf("door audio address: %w", err)
	}
	if !addr.IP.Equal(h.doorIP) {
		return 0, fmt.Errorf("offer asks for audio at %s, which is not the door (%s)", addr.IP, h.doorIP)
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return 0, fmt.Errorf("random RTP ids: %w", err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.lastID++
	h.call = h.lastID
	h.dest = addr
	h.ssrc = binary.BigEndian.Uint32(b[:4])
	h.seq = binary.BigEndian.Uint16(b[4:6])
	h.ts = 0
	h.marker = true
	h.keyframesShown = 0
	if h.session == nil {
		h.log.Warn("call answered but no browser is connected; open the page first")
	}
	return h.call, nil
}

// callEnded stops the call with this id; an older call ending late does not
// stop a newer one.
func (h *mediaHub) callEnded(id uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.call == id {
		h.call, h.dest = 0, nil
	}
}

// talk sends one 40 ms PCMU frame from browser session s to the door.
func (h *mediaHub) talk(s *bridge.Session, frame []byte) {
	h.mu.Lock()
	defer h.mu.Unlock() // the send stays under the lock so packets go out in order
	if h.dest == nil || h.session != s {
		return
	}
	pkt := rtpPacket(h.marker, 0, h.seq, h.ts, h.ssrc, frame)
	h.marker = false
	h.seq++
	h.ts += uint32(len(frame)) // one sample per byte at 8 kHz
	_, err := h.audioConn.WriteTo(pkt, h.dest)
	h.noteResultLocked("sending talk audio to the door failed", err)
}

// fromDoor returns the session to relay to, or nil if the packet must be
// dropped: no answered call, no browser, or not sent by the door.
func (h *mediaHub) fromDoor(src net.Addr) *bridge.Session {
	ua, ok := src.(*net.UDPAddr)
	h.mu.Lock()
	defer h.mu.Unlock()
	if !ok || !ua.IP.Equal(h.doorIP) || h.call == 0 {
		return nil
	}
	return h.session
}

// stationAudio and stationVideo receive the door's RTP from the sinks.
func (h *mediaHub) stationAudio(pkt []byte, src net.Addr) {
	if s := h.fromDoor(src); s != nil {
		h.noteResult("relaying door audio failed", s.WriteStationAudio(pkt))
	}
}

func (h *mediaHub) stationVideo(pkt []byte, src net.Addr) {
	s := h.fromDoor(src)
	if s == nil {
		return
	}
	h.noteVideo(pkt)
	h.noteResult("relaying door video failed", s.WriteStationVideo(pkt))
}

// noteVideo logs the largest video packet and the gap between keyframes
// (SPS) for the first few keyframes of a call: both are open questions.
func (h *mediaHub) noteVideo(pkt []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(pkt) > h.maxVideoPacket {
		h.maxVideoPacket = len(pkt)
	}
	if len(pkt) <= 13 || !startsSPS(pkt[12:]) || h.keyframesShown >= 4 {
		return
	}
	now := time.Now()
	gap := time.Duration(0)
	if !h.lastKeyframe.IsZero() {
		gap = now.Sub(h.lastKeyframe)
	}
	h.lastKeyframe = now
	h.keyframesShown++
	h.log.Info("door video keyframe", "since_previous", gap.Round(time.Millisecond), "largest_packet_bytes", h.maxVideoPacket)
}

// startsSPS reports whether an H.264 RTP payload starts an SPS NAL unit
// (type 7), which the door sends before each keyframe. Assumes the fixed
// 12-byte RTP header, as the door sends (see the header_hex log line).
func startsSPS(payload []byte) bool {
	switch typ := payload[0] & 0x1f; typ {
	case 7:
		return true
	case 24: // STAP-A: the first aggregated NAL follows a 2-byte size
		return len(payload) > 3 && payload[3]&0x1f == 7
	case 28: // FU-A start fragment of an SPS
		return len(payload) > 1 && payload[1]&0x80 != 0 && payload[1]&0x1f == 7
	}
	return false
}

// noteResult logs an error the first time it happens for msg, and forgets
// it after a success, so a recurring fault is logged again.
func (h *mediaHub) noteResult(msg string, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.noteResultLocked(msg, err)
}

func (h *mediaHub) noteResultLocked(msg string, err error) {
	if err == nil {
		delete(h.errs, msg)
		return
	}
	if h.errs[msg] != err.Error() {
		h.errs[msg] = err.Error()
		h.log.Error(msg, "err", err)
	}
}

// webServer serves the test page and the offer endpoint.
type webServer struct {
	hub   *mediaHub
	token string
	log   *slog.Logger
}

func (w *webServer) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", w.serveFile("web/bridge.html", "text/html; charset=utf-8"))
	mux.HandleFunc("GET /bridge.js", w.serveFile("web/bridge.js", "text/javascript; charset=utf-8"))
	mux.HandleFunc("POST /offer", w.offer)
	return mux
}

func (w *webServer) serveFile(name, contentType string) http.HandlerFunc {
	return func(rw http.ResponseWriter, _ *http.Request) {
		b, err := webFiles.ReadFile(name)
		if err != nil {
			http.Error(rw, "missing page", http.StatusInternalServerError)
			return
		}
		setSecurityHeaders(rw)
		rw.Header().Set("Content-Type", contentType)
		_, _ = rw.Write(b) // a failed write means the browser went away
	}
}

func setSecurityHeaders(rw http.ResponseWriter) {
	rw.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	rw.Header().Set("Referrer-Policy", "no-referrer") // the token is in the page URL
	rw.Header().Set("Cache-Control", "no-store")
}

// offer takes the browser's SDP offer (with all its ICE candidates) and
// returns the bridge's answer.
func (w *webServer) offer(rw http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get(tokenHeader)), []byte(w.token)) != 1 {
		http.Error(rw, "missing or wrong token: open the URL printed by the probe", http.StatusUnauthorized)
		return
	}
	var offer webrtc.SessionDescription
	if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 64<<10)).Decode(&offer); err != nil {
		http.Error(rw, "bad offer JSON", http.StatusBadRequest)
		return
	}
	if offer.Type != webrtc.SDPTypeOffer {
		http.Error(rw, "expected an SDP offer", http.StatusBadRequest)
		return
	}
	if w.hub.br == nil {
		http.Error(rw, "bridge not configured", http.StatusServiceUnavailable)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	onTalk, bind := w.hub.talkFor()
	s, answer, err := w.hub.br.NewSession(ctx, offer, onTalk)
	if err != nil {
		w.log.Error("browser offer failed", "err", err)
		http.Error(rw, "could not answer the offer", http.StatusBadRequest)
		return
	}
	bind(s)
	go w.hub.adopt(s, 30*time.Second)
	w.log.Info("browser offer answered; waiting for it to connect", "remote", r.RemoteAddr)

	setSecurityHeaders(rw)
	rw.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(rw).Encode(answer); err != nil {
		w.log.Error("sending answer failed", "err", err)
	}
}

// newToken returns 16 random bytes as hex.
func newToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("random token: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// selfSignedCert makes a throwaway certificate so a phone's browser treats
// the page as secure (after you accept the warning) and allows the mic.
// It lives only in memory and expires after a week.
func selfSignedCert(localIP string) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("generate key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("serial: %w", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "butler probe bridge"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(7 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP(localIP), net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("create certificate: %w", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("parse certificate: %w", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, nil
}

// serveWeb runs the page until ctx ends.
func serveWeb(ctx context.Context, addr string, useTLS bool, localIP string, srv *webServer) error {
	hs := &http.Server{Addr: addr, Handler: srv.routes(), ReadHeaderTimeout: 5 * time.Second}
	scheme := "http"
	if useTLS {
		cert, err := selfSignedCert(localIP)
		if err != nil {
			return err
		}
		hs.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
		scheme = "https"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("web listen: %w", err)
	}
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	if ip := net.ParseIP(host); !useTLS && (ip == nil || !ip.IsLoopback()) {
		srv.log.Warn("bridge page is plain HTTP on the network: the token can be sniffed; prefer -web-tls")
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		host = localIP
	}
	// The token is printed so you can open the page; it is not a password
	// worth protecting beyond this run.
	srv.log.Info("bridge page ready: open this URL, press Connect, then press a doorbell button",
		"url", fmt.Sprintf("%s://%s/?t=%s", scheme, net.JoinHostPort(host, port), srv.token))

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = hs.Shutdown(shutCtx) // best effort on exit
	}()
	if useTLS {
		err = hs.ServeTLS(ln, "", "")
	} else {
		err = hs.Serve(ln)
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return fmt.Errorf("web server: %w", err)
}
