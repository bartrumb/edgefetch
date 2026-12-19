// Package tenant keeps what one user stores apart from everything else: the user's name in storage keys, and the
// collections only they can search.
package tenant

import (
	"regexp"
	"strings"
	"sync"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
)

// Owner is the user who runs the hub, and everyone whose name is not known.
const Owner = "owner"

const (
	maxUserLength    = 64
	maxKeyLength     = 128 // of a collection, with the user in front
	privatePrefix    = "private:"
	collectionSymbol = `[A-Za-z0-9_.:-]`
)

var (
	reCollectionName = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^` + collectionSymbol + `{1,64}$`) })
	reCollectionKey  = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^` + collectionSymbol + `{1,128}$`) })
)

// User returns the name of a user as storage keys have it.
func User(id string) string {
	var sb strings.Builder
	for _, r := range strings.TrimSpace(id) {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			sb.WriteRune(r)
			continue
		}
		sb.WriteByte('_')
		if r > 0xffff {
			sb.WriteByte('_') // such a character counts twice in JavaScript, which wrote the keys that exist
		}
	}
	if name := sb.String(); name != "" {
		return name[:min(len(name), maxUserLength)]
	}
	return Owner
}

// Collection is a collection that a caller named.
type Collection struct {
	Key  string `json:"key"`  // what its passages are stored under
	Name string `json:"name"` // what the caller calls it
}

// ResolveCollection finds the collection a caller means by name. What a member stores, and what the owner stores as
// private, is kept apart under the user's name. Callers cannot write that form themselves.
func ResolveCollection(name, userID string, private bool) (Collection, *callerinput.Refusal) {
	name, user := strings.TrimSpace(name), User(userID)
	if strings.HasPrefix(name, privatePrefix) {
		return Collection{}, &callerinput.Refusal{Status: 403, Code: "forbidden_collection", Message: `A collection name must not start with "private:". Use the name alone; it always means your own collection.`}
	}
	if !reCollectionName().MatchString(name) {
		return Collection{}, callerinput.Refuse("invalid_collection_id", "Invalid collection identifier")
	}
	c := Collection{Key: CollectionKey(name, user, private), Name: name}
	if len(c.Key) > maxKeyLength {
		return Collection{}, callerinput.Refuse("invalid_collection_id", "Collection identifier exceeds maximum length")
	}
	return c, nil
}

// CollectionKey returns the key for a name or key this hub stored itself.
func CollectionKey(stored, userID string, private bool) string {
	user := User(userID)
	if own := privatePrefix + user + ":"; (private || user != Owner) && !strings.HasPrefix(stored, own) {
		return own + stored
	}
	return stored
}

// ValidCollectionKey reports whether key can be the key of a collection.
func ValidCollectionKey(key string) bool { return reCollectionKey().MatchString(key) }

// CollectionName returns the name of a stored collection as its user knows it.
func CollectionName(key, userID string) string {
	if name, own := strings.CutPrefix(key, privatePrefix+User(userID)+":"); own && reCollectionName().MatchString(name) {
		return name
	}
	return key
}
