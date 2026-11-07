package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/sailesh/butler/internal/isapi"
)

// behaviour controls how the probe reacts to an incoming INVITE. Each mode
// exists to answer one of the open questions in the build plan (section 5).
type behaviour struct {
	answer      bool          // send 200 OK + SDP after answerAfter
	decline     bool          // send 603 Decline after answerAfter
	answerAfter time.Duration // how long to ring before answering/declining
	byeAfter    time.Duration // after answering, send BYE after this long (0 = never)
	byeDirect   bool          // send BYE straight to the station's Contact, skipping Record-Route
	maxRing     time.Duration // stop watching an unanswered call after this long
	rtpPort     int           // where we tell the station to send RTP
	videoPort   int           // where we tell it to send H.264 (0 = decline video)
	tone        bool          // after answering, send a 440 Hz test tone to the station
	isapiHangup bool          // ring, then end the call with ISAPI hangUp instead of SIP

	// isapi is the door station's ISAPI client (nil when -isapi is not set).
	// When present, the probe also logs callStatus around answers and BYEs.
	isapi *isapi.Client

	// media relays the answered call to a browser (-web mode; nil otherwise).
	media *mediaHub

	// rtpConn is the shared media socket on rtpPort (nil in tests that do
	// not exercise media). It is a resource rather than a behaviour, but
	// keeping it here avoids threading it through every constructor.
	rtpConn net.PacketConn
}

// endpoint is one local SIP socket (UA + server + client sharing a UDP port).
// In "shared" mode all four identities use one endpoint; in "separate" mode
// each identity gets its own, so we can see which the station prefers.
type endpoint struct {
	localIP string
	port    int
	users   map[string]int // SIP username -> button number

	ua      *sipgo.UserAgent
	server  *sipgo.Server
	client  *sipgo.Client
	dialogs *sipgo.DialogServerCache

	beh         behaviour
	log         *slog.Logger
	activeCalls *atomic.Int32 // shared across endpoints: calls currently ringing/answered
}

func newEndpoint(localIP string, port int, users map[string]int, beh behaviour, active *atomic.Int32, log *slog.Logger) (*endpoint, error) {
	ua, err := sipgo.NewUA(sipgo.WithUserAgent("butler-probe"), sipgo.WithUserAgentHostname(localIP))
	if err != nil {
		return nil, fmt.Errorf("new UA: %w", err)
	}
	srv, err := sipgo.NewServer(ua)
	if err != nil {
		return nil, fmt.Errorf("new server: %w", err)
	}
	// WithClientConnectionAddr makes outgoing requests leave from the same
	// socket the server listens on, so the station sees one stable source port
	// and its replies/INVITEs reach our listener.
	addr := net.JoinHostPort(localIP, strconv.Itoa(port))
	client, err := sipgo.NewClient(ua,
		sipgo.WithClientHostname(localIP),
		sipgo.WithClientPort(port),
		sipgo.WithClientConnectionAddr(addr),
	)
	if err != nil {
		return nil, fmt.Errorf("new client: %w", err)
	}

	ep := &endpoint{
		localIP: localIP, port: port, users: users,
		ua: ua, server: srv, client: client,
		beh: beh, log: log, activeCalls: active,
	}
	ep.dialogs = sipgo.NewDialogServerCache(client, sip.ContactHeader{
		Address: sip.Uri{Host: localIP, Port: port},
	})

	srv.OnInvite(ep.onInvite)
	srv.OnAck(ep.onAck)
	srv.OnBye(ep.onBye)
	srv.OnCancel(ep.onUnknownDialog) // CANCELs for live INVITEs are handled by sipgo's transaction layer
	srv.OnOptions(ep.onOK)
	srv.OnNotify(ep.onOK)
	srv.OnInfo(ep.onOK)
	srv.OnMessage(ep.onOK)
	srv.OnNoRoute(ep.onNoRoute)
	return ep, nil
}

// listen serves until ctx is cancelled. It blocks.
func (ep *endpoint) listen(ctx context.Context) error {
	addr := net.JoinHostPort(ep.localIP, strconv.Itoa(ep.port))
	err := ep.server.ListenAndServe(ctx, "udp", addr)
	if err != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("listen %s: %w", addr, err)
	}
	return nil
}

