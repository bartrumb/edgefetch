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

func refuseFormServer(refusal *ServerRefusal) *FormRefusal {
	out := refuseForm(403, refusal.Error, refusal.Message)
	if refusal.Target != "" {
		out.Body.Set("status", "closed_api_refusal")
		out.Body.Set("target", refusal.Target)
		out.Body.Set("guidance", refusal.Message)
	}
	return out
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
	OK      bool                  `json:"ok"`
	Tools   []CachedMCPToolSchema `json:"tools"`
	Message string                `json:"message"`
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
