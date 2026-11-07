package door

import "testing"

func TestSeqCounter(t *testing.T) {
	tests := []struct {
		name                  string
		seqs                  []uint16
		packets, lost, unordr int
	}{
		{name: "clean", seqs: []uint16{1, 2, 3, 4}, packets: 4},
		{name: "one lost", seqs: []uint16{1, 2, 4, 5}, packets: 4, lost: 1},
		{name: "wraps cleanly", seqs: []uint16{65534, 65535, 0, 1}, packets: 4},
		{name: "duplicate", seqs: []uint16{1, 2, 2, 3}, packets: 4, unordr: 1},
		{name: "late packet", seqs: []uint16{1, 3, 2, 4}, packets: 4, lost: 1, unordr: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var c seqCounter
			for _, s := range tt.seqs {
				c.add(s)
			}
			if c.packets != tt.packets || c.lost != tt.lost || c.unordered != tt.unordr {
				t.Errorf("got %d packets, %d lost, %d late or duplicated; want %d, %d, %d",
					c.packets, c.lost, c.unordered, tt.packets, tt.lost, tt.unordr)
			}
		})
	}
}
