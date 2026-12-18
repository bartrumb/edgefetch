package mcpfed

import "strings"

// VendorDirectoryEntry is a vendor-run or virtual server as the registry search and the catalog route show it.
type VendorDirectoryEntry struct {
	ID           string                  `json:"id"`
	ServerID     string                  `json:"serverId"`
	Slug         string                  `json:"slug"`
	Name         string                  `json:"name"`
	Title        string                  `json:"title"`
	Description  string                  `json:"description"`
	Category     string                  `json:"category"`
	Aliases      []string                `json:"aliases,omitempty"`
	Sources      []string                `json:"sources"`
	TrustTier    string                  `json:"trustTier"`
	Untrusted    bool                    `json:"untrusted"`
	ReadOnlyOnly bool                    `json:"readOnlyOnly"`
	HasRemote    bool                    `json:"hasRemote"`
	Remotes      []MCPRemoteEndpointSpec `json:"remotes"`
	Packages     []MCPPackageSpec        `json:"packages"`
	Domains      []string                `json:"domains"`
}

func newVendorDirectoryEntry(id, title, description, category, transport, endpoint string, domains []string) VendorDirectoryEntry {
	return VendorDirectoryEntry{
		ID: id, ServerID: id, Slug: id, Name: id,
		Title: title, Description: description, Category: category,
		Sources: []string{"official-registry"}, TrustTier: "official", HasRemote: true,
		Remotes:  []MCPRemoteEndpointSpec{{Type: transport, URL: endpoint, Headers: []MCPRemoteHeaderSpec{}}},
		Packages: []MCPPackageSpec{},
		Domains:  domains,
	}
}

func (e *VendorDirectoryEntry) matches(needle string) bool {
	texts := append([]string{e.ID, e.Title, e.Description, e.Category, e.Remotes[0].URL}, e.Aliases...)
	for _, s := range append(texts, e.Domains...) {
		if strings.Contains(strings.ToLower(s), needle) {
			return true
		}
	}
	return false
}

// OfficialVendorDirectory lists every vendor-run server.
func OfficialVendorDirectory() []VendorDirectoryEntry {
	out := make([]VendorDirectoryEntry, 0, len(officialVendorMCPCatalog)+len(publicVirtualMCPFacades))
	for _, v := range officialVendorMCPCatalog {
		e := newVendorDirectoryEntry(v.ServerID, v.DisplayName, v.Description, v.Category, v.Transport, v.Endpoint, v.Domains)
		e.Aliases, e.ReadOnlyOnly = v.Aliases, v.ReadOnlyOnly
		out = append(out, e)
	}
	return out
}

// SearchVendorDirectory finds vendor-run and virtual servers whose name, description, domains or URL contain the query.
// An empty query finds them all.
func SearchVendorDirectory(query string, limit int) []VendorDirectoryEntry {
	all := OfficialVendorDirectory()
	for _, v := range publicVirtualMCPFacades {
		all = append(all, newVendorDirectoryEntry(v.ServerID, v.DisplayName, v.Description, v.Category, "streamable-http", v.MCPEndpoint, v.Domains))
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	found := make([]VendorDirectoryEntry, 0, len(all))
	for _, e := range all {
		if len(found) < limit && e.matches(needle) {
			found = append(found, e)
		}
	}
	return found
}
