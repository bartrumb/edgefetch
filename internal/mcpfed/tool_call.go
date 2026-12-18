package mcpfed

import (
	"encoding/json"
	"fmt"
	"strings"
)

// ToolCallRequest is a call to one tool of a connected server, before anything is sent.
type ToolCallRequest struct {
	Slug         string `json:"slug"`
	RemoteOrigin string `json:"remoteOrigin"`
	Tool         string `json:"tool"`
	// CachedTools is the server's own tool list as the hub last saw it. Empty when it was never asked.
	CachedTools json.RawMessage `json:"cachedTools"`
	// AllowedTools holds exact "<slug>/<tool>" entries.
	AllowedTools []string `json:"allowedTools"`
	// WriteConsent false refuses every tool that needs consent, also one that AllowedTools names.
	WriteConsent *bool `json:"writeConsent"`
}

// ToolCallDecision says whether the call may go out.
type ToolCallDecision struct {
	Permitted bool   `json:"permitted"`
	ErrorCode string `json:"errorCode,omitempty"`
	Reason    string `json:"reason,omitempty"`
	// ReadOnlyOnly is set when the vendor is locked to reading, so that no consent would help.
	ReadOnlyOnly bool `json:"readOnlyOnly,omitempty"`
	// ReadOnly means the answer may be cached: the call changes nothing.
	ReadOnly bool `json:"readOnly,omitempty"`
}

// DecideToolCall applies the tool list, the vendor and virtual server policies and the caller's consent to one call.
//
// A tool the server did not list is refused. When the hub has no list yet, the curated read-only tools of a known
// vendor or virtual server can still be called; a custom server has to be asked for its tools first.
func DecideToolCall(req ToolCallRequest) ToolCallDecision {
	vendor, isVendor := vendorForServer(req.Slug, req.RemoteOrigin)
	virtual, isVirtual := LookupVirtualMCPFacade(req.Slug)
	if !isVirtual {
		virtual, isVirtual = LookupVirtualMCPFacade(req.RemoteOrigin)
	}

	var listed []json.RawMessage
	_ = json.Unmarshal(req.CachedTools, &listed)
	var tool *CachedMCPToolSchema
	for _, t := range FilterSafeCachedMCPTools(req.CachedTools) {
		if t.Name == req.Tool {
			tool = &t
			break
		}
	}
	if tool == nil {
		if len(listed) > 0 || (!isVendor && !isVirtual) {
			return ToolCallDecision{
				ErrorCode: "mcp_tool_not_permitted",
				Reason:    fmt.Sprintf("Tool %q is not in the cached tools of connector %q. Run list_tools first.", req.Tool, req.Slug),
			}
		}
		curated := containsString(vendor.ReadOnlyTools, req.Tool)
		if isVirtual {
			spec := virtual.tool(req.Tool)
			curated = curated || (spec != nil && spec.ReadOnly)
		}
		tool = &CachedMCPToolSchema{Name: req.Tool, ReadOnlyHint: &curated}
	}

	allowed := make(map[string]bool, len(req.AllowedTools))
	for _, a := range req.AllowedTools {
		allowed[a] = true
	}
	res := EvaluateMCPToolPermission(req.Slug, req.RemoteOrigin, *tool, allowed, req.WriteConsent == nil || *req.WriteConsent)
	writes := containsString(vendor.WriteTools, req.Tool)
	if isVirtual {
		spec := virtual.tool(req.Tool)
		writes = writes || (spec != nil && !spec.ReadOnly)
	}
	return ToolCallDecision{
		Permitted:    res.Permitted,
		ErrorCode:    res.ErrorCode,
		Reason:       res.Reason,
		ReadOnlyOnly: res.ReadOnlyOnlyBlocked,
		ReadOnly:     res.Permitted && isReadOnlyByHints(*tool) && !writes,
	}
}

// ListedVendorTools is what a caller may see of a server's tool list. A read-only vendor shows only its curated
// read-only tools. For other vendors, a tool outside the curated list loses its claim to be read-only.
func ListedVendorTools(slug, remoteOrigin string, tools []CachedMCPToolSchema) []CachedMCPToolSchema {
	vendor, known := vendorForServer(strings.TrimSpace(slug), remoteOrigin)
	out := make([]CachedMCPToolSchema, 0, len(tools))
	for _, t := range tools {
		curated := containsString(vendor.ReadOnlyTools, t.Name) && !containsString(vendor.WriteTools, t.Name)
		if known && vendor.ReadOnlyOnly && (!curated || !isReadOnlyByHints(t)) {
			continue
		}
		if known && !curated {
			no := false
			t.ReadOnlyHint = &no
		}
		out = append(out, t)
	}
	return out
}
