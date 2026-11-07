package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLinearToULaw(t *testing.T) {
	// Reference values from the ITU-T G.711 mu-law curve.
	tests := []struct {
		in   int16
		want byte
	}{
		{in: 0, want: 0xFF},
		{in: 32767, want: 0x80},
		{in: -32768, want: 0x00},
		{in: -1, want: 0x7F},
		{in: 1000, want: 0xCE},
		{in: -1000, want: 0x4E},
	}
	for _, tt := range tests {
		if got := linearToULaw(tt.in); got != tt.want {
			t.Errorf("linearToULaw(%d) = %#x, want %#x", tt.in, got, tt.want)
		}
	}
}

func TestRTPPacket(t *testing.T) {
	payload := []byte{1, 2, 3}
	pkt := rtpPacket(false, 0, 0x1234, 0xAABBCCDD, 0xDEADBEEF, payload)

	if len(pkt) != 12+len(payload) {
		t.Fatalf("length %d, want %d", len(pkt), 12+len(payload))
	}
	if pkt[0] != 0x80 { // version 2, no padding/extension/CSRC
		t.Errorf("byte 0 = %#x, want 0x80", pkt[0])
	}
	if pkt[1] != 0 { // marker 0, payload type 0 (PCMU)
		t.Errorf("byte 1 = %#x, want 0", pkt[1])
	}
	if got := binary.BigEndian.Uint16(pkt[2:]); got != 0x1234 {
		t.Errorf("seq = %#x", got)
	}
	if got := binary.BigEndian.Uint32(pkt[4:]); got != 0xAABBCCDD {
		t.Errorf("timestamp = %#x", got)
	}
	if got := binary.BigEndian.Uint32(pkt[8:]); got != 0xDEADBEEF {
		t.Errorf("ssrc = %#x", got)
	}
	if !bytes.Equal(pkt[12:], payload) {
		t.Errorf("payload = %v", pkt[12:])
	}
	// Our own packets must parse with the sink's payload-type reader.
	if pt := payloadType(pkt); pt != 0 {
		t.Errorf("payloadType = %d, want 0", pt)
	}

	marked := rtpPacket(true, 8, 1, 2, 3, nil)
	if marked[1] != 0x88 { // marker bit + PT 8
		t.Errorf("marked byte 1 = %#x, want 0x88", marked[1])
	}
	if pt := payloadType(marked); pt != 8 {
		t.Errorf("payloadType ignores marker: got %d, want 8", pt)
	}
}

func TestEchoPacket(t *testing.T) {
	in := rtpPacket(true, 0, 7, 99, 0x11111111, []byte{1, 2, 3})
	out := echoPacket(in, 0x22222222)
	if &out[0] == &in[0] {
		t.Fatal("echoPacket must copy, not modify the input in place")
	}
	if got := binary.BigEndian.Uint32(out[8:]); got != 0x22222222 {
		t.Errorf("ssrc = %#x, want ours", got)
	}
	if got := binary.BigEndian.Uint32(in[8:]); got != 0x11111111 {
		t.Errorf("input ssrc changed to %#x", got)
	}
	if !bytes.Equal(out[:8], in[:8]) || !bytes.Equal(out[12:], in[12:]) {
		t.Error("echo must keep header fields and payload except SSRC")
	}
}

func TestToneFrames(t *testing.T) {
	g := newToneGenerator(440, 8000)
	a, b := g.next(320), g.next(320)
	if len(a) != 320 || len(b) != 320 {
		t.Fatalf("frame sizes %d, %d", len(a), len(b))
	}
	// A real tone is not silence (0xFF) and frames continue the waveform
	// rather than restarting it.
	if bytes.Equal(a, bytes.Repeat([]byte{0xFF}, 320)) {
		t.Error("tone frame is silent")
	}
	if bytes.Equal(a, b) {
		t.Error("consecutive frames are identical; phase is not carried over")
	}
}

func TestULawWAV(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rec.wav")
	w, err := createULawWAV(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte{4, 5}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	checks := []struct {
		name string
		got  any
		want any
	}{
		{"RIFF", string(data[0:4]), "RIFF"},
		{"WAVE", string(data[8:12]), "WAVE"},
		{"RIFF size", binary.LittleEndian.Uint32(data[4:]), uint32(len(data) - 8)},
		{"format mu-law", binary.LittleEndian.Uint16(data[20:]), uint16(7)},
		{"channels", binary.LittleEndian.Uint16(data[22:]), uint16(1)},
		{"sample rate", binary.LittleEndian.Uint32(data[24:]), uint32(8000)},
		{"bits", binary.LittleEndian.Uint16(data[34:]), uint16(8)},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
	// The data chunk is last; its size and contents must match what we wrote.
	idx := bytes.Index(data, []byte("data"))
	if idx < 0 {
		t.Fatal("no data chunk")
	}
	if size := binary.LittleEndian.Uint32(data[idx+4:]); size != 5 {
		t.Errorf("data size = %d, want 5", size)
	}
	if !bytes.Equal(data[idx+8:], []byte{1, 2, 3, 4, 5}) {
		t.Errorf("data = %v", data[idx+8:])
	}
}

func TestRemoteAudioAddr(t *testing.T) {
	tests := []struct {
		name    string
		sdp     string
		want    string
		wantErr bool
	}{
		{name: "session-level c=", sdp: "v=0\r\nc=IN IP4 192.0.2.204\r\nm=audio 9654 RTP/AVP 0\r\nm=video 9856 RTP/AVP 96\r\n", want: "192.0.2.204:9654"},
		{name: "media-level c= wins", sdp: "v=0\nc=IN IP4 10.0.0.1\nm=audio 4000 RTP/AVP 0\nc=IN IP4 10.0.0.2\n", want: "10.0.0.2:4000"},
		{name: "no audio", sdp: "v=0\nc=IN IP4 10.0.0.1\nm=video 4000 RTP/AVP 96\n", wantErr: true},
		{name: "no c=", sdp: "v=0\nm=audio 4000 RTP/AVP 0\n", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := remoteAudioAddr([]byte(tt.sdp))
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("got %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestRTPSinkEchoesToSender(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sinkConn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- runRTPSink(ctx, sinkConn, nil, true, nil, slog.New(slog.DiscardHandler)) }()

	station, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer station.Close()
	sent := rtpPacket(true, 0, 5, 160, 0xABCD, []byte{9, 8, 7})
	if _, err := station.WriteTo(sent, sinkConn.LocalAddr()); err != nil {
		t.Fatal(err)
	}

	buf := make([]byte, 64)
	if err := station.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	n, _, err := station.ReadFrom(buf)
	if err != nil {
		t.Fatalf("no echo: %v", err)
	}
	got := buf[:n]
	if !bytes.Equal(got[12:], sent[12:]) || binary.BigEndian.Uint16(got[2:]) != 5 {
		t.Errorf("echo changed payload or sequence: % x", got)
	}
	if binary.BigEndian.Uint32(got[8:]) == 0xABCD {
		t.Error("echo kept the station's SSRC")
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("sink: %v", err)
	}
}
