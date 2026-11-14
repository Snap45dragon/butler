package main

import (
	"strings"
	"testing"
)

func TestParseFlags(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "minimal", args: []string{"-door", "192.0.2.10:5065", "-local-ip", "192.0.2.20"}},
		{name: "phones over HTTPS", args: []string{"-door", "192.0.2.10:5065", "-local-ip", "192.0.2.20", "-listen", ":8443", "-tls"}},
		{name: "no door", args: []string{"-local-ip", "192.0.2.20"}, wantErr: "-door"},
		{name: "door without port", args: []string{"-door", "192.0.2.10", "-local-ip", "192.0.2.20"}, wantErr: "-door"},
		{name: "no local IP", args: []string{"-door", "192.0.2.10:5065"}, wantErr: "-local-ip"},
		{name: "bad listen", args: []string{"-door", "192.0.2.10:5065", "-local-ip", "192.0.2.20", "-listen", "8080"}, wantErr: "-listen"},
		{name: "certificate files", args: []string{"-door", "192.0.2.10:5065", "-local-ip", "192.0.2.20", "-listen", ":8443", "-tls-cert", "c.pem", "-tls-key", "k.pem"}},
		{name: "certificate without key", args: []string{"-door", "192.0.2.10:5065", "-local-ip", "192.0.2.20", "-tls-cert", "c.pem"}, wantErr: "-tls-key"},
		{name: "key without certificate", args: []string{"-door", "192.0.2.10:5065", "-local-ip", "192.0.2.20", "-tls-key", "k.pem"}, wantErr: "-tls-cert"},
		{name: "both kinds of TLS", args: []string{"-door", "192.0.2.10:5065", "-local-ip", "192.0.2.20", "-tls", "-tls-cert", "c.pem", "-tls-key", "k.pem"}, wantErr: "-tls"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseFlags(tt.args)
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("error %v, want one mentioning %s", err, tt.wantErr)
			}
		})
	}
}
