package main

import (
	"strings"
	"testing"
)

func TestParseFlagsWebMode(t *testing.T) {
	base := []string{"-station", "192.0.2.10:5065", "-local-ip", "192.0.2.20"}
	tests := []struct {
		name    string
		args    []string
		wantErr string // "" means valid
	}{
		{name: "web with answer", args: []string{"-answer", "-web", "127.0.0.1:8080"}},
		{name: "web with answer and TLS", args: []string{"-answer", "-web", ":8443", "-web-tls"}},
		{name: "web without answer", args: []string{"-web", "127.0.0.1:8080"}, wantErr: "-web needs -answer"},
		{name: "web with echo", args: []string{"-answer", "-echo", "-web", "127.0.0.1:8080"}, wantErr: "drop -echo"},
		{name: "web with tone", args: []string{"-answer", "-tone", "-web", "127.0.0.1:8080"}, wantErr: "drop -echo"},
		{name: "TLS without web", args: []string{"-answer", "-web-tls"}, wantErr: "-web-tls needs -web"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseFlags(append(append([]string{}, base...), tt.args...))
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("error %v, want one containing %q", err, tt.wantErr)
			}
		})
	}
}
