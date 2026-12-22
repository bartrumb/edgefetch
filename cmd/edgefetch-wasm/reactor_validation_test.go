package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/trackerlist"
)

func TestReactorEmptyRawMetaAndEmptyCollectionIDRejected(t *testing.T) {
	var b strings.Builder
	for i := range trackerlist.MinHosts {
		fmt.Fprintf(&b, "t%d.example\n", i)
	}
	hosts := b.String()
	meta := json.RawMessage(`{"rawMeta":"","actualSha256":"` + strings.Repeat("a", 64) + `"}`)
	out, handled, err := handleTrackerListRawRPC("validate_stored_tracker_list", meta, hosts)
	if !handled || err != nil {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	m, _ := out.(map[string]any)
	if m["ok"] != false {
		t.Fatalf("empty rawMeta must fail validation, got %#v", m)
	}

	out2, handled2, err2 := handleCollectionRPC("collection_terms", json.RawMessage(`{"collectionId":"","query":"hello"}`))
	if !handled2 || err2 != nil {
		t.Fatalf("collection_terms handled=%v err=%v", handled2, err2)
	}
	m2, _ := out2.(map[string]any)
	if m2["validKey"] != false {
		t.Fatalf("explicit empty collectionId must have validKey=false, got %#v", m2)
	}

	out3, handled3, err3 := handleCollectionRPC("collection_terms", json.RawMessage(`{"query":"hello"}`))
	if !handled3 || err3 != nil {
		t.Fatalf("collection_terms omitted id handled=%v err=%v", handled3, err3)
	}
	m3, _ := out3.(map[string]any)
	if m3["validKey"] != true {
		t.Fatalf("omitted collectionId should remain validKey=true, got %#v", m3)
	}
}

func TestReactorCapabilitiesPublicOriginAndMCPVaultOps(t *testing.T) {
	capsOut, ok, err := handleAdminRPC("hub_capabilities", json.RawMessage(`{"version":"2.9.4","hasSearch":true,"serper":true}`))
	if !ok || err != nil {
		t.Fatalf("hub_capabilities ok=%v err=%v", ok, err)
	}
	rawCaps, _ := json.Marshal(capsOut)
	if !strings.Contains(string(rawCaps), `"serper"`) || !strings.Contains(string(rawCaps), `"d1-fts5"`) {
		t.Fatalf("unexpected hub_capabilities output: %s", rawCaps)
	}

	origOut, ok, err := handleBrowserRPC("public_origin", json.RawMessage(`{"raw":"https://hub.example.com:443/x"}`))
	if !ok || err != nil {
		t.Fatalf("public_origin ok=%v err=%v", ok, err)
	}
	origMap := origOut.(map[string]any)
	if origMap["protocol"] != "https:" || origMap["host"] != "hub.example.com" {
		t.Fatalf("unexpected public_origin: %#v", origMap)
	}

	cookieOut, ok, err := handleBrowserRPC("cookie_name", json.RawMessage(`{"name":"ef_admin_session","self":"https://hub.example.com"}`))
	if !ok || err != nil {
		t.Fatalf("cookie_name ok=%v err=%v", ok, err)
	}
	cookieMap := cookieOut.(map[string]any)
	if cookieMap["mcpBindName"] != "__Host-ef_mcp_oauth_bind" {
		t.Fatalf("cookie_name mcpBindName = %#v", cookieMap["mcpBindName"])
	}

	limitsOut, ok, err := handleOAuthRPC("oauth_limits", json.RawMessage(`{}`))
	if !ok || err != nil {
		t.Fatalf("oauth_limits ok=%v err=%v", ok, err)
	}
	if _, hasMCP := limitsOut.(map[string]any)["mcpHttp"]; !hasMCP {
		t.Fatal("oauth_limits must include mcpHttp")
	}

	bodyProb, ok, err := handleMcpServerRPC("mcp_body_problem", json.RawMessage(`{"tooLarge":true,"userId":"gh_1"}`))
	if !ok || err != nil {
		t.Fatalf("mcp_body_problem ok=%v err=%v", ok, err)
	}
	if bodyProb.(map[string]any)["private"] != true {
		t.Fatalf("expected member mcp_body_problem private=true: %#v", bodyProb)
	}

	// Vault ops + connector ops + hub secrets delete key check
	if _, ok, err := handleMcpRPC("mcp_vault_lookup", json.RawMessage(`{"userId":"","slugOrId":"demo"}`)); !ok || err != nil {
		t.Fatalf("mcp_vault_lookup ok=%v err=%v", ok, err)
	}
	if _, ok, err := handleMcpConnectorRPC("mcp_connector_disconnect", json.RawMessage(`{"form":{"slug":""}}`)); !ok || err != nil {
		t.Fatalf("mcp_connector_disconnect ok=%v err=%v", ok, err)
	}
	delOut, ok, err := handleHubPolicyRPC("hub_secrets_validate_name", json.RawMessage(`{"vaultMasterKey":"short","name":"SERPER_API_KEY"}`))
	if !ok || err != nil || delOut.(map[string]any)["status"] != 503 {
		t.Fatalf("hub_secrets_validate_name short key: ok=%v err=%v out=%#v", ok, err, delOut)
	}
}
