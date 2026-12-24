package hubrules

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func b64JSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func TestParseAdminSessionToken(t *testing.T) {
	now := int64(1_700_000_000_000)
	csrf := "0123456789abcdef01234567"

	// Valid v1 HMAC cookie
	plan := PrepareAdminCookie(now, SessionTTLMs, csrf)
	parsed := ParseAdminSessionToken(plan.Signed+".sigvalue", now+1000, 32)
	if parsed.Kind != "v1_hmac" || parsed.Principal == nil || parsed.Principal.UserID != TokenOwner || parsed.Principal.CSRF != csrf {
		t.Fatalf("valid v1 cookie failed: %+v", parsed)
	}
	// Expired v1 cookie
	if got := ParseAdminSessionToken(plan.Signed+".sigvalue", plan.ExpiresAt, 32); got.Kind != "invalid" {
		t.Fatalf("expired v1 cookie must be invalid, got %+v", got)
	}
	// Short CSRF
	if got := ParseAdminSessionToken("v1.9999999999999.short.sig", now, 32); got.Kind != "invalid" {
		t.Fatalf("short csrf must be invalid, got %+v", got)
	}

	// Valid HS256 JWT
	hdr := b64JSON(t, map[string]any{"alg": "HS256", "typ": "JWT"})
	expSec := (now + 60_000) / 1000
	makeJWT := func(claims map[string]any) string {
		return hdr + "." + b64JSON(t, claims) + ".sig"
	}
	validClaims := map[string]any{
		"iss": SessionJWTIssuer, "aud": SessionJWTAudience,
		"sub": "gh_42", "jti": "jti_abc", "csrf": csrf,
		"role": "member", "ep": 3, "exp": expSec, "auth": "github", "login": "alice",
	}
	jwtParsed := ParseAdminSessionToken(makeJWT(validClaims), now, 32)
	if jwtParsed.Kind != "jwt" || jwtParsed.Principal == nil || jwtParsed.Principal.Epoch != 3 || jwtParsed.Principal.UserID != "gh_42" || jwtParsed.Principal.GitHubLogin != "alice" {
		t.Fatalf("valid JWT failed: %+v", jwtParsed)
	}

	// Array audience + omitted ep defaults to 1
	arrClaims := map[string]any{
		"iss": SessionJWTIssuer, "aud": []string{"other", SessionJWTAudience},
		"sub": "gh_7", "jti": "jti_1", "csrf": csrf, "role": "owner", "exp": expSec,
	}
	arrParsed := ParseAdminSessionToken(makeJWT(arrClaims), now, 32)
	if arrParsed.Kind != "jwt" || arrParsed.Principal == nil || arrParsed.Principal.Epoch != 1 || arrParsed.Principal.Role != "owner" {
		t.Fatalf("array aud + missing ep failed: %+v", arrParsed)
	}

	// Negative JWT cases: alg=none, wrong iss/aud, float ep, string ep, expired exp, short secret
	noneJWT := b64JSON(t, map[string]any{"alg": "none"}) + "." + b64JSON(t, validClaims) + ".sig"
	if got := ParseAdminSessionToken(noneJWT, now, 32); got.Kind != "invalid" {
		t.Fatalf("alg=none must fail: %+v", got)
	}
	for name, mutate := range map[string]func(map[string]any){
		"wrong_iss": func(m map[string]any) { m["iss"] = "https://evil.example" },
		"wrong_aud": func(m map[string]any) { m["aud"] = "urn:other" },
		"float_ep":  func(m map[string]any) { m["ep"] = 1.5 },
		"string_ep": func(m map[string]any) { m["ep"] = "1" },
		"expired":   func(m map[string]any) { m["exp"] = now / 1000 },
		"bad_role":  func(m map[string]any) { m["role"] = "superadmin" },
	} {
		cl := map[string]any{}
		for k, v := range validClaims {
			cl[k] = v
		}
		mutate(cl)
		if got := ParseAdminSessionToken(makeJWT(cl), now, 32); got.Kind != "invalid" {
			t.Errorf("%s must fail: %+v", name, got)
		}
	}
	if got := ParseAdminSessionToken(makeJWT(validClaims), now, 15); got.Kind != "invalid" {
		t.Fatalf("short secret (<16) must fail: %+v", got)
	}
}

