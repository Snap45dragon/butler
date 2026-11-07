package door

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

// fakeDoor behaves like the KV8413 as far as this package relies on it
// (docs/kv8413-findings.md): it accepts REGISTER without a password, rings
// with its real SDP offer, adds a Record-Route to a proxy that silently drops
// BYEs (the door's 5065 proxy does), and sends and receives RTP.
type fakeDoor struct {
	addr    string // SIP listener, 127.0.0.1:port
	client  *sipgo.Client
	dialogs *sipgo.DialogClientCache
	rtp     net.PacketConn // the door's audio RTP socket

	mu       sync.Mutex
	contacts map[string]sip.Uri // identity -> registered Contact
	unregs   map[string]bool    // identities that sent Expires: 0
	byes     chan string        // Call-IDs of BYEs received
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

func startFakeDoor(t *testing.T, ctx context.Context) *fakeDoor {
	t.Helper()
	SetTrace(io.Discard) // sipgo's trace globals must be set before any socket exists
	port := freeUDPPort(t)
	fd := &fakeDoor{
		addr:     fmt.Sprintf("127.0.0.1:%d", port),
		contacts: map[string]sip.Uri{},
		unregs:   map[string]bool{},
		byes:     make(chan string, 4),
	}
	var err error
	if fd.rtp, err = net.ListenPacket("udp", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fd.rtp.Close() })

	ua, err := sipgo.NewUA(sipgo.WithUserAgent("HKVS/2.0"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ua.Close() })
	srv, err := sipgo.NewServer(ua)
	if err != nil {
		t.Fatal(err)
	}
	fd.client, err = sipgo.NewClient(ua, sipgo.WithClientHostname("127.0.0.1"), sipgo.WithClientPort(port),
		sipgo.WithClientConnectionAddr(fd.addr))
	if err != nil {
		t.Fatal(err)
	}
	fd.dialogs = sipgo.NewDialogClientCache(fd.client,
		sip.ContactHeader{Address: sip.Uri{User: "10010100000", Host: "127.0.0.1", Port: port}})

	srv.OnRegister(func(req *sip.Request, tx sip.ServerTransaction) {
		user := req.To().Address.User
		fd.mu.Lock()
		fd.contacts[user] = req.Contact().Address
		if h := req.GetHeader("Expires"); h != nil && h.Value() == "0" {
			fd.unregs[user] = true
		}
		fd.mu.Unlock()
		_ = tx.Respond(sip.NewResponseFromRequest(req, sip.StatusOK, "OK", nil))
	})
	srv.OnBye(func(req *sip.Request, tx sip.ServerTransaction) {
		if err := fd.dialogs.ReadBye(req, tx); err != nil {
			t.Errorf("fake door got a BYE for an unknown dialog: %v", err)
			return
		}
		fd.byes <- req.CallID().Value()
	})
	go func() { _ = srv.ListenAndServe(ctx, "udp", fd.addr) }()
	time.Sleep(100 * time.Millisecond)
	return fd
}

// offer is the real door's SDP with its address and audio port swapped for
// the fake's.
func (fd *fakeDoor) offer(ip string) []byte {
	port := fd.rtp.LocalAddr().(*net.UDPAddr).Port
	s := strings.ReplaceAll(stationOffer, "192.0.2.10", ip)
	return []byte(strings.Replace(s, "m=audio 9654", fmt.Sprintf("m=audio %d", port), 1))
}

// ring presses a button: an INVITE to that identity's registered Contact.
// With deadProxy, the INVITE carries a Record-Route to a proxy that drops
// everything, like the KV8413's 5065 proxy drops our BYE.
func (fd *fakeDoor) ring(t *testing.T, ctx context.Context, user string, body []byte, deadProxy bool) *sipgo.DialogClientSession {
	t.Helper()
	fd.mu.Lock()
	target, ok := fd.contacts[user]
	fd.mu.Unlock()
	if !ok {
		target = fd.anyContact(t, user)
	}
	headers := []sip.Header{sip.NewHeader("Content-Type", "application/sdp")}
	if deadProxy {
		headers = append(headers, sip.NewHeader("Record-Route", fmt.Sprintf("<sip:127.0.0.1:%d;lr>", freeUDPPort(t))))
	}
	dlg, err := fd.dialogs.Invite(ctx, target, body, headers...)
	if err != nil {
		t.Fatalf("INVITE: %v", err)
	}
	return dlg
}

