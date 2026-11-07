package bridge

import "testing"

func TestRebaser(t *testing.T) {
	type in struct {
		seq uint16
		ts  uint32
	}
	type out struct {
		seq  uint16 // relative to the first output
		ts   uint32 // relative to the first output
		drop bool
	}
	tests := []struct {
		name    string
		maxJump uint32
		step    uint32
		packets []in
		want    []out
	}{
		{
			name: "steady stream keeps its spacing", maxJump: 16000, step: 320,
			packets: []in{{100, 5000}, {101, 5320}, {102, 5640}},
			want:    []out{{0, 0, false}, {1, 320, false}, {2, 640, false}},
		},
		{
			// A new call: the door restarts its numbering. The browser must
			// see a continuous stream, or its jitter buffer drops packets.
			name: "a new call continues where the last one stopped", maxJump: 16000, step: 320,
			packets: []in{{100, 5000}, {101, 5320}, {7, 900000}, {8, 900320}},
			want:    []out{{0, 0, false}, {1, 320, false}, {2, 640, false}, {3, 960, false}},
		},
		{
			name: "a lost packet keeps its gap", maxJump: 16000, step: 320,
			packets: []in{{100, 5000}, {102, 5640}},
			want:    []out{{0, 0, false}, {2, 640, false}},
		},
		{
			name: "video frames share a timestamp", maxJump: 180000, step: 3600,
			packets: []in{{1, 90000}, {2, 90000}, {3, 93600}},
			want:    []out{{0, 0, false}, {1, 0, false}, {2, 3600, false}},
		},
		{
			// Seen on Wi-Fi. Treating a duplicate as a new stream used to
			// shift every later timestamp and leave a hole the browser could
			// never fill, breaking video until the next keyframe.
			name: "a duplicate is dropped and changes nothing", maxJump: 180000, step: 3600,
			packets: []in{{10, 90000}, {11, 90000}, {11, 90000}, {12, 93600}},
			want:    []out{{0, 0, false}, {1, 0, false}, {0, 0, true}, {2, 3600, false}},
		},
		{
			name: "a late packet is dropped and changes nothing", maxJump: 180000, step: 3600,
			packets: []in{{10, 90000}, {12, 93600}, {11, 90000}, {13, 93600}},
			want:    []out{{0, 0, false}, {2, 3600, false}, {0, 0, true}, {3, 3600, false}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := rebaser{maxJump: tt.maxJump, step: tt.step, seq: 1000, outTs: 77}
			var seq0 uint16
			var ts0 uint32
			for i, p := range tt.packets {
				seq, ts, ok := r.next(p.seq, p.ts)
				if i == 0 {
					seq0, ts0 = seq, ts
				}
				w := tt.want[i]
				if !ok != w.drop {
					t.Fatalf("packet %d: kept=%v, want dropped=%v", i, ok, w.drop)
				}
				if ok && (seq-seq0 != w.seq || ts-ts0 != w.ts) {
					t.Errorf("packet %d: seq +%d ts +%d, want +%d +%d", i, seq-seq0, ts-ts0, w.seq, w.ts)
				}
			}
		})
	}
}
