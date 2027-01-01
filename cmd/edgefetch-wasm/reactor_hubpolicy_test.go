package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func callHubPolicyOp(t *testing.T, op string, payload any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"op": op, "payload": payload})
	if err != nil {
		t.Fatal(err)
	}
	_ = efInPtr(uint32(len(raw)))
	copy(wasmInBuf, raw)
	n := efCall(uint32(len(raw)))
	var out map[string]any
	if err := json.Unmarshal(wasmOutBuf[:n], &out); err != nil {
		t.Fatalf("%s: bad json %q", op, string(wasmOutBuf[:n]))
	}
	return out
}

const hubPolicyTestKey = "ef_hub_secrets_master_key_32chars_minimum"

func TestHubSecretsWasmOps(t *testing.T) {
	cat := callHubPolicyOp(t, "hub_secrets_catalog", map[string]any{})
	if m, _ := cat["managed"].([]any); len(m) < 20 {
		t.Fatalf("catalog %+v", cat)
	}
	seal := callHubPolicyOp(t, "hub_secrets_prepare_seal", map[string]any{"vaultMasterKey": hubPolicyTestKey, "name": "SERPER_API_KEY", "value": " v "})
	if seal["ok"] != true || seal["aad"] != "hs1|hub_secrets:value|3:hub|14:SERPER_API_KEY" || seal["normalizedValue"] != "v" {
		t.Fatalf("seal %+v", seal)
	}
	if bad := callHubPolicyOp(t, "hub_secrets_prepare_seal", map[string]any{"vaultMasterKey": hubPolicyTestKey, "name": "CALLER_TOKEN", "value": "x"}); bad["ok"] == true || bad["error"] != "bootstrap_secret_readonly" {
		t.Fatalf("bootstrap %+v", bad)
	}
	if bad := callHubPolicyOp(t, "hub_secrets_prepare_seal", map[string]any{"vaultMasterKey": "", "name": "SERPER_API_KEY", "value": "x"}); bad["error"] != "vault_master_key_unconfigured" {
		t.Fatalf("no key %+v", bad)
	}
	ver := callHubPolicyOp(t, "hub_secrets_verify_unseal", map[string]any{"name": "SERPER_API_KEY", "plaintext": seal["plaintext"]})
	if ver["ok"] != true || ver["value"] != "v" {
		t.Fatalf("verify %+v", ver)
	}
	if ver := callHubPolicyOp(t, "hub_secrets_verify_unseal", map[string]any{"name": "BRAVE_API_KEY", "plaintext": seal["plaintext"]}); ver["ok"] != false {
		t.Fatalf("swapped verify %+v", ver)
	}
	st := callHubPolicyOp(t, "hub_secrets_build_status", map[string]any{"env": []any{map[string]any{"name": "BRAVE_API_KEY", "fingerprint": "abcdef01"}}})
	if s, _ := st["secrets"].([]any); len(s) == 0 || !strings.Contains(mustJSON(t, st), `"source":"env"`) {
		t.Fatalf("status %+v", st)
	}
}

func TestAccessPolicyWasmOps(t *testing.T) {
	rules := []map[string]any{{"subject": "*", "resource": "route:/v1/agent*", "effect": "deny"}}
	ev := callHubPolicyOp(t, "access_policy_route", map[string]any{"rules": rules, "caller": map[string]any{"userId": "gh_2", "role": "member"}, "path": "/v2/agent"})
	if ev["allowed"] != false || ev["reason"] != "policy_deny" || ev["path"] != "/v1/agent" {
		t.Fatalf("eval %+v", ev)
	}
	shares := []map[string]any{{"ownerUserId": "gh_1", "slug": "notes", "subject": "*"}}
	res := callHubPolicyOp(t, "access_policy_resolve_shared", map[string]any{"shares": shares, "callerUserId": "gh_2", "ref": "notes"})
	if res["ok"] != true || res["ownerUserId"] != "gh_1" {
		t.Fatalf("resolve %+v", res)
	}
	norm := callHubPolicyOp(t, "access_policy_normalize_rule", map[string]any{"rule": map[string]any{"subject": "*", "resource": "route:/admin", "effect": "deny"}})
	if norm["ok"] != false || norm["error"] != "invalid_policy_resource" {
		t.Fatalf("normalize %+v", norm)
	}
}

