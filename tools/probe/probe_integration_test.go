package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/icholy/digest"
	"github.com/sailesh/butler/internal/isapi"
)

// fakeStation is a minimal stand-in for the door station: a digest-protected
// registrar that can also place INVITEs to registered identities. It models
// generic RFC 3261 behaviour only; it is NOT a replay of real KV8413 traces
// (those come from Phase 0 and will drive the Phase 1 fake).
type fakeStation struct {
	addr     string
	password string
	client   *sipgo.Client
	dialogs  *sipgo.DialogClientCache

	mu       sync.Mutex
	contacts map[string]sip.Uri // user -> registered Contact
	unregs   map[string]bool    // users that sent REGISTER with Expires: 0
	byes     chan string        // Call-IDs of BYEs we received
}

func freeUDPPort(t *testing.T) int {
	t.Helper()
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

func startFakeStation(t *testing.T, ctx context.Context, password string) *fakeStation {
	t.Helper()
	setTraceOutput(io.Discard) // switch sipgo's global trace on before any socket exists
	port := freeUDPPort(t)
	fs := &fakeStation{
		addr:     fmt.Sprintf("127.0.0.1:%d", port),
		password: password,
		contacts: map[string]sip.Uri{},
		unregs:   map[string]bool{},
		byes:     make(chan string, 4),
	}
	ua, err := sipgo.NewUA(sipgo.WithUserAgent("fake-station"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ua.Close() })
	srv, err := sipgo.NewServer(ua)
	if err != nil {
		t.Fatal(err)
	}
	fs.client, err = sipgo.NewClient(ua, sipgo.WithClientHostname("127.0.0.1"), sipgo.WithClientPort(port),
		sipgo.WithClientConnectionAddr(fs.addr))
	if err != nil {
		t.Fatal(err)
	}
	fs.dialogs = sipgo.NewDialogClientCache(fs.client, sip.ContactHeader{Address: sip.Uri{User: "station", Host: "127.0.0.1", Port: port}})

	chal := &digest.Challenge{Realm: "fake", Nonce: "nonce123", Algorithm: "MD5"}
	srv.OnRegister(func(req *sip.Request, tx sip.ServerTransaction) {
		// A real station may reject duplicated core headers, so catch them here.
		for _, h := range []string{"Call-ID", "From", "To", "CSeq", "Contact", "Via"} {
			if n := len(req.GetHeaders(h)); n != 1 {
				t.Errorf("REGISTER has %d %s headers, want 1:\n%s", n, h, req.String())
			}
		}
		auth := req.GetHeader("Authorization")
		if auth == nil {
			res := sip.NewResponseFromRequest(req, sip.StatusUnauthorized, "Unauthorized", nil)
			res.AppendHeader(sip.NewHeader("WWW-Authenticate", chal.String()))
			_ = tx.Respond(res)
			return
		}
		// Verify the digest for real, so a broken auth path fails the test.
		cred, err := digest.ParseCredentials(auth.Value())
		if err == nil {
			want, derr := digest.Digest(chal, digest.Options{Method: "REGISTER", URI: cred.URI, Username: cred.Username, Password: fs.password, Cnonce: cred.Cnonce, Count: cred.Nc})
			if derr != nil || want.Response != cred.Response {
				err = fmt.Errorf("bad digest")
			}
		}
		if err != nil {
			_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusForbidden, "Forbidden", nil))
			return
		}
		contact := req.Contact()
		fs.mu.Lock()
		fs.contacts[cred.Username] = contact.Address
		if h := req.GetHeader("Expires"); h != nil && h.Value() == "0" {
			fs.unregs[cred.Username] = true
		}
		fs.mu.Unlock()
		res := sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil)
		res.AppendHeader(sip.NewHeader("Contact", contact.String()+";expires=60"))
		_ = tx.Respond(res)
	})
	srv.OnBye(func(req *sip.Request, tx sip.ServerTransaction) {
		if err := fs.dialogs.ReadBye(req, tx); err != nil {
			t.Errorf("station got BYE for unknown dialog: %v", err)
			return
		}
		fs.byes <- req.CallID().Value()
	})

	go func() { _ = srv.ListenAndServe(ctx, "udp", fs.addr) }()
	time.Sleep(100 * time.Millisecond)
	return fs
}

func (fs *fakeStation) contact(user string) (sip.Uri, bool) {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	u, ok := fs.contacts[user]
	return u, ok
}

const testOffer = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n" +
	"m=audio 10000 RTP/AVP 8 0\r\na=rtpmap:8 PCMA/8000\r\na=rtpmap:0 PCMU/8000\r\n" +
	"m=video 10002 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\n"

