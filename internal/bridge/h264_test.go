package bridge

import (
	"bytes"
	"testing"

	"github.com/pion/rtp"
)

// reassemble rebuilds one NAL unit from the payloads of a run of packets
// produced by splitH264, so tests can check that nothing was lost.
func reassemble(t *testing.T, pkts []*rtp.Packet) []byte {
	t.Helper()
	if len(pkts) == 1 && pkts[0].Payload[0]&0x1f != fuA {
		return pkts[0].Payload
	}
	var nal []byte
	for i, p := range pkts {
		ind, hdr := p.Payload[0], p.Payload[1]
		if ind&0x1f != fuA {
			t.Fatalf("packet %d is not FU-A: type %d", i, ind&0x1f)
		}
		if i == 0 {
			nal = append(nal, ind&0xe0|hdr&0x1f) // rebuild the NAL header
		}
		nal = append(nal, p.Payload[2:]...)
	}
	return nal
}

func TestSplitH264(t *testing.T) {
	big := func(header byte, n int) []byte {
		b := make([]byte, n)
		b[0] = header
		for i := 1; i < n; i++ {
			b[i] = byte(i)
		}
		return b
	}
	tests := []struct {
		name        string
		payload     []byte
		marker      bool
		wantPackets int
		// wantNAL is the NAL unit the receiver should rebuild (nil: same as payload).
		wantNAL []byte
	}{
		{name: "small packet passes through", payload: big(0x41, 500), marker: true, wantPackets: 1},
		{name: "exactly at the limit passes through", payload: big(0x41, 1200), wantPackets: 1},
		// 0x65 = NRI 3, type 5 (IDR slice). 3000 bytes -> 2999 data bytes in
		// chunks of 1198 -> 3 FU-A packets.
		{name: "oversized single NAL becomes FU-A", payload: big(0x65, 3000), marker: true, wantPackets: 3},
		{
			// An FU-A start fragment from the station (indicator 0x7c, header
			// S=1 type 5) that is itself too big gets split again.
			name:        "oversized FU-A fragment is re-split",
			payload:     append([]byte{0x7c, 0x85}, big(0xaa, 2500)...),
			wantPackets: 3,
			wantNAL:     append([]byte{0x65}, big(0xaa, 2500)...),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := &rtp.Packet{Header: rtp.Header{Marker: tt.marker, Timestamp: 9000, PayloadType: 96}, Payload: tt.payload}
			got := splitH264(in, 1200)
			if len(got) != tt.wantPackets {
				t.Fatalf("got %d packets, want %d", len(got), tt.wantPackets)
			}
			for i, p := range got {
				if len(p.Payload) > 1200 {
					t.Errorf("packet %d payload %d bytes, over the limit", i, len(p.Payload))
				}
				if p.Timestamp != 9000 {
					t.Errorf("packet %d timestamp %d, want 9000 (one frame)", i, p.Timestamp)
				}
				if last := i == len(got)-1; p.Marker != (tt.marker && last) {
					t.Errorf("packet %d marker %v, want %v", i, p.Marker, tt.marker && last)
				}
			}
			want := tt.wantNAL
			if want == nil {
				want = tt.payload
			}
			if tt.wantNAL != nil {
				// A re-split FU-A start fragment rebuilds the NAL prefix only
				// up to this fragment; it must still end with E=0.
				if got[len(got)-1].Payload[1]&0x40 != 0 {
					t.Error("re-split start fragment must not gain the end bit")
				}
				if got[0].Payload[1]&0x80 == 0 {
					t.Error("first re-split fragment lost the start bit")
				}
			}
			if !bytes.Equal(reassemble(t, got), want) {
				t.Error("reassembled NAL differs from the input")
			}
		})
	}
}