// onInvite handles a doorbell press. sipgo runs each request handler in its
// own goroutine, so blocking here for the life of the call is fine.
func (ep *endpoint) onInvite(req *sip.Request, tx sip.ServerTransaction) {
	user := req.Recipient.User
	if user == "" && req.To() != nil {
		user = req.To().Address.User
	}
	button, known := ep.users[user]
	callID := req.CallID().Value()
	log := ep.log.With("call_id", callID, "user", user, "button", button)

	concurrent := ep.activeCalls.Add(1)
	defer ep.activeCalls.Add(-1)
	log.Info("INVITE received", "known_identity", known, "from", req.From().Address.String(),
		"source", req.Source(), "calls_now_active", concurrent, "has_sdp", len(req.Body()) > 0)

	dlg, err := ep.dialogs.ReadInvite(req, tx)
	if err != nil {
		log.Error("cannot create dialog", "err", err)
		if rerr := tx.Respond(sip.NewResponseFromRequest(req, sip.StatusInternalServerError, "Server Error", nil)); rerr != nil {
			log.Error("respond 500 failed", "err", rerr)
		}
		return
	}
	defer dlg.Close()

	// Give each identity its own Contact so the station can address BYEs to
	// the right user if it cares.
	contact := &sip.ContactHeader{Address: sip.Uri{User: user, Host: ep.localIP, Port: ep.port}}
	if err := dlg.Respond(sip.StatusTrying, "Trying", nil, contact); err != nil {
		log.Error("respond 100 failed", "err", err)
		return
	}
	if err := dlg.Respond(sip.StatusRinging, "Ringing", nil, contact); err != nil {
		log.Error("respond 180 failed", "err", err)
		return
	}
	start := time.Now()
	log.Info("ringing")

	ctx := dlg.Context()
	switch {
	case ep.beh.isapiHangup:
		// Decision 0001 option C: SIP only detects the ring; we free the
		// station with ISAPI hangUp and expect it to CANCEL our INVITE.
		if !waitOrEnd(ctx, ep.beh.answerAfter) {
			log.Info("call ended before ISAPI hangUp", "after", time.Since(start), "cause", context.Cause(ctx))
			return
		}
		ep.isapiHangupAndWatch(ctx, log)
		return

	case ep.beh.decline:
		if !waitOrEnd(ctx, ep.beh.answerAfter) {
			log.Info("call ended before decline", "after", time.Since(start), "cause", context.Cause(ctx))
			return
		}
		if err := dlg.Respond(603, "Decline", nil, contact); err != nil {
			log.Error("respond 603 failed", "err", err)
			return
		}
		log.Info("declined with 603", "after", time.Since(start))
		return

	case ep.beh.answer:
		if !waitOrEnd(ctx, ep.beh.answerAfter) {
			log.Info("call ended before answer (visitor cancel or station timeout)",
				"after", time.Since(start), "cause", context.Cause(ctx))
			return
		}
		ep.answer(dlg, req, contact, log)
		return

	default:
		// Ring-only mode: never answer, just observe what the station does on
		// no-answer (Phase 0 question 4).
		if waitOrEnd(ctx, ep.beh.maxRing) {
			log.Warn("station sent nothing before max-ring elapsed; giving up locally",
				"after", time.Since(start))
			return
		}
		log.Info("unanswered call ended by station", "after", time.Since(start), "cause", context.Cause(ctx))
	}
}

