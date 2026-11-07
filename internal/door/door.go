// Package door talks to a Hikvision KV8413 villa door station over its
// private SIP dialect. It registers the button identities, reports rings,
// answers with the door's own SDP attributes copied (needed for two-way
// audio), hangs up, and carries the call's RTP.
//
// Everything here was proven at the real door; see docs/kv8413-findings.md.
package door

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

// DefaultButtons are the KV8413's identities for buttons 1 to 4.
var DefaultButtons = []string{"10010110001", "10010110002", "10010110003", "10010110004"}

// Config describes the door and our side of the connection.
type Config struct {
	Station   string   // the door's SIP server, host:port (port 5065)
	LocalIP   string   // our LAN IP: bind address, Contact and SDP
	SIPPort   int      // our SIP UDP port; default 5060
	AudioPort int      // our RTP port for audio; default 40000
	VideoPort int      // our RTP port for video; default AudioPort+2
	Buttons   []string // SIP identities in button order; default DefaultButtons
	Expires   int      // requested registration lifetime in seconds; default 300
	// RingTimeout is a safety net in case the door never ends an unanswered
	// call. The door itself sends CANCEL at its ring limit (65 s here).
	RingTimeout time.Duration // default 70 s
	Log         *slog.Logger
}

// EventKind says what happened to a call.
type EventKind int

const (
	Ringing EventKind = iota + 1 // a button was pressed
	Ended                        // the call is over; see Event.Reason
)

func (k EventKind) String() string {
	switch k {
	case Ringing:
		return "ringing"
	case Ended:
		return "ended"
	}
	return "unknown"
}

// EndReason says why a call ended.
type EndReason string

const (
	EndCancelled  EndReason = "cancelled"   // unanswered: the visitor gave up or the door's ring limit passed
	EndDoorHangup EndReason = "door-hangup" // the door sent BYE: a button press or its 300 s talk limit
	EndHangup     EndReason = "hangup"      // we hung up
	EndTimeout    EndReason = "timeout"     // our RingTimeout fired before the door ended the call
	EndFailed     EndReason = "failed"      // answering failed
	EndShutdown   EndReason = "shutdown"    // butler stopped during the call
)

// Event is a change in the door's call. Answering is not an event: Answer
// returning nil is the confirmation.
type Event struct {
	Kind   EventKind
	CallID string
	Button int       // 1 to 4
	Reason EndReason // set when Kind is Ended
}

// Handler receives the door's events and, during an answered call, its RTP
// packets. Methods are called from the door's goroutines: they must return
// quickly, must not keep pkt, and must not call back into the Door from
// DoorEvent.
type Handler interface {
	DoorEvent(Event)
	DoorAudio(pkt []byte)
	DoorVideo(pkt []byte)
}

var (
	ErrNoCall      = errors.New("no such call")
	ErrNotRinging  = errors.New("call is not ringing")
	ErrNotAnswered = errors.New("call is not answered")
)

// Door is the connection to one door station. Create it with New, then Run.
type Door struct {
	cfg       Config
	station   sip.Uri
	stationIP net.IP
	users     map[string]int // SIP identity -> button
	h         Handler
	log       *slog.Logger

	ua      *sipgo.UserAgent
	server  *sipgo.Server
	client  *sipgo.Client
	dialogs *sipgo.DialogServerCache

	closing chan struct{} // closed when Run stops; ends the active call

	mu        sync.Mutex
	call      *call          // the one call, nil when idle
	audioConn net.PacketConn // set while Run is running
}

// call is the state of the current call. The INVITE handler goroutine owns
// the SIP dialog; other goroutines reach it through requests.
type call struct {
	id       string
	button   int
	requests chan request
	done     chan struct{} // closed when the call is over

	// Media state, guarded by Door.mu, set once answered.
	answered         bool
	dest             *net.UDPAddr // the door's audio address from its offer
	ssrc             uint32
	seq              uint16
	ts               uint32
	marker           bool       // first talk packet of the call (RFC 3551 §4.1)
	audioIn, videoIn seqCounter // the door's packets, for the end-of-call log line
}

