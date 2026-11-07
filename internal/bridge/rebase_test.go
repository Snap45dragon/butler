package bridge

import "testing"

func TestRebaser(t *testing.T) {
	type in struct {
		seq uint16
		ts  uint32
	}
	tests := []struct {
		name    string
		maxJump uint32
		step    uint32
		packets []in
		wantSeq []uint16 // relative to the first output
		wantTs  []uint32 // relative to the first output
	}{
		{
			name: "steady stream keeps its spacing", maxJump: 16000, step: 320,
			packets: []in{{100, 5000}, {101, 5320}, {102, 5640}},
			wantSeq: []uint16{0, 1, 2}, wantTs: []uint32{0, 320, 640},
		},
		{
			// A new call: the door restarts its numbering. The browser must
			// see a continuous stream, or its jitter buffer drops packets.
			name: "a new call continues where the last one stopped", maxJump: 16000, step: 320,
			packets: []in{{100, 5000}, {101, 5320}, {7, 900000}, {8, 900320}},
			wantSeq: []uint16{0, 1, 2, 3}, wantTs: []uint32{0, 320, 640, 960},
		},
		{
			name: "a lost packet keeps its gap", maxJump: 16000, step: 320,
			packets: []in{{100, 5000}, {102, 5640}},
			wantSeq: []uint16{0, 2}, wantTs: []uint32{0, 640},
		},
		{
			name: "video frames share a timestamp", maxJump: 180000, step: 3600,
			packets: []in{{1, 90000}, {2, 90000}, {3, 93600}},
			wantSeq: []uint16{0, 1, 2}, wantTs: []uint32{0, 0, 3600},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := rebaser{maxJump: tt.maxJump, step: tt.step, seq: 1000, outTs: 77}
			var seq0 uint16
			var ts0 uint32
			for i, p := range tt.packets {
				seq, ts := r.next(p.seq, p.ts)
				if i == 0 {
					seq0, ts0 = seq, ts
				}
				if seq-seq0 != tt.wantSeq[i] || ts-ts0 != tt.wantTs[i] {
					t.Errorf("packet %d: seq +%d ts +%d, want +%d +%d", i, seq-seq0, ts-ts0, tt.wantSeq[i], tt.wantTs[i])
				}
			}
		})
	}
}
