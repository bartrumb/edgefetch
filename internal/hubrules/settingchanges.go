package hubrules

import (
	"encoding/json"
	"fmt"
	"slices"
)

const maxNodeTokens = 200

// Texts reads the named fields of a request. A field that is missing or not text is "".
func Texts(fields map[string]json.RawMessage, names []string) map[string]string {
	texts := map[string]string{}
	for _, name := range names {
		texts[name], _ = OptionalText(fields, name)
	}
	return texts
}

// CheckNodeToken reads the site ID in a request for a new node token, or for the end of one. withToken are the sites that
// have a token; a new one for such a site replaces the old one.
func CheckNodeToken(typed string, withToken []string, revoke bool) (siteID string, hasToken bool, refusal *AdminRefusal) {
	siteID = SiteID(typed)
	if !ValidSiteID(siteID) {
		return "", false, &AdminRefusal{400, "invalid_site_id", `Site ID: 1-32 lowercase letters, digits, "-" or "_", starting with a letter or digit.`}
	}
	hasToken = slices.Contains(withToken, siteID)
	switch {
	case revoke && !hasToken:
		refusal = &AdminRefusal{Status: 404, Error: "node_token_not_found"}
	case !revoke && !hasToken && len(withToken) >= maxNodeTokens:
		refusal = &AdminRefusal{409, "node_token_limit", fmt.Sprintf("At most %d node tokens.", maxNodeTokens)}
	}
	return siteID, hasToken, refusal
}

// ReadBypassHosts reads the new list of sites whose robots.txt the hub ignores. The sites themselves are checked later.
func ReadBypassHosts(fields map[string]json.RawMessage) ([]string, *AdminRefusal) {
	refusal := &AdminRefusal{400, "invalid_hosts", "hosts must be a JSON array of hostname strings."}
	for _, name := range []string{"hosts", "adminHosts", "robots_bypass_hosts"} {
		raw, given := fields[name]
		if !given {
			continue
		}
		var items []*string
		if json.Unmarshal(raw, &items) != nil || items == nil || slices.Contains(items, nil) {
			return nil, refusal
		}
		hosts := make([]string, 0, len(items))
		for _, item := range items {
			hosts = append(hosts, *item)
		}
		return hosts, nil
	}
	return nil, refusal
}

// ShareOwner is whose MCP server a request shares. Only an owner of the hub may name someone else.
func ShareOwner(callerID, role, named string) (string, *AdminRefusal) {
	if named == "" || named == callerID {
		return callerID, nil
	}
	if role != "owner" {
		return "", &AdminRefusal{403, "forbidden_role", "Members can only share their own MCP servers."}
	}
	return named, nil
}
