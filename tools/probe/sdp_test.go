package main

import (
	"strings"
	"testing"
)

// stationOffer is the KV8413's offer as captured on 2026-10-25, with the
// station moved to the RFC 5737 documentation range.
const stationOffer = "v=0\r\no=GK0974647 0 0 IN IP4 192.0.2.10\r\ns=Talk session\r\nc=IN IP4 192.0.2.10\r\nt=0 0\r\n" +
	"a=doorFloor:1\r\na=responseType:0\r\na=doorType:2\r\na=isSpecialType:0\r\na=isConfirm:0\r\n" +
	"a=version:V2.0.0\r\na=lockNum:1\r\na=isCall:1\r\n" +
	"m=audio 9654 RTP/AVP 98 115 0 8 103 104 100 18 \r\na=rtpmap:98 G7221/16000\r\na=rtpmap:115 OPUS/16000\r\n" +
	"a=rtpmap:0 PCMU/8000\r\na=rtpmap:8 PCMA/8000\r\na=sendrecv\r\n" +
	"m=video 9856 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 profile-level-id=42801F;packetization-mode=1\r\na=sendrecv\r\n"

// The door only plays our audio when the answer copies its session-level
// attributes (docs/kv8413-findings.md §2.5). lockNum is never echoed.
func TestBuildAnswerSDPCopiesStationAttributes(t *testing.T) {
	got, err := buildAnswerSDP([]byte(stationOffer), "192.0.2.20", 40000, 0, 42)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	ans := string(got)
	firstMedia := strings.Index(ans, "m=")
	for _, attr := range []string{
		"a=doorFloor:1", "a=responseType:0", "a=doorType:2", "a=isSpecialType:0",
		"a=isConfirm:0", "a=version:V2.0.0", "a=isCall:1",
	} {
		i := strings.Index(ans, attr+"\r\n")
		if i < 0 {
			t.Errorf("answer missing %q\n%s", attr, ans)
		} else if i > firstMedia {
			t.Errorf("%q must be session-level (before the first m= line)\n%s", attr, ans)
		}
	}
	if strings.Contains(ans, "lockNum") {
		t.Errorf("answer must not echo lockNum\n%s", ans)
	}
	if !strings.Contains(ans, "m=audio 40000 RTP/AVP 0\r\n") {
		t.Errorf("answer should pick PCMU\n%s", ans)
	}
}

func TestBuildAnswerSDP(t *testing.T) {
	tests := []struct {
		name     string
		offer    string
		wantErr  bool
		mustHave []string
	}{
		{
			name: "audio plus video, prefers PCMU, rejects video",
			offer: "v=0\r\no=- 1 1 IN IP4 10.0.0.5\r\ns=-\r\nc=IN IP4 10.0.0.5\r\nt=0 0\r\n" +
				"m=audio 10000 RTP/AVP 8 0 101\r\na=rtpmap:8 PCMA/8000\r\na=rtpmap:0 PCMU/8000\r\na=rtpmap:101 telephone-event/8000\r\n" +
				"m=video 10002 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\n",
			mustHave: []string{
				"c=IN IP4 10.0.0.2\r\n",
				"m=audio 40000 RTP/AVP 0\r\n",
				"a=rtpmap:0 PCMU/8000\r\n",
				"m=video 0 RTP/AVP 96\r\n",
			},
		},
		{
			name:     "LF line endings, PCMA only",
			offer:    "v=0\nm=audio 9 RTP/AVP 8\na=rtpmap:8 PCMA/8000\n",
			mustHave: []string{"m=audio 40000 RTP/AVP 8\r\n", "a=rtpmap:8 PCMA/8000\r\n"},
		},
		{
			name:     "unknown codec falls back to first",
			offer:    "v=0\nm=audio 9 RTP/AVP 18 4\n",
			mustHave: []string{"m=audio 40000 RTP/AVP 18\r\n"},
		},
		{name: "empty offer", offer: "", wantErr: true},
		{name: "video only", offer: "v=0\nm=video 9 RTP/AVP 96\n", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := buildAnswerSDP([]byte(tt.offer), "10.0.0.2", 40000, 0, 42)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got SDP:\n%s", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			for _, s := range tt.mustHave {
				if !strings.Contains(string(got), s) {
					t.Errorf("answer missing %q\n%s", s, got)
				}
			}
			// The answer must have exactly as many m= lines as the offer.
			if want, have := strings.Count(tt.offer, "m="), strings.Count(string(got), "m="); want != have {
				t.Errorf("m= line count: offer %d, answer %d", want, have)
			}
		})
	}
}

// With a video port, the door's H.264 stream is accepted with its own fmtp,
// as in the lab's two-way tests (docs/kv8413-findings.md §2.5).
func TestBuildAnswerSDPAcceptsVideo(t *testing.T) {
	got, err := buildAnswerSDP([]byte(stationOffer), "192.0.2.20", 40000, 40002, 42)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	ans := string(got)
	video := ans[strings.Index(ans, "m=video"):]
	for _, want := range []string{
		"m=video 40002 RTP/AVP 96\r\n",
		"a=rtpmap:96 H264/90000\r\n",
		"a=fmtp:96 profile-level-id=42801F;packetization-mode=1\r\n",
		"a=sendrecv\r\n",
	} {
		if !strings.Contains(video, want) {
			t.Errorf("video section missing %q\n%s", want, ans)
		}
	}
	if !strings.Contains(ans, "m=audio 40000 RTP/AVP 0\r\n") {
		t.Errorf("audio must still be accepted\n%s", ans)
	}
}
