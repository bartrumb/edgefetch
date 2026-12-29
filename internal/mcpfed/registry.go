package mcpfed

import (
	"encoding/json"
	stdhtml "html"
	"sort"
	"strings"
)

const (
	// OfficialMCPRegistryURL is the upstream Official Model Context Protocol Registry v0 endpoint.
	OfficialMCPRegistryURL = "https://registry.modelcontextprotocol.io/v0/servers"
	// GlamaMCPRegistryURL is the upstream Glama MCP Directory v1 endpoint.
	GlamaMCPRegistryURL = "https://glama.ai/api/mcp/v1/servers"
	// SmitheryMCPRegistryURL is the upstream Smithery MCP Registry servers endpoint.
	SmitheryMCPRegistryURL = "https://registry.smithery.ai/servers"
	// PulseMCPAPIRegistryURL is the upstream PulseMCP v0 JSON API servers endpoint.
	PulseMCPAPIRegistryURL = "https://api.pulsemcp.com/v0/servers"
	// PulseMCPWebDirectoryURL is the upstream PulseMCP public HTML directory endpoint.
	PulseMCPWebDirectoryURL = "https://www.pulsemcp.com/servers"
)

var (
	envVarNameStrictRe      = newLazyRegexp(`^[A-Za-z0-9_]{1,80}$`)
	secretEnvVarHeuristicRe = newLazyRegexp(`(?i)KEY|TOKEN|SECRET|PASSWORD|AUTH|PAT`)
	pulsemcpAnchorRe        = newLazyRegexp(`(?is)<a\b[^>]*\bhref\s*=\s*["'](?:https?://(?:www\.)?pulsemcp\.com)?/servers/([a-zA-Z0-9][a-zA-Z0-9._-]{0,119})(?:[?#][^"']*)?["'][^>]*>(.*?)</a>`)
	htmlTagStripRe          = newLazyRegexp(`<[^>]+>`)
)

var forbiddenManifestHeaderNames = map[string]bool{
	"cookie":              true,
	"set-cookie":          true,
	"host":                true,
	":authority":          true,
	":method":             true,
	":path":               true,
	":scheme":             true,
	"origin":              true,
	"referer":             true,
	"forwarded":           true,
	"x-forwarded-for":     true,
	"x-forwarded-host":    true,
	"x-forwarded-proto":   true,
	"x-real-ip":           true,
	"cf-connecting-ip":    true,
	"true-client-ip":      true,
	"content-length":      true,
	"transfer-encoding":   true,
	"connection":          true,
	"keep-alive":          true,
	"upgrade":             true,
	"te":                  true,
	"proxy-authorization": true,
	"mcp-session-id":      true,
}

