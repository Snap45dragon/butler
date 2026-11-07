package main

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

// registrar keeps one identity registered on the door station.
type registrar struct {
	ep       *endpoint
	user     string
	password string
	station  string // host:port of the door station
	expires  int    // requested Expires, seconds
	log      *slog.Logger

	callID string // RFC 3261 10.2: reuse the same Call-ID for all refreshes
	cseq   uint32
}

// run registers, refreshes before expiry, and retries with backoff on
// failure, until ctx is cancelled. On exit it sends an un-REGISTER
// (Expires: 0) so the station stops routing calls to us.
func (r *registrar) run(ctx context.Context) {
	backoff := 2 * time.Second

	for {
		granted, err := r.register(ctx, r.expires)
		var wait time.Duration
		if err != nil {
			r.log.Warn("register failed", "user", r.user, "err", err, "retry_in", backoff)
			wait = backoff
			backoff = min(backoff*2, 60*time.Second)
		} else {
			wait = refreshDelay(granted)
			r.log.Info("registered", "user", r.user, "granted_expires", granted, "refresh_in", wait)
			backoff = 2 * time.Second
		}

		select {
		case <-ctx.Done():
			// Use a fresh context: the parent one is already cancelled.
			uctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			if _, err := r.register(uctx, 0); err != nil {
				r.log.Warn("unregister failed", "user", r.user, "err", err)
			} else {
				r.log.Info("unregistered", "user", r.user)
			}
			cancel()
			return
		case <-time.After(wait):
		}
	}
}

// register sends one REGISTER (answering a digest challenge if needed) and
// returns the lifetime the station granted.
func (r *registrar) register(ctx context.Context, expires int) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if r.callID == "" {
		r.callID = sip.GenerateTagN(16) + "@butler"
		r.cseq = 1
	}

	var recipient sip.Uri
	if err := sip.ParseUri("sip:"+r.station, &recipient); err != nil {
		return 0, fmt.Errorf("parse station uri: %w", err)
	}

	aor := fmt.Sprintf("<sip:%s@%s>", r.user, recipient.Host)
	contact := fmt.Sprintf("<sip:%s@%s:%d>", r.user, r.ep.localIP, r.ep.port)

	req := sip.NewRequest(sip.REGISTER, recipient)
	req.AppendHeader(sip.NewHeader("From", aor+";tag="+sip.GenerateTagN(8)))
	req.AppendHeader(sip.NewHeader("To", aor))
	req.AppendHeader(sip.NewHeader("Call-ID", r.callID))
	req.AppendHeader(sip.NewHeader("CSeq", fmt.Sprintf("%d REGISTER", r.cseq)))
	req.AppendHeader(sip.NewHeader("Contact", contact))
	req.AppendHeader(sip.NewHeader("Expires", strconv.Itoa(expires)))
	req.AppendHeader(sip.NewHeader("Max-Forwards", "70"))
	req.SetTransport("UDP")

	res, err := r.ep.client.Do(ctx, req, sipgo.ClientRequestRegisterBuild)
	if err != nil {
		return 0, fmt.Errorf("send REGISTER: %w", err)
	}
	// ClientRequestRegisterBuild increments CSeq before sending; remember the
	// value actually used so the next refresh is strictly higher.
	r.cseq = req.CSeq().SeqNo

	if res.StatusCode == sip.StatusUnauthorized {
		// DoDigestAuth answers the WWW-Authenticate challenge: it adds an
		// Authorization header, bumps CSeq and resends.
		res, err = r.ep.client.DoDigestAuth(ctx, req, res, sipgo.DigestAuth{Username: r.user, Password: r.password})
		if err != nil {
			return 0, fmt.Errorf("send authenticated REGISTER: %w", err)
		}
		r.cseq = req.CSeq().SeqNo
	}

	if res.StatusCode != sip.StatusOK {
		return 0, fmt.Errorf("REGISTER rejected: %d %s", res.StatusCode, res.Reason)
	}
	if expires == 0 {
		return 0, nil
	}

	var contacts []string
	for _, h := range res.GetHeaders("Contact") {
		contacts = append(contacts, h.Value())
	}
	var expHdr string
	if h := res.GetHeader("Expires"); h != nil {
		expHdr = h.Value()
	}
	return grantedExpires(contacts, r.user, expHdr, expires), nil
}