// syncBuffer lets the slog handler and the test read logs concurrently.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func startProbe(t *testing.T, ctx context.Context, station *fakeStation, beh behaviour) (*syncBuffer, int) {
	t.Helper()
	logs := &syncBuffer{}
	log := slog.New(slog.NewTextHandler(logs, nil))
	port := freeUDPPort(t)
	ep, err := newEndpoint("127.0.0.1", port, map[string]int{"10010110001": 1, "10010110002": 2}, beh, &atomic.Int32{}, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ep.ua.Close() })
	go func() { _ = ep.listen(ctx) }()
	time.Sleep(100 * time.Millisecond)

	for user := range ep.users {
		r := &registrar{ep: ep, user: user, password: station.password, station: station.addr, expires: 60, log: log}
		granted, err := r.register(ctx, 60)
		if err != nil {
			t.Fatalf("register %s: %v", user, err)
		}
		if granted != 60 {
			t.Errorf("granted expires = %d, want 60", granted)
		}
	}
	return logs, port
}

func TestProbeAnswersThenHangsUp(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	station := startFakeStation(t, ctx, "s3cret")
	beh := behaviour{answer: true, answerAfter: 200 * time.Millisecond, byeAfter: 300 * time.Millisecond, rtpPort: 40000, maxRing: time.Second}
	logs, _ := startProbe(t, ctx, station, beh)

	target, ok := station.contact("10010110002")
	if !ok {
		t.Fatal("button 2 identity not registered")
	}
	dlg, err := station.dialogs.Invite(ctx, target, []byte(testOffer), sip.NewHeader("Content-Type", "application/sdp"))
	if err != nil {
		t.Fatalf("invite: %v", err)
	}
	if err := dlg.WaitAnswer(ctx, sipgo.AnswerOptions{}); err != nil {
		t.Fatalf("wait answer: %v", err)
	}
	body := string(dlg.InviteResponse.Body())
	if !strings.Contains(body, "m=audio 40000 RTP/AVP 0") || !strings.Contains(body, "m=video 0 ") {
		t.Errorf("unexpected SDP answer:\n%s", body)
	}
	if err := dlg.Ack(ctx); err != nil {
		t.Fatalf("ack: %v", err)
	}

	select {
	case <-station.byes:
	case <-ctx.Done():
		t.Fatal("probe never sent BYE")
	}
	// The station can see the BYE before the probe writes its log line.
	waitForLog(t, logs, "sent BYE")
	if !strings.Contains(logs.String(), "button=2") {
		t.Errorf("logs do not identify button 2:\n%s", logs.String())
	}
}

func waitForLog(t *testing.T, logs *syncBuffer, want string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second) // longer than the 5 s BYE timeout
	for time.Now().Before(deadline) {
		if strings.Contains(logs.String(), want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("log %q never appeared:\n%s", want, logs.String())
}

func TestProbeSeesVisitorCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	station := startFakeStation(t, ctx, "s3cret")
	// Ring-only mode: the probe never answers, the "visitor" gives up.
	logs, _ := startProbe(t, ctx, station, behaviour{maxRing: 5 * time.Second, rtpPort: 40000})

	target, _ := station.contact("10010110001")
	dlg, err := station.dialogs.Invite(ctx, target, []byte(testOffer), sip.NewHeader("Content-Type", "application/sdp"))
	if err != nil {
		t.Fatalf("invite: %v", err)
	}
	// Cancelling the WaitAnswer context makes sipgo send CANCEL.
	waitCtx, waitCancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer waitCancel()
	if err := dlg.WaitAnswer(waitCtx, sipgo.AnswerOptions{}); err == nil {
		t.Fatal("expected no answer in ring-only mode")
	}

	waitForLog(t, logs, "unanswered call ended by station")
}

func TestProbeRejectsWrongPassword(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	station := startFakeStation(t, ctx, "right")
	ep, err := newEndpoint("127.0.0.1", freeUDPPort(t), map[string]int{"10010110001": 1}, behaviour{}, &atomic.Int32{}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ep.ua.Close() })
	go func() { _ = ep.listen(ctx) }()
	time.Sleep(100 * time.Millisecond)

	r := &registrar{ep: ep, user: "10010110001", password: "wrong", station: station.addr, expires: 60, log: slog.New(slog.DiscardHandler)}
	if _, err := r.register(ctx, 60); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("want 403 error, got %v", err)
	}
}