type request struct {
	answer bool // false means hang up
	reply  chan error
}

// New checks the configuration and prepares the SIP stack. h receives events
// and media.
func New(cfg Config, h Handler) (*Door, error) {
	cfg = withDefaults(cfg)
	var station sip.Uri
	if err := sip.ParseUri("sip:"+cfg.Station, &station); err != nil || station.Port == 0 {
		return nil, fmt.Errorf("door address %q must be host:port", cfg.Station)
	}
	stationIP, err := net.ResolveIPAddr("ip4", station.Host)
	if err != nil {
		return nil, fmt.Errorf("resolve door address: %w", err)
	}
	if net.ParseIP(cfg.LocalIP) == nil {
		return nil, fmt.Errorf("local IP %q is not an IP address", cfg.LocalIP)
	}
	users := make(map[string]int, len(cfg.Buttons))
	for i, u := range cfg.Buttons {
		users[u] = i + 1
	}

	ua, err := sipgo.NewUA(sipgo.WithUserAgent("butler"), sipgo.WithUserAgentHostname(cfg.LocalIP))
	if err != nil {
		return nil, fmt.Errorf("new SIP user agent: %w", err)
	}
	srv, err := sipgo.NewServer(ua)
	if err != nil {
		ua.Close()
		return nil, fmt.Errorf("new SIP server: %w", err)
	}
	// Requests leave from the socket we listen on, so the door sees one
	// stable source port and its replies and INVITEs reach our listener.
	client, err := sipgo.NewClient(ua,
		sipgo.WithClientHostname(cfg.LocalIP),
		sipgo.WithClientPort(cfg.SIPPort),
		sipgo.WithClientConnectionAddr(hostPort(cfg.LocalIP, cfg.SIPPort)),
	)
	if err != nil {
		ua.Close()
		return nil, fmt.Errorf("new SIP client: %w", err)
	}

	d := &Door{cfg: cfg, station: station, stationIP: stationIP.IP, users: users, h: h, log: cfg.Log,
		ua: ua, server: srv, client: client, closing: make(chan struct{})}
	d.dialogs = sipgo.NewDialogServerCache(client, sip.ContactHeader{Address: sip.Uri{Host: cfg.LocalIP, Port: cfg.SIPPort}})

	srv.OnInvite(d.onInvite)
	srv.OnAck(d.onAck)
	srv.OnBye(d.onBye)
	srv.OnCancel(d.onUnknownDialog) // CANCELs for live INVITEs are handled by sipgo's transaction layer
	srv.OnOptions(d.onOK)
	srv.OnNotify(d.onOK)
	srv.OnInfo(d.onOK)
	srv.OnMessage(d.onOK) // e.g. the door's <sipMsg> control messages (findings §2.7)
	srv.OnNoRoute(d.onNoRoute)
	return d, nil
}

func withDefaults(c Config) Config {
	if c.SIPPort == 0 {
		c.SIPPort = 5060
	}
	if c.AudioPort == 0 {
		c.AudioPort = 40000
	}
	if c.VideoPort == 0 {
		c.VideoPort = c.AudioPort + 2 // RTP convention: even ports, RTCP on +1
	}
	if len(c.Buttons) == 0 {
		c.Buttons = DefaultButtons
	}
	if c.Expires == 0 {
		c.Expires = 300
	}
	if c.RingTimeout == 0 {
		c.RingTimeout = 70 * time.Second
	}
	if c.Log == nil {
		c.Log = slog.New(slog.DiscardHandler)
	}
	return c
}

func hostPort(ip string, port int) string { return net.JoinHostPort(ip, strconv.Itoa(port)) }

