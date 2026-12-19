package hubrules

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
)

const (
	maxCallerKeys    = 200
	maxCallerKeyName = 64
	maxRouteLabel    = 120
)

// callerKeyScopes is what a caller key may be allowed to do, in the order in which the scopes are stored.
var callerKeyScopes = []string{"fetch", "mcp", "admin-read"}

// A key is ef_<public prefix>_<secret>.
var callerKeyShape = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`^ef_([A-Za-z0-9]{12})_[A-Za-z0-9_-]{43,128}$`)
})

// CallerKeyPrefix is the public part of a caller key, "" for any other token. What has the shape of a caller key is
// never tried as another kind of token.
func CallerKeyPrefix(token string) string {
	if m := callerKeyShape().FindStringSubmatch(token); m != nil {
		return m[1]
	}
	return ""
}

// CallerKeyScope is the scope that a caller key needs for a path.
func CallerKeyScope(path string) string {
	switch {
	case path == "/mcp" || strings.HasPrefix(path, "/mcp/"):
		return "mcp"
	case path == "/agents":
		return "admin-read"
	}
	return "fetch"
}

// RouteLabel names a request in the record of uses. The query stays out of it: it can hold addresses and tokens.
func RouteLabel(method, path string) string {
	path, _, _ = strings.Cut(path, "?")
	return firstRunes(strings.ToUpper(method)+" "+path, maxRouteLabel)
}

// CallerKeyRequest is what the owner wants a caller key to be.
type CallerKeyRequest struct {
	Name   string   `json:"name"`
	Scopes []string `json:"scopes,omitempty"`
}

// ReadCallerKey reads a request for a new name of a key, or for a new key while live keys exist.
func ReadCallerKey(fields map[string]json.RawMessage, rename bool, live int) (CallerKeyRequest, *AdminRefusal) {
	raw, _ := OptionalText(fields, "name")
	visible := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, raw)
	req := CallerKeyRequest{Name: strings.TrimSpace(firstRunes(strings.TrimSpace(visible), maxCallerKeyName))}
	if req.Name == "" {
		return req, &AdminRefusal{400, "invalid_name", "Give the key a name (who or what will use it)."}
	}
	if rename {
		return req, nil
	}
	var ok bool
	if req.Scopes, ok = readCallerKeyScopes(fields["scopes"]); !ok {
		return req, &AdminRefusal{400, "invalid_scopes", "Pick at least one scope: fetch, mcp or admin-read."}
	}
	if live >= maxCallerKeys {
		return req, &AdminRefusal{409, "too_many_keys", fmt.Sprintf("Revoke an unused key first (limit %d).", maxCallerKeys)}
	}
	return req, nil
}

// readCallerKeyScopes reads a list of scopes. Without a list, a key may only fetch.
func readCallerKeyScopes(raw json.RawMessage) ([]string, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return []string{"fetch"}, true
	}
	var asked []*string
	if json.Unmarshal(raw, &asked) != nil || len(asked) == 0 || len(asked) > len(callerKeyScopes) {
		return nil, false
	}
	wanted := map[string]bool{}
	for _, scope := range asked {
		if scope == nil || !slices.Contains(callerKeyScopes, *scope) {
			return nil, false
		}
		wanted[*scope] = true
	}
	return slices.DeleteFunc(slices.Clone(callerKeyScopes), func(s string) bool { return !wanted[s] }), true
}

func firstRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