// anyContact addresses an identity that never registered, at the host and
// port another identity registered from.
func (fd *fakeDoor) anyContact(t *testing.T, user string) sip.Uri {
	t.Helper()
	fd.mu.Lock()
	defer fd.mu.Unlock()
	for _, u := range fd.contacts {
		return sip.Uri{User: user, Host: u.Host, Port: u.Port}
	}
	t.Fatal("nothing registered")
	return sip.Uri{}
}

func (fd *fakeDoor) registered() int {
	fd.mu.Lock()
	defer fd.mu.Unlock()
	return len(fd.contacts)
}

// recorder is a Handler that keeps what the door reports.
type recorder struct {
	events chan Event
	audio  chan []byte
}

func newRecorder() *recorder {
	return &recorder{events: make(chan Event, 16), audio: make(chan []byte, 64)}
}

func (r *recorder) DoorEvent(e Event) { r.events <- e }
func (r *recorder) DoorAudio(pkt []byte) {
	select {
	case r.audio <- append([]byte(nil), pkt...):
	default:
	}
}
func (r *recorder) DoorVideo([]byte) {}

func (r *recorder) next(t *testing.T) Event {
	t.Helper()
	select {
	case e := <-r.events:
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("no door event")
		return Event{}
	}
}

// startDoor runs a Door against fd and waits until every button is
// registered. The returned channel yields Run's result.
func startDoor(t *testing.T, ctx context.Context, fd *fakeDoor, ringTimeout time.Duration) (*Door, *recorder, <-chan error) {
	t.Helper()
	rec := newRecorder()
	d, err := New(Config{
		Station: fd.addr, LocalIP: "127.0.0.1", SIPPort: freeUDPPort(t),
		AudioPort: freeUDPPort(t), VideoPort: freeUDPPort(t), Expires: 60, RingTimeout: ringTimeout,
	}, rec)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	for fd.registered() < len(DefaultButtons) {
		if ctx.Err() != nil {
			t.Fatalf("only %d buttons registered", fd.registered())
		}
		time.Sleep(20 * time.Millisecond)
	}
	return d, rec, done
}

// answer answers through the Door while the fake door ACKs, as the real one
// does: Answer only returns once the ACK is in.
func answer(t *testing.T, ctx context.Context, d *Door, callID string, dlg *sipgo.DialogClientSession) {
	t.Helper()
	errc := make(chan error, 1)
	go func() { errc <- d.Answer(ctx, callID) }()
	answerFrom(t, ctx, dlg)
	if err := <-errc; err != nil {
		t.Fatalf("Answer: %v", err)
	}
}

func answerFrom(t *testing.T, ctx context.Context, dlg *sipgo.DialogClientSession) {
	t.Helper()
	if err := dlg.WaitAnswer(ctx, sipgo.AnswerOptions{}); err != nil {
		t.Fatalf("wait for 200 OK: %v", err)
	}
	if err := dlg.Ack(ctx); err != nil {
		t.Fatalf("ACK: %v", err)
	}
}

// finalStatus returns the status of a non-2xx final response from WaitAnswer.
func finalStatus(err error) int {
	var p *sipgo.ErrDialogResponse
	if errors.As(err, &p) {
		return p.Res.StatusCode
	}
	var v sipgo.ErrDialogResponse
	if errors.As(err, &v) {
		return v.Res.StatusCode
	}
	return 0
}

func readRTP(t *testing.T, c net.PacketConn) []byte {
	t.Helper()
	buf := make([]byte, 1500)
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _, err := c.ReadFrom(buf)
	if err != nil {
		t.Fatalf("no RTP from butler: %v", err)
	}
	return buf[:n]
}

func TestRegistersEveryButtonAndUnregistersOnStop(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	fd := startFakeDoor(t, ctx)
	runCtx, stop := context.WithCancel(ctx)
	_, _, done := startDoor(t, runCtx, fd, time.Minute)

	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v", err)
		}
	case <-ctx.Done():
		t.Fatal("Run did not return")
	}
	fd.mu.Lock()
	defer fd.mu.Unlock()
	for _, u := range DefaultButtons {
		if !fd.unregs[u] {
			t.Errorf("%s was not un-registered", u)
		}
	}
}

