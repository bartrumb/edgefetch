package mcpfed

import (
	"encoding/json"
	"strings"
)

// The connector form of the admin page: what a member typed, checked, and the row that comes of it.

// ConnectorServer is a server and how to sign in to it.
type ConnectorServer struct {
	RemoteURL    string             `json:"remoteUrl"`
	RemoteOrigin string             `json:"remoteOrigin"`
	Transport    string             `json:"transport"`
	AuthType     string             `json:"authType"`
	Secret       VaultSecretPayload `json:"secret"`
	Hostname     string             `json:"-"`
}

// Connector is a server under the name and for the sites that a member gave it.
type Connector struct {
	ConnectorServer
	Slug            string            `json:"slug"`
	Name            string            `json:"name"`
	Domains         []string          `json:"domains"`
	AutoRouteScrape bool              `json:"autoRouteScrape"`
	Enabled         bool              `json:"enabled"`
	AuthSummary     MaskedAuthSummary `json:"authSummary"`
}

// FormRefusal is the answer to a form that cannot be used.
type FormRefusal struct {
	Status int           `json:"status"`
	Body   OrderedObject `json:"body"`
}

func refuseForm(status int, code, message string) *FormRefusal {
	return &FormRefusal{Status: status, Body: OrderedObject{
		{Key: "ok", Value: false}, {Key: "error", Value: code}, {Key: "message", Value: message},
	}}
}

// FormRefusalForServer turns a ServerRefusal into a 403 FormRefusal (including closed_api_refusal fields when Target is set)
// plus any extra top-level body fields such as {"supported": false}.
func FormRefusalForServer(refusal *ServerRefusal, extra ...OrderedEntry) *FormRefusal {
	out := refuseForm(403, refusal.Error, refusal.Message)
	for _, e := range extra {
		out.Body.Set(e.Key, e.Value)
	}
	if refusal.Target != "" {
		out.Body.Set("status", "closed_api_refusal")
		out.Body.Set("target", refusal.Target)
		out.Body.Set("guidance", refusal.Message)
	}
	return out
}

func refuseFormServer(refusal *ServerRefusal) *FormRefusal {
	return FormRefusalForServer(refusal)
}

func cleanTransport(sent string) string {
	if sent == "sse" {
		return "sse"
	}
	return "streamable-http"
}

// cleanConnectorName is the name to show for a server, and the slug to file it under. ok is false for an unusable slug.
func cleanConnectorName(sentName, sentSlug, hostname string) (name, slug string, ok bool) {
	name, _ = sliceUTF16(strings.TrimSpace(StripMCPSmugglingChars(sentName)), 120)
	if name == "" {
		name = hostname
	}
	if slug = strings.ToLower(strings.TrimSpace(sentSlug)); slug == "" {
		slug = NormalizeMCPConnectorSlug(name)
	}
	return name, slug, IsValidMCPConnectorSlug(slug)
}

const invalidSlugMessage = `Connector slug must be 1..48 lowercase [a-z0-9_-] characters and must not contain "__".`

// ReadConnectorServer checks the server in a form. That is enough to test it. Fields of another type count as absent.
func ReadConnectorServer(form json.RawMessage, selfHost string) (ConnectorServer, *FormRefusal) {
	refuse := func(refusal *FormRefusal) (ConnectorServer, *FormRefusal) { return ConnectorServer{}, refusal }
	var about ServerIdentity
	var sent struct {
		Transport   any             `json:"transport"`
		BearerToken any             `json:"bearerToken"`
		Headers     json.RawMessage `json:"headers"`
	}
	if json.Unmarshal(form, &about) != nil || json.Unmarshal(form, &sent) != nil {
		return refuse(refuseForm(400, "invalid_json", "The request is not valid JSON."))
	}
	address := IsSafePublicHTTPSURL(about.RemoteURL, selfHost)
	if !address.OK {
		return refuse(refuseForm(400, "invalid_remote_url", address.Reason))
	}
	about.RemoteURL, about.RemoteOrigin = address.Normalized, address.Origin
	if refusal := about.Refusal(); refusal != nil {
		return refuse(refuseFormServer(refusal))
	}
	var token *string
	if text, isText := sent.BearerToken.(string); isText {
		token = &text
	}
	headers, ok, problem := SanitizeSecretHeadersInput(token, sent.Headers, len(sent.Headers) > 0)
	if !ok {
		return refuse(refuseForm(400, "invalid_headers", problem))
	}
	transport, _ := sent.Transport.(string)
	out := ConnectorServer{
		RemoteURL: address.Normalized, RemoteOrigin: address.Origin, Transport: cleanTransport(transport), AuthType: "none",
		Secret: VaultSecretPayload{Kind: "none", PinnedOrigin: address.Origin, PinnedURL: address.Normalized}, Hostname: address.Hostname,
	}
	if len(headers) > 0 {
		out.AuthType, out.Secret.Kind, out.Secret.Headers = "headers", "headers", headers
	}
	return out, nil
}

