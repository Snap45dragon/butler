package bridge

import "github.com/pion/rtp"

// H.264 RTP payload types we care about (RFC 6184 §5.2).
const (
	fuA       = 28   // fragmentation unit: one NAL split over several packets
	fuStart   = 0x80 // FU header S bit: first fragment of the NAL
	fuEnd     = 0x40 // FU header E bit: last fragment of the NAL
	fuHdrSize = 2    // FU indicator + FU header
)

// splitH264 returns pkt unchanged if its payload fits in maxPayload bytes,
// otherwise a run of FU-A packets carrying the same data.
//
// Why: the door sends ~2 KB frames, and if any of its RTP packets are bigger
// than a WebRTC packet may be (browsers expect about 1200 bytes of payload),
// they have to be split. Nothing is decoded: we only cut the bytes into
// smaller fragments with the right headers, so this costs microseconds.
//
// All returned packets keep pkt's header (timestamp, payload type); only the
// last keeps the marker bit. The caller assigns sequence numbers.
func splitH264(pkt *rtp.Packet, maxPayload int) []*rtp.Packet {
	p := pkt.Payload
	if len(p) <= maxPayload || len(p) < 2 {
		return []*rtp.Packet{pkt}
	}

	var indicator, header byte
	var data []byte
	startOK, endOK := true, true // may the first/last fragment carry S/E?
	switch typ := p[0] & 0x1f; {
	case typ == fuA:
		// Already a fragment: keep its indicator, and only pass on the S and
		// E bits it had, so a middle fragment stays a middle fragment.
		indicator, header, data = p[0], p[1]&0x1f, p[2:]
		startOK, endOK = p[1]&fuStart != 0, p[1]&fuEnd != 0
	case typ >= 1 && typ <= 23:
		// A single NAL unit: its first byte becomes the FU indicator
		// (F and NRI bits, type 28) and FU header (the NAL type).
		indicator, header, data = p[0]&0xe0|fuA, typ, p[1:]
	default:
		// STAP-A and the rest: the door has not been seen sending them.
		// Pass through rather than guess (docs/kv8413-findings.md §2.5).
		return []*rtp.Packet{pkt}
	}

	chunk := maxPayload - fuHdrSize
	out := make([]*rtp.Packet, 0, (len(data)+chunk-1)/chunk)
	for off := 0; off < len(data); off += chunk {
		end := min(off+chunk, len(data))
		h := header
		if off == 0 && startOK {
			h |= fuStart
		}
		last := end == len(data)
		if last && endOK {
			h |= fuEnd
		}
		payload := make([]byte, 0, fuHdrSize+end-off)
		payload = append(payload, indicator, h)
		payload = append(payload, data[off:end]...)

		frag := &rtp.Packet{Header: pkt.Header, Payload: payload}
		frag.Header.Marker = pkt.Marker && last
		// Keep only the basics: padding and extensions belonged to the
		// original packet, not to each fragment.
		frag.Header.Extensions = nil
		frag.Header.Extension = false
		frag.Header.Padding = false
		frag.Header.PaddingSize = 0
		frag.Header.CSRC = nil
		out = append(out, frag)
	}
	return out
}
