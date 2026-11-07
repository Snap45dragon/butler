package web

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"

	"github.com/sailesh/butler/internal/call"
)

const token = "test-token-0123456789"

// fakeCalls records what the web layer asks of the call manager.
type fakeCalls struct {
	mu        sync.Mutex
	answerErr error
	hangupErr error
	answered  []string
	hungUp    []string
	gone      []string
	updates   chan call.State
}

func (f *fakeCalls) State() call.State { return call.State{Status: call.Idle} }
func (f *fakeCalls) Subscribe() (<-chan call.State, func()) {
	return f.updates, func() {}
}
func (f *fakeCalls) Answer(_ context.Context, client string, peer call.Peer) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answered = append(f.answered, client)
	if s, ok := peer.(*fakeSession); ok && s.dropOnAnswer {
		s.Close()
	}
	return f.answerErr
}
func (f *fakeCalls) Hangup(_ context.Context, client string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hungUp = append(f.hungUp, client)
	return f.hangupErr
}
func (f *fakeCalls) Talk(string, []byte) {}
func (f *fakeCalls) PeerGone(client string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gone = append(f.gone, client)
}

// fakeSession is a browser connection that is "connected" at once.
type fakeSession struct {
	dropOnAnswer bool
	done         chan struct{}
	connected    chan struct{}
	closeOnce    sync.Once
}

func newFakeSession() *fakeSession {
	s := &fakeSession{done: make(chan struct{}), connected: make(chan struct{})}
	close(s.connected)
	return s
}
func (s *fakeSession) WriteStationAudio([]byte) error { return nil }
func (s *fakeSession) WriteStationVideo([]byte) error { return nil }
func (s *fakeSession) Connected() <-chan struct{}     { return s.connected }
func (s *fakeSession) Done() <-chan struct{}          { return s.done }
func (s *fakeSession) Close() error                   { s.closeOnce.Do(func() { close(s.done) }); return nil }

type harness struct {
	srv      *Server
	calls    *fakeCalls
	sessions chan *fakeSession
	// notConnected makes new sessions that never connect.
	notConnected bool
	// dropOnAnswer makes the session drop while the call is being answered.
	dropOnAnswer bool
}