// MCPRemoteHeaderSpec describes a manifest header advertised by a remote MCP server.
type MCPRemoteHeaderSpec struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	IsRequired  bool   `json:"isRequired"`
	IsSecret    bool   `json:"isSecret"`
	Default     string `json:"default,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
}

// MCPRemoteEndpointSpec describes a validated public HTTPS remote endpoint for an MCP server.
type MCPRemoteEndpointSpec struct {
	Type    string                `json:"type"`
	URL     string                `json:"url"`
	Headers []MCPRemoteHeaderSpec `json:"headers"`
}

// MCPEnvVarSpec describes an environment variable advertised by an MCP package manifest.
type MCPEnvVarSpec struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	IsRequired  bool   `json:"isRequired"`
	IsSecret    bool   `json:"isSecret"`
	Default     string `json:"default,omitempty"`
}

// MCPPackageSpec describes a local package manifest entry for an MCP server.
type MCPPackageSpec struct {
	RegistryType         string          `json:"registryType,omitempty"`
	Identifier           string          `json:"identifier"`
	Version              string          `json:"version,omitempty"`
	Transport            string          `json:"transport,omitempty"`
	EnvironmentVariables []MCPEnvVarSpec `json:"environmentVariables"`
}

// NormalizedMCPRegistryEntry is a normalized, sanitized, deduplicated MCP server listing.
type NormalizedMCPRegistryEntry struct {
	ID            string `json:"id"`
	Slug          string `json:"slug"`
	Name          string `json:"name"`
	Title         string `json:"title"`
	Description   string `json:"description"`
	Version       string `json:"version,omitempty"`
	WebsiteURL    string `json:"websiteUrl,omitempty"`
	RepositoryURL string `json:"repositoryUrl,omitempty"`
	// GlamaURL is the record's Glama listing. The Glama API Data License requires linking to it wherever the
	// record is presented, so it is kept separately from WebsiteURL (which never points at glama.ai).
	GlamaURL string `json:"glamaUrl,omitempty"`
	// Sponsored marks a Glama listing with an active Boost; Glama requires promoted placements to be labelled.
	Sponsored bool                    `json:"sponsored,omitempty"`
	Sources   []string                `json:"sources"`
	TrustTier string                  `json:"trustTier,omitempty"`
	Untrusted bool                    `json:"untrusted"`
	HasRemote bool                    `json:"hasRemote"`
	Remotes   []MCPRemoteEndpointSpec `json:"remotes"`
	Packages  []MCPPackageSpec        `json:"packages"`
	Domains   []string                `json:"domains"`
}

func boolOrDefault(obj OrderedObject, k1, k2 string, def bool) bool {
	if v, ok := obj.Get(k1); ok && v != nil {
		return isTruthyAny(v)
	}
	if k2 != "" {
		if v, ok := obj.Get(k2); ok && v != nil {
			return isTruthyAny(v)
		}
	}
	return def
}

func isTruthyAny(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x != ""
	case json.Number:
		f, ok := numberToFiniteFloat(x)
		return ok && f != 0
	default:
		return v != nil
	}
}

func firstStringField(obj OrderedObject, keys ...string) string {
	for _, k := range keys {
		if s, ok := obj.GetString(k); ok {
			return s
		}
	}
	return ""
}

func parseHeadersArray(rawHeaders any) []MCPRemoteHeaderSpec {
	arr, isArr := rawHeaders.([]any)
	if !isArr {
		return []MCPRemoteHeaderSpec{}
	}
	limit := min(len(arr), 20)
	out := make([]MCPRemoteHeaderSpec, 0, limit)
	seen := make(map[string]bool, limit)
	for i := 0; i < limit; i++ {
		h, isObj := arr[i].(OrderedObject)
		if !isObj {
			continue
		}
		rawName, _ := h.GetString("name")
		rawName = strings.TrimSpace(rawName)
		if rawName == "" || !httpTokenHeaderRe.MatchString(rawName) {
			continue
		}
		lower := strings.ToLower(rawName)
		if forbiddenManifestHeaderNames[lower] || seen[lower] {
			continue
		}
		seen[lower] = true
		inferredSecret := boolOrDefault(h, "isSecret", "secret", false) ||
			lower == "authorization" ||
			strings.Contains(lower, "key") ||
			strings.Contains(lower, "token") ||
			strings.Contains(lower, "secret") ||
			strings.Contains(lower, "auth")
		desc := SanitizeManifestString(firstStringField(h, "description"), 240)
		var defVal string
		if rawDef, ok := h.GetString("default"); ok && !inferredSecret {
			defVal = SanitizeManifestString(rawDef, 120)
		}
		var placeholder string
		if rawPh, ok := h.GetString("placeholder"); ok {
			placeholder = SanitizeManifestString(rawPh, 120)
		} else if rawVal, ok := h.GetString("value"); ok && strings.Contains(rawVal, "{") {
			placeholder = SanitizeManifestString(rawVal, 120)
		} else if lower == "authorization" {
			placeholder = "Bearer <token>"
		}
		out = append(out, MCPRemoteHeaderSpec{
			Name:        rawName,
			Description: desc,
			IsRequired:  boolOrDefault(h, "isRequired", "required", true),
			IsSecret:    inferredSecret,
			Default:     defVal,
			Placeholder: placeholder,
		})
	}
	return out
}

func parseEnvVarsArray(rawEnvVars any) []MCPEnvVarSpec {
	arr, isArr := rawEnvVars.([]any)
	if !isArr {
		return []MCPEnvVarSpec{}
	}
	limit := min(len(arr), 25)
	out := make([]MCPEnvVarSpec, 0, limit)
	for i := 0; i < limit; i++ {
		if strItem, isStr := arr[i].(string); isStr {
			n := strings.TrimSpace(strItem)
			if envVarNameStrictRe.MatchString(n) {
				out = append(out, MCPEnvVarSpec{
					Name:       n,
					IsRequired: true,
					IsSecret:   secretEnvVarHeuristicRe.MatchString(n),
				})
			}
			continue
		}
		ev, isObj := arr[i].(OrderedObject)
		if !isObj {
			continue
		}
		rawName, _ := ev.GetString("name")
		name := strings.TrimSpace(rawName)
		if name == "" || !envVarNameStrictRe.MatchString(name) {
			continue
		}
		desc := SanitizeManifestString(firstStringField(ev, "description"), 240)
		isSecret := boolOrDefault(ev, "isSecret", "secret", false) || secretEnvVarHeuristicRe.MatchString(name)
		var defVal string
		if rawDef, ok := ev.GetString("default"); ok && !isSecret {
			defVal = SanitizeManifestString(rawDef, 120)
		}
		out = append(out, MCPEnvVarSpec{
			Name:        name,
			Description: desc,
			IsRequired:  boolOrDefault(ev, "isRequired", "required", false),
			IsSecret:    isSecret,
			Default:     defVal,
		})
	}
	return out
}

func parseRemotesArray(rawRemotes any, selfHost string) []MCPRemoteEndpointSpec {
	arr, isArr := rawRemotes.([]any)
	if !isArr {
		return []MCPRemoteEndpointSpec{}
	}
	limit := min(len(arr), 10)
	out := make([]MCPRemoteEndpointSpec, 0, limit)
	seenURLs := make(map[string]bool, limit)
	for i := 0; i < limit; i++ {
		r, isObj := arr[i].(OrderedObject)
		if !isObj {
			continue
		}
		rawType := firstStringField(r, "type", "transportType", "transport")
		if rawType == "" {
			rawType = "streamable-http"
		}
		rawType = strings.ToLower(strings.TrimSpace(rawType))
		var rType string
		switch rawType {
		case "streamable-http", "http", "streamable_http":
			rType = "streamable-http"
		case "sse":
			rType = "sse"
		default:
			continue
		}
		rawURL, ok := r.GetString("url")
		if !ok {
			continue
		}
		urlCheck := IsSafePublicHTTPSURL(rawURL, selfHost)
		if !urlCheck.OK || seenURLs[urlCheck.Normalized] {
			continue
		}
		seenURLs[urlCheck.Normalized] = true
		rawHdrs, _ := r.Get("headers")
		out = append(out, MCPRemoteEndpointSpec{
			Type:    rType,
			URL:     urlCheck.Normalized,
			Headers: parseHeadersArray(rawHdrs),
		})
	}
	return out
}

func parsePackagesArray(rawPackages any) []MCPPackageSpec {
	arr, isArr := rawPackages.([]any)
	if !isArr {
		return []MCPPackageSpec{}
	}
	limit := min(len(arr), 10)
	out := make([]MCPPackageSpec, 0, limit)
	for i := 0; i < limit; i++ {
		p, isObj := arr[i].(OrderedObject)
		if !isObj {
			continue
		}
		identifier := SanitizeManifestString(firstStringField(p, "identifier", "name"), 160)
		if identifier == "" {
			continue
		}
		regType := SanitizeManifestString(firstStringField(p, "registryType", "registry_name"), 40)
		version := SanitizeManifestString(firstStringField(p, "version"), 48)
		var transportStr string
		if tObj, ok := p.GetObject("transport"); ok {
			transportStr = SanitizeManifestString(firstStringField(tObj, "type"), 40)
		} else if tRaw, ok := p.GetString("transport"); ok {
			transportStr = SanitizeManifestString(tRaw, 40)
		}
		rawEv, hasEv := p.Get("environmentVariables")
		if !hasEv || rawEv == nil {
			rawEv, _ = p.Get("environment_variables")
		}
		out = append(out, MCPPackageSpec{
			RegistryType:         regType,
			Identifier:           identifier,
			Version:              version,
			Transport:            transportStr,
			EnvironmentVariables: parseEnvVarsArray(rawEv),
		})
	}
	return out
}

func extractServerListFromPayload(rawJSON json.RawMessage) ([]any, error) {
	if len(strings.TrimSpace(string(rawJSON))) == 0 || strings.TrimSpace(string(rawJSON)) == "null" {
		return []any{}, nil
	}
	parsedAny, err := ParseOrderedJSON(rawJSON, 32)
	if err != nil {
		return nil, err
	}
	if arr, isArr := parsedAny.([]any); isArr {
		return arr, nil
	}
	if obj, isObj := parsedAny.(OrderedObject); isObj {
		if arr, hasSrv := obj.GetArray("servers"); hasSrv {
			return arr, nil
		}
	}
	return []any{}, nil
}

func extractSafeRepoURL(srv OrderedObject, selfHost string) string {
	var repoRaw string
	if s, ok := srv.GetString("repository"); ok {
		repoRaw = s
	} else if rObj, ok := srv.GetObject("repository"); ok {
		repoRaw, _ = rObj.GetString("url")
	}
	if repoRaw == "" {
		return ""
	}
	c := IsSafePublicHTTPSURL(repoRaw, selfHost)
	if !c.OK {
		return ""
	}
	return c.Normalized
}

// ParseOfficialRegistryPayload normalizes and sanitizes entries from registry.modelcontextprotocol.io.
func ParseOfficialRegistryPayload(rawJSON json.RawMessage, selfHost string) ([]NormalizedMCPRegistryEntry, error) {
	list, err := extractServerListFromPayload(rawJSON)
	if err != nil {
		return nil, err
	}
	limit := min(len(list), 250)
	entries := make([]NormalizedMCPRegistryEntry, 0, limit)
	for i := 0; i < limit; i++ {
		wrapper, isObj := list[i].(OrderedObject)
		if !isObj {
			continue
		}
		if meta, ok := wrapper.GetObject("_meta"); ok {
			if off, ok := meta.GetObject("io.modelcontextprotocol.registry/official"); ok {
				if rawLatest, has := off.Get("isLatest"); has {
					if b, isBool := rawLatest.(bool); isBool && !b {
						continue
					}
				}
			}
		}
		srv := wrapper
		if inner, ok := wrapper.GetObject("server"); ok {
			srv = inner
		}
		name := SanitizeManifestString(firstStringField(srv, "name"), 160)
		if name == "" {
			continue
		}
		title := SanitizeManifestString(firstStringField(srv, "title"), 140)
		if title == "" {
			title = name
		}
		description := SanitizeManifestString(firstStringField(srv, "description"), 600)
		version := SanitizeManifestString(firstStringField(srv, "version"), 48)

		var websiteURL string
		if webRaw := firstStringField(srv, "websiteUrl", "homepage"); webRaw != "" {
			if wc := IsSafePublicHTTPSURL(webRaw, selfHost); wc.OK {
				websiteURL = wc.Normalized
			}
		}
		repoURL := extractSafeRepoURL(srv, selfHost)
		rawRemotes, _ := srv.Get("remotes")
		remotes := parseRemotesArray(rawRemotes, selfHost)
		rawPkgs, _ := srv.Get("packages")
		packages := parsePackagesArray(rawPkgs)

		trustTier := "registry"
		untrusted := true
		if MatchesOfficialVendorRemote(remotes) {
			trustTier = "official"
			untrusted = false
		}
		entries = append(entries, NormalizedMCPRegistryEntry{
			ID:            name,
			Slug:          SlugifyMCPServerName(name),
			Name:          name,
			Title:         title,
			Description:   description,
			Version:       version,
			WebsiteURL:    websiteURL,
			RepositoryURL: repoURL,
			Sources:       []string{"official-registry"},
			TrustTier:     trustTier,
			Untrusted:     untrusted,
			HasRemote:     len(remotes) > 0,
			Remotes:       remotes,
			Packages:      packages,
			Domains:       []string{},
		})
	}
	return entries, nil
}

// ParseGlamaRegistryPayload normalizes and sanitizes entries from glama.ai/api/mcp/v1/servers.
func ParseGlamaRegistryPayload(rawJSON json.RawMessage, selfHost string) ([]NormalizedMCPRegistryEntry, error) {
	list, err := extractServerListFromPayload(rawJSON)
	if err != nil {
		return nil, err
	}
	limit := min(len(list), 250)
	entries := make([]NormalizedMCPRegistryEntry, 0, limit)
	for i := 0; i < limit; i++ {
		srv, isObj := list[i].(OrderedObject)
		if !isObj {
			continue
		}
		namespace := SanitizeManifestString(firstStringField(srv, "namespace"), 80)
		baseName := SanitizeManifestString(firstStringField(srv, "slug", "name", "id"), 120)
		if baseName == "" {
			continue
		}
		fullName := baseName
		if namespace != "" && !strings.Contains(baseName, "/") {
			fullName = namespace + "/" + baseName
		}
		title := SanitizeManifestString(firstStringField(srv, "name", "title"), 140)
		if title == "" {
			title = fullName
		}
		description := SanitizeManifestString(firstStringField(srv, "description"), 600)
		version := SanitizeManifestString(firstStringField(srv, "version"), 48)
		repoURL := extractSafeRepoURL(srv, selfHost)

		var websiteURL string
		if webRaw := firstStringField(srv, "homepage", "websiteUrl", "url"); webRaw != "" {
			if wc := IsSafePublicHTTPSURL(webRaw, selfHost); wc.OK && !strings.HasSuffix(wc.Hostname, "glama.ai") {
				websiteURL = wc.Normalized
			}
		}
		// The listing link the API Data License requires: only an https URL on glama.ai itself is accepted.
		var glamaURL string
		if listingRaw, ok := srv.GetString("url"); ok && listingRaw != "" {
			if gc := IsSafePublicHTTPSURL(listingRaw, selfHost); gc.OK && (gc.Hostname == "glama.ai" || strings.HasSuffix(gc.Hostname, ".glama.ai")) {
				glamaURL = gc.Normalized
			}
		}
		sponsored, _ := srv.GetBool("isBoosted")

		rawRemotes, _ := srv.Get("remotes")
		remotes := parseRemotesArray(rawRemotes, selfHost)
		rawSrvHeaders, _ := srv.Get("headers")
		for _, pair := range [][2]string{
			{"remoteUrl", "streamable-http"},
			{"httpUrl", "streamable-http"},
			{"streamableHttpUrl", "streamable-http"},
			{"sseUrl", "sse"},
		} {
			if rawF, ok := srv.GetString(pair[0]); ok && rawF != "" {
				if c := IsSafePublicHTTPSURL(rawF, selfHost); c.OK && !hasRemoteURL(remotes, c.Normalized) {
					remotes = append(remotes, MCPRemoteEndpointSpec{
						Type:    pair[1],
						URL:     c.Normalized,
						Headers: parseHeadersArray(rawSrvHeaders),
					})
				}
			}
		}
		if rawEps, ok := srv.Get("endpoints"); ok {
			for _, ep := range parseRemotesArray(rawEps, selfHost) {
				if !hasRemoteURL(remotes, ep.URL) {
					remotes = append(remotes, ep)
				}
			}
		}

		rawEv, _ := srv.Get("environmentVariables")
		envVars := parseEnvVarsArray(rawEv)
		if envSchema, ok := srv.GetObject("environmentVariablesJsonSchema"); ok {
			if props, hasProps := envSchema.GetObject("properties"); hasProps {
				reqSet := make(map[string]bool)
				if reqArr, hasReq := envSchema.GetArray("required"); hasReq {
					for _, r := range reqArr {
						reqSet[stringifyAnySimple(r)] = true
					}
				}
				pLimit := min(len(props), 20)
				for j := 0; j < pLimit; j++ {
					k := props[j].Key
					if !envVarNameStrictRe.MatchString(k) || hasEnvVarName(envVars, k) {
						continue
					}
					var desc string
					if propObj, ok := props[j].Value.(OrderedObject); ok {
						desc = SanitizeManifestString(firstStringField(propObj, "description"), 240)
					}
					envVars = append(envVars, MCPEnvVarSpec{
						Name:        k,
						Description: desc,
						IsRequired:  reqSet[k],
						IsSecret:    secretEnvVarHeuristicRe.MatchString(k),
					})
				}
			}
		}

		rawPkgs, _ := srv.Get("packages")
		packages := parsePackagesArray(rawPkgs)
		if len(packages) == 0 && len(envVars) > 0 {
			packages = append(packages, MCPPackageSpec{
				Identifier:           fullName,
				EnvironmentVariables: envVars,
			})
		}

		entries = append(entries, NormalizedMCPRegistryEntry{
			ID:            fullName,
			Slug:          SlugifyMCPServerName(fullName),
			Name:          fullName,
			Title:         title,
			Description:   description,
			Version:       version,
			WebsiteURL:    websiteURL,
			RepositoryURL: repoURL,
			GlamaURL:      glamaURL,
			Sponsored:     sponsored,
			Sources:       []string{"glama"},
			TrustTier:     "community",
			Untrusted:     true,
			HasRemote:     len(remotes) > 0,
			Remotes:       remotes,
			Packages:      packages,
			Domains:       InferAssociatedDomains(),
		})
	}
	return entries, nil
}

// ParseSmitheryRegistryPayload normalizes and sanitizes entries from registry.smithery.ai/servers.
func ParseSmitheryRegistryPayload(rawJSON json.RawMessage, selfHost string) ([]NormalizedMCPRegistryEntry, error) {
	list, err := extractServerListFromPayload(rawJSON)
	if err != nil {
		return nil, err
	}
	limit := min(len(list), 250)
	entries := make([]NormalizedMCPRegistryEntry, 0, limit)
	for i := 0; i < limit; i++ {
		srv, isObj := list[i].(OrderedObject)
		if !isObj {
			continue
		}
		namespace := SanitizeManifestString(firstStringField(srv, "namespace"), 80)
		fullName := SanitizeManifestString(firstStringField(srv, "qualifiedName", "slug", "name", "id"), 160)
		if fullName == "" {
			continue
		}
		if namespace != "" && !strings.Contains(fullName, "/") {
			fullName = namespace + "/" + fullName
		}
		title := SanitizeManifestString(firstStringField(srv, "displayName", "title", "name"), 140)
		if title == "" {
			title = fullName
		}
		description := SanitizeManifestString(firstStringField(srv, "description"), 600)
		version := SanitizeManifestString(firstStringField(srv, "version"), 48)
		repoURL := extractSafeRepoURL(srv, selfHost)

		var websiteURL string
		if webRaw := firstStringField(srv, "homepage", "websiteUrl"); webRaw != "" {
			if wc := IsSafePublicHTTPSURL(webRaw, selfHost); wc.OK {
				websiteURL = wc.Normalized
			}
		}

		rawRemotes, _ := srv.Get("remotes")
		remotes := parseRemotesArray(rawRemotes, selfHost)
		if rawConns, hasConns := srv.GetArray("connections"); hasConns {
			for _, cAny := range rawConns {
				cObj, okC := cAny.(OrderedObject)
				if !okC {
					continue
				}
				depURL := firstStringField(cObj, "deploymentUrl", "url")
				if depURL == "" {
					continue
				}
				c := IsSafePublicHTTPSURL(depURL, selfHost)
				if !c.OK || hasRemoteURL(remotes, c.Normalized) {
					continue
				}
				cType := strings.ToLower(strings.TrimSpace(firstStringField(cObj, "type")))
				rType := "streamable-http"
				if cType == "sse" {
					rType = "sse"
				}
				remotes = append(remotes, MCPRemoteEndpointSpec{
					Type:    rType,
					URL:     c.Normalized,
					Headers: []MCPRemoteHeaderSpec{},
				})
			}
		}
		for _, pair := range [][2]string{
			{"deploymentUrl", "streamable-http"},
			{"remoteUrl", "streamable-http"},
			{"httpUrl", "streamable-http"},
			{"sseUrl", "sse"},
		} {
			if rawF, ok := srv.GetString(pair[0]); ok && rawF != "" {
				if c := IsSafePublicHTTPSURL(rawF, selfHost); c.OK && !hasRemoteURL(remotes, c.Normalized) {
					remotes = append(remotes, MCPRemoteEndpointSpec{
						Type:    pair[1],
						URL:     c.Normalized,
						Headers: []MCPRemoteHeaderSpec{},
					})
				}
			}
		}

		rawPkgs, _ := srv.Get("packages")
		packages := parsePackagesArray(rawPkgs)
		rawEv, _ := srv.Get("environmentVariables")
		envVars := parseEnvVarsArray(rawEv)
		if len(packages) == 0 && len(envVars) > 0 {
			packages = append(packages, MCPPackageSpec{
				Identifier:           fullName,
				EnvironmentVariables: envVars,
			})
		}

		entries = append(entries, NormalizedMCPRegistryEntry{
			ID:            fullName,
			Slug:          SlugifyMCPServerName(fullName),
			Name:          fullName,
			Title:         title,
			Description:   description,
			Version:       version,
			WebsiteURL:    websiteURL,
			RepositoryURL: repoURL,
			Sources:       []string{"smithery"},
			TrustTier:     "community",
			Untrusted:     true,
			HasRemote:     len(remotes) > 0,
			Remotes:       remotes,
			Packages:      packages,
			Domains:       InferAssociatedDomains(),
		})
	}
	return entries, nil
}

// ParsePulseMCPRegistryPayload normalizes and sanitizes entries from PulseMCP JSON or www.pulsemcp.com/servers HTML.
func ParsePulseMCPRegistryPayload(rawBody string, selfHost string) ([]NormalizedMCPRegistryEntry, error) {
	trimmed := strings.TrimSpace(rawBody)
	if trimmed == "" || trimmed == "null" {
		return []NormalizedMCPRegistryEntry{}, nil
	}
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		list, err := extractServerListFromPayload(json.RawMessage(trimmed))
		if err != nil {
			return nil, err
		}
		limit := min(len(list), 250)
		entries := make([]NormalizedMCPRegistryEntry, 0, limit)
		for i := 0; i < limit; i++ {
			srv, isObj := list[i].(OrderedObject)
			if !isObj {
				continue
			}
			name := SanitizeManifestString(firstStringField(srv, "slug", "name", "id"), 160)
			if name == "" {
				continue
			}
			title := SanitizeManifestString(firstStringField(srv, "name", "title"), 140)
			if title == "" {
				title = name
			}
			description := SanitizeManifestString(firstStringField(srv, "short_description", "description", "EXPERIMENTAL_ai_generated_description"), 600)
			version := SanitizeManifestString(firstStringField(srv, "version"), 48)
			var websiteURL string
			if webRaw := firstStringField(srv, "external_url", "websiteUrl", "homepage", "url"); webRaw != "" {
				if wc := IsSafePublicHTTPSURL(webRaw, selfHost); wc.OK && !strings.HasSuffix(wc.Hostname, "pulsemcp.com") {
					websiteURL = wc.Normalized
				}
			}
			var repoURL string
			if rawRepo := firstStringField(srv, "source_code_url"); rawRepo != "" {
				if rc := IsSafePublicHTTPSURL(rawRepo, selfHost); rc.OK {
					repoURL = rc.Normalized
				}
			}
			if repoURL == "" {
				repoURL = extractSafeRepoURL(srv, selfHost)
			}
			rawRemotes, _ := srv.Get("remotes")
			remotes := parseRemotesArray(rawRemotes, selfHost)
			for _, pair := range [][2]string{
				{"remoteUrl", "streamable-http"},
				{"remote_url", "streamable-http"},
				{"httpUrl", "streamable-http"},
				{"streamableHttpUrl", "streamable-http"},
				{"sseUrl", "sse"},
			} {
				if rawF, ok := srv.GetString(pair[0]); ok && rawF != "" {
					if c := IsSafePublicHTTPSURL(rawF, selfHost); c.OK && !hasRemoteURL(remotes, c.Normalized) {
						remotes = append(remotes, MCPRemoteEndpointSpec{
							Type:    pair[1],
							URL:     c.Normalized,
							Headers: []MCPRemoteHeaderSpec{},
						})
					}
				}
			}
			rawPkgs, _ := srv.Get("packages")
			packages := parsePackagesArray(rawPkgs)
			if len(packages) == 0 {
				if pkgName := SanitizeManifestString(firstStringField(srv, "package_name"), 160); pkgName != "" {
					pkgReg := SanitizeManifestString(firstStringField(srv, "package_registry"), 40)
					packages = append(packages, MCPPackageSpec{
						RegistryType:         pkgReg,
						Identifier:           pkgName,
						EnvironmentVariables: []MCPEnvVarSpec{},
					})
				}
			}
			entries = append(entries, NormalizedMCPRegistryEntry{
				ID:            name,
				Slug:          SlugifyMCPServerName(name),
				Name:          name,
				Title:         title,
				Description:   description,
				Version:       version,
				WebsiteURL:    websiteURL,
				RepositoryURL: repoURL,
				Sources:       []string{"pulsemcp"},
				TrustTier:     "community",
				Untrusted:     true,
				HasRemote:     len(remotes) > 0,
				Remotes:       remotes,
				Packages:      packages,
				Domains:       InferAssociatedDomains(),
			})
		}
		return entries, nil
	}

	// HTML directory fallback (`https://www.pulsemcp.com/servers`)
	matches := pulsemcpAnchorRe.FindAllStringSubmatch(trimmed, 250)
	entries := make([]NormalizedMCPRegistryEntry, 0, min(len(matches), 100))
	seenSlugs := make(map[string]bool, 64)
	for _, m := range matches {
		if len(m) < 3 {
			continue
		}
		rawSlug := strings.TrimSpace(m[1])
		lowSlug := strings.ToLower(rawSlug)
		if rawSlug == "" || lowSlug == "new" || lowSlug == "submit" || lowSlug == "categories" || lowSlug == "tags" {
			continue
		}
		slug := SlugifyMCPServerName(rawSlug)
		if slug == "" || seenSlugs[slug] {
			continue
		}
		inner := htmlTagStripRe.ReplaceAllString(m[2], " ")
		inner = stdhtml.UnescapeString(inner)
		inner = cleanPulseMCPCardText(inner)
		title := SanitizeManifestString(inner, 140)
		if title == "" {
			title = rawSlug
		}
		seenSlugs[slug] = true
		entries = append(entries, NormalizedMCPRegistryEntry{
			ID:          rawSlug,
			Slug:        slug,
			Name:        rawSlug,
			Title:       title,
			Description: "",
			WebsiteURL:  PulseMCPWebDirectoryURL + "/" + rawSlug,
			Sources:     []string{"pulsemcp"},
			TrustTier:   "community",
			Untrusted:   true,
			HasRemote:   false,
			Remotes:     []MCPRemoteEndpointSpec{},
			Packages:    []MCPPackageSpec{},
			Domains:     InferAssociatedDomains(),
		})
		if len(entries) >= 100 {
			break
		}
	}
	return entries, nil
}

