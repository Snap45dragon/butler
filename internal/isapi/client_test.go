package isapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/icholy/digest"
)

// fakeStation is an httptest server that enforces HTTP digest auth the way a
// Hikvision device does (401 + WWW-Authenticate, then a verified retry), so
// the client's auth path is tested for real, not mocked.
type fakeStation struct {
	*httptest.Server
	user, pass string

	mu       sync.Mutex
	status   string
	signals  []string // cmdType values received
	signalOK bool
}

func newFakeStation(t *testing.T, user, pass string) *fakeStation {
	t.Helper()
	fs := &fakeStation{user: user, pass: pass, status: "ring", signalOK: true}
	chal := &digest.Challenge{Realm: "DS-KV8413", Nonce: "abc123", Algorithm: "MD5", QOP: []string{"auth"}}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /ISAPI/VideoIntercom/callStatus", func(w http.ResponseWriter, r *http.Request) {
		fs.mu.Lock()
		defer fs.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"CallStatus": map[string]any{"status": fs.status}})
	})
	mux.HandleFunc("PUT /ISAPI/VideoIntercom/callSignal", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("format") != "json" || r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "want format=json and JSON body", http.StatusBadRequest)
			return
		}
		var body struct {
			CallSignal struct {
				CmdType string `json:"cmdType"`
			} `json:"CallSignal"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		fs.mu.Lock()
		defer fs.mu.Unlock()
		fs.signals = append(fs.signals, body.CallSignal.CmdType)
		if !fs.signalOK {
			// Shape of a real Hikvision error response.
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"statusCode": 4, "statusString": "Invalid Operation", "subStatusCode": "notSupport",
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"statusCode": 1, "statusString": "OK", "subStatusCode": "ok"})
	})

	fs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !fs.authorized(r, chal) {
			w.Header().Set("WWW-Authenticate", chal.String())
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(fs.Close)
	return fs
}

func (fs *fakeStation) authorized(r *http.Request, chal *digest.Challenge) bool {
	h := r.Header.Get("Authorization")
	if h == "" {
		return false
	}
	cred, err := digest.ParseCredentials(h)
	if err != nil || cred.Username != fs.user {
		return false
	}
	want, err := digest.Digest(chal, digest.Options{
		Method: r.Method, URI: cred.URI, Username: fs.user, Password: fs.pass,
		Cnonce: cred.Cnonce, Count: cred.Nc,
	})
	return err == nil && want.Response == cred.Response
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func TestCallStatus(t *testing.T) {
	tests := []struct {
		station string
		want    CallStatus
	}{
		{station: "idle", want: StatusIdle},
		{station: "ring", want: StatusRing},
		{station: "onCall", want: StatusOnCall},
		{station: "somethingNew", want: StatusUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.station, func(t *testing.T) {
			fs := newFakeStation(t, "admin", "s3cret")
			fs.status = tt.station
			c := newTestClient(t, fs.URL, "admin", "s3cret")

			got, raw, err := c.CallStatus(context.Background())
			if err != nil {
				t.Fatalf("CallStatus: %v", err)
			}
			if got != tt.want {
				t.Errorf("status = %q, want %q (raw %s)", got, tt.want, raw)
			}
			if !strings.Contains(string(raw), tt.station) {
				t.Errorf("raw body should be returned for logging, got %s", raw)
			}
		})
	}
}

func TestCallSignal(t *testing.T) {
	fs := newFakeStation(t, "admin", "s3cret")
	c := newTestClient(t, fs.URL, "admin", "s3cret")

	if err := c.CallSignal(context.Background(), CmdHangUp); err != nil {
		t.Fatalf("CallSignal: %v", err)
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	// One signal proves the PUT body survived the digest 401-and-retry.
	if len(fs.signals) != 1 || fs.signals[0] != "hangUp" {
		t.Errorf("station received %v, want [hangUp]", fs.signals)
	}
}

func TestCallSignalDeviceError(t *testing.T) {
	fs := newFakeStation(t, "admin", "s3cret")
	fs.signalOK = false
	c := newTestClient(t, fs.URL, "admin", "s3cret")

	err := c.CallSignal(context.Background(), CmdHangUp)
	if err == nil {
		t.Fatal("expected an error for a 400 response")
	}
	for _, want := range []string{"400", "Invalid Operation", "notSupport"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q should mention %q", err, want)
		}
	}
}

func TestWrongPassword(t *testing.T) {
	fs := newFakeStation(t, "admin", "s3cret")
	c := newTestClient(t, fs.URL, "admin", "wrong")

	_, _, err := c.CallStatus(context.Background())
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("want 401 error, got %v", err)
	}
	if strings.Contains(err.Error(), "wrong") {
		t.Errorf("error leaks the password: %v", err)
	}
}

func TestNewRejectsBadInput(t *testing.T) {
	tests := []struct {
		name, base, user, pass string
	}{
		{"no scheme", "192.0.2.204", "admin", "x"},
		{"empty password", "http://192.0.2.204", "admin", ""},
		{"path included", "http://192.0.2.204/ISAPI", "admin", "x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := New(tt.base, tt.user, tt.pass, time.Second); err == nil {
				t.Error("expected error")
			}
		})
	}
}

func newTestClient(t *testing.T, base, user, pass string) *Client {
	t.Helper()
	c, err := New(base, user, pass, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
