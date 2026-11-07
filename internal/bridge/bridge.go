// Package bridge relays a door call's SIP media to a browser over WebRTC.
//
// The door station sends PCMU audio and H.264 video as plain RTP; browsers
// accept both codecs natively. So the bridge never decodes anything: it
// re-sends the door's packets on a WebRTC connection (which adds encryption,
// and splits video packets that are too big), and turns the browser's
// microphone packets into the 40 ms PCMU frames the door plays.
// See docs/decisions/0001-call-audio-path.md.
package bridge

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/interceptor"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

const (
	// maxVideoPayload keeps video packets inside a typical WebRTC packet
	// size (pion and browsers use ~1200 bytes of payload) once SRTP and
	// IP/UDP headers are added.
	maxVideoPayload = 1200

	// talkFrameBytes is 40 ms of 8 kHz PCMU, the door's own packet size.
	talkFrameBytes = 320

	streamID = "door" // audio and video share one MediaStream in the browser

	// Timestamp jumps above these mean a new call (2 s at each clock rate),
	// and the steps leave one packet's worth of time between calls.
	audioMaxJump, audioStep = 2 * 8000, 320
	videoMaxJump, videoStep = 2 * 90000, 3600
)

// ErrNotPCMU is returned for door audio packets that aren't PCMU (payload
// type 0), such as DTMF events; they are dropped rather than played as noise.
var ErrNotPCMU = errors.New("door audio packet is not PCMU")

// Config holds settings shared by all sessions.
type Config struct {
	// SettingEngine carries network settings, such as which local IPs to
	// offer as ICE candidates. The zero value uses pion's defaults.
	SettingEngine webrtc.SettingEngine
	// ICEServers are STUN/TURN servers. Leave empty on a LAN.
	ICEServers []webrtc.ICEServer
	Log        *slog.Logger
}

// Bridge creates WebRTC sessions that carry door calls.
type Bridge struct {
	api *webrtc.API
	cfg Config
	log *slog.Logger
}

// New sets up the codecs: PCMU audio and H.264 video, nothing else, so the
// browser can't pick a codec the door doesn't speak.
func New(cfg Config) (*Bridge, error) {
	m := &webrtc.MediaEngine{}
	if err := m.RegisterCodec(webrtc.RTPCodecParameters{
		RTPCodecCapability: webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMU, ClockRate: 8000},
		PayloadType:        0,
	}, webrtc.RTPCodecTypeAudio); err != nil {
		return nil, fmt.Errorf("register PCMU: %w", err)
	}
	// pion matches H.264 by the first two bytes of profile-level-id. The
	// door's SDP says 42801F, but its SPS says Baseline with no constraint
	// flags (42 00 ..). Offering the variants browsers use lets whichever the
	// browser supports win; none of them changes the bytes we send.
	videoFB := []webrtc.RTCPFeedback{{Type: "nack"}, {Type: "nack", Parameter: "pli"}}
	for i, plid := range []string{"42001f", "42e01f", "42801f"} {
		if err := m.RegisterCodec(webrtc.RTPCodecParameters{
			RTPCodecCapability: webrtc.RTPCodecCapability{
				MimeType: webrtc.MimeTypeH264, ClockRate: 90000, RTCPFeedback: videoFB,
				SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=" + plid,
			},
			PayloadType: webrtc.PayloadType(102 + 2*i),
		}, webrtc.RTPCodecTypeVideo); err != nil {
			return nil, fmt.Errorf("register H264 %s: %w", plid, err)
		}
	}

	// The default interceptors answer the browser's NACKs (resending lost
	// video packets from a short buffer) and send RTCP sender reports.
	reg := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(m, reg); err != nil {
		return nil, fmt.Errorf("register interceptors: %w", err)
	}

	log := cfg.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	api := webrtc.NewAPI(webrtc.WithMediaEngine(m), webrtc.WithInterceptorRegistry(reg),
		webrtc.WithSettingEngine(cfg.SettingEngine))
	return &Bridge{api: api, cfg: cfg, log: log}, nil
}