// Run listens, keeps every button registered and handles calls until ctx
// ends. Then it un-registers and closes its sockets.
func (d *Door) Run(ctx context.Context) error {
	defer d.ua.Close()
	sipConn, err := net.ListenPacket("udp", hostPort(d.cfg.LocalIP, d.cfg.SIPPort))
	if err != nil {
		return fmt.Errorf("listen SIP: %w", err)
	}
	audioConn, err := net.ListenPacket("udp", hostPort(d.cfg.LocalIP, d.cfg.AudioPort))
	if err != nil {
		sipConn.Close()
		return fmt.Errorf("listen audio RTP: %w", err)
	}
	videoConn, err := net.ListenPacket("udp", hostPort(d.cfg.LocalIP, d.cfg.VideoPort))
	if err != nil {
		sipConn.Close()
		audioConn.Close()
		return fmt.Errorf("listen video RTP: %w", err)
	}
	d.mu.Lock()
	d.audioConn = audioConn
	d.mu.Unlock()

	var sockets sync.WaitGroup
	serveErr := make(chan error, 1)
	sockets.Go(func() {
		if err := d.server.ServeUDP(sipConn); err != nil && !errors.Is(err, net.ErrClosed) {
			serveErr <- fmt.Errorf("serve SIP: %w", err)
		}
	})
	sockets.Go(func() { d.readMedia(audioConn, "audio", d.h.DoorAudio) })
	sockets.Go(func() { d.readMedia(videoConn, "video", d.h.DoorVideo) })
	// Give sipgo a moment to adopt the socket before the client sends from
	// it. If it isn't ready, the first REGISTER fails and is retried.
	time.Sleep(100 * time.Millisecond)

	regCtx, stopRegistering := context.WithCancel(ctx)
	defer stopRegistering()
	var registrars sync.WaitGroup
	for _, user := range d.cfg.Buttons {
		r := &registrar{client: d.client, user: user, station: d.station, expires: d.cfg.Expires, log: d.log,
			contact: fmt.Sprintf("<sip:%s@%s>", user, hostPort(d.cfg.LocalIP, d.cfg.SIPPort))}
		registrars.Go(func() { r.run(regCtx) })
	}
	d.log.Info("door connected", "door", d.cfg.Station, "buttons", len(d.cfg.Buttons))

	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-serveErr:
	}
	// End the active call first, while the SIP socket is still open, so the
	// door isn't left holding a call for up to 300 s.
	close(d.closing)
	d.mu.Lock()
	active := d.call
	d.mu.Unlock()
	if active != nil {
		select {
		case <-active.done:
		case <-time.After(6 * time.Second):
			d.log.Warn("the active call did not end in time")
		}
	}
	stopRegistering()
	registrars.Wait() // the un-REGISTERs still need the SIP socket

	d.mu.Lock()
	d.audioConn = nil
	d.mu.Unlock()
	sipConn.Close()
	audioConn.Close()
	videoConn.Close()
	sockets.Wait()
	return runErr
}

// Answer answers the ringing call. It returns once the door has
// acknowledged our 200 OK (sipgo waits for the ACK; the KV8413 sends it
// within ~20 ms), so media is flowing when it returns nil.
func (d *Door) Answer(ctx context.Context, callID string) error {
	return d.request(ctx, callID, true)
}

// Hangup ends the answered call. Ringing calls can't be hung up: they end
// when the visitor or the door gives up, so other people can still answer.
func (d *Door) Hangup(ctx context.Context, callID string) error {
	return d.request(ctx, callID, false)
}

func (d *Door) request(ctx context.Context, callID string, answer bool) error {
	d.mu.Lock()
	c := d.call
	d.mu.Unlock()
	if c == nil || c.id != callID {
		return ErrNoCall
	}
	r := request{answer: answer, reply: make(chan error, 1)}
	select {
	case c.requests <- r:
	case <-c.done:
		return ErrNoCall
	case <-ctx.Done():
		return ctx.Err()
	}
	// Once the call goroutine has the request it always replies. Waiting for
	// that rather than ctx keeps the caller's view in step with the door's:
	// an answer that went through is never reported as failed.
	return <-r.reply
}

