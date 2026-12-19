package mcpfed

import (
	"encoding/json"
	"strings"
)

var safeResourceMimeRe = newLazyRegexp(`^(?:text/(?:plain|markdown|csv|xml)|application/(?:json|ld\+json))(?:\s*;.*)?$`)

// SanitizeCallToolRPCResponseWithExtra sanitizes a downstream JSON-RPC tools/call response while scrubbing
// both vault credentials and explicit extraSecrets (such as VAULT_MASTER_KEY) from all text and structured fields.
func SanitizeCallToolRPCResponseWithExtra(
	rpcObj OrderedObject,
	serverSlug, serverName, remoteOrigin, toolName, sanitizeBaseURL, selfHost string,
	tokenRefreshed bool,
	activeSecret *VaultSecretPayload,
	extraSecrets ...string,
) (status int, body OrderedObject) {
	s := remoteTextSanitizer{baseURL: sanitizeBaseURL, secret: activeSecret, extraSecrets: extraSecrets}
	if rawErr, _ := rpcObj.Get("error"); rawErr != nil {
		errObj, _ := rawErr.(OrderedObject)
		return 502, s.rpcError(errObj, serverSlug, toolName)
	}

	rawResult, _ := rpcObj.GetObject("result")
	rawContent, _ := rawResult.GetArray("content")
	r := &toolResultSanitizer{
		remoteTextSanitizer: s,
		selfHost:            selfHost,
		budget:              MaxRemoteMCPResponseBytes,
		findings:            sanitizeFindings{sanitized: true, complete: true},
	}
	r.readContent(rawContent)
	rawStructured, hasStructured := rawResult.Get("structuredContent")
	var structured any
	if hasStructured {
		structured = r.structured(rawStructured)
	}
	name := s.text(serverName, 120)
	sanitized := r.findings.sanitized && name.Sanitized
	isRemoteError := isTruthyJSONValue(rawResult, "isError")

	out := OrderedObject{
		{Key: "ok", Value: !isRemoteError},
		{Key: "action", Value: "call_tool"},
		{Key: "visibility", Value: "private"},
		{Key: "via", Value: "mcp:" + serverSlug},
		{Key: "server", Value: serverSlug},
		{Key: "serverName", Value: name.Text},
		{Key: "remoteOrigin", Value: remoteOrigin},
		{Key: "tool", Value: toolName},
		{Key: "isError", Value: isRemoteError},
	}
	if tokenRefreshed {
		out.Set("tokenRefreshed", true)
	}
	if r.dropped > 0 {
		out.Set("droppedContentBlocks", r.dropped)
	}
	out.Set("sanitized", sanitized)
	out.Set("fullySanitized", sanitized && r.findings.complete)
	out.Set("promptInjection", r.findings.promptInjection())
	out.Set("content", r.content)
	if hasStructured {
		out.Set("structuredContent", structured)
	}
	if isRemoteError {
		return 502, out
	}
	return 200, out
}

// AsksForSession reports whether a server refused a call because it wants a session first.
func AsksForSession(rpc OrderedObject) bool {
	errObj, _ := rpc.GetObject("error")
	message, _ := errObj.GetString("message")
	message = strings.ToLower(message)
	return strings.Contains(message, "session") || strings.Contains(message, "not") && strings.Contains(message, "initialized")
}

// remoteTextSanitizer cleans text of one remote server and removes the caller's secrets from it.
type remoteTextSanitizer struct {
	baseURL      string
	secret       *VaultSecretPayload
	extraSecrets []string
}

func (s remoteTextSanitizer) text(raw string, maxChars int) SanitizedConnectorTextResult {
	return SanitizeConnectorTextWithExtra(raw, maxChars, s.baseURL, true, s.secret, s.extraSecrets...)
}

// sanitizeFindings adds up what the sanitizer reports for each part of a response.
type sanitizeFindings struct {
	sanitized bool
	complete  bool // nothing was cut off
	detected  bool
	scrubbed  bool
	triggers  []string
}

func (f *sanitizeFindings) add(sanitized, complete, detected, scrubbed bool, triggers []string) {
	f.sanitized = f.sanitized && sanitized
	f.complete = f.complete && complete
	f.detected = f.detected || detected
	f.scrubbed = f.scrubbed || scrubbed
	f.triggers = append(f.triggers, triggers...)
}

func (f *sanitizeFindings) promptInjection() OrderedObject {
	return OrderedObject{
		{Key: "detected", Value: f.detected},
		{Key: "scrubbed", Value: f.scrubbed},
		{Key: "triggers", Value: mergeUniqueStrings(f.triggers)},
	}
}