func TestOriginsAndFormatCookie(t *testing.T) {
	if got := EffectiveOrigin("http://127.0.0.1:8787", "https://hub.example.com/extra"); got != "https://hub.example.com" {
		t.Fatalf("EffectiveOrigin public = %q", got)
	}
	if got := EffectiveOrigin("https://self.example.com:8443/x", "not-a-url"); got != "https://self.example.com:8443" {
		t.Fatalf("EffectiveOrigin fallback = %q", got)
	}
	trusted, cors := OAuthBrowserOrigin("vscode-webview://abc-123", "https://hub.example.com", nil)
	if !trusted || cors["access-control-allow-origin"] != "vscode-webview://abc-123" || cors["vary"] != "Origin" {
		t.Fatalf("vscode-webview origin failed: trusted=%v cors=%+v", trusted, cors)
	}
	trusted, cors = OAuthBrowserOrigin("https://evil.example.com", "https://hub.example.com", nil)
	if trusted || len(cors) != 0 {
		t.Fatalf("untrusted origin must have no CORS: trusted=%v cors=%+v", trusted, cors)
	}
	if got := FormatCookie("__Host-ef_admin_session", "tok", 3600, "", "", true); got != "__Host-ef_admin_session=tok; HttpOnly; SameSite=Lax; Path=/; Max-Age=3600; Secure" {
		t.Fatalf("FormatCookie secure = %q", got)
	}
	if got := FormatCookie("ef_admin_session", "", 0, "/", "Strict", false); got != "ef_admin_session=; HttpOnly; SameSite=Strict; Path=/; Max-Age=0" {
		t.Fatalf("FormatCookie insecure = %q", got)
	}
}

func TestCallerKeysFormattingInspectionAndLimits(t *testing.T) {
	pool := append([]byte{248, 249, 255}, bytes.Repeat([]byte{0, 26, 52}, 10)...)
	secret := bytes.Repeat([]byte{0x42}, 32)
	id, prefix, key, ok := FormatCallerKey(pool, secret)
	if !ok || len(id) != 10 || len(prefix) != 12 || CallerKeyPrefix(key) != prefix {
		t.Fatalf("FormatCallerKey failed: ok=%v id=%q prefix=%q key=%q", ok, id, prefix, key)
	}
	if _, _, _, ok := FormatCallerKey(bytes.Repeat([]byte{250}, 40), secret); ok {
		t.Fatal("all >=248 rejection bytes must return ok=false")
	}

	s0, s1, s2 := strings.Repeat("a", 24), strings.Repeat("b", 24), strings.Repeat("c", 24)
	insp := InspectCallerToken("POST", "/mcp", "Bearer "+s1, "", "https://hub.example.com", "", []string{s0, s1, s2})
	if insp.Match != 1 || !insp.PreviousUsed || insp.LegacyKind != "caller_token_previous" || insp.Principal != "owner_token_previous" {
		t.Fatalf("InspectCallerToken previous mismatch: %+v", insp)
	}
	if !strings.Contains(insp.WWWAuthenticate, `resource_metadata="https://hub.example.com/.well-known/oauth-protected-resource"`) {
		t.Fatalf("unexpected WWWAuthenticate: %q", insp.WWWAuthenticate)
	}
	keyInsp := InspectCallerToken("GET", "/v1/scrape", "Bearer "+key, "", "https://hub.example.com", "admin-read", []string{s0})
	if keyInsp.KeyPrefix != prefix || keyInsp.KeyScope != "admin-read" || !strings.Contains(keyInsp.ScopeDeniedAuthenticate, "admin-read") {
		t.Fatalf("InspectCallerToken key scope override failed: %+v", keyInsp)
	}

	keys := []CallerKeySummaryInfo{{ID: "k1", Name: "CI", Prefix: "ABCDEFGHIJKL", RevokedAt: nil}}
	plan := PlanCallerKeyChange("caller_key_rename", "k1", "owner", keys, fieldsOf(t, `{"name":"CI v2"}`))
	if plan.Refusal != nil || plan.Action != "rename" || plan.Audit["from"] != "CI" || plan.Audit["to"] != "CI v2" {
		t.Fatalf("PlanCallerKeyChange rename failed: %+v", plan)
	}
	missing := PlanCallerKeyChange("caller_key_revoke", "nope", "owner", keys, nil)
	if missing.Refusal == nil || missing.Refusal.Status != 404 || missing.Refusal.Error != "caller_key_not_found" {
		t.Fatalf("PlanCallerKeyChange revoke missing failed: %+v", missing)
	}

	for raw, want := range map[any]int{0: 100, "0": 100, "-5": 1, -5: 1, "999": 500, "1e20": 500, "25": 25, "bad": 100, nil: 100} {
		got := ReadInfoQuery("caller_key_events", "owner", false, nil, raw)
		if !got.OK || got.Limit != want {
			t.Errorf("caller_key_events(%#v) = %+v, want limit %d", raw, got, want)
		}
	}
}

