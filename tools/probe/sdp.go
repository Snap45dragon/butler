package main

import (
	"fmt"
	"strings"
)

// buildAnswerSDP builds a minimal SDP answer for the door station's offer.
//
// RFC 3264 requires the answer to contain exactly one m= line per m= line in
// the offer, in the same order. We accept the first audio stream on rtpPort
// (so the station has somewhere to send RTP) and, if videoPort is not 0, the
// first H.264 video stream on videoPort. Every other stream is rejected by
// setting its port to 0.
//
// The KV8413 only plays our audio when the answer copies the session-level
// a= attributes of its offer (a=doorFloor, a=responseType:0, ...); with a
// plain answer the call is one-way. See docs/kv8413-findings.md §2.5.
//
// Codec choice: prefer G.711 (PCMU=0, PCMA=8) because the KV8413 almost
// certainly offers it; otherwise take the first offered payload type.
// TODO(docs/sip-findings.md): confirm the offered codecs from a capture.
func buildAnswerSDP(offer []byte, localIP string, rtpPort, videoPort int, sessionID int64) ([]byte, error) {
	lines := splitSDPLines(string(offer))

	var (
		b          strings.Builder
		audioTaken bool
		videoTaken bool
		mediaCount int
		// rtpmaps and fmtps collect "a=rtpmap:<pt> ..." and "a=fmtp:<pt> ..."
		// values per media section so we can echo them back for the payload
		// type we pick.
		rtpmaps = map[string]string{}
		fmtps   = map[string]string{}
		pending []string // m= line fields of the current media section
	)

	writeHeader := func() {
		fmt.Fprintf(&b, "v=0\r\n")
		fmt.Fprintf(&b, "o=butler %d %d IN IP4 %s\r\n", sessionID, sessionID, localIP)
		fmt.Fprintf(&b, "s=butler-probe\r\n")
		fmt.Fprintf(&b, "c=IN IP4 %s\r\n", localIP)
		fmt.Fprintf(&b, "t=0 0\r\n")
	}

	flush := func() {
		if pending == nil {
			return
		}
		mediaCount++
		media, proto, pts := pending[0], pending[2], pending[3:]
		if media == "audio" && !audioTaken && len(pts) > 0 {
			audioTaken = true
			pt := pickPayloadType(pts)
			fmt.Fprintf(&b, "m=audio %d %s %s\r\n", rtpPort, proto, pt)
			if m, ok := rtpmaps[pt]; ok {
				fmt.Fprintf(&b, "a=rtpmap:%s %s\r\n", pt, m)
			}
			fmt.Fprintf(&b, "a=sendrecv\r\n")
		} else if pt, ok := h264PayloadType(pts, rtpmaps); media == "video" && videoPort != 0 && !videoTaken && ok {
			videoTaken = true
			fmt.Fprintf(&b, "m=video %d %s %s\r\n", videoPort, proto, pt)
			fmt.Fprintf(&b, "a=rtpmap:%s %s\r\n", pt, rtpmaps[pt])
			if f, ok := fmtps[pt]; ok {
				fmt.Fprintf(&b, "a=fmtp:%s %s\r\n", pt, f)
			}
			fmt.Fprintf(&b, "a=sendrecv\r\n")
		} else {
			// Port 0 rejects the stream but keeps the m= line count aligned.
			first := "0"
			if len(pts) > 0 {
				first = pts[0]
			}
			fmt.Fprintf(&b, "m=%s 0 %s %s\r\n", media, proto, first)
		}
		pending = nil
		rtpmaps = map[string]string{}
		fmtps = map[string]string{}
	}

	writeHeader()
	for _, a := range sessionAttributes(lines) {
		fmt.Fprintf(&b, "%s\r\n", a)
	}
	for _, l := range lines {
		switch {
		case strings.HasPrefix(l, "m="):
			flush()
			fields := strings.Fields(strings.TrimPrefix(l, "m="))
			if len(fields) < 3 {
				return nil, fmt.Errorf("malformed m= line %q", l)
			}
			pending = fields
		case strings.HasPrefix(l, "a=rtpmap:") && pending != nil:
			pt, rest, ok := strings.Cut(strings.TrimPrefix(l, "a=rtpmap:"), " ")
			if ok {
				rtpmaps[pt] = rest
			}
		case strings.HasPrefix(l, "a=fmtp:") && pending != nil:
			pt, rest, ok := strings.Cut(strings.TrimPrefix(l, "a=fmtp:"), " ")
			if ok {
				fmtps[pt] = rest
			}
		}
	}
	flush()

	if mediaCount == 0 {
		return nil, fmt.Errorf("offer has no m= lines")
	}
	if !audioTaken {
		return nil, fmt.Errorf("offer has no usable audio stream")
	}
	return []byte(b.String()), nil
}

// withheldAttributes are offer attributes we never echo. lockNum relates to
// the door relay and its meaning is unknown; leaving it out does not affect
// audio (docs/kv8413-findings.md §2.5).
var withheldAttributes = map[string]bool{"lockNum": true}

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

// h264PayloadType returns the first offered payload type whose rtpmap is
// H264, if any.
func h264PayloadType(pts []string, rtpmaps map[string]string) (string, bool) {
	for _, pt := range pts {
		if strings.HasPrefix(strings.ToUpper(rtpmaps[pt]), "H264/") {
			return pt, true
		}
	}
	return "", false
}

// pickPayloadType returns PCMU or PCMA if offered, else the first payload type.
func pickPayloadType(pts []string) string {
	for _, want := range []string{"0", "8"} {
		for _, pt := range pts {
			if pt == want {
				return pt
			}
		}
	}
	return pts[0]
}

// splitSDPLines splits on CRLF or LF and drops empty lines.
func splitSDPLines(s string) []string {
	raw := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	out := raw[:0]
	for _, l := range raw {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// remoteAudioAddr returns host:port where the station wants our audio: the
// first m=audio port, with the media-level c= address if present, otherwise
// the session-level one.
func remoteAudioAddr(sdp []byte) (string, error) {
	var sessionIP, mediaIP, port string
	inAudio := false
lines:
	for _, l := range splitSDPLines(string(sdp)) {
		switch {
		case strings.HasPrefix(l, "m="):
			if port != "" {
				break lines // past the first audio section
			}
			fields := strings.Fields(strings.TrimPrefix(l, "m="))
			inAudio = len(fields) >= 2 && fields[0] == "audio"
			if inAudio {
				port = fields[1]
			}
		case strings.HasPrefix(l, "c="):
			fields := strings.Fields(strings.TrimPrefix(l, "c="))
			if len(fields) != 3 {
				continue
			}
			if port == "" && !inAudio {
				sessionIP = fields[2]
			} else if inAudio {
				mediaIP = fields[2]
			}
		}
	}
	if port == "" {
		return "", fmt.Errorf("SDP has no audio stream")
	}
	ip := mediaIP
	if ip == "" {
		ip = sessionIP
	}
	if ip == "" {
		return "", fmt.Errorf("SDP has no connection address")
	}
	return ip + ":" + port, nil
}
