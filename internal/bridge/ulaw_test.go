package bridge

import (
	"bytes"
	"testing"
)

func TestFramer(t *testing.T) {
	tests := []struct {
		name   string
		chunks []int // sizes of the payloads written, in order
		want   []int // sizes of the frames emitted
	}{
		{name: "two 20 ms packets make one 40 ms frame", chunks: []int{160, 160}, want: []int{320}},
		{name: "one 20 ms packet waits for the next", chunks: []int{160}, want: nil},
		{name: "uneven packets are regrouped", chunks: []int{240, 240, 160}, want: []int{320, 320}},
		{name: "a 40 ms packet passes straight through", chunks: []int{320}, want: []int{320}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []int
			var all []byte
			f := framer{size: 320, emit: func(frame []byte) {
				got = append(got, len(frame))
				all = append(all, frame...)
			}}
			var in []byte
			next := byte(0)
			for _, n := range tt.chunks {
				chunk := make([]byte, n)
				for i := range chunk {
					chunk[i] = next
					next++
				}
				in = append(in, chunk...)
				f.write(chunk)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("frames %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("frames %v, want %v", got, tt.want)
				}
			}
			if !bytes.Equal(all, in[:len(all)]) {
				t.Error("frames do not carry the input bytes in order")
			}
		})
	}
}
