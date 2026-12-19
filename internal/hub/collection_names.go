package hub

import (
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
	"github.com/bartrumb/edgefetch/v2/internal/tenant"
)

// checkCollectionName returns the refusal of a collection name that a caller may not use. This hub keeps a member's
// collections under "u:<user>:", so no name may start like that either.
func checkCollectionName(name, ownerID string) *callerinput.Refusal {
	if strings.HasPrefix(strings.TrimSpace(name), "u:") {
		return &callerinput.Refusal{Status: 403, Code: "forbidden_collection", Message: `A collection name must not start with "u:". Use the name alone; it always means your own collection.`}
	}
	_, refusal := tenant.ResolveCollection(name, ownerID, false)
	return refusal
}