// onInvite handles a button press for the whole life of the call. sipgo runs
// each request handler in its own goroutine, so blocking here is fine.
func (d *Door) onInvite(req *sip.Request, tx sip.ServerTransaction) {
	if !d.fromDoor(req.Source()) {
		d.log.Warn("INVITE not from the door; refused", "source", req.Source())
		d.respond(tx, req, sip.StatusForbidden, "Forbidden")
		return
	}
	user := req.Recipient.User
	if user == "" && req.To() != nil {
		user = req.To().Address.User
	}
	button, known := d.users[user]
	if !known {
		d.log.Warn("INVITE for an unknown identity", "user", user)
		d.respond(tx, req, sip.StatusNotFound, "Not Found")
		return
	}
	c := &call{id: req.CallID().Value(), button: button, requests: make(chan request), done: make(chan struct{})}
	log := d.log.With("call_id", c.id, "button", button)

	d.mu.Lock()
	busy := d.call != nil
	if !busy {
		d.call = c
	}
	d.mu.Unlock()
	if busy {
		// The door ends its own call before ringing again, so this is
		// unexpected; one call at a time keeps things simple.
		log.Warn("INVITE while another call is active; busy")
		d.respond(tx, req, sip.StatusBusyHere, "Busy Here")
		return
	}

	reason := EndFailed
	rang := false
	// finish ends the call for us: frees the slot and reports Ended. It runs
	// once, either explicitly below or on an early return.
	var once sync.Once
	finish := func() {
		once.Do(func() {
			d.mu.Lock()
			d.call = nil
			d.mu.Unlock()
			close(c.done)
			if rang {
				d.mu.Lock()
				a, v := c.audioIn, c.videoIn
				d.mu.Unlock()
				if a.packets > 0 || v.packets > 0 {
					// Lost video packets freeze the picture until the door's
					// next keyframe (every 2 s by default).
					log.Info("call media from the door",
						"audio_packets", a.packets, "audio_lost", a.lost,
						"video_packets", v.packets, "video_lost", v.lost, "video_late_or_duplicate", v.unordered)
				}
				log.Info("call ended", "reason", reason)
				d.h.DoorEvent(Event{Kind: Ended, CallID: c.id, Button: button, Reason: reason})
			}
		})
	}
	defer finish()

	dlg, err := d.dialogs.ReadInvite(req, tx)
	if err != nil {
		log.Error("cannot create dialog", "err", err)
		d.respond(tx, req, sip.StatusInternalServerError, "Server Error")
		return
	}
	defer dlg.Close()

	// Each identity gets its own Contact, so the door's BYE names the button.
	contact := &sip.ContactHeader{Address: sip.Uri{User: user, Host: d.cfg.LocalIP, Port: d.cfg.SIPPort}}
	if err := dlg.Respond(sip.StatusTrying, "Trying", nil, contact); err != nil {
		log.Error("respond 100 failed", "err", err)
		return
	}
	if err := dlg.Respond(sip.StatusRinging, "Ringing", nil, contact); err != nil {
		log.Error("respond 180 failed", "err", err)
		return
	}
	rang = true
	log.Info("ringing")
	d.h.DoorEvent(Event{Kind: Ringing, CallID: c.id, Button: button})
	var reject bool
	reason, reject = d.ring(dlg, req, c, contact, log)
	if reject {
		// Ends the door's INVITE so it stops ringing the visitor. Sent on
		// the transaction directly: dlg.Respond would wait up to 32 s for an
		// ACK the door may never send (findings §2.4).
		d.respond(tx, req, sip.StatusTemporarilyUnavailable, "Temporarily Unavailable")
	}
	finish()
}

// fromDoor reports whether a SIP source address ("ip:port") is the door.
func (d *Door) fromDoor(source string) bool {
	host, _, err := net.SplitHostPort(source)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.Equal(d.stationIP)
}

