package door

// seqCounter tracks one RTP stream's sequence numbers to count packets lost
// on the way from the door, and packets that arrive late or twice (which the
// bridge drops). Logged at the end of each call: on Wi-Fi this leg loses a
// packet now and then, and the door can't resend it.
type seqCounter struct {
	packets   int
	lost      int // gaps in the sequence
	unordered int // late or duplicated packets
	last      uint16
	started   bool
}

func (c *seqCounter) add(seq uint16) {
	c.packets++
	if !c.started {
		c.started, c.last = true, seq
		return
	}
	d := seq - c.last // wraps like RTP sequence numbers
	switch {
	case d == 0 || int16(d) < 0:
		c.unordered++
		return // keep c.last: the stream hasn't moved on
	case d > 1:
		c.lost += int(d - 1)
	}
	c.last = seq
}
