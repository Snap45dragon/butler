package main

import (
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/emiago/sipgo/sip"
)

var (
	tracer     = &rawTracer{out: io.Discard}
	enableOnce sync.Once
)

// setTraceOutput sends the raw SIP trace to out. sip.SIPDebug and the tracer
// are process-wide globals that sipgo reads on every packet without locking,
// so we switch them on exactly once and only swap the writer afterwards.
func setTraceOutput(out io.Writer) {
	enableOnce.Do(func() {
		sip.SIPDebug = true
		sip.SIPDebugTracer(tracer)
	})
	tracer.mu.Lock()
	tracer.out = out
	tracer.mu.Unlock()
}

// rawTracer implements sip.SIPTracer. sipgo calls it for every datagram it
// reads or writes when sip.SIPDebug is true, which gives us the exact bytes on
// the wire (including retransmissions) rather than a re-serialised message.
type rawTracer struct {
	mu  sync.Mutex // several goroutines read/write SIP concurrently
	out io.Writer
}

func (t *rawTracer) SIPTraceRead(transport, laddr, raddr string, msg []byte) {
	t.write("RECV", transport, raddr, laddr, msg)
}

func (t *rawTracer) SIPTraceWrite(transport, laddr, raddr string, msg []byte) {
	t.write("SEND", transport, laddr, raddr, msg)
}

func (t *rawTracer) write(dir, transport, from, to string, msg []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	// Errors writing a trace are not worth crashing the probe over, but we
	// should not hide them either.
	if _, err := fmt.Fprintf(t.out, "===== %s %s %s %s -> %s =====\n%s\n",
		time.Now().Format("2006-01-02T15:04:05.000Z07:00"), dir, transport, from, to, redactSIP(msg)); err != nil {
		fmt.Printf("trace write failed: %v\n", err)
	}
}