// answer sends 200 OK with a minimal SDP, then optionally hangs up with BYE.
func (ep *endpoint) answer(dlg *sipgo.DialogServerSession, req *sip.Request, contact *sip.ContactHeader, log *slog.Logger) {
	sdp, err := buildAnswerSDP(req.Body(), ep.localIP, ep.beh.rtpPort, ep.beh.videoPort, time.Now().Unix())
	if err != nil {
		log.Error("cannot build SDP answer", "err", err)
		return
	}
	if err := dlg.Respond(sip.StatusOK, "OK", sdp, contact, sip.NewHeader("Content-Type", "application/sdp")); err != nil {
		log.Error("respond 200 failed", "err", err)
		return
	}
	answeredAt := time.Now()
	log.Info("answered with 200 OK + SDP", "rtp_port", ep.beh.rtpPort, "video_port", ep.beh.videoPort)
	if ep.beh.media != nil {
		if dest, err := remoteAudioAddr(req.Body()); err != nil {
			log.Error("no door audio address; browser talk disabled", "err", err)
		} else if id, err := ep.beh.media.callStarted(dest); err != nil {
			log.Error("browser talk disabled", "err", err)
		} else {
			defer ep.beh.media.callEnded(id)
		}
	}
	ep.logCallStatus(log, "after our 200 OK")

	ctx := dlg.Context()
	if ep.beh.tone {
		// The tone stops when this function returns: after our BYE, or when
		// the station ends the call.
		toneCtx, stopTone := context.WithCancel(ctx)
		defer stopTone()
		ep.startTone(toneCtx, req.Body(), log)
	}
	if ep.beh.byeAfter <= 0 {
		<-ctx.Done()
		log.Info("answered call ended by station", "duration", time.Since(answeredAt), "cause", context.Cause(ctx))
		return
	}
	if !waitOrEnd(ctx, ep.beh.byeAfter) {
		log.Info("answered call ended by station before our BYE", "duration", time.Since(answeredAt), "cause", context.Cause(ctx))
		return
	}
	byeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var byeErr error
	if ep.beh.byeDirect {
		byeErr = ep.sendDirectBye(byeCtx, dlg, contact, log)
	} else {
		byeErr = dlg.Bye(byeCtx)
	}
	if byeErr != nil {
		log.Error("BYE failed; still watching the call so we see how the station ends it",
			"err", byeErr, "direct", ep.beh.byeDirect)
		<-ctx.Done()
		log.Info("answered call ended by station", "duration", time.Since(answeredAt), "cause", context.Cause(ctx))
		return
	}
	log.Info("sent BYE", "duration", time.Since(answeredAt), "direct", ep.beh.byeDirect)
	ep.logCallStatus(log, "after our BYE")
}

// isapiHangupAndWatch sends ISAPI hangUp while the station is ringing us,
// then reports how (and how fast) the station ends the SIP side.
func (ep *endpoint) isapiHangupAndWatch(ctx context.Context, log *slog.Logger) {
	ep.logCallStatus(log, "before hangUp")

	// Use a fresh context: the dialog's context ends as soon as the station
	// cancels, which may happen while our HTTP request is still in flight.
	reqCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sent := time.Now()
	if err := ep.beh.isapi.CallSignal(reqCtx, isapi.CmdHangUp); err != nil {
		log.Error("ISAPI hangUp failed", "err", err, "took", time.Since(sent))
		return
	}
	log.Info("ISAPI hangUp accepted", "took", time.Since(sent))
	ep.logCallStatus(log, "right after hangUp")

	if waitOrEnd(ctx, 10*time.Second) {
		log.Warn("station did not end the SIP call within 10 s of hangUp")
	} else {
		log.Info("station ended the SIP call after hangUp",
			"after_hangup", time.Since(sent), "cause", context.Cause(ctx))
	}
	ep.logCallStatus(log, "after SIP end")
}

// logCallStatus records the station's ISAPI call status, raw body included,
// because the response format is not yet verified on the KV8413.
func (ep *endpoint) logCallStatus(log *slog.Logger, when string) {
	if ep.beh.isapi == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	status, raw, err := ep.beh.isapi.CallStatus(ctx)
	if err != nil {
		log.Warn("ISAPI callStatus failed", "when", when, "err", err)
		return
	}
	log.Info("ISAPI callStatus", "when", when, "status", status, "raw", string(bytes.TrimSpace(raw)))
}

// startTone sends the test tone to the audio address in the station's offer.
func (ep *endpoint) startTone(ctx context.Context, offer []byte, log *slog.Logger) {
	if ep.beh.rtpConn == nil {
		log.Error("cannot send tone: no RTP socket")
		return
	}
	dest, err := remoteAudioAddr(offer)
	if err != nil {
		log.Error("cannot send tone", "err", err)
		return
	}
	go func() {
		if err := sendTone(ctx, ep.beh.rtpConn, dest, log); err != nil {
			log.Error("test tone failed", "err", err)
		}
	}()
}