func TestClassifyAdminRoute(t *testing.T) {
	cases := []struct {
		method, path string
		handler      string
		mutating     bool
		ownerOnly    bool
		auditSpan    bool
		bearer       bool
	}{
		{"GET", "/admin/api/state", "state", false, false, false, false},
		{"GET", "/admin/api/caller-keys", "caller_keys", false, true, false, false},
		{"GET", "/admin/mcp/oauth/callback", "mcp_oauth_callback", false, false, false, false},
		{"POST", "/admin/api/mcp/probe", "mcp_probe", true, false, false, false},
		{"POST", "/admin/api/mcp/connect", "mcp_connect", true, false, false, false},
		{"POST", "/admin/api/grants/revoke", "grant_revoke", true, false, true, false},
		{"POST", "/admin/api/tracker-list/refresh", "tracker_refresh", true, true, true, true},
		{"PUT", "/admin/api/tracker-list/refresh", "tracker_refresh", true, true, true, false},
		{"POST", "/admin/api/unknown", "", true, true, true, false},
	}
	for _, tc := range cases {
		got := ClassifyAdminRoute(tc.method, tc.path)
		if got.Handler != tc.handler || got.Mutating != tc.mutating || got.OwnerOnly != tc.ownerOnly || got.AuditSpan != tc.auditSpan || got.AllowsOwnerBearer != tc.bearer {
			t.Errorf("%s %s = %+v, want handler=%q mutating=%v ownerOnly=%v auditSpan=%v bearer=%v",
				tc.method, tc.path, got, tc.handler, tc.mutating, tc.ownerOnly, tc.auditSpan, tc.bearer)
		}
	}
}

func TestOAuthStorePlannersAndLockouts(t *testing.T) {
	now := int64(1_700_000_000_000)
	s := Settings{GitHubOwnerID: "100", SignupMode: "open"}
	openQuota := s.QuotaFor("gh_999", &User{UserID: "gh_999", Role: "member", AdmittedVia: "open"})

	// Rotation room checks +3 grant-row math and tier cap
	if r := PlanRefreshRotationRoom(RotationRoomInput{Phase: "user_check", Quota: openQuota, GrantID: "g1", ClientID: "c1", OtherUserRows: openQuota.Tokens - 2, OtherUserGrants: 1}); r.Refusal == nil || r.Refusal.Error != "user_quota_exceeded" {
		t.Fatalf("expected user_quota_exceeded on +3 overflow, got %+v", r)
	}
	if r := PlanRefreshRotationRoom(RotationRoomInput{Phase: "global", Quota: openQuota, TotalOtherRows: openQuota.GlobalTokens}); r.TrimGlobalScope != "open" || r.TrimGlobalLimit != 3 {
		t.Fatalf("expected open scope global trim 3, got %+v", r)
	}
	if r := PlanRefreshRotationRoom(RotationRoomInput{Phase: "global_after", Quota: openQuota, GrantID: "g1", ClientID: "c1", TotalOtherRows: openQuota.GlobalTokens}); r.Refusal == nil || r.Refusal.Error != "user_quota_exceeded" {
		t.Fatalf("non-owner global_after overflow must refuse, got %+v", r)
	}

	// Lockout check and record bounds
	if got := CheckAuthLockoutRow(false, 5, now+12_345, now, 5); got.Allowed || got.RetryAfterSec != 13 {
		t.Fatalf("locked row mismatch: %+v", got)
	}
	if got := CheckAuthLockoutRow(true, 0, now-1, now, 1); !got.Allowed || !got.Prune {
		t.Fatalf("expired revocation must allow+prune: %+v", got)
	}
	revPlan := PlanAuthFailureRecord("revoked_admin:abc", now, 60_000, 1, nil)
	if revPlan.Kind != "revocation" || revPlan.RevocationOffset != MaxAdminRevocations-1 || revPlan.Decision.Allowed {
		t.Fatalf("revocation plan mismatch: %+v", revPlan)
	}
	failPlan := PlanAuthFailureRecord("admin:1.2.3.4", now, 60_000, 5, nil)
	if failPlan.Kind != "insert_failure" || failPlan.FailureOffset != MaxAuthFailureBuckets-1 || !failPlan.Decision.Allowed {
		t.Fatalf("failure insert plan mismatch: %+v", failPlan)
	}

	// DemoteUnapprovedOwners
	demoted := DemoteUnapprovedOwners("100", []User{
		{UserID: "gh_100", GitHubID: "100", Role: "owner", SessionEpoch: 1},
		{UserID: "gh_200", GitHubID: "200", Role: "owner", PromotedBy: "100", SessionEpoch: 2},
		{UserID: "gh_300", GitHubID: "300", Role: "owner", PromotedBy: "999", SessionEpoch: 2},
	})
	if len(demoted) != 1 || demoted[0].UserID != "gh_300" || demoted[0].Role != "member" || demoted[0].SessionEpoch != 3 || demoted[0].PromotedBy != "" {
		t.Fatalf("DemoteUnapprovedOwners mismatch: %+v", demoted)
	}
}