// ring waits for the call to be answered or to end. It returns why it
// ended, and whether onInvite must still send a final response to stop the
// door ringing the visitor.
func (d *Door) ring(dlg *sipgo.DialogServerSession, req *sip.Request, c *call, contact *sip.ContactHeader, log *slog.Logger) (EndReason, bool) {
	ctx := dlg.Context() // ends when the door sends CANCEL
	timer := time.NewTimer(d.cfg.RingTimeout)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return EndCancelled, false
		case <-d.closing:
			return EndShutdown, true
		case <-timer.C:
			log.Warn("door never ended the unanswered call; giving up", "after", d.cfg.RingTimeout)
			return EndTimeout, true
		case r := <-c.requests:
			if !r.answer {
				r.reply <- ErrNotAnswered
				continue
			}
			sent, err := d.answer(dlg, req, c, contact)
			r.reply <- err
			if err == nil {
				log.Info("answered")
				return d.talk(dlg, c, contact, log), false
			}
			log.Error("answer failed", "err", err)
			if !sent {
				return EndFailed, true // the door is still ringing: end it
			}
			// The 200 OK went out but the door never acknowledged it. It
			// may think the call is up, so hang up there too.
			if err := d.hangUp(dlg, contact); err != nil {
				log.Error("BYE after a failed answer failed", "err", err)
			}
			return EndFailed, false
		}
	}
}

// talk waits for either side to hang up.
func (d *Door) talk(dlg *sipgo.DialogServerSession, c *call, contact *sip.ContactHeader, log *slog.Logger) EndReason {
	ctx := dlg.Context() // ends when the door sends BYE
	for {
		select {
		case <-ctx.Done():
			return EndDoorHangup
		case <-d.closing:
			if err := d.hangUp(dlg, contact); err != nil {
				log.Error("BYE on shutdown failed", "err", err)
			}
			return EndShutdown
		case r := <-c.requests:
			if r.answer {
				r.reply <- ErrNotRinging
				continue
			}
			err := d.hangUp(dlg, contact)
			r.reply <- err
			if err != nil {
				// Media stops either way; the door ends its side at its talk limit.
				log.Error("BYE failed", "err", err)
			}
			return EndHangup
		}
	}
}

func (d *Door) hangUp(dlg *sipgo.DialogServerSession, contact *sip.ContactHeader) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return d.sendDirectBye(ctx, dlg, contact)
}

// answer sends 200 OK with the door's attributes copied and starts media.
// sent reports whether the 200 OK was put on the wire, even if the door
// then never acknowledged it.
func (d *Door) answer(dlg *sipgo.DialogServerSession, req *sip.Request, c *call, contact *sip.ContactHeader) (sent bool, err error) {
	body, err := answerSDP(req.Body(), d.cfg.LocalIP, d.cfg.AudioPort, d.cfg.VideoPort, time.Now().Unix())
	if err != nil {
		return false, fmt.Errorf("SDP answer: %w", err)
	}
	dest, err := d.doorAudioAddr(req.Body())
	if err != nil {
		return false, err
	}
	ids, err := randomRTPIDs()
	if err != nil {
		return false, err
	}

	// Media state is set before the 200 OK because the door starts sending
	// as soon as it has it.
	d.mu.Lock()
	c.answered, c.dest, c.ssrc, c.seq, c.ts, c.marker = true, dest, ids.ssrc, ids.seq, 0, true
	d.mu.Unlock()
	if err := dlg.Respond(sip.StatusOK, "OK", body, contact, sip.NewHeader("Content-Type", "application/sdp")); err != nil {
		d.mu.Lock()
		c.answered = false
		d.mu.Unlock()
		return true, fmt.Errorf("send 200 OK: %w", err)
	}
	return true, nil
}