func (s remoteTextSanitizer) rpcError(errObj OrderedObject, serverSlug, toolName string) OrderedObject {
	rawMessage := "Remote MCP tool call returned an error"
	if stated, _ := errObj.Get("message"); stated != nil {
		rawMessage = stringifyAnySimple(stated)
	}
	message := s.text(rawMessage, 400)
	findings := sanitizeFindings{sanitized: true, complete: true}
	findings.add(message.Sanitized, message.FullySanitized, message.Detected, message.Scrubbed, message.Triggers)

	code := any(-32000)
	if stated, _ := errObj.Get("code"); stated != nil {
		if number, ok := stated.(json.Number); ok {
			if _, finite := numberToFiniteFloat(number); finite {
				code = number
			}
		}
	}
	out := OrderedObject{
		{Key: "ok", Value: false},
		{Key: "visibility", Value: "private"},
		{Key: "server", Value: serverSlug},
		{Key: "tool", Value: toolName},
		{Key: "error", Value: "remote_mcp_tool_error"},
		{Key: "code", Value: code},
		{Key: "message", Value: message.Text},
	}
	if rawData, ok := errObj.Get("data"); ok {
		data := s.rpcErrorData(rawData)
		findings.add(data.Sanitized, data.FullySanitized, data.Detected, data.Scrubbed, data.Triggers)
		out.Set("data", data.Value)
	}
	out.Set("sanitized", findings.sanitized)
	out.Set("fullySanitized", findings.complete)
	out.Set("promptInjection", findings.promptInjection())
	return out
}

func (s remoteTextSanitizer) rpcErrorData(raw any) SanitizedConnectorStructuredResult {
	if text, ok := raw.(string); ok {
		clean := s.text(text, MaxMCPRPCErrorDataStringChars)
		return SanitizedConnectorStructuredResult{
			Value:          clean.Text,
			Sanitized:      clean.Sanitized,
			FullySanitized: clean.FullySanitized,
			Truncated:      clean.Truncated,
			Detected:       clean.Detected,
			Scrubbed:       clean.Scrubbed,
			Triggers:       clean.Triggers,
		}
	}
	if MeasureOrderedJSONSizeCapped(raw, MaxMCPRPCErrorDataBytes) > MaxMCPRPCErrorDataBytes {
		return SanitizedConnectorStructuredResult{Value: "[truncated]", Sanitized: true, Truncated: true, Scrubbed: true}
	}
	maxChars := MaxMCPRPCErrorDataBytes
	clean := SanitizeConnectorStructuredValue(raw, StructuredSanitizeOptions{
		BaseURL:                s.baseURL,
		ApplyRedact:            true,
		RedactSecret:           s.secret,
		ExtraSecrets:           s.extraSecrets,
		MaxDepth:               MaxMCPRPCErrorDataDepth,
		MaxEntriesPerContainer: MaxMCPRPCErrorDataEntries,
		MaxNodeBudget:          MaxMCPRPCErrorDataNodes,
		MaxStringChars:         MaxMCPRPCErrorDataStringChars,
		MaxTotalChars:          &maxChars,
	})
	// Escapes and replaced links can make the clean value longer than the raw one.
	serialized, err := MarshalUnescapedJSON(clean.Value)
	if err != nil || len(serialized) == 0 || utf16Len(string(serialized)) > MaxMCPRPCErrorDataBytes {
		clean.Value = "[truncated]"
		clean.FullySanitized = false
		clean.Truncated = true
		clean.Scrubbed = true
	}
	return clean
}

// toolResultSanitizer cleans the content blocks and the structured content of a tool result within one text budget.
type toolResultSanitizer struct {
	remoteTextSanitizer
	selfHost string
	budget   int
	findings sanitizeFindings
	content  []any
	dropped  int
}

func (r *toolResultSanitizer) readContent(blocks []any) {
	if len(blocks) > MaxMCPContentBlocks {
		blocks = blocks[:MaxMCPContentBlocks]
		r.findings.complete = false
	}
	r.content = make([]any, 0, len(blocks))
	for _, raw := range blocks {
		if r.budget <= 0 {
			r.findings.complete = false
			return
		}
		if block, ok := r.block(raw); ok {
			r.content = append(r.content, block)
		} else {
			r.dropped++
		}
	}
}

// block accepts text and text resources. Other types, such as images, cannot be checked.
func (r *toolResultSanitizer) block(raw any) (OrderedObject, bool) {
	block, _ := raw.(OrderedObject)
	kind, _ := block.GetString("type")
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "text":
		text, ok := block.GetString("text")
		if !ok {
			return nil, false
		}
		return OrderedObject{{Key: "type", Value: "text"}, {Key: "text", Value: r.blockText(text)}}, true
	case "resource":
		resource, _ := block.GetObject("resource")
		text, ok := resource.GetString("text")
		if !ok {
			return nil, false
		}
		return OrderedObject{{Key: "type", Value: "resource"}, {Key: "resource", Value: r.resource(resource, text)}}, true
	}
	return nil, false
}