func TestAdminFormsPreviewAndOps(t *testing.T) {
	if got := LenientFormValue("bad=%ZZ&token=my+secret%21&other=1", "token"); got != "my secret!" {
		t.Fatalf("LenientFormValue = %q", got)
	}
	body := `{"results":[{"body":"` + strings.Repeat("x", AdminPreviewChars+50) + `"}]}`
	prev := FetchPreview(200, "agent:home", []byte(body))
	results := prev["reply"].(map[string]any)["results"].([]any)
	txt := results[0].(map[string]any)["body"].(string)
	if !strings.HasSuffix(txt, "\n... [truncated in Admin UI preview]") || !strings.HasPrefix(txt, strings.Repeat("x", 100)) {
		t.Fatalf("FetchPreview did not truncate properly: len=%d", len(txt))
	}
	if got := ReadTelemetryToggle(false, nil); got.Refusal == nil || got.Refusal.Status != 501 {
		t.Fatalf("unavailable telemetry toggle must return 501: %+v", got)
	}
	if got := ReadTelemetryToggle(true, fieldsOf(t, `{"enabled":"true"}`)); got.Refusal == nil || got.Refusal.Error != "invalid_enabled_flag" {
		t.Fatalf("string enabled must be refused: %+v", got)
	}
	if got := ReadGrantRevoke(fieldsOf(t, `{"grantId":"g_1"}`), "gh_7", "member"); got.Refusal != nil || got.ScopeUserID != "gh_7" {
		t.Fatalf("member grant revoke scope mismatch: %+v", got)
	}
	if got := ReadGrantRevoke(fieldsOf(t, `{"grantId":"g_1"}`), "owner", "owner"); got.Refusal != nil || got.ScopeUserID != "" {
		t.Fatalf("owner grant revoke scope mismatch: %+v", got)
	}
	if got := LenientFormValue("?token=abc%2Bdef%ZZ", "token"); got != "abc+def%ZZ" {
		t.Fatalf("LenientFormValue malformed percent = %q, want %q", got, "abc+def%ZZ")
	}
}

func TestPrepareRefreshRotationAndActiveHint(t *testing.T) {
	now := int64(1_700_000_000_000)
	s := Settings{GitHubOwnerID: "100", SignupMode: "open"}
	row := &StoredRefreshRow{
		GrantID:         "grant_abc",
		Kind:            "refresh",
		ClientID:        "cli_1",
		ClientName:      "Test Client",
		ScopesJSON:      `["crawl:read"]`,
		Resource:        "https://hub.example.com/mcp",
		UserID:          "gh_200",
		UserRole:        "member",
		RotationCounter: 2,
		CreatedAt:       now - 10_000,
		ExpiresAt:       now + 60_000,
	}
	live := &User{UserID: "gh_200", Role: "owner", AdmittedVia: "allowlist"}

	// Active hint checks
	if got := CheckActiveRefreshWithGrace(row, nil, false, now+60_000, 0, 0); got != nil {
		t.Fatalf("expired active refresh must be nil: %+v", got)
	}
	hint := CheckActiveRefreshWithGrace(row, nil, false, now, MaxRotations, now+30_000)
	if hint == nil || !hint.Limited || hint.GrantID != "grant_abc" || hint.UserID != "gh_200" {
		t.Fatalf("rate-limited active hint mismatch: %+v", hint)
	}

	// Valid rotation upgrades role from live user and increments counter/rate-limit window
	expCtr := int64(2)
	plan := PrepareRefreshRotation(PrepareRotationInput{
		Settings:                s,
		ClientID:                "cli_1",
		NowMs:                   now,
		RefreshExpiresAt:        now + RefreshTokenTTLMs,
		ExpectedRotationCounter: &expCtr,
		Row:                     row,
		RLRow:                   &RefreshRateWindow{Count: 2, ResetAt: now + 30_000},
		LiveUser:                live,
	})
	if !plan.Proceed || plan.UserRole != "owner" || plan.NextCounter != 3 || plan.NextRLCount != 3 || plan.Result == nil || !plan.Result.OK {
		t.Fatalf("valid PrepareRefreshRotation failed: %+v", plan)
	}

	// Legacy grant upgrade resets counter to 1
	upg := PrepareRefreshRotation(PrepareRotationInput{
		Settings:             s,
		ClientID:             "cli_1",
		NowMs:                now,
		RefreshExpiresAt:     now + RefreshTokenTTLMs,
		UpgradeLegacyGrantID: "grant_new123",
		Row:                  row,
		LiveUser:             live,
	})
	if !upg.Proceed || !upg.MigratedGrant || upg.EffectiveGrantID != "grant_new123" || upg.NextCounter != 1 {
		t.Fatalf("legacy upgrade plan mismatch: %+v", upg)
	}

	// Replay on used row revokes grant
	usedAt := now - 1000
	usedRow := *row
	usedRow.Kind = "refresh_used"
	usedRow.UsedAt = &usedAt
	replay := PrepareRefreshRotation(PrepareRotationInput{Settings: s, ClientID: "cli_1", NowMs: now, Row: &usedRow, LiveUser: live})
	if replay.Proceed || replay.EndGrantID != "grant_abc" || replay.Refusal == nil || !replay.Refusal.ReplayDetected {
		t.Fatalf("used-row replay must revoke grant: %+v", replay)
	}

	// Earlier generation lineage replay revokes grant
	gen := int64(1)
	linReplay := PrepareRefreshRotation(PrepareRotationInput{
		Settings:          s,
		ClientID:          "cli_1",
		NowMs:             now,
		ClaimedGrantID:    "grant_abc",
		ClaimedGeneration: &gen,
		EarlierRow:        row,
	})
	if linReplay.Proceed || linReplay.EndGrantID != "grant_abc" || linReplay.Refusal == nil || !linReplay.Refusal.ReplayDetected {
		t.Fatalf("earlier-gen lineage replay must revoke grant: %+v", linReplay)
	}

	// Wrong client refuses without ending grant
	wrongCli := PrepareRefreshRotation(PrepareRotationInput{Settings: s, ClientID: "cli_other", NowMs: now, Row: &usedRow})
	if wrongCli.Proceed || wrongCli.EndGrantID != "" || wrongCli.Refusal == nil || wrongCli.Refusal.Error != "invalid_grant" {
		t.Fatalf("wrong client must refuse without revoking: %+v", wrongCli)
	}

	// Disabled non-owner user revokes grant
	disabled := &User{UserID: "gh_200", Role: "member", Disabled: true}
	disPlan := PrepareRefreshRotation(PrepareRotationInput{Settings: s, ClientID: "cli_1", NowMs: now, Row: row, LiveUser: disabled})
	if disPlan.Proceed || disPlan.EndGrantID != "grant_abc" || disPlan.Refusal == nil || disPlan.Refusal.Error != "invalid_grant" {
		t.Fatalf("disabled live user must revoke grant: %+v", disPlan)
	}

	// Expected rotation counter mismatch refuses
	wrongCtr := int64(9)
	ctrPlan := PrepareRefreshRotation(PrepareRotationInput{Settings: s, ClientID: "cli_1", NowMs: now, ExpectedRotationCounter: &wrongCtr, Row: row, LiveUser: live})
	if ctrPlan.Proceed || ctrPlan.Refusal == nil || ctrPlan.Refusal.Error != "invalid_grant" {
		t.Fatalf("counter mismatch must refuse: %+v", ctrPlan)
	}

	// Slow-down rate limit
	rlPlan := PrepareRefreshRotation(PrepareRotationInput{
		Settings: s, ClientID: "cli_1", NowMs: now, Row: row,
		RLRow: &RefreshRateWindow{Count: MaxRotations, ResetAt: now + 15_000},
	})
	if rlPlan.Proceed || rlPlan.Refusal == nil || rlPlan.Refusal.Error != "slow_down" || rlPlan.Refusal.RetryAfterSec != 15 {
		t.Fatalf("slow_down plan mismatch: %+v", rlPlan)
	}
}