// Session is one browser's connection.
type Session struct {
	pc    *webrtc.PeerConnection
	audio *webrtc.TrackLocalStaticRTP
	video *webrtc.TrackLocalStaticRTP
	log   *slog.Logger

	// Each stream is renumbered so the browser sees one continuous stream
	// across calls (see rebaser); splitting video also adds packets.
	audioMu, videoMu sync.Mutex
	audioRe, videoRe rebaser

	connected, done                    chan struct{}
	connectedOnce, doneOnce, closeOnce sync.Once

	// What the browser reported, for the logs: picture-loss requests mean
	// it saw broken video; NACKed packets were lost on the way to it (and
	// resent from the NACK buffer).
	plis, nacked atomic.Int64
	lastPLILog   atomic.Int64 // unix nanos, to log PLIs at most every few seconds
}

// NewSession answers the browser's offer. The offer must already contain
// the browser's ICE candidates (no trickle), which keeps signalling to one
// HTTP request. onTalk receives the browser's microphone as 40 ms PCMU
// frames; it is called from one goroutine and must not block for long.
func (b *Bridge) NewSession(ctx context.Context, offer webrtc.SessionDescription, onTalk func(frame []byte)) (*Session, webrtc.SessionDescription, error) {
	var none webrtc.SessionDescription
	pc, err := b.api.NewPeerConnection(webrtc.Configuration{ICEServers: b.cfg.ICEServers})
	if err != nil {
		return nil, none, fmt.Errorf("new peer connection: %w", err)
	}
	s := &Session{pc: pc, log: b.log, connected: make(chan struct{}), done: make(chan struct{}),
		audioRe: rebaser{maxJump: audioMaxJump, step: audioStep},
		videoRe: rebaser{maxJump: videoMaxJump, step: videoStep}}
	fail := func(err error) (*Session, webrtc.SessionDescription, error) {
		pc.Close()
		return nil, none, err
	}

	s.audio, err = webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypePCMU, ClockRate: 8000}, "door-audio", streamID)
	if err != nil {
		return fail(fmt.Errorf("audio track: %w", err))
	}
	s.video, err = webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264, ClockRate: 90000}, "door-video", streamID)
	if err != nil {
		return fail(fmt.Errorf("video track: %w", err))
	}
	for _, tr := range []*webrtc.TrackLocalStaticRTP{s.audio, s.video} {
		sender, err := pc.AddTrack(tr)
		if err != nil {
			return fail(fmt.Errorf("add %s track: %w", tr.Kind(), err))
		}
		go s.readRTCP(sender, tr.Kind())
	}

	pc.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if tr.Kind() != webrtc.RTPCodecTypeAudio {
			return
		}
		s.readTalk(tr, onTalk)
	})
	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		s.log.Info("WebRTC connection state", "state", st.String())
		switch st {
		case webrtc.PeerConnectionStateConnected:
			s.connectedOnce.Do(func() { close(s.connected) })
		case webrtc.PeerConnectionStateFailed, webrtc.PeerConnectionStateClosed:
			s.doneOnce.Do(func() { close(s.done) })
		}
	})

	if err := pc.SetRemoteDescription(offer); err != nil {
		return fail(fmt.Errorf("set offer: %w", err))
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return fail(fmt.Errorf("create answer: %w", err))
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		return fail(fmt.Errorf("set answer: %w", err))
	}
	select {
	case <-gathered:
	case <-ctx.Done():
		return fail(fmt.Errorf("gather ICE candidates: %w", ctx.Err()))
	}
	return s, *pc.LocalDescription(), nil
}

// readTalk turns the browser's microphone packets into 40 ms frames.
func (s *Session) readTalk(tr *webrtc.TrackRemote, onTalk func([]byte)) {
	if mt := tr.Codec().MimeType; mt != webrtc.MimeTypePCMU {
		s.log.Error("browser audio is not PCMU; talk disabled", "codec", mt)
		return
	}
	f := framer{size: talkFrameBytes, emit: onTalk}
	for {
		p, _, err := tr.ReadRTP()
		if err != nil {
			return // the connection closed
		}
		f.write(p.Payload)
	}
}