var pulseStimulusTokenRe = newLazyRegexp(`(?i)\b[a-z0-9_-]+(?:->[a-z0-9_-]+)?#[a-z][a-z0-9_]*\b`)

// cleanPulseMCPCardText strips leaked StimulusJS action descriptors (e.g. `info-box#pointerEnter`) and collapses spaces.
func cleanPulseMCPCardText(raw string) string {
	cleaned := pulseStimulusTokenRe.ReplaceAllString(raw, " ")
	return strings.Join(strings.Fields(cleaned), " ")
}

func hasRemoteURL(remotes []MCPRemoteEndpointSpec, target string) bool {
	for _, r := range remotes {
		if r.URL == target {
			return true
		}
	}
	return false
}

func hasEnvVarName(vars []MCPEnvVarSpec, name string) bool {
	for _, v := range vars {
		if v.Name == name {
			return true
		}
	}
	return false
}

func canonicalDedupeKeys(entry NormalizedMCPRegistryEntry) []string {
	keys := make([]string, 0, len(entry.Remotes)+2)
	if entry.RepositoryURL != "" {
		repoNorm := strings.ToLower(entry.RepositoryURL)
		repoNorm = strings.TrimSuffix(repoNorm, ".git")
		repoNorm = strings.TrimRight(repoNorm, "/")
		keys = append(keys, "repo:"+repoNorm)
	}
	for _, r := range entry.Remotes {
		keys = append(keys, "remote:"+strings.TrimRight(strings.ToLower(r.URL), "/"))
	}
	keys = append(keys, "slug:"+entry.Slug)
	return keys
}

