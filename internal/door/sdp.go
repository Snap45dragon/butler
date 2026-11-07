package door

import (
	"fmt"
	"strings"
)

// withheldAttributes are offer attributes we never echo. lockNum relates to
// the door relay and its meaning is unknown; leaving it out does not affect
// audio (docs/kv8413-findings.md §2.5).
var withheldAttributes = map[string]bool{"lockNum": true}

// answerSDP builds our SDP answer to the door's offer.
//
// The door only plays our audio when the answer copies the session-level
// a= attributes of its offer (a=doorFloor, a=responseType:0, ...); with a
// plain answer the call is one-way (docs/kv8413-findings.md §2.5).
//
// RFC 3264 wants exactly one m= line per offered m= line, in order. We accept
// the first audio stream as PCMU on audioPort and the first H.264 video
// stream on videoPort, and reject anything else with port 0. PCMU is required
// because that is what we relay to browsers unchanged.
func answerSDP(offer []byte, localIP string, audioPort, videoPort int, sessionID int64) ([]byte, error) {
	lines := splitSDPLines(string(offer))

	var b strings.Builder
	fmt.Fprintf(&b, "v=0\r\n")
	fmt.Fprintf(&b, "o=butler %d %d IN IP4 %s\r\n", sessionID, sessionID, localIP)
	fmt.Fprintf(&b, "s=Talk session\r\n")
	fmt.Fprintf(&b, "c=IN IP4 %s\r\n", localIP)
	fmt.Fprintf(&b, "t=0 0\r\n")
	for _, a := range sessionAttributes(lines) {
		fmt.Fprintf(&b, "%s\r\n", a)
	}

	var audioOK, videoOK bool
	for _, m := range mediaSections(lines) {
		switch {
		case m.kind == "audio" && !audioOK && m.offers("0"):
			audioOK = true
			fmt.Fprintf(&b, "m=audio %d %s 0\r\na=rtpmap:0 PCMU/8000\r\na=sendrecv\r\n", audioPort, m.proto)
		case m.kind == "video" && !videoOK && m.h264PT() != "":
			videoOK = true
			pt := m.h264PT()
			fmt.Fprintf(&b, "m=video %d %s %s\r\na=rtpmap:%s %s\r\n", videoPort, m.proto, pt, pt, m.rtpmap[pt])
			if f, ok := m.fmtp[pt]; ok {
				fmt.Fprintf(&b, "a=fmtp:%s %s\r\n", pt, f)
			}
			// sendrecv, not recvonly: this is the answer tested at the door.
			fmt.Fprintf(&b, "a=sendrecv\r\n")
		default:
			// Port 0 rejects the stream but keeps the m= line count aligned.
			fmt.Fprintf(&b, "m=%s 0 %s %s\r\n", m.kind, m.proto, m.firstFormat())
		}
	}
	if !audioOK {
		return nil, fmt.Errorf("offer has no PCMU audio")
	}
	return []byte(b.String()), nil
}

// mediaSection is one m= line of an SDP with the attributes we need.
type mediaSection struct {
	kind, port, proto string
	formats           []string
	rtpmap, fmtp      map[string]string // payload type -> value
	conn              string            // media-level c= address, if any
}

func (m mediaSection) offers(pt string) bool {
	for _, f := range m.formats {
		if f == pt {
			return true
		}
	}
	return false
}

// h264PT returns the first offered payload type whose rtpmap is H264.
func (m mediaSection) h264PT() string {
	for _, pt := range m.formats {
		if strings.HasPrefix(strings.ToUpper(m.rtpmap[pt]), "H264/") {
			return pt
		}
	}
	return ""
}

func (m mediaSection) firstFormat() string {
	if len(m.formats) == 0 {
		return "0"
	}
	return m.formats[0]
}

// mediaSections parses the m= sections of an SDP.
func mediaSections(lines []string) []mediaSection {
	var out []mediaSection
	for _, l := range lines {
		if rest, ok := strings.CutPrefix(l, "m="); ok {
			f := strings.Fields(rest)
			if len(f) < 3 {
				continue // malformed; ignored rather than guessed at
			}
			out = append(out, mediaSection{kind: f[0], port: f[1], proto: f[2], formats: f[3:],
				rtpmap: map[string]string{}, fmtp: map[string]string{}})
			continue
		}
		if len(out) == 0 {
			continue // session level
		}
		m := &out[len(out)-1]
		switch {
		case strings.HasPrefix(l, "a=rtpmap:"):
			if pt, v, ok := strings.Cut(strings.TrimPrefix(l, "a=rtpmap:"), " "); ok {
				m.rtpmap[pt] = v
			}
		case strings.HasPrefix(l, "a=fmtp:"):
			if pt, v, ok := strings.Cut(strings.TrimPrefix(l, "a=fmtp:"), " "); ok {
				m.fmtp[pt] = v
			}
		case strings.HasPrefix(l, "c="):
			m.conn = connAddress(l)
		}
	}
	return out
}

// sessionAttributes returns the offer's session-level a= lines (those before
// the first m= line), minus withheldAttributes.
func sessionAttributes(lines []string) []string {
	var out []string
	for _, l := range lines {
		if strings.HasPrefix(l, "m=") {
			break
		}
		attr, ok := strings.CutPrefix(l, "a=")
		if !ok {
			continue
		}
		name, _, _ := strings.Cut(attr, ":")
		if !withheldAttributes[name] {
			out = append(out, l)
		}
	}
	return out
}

// audioAddr returns host:port where the door wants our audio: the first
// m=audio port at its media-level c= address, or else the session-level one.
func audioAddr(offer []byte) (string, error) {
	lines := splitSDPLines(string(offer))
	var session string
	for _, l := range lines {
		if strings.HasPrefix(l, "m=") {
			break
		}
		if strings.HasPrefix(l, "c=") {
			session = connAddress(l)
		}
	}
	for _, m := range mediaSections(lines) {
		if m.kind != "audio" {
			continue
		}
		ip := m.conn
		if ip == "" {
			ip = session
		}
		if ip == "" || m.port == "0" {
			return "", fmt.Errorf("offer's audio stream has no address")
		}
		return ip + ":" + m.port, nil
	}
	return "", fmt.Errorf("offer has no audio stream")
}

// connAddress returns the address of a "c=IN IP4 <addr>" line, or "".
func connAddress(line string) string {
	f := strings.Fields(strings.TrimPrefix(line, "c="))
	if len(f) != 3 {
		return ""
	}
	return f[2]
}

// splitSDPLines splits on CRLF or LF and drops empty lines.
func splitSDPLines(s string) []string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}
