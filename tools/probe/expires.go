package main

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var contactExpiresRe = regexp.MustCompile(`(?i);\s*expires\s*=\s*(\d+)`)

// grantedExpires works out how long the registrar accepted our binding for.
//
// RFC 3261 10.2.4: the 200 OK lists the bindings with an "expires" param on
// each Contact; a registrar may also (or instead) send an Expires header.
// The Contact param for our own binding wins, then the header, then whatever
// we asked for. contacts are raw Contact header values from the response.
func grantedExpires(contacts []string, ourUser string, expiresHeader string, requested int) int {
	for _, c := range contacts {
		// A multi-binding Contact header can contain several comma-separated
		// entries; only trust the one that names our user.
		for _, entry := range strings.Split(c, ",") {
			if !strings.Contains(entry, "sip:"+ourUser+"@") {
				continue
			}
			if m := contactExpiresRe.FindStringSubmatch(entry); m != nil {
				if n, err := strconv.Atoi(m[1]); err == nil {
					return n
				}
			}
		}
	}
	if n, err := strconv.Atoi(strings.TrimSpace(expiresHeader)); err == nil {
		return n
	}
	return requested
}

// refreshDelay schedules the re-REGISTER at 60% of the granted lifetime,
// which sits inside the 50-70% window in the build plan and leaves time for
// a few retries before the binding lapses. It never goes below 5 seconds so
// a misbehaving registrar granting "1" cannot make us spin.
func refreshDelay(granted int) time.Duration {
	d := time.Duration(granted) * time.Second * 6 / 10
	if d < 5*time.Second {
		return 5 * time.Second
	}
	return d
}
