package door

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

// SetTrace sends every raw SIP datagram, in and out, to out (digest secrets
// redacted). Useful when the door behaves unexpectedly. sipgo's trace switch
// and tracer are process-wide globals read without locking, so they are
// switched on once and only the writer changes afterwards.
func SetTrace(out io.Writer) {
	enableOnce.Do(func() {
		sip.SIPDebug = true
		sip.SIPDebugTracer(tracer)
	})
	tracer.mu.Lock()
	tracer.out = out
	tracer.mu.Unlock()
}

// rawTracer implements sip.SIPTracer: the exact bytes on the wire,
// retransmissions included.
type rawTracer struct {
	mu  sync.Mutex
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
	if t.out == io.Discard {
		return
	}
	// A failed trace write must not break SIP handling, so it is ignored.
	_, _ = fmt.Fprintf(t.out, "===== %s %s %s %s -> %s =====\n%s\n",
		time.Now().Format("2006-01-02T15:04:05.000Z07:00"), dir, transport, from, to, redactSIP(msg))
}
