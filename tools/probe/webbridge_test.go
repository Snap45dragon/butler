package main

import (
	"encoding/binary"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sailesh/butler/internal/bridge"
)

// udpPair returns our "audio socket" and a socket playing the station.
func udpPair(t *testing.T) (ours, station net.PacketConn) {
	t.Helper()
	var err error
	if ours, err = net.ListenPacket("udp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	if station, err = net.ListenPacket("udp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ours.Close(); station.Close() })
	return ours, station
}

// readRTP reads one packet, or returns nil after a short wait.
func readRTP(t *testing.T, c net.PacketConn) []byte {
	t.Helper()
	buf := make([]byte, 1500)
	_ = c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	n, _, err := c.ReadFrom(buf)
	if err != nil {
		return nil
	}
	return buf[:n]
}

func TestHubSendsTalkOnlyDuringACall(t *testing.T) {
	ours, station := udpPair(t)
	h := newMediaHub(nil, ours, net.ParseIP("127.0.0.1"), slog.New(slog.DiscardHandler))
	browser := &bridge.Session{} // identity only: talk never calls into it
	h.session = browser
	frame := make([]byte, 320)
	frame[0] = 0x42

	h.talk(browser, frame)
	if p := readRTP(t, station); p != nil {
		t.Fatal("talk audio sent with no answered call")
	}

	id, err := h.callStarted(station.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	h.talk(&bridge.Session{}, frame) // a replaced or unconnected session
	if p := readRTP(t, station); p != nil {
		t.Fatal("talk audio sent from a session that is not the current one")
	}
	h.talk(browser, frame)
	h.talk(browser, frame)
	first, second := readRTP(t, station), readRTP(t, station)
	if first == nil || second == nil {
		t.Fatal("talk audio not sent during the call")
	}
	if pt := first[1] & 0x7f; pt != 0 {
		t.Errorf("payload type %d, want 0 (PCMU)", pt)
	}
	if first[1]&0x80 == 0 || second[1]&0x80 != 0 {
		t.Error("marker bit should be set on the first packet only")
	}
	if s1, s2 := binary.BigEndian.Uint16(first[2:]), binary.BigEndian.Uint16(second[2:]); s2 != s1+1 {
		t.Errorf("sequence %d then %d, want consecutive", s1, s2)
	}
	if t1, t2 := binary.BigEndian.Uint32(first[4:]), binary.BigEndian.Uint32(second[4:]); t2-t1 != 320 {
		t.Errorf("timestamp step %d, want 320 (40 ms)", t2-t1)
	}
	if len(first) != 12+320 || first[12] != 0x42 {
		t.Errorf("payload not carried: %d bytes", len(first))
	}

	h.callEnded(id)
	h.talk(browser, frame)
	if p := readRTP(t, station); p != nil {
		t.Fatal("talk audio sent after the call ended")
	}
}

func TestHubRejectsCallsNotFromTheDoor(t *testing.T) {
	ours, _ := udpPair(t)
	h := newMediaHub(nil, ours, net.ParseIP("192.0.2.10"), slog.New(slog.DiscardHandler))
	if _, err := h.callStarted("198.51.100.7:9654"); err == nil {
		t.Fatal("accepted an SDP that sends our microphone to a host that is not the door")
	}
}

func TestHubRelaysOnlyFromTheDoorDuringACall(t *testing.T) {
	ours, _ := udpPair(t)
	door := net.ParseIP("192.0.2.10")
	h := newMediaHub(nil, ours, door, slog.New(slog.DiscardHandler))
	browser := &bridge.Session{}
	h.session = browser
	fromDoor := &net.UDPAddr{IP: door, Port: 9654}
	fromOther := &net.UDPAddr{IP: net.ParseIP("192.0.2.99"), Port: 9654}

	if h.fromDoor(fromDoor) != nil {
		t.Error("relayed door media with no answered call")
	}
	first, err := h.callStarted("192.0.2.10:9654")
	if err != nil {
		t.Fatal(err)
	}
	if h.fromDoor(fromOther) != nil {
		t.Error("relayed media from a host that is not the door")
	}
	if h.fromDoor(fromDoor) != browser {
		t.Error("did not relay door media during the call")
	}

	// A second call starts before the first one's cleanup runs.
	if _, err := h.callStarted("192.0.2.10:9654"); err != nil {
		t.Fatal(err)
	}
	h.callEnded(first)
	if h.fromDoor(fromDoor) != browser {
		t.Error("the first call ending late stopped the second call")
	}
}

func TestWebHandler(t *testing.T) {
	ours, _ := udpPair(t)
	srv := &webServer{hub: newMediaHub(nil, ours, net.ParseIP("127.0.0.1"), slog.New(slog.DiscardHandler)), token: "secret-token", log: slog.New(slog.DiscardHandler)}
	h := srv.routes()

	tests := []struct {
		name, method, path, token, body string
		wantCode                        int
		wantBody                        string
	}{
		{name: "page", method: "GET", path: "/", wantCode: 200, wantBody: "<video"},
		{name: "script", method: "GET", path: "/bridge.js", wantCode: 200, wantBody: "RTCPeerConnection"},
		{name: "offer without token", method: "POST", path: "/offer", body: `{}`, wantCode: 401},
		{name: "offer with wrong token", method: "POST", path: "/offer", token: "nope", body: `{}`, wantCode: 401},
		{name: "offer with bad JSON", method: "POST", path: "/offer", token: "secret-token", body: `{`, wantCode: 400},
		{name: "answer instead of offer", method: "POST", path: "/offer", token: "secret-token", body: `{"type":"answer","sdp":"v=0"}`, wantCode: 400},
		{name: "GET on offer", method: "GET", path: "/offer", wantCode: 405},
		{name: "unknown path", method: "GET", path: "/nope", wantCode: 404},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			if tt.token != "" {
				req.Header.Set(tokenHeader, tt.token)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tt.wantCode {
				t.Fatalf("status %d, want %d (%s)", rec.Code, tt.wantCode, rec.Body)
			}
			if tt.wantBody != "" && !strings.Contains(rec.Body.String(), tt.wantBody) {
				t.Errorf("body missing %q", tt.wantBody)
			}
			if rec.Code == http.StatusOK && rec.Header().Get("Content-Security-Policy") == "" {
				t.Error("no Content-Security-Policy header")
			}
			if strings.Contains(rec.Body.String(), "secret-token") {
				t.Error("response leaks the token")
			}
		})
	}
}

func TestSelfSignedCert(t *testing.T) {
	cert, err := selfSignedCert("192.0.2.20")
	if err != nil {
		t.Fatal(err)
	}
	if len(cert.Certificate) == 0 || cert.Leaf == nil {
		t.Fatal("empty certificate")
	}
	if got := cert.Leaf.IPAddresses; len(got) == 0 || !got[0].Equal(net.ParseIP("192.0.2.20")) {
		t.Errorf("certificate IPs %v, want 192.0.2.20 first", got)
	}
}