// The whole happy path: ring, answer, media both ways, our hang-up.
func TestAnswerTalkAndHangUp(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	fd := startFakeDoor(t, ctx)
	d, rec, _ := startDoor(t, ctx, fd, time.Minute)

	dlg := fd.ring(t, ctx, "10010110002", fd.offer("127.0.0.1"), true)
	ev := rec.next(t)
	if ev.Kind != Ringing || ev.Button != 2 {
		t.Fatalf("got %+v, want ringing on button 2", ev)
	}
	if err := d.Hangup(ctx, ev.CallID); !errors.Is(err, ErrNotAnswered) {
		t.Errorf("Hangup while ringing = %v, want ErrNotAnswered", err)
	}

	// Media before the answer must be dropped.
	butlerAudio := &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: d.cfg.AudioPort}
	if _, err := fd.rtp.WriteTo(rtpPacket(false, 0, 1, 0, 0x55667788, []byte{0x11}), butlerAudio); err != nil {
		t.Fatal(err)
	}

	answer(t, ctx, d, ev.CallID, dlg)
	sdp := string(dlg.InviteResponse.Body())
	for _, want := range []string{"a=doorFloor:1", "a=responseType:0", fmt.Sprintf("m=video %d ", d.cfg.VideoPort)} {
		if !strings.Contains(sdp, want) {
			t.Errorf("200 OK SDP missing %q:\n%s", want, sdp)
		}
	}

	// Door -> butler.
	if _, err := fd.rtp.WriteTo(rtpPacket(false, 0, 2, 320, 0x55667788, []byte{0x22}), butlerAudio); err != nil {
		t.Fatal(err)
	}
	select {
	case pkt := <-rec.audio:
		if pkt[12] != 0x22 {
			t.Errorf("first relayed packet has payload %#x: media before the answer leaked", pkt[12])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("door audio not delivered")
	}

	// Butler -> door: PCMU, consecutive numbering, sent from our audio port.
	frame := make([]byte, 320)
	frame[0] = 0x42
	for range 2 {
		if err := d.SendAudio(frame); err != nil {
			t.Fatal(err)
		}
	}
	p1, p2 := readRTP(t, fd.rtp), readRTP(t, fd.rtp)
	if p1[1]&0x7f != 0 || p1[1]&0x80 == 0 || p2[1]&0x80 != 0 {
		t.Errorf("want PCMU with the marker on the first packet only, got %#x %#x", p1[1], p2[1])
	}
	if len(p1) != 12+320 || p1[12] != 0x42 {
		t.Errorf("talk payload not carried (%d bytes)", len(p1))
	}

	// Hang up: the BYE must reach the door directly, not the dead proxy.
	if err := d.Hangup(ctx, ev.CallID); err != nil {
		t.Fatalf("Hangup: %v", err)
	}
	select {
	case <-fd.byes:
	case <-time.After(2 * time.Second):
		t.Fatal("door never got our BYE")
	}
	if ev := rec.next(t); ev.Kind != Ended || ev.Reason != EndHangup {
		t.Errorf("got %+v, want ended by our hang-up", ev)
	}
	if err := d.SendAudio(frame); err != nil {
		t.Errorf("SendAudio after the call: %v", err)
	}
}

func TestCallEnds(t *testing.T) {
	tests := []struct {
		name        string
		ringTimeout time.Duration
		answered    bool
		end         func(t *testing.T, ctx context.Context, dlg *sipgo.DialogClientSession)
		want        EndReason
	}{
		{
			name: "visitor gives up before the answer", ringTimeout: time.Minute,
			end: func(t *testing.T, ctx context.Context, dlg *sipgo.DialogClientSession) {
				// Cancelling WaitAnswer's context makes sipgo send CANCEL.
				waitCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
				defer cancel()
				_ = dlg.WaitAnswer(waitCtx, sipgo.AnswerOptions{})
			},
			want: EndCancelled,
		},
		{
			name: "door hangs up an answered call", ringTimeout: time.Minute, answered: true,
			end: func(t *testing.T, ctx context.Context, dlg *sipgo.DialogClientSession) {
				if err := dlg.Bye(ctx); err != nil {
					t.Fatalf("door BYE: %v", err)
				}
			},
			want: EndDoorHangup,
		},
		{
			name: "door never ends an unanswered call", ringTimeout: 300 * time.Millisecond,
			end: func(t *testing.T, ctx context.Context, dlg *sipgo.DialogClientSession) {
				if code := finalStatus(dlg.WaitAnswer(ctx, sipgo.AnswerOptions{})); code != sip.StatusTemporarilyUnavailable {
					t.Errorf("door got %d, want 480", code)
				}
			},
			want: EndTimeout,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			fd := startFakeDoor(t, ctx)
			d, rec, _ := startDoor(t, ctx, fd, tt.ringTimeout)

			dlg := fd.ring(t, ctx, "10010110001", fd.offer("127.0.0.1"), false)
			ev := rec.next(t)
			if tt.answered {
				answer(t, ctx, d, ev.CallID, dlg)
			}
			tt.end(t, ctx, dlg)
			if got := rec.next(t); got.Kind != Ended || got.Reason != tt.want || got.CallID != ev.CallID {
				t.Errorf("got %+v, want ended with %q", got, tt.want)
			}
		})
	}
}