func newHarness(t *testing.T, maxClients int) *harness {
	t.Helper()
	h := &harness{calls: &fakeCalls{updates: make(chan call.State, 1)}, sessions: make(chan *fakeSession, 16)}
	var err error
	h.srv, err = New(Config{
		Calls: h.calls, Token: token, MaxClients: maxClients, Log: slog.New(slog.DiscardHandler),
		NewSession: func(_ context.Context, offer webrtc.SessionDescription, _ func([]byte)) (Session, webrtc.SessionDescription, error) {
			if offer.SDP == "bad" {
				return nil, webrtc.SessionDescription{}, errors.New("bad offer")
			}
			s := newFakeSession()
			if h.notConnected {
				s.connected = make(chan struct{})
			}
			h.sessions <- s
			return s, webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: "v=0 answer"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// do runs one request. auth adds the session cookie, and POSTs get the
// X-Butler header unless noHeader is set.
func (h *harness) do(method, path, body string, auth, noHeader bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if auth {
		req.AddCookie(&http.Cookie{Name: cookieName, Value: token})
	}
	if method == http.MethodPost && !noHeader {
		req.Header.Set("X-Butler", "1")
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.srv.Handler().ServeHTTP(rec, req)
	return rec
}

func (h *harness) connect(t *testing.T) string {
	t.Helper()
	id, _ := h.connectWithHandle(t)
	return id
}

func (h *harness) connectWithHandle(t *testing.T) (string, string) {
	t.Helper()
	rec := h.do("POST", "/api/connect", `{"offer":{"type":"offer","sdp":"v=0"}}`, true, false)
	if rec.Code != http.StatusOK {
		t.Fatalf("connect: %d %s", rec.Code, rec.Body)
	}
	var resp struct {
		ClientID string                    `json:"clientId"`
		Handle   string                    `json:"handle"`
		Answer   webrtc.SessionDescription `json:"answer"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.ClientID == "" || resp.Handle == "" || resp.Answer.Type != webrtc.SDPTypeAnswer {
		t.Fatalf("connect response %+v", resp)
	}
	if strings.HasPrefix(resp.ClientID, resp.Handle) {
		t.Error("the public handle must not reveal the secret client id")
	}
	return resp.ClientID, resp.Handle
}

func TestNewRejectsWeakTokens(t *testing.T) {
	for _, tok := range []string{"", "short"} {
		if _, err := New(Config{Token: tok}); err == nil {
			t.Errorf("token %q accepted", tok)
		}
	}
}

// The call manager only ever sees the public handle, never the secret id
// that authorises a page's requests.
func TestManagerSeesOnlyHandles(t *testing.T) {
	h := newHarness(t, 4)
	id, handle := h.connectWithHandle(t)
	if rec := h.do("POST", "/api/answer", `{"clientId":"`+id+`"}`, true, false); rec.Code != http.StatusNoContent {
		t.Fatalf("answer: %d %s", rec.Code, rec.Body)
	}
	if rec := h.do("POST", "/api/hangup", `{"clientId":"`+handle+`"}`, true, false); rec.Code != http.StatusNotFound {
		t.Errorf("hang up using another page's public handle: %d, want 404", rec.Code)
	}
	if len(h.calls.answered) != 1 || h.calls.answered[0] != handle {
		t.Errorf("manager saw %v, want only the handle %q", h.calls.answered, handle)
	}
}

func TestAnswerNeedsALiveConnection(t *testing.T) {
	t.Run("not connected yet", func(t *testing.T) {
		h := newHarness(t, 4)
		h.notConnected = true
		id := h.connect(t)
		if rec := h.do("POST", "/api/answer", `{"clientId":"`+id+`"}`, true, false); rec.Code != http.StatusConflict {
			t.Errorf("answer before connecting: %d, want 409", rec.Code)
		}
		if len(h.calls.answered) != 0 {
			t.Error("the call was answered for a page with no media")
		}
	})
	t.Run("dropped while answering", func(t *testing.T) {
		h := newHarness(t, 4)
		id, handle := h.connectWithHandle(t)
		(<-h.sessions).dropOnAnswer = true
		if rec := h.do("POST", "/api/answer", `{"clientId":"`+id+`"}`, true, false); rec.Code != http.StatusConflict {
			t.Errorf("answer: %d, want 409", rec.Code)
		}
		h.calls.mu.Lock()
		defer h.calls.mu.Unlock()
		if len(h.calls.hungUp) != 1 || h.calls.hungUp[0] != handle {
			t.Errorf("hang-ups %v, want the dropped page's call hung up", h.calls.hungUp)
		}
	})
}

func TestPageAndLogin(t *testing.T) {
	h := newHarness(t, 4)
	tests := []struct {
		name       string
		path       string
		auth       bool
		wantCode   int
		wantCookie bool
		wantBody   string
	}{
		{name: "no token", path: "/", wantCode: http.StatusUnauthorized},
		{name: "wrong token", path: "/?t=nope", wantCode: http.StatusUnauthorized},
		{name: "token swapped for a cookie", path: "/?t=" + token, wantCode: http.StatusSeeOther, wantCookie: true},
		{name: "cookie opens the page", path: "/", auth: true, wantCode: http.StatusOK, wantBody: "<video"},
		{name: "script is public", path: "/app.js", wantCode: http.StatusOK, wantBody: "EventSource"},
		{name: "unknown path", path: "/nope", auth: true, wantCode: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := h.do("GET", tt.path, "", tt.auth, false)
			if rec.Code != tt.wantCode {
				t.Fatalf("status %d, want %d", rec.Code, tt.wantCode)
			}
			c := rec.Result().Cookies()
			if tt.wantCookie && (len(c) != 1 || c[0].Value != token || !c[0].HttpOnly || c[0].SameSite != http.SameSiteStrictMode) {
				t.Errorf("cookie %+v, want an HttpOnly SameSite=Strict session cookie", c)
			}
			if tt.wantBody != "" && !strings.Contains(rec.Body.String(), tt.wantBody) {
				t.Errorf("body missing %q", tt.wantBody)
			}
			if rec.Header().Get("Content-Security-Policy") == "" {
				t.Error("no Content-Security-Policy")
			}
		})
	}
}

func TestAPIGuards(t *testing.T) {
	h := newHarness(t, 4)
	if rec := h.do("POST", "/api/answer", `{}`, false, false); rec.Code != http.StatusUnauthorized {
		t.Errorf("no cookie: %d, want 401", rec.Code)
	}
	if rec := h.do("POST", "/api/answer", `{}`, true, true); rec.Code != http.StatusForbidden {
		t.Errorf("no X-Butler header (cross-site form post): %d, want 403", rec.Code)
	}
	if rec := h.do("GET", "/api/events", "", false, false); rec.Code != http.StatusUnauthorized {
		t.Errorf("events without cookie: %d, want 401", rec.Code)
	}
	if rec := h.do("POST", "/api/connect", `{"offer":{"type":"answer","sdp":"x"}}`, true, false); rec.Code != http.StatusBadRequest {
		t.Errorf("an answer posted as offer: %d, want 400", rec.Code)
	}
	if rec := h.do("POST", "/api/connect", `{"offer":{"type":"offer","sdp":"bad"}}`, true, false); rec.Code != http.StatusBadRequest {
		t.Errorf("bad offer: %d, want 400", rec.Code)
	}
	if rec := h.do("POST", "/api/answer", `{"clientId":"unknown"}`, true, false); rec.Code != http.StatusNotFound {
		t.Errorf("unknown client: %d, want 404", rec.Code)
	}
}

func TestAnswerAndHangupMapErrors(t *testing.T) {
	tests := []struct {
		name      string
		path      string
		answerErr error
		hangupErr error
		want      int
	}{
		{name: "answer", path: "/api/answer", want: http.StatusNoContent},
		{name: "answer lost the race", path: "/api/answer", answerErr: call.ErrAlreadyAnswered, want: http.StatusConflict},
		{name: "answer with nothing ringing", path: "/api/answer", answerErr: call.ErrNoCall, want: http.StatusConflict},
		{name: "answer failed at the door", path: "/api/answer", answerErr: errors.New("door"), want: http.StatusBadGateway},
		{name: "hang up", path: "/api/hangup", want: http.StatusNoContent},
		{name: "hang up someone else's call", path: "/api/hangup", hangupErr: call.ErrNotYours, want: http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, 4)
			h.calls.answerErr, h.calls.hangupErr = tt.answerErr, tt.hangupErr
			id := h.connect(t)
			rec := h.do("POST", tt.path, `{"clientId":"`+id+`"}`, true, false)
			if rec.Code != tt.want {
				t.Fatalf("status %d, want %d (%s)", rec.Code, tt.want, rec.Body)
			}
		})
	}
}

func TestClientLimitAndCleanup(t *testing.T) {
	h := newHarness(t, 1)
	_, handle := h.connectWithHandle(t)
	if rec := h.do("POST", "/api/connect", `{"offer":{"type":"offer","sdp":"v=0"}}`, true, false); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("second client over the limit: %d, want 503", rec.Code)
	}

	// When the browser's connection ends, the manager hears about it and
	// the slot frees up.
	(<-h.sessions).Close()
	deadline := time.Now().Add(2 * time.Second)
	for {
		h.calls.mu.Lock()
		gone := len(h.calls.gone) == 1 && h.calls.gone[0] == handle
		h.calls.mu.Unlock()
		if gone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("PeerGone not called after the session ended")
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.connect(t)
}

func TestEventsStream(t *testing.T) {
	h := newHarness(t, 4)
	ts := httptest.NewServer(h.srv.Handler())
	defer ts.Close()
	h.calls.updates <- call.State{Status: call.Ringing, Button: 3}

	req, err := http.NewRequest("GET", ts.URL+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: cookieName, Value: token})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := http.DefaultClient.Do(req.WithContext(ctx))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	line, err := bufio.NewReader(res.Body).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	var s call.State
	if err := json.Unmarshal([]byte(strings.TrimPrefix(strings.TrimSpace(line), "data: ")), &s); err != nil {
		t.Fatalf("bad event %q: %v", line, err)
	}
	if s.Status != call.Ringing || s.Button != 3 {
		t.Errorf("event %+v, want ringing on button 3", s)
	}
}

func TestSelfSignedCert(t *testing.T) {
	cert, err := SelfSignedCert("192.0.2.20")
	if err != nil {
		t.Fatal(err)
	}
	if cert.Leaf == nil || len(cert.Leaf.IPAddresses) == 0 || cert.Leaf.IPAddresses[0].String() != "192.0.2.20" {
		t.Fatalf("certificate does not name 192.0.2.20: %+v", cert.Leaf)
	}
}