// sendDirectBye sends BYE straight to the station's Contact (its intercom
// UA on 5060) with no Route header. sipgo's dlg.Bye follows the
// Record-Route via the station's 5065 proxy, which the KV8413 silently
// ignored in session 2 (docs/sip-findings.md, Q6). This tests whether
// skipping the proxy works.
func (ep *endpoint) sendDirectBye(ctx context.Context, dlg *sipgo.DialogServerSession, contact *sip.ContactHeader, log *slog.Logger) error {
	invite, res := dlg.InviteRequest, dlg.InviteResponse
	target := invite.Contact()
	if target == nil || res == nil {
		return fmt.Errorf("dialog has no remote contact or 200 OK")
	}

	bye := sip.NewRequest(sip.BYE, target.Address)
	// Our side of the dialog is the To of the INVITE (with our tag); the
	// station's side is the From (with its tag).
	from := res.To().AsFrom()
	to := invite.From().AsTo()
	bye.AppendHeader(&from)
	bye.AppendHeader(&to)
	bye.AppendHeader(sip.HeaderClone(invite.CallID()))
	bye.AppendHeader(&sip.CSeqHeader{SeqNo: invite.CSeq().SeqNo + 1, MethodName: sip.BYE})
	bye.AppendHeader(sip.HeaderClone(contact))
	bye.SetTransport("UDP")
	bye.SetDestination(target.Address.HostPort())

	resp, err := ep.client.Do(ctx, bye)
	if err != nil {
		return fmt.Errorf("direct BYE to %s: %w", target.Address.HostPort(), err)
	}
	if resp.StatusCode != sip.StatusOK {
		return fmt.Errorf("direct BYE rejected: %d %s", resp.StatusCode, resp.Reason)
	}
	log.Info("direct BYE accepted", "target", target.Address.HostPort())
	return nil
}

func (ep *endpoint) onAck(req *sip.Request, tx sip.ServerTransaction) {
	if err := ep.dialogs.ReadAck(req, tx); err != nil {
		ep.log.Warn("ACK did not match a dialog", "call_id", req.CallID().Value(), "err", err)
		return
	}
	ep.log.Info("ACK received", "call_id", req.CallID().Value())
}

func (ep *endpoint) onBye(req *sip.Request, tx sip.ServerTransaction) {
	if err := ep.dialogs.ReadBye(req, tx); err != nil {
		ep.log.Warn("BYE for unknown dialog", "call_id", req.CallID().Value(), "err", err)
		ep.onUnknownDialog(req, tx)
		return
	}
	ep.log.Info("BYE received from station", "call_id", req.CallID().Value())
}

// onUnknownDialog replies 481 as RFC 3261 requires for requests that do not
// match any dialog or transaction.
func (ep *endpoint) onUnknownDialog(req *sip.Request, tx sip.ServerTransaction) {
	res := sip.NewResponseFromRequest(req, sip.StatusCallTransactionDoesNotExists, "Call/Transaction Does Not Exist", nil)
	if err := tx.Respond(res); err != nil {
		ep.log.Error("respond 481 failed", "method", req.Method, "err", err)
	}
}

// onOK accepts keep-alives and informational requests so the station does
// not mark us dead. They are all visible in the raw trace.
func (ep *endpoint) onOK(req *sip.Request, tx sip.ServerTransaction) {
	ep.log.Info("request received", "method", req.Method, "call_id", req.CallID().Value())
	if err := tx.Respond(sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil)); err != nil {
		ep.log.Error("respond 200 failed", "method", req.Method, "err", err)
	}
}

func (ep *endpoint) onNoRoute(req *sip.Request, tx sip.ServerTransaction) {
	ep.log.Warn("unhandled SIP method", "method", req.Method, "call_id", req.CallID().Value())
	if err := tx.Respond(sip.NewResponseFromRequest(req, sip.StatusNotImplemented, "Not Implemented", nil)); err != nil {
		ep.log.Error("respond 501 failed", "method", req.Method, "err", err)
	}
}

// waitOrEnd waits for d, returning true if the time elapsed and false if ctx
// ended first (e.g. the visitor cancelled).
func waitOrEnd(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}