// readRTCP drains the browser's RTCP for one track. Reading is required for
// the interceptors (NACK replies) to see it. Picture-loss requests can't be
// passed on: the door ignores RTCP PLI/FIR and SIP INFO keyframe requests and
// sends a keyframe on its own schedule (docs/kv8413-findings.md §2.5), so
// they are counted and logged.
func (s *Session) readRTCP(sender *webrtc.RTPSender, kind webrtc.RTPCodecType) {
	for {
		pkts, _, err := sender.ReadRTCP()
		if err != nil {
			return
		}
		for _, p := range pkts {
			switch p := p.(type) {
			case *rtcp.PictureLossIndication:
				s.plis.Add(1)
				now := time.Now().UnixNano()
				if last := s.lastPLILog.Load(); now-last > int64(5*time.Second) && s.lastPLILog.CompareAndSwap(last, now) {
					s.log.Info("browser lost video frames; the picture recovers at the door's next keyframe",
						"kind", kind.String(), "picture_loss_reports", s.plis.Load())
				}
			case *rtcp.TransportLayerNack:
				for _, pair := range p.Nacks {
					s.nacked.Add(int64(len(pair.PacketList())))
				}
			}
		}
	}
}

// WriteStationAudio sends one of the door's audio RTP packets to the
// browser. The payload passes through unchanged; we renumber the packet and
// pion sets the SSRC and payload type the browser negotiated. Packets sent
// before the connection is up are dropped.
func (s *Session) WriteStationAudio(raw []byte) error {
	var p rtp.Packet
	if err := p.Unmarshal(raw); err != nil {
		return fmt.Errorf("parse door audio: %w", err)
	}
	if p.PayloadType != 0 {
		return ErrNotPCMU
	}
	s.audioMu.Lock()
	defer s.audioMu.Unlock()
	var ok bool
	if p.SequenceNumber, p.Timestamp, ok = s.audioRe.next(p.SequenceNumber, p.Timestamp); !ok {
		return nil // duplicate or late: dropped
	}
	p.Padding, p.PaddingSize, p.CSRC, p.Extension, p.Extensions = false, 0, nil, false, nil
	if err := s.audio.WriteRTP(&p); err != nil {
		return fmt.Errorf("send audio: %w", err)
	}
	return nil
}

// WriteStationVideo sends one of the door's H.264 RTP packets to the
// browser, split into smaller packets if needed.
func (s *Session) WriteStationVideo(raw []byte) error {
	var p rtp.Packet
	if err := p.Unmarshal(raw); err != nil {
		return fmt.Errorf("parse door video: %w", err)
	}
	s.videoMu.Lock()
	defer s.videoMu.Unlock()
	seq, ts, ok := s.videoRe.next(p.SequenceNumber, p.Timestamp)
	if !ok {
		return nil // duplicate or late: dropped
	}
	for i, out := range splitH264(&p, maxVideoPayload) {
		if i > 0 {
			seq = s.videoRe.extra()
		}
		out.SequenceNumber, out.Timestamp = seq, ts
		if err := s.video.WriteRTP(out); err != nil {
			return fmt.Errorf("send video: %w", err)
		}
	}
	return nil
}

// Connected is closed once the browser's connection is up.
func (s *Session) Connected() <-chan struct{} { return s.connected }

// Done is closed when the connection fails or is closed.
func (s *Session) Done() <-chan struct{} { return s.done }

// Close ends the session.
func (s *Session) Close() error {
	err := s.pc.Close()
	s.doneOnce.Do(func() { close(s.done) })
	s.closeOnce.Do(func() {
		s.log.Info("browser session closed",
			"picture_loss_reports", s.plis.Load(), "packets_resent_on_request", s.nacked.Load())
	})
	if err != nil {
		return fmt.Errorf("close peer connection: %w", err)
	}
	return nil
}
