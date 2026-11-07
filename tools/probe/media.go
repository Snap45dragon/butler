package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"sync"
)

// linearToULaw encodes one 16-bit PCM sample as G.711 mu-law (PCMU), the
// codec our SDP answer picks. This is the classic Sun/CCITT algorithm:
// add a bias, find the segment (exponent) from the highest set bit, keep 4
// mantissa bits, then invert everything.
func linearToULaw(sample int16) byte {
	const (
		bias = 0x84
		clip = 32635
	)
	x := int(sample)
	var sign int
	if x < 0 {
		x = -x
		sign = 0x80
	}
	if x > clip {
		x = clip
	}
	x += bias

	exponent := 7
	for mask := 0x4000; x&mask == 0 && exponent > 0; mask >>= 1 {
		exponent--
	}
	mantissa := (x >> (exponent + 3)) & 0x0F
	return ^byte(sign | exponent<<4 | mantissa)
}

// rtpPacket builds a minimal RTP packet (RFC 3550): version 2, no padding,
// no extension, no CSRCs. For audio the marker bit flags the first packet
// of a talkspurt (RFC 3551 §4.1).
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

// toneGenerator produces a continuous sine wave as mu-law frames. It keeps
// its phase between calls so frames join without clicks.
type toneGenerator struct {
	step, phase float64
}

func newToneGenerator(freqHz, sampleRate float64) *toneGenerator {
	return &toneGenerator{step: 2 * math.Pi * freqHz / sampleRate}
}

func (g *toneGenerator) next(samples int) []byte {
	out := make([]byte, samples)
	for i := range out {
		// Half amplitude: clearly audible without clipping the station's speaker.
		out[i] = linearToULaw(int16(16000 * math.Sin(g.phase)))
		g.phase = math.Mod(g.phase+g.step, 2*math.Pi)
	}
	return out
}

// ulawWAV writes raw mu-law bytes into a WAV file (format code 7), so the
// station's audio can be played back without decoding it ourselves. The
// sizes in the header are patched on Close.
type ulawWAV struct {
	mu   sync.Mutex // the RTP sink writes from its own goroutine
	f    *os.File
	size uint32
}

const wavHeaderLen = 44

func createULawWAV(path string) (*ulawWAV, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", path, err)
	}
	w := &ulawWAV{f: f}
	if _, err := f.Write(w.header()); err != nil {
		f.Close()
		return nil, fmt.Errorf("write WAV header: %w", err)
	}
	return w, nil
}

func (w *ulawWAV) header() []byte {
	h := make([]byte, wavHeaderLen)
	copy(h[0:], "RIFF")
	binary.LittleEndian.PutUint32(h[4:], 36+w.size)
	copy(h[8:], "WAVE")
	copy(h[12:], "fmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)   // fmt chunk size
	binary.LittleEndian.PutUint16(h[20:], 7)    // format: mu-law
	binary.LittleEndian.PutUint16(h[22:], 1)    // mono
	binary.LittleEndian.PutUint32(h[24:], 8000) // sample rate
	binary.LittleEndian.PutUint32(h[28:], 8000) // bytes per second
	binary.LittleEndian.PutUint16(h[32:], 1)    // block align
	binary.LittleEndian.PutUint16(h[34:], 8)    // bits per sample
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], w.size)
	return h
}

func (w *ulawWAV) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.f.Write(p)
	w.size += uint32(n)
	return n, err
}

// Close rewrites the header with the final sizes and closes the file.
func (w *ulawWAV) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, err := w.f.Seek(0, io.SeekStart); err != nil {
		w.f.Close()
		return fmt.Errorf("seek WAV header: %w", err)
	}
	if _, err := w.f.Write(w.header()); err != nil {
		w.f.Close()
		return fmt.Errorf("patch WAV header: %w", err)
	}
	return w.f.Close()
}
