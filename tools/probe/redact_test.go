package main

import (
	"strings"
	"testing"
)

func TestRedactSIP(t *testing.T) {
	tests := []struct {
		name        string
		in          string
		mustHave    []string
		mustNotHave []string
	}{
		{
			name: "quoted response and cnonce",
			in: "REGISTER sip:10.0.0.5:5065 SIP/2.0\r\n" +
				`Authorization: Digest username="10010110001", realm="hik", nonce="abc", uri="sip:10.0.0.5:5065", response="0123456789abcdef", cnonce="secretcn", qop=auth, nc=00000001` + "\r\n\r\n",
			mustHave:    []string{`response="<redacted>"`, `cnonce="<redacted>"`, `nonce="abc"`, `username="10010110001"`},
			mustNotHave: []string{"0123456789abcdef", "secretcn"},
		},
		{
			name:        "unquoted and mixed case",
			in:          "Authorization: Digest Response=deadbeef,realm=x\r\n",
			mustHave:    []string{`Response="<redacted>"`, "realm=x"},
			mustNotHave: []string{"deadbeef"},
		},
		{
			name:     "no auth header is untouched",
			in:       "INVITE sip:10010110001@10.0.0.2 SIP/2.0\r\n\r\n",
			mustHave: []string{"INVITE sip:10010110001@10.0.0.2 SIP/2.0"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := string(redactSIP([]byte(tt.in)))
			for _, s := range tt.mustHave {
				if !strings.Contains(got, s) {
					t.Errorf("output missing %q\n%s", s, got)
				}
			}
			for _, s := range tt.mustNotHave {
				if strings.Contains(got, s) {
					t.Errorf("output still contains secret %q\n%s", s, got)
				}
			}
		})
	}
}