func TestRejectsWhatItShouldNotTake(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	fd := startFakeDoor(t, ctx)
	d, rec, _ := startDoor(t, ctx, fd, time.Minute)

	t.Run("unknown identity gets 404", func(t *testing.T) {
		dlg := fd.ring(t, ctx, "10019999999", fd.offer("127.0.0.1"), false)
		if code := finalStatus(dlg.WaitAnswer(ctx, sipgo.AnswerOptions{})); code != sip.StatusNotFound {
			t.Errorf("got %d, want 404", code)
		}
	})

	t.Run("answering an unknown call fails", func(t *testing.T) {
		if err := d.Answer(ctx, "no-such-call"); !errors.Is(err, ErrNoCall) {
			t.Errorf("got %v, want ErrNoCall", err)
		}
	})

	// The microphone must only ever go to the door: an offer that points
	// the audio elsewhere is not answered.
	first := fd.ring(t, ctx, "10010110001", fd.offer("192.0.2.99"), false)
	ev := rec.next(t)

	t.Run("second ring during a call gets 486", func(t *testing.T) {
		dlg := fd.ring(t, ctx, "10010110003", fd.offer("127.0.0.1"), false)
		if code := finalStatus(dlg.WaitAnswer(ctx, sipgo.AnswerOptions{})); code != sip.StatusBusyHere {
			t.Errorf("got %d, want 486", code)
		}
	})

	t.Run("offer that sends audio elsewhere is not answered", func(t *testing.T) {
		if err := d.Answer(ctx, ev.CallID); err == nil || !strings.Contains(err.Error(), "not the door") {
			t.Fatalf("Answer = %v, want a not-the-door error", err)
		}
		if got := rec.next(t); got.Kind != Ended || got.Reason != EndFailed {
			t.Errorf("got %+v, want ended as failed", got)
		}
		// And the door is told, so it stops ringing the visitor.
		if code := finalStatus(first.WaitAnswer(ctx, sipgo.AnswerOptions{})); code != sip.StatusTemporarilyUnavailable {
			t.Errorf("door got %d, want 480", code)
		}
	})
}

func TestFromDoor(t *testing.T) {
	d := &Door{stationIP: net.ParseIP("192.0.2.10")}
	for source, want := range map[string]bool{
		"192.0.2.10:5065": true,
		"192.0.2.10:5060": true,
		"192.0.2.99:5065": false,
		"garbage":         false,
	} {
		if got := d.fromDoor(source); got != want {
			t.Errorf("fromDoor(%q) = %v, want %v", source, got, want)
		}
	}
}

// Stopping butler must not leave the door holding a call: a ringing call is
// refused and an answered one hung up.
func TestShutdownEndsTheCall(t *testing.T) {
	for _, answered := range []bool{false, true} {
		name := map[bool]string{false: "ringing", true: "answered"}[answered]
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			fd := startFakeDoor(t, ctx)
			runCtx, stop := context.WithCancel(ctx)
			d, rec, done := startDoor(t, runCtx, fd, time.Minute)

			dlg := fd.ring(t, ctx, "10010110001", fd.offer("127.0.0.1"), false)
			ev := rec.next(t)
			if answered {
				answer(t, ctx, d, ev.CallID, dlg)
			}
			stop()

			if answered {
				select {
				case <-fd.byes:
				case <-time.After(5 * time.Second):
					t.Error("door got no BYE on shutdown")
				}
			} else if code := finalStatus(dlg.WaitAnswer(ctx, sipgo.AnswerOptions{})); code != sip.StatusTemporarilyUnavailable {
				t.Errorf("door got %d on shutdown, want 480", code)
			}
			if got := rec.next(t); got.Kind != Ended || got.Reason != EndShutdown {
				t.Errorf("got %+v, want ended by shutdown", got)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("Run returned %v", err)
				}
			case <-time.After(8 * time.Second):
				t.Error("Run did not return")
			}
		})
	}
}