func TestRobotsBypassWasmOps(t *testing.T) {
	set := callHubPolicyOp(t, "robots_bypass_set", map[string]any{"hosts": []string{"dyn.owned.com"}, "actor": " ", "envRaw": "env.owned.com", "nowMs": 99})
	view, _ := set["view"].(map[string]any)
	if set["ok"] != true || set["storedJson"] != `{"hosts":["dyn.owned.com"],"updatedAt":99,"updatedBy":"owner"}` || len(view["effectiveHosts"].([]any)) != 2 {
		t.Fatalf("set = %+v", set)
	}
	for _, bad := range []any{nil, "a.com", []any{7}, []string{"com"}} {
		if res := callHubPolicyOp(t, "robots_bypass_set", map[string]any{"hosts": bad}); res["ok"] != false || res["status"] != float64(400) {
			t.Errorf("%v: %+v", bad, res)
		}
	}
	merged := callHubPolicyOp(t, "robots_bypass_merge", map[string]any{
		"envRaw":     "env.owned.com, *",
		"storedJson": `{"hosts":["dyn.owned.com"],"updatedAt":99,"updatedBy":"owner"}`,
	})
	eff, _ := merged["effectiveHosts"].([]any)
	if len(eff) != 2 || eff[0] != "env.owned.com" || eff[1] != "dyn.owned.com" {
		t.Fatalf("unexpected merged view: %+v", merged)
	}
	setWild := callHubPolicyOp(t, "robots_bypass_set", map[string]any{"hosts": []string{"*"}, "actor": "owner", "envRaw": "", "nowMs": 100})
	if setWild["ok"] != false || setWild["status"] != float64(400) {
		t.Fatalf("expected bare * rejected in robots_bypass_set, got %+v", setWild)
	}
	// The Worker has no host rules of its own: a domain whose subdomains belong to other tenants is refused by these ops.
	if res := callHubPolicyOp(t, "robots_bypass_set", map[string]any{"hosts": []string{"amazonaws.com"}, "actor": "owner", "nowMs": 101}); res["ok"] != false || res["error"] != "public_suffix_not_allowed" {
		t.Fatalf("expected amazonaws.com refused in robots_bypass_set, got %+v", res)
	}
	tenants := callHubPolicyOp(t, "robots_bypass_merge", map[string]any{"envRaw": "*.wordpress.com, windows.net", "storedJson": `{"hosts":["amazonaws.com"]}`})
	if eff, _ := tenants["effectiveHosts"].([]any); len(eff) != 0 {
		t.Fatalf("expected no effective hosts, got %+v", tenants)
	}
	chkTenant := callHubPolicyOp(t, "robots_bypass_check_call", map[string]any{
		"rawBody":   `{"options":{"respectRobots":false},"requests":[{"url":"https://other-bucket.s3.amazonaws.com/x"}]}`,
		"allowlist": []string{"amazonaws.com"},
	})
	if chkTenant["ok"] != false {
		t.Fatalf("expected check_call refused for a tenant of amazonaws.com, got %+v", chkTenant)
	}
	chk := callHubPolicyOp(t, "robots_bypass_check_call", map[string]any{
		"rawBody":   `{"options":{"respectRobots":false},"requests":[{"url":"https://sub.dyn.owned.com/x"}]}`,
		"allowlist": []string{"dyn.owned.com"},
	})
	if chk["ok"] != true {
		t.Fatalf("expected check_call ok, got %+v", chk)
	}
	chkWild := callHubPolicyOp(t, "robots_bypass_check_call", map[string]any{
		"rawBody":   `{"options":{"respectRobots":false},"requests":[{"url":"https://www.rei.com/product/1"}]}`,
		"allowlist": []string{"*"},
	})
	if chkWild["ok"] != false {
		t.Fatalf("expected check_call [*] rejected for strict_robots host, got %+v", chkWild)
	}
}

func TestOAuthRegisterWasmDiagOps(t *testing.T) {
	reg := callHubPolicyOp(t, "oauth_register", map[string]any{
		"origin":      "https://hub.example.com",
		"allowed":     []string{"oauth-redirect.googleusercontent.com"},
		"body":        `{"client_secret":"s3cr3t","grant_types":["authorization_code"],"response_types":["code"],"token_endpoint_auth_method":"client_secret_post","redirect_uris":["https://oauth-redirect.googleusercontent.com/r/my-gcp-project?q=1"]}`,
		"logRejected": true,
		"userAgent":   "WasmTest/1.0",
	})
	diag, _ := reg["diagnostic"].(map[string]any)
	if reg["refusal"] == nil || diag == nil || diag["reason"] != "invalid_redirect_uri" || diag["userAgent"] != "WasmTest/1.0" {
		t.Fatalf("unexpected oauth_register diag: %+v", reg)
	}
	uris, _ := diag["redirectUris"].([]any)
	if len(uris) != 1 || uris[0] != "https://oauth-redirect.googleusercontent.com/r/my-gcp-project" {
		t.Fatalf("unexpected diagnostic redirectUris: %+v", diag)
	}
	pre := callHubPolicyOp(t, "oauth_register_rejected_diag", map[string]any{
		"userAgent":   "WasmTest/2.0",
		"outcome":     "registration_limit",
		"code":        "invalid_request",
		"description": "Too many client registrations",
	})
	if pre["reason"] != "registration_limit" || pre["userAgent"] != "WasmTest/2.0" {
		t.Fatalf("unexpected pre-body diag: %+v", pre)
	}
}

func TestOfficialAPIDecisionWasmBlockedByNotShadowed(t *testing.T) {
	dec := callHubPolicyOp(t, "official_api_decision", map[string]any{
		"phase":     "fetch",
		"adapterId": "fred",
		"apiUrl":    "https://api.stlouisfed.org/fred/series?series_id=GDP",
		"pageUrl":   "https://fred.stlouisfed.org/series/GDP",
		"status":    422,
		"error":     "robots_disallowed",
		"blockedBy": "robots_page",
		"message":   "robots.txt disallowed /series/GDP",
	})
	if dec["refuse"] != true || dec["hasPage"] != true || dec["status"] != float64(422) {
		t.Fatalf("expected robots_page refusal even when hasPage=true, got %+v", dec)
	}
	body, _ := dec["body"].(map[string]any)
	if body == nil || body["blockedBy"] != "robots_page" || body["error"] != "robots_disallowed" {
		t.Fatalf("unexpected refusal body: %+v", dec)
	}

	// Verify non-robots_page DNS error on a page with HTML fallback does NOT get blockedBy=robots_page.
	dnsDec := callHubPolicyOp(t, "official_api_decision", map[string]any{
		"phase":     "fetch",
		"adapterId": "fred",
		"apiUrl":    "https://api.stlouisfed.org/fred/series?series_id=GDP",
		"pageUrl":   "https://fred.stlouisfed.org/series/GDP",
		"status":    422,
		"error":     "dns_not_found",
		"message":   "robots_unreachable: domain does not exist (DNS NXDOMAIN)",
	})
	if dnsDec["refuse"] != false || dnsDec["hasPage"] != true {
		t.Fatalf("expected non-robots_page fetch error to fall back when hasPage=true, got %+v", dnsDec)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
