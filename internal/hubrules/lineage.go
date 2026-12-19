package hubrules

import (
	"regexp"
	"strconv"
	"sync"
)

var lineageToken = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^efr_(grant_[A-Za-z0-9_-]{8,40})\.([0-9]{1,12})\.([A-Za-z0-9_-]{16,64})\.([A-Za-z0-9_-]{22})$`)
})

// Lineage is what a refresh token of the Worker says about itself: its grant and how often that grant was refreshed.
// Nothing of it counts before the signature is checked over Signed.
type Lineage struct {
	// Signed is empty for the older tokens that are one random text.
	Signed     string `json:"signed,omitempty"`
	GrantID    string `json:"grantId,omitempty"`
	Generation int64  `json:"generation"`
	Signature  string `json:"signature,omitempty"`
}

// ReadLineage takes a refresh token apart. The client is part of the signed text, so that a stolen token does not work
// for another client.
func ReadLineage(token, clientID string) Lineage {
	m := lineageToken().FindStringSubmatch(token)
	if m == nil {
		return Lineage{}
	}
	generation, _ := strconv.ParseInt(m[2], 10, 64)
	return Lineage{Signed: m[1] + "." + m[2] + "." + clientID + "." + m[3], GrantID: m[1], Generation: generation, Signature: m[4]}
}
