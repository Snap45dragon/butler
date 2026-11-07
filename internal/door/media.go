package door

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
)

// readMedia reads the door's RTP from conn until it is closed, passing each
// packet to deliver. Packets are dropped unless a call is answered and they
// come from the door's IP, so nothing else on the LAN can inject media.
func (d *Door) readMedia(conn net.PacketConn, kind string, deliver func([]byte)) {
	// A larger receive buffer rides out bursts (a keyframe is a dozen
	// packets at once) if this goroutine is briefly delayed.
	if uc, ok := conn.(*net.UDPConn); ok {
		if err := uc.SetReadBuffer(1 << 20); err != nil {
			d.log.Debug("could not enlarge the RTP receive buffer", "kind", kind, "err", err)
		}
	}
	buf := make([]byte, 2048) // the door's packets are at most 1400 bytes
	for {
		n, src, err := conn.ReadFrom(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			d.log.Warn("reading RTP failed", "kind", kind, "err", err)
			continue
		}
		if d.acceptMedia(src, kind, buf[:n]) {
			deliver(buf[:n])
		}
	}
}

// acceptMedia reports whether a packet from src belongs to the answered
// call, counts it, and logs the first packet of each kind per call.
func (d *Door) acceptMedia(src net.Addr, kind string, pkt []byte) bool {
	ua, ok := src.(*net.UDPAddr)
	if !ok || !ua.IP.Equal(d.stationIP) {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.call
	if c == nil || !c.answered {
		return false
	}
	if len(pkt) < 12 {
		return false // not RTP
	}
	counter := &c.audioIn
	if kind == "video" {
		counter = &c.videoIn
	}
	if counter.packets == 0 {
		d.log.Info("door media started", "kind", kind, "call_id", c.id)
	}
	counter.add(uint16(pkt[2])<<8 | uint16(pkt[3]))
	return true
}

// SendAudio sends one PCMU frame to the door during the answered call.
// Frames should be 40 ms (320 bytes), the size the door sends and is proven
// to play. Outside an answered call the frame is dropped.
func (d *Door) SendAudio(frame []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock() // the write stays under the lock so packets go out in order
	c := d.call
	if c == nil || !c.answered || d.audioConn == nil {
		return nil
	}
	pkt := rtpPacket(c.marker, 0, c.seq, c.ts, c.ssrc, frame)
	c.marker = false
	c.seq++
	c.ts += uint32(len(frame)) // PCMU: one byte per sample at 8 kHz
	// Sent from our audio port, which the door expects (symmetric RTP).
	if _, err := d.audioConn.WriteTo(pkt, c.dest); err != nil {
		return fmt.Errorf("send audio to the door: %w", err)
	}
	return nil
}

type rtpIDs struct {
	ssrc uint32
	seq  uint16
}

// randomRTPIDs picks a random SSRC and first sequence number, as RFC 3550
// recommends.
func randomRTPIDs() (rtpIDs, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return rtpIDs{}, fmt.Errorf("random RTP ids: %w", err)
	}
	return rtpIDs{ssrc: binary.BigEndian.Uint32(b[:4]), seq: binary.BigEndian.Uint16(b[4:])}, nil
}

// rtpPacket builds a minimal RTP packet (RFC 3550): version 2, no padding,
// extension or CSRCs.
func rtpPacket(marker bool, payloadType byte, seq uint16, timestamp, ssrc uint32, payload []byte) []byte {
	pkt := make([]byte, 12+len(payload))
	pkt[0] = 0x80
	pkt[1] = payloadType & 0x7f
	if marker {
		pkt[1] |= 0x80
	}
	binary.BigEndian.PutUint16(pkt[2:], seq)
	binary.BigEndian.PutUint32(pkt[4:], timestamp)
	binary.BigEndian.PutUint32(pkt[8:], ssrc)
	copy(pkt[12:], payload)
	return pkt
}
