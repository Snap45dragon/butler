package main

import "regexp"

// digestSecretRe matches the parts of a SIP digest Authorization header that
// could be replayed or brute-forced offline. The nonce/realm are left intact
// because they are useful when reading traces and are not secret on their own.
//
// (?i) makes the match case-insensitive: header params are case-insensitive in
// SIP, and some devices send "Response=".
var digestSecretRe = regexp.MustCompile(`(?i)\b(response|cnonce)\s*=\s*("[^"]*"|[^,\s]+)`)

// redactSIP removes digest secrets from a raw SIP message before it is logged.
// The session password itself never appears on the wire, but the digest
// response is derived from it and must not end up in logs or git.
func redactSIP(msg []byte) []byte {
	return digestSecretRe.ReplaceAll(msg, []byte(`$1="<redacted>"`))
}
