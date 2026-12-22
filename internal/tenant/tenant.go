// Package tenant keeps what one user stores apart from everything else: the user's name in storage keys, and the
// collections only they can search.
package tenant

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"strconv"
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

// maxCollectionsPerSearch is how many collections one search reads.
const maxCollectionsPerSearch = 5

// AskedCollections returns the collections a search call names: `collectionId`, `collection` and the list
// `collections`. Without any of them it reads the default one, and `collections: false` means none. isChosen is set when
// the caller decided.
func AskedCollections(payload map[string]any) (names []string, isChosen bool) {
	list, isList := payload["collections"].([]any)
	wanted := append([]any{payload["collectionId"], payload["collection"]}, list...)
	isChosen = payload["collectionId"] != nil || payload["collection"] != nil || isList || payload["collections"] == false
	if !isChosen {
		return []string{"default"}, false
	}
	for _, v := range wanted {
		name, _ := v.(string)
		if name = strings.TrimSpace(name); name != "" && !slices.Contains(names, name) && len(names) < maxCollectionsPerSearch {
			names = append(names, name)
		}
	}
	return names, true
}

// MayReadRun reports whether caller may read a stored run. caller is nil when the request names no user: it then gets
// only what belongs to nobody or is not private.
func MayReadRun(runOwner, visibility string, caller *string) bool {
	if caller != nil {
		return cmp.Or(runOwner, Owner) == *caller
	}
	return visibility != "private" || runOwner == ""
}

// ReadsPrivateOnly reports whether a caller gets only artifacts stored under their own name. That holds for members, and
// for anyone who asks for private ones. Others read their own first, and then the public ones.
func ReadsPrivateOnly(userID, role, visibility string) bool {
	return visibility == "private" || (userID != "" && User(userID) != Owner && role != Owner)
}

// CollectionSearchPlan holds the resolved parameters for GET/POST /v1/collections/:id/search.
type CollectionSearchPlan struct {
	Collection Collection `json:"collection"`
	Query      string     `json:"query"`
	Limit      float64    `json:"limit"`
	IsPrivate  bool       `json:"isPrivate"`
}

// ReadCollectionSearch merges query parameters and optional POST JSON body for collection search.
func ReadCollectionSearch(id, userID, method string, callPrivate bool, queryParams map[string]string, payload map[string]any) (CollectionSearchPlan, *callerinput.Refusal) {
	query := ""
	if q, ok := queryParams["q"]; ok {
		query = q
	} else if q, ok := queryParams["query"]; ok {
		query = q
	}
	limit := 10.0
	if rawLimit, ok := queryParams["limit"]; ok {
		if f, err := strconv.ParseFloat(strings.TrimSpace(rawLimit), 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			limit = f
		}
	}
	reqVis := queryParams["visibility"]
	if strings.EqualFold(method, "POST") && payload != nil {
		if q, ok := payload["query"].(string); ok {
			query = q
		} else if q, ok := payload["q"].(string); ok {
			query = q
		}
		if f, ok := payload["limit"].(float64); ok && !math.IsNaN(f) && !math.IsInf(f, 0) {
			limit = f
		}
		if vis, ok := payload["visibility"].(string); ok {
			reqVis = vis
		}
	}
	isPrivate := callPrivate || strings.EqualFold(strings.TrimSpace(reqVis), "private")
	col, refusal := ResolveCollection(id, userID, isPrivate)
	if refusal != nil {
		return CollectionSearchPlan{IsPrivate: isPrivate}, refusal
	}
	return CollectionSearchPlan{Collection: col, Query: query, Limit: limit, IsPrivate: isPrivate}, nil
}
