package door

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

// registrar keeps one button identity registered on the door.
//
// The KV8413 accepts a plain REGISTER without asking for a password, even
// with a registration password set on the door (docs/kv8413-findings.md
// §2.1), so there is no digest authentication here.
type registrar struct {
	client  *sipgo.Client
	user    string // the button identity, e.g. 10010110001
	station sip.Uri
	contact string // our Contact for this identity
	expires int    // requested lifetime in seconds
	log     *slog.Logger

	callID string // RFC 3261 §10.2: one Call-ID for all refreshes
	cseq   uint32
	ok     bool // last attempt succeeded; changes are logged at Info
}

// run registers, refreshes before expiry, and retries with backoff, until
// ctx ends. It then un-registers (Expires: 0) so the door stops calling us.
func (r *registrar) run(ctx context.Context) {
	backoff := 2 * time.Second
	for {
		granted, err := r.register(ctx, r.expires)
		var wait time.Duration
		if err != nil {
			r.log.Warn("register failed", "user", r.user, "err", err, "retry_in", backoff)
			r.ok = false
			wait = backoff
			backoff = min(backoff*2, 60*time.Second)
		} else {
			wait = refreshDelay(granted)
			level := slog.LevelDebug // refreshes are routine
			if !r.ok {
				level = slog.LevelInfo
			}
			r.log.Log(ctx, level, "registered", "user", r.user, "granted_expires", granted, "refresh_in", wait)
			r.ok = true
			backoff = 2 * time.Second
		}

		select {
		case <-ctx.Done():
			// A fresh context: the parent is already cancelled.
			uctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			if _, err := r.register(uctx, 0); err != nil {
				r.log.Warn("unregister failed", "user", r.user, "err", err)
			}
			cancel()
			return
		case <-time.After(wait):
		}
	}
}

// register sends one REGISTER and returns the lifetime the door granted.
func (r *registrar) register(ctx context.Context, expires int) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if r.callID == "" {
		r.callID = sip.GenerateTagN(16) + "@butler"
		r.cseq = 1
	}
	aor := fmt.Sprintf("<sip:%s@%s>", r.user, r.station.Host)

	req := sip.NewRequest(sip.REGISTER, r.station)
	req.AppendHeader(sip.NewHeader("From", aor+";tag="+sip.GenerateTagN(8)))
	req.AppendHeader(sip.NewHeader("To", aor))
	req.AppendHeader(sip.NewHeader("Call-ID", r.callID))
	req.AppendHeader(sip.NewHeader("CSeq", fmt.Sprintf("%d REGISTER", r.cseq)))
	req.AppendHeader(sip.NewHeader("Contact", r.contact))
	req.AppendHeader(sip.NewHeader("Expires", strconv.Itoa(expires)))
	req.AppendHeader(sip.NewHeader("Max-Forwards", "70"))
	req.SetTransport("UDP")

	res, err := r.client.Do(ctx, req, sipgo.ClientRequestRegisterBuild)
	if err != nil {
		return 0, fmt.Errorf("send REGISTER: %w", err)
	}
	// ClientRequestRegisterBuild increments CSeq before sending; remember the
	// value used so the next refresh is strictly higher.
	r.cseq = req.CSeq().SeqNo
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

var contactExpiresRe = regexp.MustCompile(`(?i);\s*expires\s*=\s*(\d+)`)

// grantedExpires works out how long the registrar accepted our binding for.
//
// RFC 3261 §10.2.4: the 200 OK lists bindings with an "expires" param on each
// Contact; a registrar may also (or instead) send an Expires header. Our own
// Contact's param wins, then the header, then what we asked for (the KV8413
// sends neither, and keeps the binding for what we asked).
func grantedExpires(contacts []string, ourUser string, expiresHeader string, requested int) int {
	for _, c := range contacts {
		for _, entry := range strings.Split(c, ",") {
			if !strings.Contains(entry, "sip:"+ourUser+"@") {
				continue
			}
			if m := contactExpiresRe.FindStringSubmatch(entry); m != nil {
				if n, err := strconv.Atoi(m[1]); err == nil {
					return n
				}
			}
		}
	}
	if n, err := strconv.Atoi(strings.TrimSpace(expiresHeader)); err == nil {
		return n
	}
	return requested
}

// refreshDelay schedules the re-REGISTER at 60% of the granted lifetime,
// never below 5 s so a registrar granting "1" cannot make us spin.
func refreshDelay(granted int) time.Duration {
	return max(time.Duration(granted)*time.Second*6/10, 5*time.Second)
}
