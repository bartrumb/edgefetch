package mcpfed

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOAuthHelpersAndRenewalPlan(t *testing.T) {
	prm := OAuthPRMCheckResult{
		Valid:                          false,
		RequiresAuthOriginConfirmation: true,
		Error:                          "cross_origin_auth_confirmation_required",
		AuthOrigin:                     "https://auth.example.com",
		ConnectorOrigin:                "https://mcp.example.com",
	}
	fail := prm.FailureMeta()
	if fail == nil || fail.Supported || !fail.RequiresAuthOriginConfirmation || fail.AuthOrigin != "https://auth.example.com" {
		t.Fatalf("unexpected FailureMeta: %+v", fail)
	}
	if (OAuthPRMCheckResult{Valid: true}).FailureMeta() != nil {
		t.Fatal("valid PRM should return nil FailureMeta")
	}

	// 43-char base64url bind cookie (including tampered last char) passes alphabet check; wrong length or char fails.
	validCookie := strings.Repeat("A", 42) + "Z"
	if !IsValidOAuthBindCookie(validCookie) {
		t.Fatal("expected 43-char base64url cookie to be valid")
	}
	if IsValidOAuthBindCookie(strings.Repeat("A", 42)) || IsValidOAuthBindCookie(strings.Repeat("A", 42)+"!") {
		t.Fatal("expected bad length/char cookie to fail")
	}

	// ReadCodeExchange & ReadRenewal handle transport errors (status <= 0).
	_, ref := ReadCodeExchange(TokenAnswer{Status: 0, Body: "connection refused"}, VaultSecretOAuth{}, 1_700_000_000_000)
	if ref == nil || ref.Status != 502 || ref.Error != "token_exchange_failed" || !strings.Contains(ref.Message, "connection refused") {
		t.Fatalf("unexpected code exchange transport refusal: %+v", ref)
	}
	_, prob := ReadRenewal(TokenAnswer{Status: 0, Body: ""}, VaultSecretOAuth{}, 1_700_000_000_000)
	if prob == "" {
		t.Fatal("expected default transport error message on ReadRenewal status 0")
	}

	// PlanOAuthRenewal uses int64 epoch ms cleanly and enforces proactive skew, budget, and hard failure on expired tokens.
	nowMs := int64(1_750_000_000_000)
	expSoon := nowMs + 30_000
	expPast := nowMs - 1_000
	expLater := nowMs + 300_000
	baseOAuth := VaultSecretOAuth{
		AccessToken:   "tok",
		RefreshToken:  "ref",
		TokenEndpoint: "https://mcp.example.com/oauth/token",
		ClientID:      "cid",
		ExpiresAt:     &expLater,
	}
	if p := PlanOAuthRenewal(baseOAuth, "https://mcp.example.com", "hub.example.com", nowMs, nowMs+10_000, nowMs, false); p.Due {
		t.Fatalf("token expiring in 5m should not be due: %+v", p)
	}
	soonOAuth := baseOAuth
	soonOAuth.ExpiresAt = &expSoon
	p := PlanOAuthRenewal(soonOAuth, "https://mcp.example.com", "hub.example.com", nowMs, nowMs+20_000, nowMs, false)
	if !p.Due || p.Request == nil || p.TimeoutMs != MaxOAuthRefreshTimeoutMs {
		t.Fatalf("expected clamped 15s renewal plan: %+v", p)
	}
	pastOAuth := baseOAuth
	pastOAuth.ExpiresAt = &expPast
	pExhausted := PlanOAuthRenewal(pastOAuth, "https://mcp.example.com", "hub.example.com", nowMs, nowMs+20, nowMs, false)
	if !pExhausted.Due || pExhausted.HardFailure == nil || pExhausted.HardFailure.Status != 502 || pExhausted.HardFailure.Error != "oauth_refresh_failed" {
		t.Fatalf("expected 502 hard failure when expired and budget exhausted: %+v", pExhausted)
	}
	if hf := RenewalFailure(pastOAuth, nowMs, true, "forced failed"); hf != nil {
		t.Fatalf("forced renewal failure must not return hardFailure: %+v", hf)
	}
}