// TestRunUnregistersAllOnShutdown drives the real run() and sends it SIGINT.
// Regression: sockets used to close before the un-REGISTERs went out, so only
// one of the four identities was removed from the station.
func TestRunUnregistersAllOnShutdown(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	station := startFakeStation(t, ctx, "s3cret")
	t.Setenv(passwordEnv, "s3cret")

	users := "u1,u2,u3,u4"
	oldArgs := os.Args
	t.Cleanup(func() { os.Args = oldArgs })
	os.Args = []string{"probe", "-station", station.addr, "-local-ip", "127.0.0.1",
		"-port", fmt.Sprint(freeUDPPort(t)), "-rtp-port", fmt.Sprint(freeUDPPort(t)), "-users", users}

	done := make(chan error, 1)
	go func() { done <- run() }()

	registered := func() int {
		station.mu.Lock()
		defer station.mu.Unlock()
		return len(station.contacts)
	}
	for registered() < 4 {
		if ctx.Err() != nil {
			t.Fatalf("only %d identities registered", registered())
		}
		time.Sleep(20 * time.Millisecond)
	}

	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned error: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("run did not exit after SIGINT")
	}

	station.mu.Lock()
	defer station.mu.Unlock()
	for _, u := range strings.Split(users, ",") {
		if !station.unregs[u] {
			t.Errorf("%s was not un-registered", u)
		}
	}
}

// The KV8413 sends Record-Route pointing at its 5065 proxy, which silently
// drops our BYE. Model that with a Record-Route to a port nobody listens on.
func TestProbeByeWithDeadRecordRouteProxy(t *testing.T) {
	tests := []struct {
		name       string
		direct     bool
		wantBye    bool
		wantLogged string
	}{
		{name: "default follows Record-Route and fails", direct: false, wantBye: false, wantLogged: "BYE failed"},
		{name: "direct BYE reaches the station", direct: true, wantBye: true, wantLogged: "direct BYE accepted"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			station := startFakeStation(t, ctx, "s3cret")
			beh := behaviour{answer: true, answerAfter: 100 * time.Millisecond, byeAfter: 200 * time.Millisecond,
				byeDirect: tt.direct, rtpPort: 40000, maxRing: time.Second}
			logs, _ := startProbe(t, ctx, station, beh)

			target, _ := station.contact("10010110001")
			deadProxy := sip.NewHeader("Record-Route", fmt.Sprintf("<sip:127.0.0.1:%d;lr>", freeUDPPort(t)))
			dlg, err := station.dialogs.Invite(ctx, target, []byte(testOffer),
				sip.NewHeader("Content-Type", "application/sdp"), deadProxy)
			if err != nil {
				t.Fatalf("invite: %v", err)
			}
			if err := dlg.WaitAnswer(ctx, sipgo.AnswerOptions{}); err != nil {
				t.Fatalf("wait answer: %v", err)
			}
			if err := dlg.Ack(ctx); err != nil {
				t.Fatalf("ack: %v", err)
			}

			waitForLog(t, logs, tt.wantLogged)
			select {
			case <-station.byes:
				if !tt.wantBye {
					t.Error("station got a BYE through a dead proxy")
				}
			case <-time.After(500 * time.Millisecond):
				if tt.wantBye {
					t.Error("station never got the direct BYE")
				}
			}
		})
	}
}