func TestTokenPairAuthCodeAndLockoutBranches(t *testing.T) {
	now := int64(1_700_000_000_000)
	s := Settings{GitHubOwnerID: "100", SignupMode: "open"}
	openUser := &User{UserID: "gh_999", Role: "member", AdmittedVia: "open"}
	ownerUser := &User{UserID: "gh_100", GitHubID: "100", Role: "owner", AdmittedVia: "owner"}

	pair := PrepareTokenPair(PrepareTokenPairInput{Settings: s, UserID: "", UserRole: "", Scopes: nil})
	if pair.UserID != TokenOwner || pair.UserRole != "owner" || pair.ScopesJSON != "[]" || pair.UserGrantOffset != pair.Quota.Grants-1 || pair.UserTokenOffset != pair.Quota.Tokens-2 {
		t.Fatalf("PrepareTokenPair defaults mismatch: %+v", pair)
	}
	openQ := s.QuotaFor(openUser.UserID, openUser)
	ownerQ := s.QuotaFor(ownerUser.UserID, ownerUser)
	if r := PlanTokenPairRoom(TokenPairRoomInput{Phase: "user", Quota: openQ, CurUserTokens: openQ.Tokens - 1}); r.TrimUserUsed != 1 {
		t.Fatalf("PlanTokenPairRoom user trim mismatch: %+v", r)
	}
	if r := PlanTokenPairRoom(TokenPairRoomInput{Phase: "global", Quota: openQ, TotalTokens: openQ.GlobalTokens}); r.TrimGlobalScope != "open" || r.TrimGlobalLimit != 2 {
		t.Fatalf("PlanTokenPairRoom global open trim mismatch: %+v", r)
	}
	if r := PlanTokenPairRoom(TokenPairRoomInput{Phase: "global_after", Quota: openQ, TotalTokens: openQ.GlobalTokens}); r.QuotaError == "" {
		t.Fatalf("PlanTokenPairRoom global_after non-owner must error: %+v", r)
	}
	if r := PlanTokenPairRoom(TokenPairRoomInput{Phase: "global_after", Quota: ownerQ, TotalTokens: ownerQ.GlobalTokens}); !r.EvictOwnerOldestGrant {
		t.Fatalf("PlanTokenPairRoom global_after owner must evict oldest grant: %+v", r)
	}

	codePlan := PrepareAuthCode(PrepareCodeInput{Settings: s, UserID: "gh_999", UserRole: "member", Scopes: []string{"mcp:call"}, ExpiresAt: now + CodeTTLMs, User: openUser})
	if codePlan.PruneExpiresAt != now || codePlan.PerUserOffset != openQ.Codes-1 || codePlan.GlobalCap != openQ.GlobalCodes {
		t.Fatalf("PrepareAuthCode mismatch: %+v", codePlan)
	}
	if r := PlanAuthCodeRoom(CodeRoomInput{Quota: openQ, TotalCodes: openQ.GlobalCodes}); r.QuotaError == "" {
		t.Fatalf("non-owner global code cap must error: %+v", r)
	}
	if r := PlanAuthCodeRoom(CodeRoomInput{Quota: ownerQ, TotalCodes: ownerQ.GlobalCodes, AfterOpen: false}); !r.EvictOpenCode {
		t.Fatalf("owner global code cap first tries open eviction: %+v", r)
	}
	if r := PlanAuthCodeRoom(CodeRoomInput{Quota: ownerQ, TotalCodes: ownerQ.GlobalCodes, AfterOpen: true}); !r.EvictOwnerCode {
		t.Fatalf("owner global code cap after open evicts owner code: %+v", r)
	}

	if got := ConsumeAuthCode(&StoredCodeRow{CodeHash: "h1", ExpiresAt: now}, now); got != nil {
		t.Fatalf("expired code must return nil: %+v", got)
	}
	consumed := ConsumeAuthCode(&StoredCodeRow{
		CodeHash: "h1", ClientID: "c1", RedirectURI: "http://127.0.0.1:9999/cb",
		ScopesJSON: `["crawl:read","mcp:call"]`, Resource: "https://hub.example.com/mcp", ExpiresAt: now + 5000,
	}, now)
	if consumed == nil || consumed.UserID != TokenOwner || consumed.UserRole != "owner" || len(consumed.Scopes) != 2 {
		t.Fatalf("ConsumeAuthCode mismatch: %+v", consumed)
	}

	// PlanAuthFailureRecord increment, locked, and expired-reset branches
	if p := PlanAuthFailureRecord("admin:1.2.3.4", now, 60_000, 5, &LockoutRow{Count: 2, ResetAt: now + 30_000}); p.Kind != "increment_failure" || !p.Decision.Allowed {
		t.Fatalf("expected increment_failure: %+v", p)
	}
	if p := PlanAuthFailureRecord("admin:1.2.3.4", now, 60_000, 5, &LockoutRow{Count: 5, ResetAt: now + 30_000}); p.Kind != "locked" || p.Decision.Allowed || p.Decision.RetryAfterSec != 30 {
		t.Fatalf("expected locked: %+v", p)
	}
	if p := PlanAuthFailureRecord("admin:1.2.3.4", now, 60_000, 5, &LockoutRow{Count: 9, ResetAt: now - 1}); p.Kind != "insert_failure" || !p.Decision.Allowed {
		t.Fatalf("expired row must reset via insert_failure: %+v", p)
	}
}

