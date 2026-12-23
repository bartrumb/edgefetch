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

func TestReactorCapabilitiesAndMCPVaultOps(t *testing.T) {
	capsOut, ok, err := handleAdminRPC("hub_capabilities", json.RawMessage(`{"version":"2.9.4","hasSearch":true,"serper":true}`))
	if !ok || err != nil {
		t.Fatalf("hub_capabilities ok=%v err=%v", ok, err)
	}
	rawCaps, _ := json.Marshal(capsOut)
	if !strings.Contains(string(rawCaps), `"serper"`) || !strings.Contains(string(rawCaps), `"d1-fts5"`) {
		t.Fatalf("unexpected hub_capabilities output: %s", rawCaps)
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

func TestReactorConnectorRetestPreservesUntrustedIdentityAcrossJSONBoundary(t *testing.T) {
	openOut, ok, err := handleMcpConnectorRPC("mcp_connector_test", json.RawMessage(`{
		"mode": "open",
		"selfHost": "hub.example.com",
		"form": {
			"slug": "my-saved",
			"untrusted": true,
			"trustTier": "community",
			"source": "smithery"
		}
	}`))
	if !ok || err != nil {
		t.Fatalf("mcp_connector_test open ok=%v err=%v", ok, err)
	}
	openJSON, err := json.Marshal(openOut)
	if err != nil {
		t.Fatalf("marshal openOut: %v", err)
	}
	var wire struct {
		SavedRef string          `json:"savedRef"`
		Sent     json.RawMessage `json:"sent"`
	}
	if err := json.Unmarshal(openJSON, &wire); err != nil {
		t.Fatalf("unmarshal openOut wire: %v", err)
	}
	if wire.SavedRef != "my-saved" {
		t.Fatalf("savedRef = %q, want my-saved", wire.SavedRef)
	}
	retestPayload := fmt.Sprintf(`{
		"mode": "retest",
		"server": {
			"id": "mcp_1",
			"userId": "owner",
			"slug": "my-saved",
			"name": "My Saved",
			"remoteUrl": "https://mcp.example.com/mcp",
			"remoteOrigin": "https://mcp.example.com",
			"transport": "streamable-http",
			"authType": "none",
			"enabled": true
		},
		"sent": %s
	}`, string(wire.Sent))
	retestOut, ok, err := handleMcpConnectorRPC("mcp_connector_test", json.RawMessage(retestPayload))
	if !ok || err != nil {
		t.Fatalf("mcp_connector_test retest ok=%v err=%v", ok, err)
	}
	retestJSON, err := json.Marshal(retestOut)
	if err != nil {
		t.Fatalf("marshal retestOut: %v", err)
	}
	var retestWire struct {
		Refusal *struct {
			Status int `json:"status"`
			Body   struct {
				Error string `json:"error"`
			} `json:"body"`
		} `json:"refusal"`
	}
	if err := json.Unmarshal(retestJSON, &retestWire); err != nil {
		t.Fatalf("unmarshal retestOut wire: %v", err)
	}
	if retestWire.Refusal == nil || retestWire.Refusal.Status != 403 || retestWire.Refusal.Body.Error != "community_mcp_vault_blocked" {
		t.Fatalf("expected 403 community_mcp_vault_blocked refusal across JSON boundary, got %s", string(retestJSON))
	}
}

func TestReactorOAuthAdminAndSessionOps(t *testing.T) {
	// read_cookie adminSession mode (expired v1 cookie rejected)
	rcOut, ok, err := handleBrowserRPC("read_cookie", json.RawMessage(`{"token":"v1.1000.aaaaaaaaaaaaaaaa.sig","adminSession":true,"now":2000,"secretLen":32}`))
	if !ok || err != nil {
		t.Fatalf("read_cookie adminSession ok=%v err=%v", ok, err)
	}
	rcRaw, _ := json.Marshal(rcOut)
	if !strings.Contains(string(rcRaw), `"kind":"invalid"`) {
		t.Fatalf("expected invalid expired v1 session, got %s", string(rcRaw))
	}

	// admin_operation classifies GET /admin/api/caller-keys as ownerOnly
	opOut, ok, err := handleAdminRPC("admin_operation", json.RawMessage(`{"method":"GET","path":"/admin/api/caller-keys"}`))
	if !ok || err != nil {
		t.Fatalf("admin_operation ok=%v err=%v", ok, err)
	}
	opRaw, _ := json.Marshal(opOut)
	if !strings.Contains(string(opRaw), `"handler":"caller_keys"`) || !strings.Contains(string(opRaw), `"ownerOnly":true`) {
		t.Fatalf("unexpected admin_operation output: %s", string(opRaw))
	}

	// preview_test_fetch raw op truncates long result body
	prevOut, ok, err := handleAdminRawRPC("preview_test_fetch", json.RawMessage(`{"status":200,"via":"agent:home"}`), `{"results":[{"body":"`+strings.Repeat("z", 40000)+`"}]}`)
	if !ok || err != nil {
		t.Fatalf("preview_test_fetch ok=%v err=%v", ok, err)
	}
	prevRaw, _ := json.Marshal(prevOut)
	if !strings.Contains(string(prevRaw), "truncated in Admin UI preview") {
		t.Fatalf("expected truncated preview, got len=%d", len(prevRaw))
	}

	// complete_sign_in with now=0 and withUpsert=true populates upsert and pinned owner reconcile
	csiOut, ok, err := handleUserRPC("complete_sign_in", json.RawMessage(`{"settings":{"GITHUB_OWNER_ID":"100","SIGNUP_MODE":"open"},"profile":{"id":"100","userId":"gh_100","login":"founder"},"existed":false,"withUpsert":true,"admission":{"admittedVia":"owner"},"now":0}`))
	if !ok || err != nil {
		t.Fatalf("complete_sign_in ok=%v err=%v", ok, err)
	}
	csiRaw, _ := json.Marshal(csiOut)
	if !strings.Contains(string(csiRaw), `"upsert"`) || !strings.Contains(string(csiRaw), `"reconcilePinnedOwnerId":"100"`) {
		t.Fatalf("unexpected complete_sign_in output: %s", string(csiRaw))
	}

	// oauth_authorize with explicit now=0 sets consent.exp = 600000
	challenge := strings.Repeat("a", 43)
	oaPayload := `{"query":"client_id=cli_1&redirect_uri=http%3A%2F%2F127.0.0.1%3A8080%2Fcb&response_type=code&code_challenge=` + challenge + `&code_challenge_method=S256","client":{"clientId":"cli_1","clientName":"CLI","redirectUris":["http://127.0.0.1:8080/cb"]},"origin":"https://hub.example.com","csrf":"0123456789abcdef","now":0}`
	oaOut, ok, err := handleOAuthRPC("oauth_authorize", json.RawMessage(oaPayload))
	if !ok || err != nil {
		t.Fatalf("oauth_authorize ok=%v err=%v", ok, err)
	}
	oaRaw, _ := json.Marshal(oaOut)
	if !strings.Contains(string(oaRaw), `"exp":600000`) {
		t.Fatalf("oauth_authorize now=0 must set exp=600000, got %s", string(oaRaw))
	}
}

func TestReactorOAuthStoreAndTokenSecurityBoundaries(t *testing.T) {
	mustCall := func(handler func(string, json.RawMessage) (any, bool, error), op, payload string) string {
		t.Helper()
		out, ok, err := handler(op, json.RawMessage(payload))
		if !ok || err != nil {
			t.Fatalf("%s failed: ok=%v err=%v", op, ok, err)
		}
		raw, err := json.Marshal(out)
		if err != nil {
			t.Fatalf("marshal %s: %v", op, err)
		}
		return string(raw)
	}

	// 1. oauth_prepare_rotation across JSON with nullable SQLite fields (`used_at: null`, `promotedByOwnerId: ""`)
	rotValid := mustCall(handleOAuthRPC, "oauth_prepare_rotation", `{
		"settings":{"GITHUB_OWNER_ID":"100","SIGNUP_MODE":"open"},
		"clientId":"cli_1","now":1700000000000,"refreshExpiresAt":1700086400000,"expectedRotationCounter":2,
		"row":{"grant_id":"grant_1","kind":"refresh","client_id":"cli_1","client_name":"App","scopes_json":"[\"crawl:read\"]","resource":"https://hub.example.com/mcp","user_id":"gh_200","user_role":"member","used_at":null,"rotation_counter":2,"created_at":1699999900000,"expires_at":1700010000000},
		"rlRow":{"count":1,"reset_at":1700000030000},
		"liveUser":{"userId":"gh_200","role":"owner","admittedVia":"allowlist","githubId":"200","githubLogin":"alice","promotedByOwnerId":"100"}
	}`)
	if !strings.Contains(rotValid, `"proceed":true`) || !strings.Contains(rotValid, `"nextCounter":3`) || !strings.Contains(rotValid, `"userRole":"owner"`) {
		t.Fatalf("oauth_prepare_rotation valid mismatch: %s", rotValid)
	}

	// Replay on refresh_used revokes grant; wrong client on used row refuses WITHOUT endGrantId
	rotReplay := mustCall(handleOAuthRPC, "oauth_prepare_rotation", `{
		"settings":{"GITHUB_OWNER_ID":"100"},
		"clientId":"cli_1","now":1700000000000,"refreshExpiresAt":1700086400000,
		"row":{"grant_id":"grant_1","kind":"refresh_used","client_id":"cli_1","client_name":"App","scopes_json":"[]","resource":"https://hub.example.com/mcp","user_id":"owner","user_role":"owner","used_at":1699999999000,"rotation_counter":2,"created_at":1699999900000,"expires_at":1700010000000}
	}`)
	if !strings.Contains(rotReplay, `"proceed":false`) || !strings.Contains(rotReplay, `"endGrantId":"grant_1"`) || !strings.Contains(rotReplay, `"replayDetected":true`) {
		t.Fatalf("oauth_prepare_rotation replay must revoke grant: %s", rotReplay)
	}
	rotWrongClient := mustCall(handleOAuthRPC, "oauth_prepare_rotation", `{
		"settings":{"GITHUB_OWNER_ID":"100"},
		"clientId":"cli_attacker","now":1700000000000,"refreshExpiresAt":1700086400000,
		"row":{"grant_id":"grant_1","kind":"refresh_used","client_id":"cli_1","client_name":"App","scopes_json":"[]","resource":"https://hub.example.com/mcp","user_id":"owner","user_role":"owner","used_at":1699999999000,"rotation_counter":2,"created_at":1699999900000,"expires_at":1700010000000}
	}`)
	if strings.Contains(rotWrongClient, `"endGrantId"`) || !strings.Contains(rotWrongClient, `"invalid_grant"`) {
		t.Fatalf("wrong client must refuse without revoking victim grant: %s", rotWrongClient)
	}

	// Earlier-generation lineage replay revokes grant; disabled user revokes grant; slow_down refuses cleanly
	rotLinReplay := mustCall(handleOAuthRPC, "oauth_prepare_rotation", `{
		"settings":{"GITHUB_OWNER_ID":"100"},
		"clientId":"cli_1","now":1700000000000,"claimedGrantId":"grant_1","claimedGeneration":1,
		"earlierRow":{"grant_id":"grant_1","kind":"refresh","client_id":"cli_1","client_name":"App","scopes_json":"[]","resource":"https://hub.example.com/mcp","user_id":"owner","user_role":"owner","used_at":null,"rotation_counter":3,"created_at":1699999900000,"expires_at":1700010000000}
	}`)
	if !strings.Contains(rotLinReplay, `"endGrantId":"grant_1"`) || !strings.Contains(rotLinReplay, `"replayDetected":true`) {
		t.Fatalf("lineage replay must revoke grant: %s", rotLinReplay)
	}
	rotDisabled := mustCall(handleOAuthRPC, "oauth_prepare_rotation", `{
		"settings":{"GITHUB_OWNER_ID":"100"},
		"clientId":"cli_1","now":1700000000000,
		"row":{"grant_id":"grant_1","kind":"refresh","client_id":"cli_1","client_name":"App","scopes_json":"[]","resource":"https://hub.example.com/mcp","user_id":"gh_200","user_role":"member","used_at":null,"rotation_counter":1,"created_at":1699999900000,"expires_at":1700010000000},
		"liveUser":null
	}`)
	if !strings.Contains(rotDisabled, `"endGrantId":"grant_1"`) || !strings.Contains(rotDisabled, `"invalid_grant"`) {
		t.Fatalf("missing/disabled live user must revoke grant: %s", rotDisabled)
	}
	rotSlow := mustCall(handleOAuthRPC, "oauth_prepare_rotation", `{
		"settings":{"GITHUB_OWNER_ID":"100"},
		"clientId":"cli_1","now":1700000000000,
		"row":{"grant_id":"grant_1","kind":"refresh","client_id":"cli_1","client_name":"App","scopes_json":"[]","resource":"https://hub.example.com/mcp","user_id":"owner","user_role":"owner","used_at":null,"rotation_counter":1,"created_at":1699999900000,"expires_at":1700010000000},
		"rlRow":{"count":6,"reset_at":1700000020000}
	}`)
	if !strings.Contains(rotSlow, `"slow_down"`) || strings.Contains(rotSlow, `"endGrantId"`) {
		t.Fatalf("rate-limited refresh must return slow_down without revoking grant: %s", rotSlow)
	}

	// 2. Tier-isolated room planners (open vs owner)
	rotRoomOpen := mustCall(handleOAuthRPC, "oauth_rotation_room", `{"phase":"global","quota":{"tier":"open","grants":4,"tokens":12,"codes":4,"globalTokens":100,"globalCodes":50},"grantId":"g1","clientId":"c1","totalOtherRows":100}`)
	if !strings.Contains(rotRoomOpen, `"trimGlobalScope":"open"`) || !strings.Contains(rotRoomOpen, `"trimGlobalLimit":3`) {
		t.Fatalf("open rotation room mismatch: %s", rotRoomOpen)
	}
	pairRoomOpen := mustCall(handleOAuthRPC, "oauth_token_pair_room", `{"phase":"global_after","quota":{"tier":"open","grants":4,"tokens":12,"codes":4,"globalTokens":100,"globalCodes":50},"totalTokens":100}`)
	if !strings.Contains(pairRoomOpen, `"quotaError"`) {
		t.Fatalf("open token pair global_after must refuse: %s", pairRoomOpen)
	}
	codeRoomOwner := mustCall(handleOAuthRPC, "oauth_code_room", `{"quota":{"tier":"owner","grants":64,"tokens":192,"codes":32,"globalTokens":65536,"globalCodes":16384},"totalCodes":16384,"afterOpen":false}`)
	if !strings.Contains(codeRoomOwner, `"evictOpenCode":true`) {
		t.Fatalf("owner code room must evict open codes first: %s", codeRoomOwner)
	}

	// 3. oauth_consume_code normalization & expiry
	codeOK := mustCall(handleOAuthRPC, "oauth_consume_code", `{"row":{"code_hash":"h1","client_id":"c1","client_name":"C","redirect_uri":"http://127.0.0.1:8080/cb","code_challenge":"x","scopes_json":"[\"crawl:read\"]","resource":"https://hub.example.com/mcp","user_id":"","user_role":"","expires_at":2000},"now":1000}`)
	if !strings.Contains(codeOK, `"userId":"owner"`) || !strings.Contains(codeOK, `"userRole":"owner"`) {
		t.Fatalf("oauth_consume_code defaults mismatch: %s", codeOK)
	}
	codeExp := mustCall(handleOAuthRPC, "oauth_consume_code", `{"row":{"code_hash":"h1","client_id":"c1","client_name":"C","redirect_uri":"http://127.0.0.1:8080/cb","code_challenge":"x","scopes_json":"[]","resource":"https://hub.example.com/mcp","user_id":"owner","user_role":"owner","expires_at":1000},"now":1000}`)
	if !strings.Contains(codeExp, `"code":null`) {
		t.Fatalf("expired code must return null: %s", codeExp)
	}

	// 4. oauth_consent: non-GitHub session cannot approve external redirect without owner token
	consentNo := mustCall(handleOAuthRPC, "oauth_consent", `{"origin":"https://hub.example.com","allowed":["app.example.com"],"form":{"csrf":"0123456789abcdef","decision":"approve"},"consent":{"clientId":"c1","clientName":"C","redirectUri":"https://app.example.com/cb","state":"st","codeChallenge":"x","scopes":["crawl:read"],"resource":"https://hub.example.com/mcp","csrf":"0123456789abcdef","exp":9999999},"cookieCsrf":"0123456789abcdef","now":1000,"code":"efc_1","signedIn":true,"withGitHub":false,"hasOwnerTokenAuth":false}`)
	if strings.Contains(consentNo, `"authorized":true`) || !strings.Contains(consentNo, `"recordFailure":true`) {
		t.Fatalf("external non-GitHub session must not authorize: %s", consentNo)
	}

	// 5. github_token_envelope fail-closed & plaintext CRLF rejection
	envFail := mustCall(handleUserRPC, "github_token_envelope", `{"mode":"seal","secret":"aaaaaaaaaaaaaaaaaaaaaaaa","userId":""}`)
	if !strings.Contains(envFail, `"ok":false`) {
		t.Fatalf("seal with empty userId must return ok=false: %s", envFail)
	}
	envVerifyBad := mustCall(handleUserRPC, "github_token_envelope", `{"mode":"verify","plaintext":"gho_abc\r\n"}`)
	if !strings.Contains(envVerifyBad, `"ok":false`) {
		t.Fatalf("verify with CRLF must fail: %s", envVerifyBad)
	}

	// 6. prepare_session_token, format_caller_key, inspect_caller_token, write_user, oauth_lockout_*
	prepJWT := mustCall(handleBrowserRPC, "prepare_session_token", `{"kind":"jwt","userId":"gh_42","role":"member","epoch":1e20,"csrf":"0123456789abcdef","randomJti":"abc","now":1700000000000}`)
	if !strings.Contains(prepJWT, `"epoch":1`) || !strings.Contains(prepJWT, `"jti":"jti_abc"`) {
		t.Fatalf("prepare_session_token overflow epoch must default to 1: %s", prepJWT)
	}
	wUser := mustCall(handleAccountRPC, "write_user", `{"change":{"mutationKind":"admin_role","userId":"gh_2","role":"owner","promotedByOwnerId":"100"},"stored":{"userId":"gh_2","role":"member","sessionEpoch":1},"holders":[]}`)
	if !strings.Contains(wUser, `"syncRole":true`) || !strings.Contains(wUser, `"sessionEpoch":2`) {
		t.Fatalf("write_user role promotion must bump epoch and syncRole: %s", wUser)
	}
	lockRec := mustCall(handleOAuthRPC, "oauth_lockout_record", `{"bucket":"admin:1.2.3.4","now":2000,"windowMs":60000,"maxFailures":5,"existing":{"count":5,"reset_at":1500}}`)
	if !strings.Contains(lockRec, `"kind":"insert_failure"`) {
		t.Fatalf("expired existing lockout row must reset via insert_failure: %s", lockRec)
	}
}
