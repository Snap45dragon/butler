package bridge

// framer regroups a stream of G.711 bytes into fixed-size frames.
//
// Browsers send PCMU in 20 ms packets (160 bytes). The door sends 40 ms
// packets (320 bytes), and 40 ms is what it has been proven to play
// (docs/kv8413-findings.md §2.5), so we send it the same. Regrouping costs
// at most one 20 ms wait per frame.
type framer struct {
	size int
	emit func(frame []byte) // called with a fresh slice the callee may keep
	buf  []byte
}

func (f *framer) write(p []byte) {
	f.buf = append(f.buf, p...)
	for len(f.buf) >= f.size {
		frame := make([]byte, f.size)
		copy(frame, f.buf)
		f.emit(frame)
		f.buf = f.buf[:copy(f.buf, f.buf[f.size:])]
	}
}