// ReadConnector checks a form whose connector is to be stored.
func ReadConnector(form json.RawMessage, selfHost string) (Connector, *FormRefusal) {
	refuse := func(refusal *FormRefusal) (Connector, *FormRefusal) { return Connector{}, refusal }
	server, refusal := ReadConnectorServer(form, selfHost)
	if refusal != nil {
		return refuse(refusal)
	}
	var sent struct {
		Name               any             `json:"name"`
		Slug               any             `json:"slug"`
		Domains            json.RawMessage `json:"domains"`
		AutoRouteScrape    any             `json:"autoRouteScrape"`
		RouteScrapeDomains any             `json:"routeScrapeDomains"`
		Enabled            any             `json:"enabled"`
	}
	_ = json.Unmarshal(form, &sent)
	autoRoute := sent.AutoRouteScrape == true || sent.RouteScrapeDomains == true
	domains, ok, problem := ValidateConnectorDomains(onlyTexts(sent.Domains), server.RemoteOrigin, autoRoute)
	if !ok {
		return refuse(refuseForm(400, "invalid_domains", problem))
	}
	sentName, _ := sent.Name.(string)
	sentSlug, isText := sent.Slug.(string)
	if sent.Slug != nil && !isText {
		return refuse(refuseForm(400, "invalid_slug", "Connector slug must be a string."))
	}
	name, slug, ok := cleanConnectorName(sentName, sentSlug, server.Hostname)
	if !ok {
		return refuse(refuseForm(400, "invalid_slug", invalidSlugMessage))
	}
	return Connector{
		ConnectorServer: server, Slug: slug, Name: name, Domains: domains, AutoRouteScrape: autoRoute,
		Enabled: sent.Enabled != false, AuthSummary: BuildMaskedAuthSummary(server.Secret),
	}, nil
}

// onlyTexts keeps the texts of a JSON list. Anything but a list is empty.
func onlyTexts(list json.RawMessage) json.RawMessage {
	var entries []any
	_ = json.Unmarshal(list, &entries)
	texts := []string{}
	for _, entry := range entries {
		if text, ok := entry.(string); ok {
			texts = append(texts, text)
		}
	}
	out, _ := json.Marshal(texts)
	return out
}

// Row is the connector as it is stored, still without its credentials. existing is the row that it replaces, or nil.
func (c Connector) Row(id, userID string, existing *StoredMCPServerRow, nowMs int64) StoredMCPServerRow {
	version := 2
	row := StoredMCPServerRow{
		ID: id, UserID: userID, Slug: c.Slug, Name: c.Name, RemoteURL: c.RemoteURL, RemoteOrigin: c.RemoteOrigin,
		Transport: c.Transport, AuthType: c.AuthType, SecretVersion: &version, AuthSummary: c.AuthSummary, Domains: c.Domains,
		AutoRouteScrape: c.AutoRouteScrape, Enabled: c.Enabled, CachedTools: []CachedMCPToolSchema{}, CreatedAt: nowMs, UpdatedAt: nowMs,
	}
	if existing == nil {
		return row
	}
	row.CreatedAt = existing.CreatedAt
	// The tool list of another server says nothing about this one.
	if existing.RemoteURL == c.RemoteURL {
		row.CachedTools, row.ToolCount, row.LastVerifiedAt = existing.CachedTools, len(existing.CachedTools), existing.LastVerifiedAt
	}
	return row
}

