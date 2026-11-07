package bridge

// rebaser renumbers one RTP stream for the browser.
//
// A browser session outlives door calls, but every call is a new RTP stream
// from the door with its own sequence numbers and timestamps. Passing them
// through would make the browser's jitter buffer see a huge jump on the
// second call and drop or stall audio. So we keep our own numbering:
// spacing and gaps inside a call are preserved (the browser still detects
// loss), and a new call simply continues one packet after the last.
type rebaser struct {
	maxJump uint32 // an input timestamp jump bigger than this starts a new stream
	step    uint32 // timestamp gap to leave when a new stream starts

	seq     uint16 // next output sequence number
	outTs   uint32 // last output timestamp
	inSeq   uint16 // last input sequence number
	inTs    uint32 // last input timestamp
	started bool
}

// maxSeqGap is the largest input sequence gap treated as loss rather than a
// new stream.
const maxSeqGap = 100

// next maps the input sequence number and timestamp of a packet to output
// ones. Uses unsigned wrap-around arithmetic, as RTP numbers wrap.
func (r *rebaser) next(inSeq uint16, inTs uint32) (uint16, uint32) {
	if !r.started {
		r.started = true
		r.inSeq, r.inTs = inSeq, inTs
		seq := r.seq
		r.seq++
		return seq, r.outTs
	}
	dSeq, dTs := inSeq-r.inSeq, inTs-r.inTs
	switch {
	case dSeq == 0 || dSeq > maxSeqGap || dTs > r.maxJump:
		// Duplicate, reordered, or a new call: continue our own stream.
		// (On a LAN, reordering is rare enough to treat the same way.)
		dSeq, dTs = 1, r.step
	}
	r.seq += dSeq - 1 // leave a gap for lost packets
	seq := r.seq
	r.seq++
	r.outTs += dTs
	r.inSeq, r.inTs = inSeq, inTs
	return seq, r.outTs
}

// extra returns the sequence number for an additional packet with the same
// timestamp, such as a fragment added when splitting a video packet.
func (r *rebaser) extra() uint16 {
	seq := r.seq
	r.seq++
	return seq
}
