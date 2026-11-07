package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"time"
)

// listenRTP opens the one UDP socket used for call media. The sink reads
// the station's RTP from it and the tone sender writes ours from it, so the
// station sees symmetric RTP (same port both ways), like a normal phone.
func listenRTP(ip string, port int) (net.PacketConn, error) {
	conn, err := net.ListenPacket("udp", net.JoinHostPort(ip, fmt.Sprint(port)))
	if err != nil {
		return nil, fmt.Errorf("listen RTP: %w", err)
	}
	return conn, nil
}

// runRTPSink reads RTP from conn until ctx ends, logging when media starts
// and a packet count every 5 s. If rec is not nil, PCMU payloads (PT 0) are
// written to it so the station's audio can be played back afterwards.
// If echo is set, every station packet is sent straight back to it (with our
// SSRC), so a person at the door hears themselves if the station plays SIP
// audio at all. If forward is not nil, every packet is passed to it (the
// -web bridge) with its source; it must not keep the slice.
func runRTPSink(ctx context.Context, conn net.PacketConn, rec io.Writer, echo bool, forward func([]byte, net.Addr), log *slog.Logger) error {
	go func() {
		<-ctx.Done()
		conn.Close() // unblocks ReadFrom below
	}()

	var ids [4]byte
	if _, err := rand.Read(ids[:]); err != nil {
		return fmt.Errorf("random SSRC: %w", err)
	}
	echoSSRC := binary.BigEndian.Uint32(ids[:])

	buf := make([]byte, 2048)
	var (
		packets, bytes int
		lastSrc        string
		lastReport     = time.Now()
	)
	for {
		// A short deadline lets us emit stats even when no packets arrive.
		if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("set RTP deadline: %w", err)
		}
		n, src, err := conn.ReadFrom(buf)
		switch {
		case err == nil:
			pt := payloadType(buf[:n])
			if src.String() != lastSrc {
				// The raw header shows marker, sequence, timestamp and SSRC
				// style, so we can compare our own packets against it.
				log.Info("RTP media from station", "source", src.String(), "payload_type", pt,
					"len", n, "header_hex", fmt.Sprintf("% x", buf[:min(n, 12)]))
				lastSrc = src.String()
			}
			if echo && pt >= 0 {
				if _, werr := conn.WriteTo(echoPacket(buf[:n], echoSSRC), src); werr != nil {
					log.Error("echo failed; disabling it", "err", werr)
					echo = false
				}
			}
			if forward != nil {
				forward(buf[:n], src)
			}
			packets++
			bytes += n
			if rec != nil && pt == 0 && n > 12 {
				// Skip the fixed 12-byte header. This assumes no CSRCs or
				// header extension; the "header_hex" log line shows whether
				// byte 0 is really 0x80.
				if _, werr := rec.Write(buf[12:n]); werr != nil {
					log.Error("recording failed; disabling it", "err", werr)
					rec = nil
				}
			}
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, net.ErrClosed):
			return nil
		default:
			var ne net.Error
			if !errors.As(err, &ne) || !ne.Timeout() {
				return fmt.Errorf("read RTP: %w", err)
			}
		}

		if time.Since(lastReport) >= 5*time.Second && packets > 0 {
			log.Info("RTP stats", "packets", packets, "bytes", bytes, "source", lastSrc)
			packets, bytes, lastReport = 0, 0, time.Now()
		}
	}
}

// sendTone sends a 440 Hz PCMU tone to dest from conn every 40 ms (the
// station's own packet interval) until ctx ends. If the tone is heard at the
// door, our talk direction over SIP works.
func sendTone(ctx context.Context, conn net.PacketConn, dest string, log *slog.Logger) error {
	addr, err := net.ResolveUDPAddr("udp", dest)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", dest, err)
	}

	const samplesPerPacket = 320 // 40 ms at 8 kHz
	var ids [6]byte
	if _, err := rand.Read(ids[:]); err != nil {
		return fmt.Errorf("random RTP ids: %w", err)
	}
	// RFC 3550 asks for random initial sequence number, timestamp and SSRC.
	seq := binary.BigEndian.Uint16(ids[0:])
	ssrc := binary.BigEndian.Uint32(ids[2:])
	var ts uint32

	gen := newToneGenerator(440, 8000)
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	sent := 0
	log.Info("sending test tone", "dest", dest)
	for {
		select {
		case <-ctx.Done():
			log.Info("test tone stopped", "packets_sent", sent)
			return nil
		case <-ticker.C:
		}
		pkt := rtpPacket(sent == 0, 0, seq, ts, ssrc, gen.next(samplesPerPacket))
		if _, err := conn.WriteTo(pkt, addr); err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return fmt.Errorf("send tone: %w", err)
		}
		seq++
		ts += samplesPerPacket
		sent++
	}
}

// payloadType extracts the 7-bit payload type from an RTP header, or -1.
func payloadType(pkt []byte) int {
	if len(pkt) < 12 || pkt[0]>>6 != 2 { // RTP version must be 2
		return -1
	}
	return int(pkt[1] & 0x7f)
}

// echoPacket copies an RTP packet and replaces the SSRC with ours, keeping
// sequence, timestamp, marker and payload, so the station sees a valid
// stream that is not just its own packets reflected.
func echoPacket(pkt []byte, ssrc uint32) []byte {
	out := make([]byte, len(pkt))
	copy(out, pkt)
	if len(out) >= 12 {
		binary.BigEndian.PutUint32(out[8:], ssrc)
	}
	return out
}
