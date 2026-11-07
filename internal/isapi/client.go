// Package isapi is a small client for the Hikvision ISAPI HTTP endpoints the
// doorbell needs: call status and call control on the door station.
//
// ISAPI uses HTTP digest authentication. We use github.com/icholy/digest
// (MIT), whose Transport answers the 401 challenge and retries the request.
//
// The endpoints and JSON shapes here come from public Hikvision docs and
// community integrations (see docs/isapi-findings.md). They are not yet
// verified on our KV8413; the probe exists to do that.
package isapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/icholy/digest"
)

// CallStatus is the door station's view of the current call.
type CallStatus string

const (
	StatusIdle    CallStatus = "idle"
	StatusRing    CallStatus = "ring"
	StatusOnCall  CallStatus = "onCall"
	StatusUnknown CallStatus = "unknown"
)

// CmdType is a callSignal command.
type CmdType string

const (
	CmdHangUp CmdType = "hangUp"
	CmdReject CmdType = "reject" // plays "beep beep beep" at the door, per Hikvision-Addons
	CmdAnswer CmdType = "answer"
)

// maxBody caps how much of a response we read; ISAPI replies are tiny.
const maxBody = 64 << 10

// Client talks to one device. It is safe for concurrent use.
type Client struct {
	base *url.URL
	http *http.Client
}

// New returns a client for baseURL (scheme://host[:port], no path).
func New(baseURL, username, password string, timeout time.Duration) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("parse ISAPI base URL: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("ISAPI base URL must be http(s)://host[:port], got %q", baseURL)
	}
	if u.Path != "" && u.Path != "/" {
		return nil, fmt.Errorf("ISAPI base URL must not have a path, got %q", u.Path)
	}
	if username == "" || password == "" {
		return nil, errors.New("ISAPI username and password are required")
	}
	return &Client{
		base: u,
		http: &http.Client{
			Timeout:   timeout,
			Transport: &digest.Transport{Username: username, Password: password},
		},
	}, nil
}

// CallStatus returns the parsed status plus the raw body, so callers can log
// exactly what the device said while the format is still unverified.
func (c *Client) CallStatus(ctx context.Context) (CallStatus, []byte, error) {
	body, err := c.do(ctx, http.MethodGet, "/ISAPI/VideoIntercom/callStatus?format=json", nil)
	if err != nil {
		return StatusUnknown, body, err
	}
	var resp struct {
		CallStatus struct {
			Status string `json:"status"`
		} `json:"CallStatus"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return StatusUnknown, body, fmt.Errorf("decode callStatus: %w", err)
	}
	switch s := CallStatus(resp.CallStatus.Status); s {
	case StatusIdle, StatusRing, StatusOnCall:
		return s, body, nil
	default:
		return StatusUnknown, body, nil
	}
}

// CallSignal sends a call-control command such as CmdHangUp.
func (c *Client) CallSignal(ctx context.Context, cmd CmdType) error {
	payload, err := json.Marshal(map[string]any{"CallSignal": map[string]string{"cmdType": string(cmd)}})
	if err != nil {
		return fmt.Errorf("encode callSignal: %w", err)
	}
	_, err = c.do(ctx, http.MethodPut, "/ISAPI/VideoIntercom/callSignal?format=json", payload)
	return err
}

// do sends one request and returns the body. Non-2xx responses become
// errors that include Hikvision's statusString/subStatusCode when present.
func (c *Client) do(ctx context.Context, method, pathAndQuery string, payload []byte) ([]byte, error) {
	ref, err := url.Parse(pathAndQuery)
	if err != nil {
		return nil, fmt.Errorf("parse ISAPI path: %w", err)
	}
	target := c.base.ResolveReference(ref)

	var body io.Reader
	if payload != nil {
		// bytes.Reader lets net/http set GetBody, so the digest transport can
		// resend the body after the 401 challenge.
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, fmt.Errorf("build %s %s: %w", method, ref.Path, err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", method, ref.Path, err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, fmt.Errorf("read %s %s response: %w", method, ref.Path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return data, fmt.Errorf("%s %s: HTTP %d%s", method, ref.Path, resp.StatusCode, describeError(data))
	}
	return data, nil
}

// describeError pulls Hikvision's error fields out of a JSON body, if any.
func describeError(body []byte) string {
	var e struct {
		StatusString  string `json:"statusString"`
		SubStatusCode string `json:"subStatusCode"`
	}
	if json.Unmarshal(body, &e) != nil || e.StatusString == "" {
		return ""
	}
	return fmt.Sprintf(" (%s, %s)", e.StatusString, e.SubStatusCode)
}