func TestReadOAuthStartForm(t *testing.T) {
	// Non-string slug on POST is refused with 400 invalid_slug.
	if _, ref := ReadOAuthStartForm(json.RawMessage(`{"remoteUrl":"https://mcp.example.com/mcp","slug":123}`), false); ref == nil || ref.Status != 400 {
		t.Fatalf("expected 400 for numeric slug, got %+v", ref)
	}
	// GET query strips clientSecret and splits whitespace/comma domains.
	in, ref := ReadOAuthStartForm(json.RawMessage(`{"remoteUrl":"https://mcp.example.com/mcp","domains":"a.com, b.com\tc.com","autoRouteScrape":"true","clientSecret":"leak"}`), true)
	if ref != nil {
		t.Fatalf("unexpected refusal: %+v", ref)
	}
	if in.ClientSecret != "" || !in.AutoRouteScrape || len(in.Domains) != 3 || in.Domains[1] != "b.com" {
		t.Fatalf("unexpected query coercion: %+v", in)
	}
}

func TestRemoteExchangeAndSSEUTF16(t *testing.T) {
	now := int64(1_750_000_000_000)
	tiny := float64(10)
	dl, rem := ExchangeBudget(now, &tiny)
	if dl != now+MinRemoteMCPTimeoutMs || rem != MaxRemoteMCPResponseBytes {
		t.Fatalf("ExchangeBudget clamp failed: dl=%d rem=%d", dl, rem)
	}
	zero := float64(0)
	if dl0, _ := ExchangeBudget(now, &zero); dl0 != now+MinRemoteMCPTimeoutMs {
		t.Fatalf("ExchangeBudget(0) = %d, want %d", dl0, now+MinRemoteMCPTimeoutMs)
	}
	frac := 1250.75
	if dlf, _ := ExchangeBudget(now, &frac); dlf != now+1250 {
		t.Fatalf("ExchangeBudget(1250.75) = %d, want %d", dlf, now+1250)
	}
	rpc := InitializeRPC("2.9.4")
	if id, _ := rpc.GetString("id"); id != "ef-init-1" {
		t.Fatalf("InitializeRPC id = %q, want ef-init-1", id)
	}

	// HTTP step: 307 same-origin redirects, 405 falls back to SSE, 204 fails with no_reply.
	redir := EvaluateServerHTTPStep(ServerHTTPStepInput{
		BaseURL:  "https://mcp.example.com/old",
		Origin:   "https://mcp.example.com",
		SelfHost: "hub.example.com",
		Status:   307,
		Location: "/new",
		HasID:    true,
	})
	if redir.Action != "redirect" || redir.NextURL != "https://mcp.example.com/new" {
		t.Fatalf("unexpected redirect step: %+v", redir)
	}
	fb := EvaluateServerHTTPStep(ServerHTTPStepInput{Status: 405, HasID: true})
	if fb.Action != "fallback_sse" {
		t.Fatalf("expected fallback_sse, got %+v", fb)
	}
	noReply := EvaluateServerHTTPStep(ServerHTTPStepInput{Status: 204, HasID: true})
	if noReply.Action != "fail" || noReply.Problem == nil || noReply.Problem.Error != "remote_mcp_invalid_jsonrpc" {
		t.Fatalf("expected remote_mcp_invalid_jsonrpc failure on 204, got %+v", noReply)
	}

	// Non-ASCII surrogate pair emoji in SSE comment: UTF-16 code units = 2 (not 4 UTF-8 bytes!).
	stream := ": 😀\nevent: endpoint\ndata: /msg\n\ndata: partial"
	addr, found, consumed := SSEEndpointStream(stream, false)
	if !found || addr != "/msg" {
		t.Fatalf("SSEEndpointStream = (%q, %v), want (/msg, true)", addr, found)
	}
	wantUTF16 := utf16Len(": 😀\nevent: endpoint\ndata: /msg\n\n")
	if consumed != wantUTF16 {
		t.Fatalf("consumed UTF-16 = %d, want %d", consumed, wantUTF16)
	}

	// SSE GET headers omit content-type and set accept: text/event-stream.
	hdrs, ok, _ := BuildPinnedOutboundHeaders(nil, "https://mcp.example.com", "", true)
	if !ok {
		t.Fatal("expected sse headers ok")
	}
	if _, hasCT := hdrs.Get("content-type"); hasCT {
		t.Fatal("SSE GET headers must not include content-type")
	}
	if acc, _ := hdrs.GetString("accept"); acc != "text/event-stream" {
		t.Fatalf("SSE accept = %q, want text/event-stream", acc)
	}
}