func TestAuthorizeViewConsentAdminLoginLogoutAndGitHubFlows(t *testing.T) {
	origin := "https://hub.example.com"
	cli := &Client{ClientID: "cli_1", ClientName: "CLI", RedirectURIs: []string{"http://127.0.0.1:8080/cb", "https://app.example.com/cb"}}
	allowed := []string{"app.example.com"}
	challenge := strings.Repeat("a", 43)
	zero := int64(0)

	// AuthorizeView with now=0 must set Exp = ConsentTTLMs
	q := "client_id=cli_1&redirect_uri=https%3A%2F%2Fapp.example.com%2Fcb&response_type=code&code_challenge=" + challenge + "&code_challenge_method=S256"
	view := AuthorizeView(q, cli, origin, allowed, AuthorizeViewInput{
		SignedIn: true, WithGitHub: true, GitHubLogin: "alice", Role: "member",
		Path: "/oauth/authorize?x=1", GitHubAuthEnabled: true, CSRF: "csrf_0123456789abcdef", NowMs: &zero,
	})
	if view.Refusal != nil || view.Consent.Exp != ConsentTTLMs || !view.External || !view.SessionMayConsent || view.SignedInLabel != "GitHub @alice (member)" || !strings.Contains(view.GitHubLoginURL, "return_to=%2Foauth%2Fauthorize%3Fx%3D1") {
		t.Fatalf("AuthorizeView mismatch: %+v", view)
	}

	// DecideConsent: external redirect with non-GitHub session must NOT approve by session; owner token approves
	now := int64(1_700_000_000_000)
	consent := view.Consent
	consent.Exp = now + 60_000
	ownerSecret := strings.Repeat("s", 32)
	decByToken := DecideConsent(origin, allowed, ConsentDecisionInput{
		Form:              map[string]string{"csrf": consent.CSRF, "decision": "approve", "owner_token": ownerSecret},
		Consent:           &consent,
		CookieCSRF:        consent.CSRF,
		NowMs:             now,
		Code:              "code_123",
		SignedIn:          true,
		WithGitHub:        false,
		OwnerSecrets:      []string{ownerSecret},
		HasOwnerTokenAuth: true,
	})
	if !decByToken.Authorized || decByToken.BySession || !decByToken.ClearFailures || decByToken.UserID != TokenOwner {
		t.Fatalf("DecideConsent owner_token fallback mismatch: %+v", decByToken)
	}
	decDenied := DecideConsent(origin, allowed, ConsentDecisionInput{
		Form:              map[string]string{"csrf": consent.CSRF, "decision": "approve", "owner_token": "wrong"},
		Consent:           &consent,
		CookieCSRF:        consent.CSRF,
		NowMs:             now,
		Code:              "code_123",
		HasOwnerTokenAuth: false,
	})
	if decDenied.Authorized || !decDenied.RecordFailure || decDenied.UnauthorizedRefusal == nil || decDenied.UnauthorizedRefusal.Status != 401 || !strings.Contains(decDenied.UnauthorizedRefusal.Message, "Sign in with GitHub first") {
		t.Fatalf("DecideConsent github_only refusal mismatch: %+v", decDenied)
	}

	// CheckAdminOwnerLogin & PlanAdminLogout
	if d := CheckAdminOwnerLogin(false, true, "token=x", ownerSecret, "1.2.3.4"); d.OK || d.Refusal == nil || d.Refusal.Outcome != "owner_token_disabled" {
		t.Fatalf("owner login disabled mismatch: %+v", d)
	}
	if d := CheckAdminOwnerLogin(true, false, "", ownerSecret, "1.2.3.4"); d.OK || d.Refusal == nil || d.Refusal.Outcome != "payload_too_large" {
		t.Fatalf("owner login payload_too_large mismatch: %+v", d)
	}
	if d := CheckAdminOwnerLogin(true, true, "token="+ownerSecret, ownerSecret, "1.2.3.4"); !d.OK || d.Bucket != "admin:1.2.3.4" {
		t.Fatalf("owner login ok mismatch: %+v", d)
	}
	if d := CheckAdminOwnerLogin(true, true, "token=bad", ownerSecret, "1.2.3.4"); d.OK || !d.RecordFailure || d.Refusal == nil || d.Refusal.Outcome != "unauthorized" {
		t.Fatalf("owner login bad token mismatch: %+v", d)
	}
	if lo := PlanAdminLogout(false, true, "csrf=abc", "abc", "ef_admin_session"); lo.OK || lo.Refusal == nil || lo.Refusal.Status != 403 {
		t.Fatalf("logout unsigned must 403: %+v", lo)
	}
	if lo := PlanAdminLogout(true, true, "csrf=mycsrf1234567890", "mycsrf1234567890", "__Host-ef_admin_session"); !lo.OK || len(lo.ClearCookies) != 2 {
		t.Fatalf("logout __Host- cookie must clear both names: %+v", lo)
	}

	// GitHub start + token envelope + Session JWT overflow bounds
	sUnconf := Settings{}
	if r := sUnconf.CheckGitHubStart(false); r == nil || r.Outcome != "github_unconfigured" {
		t.Fatalf("unconfigured GitHub start must 503: %+v", r)
	}
	clientSecret := strings.Repeat("c", 20)
	sNoOwner := Settings{GitHubClientID: "cid", GitHubClientSecret: clientSecret, SessionSecret: ownerSecret, GitHubOwnerLogin: "founder"}
	if r := sNoOwner.CheckGitHubStart(false); r == nil || r.Outcome != "owner_id_required" {
		t.Fatalf("missing owner id must block start: %+v", r)
	}
	if r := sNoOwner.CheckGitHubStart(true); r != nil {
		t.Fatalf("callback must allow missing owner id: %+v", r)
	}
	sReady := Settings{GitHubClientID: "cid", GitHubClientSecret: clientSecret, SessionSecret: ownerSecret, GitHubOwnerID: "100"}
	start := sReady.PlanGitHubStart(GitHubStartInput{
		SelfOrigin: "http://127.0.0.1:8787", PublicOrigin: origin, ReturnTo: "/oauth/authorize?client_id=c1",
		State: "st", Nonce: "nn", CodeVerifier: "cv", CodeChallenge: challenge, NowMs: now,
	})
	if !start.Secure || start.CookieName != "__Host-ef_gh_oauth" || start.SealedState.ReturnTo != "/oauth/authorize?client_id=c1" || !strings.Contains(start.AuthorizeURL, "client_id=cid") {
		t.Fatalf("PlanGitHubStart mismatch: %+v", start)
	}

	if seal := PrepareGitHubTokenSeal(ownerSecret, "gh_42"); !seal.OK || seal.Prefix != "ght1." || seal.AAD != "gh-org-token:5:gh_42" {
		t.Fatalf("PrepareGitHubTokenSeal mismatch: %+v", seal)
	}
	salt := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 16))
	iv := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{2}, 12))
	ct := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{3}, 20))
	if unseal := PrepareGitHubTokenUnseal(sReady, ownerSecret, "gh_42", "ght1."+salt+"."+iv+"."+ct); !unseal.OK || len(unseal.Secrets) == 0 {
		t.Fatalf("PrepareGitHubTokenUnseal valid failed: %+v", unseal)
	}
	if bad := PrepareGitHubTokenUnseal(sReady, ownerSecret, "gh_42", "ght1.short."+iv+"."+ct); bad.OK {
		t.Fatalf("PrepareGitHubTokenUnseal short salt must fail: %+v", bad)
	}
	if _, ok := VerifyGitHubTokenPlaintext("gho_valid\r\n"); ok {
		t.Fatal("VerifyGitHubTokenPlaintext must reject CRLF")
	}
	if tok, ok := VerifyGitHubTokenPlaintext("  gho_valid  "); !ok || tok != "gho_valid" {
		t.Fatalf("VerifyGitHubTokenPlaintext valid failed: ok=%v tok=%q", ok, tok)
	}

	// PrepareSessionJWT + overflow ep/exp rejected by ParseAdminSessionToken
	huge := 1e20
	mint := PrepareSessionJWT(SessionJWTMintInput{UserID: "gh_42", Role: "member", Epoch: &huge, CSRF: "0123456789abcdef", RandomJTI: "abc", NowMs: now})
	if mint.Epoch != 1 || mint.JTI != "jti_abc" {
		t.Fatalf("PrepareSessionJWT overflow epoch must default to 1: %+v", mint)
	}
	hdr := b64JSON(t, map[string]any{"alg": "HS256"})
	for name, claims := range map[string]map[string]any{
		"ep_overflow":  {"iss": SessionJWTIssuer, "aud": SessionJWTAudience, "sub": "gh_42", "jti": "j1", "csrf": "0123456789abcdef", "role": "member", "ep": 1e20, "exp": (now + 60_000) / 1000},
		"exp_overflow": {"iss": SessionJWTIssuer, "aud": SessionJWTAudience, "sub": "gh_42", "jti": "j1", "csrf": "0123456789abcdef", "role": "member", "ep": 1, "exp": 1e20},
	} {
		tok := hdr + "." + b64JSON(t, claims) + ".sig"
		if got := ParseAdminSessionToken(tok, now, 32); got.Kind != "invalid" {
			t.Errorf("%s must be invalid: %+v", name, got)
		}
	}

	// UserWrite.ApplyForStore, UserChange.Complete, and PlanRefreshRotation
	aborted := UserWrite{Kind: "admin_disable", User: User{UserID: "gh_999"}}.ApplyForStore(nil, nil)
	if aborted.Aborted == nil || !aborted.Aborted.MutationAborted || aborted.Aborted.DisableFailedReason != "not_found" {
		t.Fatalf("ApplyForStore aborted mismatch: %+v", aborted)
	}
	promoted := UserWrite{Kind: "admin_role", User: User{UserID: "gh_2", Role: "owner", PromotedBy: "100"}}.ApplyForStore(&User{UserID: "gh_2", Role: "member", SessionEpoch: 1}, nil)
	if promoted.User == nil || !promoted.SyncRole || promoted.Aborted != nil {
		t.Fatalf("ApplyForStore role sync mismatch: %+v", promoted)
	}
	if comp := (UserChange{UserID: "gh_2", Role: "owner"}).Complete(promoted.User, false); !comp.Updated || comp.Status != 200 {
		t.Fatalf("UserChange.Complete updated mismatch: %+v", comp)
	}
	if comp := (UserChange{UserID: "gh_2", Role: "owner"}).Complete(promoted.User, true); comp.Updated || comp.Status != 404 {
		t.Fatalf("UserChange.Complete aborted must 404: %+v", comp)
	}
	if rp := PlanRefreshRotation(RefreshRotationPlanInput{Presented: "", ClientID: "c1", NowMs: now}); rp.Refusal == nil || rp.Refusal.Code != "invalid_request" {
		t.Fatalf("PlanRefreshRotation missing token must refuse: %+v", rp)
	}
	rp := PlanRefreshRotation(RefreshRotationPlanInput{
		Presented: "tok", ClientID: "c1", NowMs: now, RandomGrant: "gnew", RandomRefresh: "rnew",
		Active: &ActiveRefreshHint{GrantID: "legacy_id", RotationCounter: 0, ClientID: "c1", UserID: "gh_2"},
	})
	if !rp.CheckLiveUser || rp.UpgradeLegacyGrantID != "grant_gnew" || rp.NextGeneration != 1 || rp.Mint == nil {
		t.Fatalf("PlanRefreshRotation legacy upgrade mismatch: %+v", rp)
	}
}