func (r *toolResultSanitizer) blockText(raw string) string {
	maxChars := min(MaxMCPBlockTextChars, r.budget)
	raw, cut := sliceUTF16(raw, maxChars)
	r.budget -= utf16Len(raw)
	raw, stripped := stripPrototypeKeysFromJSONText(raw)
	clean := r.text(raw, maxChars)
	r.findings.add(clean.Sanitized, clean.FullySanitized && !cut, clean.Detected, clean.Scrubbed || stripped, clean.Triggers)
	return clean.Text
}

func (r *toolResultSanitizer) resource(resource OrderedObject, text string) OrderedObject {
	out := make(OrderedObject, 0, 3)
	if uri, ok := resource.GetString("uri"); ok {
		if check := IsSafePublicHTTPSURL(uri, r.selfHost); check.OK {
			out.Set("uri", check.Normalized)
		}
	}
	if mime, ok := resource.GetString("mimeType"); ok {
		mime = strings.ToLower(strings.TrimSpace(mime))
		if safeResourceMimeRe.MatchString(mime) {
			mime, _ = sliceUTF16(mime, 80)
			out.Set("mimeType", mime)
		}
	}
	out.Set("text", r.blockText(text))
	return out
}

// structured uses what the content blocks left of the budget.
func (r *toolResultSanitizer) structured(raw any) any {
	maxChars := min(MaxMCPBlockTextChars, max(0, r.budget))
	if maxChars <= 0 || MeasureOrderedJSONSizeCapped(raw, maxChars) > maxChars {
		r.findings.complete = false
		return "[truncated]"
	}
	clean := SanitizeConnectorStructuredValue(raw, StructuredSanitizeOptions{
		BaseURL:       r.baseURL,
		ApplyRedact:   true,
		RedactSecret:  r.secret,
		ExtraSecrets:  r.extraSecrets,
		MaxTotalChars: &maxChars,
	})
	r.findings.add(clean.Sanitized, clean.FullySanitized, clean.Detected, clean.Scrubbed, clean.Triggers)
	serialized, err := MarshalUnescapedJSON(clean.Value)
	if err != nil {
		r.findings.sanitized = false
	}
	if err != nil || utf16Len(string(serialized)) > maxChars {
		r.findings.complete = false
		return "[truncated]"
	}
	return clean.Value
}

func stripPrototypeKeysNode(node any, stripped *bool) any {
	switch v := node.(type) {
	case OrderedObject:
		out := make(OrderedObject, 0, len(v))
		for _, entry := range v {
			cleanK := strings.TrimSpace(StripMCPSmugglingChars(entry.Key))
			if forbiddenMCPIdentifiers[entry.Key] || forbiddenMCPIdentifiers[cleanK] {
				*stripped = true
				continue
			}
			out = append(out, OrderedEntry{
				Key:   entry.Key,
				Value: stripPrototypeKeysNode(entry.Value, stripped),
			})
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, elem := range v {
			out[i] = stripPrototypeKeysNode(elem, stripped)
		}
		return out
	default:
		return node
	}
}

func stripPrototypeKeysFromJSONText(rawText string) (string, bool) {
	trimmed := strings.TrimSpace(rawText)
	if len(trimmed) < 2 {
		return rawText, false
	}
	isObj := trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}'
	isArr := trimmed[0] == '[' && trimmed[len(trimmed)-1] == ']'
	if !isObj && !isArr {
		return rawText, false
	}
	parsed, err := ParseOrderedJSON([]byte(trimmed), 32)
	if err != nil {
		return rawText, false
	}
	stripped := false
	cleaned := stripPrototypeKeysNode(parsed, &stripped)
	if !stripped {
		return rawText, false
	}
	ser, err := MarshalUnescapedJSON(cleaned)
	if err != nil {
		return rawText, false
	}
	return string(ser), true
}

func isTruthyJSONValue(obj OrderedObject, key string) bool {
	v, ok := obj.Get(key)
	if !ok || v == nil {
		return false
	}
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x != ""
	case json.Number:
		f, ok := numberToFiniteFloat(x)
		return ok && f != 0
	default:
		return true
	}
}

func stringifyAnySimple(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return string(x)
	case bool:
		if x {
			return "true"
		}
		return "false"
	default:
		b, err := MarshalUnescapedJSON(v)
		if err != nil {
			return ""
		}
		return string(b)
	}
}