func TestVaultStoreAndConnectorHelpers(t *testing.T) {
	uid, needle, ok := LookupServerKey(" ", "My-Slug")
	if !ok || uid != "owner" || needle != "my-slug" {
		t.Fatalf("LookupServerKey = (%q, %q, %v)", uid, needle, ok)
	}
	if _, _, ok := LookupServerKey("owner", "bad__slug"); ok {
		t.Fatal("LookupServerKey must reject __")
	}

	rows := NormalizeStoredRows([]RawStoredMCPServerRow{{
		ID: "mcp_1", UserID: "owner", Slug: "demo", Name: "Demo",
		RemoteURL: "https://mcp.example.com/mcp", RemoteOrigin: "https://mcp.example.com",
		Transport: "unknown", AuthType: "invalid", SecretVersion: float64(0),
		AuthSummaryJSON: "not-json", DomainsJSON: `["a.com", 42]`,
		Enabled: float64(1), CreatedAt: float64(1_750_000_000_000), UpdatedAt: float64(1_750_000_000_123),
	}})
	if len(rows) != 1 || rows[0].Transport != "streamable-http" || rows[0].AuthType != "headers" ||
		*rows[0].SecretVersion != 1 || rows[0].AuthSummary.MaskedBadge != "Configured" ||
		len(rows[0].Domains) != 1 || rows[0].CreatedAt != 1_750_000_000_000 {
		t.Fatalf("unexpected normalized row: %+v", rows)
	}

	badUpsert := PrepareUpsertRow(json.RawMessage(`{"userId":"owner","slug":"bad__slug"}`))
	if badUpsert.OK || !strings.Contains(badUpsert.Error, "Invalid MCP connector slug") {
		t.Fatalf("expected Invalid MCP connector slug error, got %+v", badUpsert)
	}
	goodUpsert := PrepareUpsertRow(json.RawMessage(`{"userId":"","slug":"Demo","secretVersion":2,"cachedTools":[],"toolCount":3}`))
	if !goodUpsert.OK || goodUpsert.UserID != "owner" || goodUpsert.CleanSlug != "demo" || goodUpsert.EvictOffset != MaxServersPerUser-1 || goodUpsert.SafeToolCount != 3 {
		t.Fatalf("unexpected PrepareUpsertRow: %+v", goodUpsert)
	}

	putState := PreparePutOAuthState(" ", []string{"example.com"}, 1_750_000_600_000)
	if putState.UserID != "owner" || putState.EvictBefore != 1_750_000_000_000 || putState.EvictOffset != MaxPendingSignInsPerUser-1 {
		t.Fatalf("unexpected PreparePutOAuthState: %+v", putState)
	}
	expired := NormalizeOAuthStateRow(json.RawMessage(`{"state_hash":"h","expires_at":1000}`), 1000)
	if expired != nil {
		t.Fatalf("expired OAuth state must return nil: %+v", expired)
	}

	// GateServerSecret + ResolveVirtualRESTCredential
	gateNone := GateServerSecret(StoredMCPServerRow{RemoteOrigin: "https://mcp.example.com", AuthType: "none"})
	if !gateNone.OK || gateNone.NeedsUnseal || gateNone.Secret == nil || gateNone.Secret.Kind != "none" {
		t.Fatalf("unexpected none gate: %+v", gateNone)
	}
	cred, ref := ResolveVirtualRESTCredential(nil, "sk-test", "strava")
	if ref != nil || cred == nil || cred.APIKey != "sk-test" || cred.Prefix != "Bearer " {
		t.Fatalf("unexpected fallback credential: cred=%+v ref=%+v", cred, ref)
	}
	_, refMissing := ResolveVirtualRESTCredential(nil, "", "strava")
	if refMissing == nil || refMissing.Status != 401 || refMissing.Error != "mcp_oauth_required" {
		t.Fatalf("expected 401 mcp_oauth_required, got %+v", refMissing)
	}

	// Query.Plan VerifyRef and concurrency limit
	q := Query{Action: actionListTools, Server: "other", Refresh: true}
	row := StoredMCPServerRow{ID: "mcp_1", UserID: "owner", Slug: "demo", RemoteURL: "https://mcp.example.com/mcp", RemoteOrigin: "https://mcp.example.com", Enabled: true}
	if plan := q.Plan(row, ServerAccess{CallerID: "owner", VerifyRef: true}); plan.Reply == nil || plan.Reply.Status != 404 {
		t.Fatalf("VerifyRef mismatch must return 404: %+v", plan.Reply)
	}
	qMatch := Query{Action: actionListTools, Server: "demo", Refresh: true}
	if plan := qMatch.Plan(row, ServerAccess{CallerID: "owner", ActiveCalls: MaxConcurrentCallsPerUser}); plan.Reply == nil || plan.Reply.Status != 429 {
		t.Fatalf("concurrency limit must return 429: %+v", plan.Reply)
	}
}