// doorAudioAddr is where our audio goes. It must be the door itself: the
// microphone must never be sent anywhere else.
func (d *Door) doorAudioAddr(offer []byte) (*net.UDPAddr, error) {
	s, err := audioAddr(offer)
	if err != nil {
		return nil, err
	}
	addr, err := net.ResolveUDPAddr("udp", s)
	if err != nil {
		return nil, fmt.Errorf("door audio address: %w", err)
	}
	if !addr.IP.Equal(d.stationIP) {
		return nil, fmt.Errorf("offer asks for audio at %s, which is not the door (%s)", addr.IP, d.stationIP)
	}
	return addr, nil
}

// sendDirectBye sends BYE straight to the door's Contact (its intercom UA
// on 5060) with no Route header. A BYE through the Record-Route proxy on
// 5065 is ignored by the KV8413 (docs/kv8413-findings.md §2.4).
func (d *Door) sendDirectBye(ctx context.Context, dlg *sipgo.DialogServerSession, contact *sip.ContactHeader) error {
	invite, res := dlg.InviteRequest, dlg.InviteResponse
	target := invite.Contact()
	if target == nil || res == nil {
		return fmt.Errorf("dialog has no remote contact or 200 OK")
	}
	bye := sip.NewRequest(sip.BYE, target.Address)
	// Our side of the dialog is the INVITE's To (with our tag); the door's
	// side is its From.
	from := res.To().AsFrom()
	to := invite.From().AsTo()
	bye.AppendHeader(&from)
	bye.AppendHeader(&to)
	bye.AppendHeader(sip.HeaderClone(invite.CallID()))
	bye.AppendHeader(&sip.CSeqHeader{SeqNo: invite.CSeq().SeqNo + 1, MethodName: sip.BYE})
	bye.AppendHeader(sip.HeaderClone(contact))
	bye.SetTransport("UDP")
	bye.SetDestination(target.Address.HostPort())

	resp, err := d.client.Do(ctx, bye)
	if err != nil {
		return fmt.Errorf("BYE to %s: %w", target.Address.HostPort(), err)
	}
	if resp.StatusCode != sip.StatusOK {
		return fmt.Errorf("BYE rejected: %d %s", resp.StatusCode, resp.Reason)
	}
	return nil
}

func (d *Door) onAck(req *sip.Request, tx sip.ServerTransaction) {
	if err := d.dialogs.ReadAck(req, tx); err != nil {
		d.log.Debug("ACK did not match a dialog", "call_id", req.CallID().Value(), "err", err)
	}
}

func (d *Door) onBye(req *sip.Request, tx sip.ServerTransaction) {
	if err := d.dialogs.ReadBye(req, tx); err != nil {
		d.log.Debug("BYE for an unknown dialog", "call_id", req.CallID().Value(), "err", err)
		d.onUnknownDialog(req, tx)
	}
}

// onUnknownDialog replies 481, as RFC 3261 requires for requests that match
// no dialog or transaction.
func (d *Door) onUnknownDialog(req *sip.Request, tx sip.ServerTransaction) {
	d.respond(tx, req, sip.StatusCallTransactionDoesNotExists, "Call/Transaction Does Not Exist")
}

// onOK accepts keep-alives and informational requests so the door does not
// mark us dead.
func (d *Door) onOK(req *sip.Request, tx sip.ServerTransaction) {
	d.log.Debug("SIP request accepted", "method", req.Method)
	d.respond(tx, req, sip.StatusOK, "OK")
}

func (d *Door) onNoRoute(req *sip.Request, tx sip.ServerTransaction) {
	d.log.Warn("unhandled SIP method", "method", req.Method)
	d.respond(tx, req, sip.StatusNotImplemented, "Not Implemented")
}

func (d *Door) respond(tx sip.ServerTransaction, req *sip.Request, code int, reason string) {
	if err := tx.Respond(sip.NewResponseFromRequest(req, code, reason, nil)); err != nil {
		d.log.Error("SIP response failed", "method", req.Method, "status", code, "err", err)
	}
}
