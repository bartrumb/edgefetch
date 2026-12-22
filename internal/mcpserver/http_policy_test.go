package mcpserver

import (
	"strings"
	"testing"
)

func TestHTTPPolicy(t *testing.T) {
	p := HTTPPolicy()
	if p.MaxBodyBytes != MaxBodyBytes {
		t.Fatalf("MaxBodyBytes = %d, want %d", p.MaxBodyBytes, MaxBodyBytes)
	}
	if p.ForbiddenOriginError != "forbidden_origin" || p.DefaultUserAgent != "mcp-client" {
		t.Fatalf("ForbiddenOriginError=%q DefaultUserAgent=%q", p.ForbiddenOriginError, p.DefaultUserAgent)
	}
	if !strings.Contains(p.CORSAllowMethods, "POST") || !strings.Contains(p.CORSAllowHeaders, "mcp-protocol-version") ||
		!strings.Contains(p.CORSExposeHeaders, "www-authenticate") || p.CORSVary != "Origin" {
		t.Fatalf("unexpected CORS policy: %+v", p)
	}
	if p.AuthRefusals["insufficient_scope"].Error != "insufficient_scope" ||
		p.AuthRefusals["unauthorized"].Error != "unauthorized" {
		t.Fatalf("unexpected auth refusals: %+v", p.AuthRefusals)
	}
	if p.Methods["DELETE"].Status != 204 || p.Methods["GET"].Status != 405 || p.Methods["GET"].Allow != "POST, DELETE, OPTIONS" ||
		!p.Methods["POST"].Post || p.DefaultMethod.Status != 405 || p.DefaultMethod.Error != "method_not_allowed" {
		t.Fatalf("unexpected method policies: %+v default=%+v", p.Methods, p.DefaultMethod)
	}
}

func TestOpenNormalizesCallerRoleAndUserAgent(t *testing.T) {
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)

	// Empty role defaults to owner for userId=="owner", member otherwise.
	ownerPlan := Open(Request{
		Caller: Caller{UserID: "owner", Principal: "owner_token"},
		Hub:    Hub{Name: "hub", Version: "2.9.4", Tools: ToolNames()},
	}, body)
	if ownerPlan.CallerRole != "owner" {
		t.Fatalf("owner default role = %q, want owner", ownerPlan.CallerRole)
	}

	memberPlan := Open(Request{
		Caller: Caller{UserID: "gh_42", Principal: "oauth:gh_42"},
		Hub:    Hub{Name: "hub", Version: "2.9.4", Tools: ToolNames()},
	}, body)
	if memberPlan.CallerRole != "member" {
		t.Fatalf("member default role = %q, want member", memberPlan.CallerRole)
	}

	// Matching activeUserId/activeRole overrides role; mismatched activeUserId is ignored.
	promoted := Open(Request{
		Caller: Caller{UserID: "gh_42", ActiveUserID: "gh_42", ActiveRole: "owner", Principal: "oauth:gh_42", UserAgent: "custom-agent/1.0"},
		Hub:    Hub{Name: "hub", Version: "2.9.4", Tools: ToolNames()},
	}, body)
	if promoted.CallerRole != "owner" || promoted.BoundedUserAgent != "custom-agent/1.0" {
		t.Fatalf("active role override = (%q, %q), want (owner, custom-agent/1.0)", promoted.CallerRole, promoted.BoundedUserAgent)
	}

	mismatched := Open(Request{
		Caller: Caller{UserID: "gh_42", ActiveUserID: "gh_99", ActiveRole: "owner", Principal: "oauth:gh_42"},
		Hub:    Hub{Name: "hub", Version: "2.9.4", Tools: ToolNames()},
	}, body)
	if mismatched.CallerRole != "member" {
		t.Fatalf("mismatched activeUserId leaked role %q, want member", mismatched.CallerRole)
	}
}