func TestAccessPolicyAndHubSecretsHelpers(t *testing.T) {
	// SharesAdminView: owner gets non-nil empty [] for allShares; member omits allShares.
	ownerView := SharesAdminView("owner", "owner", nil, nil)
	rawOwner, _ := json.Marshal(ownerView)
	if !strings.Contains(string(rawOwner), `"allShares":[]`) {
		t.Fatalf("owner SharesAdminView must serialize empty allShares array: %s", rawOwner)
	}
	memberView := SharesAdminView("gh_1", "member", nil, []MCPServerShare{{OwnerUserID: "owner", Slug: "s", Subject: "*"}})
	rawMember, _ := json.Marshal(memberView)
	if strings.Contains(string(rawMember), `"allShares"`) {
		t.Fatalf("member SharesAdminView must omit allShares: %s", rawMember)
	}

	// SelectCallableServers: own server wins over shared server with same slug.
	sel := SelectCallableServers(
		[]OwnServerMeta{{Index: 0, ID: "1", UserID: "gh_1", Slug: "maps"}},
		[]SharedServerCandidateMeta{
			{Index: 0, Ref: SharedServerRef{OwnerUserID: "owner", Slug: "maps", Ref: "owner/maps"}, HasRow: true, UserID: "owner", Slug: "maps"},
			{Index: 1, Ref: SharedServerRef{OwnerUserID: "owner", Slug: "docs", Ref: "owner/docs"}, HasRow: true, UserID: "owner", Slug: "docs"},
		},
	)
	if len(sel.OwnIndices) != 1 || len(sel.SharedIndices) != 1 || sel.SharedIndices[0] != 1 || len(sel.RefEntries) != 2 {
		t.Fatalf("unexpected SelectCallableServers: %+v", sel)
	}

	// CleanHubSecretFingerprint accepts 64-char SHA-256 hex and truncates to 8 lowercase hex chars.
	fullHex := strings.Repeat("ABCDEF01", 8)
	fp, ok := CleanHubSecretFingerprint(fullHex)
	if !ok || fp != "abcdef01" {
		t.Fatalf("CleanHubSecretFingerprint(64-hex) = (%q, %v), want (abcdef01, true)", fp, ok)
	}
	if _, err := ValidateHubSecretDelete("short", "SERPER_API_KEY"); err == nil || err.Status != 503 {
		t.Fatalf("ValidateHubSecretDelete with short key must return 503, got %+v", err)
	}
}
