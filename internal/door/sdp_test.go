package door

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

func TestAnswerSDP(t *testing.T) {
	tests := []struct {
		name     string
		offer    string
		wantErr  bool
		mustHave []string
		mustNot  []string
	}{
		{
			name:  "door offer: attributes copied, PCMU and H.264 accepted",
			offer: stationOffer,
			mustHave: []string{
				"c=IN IP4 192.0.2.20\r\n",
				"a=doorFloor:1\r\n", "a=responseType:0\r\n", "a=doorType:2\r\n", "a=isSpecialType:0\r\n",
				"a=isConfirm:0\r\n", "a=version:V2.0.0\r\n", "a=isCall:1\r\n",
				"m=audio 40000 RTP/AVP 0\r\na=rtpmap:0 PCMU/8000\r\na=sendrecv\r\n",
				"m=video 40002 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 profile-level-id=42801F;packetization-mode=1\r\na=sendrecv\r\n",
			},
			mustNot: []string{"lockNum"},
		},
		{
			name:     "unknown extra stream is rejected with port 0",
			offer:    "v=0\nm=audio 9 RTP/AVP 0\nm=application 9 UDP/BFCP *\n",
			mustHave: []string{"m=audio 40000 RTP/AVP 0\r\n", "m=application 0 UDP/BFCP *\r\n"},
		},
		{
			name:     "non-H.264 video is rejected",
			offer:    "v=0\nm=audio 9 RTP/AVP 0\nm=video 9 RTP/AVP 97\na=rtpmap:97 VP8/90000\n",
			mustHave: []string{"m=video 0 RTP/AVP 97\r\n"},
		},
		{name: "no PCMU", offer: "v=0\nm=audio 9 RTP/AVP 8\na=rtpmap:8 PCMA/8000\n", wantErr: true},
		{name: "empty offer", offer: "", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := answerSDP([]byte(tt.offer), "192.0.2.20", 40000, 40002, 42)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got:\n%s", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			ans := string(got)
			for _, s := range tt.mustHave {
				if !strings.Contains(ans, s) {
					t.Errorf("answer missing %q\n%s", s, ans)
				}
			}
			for _, s := range tt.mustNot {
				if strings.Contains(ans, s) {
					t.Errorf("answer must not contain %q\n%s", s, ans)
				}
			}
			if first := strings.Index(ans, "m="); strings.Index(ans, "a=doorFloor") > first && strings.Contains(ans, "a=doorFloor") {
				t.Error("copied attributes must be session-level, before the first m= line")
			}
			if want, have := strings.Count(tt.offer, "m="), strings.Count(ans, "m="); want != have {
				t.Errorf("m= lines: offer %d, answer %d", want, have)
			}
		})
	}
}

func TestAudioAddr(t *testing.T) {
	tests := []struct {
		name, sdp, want string
		wantErr         bool
	}{
		{name: "door offer", sdp: stationOffer, want: "192.0.2.10:9654"},
		{name: "media-level c= wins", sdp: "v=0\nc=IN IP4 10.0.0.1\nm=audio 5000 RTP/AVP 0\nc=IN IP4 10.0.0.9\n", want: "10.0.0.9:5000"},
		{name: "no audio", sdp: "v=0\nc=IN IP4 10.0.0.1\nm=video 5000 RTP/AVP 96\n", wantErr: true},
		{name: "no address", sdp: "v=0\nm=audio 5000 RTP/AVP 0\n", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := audioAddr([]byte(tt.sdp))
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Fatalf("audioAddr = %q, %v; want %q, error %v", got, err, tt.want, tt.wantErr)
			}
		})
	}
}