// ConnectorTest is how a server answered when it was asked for its tools.
type ConnectorTest struct {
	OK         bool                  `json:"ok"`
	Status     int                   `json:"status,omitempty"`
	Error      string                `json:"error,omitempty"`
	Tools      []CachedMCPToolSchema `json:"tools"`
	Message    string                `json:"message"`
	ServerInfo *ServerInfo           `json:"serverInfo,omitempty"`
}

// ReadConnectorConnectForm validates a connector creation/update form, checks the vault master key when authType != "none",
// and reads the skipVerify/requireVerify options.
func ReadConnectorConnectForm(form json.RawMessage, selfHost string, vaultMasterKey *string) (connector Connector, shouldVerify, requireVerify bool, refusal *FormRefusal) {
	connector, refusal = ReadConnector(form, selfHost)
	if refusal != nil {
		return Connector{}, false, false, refusal
	}
	if vaultMasterKey != nil && connector.AuthType != "none" {
		if _, ok, msg := ValidateVaultMasterKey(*vaultMasterKey); !ok {
			return Connector{}, false, false, refuseForm(503, "vault_master_key_unconfigured", msg)
		}
	}
	var flags struct {
		SkipVerify    any `json:"skipVerify"`
		RequireVerify any `json:"requireVerify"`
	}
	_ = json.Unmarshal(form, &flags)
	return connector, flags.SkipVerify != true, flags.RequireVerify == true, nil
}

// ReadConnectorProbeForm validates a POST /admin/api/mcp/oauth/probe request body against URL safety and server refusal rules.
func ReadConnectorProbeForm(form json.RawMessage, selfHost string) (remoteURL, confirmedAuthOrigin string, refusal *FormRefusal) {
	var about ServerIdentity
	var extra struct {
		ConfirmedAuthOrigin any `json:"confirmedAuthOrigin"`
	}
	if json.Unmarshal(form, &about) != nil || json.Unmarshal(form, &extra) != nil {
		return "", "", refuseForm(400, "invalid_json", "The request is not valid JSON.")
	}
	check := IsSafePublicHTTPSURL(about.RemoteURL, selfHost)
	if !check.OK {
		return "", "", &FormRefusal{
			Status: 400,
			Body: OrderedObject{
				{Key: "ok", Value: false},
				{Key: "supported", Value: false},
				{Key: "error", Value: "invalid_remote_url"},
				{Key: "message", Value: check.Reason},
			},
		}
	}
	about.RemoteURL, about.RemoteOrigin = check.Normalized, check.Origin
	if r := about.Refusal(); r != nil {
		return "", "", FormRefusalForServer(r, OrderedEntry{Key: "supported", Value: false})
	}
	if s, ok := extra.ConfirmedAuthOrigin.(string); ok {
		confirmedAuthOrigin = strings.TrimSpace(s)
	}
	if confirmedAuthOrigin != "" {
		if r := (ServerIdentity{RemoteURL: confirmedAuthOrigin}).Refusal(); r != nil {
			return "", "", FormRefusalForServer(r, OrderedEntry{Key: "supported", Value: false})
		}
	}
	return check.Normalized, confirmedAuthOrigin, nil
}

// FormatConnectorProbeReply wraps a DiscoveredRemoteOAuthMetadata payload in the HTTP status and JSON body for /admin/api/mcp/oauth/probe.
func FormatConnectorProbeReply(probeRaw json.RawMessage) (int, OrderedObject) {
	parsed, err := ParseOrderedJSON(probeRaw, 32)
	obj, isObj := parsed.(OrderedObject)
	if err != nil || !isObj {
		return 200, OrderedObject{{Key: "ok", Value: true}, {Key: "supported", Value: false}}
	}
	errCode, _ := obj.GetString("error")
	if errCode == CommunityServerRefusal.Error {
		out := make(OrderedObject, 0, len(obj)+1)
		out = append(out, OrderedEntry{Key: "ok", Value: false})
		out = append(out, obj...)
		return 403, out
	}
	out := make(OrderedObject, 0, len(obj)+1)
	out = append(out, OrderedEntry{Key: "ok", Value: true})
	out = append(out, obj...)
	return 200, out
}