// FuseRegistryEntries deduplicates, merges, and ranks Official MCP Registry, Glama, Smithery, and PulseMCP entries.
func FuseRegistryEntries(officialEntries, glamaEntries, smitheryEntries, pulsemcpEntries []NormalizedMCPRegistryEntry) []NormalizedMCPRegistryEntry {
	total := len(officialEntries) + len(glamaEntries) + len(smitheryEntries) + len(pulsemcpEntries)
	merged := make([]NormalizedMCPRegistryEntry, 0, total)
	keyToIndex := make(map[string]int, total*2)

	upsert := func(entry NormalizedMCPRegistryEntry) {
		keys := canonicalDedupeKeys(entry)
		existingIdx := -1
		for _, k := range keys {
			if idx, ok := keyToIndex[k]; ok {
				existingIdx = idx
				break
			}
		}
		if existingIdx < 0 {
			idx := len(merged)
			cloned := entry
			cloned.Sources = append([]string{}, entry.Sources...)
			cloned.Remotes = append([]MCPRemoteEndpointSpec{}, entry.Remotes...)
			cloned.Packages = append([]MCPPackageSpec{}, entry.Packages...)
			cloned.Domains = append([]string{}, entry.Domains...)
			if registryContainsString(cloned.Sources, "official-registry") {
				if MatchesOfficialVendorRemote(cloned.Remotes) {
					cloned.TrustTier = "official"
					cloned.Untrusted = false
				} else {
					cloned.TrustTier = "registry"
					cloned.Untrusted = true
				}
			} else {
				cloned.TrustTier = "community"
				cloned.Untrusted = true
			}
			merged = append(merged, cloned)
			for _, k := range keys {
				keyToIndex[k] = idx
			}
			return
		}

		target := &merged[existingIdx]
		for _, src := range entry.Sources {
			if !registryContainsString(target.Sources, src) {
				target.Sources = append(target.Sources, src)
			}
		}
		if registryContainsString(target.Sources, "official-registry") {
			if MatchesOfficialVendorRemote(target.Remotes) || MatchesOfficialVendorRemote(entry.Remotes) {
				target.TrustTier = "official"
				target.Untrusted = false
			} else {
				target.TrustTier = "registry"
				target.Untrusted = true
			}
		} else {
			target.TrustTier = "community"
			target.Untrusted = true
		}
		if target.Description == "" && entry.Description != "" {
			target.Description = entry.Description
		}
		if target.Version == "" && entry.Version != "" {
			target.Version = entry.Version
		}
		if target.WebsiteURL == "" && entry.WebsiteURL != "" {
			target.WebsiteURL = entry.WebsiteURL
		}
		if target.RepositoryURL == "" && entry.RepositoryURL != "" {
			target.RepositoryURL = entry.RepositoryURL
		}
		if target.GlamaURL == "" && entry.GlamaURL != "" {
			target.GlamaURL = entry.GlamaURL
		}
		if entry.Sponsored {
			target.Sponsored = true
		}
		for _, rem := range entry.Remotes {
			foundIdx := -1
			for ri := range target.Remotes {
				if strings.EqualFold(target.Remotes[ri].URL, rem.URL) {
					foundIdx = ri
					break
				}
			}
			if foundIdx < 0 {
				target.Remotes = append(target.Remotes, rem)
			} else if len(target.Remotes[foundIdx].Headers) == 0 && len(rem.Headers) > 0 {
				target.Remotes[foundIdx].Headers = rem.Headers
			}
		}
		target.HasRemote = len(target.Remotes) > 0
		if len(target.Packages) == 0 && len(entry.Packages) > 0 {
			target.Packages = append(target.Packages, entry.Packages...)
		}
		for _, d := range entry.Domains {
			if !registryContainsString(target.Domains, d) {
				target.Domains = append(target.Domains, d)
			}
		}
		for _, k := range keys {
			keyToIndex[k] = existingIdx
		}
	}

	for _, e := range officialEntries {
		upsert(e)
	}
	for _, e := range glamaEntries {
		upsert(e)
	}
	for _, e := range smitheryEntries {
		upsert(e)
	}
	for _, e := range pulsemcpEntries {
		upsert(e)
	}

	rankRemote := func(e NormalizedMCPRegistryEntry) int {
		for _, r := range e.Remotes {
			if r.Type == "streamable-http" {
				return 2
			}
		}
		if e.HasRemote {
			return 1
		}
		return 0
	}

	sort.SliceStable(merged, func(i, j int) bool {
		ri, rj := rankRemote(merged[i]), rankRemote(merged[j])
		if ri != rj {
			return ri > rj
		}
		if len(merged[i].Sources) != len(merged[j].Sources) {
			return len(merged[i].Sources) > len(merged[j].Sources)
		}
		return merged[i].Name < merged[j].Name
	})

	return merged
}

func registryContainsString(slice []string, target string) bool {
	for _, s := range slice {
		if s == target {
			return true
		}
	}
	return false
}