// TestProbeToneAndRecord checks both media directions of Option B over SIP:
// our tone reaches the station's SDP audio port as 40 ms PCMU packets, and
// the station's audio lands in the WAV recording.
func TestProbeToneAndRecord(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	station := startFakeStation(t, ctx, "s3cret")

	// The station's media socket, advertised in its offer.
	stationMedia, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer stationMedia.Close()
	mediaPort := stationMedia.LocalAddr().(*net.UDPAddr).Port

	rtpPort := freeUDPPort(t)
	rtpConn, err := listenRTP("127.0.0.1", rtpPort)
	if err != nil {
		t.Fatal(err)
	}
	wavPath := filepath.Join(t.TempDir(), "visitor.wav")
	rec, err := createULawWAV(wavPath)
	if err != nil {
		t.Fatal(err)
	}
	sinkCtx, stopSink := context.WithCancel(ctx)
	sinkDone := make(chan error, 1)
	go func() { sinkDone <- runRTPSink(sinkCtx, rtpConn, rec, false, nil, slog.New(slog.DiscardHandler)) }()

	beh := behaviour{answer: true, answerAfter: 100 * time.Millisecond, byeAfter: 1500 * time.Millisecond,
		maxRing: time.Second, rtpPort: rtpPort, tone: true, rtpConn: rtpConn}
	logs, _ := startProbe(t, ctx, station, beh)

	offer := fmt.Sprintf("v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\n"+
		"m=audio %d RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\n", mediaPort)
	target, _ := station.contact("10010110001")
	dlg, err := station.dialogs.Invite(ctx, target, []byte(offer), sip.NewHeader("Content-Type", "application/sdp"))
	if err != nil {
		t.Fatalf("invite: %v", err)
	}
	if err := dlg.WaitAnswer(ctx, sipgo.AnswerOptions{}); err != nil {
		t.Fatalf("wait answer: %v", err)
	}
	if err := dlg.Ack(ctx); err != nil {
		t.Fatalf("ack: %v", err)
	}

	// Direction 1: our tone arrives at the station.
	buf := make([]byte, 2048)
	if err := stationMedia.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	n, from, err := stationMedia.ReadFrom(buf)
	if err != nil {
		t.Fatalf("station got no tone: %v", err)
	}
	if pt := payloadType(buf[:n]); pt != 0 || n != 12+320 {
		t.Errorf("tone packet: pt=%d len=%d, want pt=0 len=332", pt, n)
	}
	if buf[1]&0x80 == 0 {
		t.Error("first tone packet should carry the marker bit")
	}
	if got := from.(*net.UDPAddr).Port; got != rtpPort {
		t.Errorf("tone sent from port %d, want symmetric RTP from %d", got, rtpPort)
	}

	// Direction 2: the station's audio is recorded.
	answerAddr, err := remoteAudioAddr(dlg.InviteResponse.Body())
	if err != nil {
		t.Fatal(err)
	}
	probeAddr, _ := net.ResolveUDPAddr("udp", answerAddr)
	payload := bytes.Repeat([]byte{0x55}, 320)
	for i := range 3 {
		if _, err := stationMedia.WriteTo(rtpPacket(i == 0, 0, uint16(i), uint32(i*320), 7, payload), probeAddr); err != nil {
			t.Fatal(err)
		}
	}

	select {
	case <-station.byes:
	case <-ctx.Done():
		t.Fatal("no BYE")
	}
	waitForLog(t, logs, "test tone stopped")

	stopSink()
	if err := <-sinkDone; err != nil {
		t.Fatalf("sink: %v", err)
	}
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(wavPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(data) - wavHeaderLen; got != 3*320 {
		t.Errorf("recorded %d bytes of audio, want %d", got, 3*320)
	}
}

// TestProbeISAPIHangup checks option C's call flow: the probe lets the call
// ring, sends ISAPI hangUp, and sees the station cancel the INVITE.
func TestProbeISAPIHangup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	station := startFakeStation(t, ctx, "s3cret")

	// Fake ISAPI: callStatus reports ring until hangUp arrives, and hangUp
	// makes the SIP side cancel, as we expect the real station to.
	hungUp := make(chan struct{})
	var once sync.Once
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/ISAPI/VideoIntercom/callStatus":
			status := "ring"
			select {
			case <-hungUp:
				status = "idle"
			default:
			}
			fmt.Fprintf(w, `{"CallStatus":{"status":%q}}`, status)
		case r.Method == http.MethodPut && r.URL.Path == "/ISAPI/VideoIntercom/callSignal":
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), `"hangUp"`) {
				http.Error(w, "unexpected body "+string(body), http.StatusBadRequest)
				return
			}
			once.Do(func() { close(hungUp) })
			fmt.Fprint(w, `{"statusCode":1,"statusString":"OK","subStatusCode":"ok"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()
	client, err := isapi.New(api.URL, "admin", "x", 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	beh := behaviour{isapiHangup: true, isapi: client, answerAfter: 200 * time.Millisecond, maxRing: 5 * time.Second, rtpPort: 40000}
	logs, _ := startProbe(t, ctx, station, beh)

	target, _ := station.contact("10010110002")
	dlg, err := station.dialogs.Invite(ctx, target, []byte(testOffer), sip.NewHeader("Content-Type", "application/sdp"))
	if err != nil {
		t.Fatalf("invite: %v", err)
	}
	// The station cancels its INVITE once ISAPI hangUp arrives.
	waitCtx, stopRinging := context.WithCancel(ctx)
	go func() {
		select {
		case <-hungUp:
		case <-ctx.Done():
		}
		stopRinging() // makes sipgo send CANCEL
	}()
	if err := dlg.WaitAnswer(waitCtx, sipgo.AnswerOptions{}); err == nil {
		t.Fatal("probe should never answer in -isapi-hangup mode")
	}

	waitForLog(t, logs, "station ended the SIP call after hangUp")
	for _, want := range []string{"ISAPI hangUp accepted", `when="before hangUp" status=ring`, `when="after SIP end" status=idle`, "button=2"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("logs missing %q:\n%s", want, logs.String())
		}
	}
}