// ReadConnectorDisconnect validates the slug parameter for POST /admin/api/mcp/disconnect.
func ReadConnectorDisconnect(form json.RawMessage) (string, *FormRefusal) {
	var sent struct {
		Slug any `json:"slug"`
	}
	if json.Unmarshal(form, &sent) != nil {
		return "", &FormRefusal{Status: 400, Body: OrderedObject{{Key: "ok", Value: false}, {Key: "error", Value: "missing_slug"}}}
	}
	slug, _ := sent.Slug.(string)
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return "", &FormRefusal{Status: 400, Body: OrderedObject{{Key: "ok", Value: false}, {Key: "error", Value: "missing_slug"}}}
	}
	return slug, nil
}

func isTruthyJSON(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil || v == nil {
		return false
	}
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return t != ""
	case float64:
		return t != 0
	default:
		return true
	}
}

// ReadConnectorTestRequest decides whether POST /admin/api/mcp/test targets a saved connector (by slug or id)
// or validates an unsaved connector form directly.
func ReadConnectorTestRequest(form json.RawMessage, selfHost string) (savedRef string, sent ServerIdentity, server ConnectorServer, refusal *FormRefusal) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(form, &fields); err != nil || fields == nil {
		return "", ServerIdentity{}, ConnectorServer{}, refuseForm(400, "invalid_json", "The request is not valid JSON.")
	}
	for _, key := range []string{"slug", "id"} {
		if rawVal, ok := fields[key]; ok {
			var s string
			if json.Unmarshal(rawVal, &s) == nil {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					savedRef = trimmed
					break
				}
			}
		}
	}
	if savedRef != "" && !isTruthyJSON(fields["remoteUrl"]) {
		_ = json.Unmarshal(form, &sent)
		return savedRef, sent, ConnectorServer{}, nil
	}
	server, refusal = ReadConnectorServer(form, selfHost)
	return "", ServerIdentity{}, server, refusal
}

// CheckStoredConnectorRetest checks existence and dual server-refusal policy (stored row + sent metadata overrides)
// before testing a stored connector.
func CheckStoredConnectorRetest(server *StoredMCPServerRow, sent ServerIdentity) *FormRefusal {
	if server == nil || server.ID == "" {
		return &FormRefusal{Status: 404, Body: OrderedObject{{Key: "ok", Value: false}, {Key: "error", Value: "mcp_server_not_found"}}}
	}
	refusal := server.Refusal()
	if refusal == nil {
		refusal = ServerIdentity{
			Slug:         server.Slug,
			Name:         server.Name,
			RemoteURL:    server.RemoteURL,
			RemoteOrigin: server.RemoteOrigin,
			TrustTier:    sent.TrustTier,
			Untrusted:    sent.Untrusted,
			Source:       sent.Source,
		}.Refusal()
	}
	if refusal != nil {
		return FormRefusalForServer(refusal)
	}
	return nil
}

// FormatConnectorTestReply formats the HTTP status and JSON response for a connector tool-listing test.
func FormatConnectorTestReply(slug, remoteOrigin string, test ConnectorTest) (int, OrderedObject) {
	if !test.OK {
		status := test.Status
		if status == 0 {
			status = 502
		}
		return status, OrderedObject{
			{Key: "ok", Value: false},
			{Key: "error", Value: test.Error},
			{Key: "message", Value: test.Message},
		}
	}
	tools := test.Tools
	if tools == nil {
		tools = []CachedMCPToolSchema{}
	}
	body := OrderedObject{{Key: "ok", Value: true}}
	if slug != "" {
		body.Set("slug", slug)
	} else if remoteOrigin != "" {
		body.Set("remoteOrigin", remoteOrigin)
	}
	body.Set("toolCount", len(tools))
	body.Set("tools", tools)
	if test.ServerInfo != nil {
		body.Set("serverInfo", test.ServerInfo)
	}
	return 200, body
}

// RecordTest notes the outcome of a test for the connector list.
func (row *StoredMCPServerRow) RecordTest(test ConnectorTest, nowMs int64) {
	row.UpdatedAt = nowMs
	if !test.OK {
		problem, _ := sliceUTF16(test.Message, 240)
		row.LastError = &problem
		return
	}
	row.CachedTools, row.ToolCount = test.Tools, len(test.Tools)
	row.LastVerifiedAt, row.LastError = &nowMs, nil
}
