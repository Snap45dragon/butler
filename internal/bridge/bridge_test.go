package bridge

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// browserPeer stands in for the phone's browser: it sends microphone audio
// (PCMU, 20 ms packets) and receives the door's audio and video.
type browserPeer struct {
	pc    *webrtc.PeerConnection
	mic   *webrtc.TrackLocalStaticRTP
	audio chan *rtp.Packet
	video chan *rtp.Packet
}

func newBrowserPeer(t *testing.T) *browserPeer {
	t.Helper()
	m := &webrtc.MediaEngine{}
	// Offer what Chrome offers for these codecs, in particular the
	// constrained-baseline H.264 profile (42e01f) next to baseline.
	must(t, m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMU, ClockRate: 8000},
		PayloadType:        0,
	}, webrtc.RTPCodecTypeAudio))
	for pt, plid := range map[webrtc.PayloadType]string{102: "42e01f", 104: "42001f"} {
		must(t, m.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000,
				SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=" + plid},
			PayloadType: pt,
		}, webrtc.RTPCodecTypeVideo))
	}
	api := webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithSettingEngine(loopbackOnly()))
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	must(t, err)
	t.Cleanup(func() { pc.Close() })

	mic, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMU, ClockRate: 8000}, "mic", "browser")
	must(t, err)
	_, err = pc.AddTrack(mic)
	must(t, err)
	_, err = pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly})
	must(t, err)

	b := &browserPeer{pc: pc, mic: mic, audio: make(chan *rtp.Packet, 64), video: make(chan *rtp.Packet, 64)}
	pc.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		out := b.audio
		if tr.Kind() == webrtc.RTPCodecTypeVideo {
			out = b.video
		}
		for {
			p, _, err := tr.ReadRTP()
			if err != nil {
				return
			}
			select {
			case out <- p:
			default:
			}
		}
	})
	return b
}

func loopbackOnly() webrtc.SettingEngine {
	var s webrtc.SettingEngine
	s.SetIncludeLoopbackCandidate(true)
	s.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	s.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	return s
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// connect runs the offer/answer exchange the way the web page does: the
// browser offers with all its candidates, the bridge answers.
func connect(t *testing.T, br *Bridge, b *browserPeer, onTalk func([]byte)) *Session {
	t.Helper()
	offer, err := b.pc.CreateOffer(nil)
	must(t, err)
	gathered := webrtc.GatheringCompletePromise(b.pc)
	must(t, b.pc.SetLocalDescription(offer))
	<-gathered

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, answer, err := br.NewSession(ctx, *b.pc.LocalDescription(), onTalk)
	must(t, err)
	t.Cleanup(func() { s.Close() })
	must(t, b.pc.SetRemoteDescription(answer))
	return s
}

// rawRTP marshals a station-style packet (fixed SSRC, as the KV8413 sends).
func rawRTP(t *testing.T, pt uint8, seq uint16, ts uint32, marker bool, payload []byte) []byte {
	t.Helper()
	b, err := (&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: pt, SequenceNumber: seq, Timestamp: ts,
		SSRC: 0x55667788, Marker: marker}, Payload: payload}).Marshal()
	must(t, err)
	return b
}

func TestSessionRelaysBothWays(t *testing.T) {
	br, err := New(Config{SettingEngine: loopbackOnly()})
	must(t, err)
	b := newBrowserPeer(t)
	talk := make(chan []byte, 16)
	s := connect(t, br, b, func(frame []byte) { talk <- frame })

	select {
	case <-s.Connected():
	case <-time.After(10 * time.Second):
		t.Fatal("WebRTC connection not established")
	}

	// The writes repeat until something arrives: the first packets can race
	// the DTLS/SRTP setup on the receiving side.
	t.Run("door audio reaches the browser unchanged", func(t *testing.T) {
		payload := make([]byte, 320)
		payload[0] = 0x7f
		got := waitFor(t, b.audio, func(seq uint16) {
			must(t, s.WriteStationAudio(rawRTP(t, 0, seq, uint32(seq)*320, false, payload)))
		})
		if len(got.Payload) != 320 || got.Payload[0] != 0x7f {
			t.Fatalf("audio payload changed: %d bytes, first %#x", len(got.Payload), got.Payload[0])
		}
		if got.SSRC == 0x55667788 {
			t.Error("SSRC should be the bridge's own, not the station's")
		}
	})

	t.Run("oversized door video arrives as FU-A fragments", func(t *testing.T) {
		nal := make([]byte, 3000)
		nal[0] = 0x65 // IDR slice
		got := waitFor(t, b.video, func(seq uint16) {
			must(t, s.WriteStationVideo(rawRTP(t, 96, seq, uint32(seq)*3600, true, nal)))
		})
		if len(got.Payload) > maxVideoPayload {
			t.Errorf("video packet payload %d bytes, over %d", len(got.Payload), maxVideoPayload)
		}
		if got.Payload[0]&0x1f != fuA {
			t.Errorf("expected an FU-A fragment, got NAL type %d", got.Payload[0]&0x1f)
		}
	})

	t.Run("browser audio comes out as 40 ms frames", func(t *testing.T) {
		chunk := make([]byte, 160)
		for i := range chunk {
			chunk[i] = 0x11
		}
		deadline := time.After(5 * time.Second)
		for seq := uint16(1); ; seq++ {
			must(t, b.mic.WriteRTP(&rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: seq, Timestamp: uint32(seq) * 160}, Payload: chunk}))
			select {
			case frame := <-talk:
				if len(frame) != 320 || frame[0] != 0x11 {
					t.Fatalf("talk frame %d bytes, first %#x", len(frame), frame[0])
				}
				return
			case <-deadline:
				t.Fatal("no talk frame from the browser")
			case <-time.After(20 * time.Millisecond):
			}
		}
	})

	t.Run("non-PCMU door audio is refused", func(t *testing.T) {
		// 101 is a typical telephone-event (DTMF) payload type.
		if err := s.WriteStationAudio(rawRTP(t, 101, 1, 0, false, []byte{1, 2, 3, 4})); !errors.Is(err, ErrNotPCMU) {
			t.Fatalf("got %v, want ErrNotPCMU", err)
		}
	})

	t.Run("close ends the session", func(t *testing.T) {
		must(t, s.Close())
		select {
		case <-s.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("Done not closed after Close")
		}
	})
}

// waitFor calls send with increasing sequence numbers until a packet shows
// up on ch, and returns it.
func waitFor(t *testing.T, ch <-chan *rtp.Packet, send func(seq uint16)) *rtp.Packet {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for seq := uint16(1); ; seq++ {
		send(seq)
		select {
		case p := <-ch:
			return p
		case <-deadline:
			t.Fatal("nothing received")
		case <-time.After(40 * time.Millisecond):
		}
	}
}
