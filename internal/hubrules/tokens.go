// Package hubrules decides who may use a hub: callers, nodes, dashboard users and OAuth clients.
//
// The Go hub calls it directly and the Worker calls it through WebAssembly, so every rule is written once. It only takes
// data and returns decisions. Time, random values, hashes and signatures come from the caller, because the WebAssembly
// build may not contain crypto packages.
package hubrules

import (
	"fmt"
	"strings"
)

// MinTokenLength is the shortest secret that can let anybody in. A shorter one is treated as not set.
const MinTokenLength = 24

// SameText compares two texts in a time that does not depend on where they differ.
func SameText(a, b string) bool {
	diff := len(a) ^ len(b)
	for i := 0; i < max(len(a), len(b)); i++ {
		var x, y byte
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		diff |= int(x ^ y)
	}
	return diff == 0
}

// MatchesSecret reports whether a presented token is one of the secrets.
func MatchesSecret(presented string, secrets ...string) bool {
	matched := false
	for _, secret := range secrets {
		if len(secret) >= MinTokenLength && SameText(presented, secret) {
			matched = true
		}
	}
	return matched && presented != ""
}

// Bearer is the token in an Authorization header, or "".
func Bearer(authorization string) string {
	const scheme = "bearer"
	h := strings.TrimSpace(authorization)
	if len(h) <= len(scheme) || !strings.EqualFold(h[:len(scheme)], scheme) {
		return ""
	}
	token := strings.TrimSpace(h[len(scheme):])
	if token == h[len(scheme):] {
		return "" // no space after "Bearer"
	}
	return oneWord(token)
}

// PresentedToken is the token of a caller: the bearer token, else the API key header.
func PresentedToken(authorization, apiKey string) string {
	if token := Bearer(authorization); token != "" {
		return token
	}
	return oneWord(strings.TrimSpace(apiKey))
}

func oneWord(s string) string {
	if len(strings.Fields(s)) != 1 {
		return ""
	}
	return s
}

// TokenHint is what a log may say about a token: the prefix of a token that the dashboard issued, which the Fleet tab
// also shows, otherwise only its length.
func TokenHint(token string) string {
	if strings.HasPrefix(token, NodeTokenPrefix) && len(token) >= nodeTokenHintLength {
		return token[:nodeTokenHintLength]
	}
	return fmt.Sprintf("len:%d", len(token))
}
