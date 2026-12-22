package mcpfed

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// restArg is a query parameter and the tool arguments it is read from, first match first.
type restArg struct {
	Name string
	From []string
}

func sameNames(names ...string) []restArg {
	out := make([]restArg, len(names))
	for i, n := range names {
		out[i] = restArg{Name: n, From: []string{n}}
	}
	return out
}

// restEndpoint is the vendor API request behind a virtual tool. Every method but GET sends the arguments as its body.
type restEndpoint struct {
	Method string
	// Path may contain "{id}".
	Path string
	// ID names the arguments that fill "{id}"; IDFromURL finds it in a "url" argument in place of them.
	ID         []string
	IDFromURL  *lazyRegexp
	IDOptional bool
	Query      []restArg
}

var restIDRe = newLazyRegexp(`^[A-Za-z0-9_-]{1,64}$`)

func stringArg(args map[string]any, names ...string) string {
	for _, n := range names {
		switch v := args[n].(type) {
		case string:
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		case json.Number:
			return v.String()
		}
	}
	return ""
}

// url builds the request URL for the arguments, or says what is wrong with them.
func (e restEndpoint) url(base, tool string, args map[string]any) (string, error) {
	path := e.Path
	if strings.Contains(path, "{id}") {
		id := stringArg(args, e.ID...)
		if id == "" && e.IDFromURL != nil {
			if m := e.IDFromURL.FindStringSubmatch(stringArg(args, "url")); len(m) == 2 {
				id = m[1]
			}
		}
		switch {
		case id == "" && e.IDOptional:
			path = strings.TrimSuffix(path, "/{id}")
		case !restIDRe.MatchString(id):
			return "", fmt.Errorf("%s requires a valid %q argument", tool, e.ID[0])
		default:
			path = strings.Replace(path, "{id}", id, 1)
		}
	}
	query := url.Values{}
	for _, q := range e.Query {
		if v := stringArg(args, q.From...); v != "" {
			query.Set(q.Name, v)
		}
	}
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return base + path, nil
}

// VirtualServer describes a connected row that stands for a vendor's REST API.
type VirtualServer struct {
	ServerID string                `json:"serverId"`
	Domains  []string              `json:"domains"`
	Tools    []CachedMCPToolSchema `json:"tools"`
}

// VirtualServerForRow says whether a connected row is answered through a vendor's REST API rather than an MCP server:
// its URL is that API, or it names one of the virtual servers, has no tool list and no MCP endpoint.
func VirtualServerForRow(slug, remoteURL string, cachedTools int) (VirtualServer, bool) {
	facade, ok := LookupVirtualMCPFacade(slug)
	if !ok {
		facade, ok = LookupVirtualMCPFacade(remoteURL)
	}
	remote := strings.TrimRight(strings.ToLower(strings.TrimSpace(remoteURL)), "/")
	if !ok || remote == "" {
		return VirtualServer{}, false
	}
	isAPI := remote == facade.RESTBaseURL || strings.HasPrefix(remote, facade.RESTBaseURL+"/")
	isMCP := cachedTools > 0 || strings.HasSuffix(remote, "/mcp") || strings.HasSuffix(remote, "/sse")
	if !isAPI && isMCP {
		return VirtualServer{}, false
	}
	out := VirtualServer{ServerID: facade.ServerID, Domains: facade.Domains}
	for i := range facade.Tools {
		t := &facade.Tools[i]
		out.Tools = append(out.Tools, CachedMCPToolSchema{
			Name: t.Name, Title: t.Title, Description: t.Description, InputSchema: t.InputSchema,
			ReadOnlyHint: &t.ReadOnly, DestructiveHint: &t.Destructive,
		})
	}
	return out, true
}

// VirtualCallRequest is a call to one tool of a virtual server.
type VirtualCallRequest struct {
	ServerID     string          `json:"serverId"`
	Slug         string          `json:"slug"`
	Tool         string          `json:"tool"`
	Arguments    json.RawMessage `json:"arguments"`
	AllowedTools []string        `json:"allowedTools"`
	WriteConsent *bool           `json:"writeConsent"`
}

// VirtualCallPlan is the vendor API request to send, or the refusal to answer with.
type VirtualCallPlan struct {
	Status  int    `json:"status,omitempty"`
	Error   string `json:"errorCode,omitempty"`
	Message string `json:"message,omitempty"`
	Method  string `json:"method,omitempty"`
	URL     string `json:"url,omitempty"`
	Body    string `json:"body,omitempty"`
}

// PlanVirtualCall checks the tool and the consent and builds the vendor API request. The request always goes to the
// vendor's own API: the row's URL is the user's input, and the token must never follow it elsewhere.
func PlanVirtualCall(req VirtualCallRequest) VirtualCallPlan {
	if !IsSafeMCPIdentifier(req.Tool) {
		return VirtualCallPlan{Status: 400, Error: "missing_tool", Message: `Valid tool name (without "__") is required when action="call_tool"`}
	}
	facade, ok := LookupVirtualMCPFacade(req.ServerID)
	if !ok {
		return VirtualCallPlan{Status: 404, Error: "mcp_server_not_connected", Message: fmt.Sprintf("Unknown virtual MCP server %q", req.ServerID)}
	}
	allowed := make(map[string]bool, len(req.AllowedTools))
	for _, a := range req.AllowedTools {
		if a == strings.ToLower(req.Slug)+"/"+req.Tool {
			allowed[facade.ServerID+"/"+req.Tool] = true
		}
	}
	policy := EvaluateVirtualMCPToolPolicy(facade.ServerID, req.Tool, allowed, req.WriteConsent == nil || *req.WriteConsent)
	if !policy.Permitted {
		return VirtualCallPlan{Status: 403, Error: policy.ErrorCode, Message: policy.Reason}
	}

	args := map[string]any{}
	dec := json.NewDecoder(bytes.NewReader(req.Arguments))
	dec.UseNumber()
	if err := dec.Decode(&args); err != nil || args == nil {
		args = map[string]any{}
	}
	endpoint := facade.tool(req.Tool).Endpoint
	target, err := endpoint.url(facade.RESTBaseURL, req.Tool, args)
	if err != nil {
		return VirtualCallPlan{Status: 400, Error: "invalid_tool_arguments", Message: err.Error()}
	}
	plan := VirtualCallPlan{Method: endpoint.Method, URL: target}
	if endpoint.Method != "GET" {
		plan.Body = "{}"
		if len(args) > 0 {
			plan.Body = string(req.Arguments)
		}
	}
	return plan
}

