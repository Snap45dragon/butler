package door

import (
	"testing"
	"time"
)

func TestGrantedExpires(t *testing.T) {
	tests := []struct {
		name      string
		contacts  []string
		header    string
		requested int
		want      int
	}{
		{
			name:      "contact param for our user wins",
			contacts:  []string{"<sip:10010110001@10.0.0.2:5060>;expires=120"},
			header:    "300",
			requested: 600,
			want:      120,
		},
		{
			name:      "ignores other users' bindings",
			contacts:  []string{"<sip:10010110002@10.0.0.2:5060>;expires=30, <sip:10010110001@10.0.0.2:5060>;expires=90"},
			requested: 600,
			want:      90,
		},
		{name: "falls back to Expires header", header: " 240 ", requested: 600, want: 240},
		{name: "falls back to requested", requested: 600, want: 600},
		{name: "garbage header falls back", header: "soon", requested: 600, want: 600},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := grantedExpires(tt.contacts, "10010110001", tt.header, tt.requested); got != tt.want {
				t.Errorf("got %d, want %d", got, tt.want)
			}
		})
	}
}

func TestRefreshDelay(t *testing.T) {
	tests := []struct {
		granted int
		want    time.Duration
	}{
		{granted: 3600, want: 2160 * time.Second},
		{granted: 100, want: 60 * time.Second},
		{granted: 1, want: 5 * time.Second},
		{granted: 0, want: 5 * time.Second},
	}
	for _, tt := range tests {
		if got := refreshDelay(tt.granted); got != tt.want {
			t.Errorf("refreshDelay(%d) = %v, want %v", tt.granted, got, tt.want)
		}
	}
}