// RESTCredential is how a stored credential is sent to a vendor's REST API.
type RESTCredential struct {
	APIKey string `json:"apiKey"`
	Header string `json:"header"`
	Prefix string `json:"prefix,omitempty"`
	// Extra holds the credential's other headers.
	Extra OrderedObject `json:"extra"`
}

// RESTCredentialFor picks the key out of a stored credential: the OAuth access token, else the Authorization header,
// else the first header there is. Cookies are never sent.
func RESTCredentialFor(secret *VaultSecretPayload) (RESTCredential, bool) {
	if secret == nil {
		return RESTCredential{}, false
	}
	if secret.Kind == "oauth2" && secret.OAuth != nil && secret.OAuth.AccessToken != "" {
		return RESTCredential{APIKey: secret.OAuth.AccessToken, Header: "Authorization", Prefix: "Bearer ", Extra: OrderedObject{}}, true
	}
	if secret.Kind != "headers" {
		return RESTCredential{}, false
	}
	authorization := ""
	extra := OrderedObject{}
	for _, h := range secret.Headers {
		name := strings.TrimSpace(h.Key)
		value, _ := h.Value.(string)
		value = strings.TrimSpace(value)
		switch strings.ToLower(name) {
		case "", "cookie", "cookie2", "set-cookie":
		case "authorization":
			authorization = value
		default:
			extra.Set(name, value)
		}
	}
	if authorization != "" {
		if token := stripLeadingBearerPrefix(authorization); token != authorization {
			return RESTCredential{APIKey: token, Header: "Authorization", Prefix: "Bearer ", Extra: extra}, true
		}
		return RESTCredential{APIKey: authorization, Header: "Authorization", Extra: extra}, true
	}
	if len(extra) == 0 || extra[0].Value == "" {
		return RESTCredential{}, false
	}
	return RESTCredential{APIKey: extra[0].Value.(string), Header: extra[0].Key, Extra: extra[1:]}, true
}

// ResolveVirtualRESTCredential picks a credential from secret or fallbackAPIKey, or returns the 401 mcp_oauth_required refusal.
func ResolveVirtualRESTCredential(secret *VaultSecretPayload, fallbackAPIKey, serverID string) (*RESTCredential, *ExchangeFailure) {
	if cred, ok := RESTCredentialFor(secret); ok {
		return &cred, nil
	}
	if key := strings.TrimSpace(fallbackAPIKey); key != "" && !containsCRorLForNUL(key) {
		return &RESTCredential{
			APIKey: key,
			Header: "Authorization",
			Prefix: "Bearer ",
			Extra:  OrderedObject{},
		}, nil
	}
	return nil, &ExchangeFailure{
		Status:  401,
		Error:   "mcp_oauth_required",
		Message: fmt.Sprintf(`Per-user OAuth token in Vault is required for "%s".`, serverID),
	}
}

func redactSecretsNode(node any, secret *VaultSecretPayload, extraSecrets []string) any {
	switch v := node.(type) {
	case string:
		return RedactVaultSecretsWithExtra(v, secret, extraSecrets...)
	case OrderedObject:
		for i := range v {
			v[i].Value = redactSecretsNode(v[i].Value, secret, extraSecrets)
		}
	case []any:
		for i := range v {
			v[i] = redactSecretsNode(v[i], secret, extraSecrets)
		}
	}
	return node
}

// SanitizeVirtualRESTAnswer turns a vendor API's reply into a cleaned tool result. Secrets are removed from the decoded
// strings first, because a secret that JSON escapes would no longer match once the reply is text again.
func SanitizeVirtualRESTAnswer(
	rawBody, serverSlug, serverName, remoteOrigin, toolName, selfHost string,
	secret *VaultSecretPayload,
	extraSecrets ...string,
) (status int, body OrderedObject) {
	var value any = rawBody
	if IsJSONDepthWithinLimit(rawBody, 32) {
		if parsed, err := ParseOrderedJSON([]byte(rawBody), 64); err == nil {
			stripped := false
			value = stripPrototypeKeysNode(parsed, &stripped)
		}
	}
	value = redactSecretsNode(value, secret, extraSecrets)
	text, isText := value.(string)
	if !isText {
		compact, err := MarshalUnescapedJSON(value)
		var pretty bytes.Buffer
		if err == nil && json.Indent(&pretty, compact, "", "  ") == nil {
			text = pretty.String()
		}
	}
	structured, isObject := value.(OrderedObject)
	if !isObject {
		structured = OrderedObject{{Key: "data", Value: value}}
	}
	rpc := OrderedObject{{Key: "result", Value: OrderedObject{
		{Key: "content", Value: []any{OrderedObject{{Key: "type", Value: "text"}, {Key: "text", Value: text}}}},
		{Key: "structuredContent", Value: structured},
	}}}
	return SanitizeCallToolRPCResponseWithExtra(rpc, serverSlug, serverName, remoteOrigin, toolName, remoteOrigin, selfHost, false, secret, extraSecrets...)
}
