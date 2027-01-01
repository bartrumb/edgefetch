package hubauth

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
)

func TestOAuthRegisterGlobalLimitAndClientRetention(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	mgr, err := NewManager(Config{
		ServiceName:       "Test Hub",
		CallerToken:       "test-owner-token-0123456789abcdef",
		RedirectAllowlist: []string{"client.example.org"},
		Now:               func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	// Invalid payloads must not consume the global registration bucket.
	badReq := httptest.NewRequest(http.MethodPost, "/oauth/register", bytes.NewBufferString(`{"bad":true}`))
	badReq.RemoteAddr = "10.0.0.1:1234"
	badRec := httptest.NewRecorder()
	mgr.HandleRegister(badRec, badReq, "https://hub.example.com")
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid registration, got %d", badRec.Code)
	}
	mgr.mu.Lock()
	if _, exists := mgr.loginFails["reg:__global__"]; exists {
		mgr.mu.Unlock()
		t.Fatal("invalid registration must not touch reg:__global__")
	}
	mgr.loginFails["reg:__global__"] = loginBucket{Count: hubrules.MaxGlobalRegistrationsPerMinute, ResetAt: now.Add(time.Minute).UnixMilli()}
	mgr.mu.Unlock()

	// Saturated global bucket returns 429 with Retry-After.
	okReq := httptest.NewRequest(http.MethodPost, "/oauth/register", bytes.NewBufferString(`{"redirect_uris":["http://127.0.0.1:8787/cb"]}`))
	okReq.RemoteAddr = "10.0.0.2:1234"
	okRec := httptest.NewRecorder()
	mgr.HandleRegister(okRec, okReq, "https://hub.example.com")
	if okRec.Code != http.StatusTooManyRequests || okRec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After when reg:__global__ full, got %d (%q)", okRec.Code, okRec.Header().Get("Retry-After"))
	}

	// dropAttemptBucketLocked preserves reg:__global__ under bucket spray.
	mgr.mu.Lock()
	for i := 0; i < maxAttemptBuckets+20; i++ {
		mgr.countAttemptLocked(fmt.Sprintf("spray:%d", i), now, 10*time.Minute)
	}
	_, keptGlobal := mgr.loginFails["reg:__global__"]
	mgr.mu.Unlock()
	if !keptGlobal {
		t.Fatal("dropAttemptBucketLocked evicted reg:__global__")
	}

	// storeClient protects pending auth code clients and recent ungranted clients past 500 entries.
	mgr.mu.Lock()
	mgr.st.Codes["code_1"] = oauthCodeRecord{ClientID: "old_with_code", ExpiresAt: now.Add(time.Minute).UnixMilli()}
	mgr.st.Clients["old_with_code"] = OAuthClient{ClientID: "old_with_code", CreatedAt: now.Add(-24 * time.Hour).UnixMilli()}
	mgr.st.Clients["recent_ungranted"] = OAuthClient{ClientID: "recent_ungranted", CreatedAt: now.Add(-time.Minute).UnixMilli()}
	mgr.mu.Unlock()
	for i := 0; i < hubrules.ProtectedRecentOAuthClients+10; i++ {
		mgr.storeClient(hubrules.Client{
			ClientID:     fmt.Sprintf("c_%04d", i),
			ClientName:   "c",
			RedirectURIs: []string{"http://127.0.0.1:8787/cb"},
		}, now)
	}
	mgr.mu.Lock()
	_, hasCode := mgr.st.Clients["old_with_code"]
	_, hasRecent := mgr.st.Clients["recent_ungranted"]
	mgr.mu.Unlock()
	if !hasCode || !hasRecent {
		t.Fatalf("expected protected clients kept: hasCode=%v hasRecent=%v", hasCode, hasRecent)
	}

	// showConsent rate-limits repeated unauthenticated CIMD fetches per IP.
	cimdURL := "https://client.example.org/meta.json"
	mgr.mu.Lock()
	mgr.loginFails["cimd:10.0.0.9"] = loginBucket{Count: hubrules.MaxRegistrations, ResetAt: now.Add(time.Minute).UnixMilli()}
	mgr.mu.Unlock()
	authReq := httptest.NewRequest(http.MethodGet, "/oauth/authorize?client_id="+cimdURL+"&redirect_uri=http://127.0.0.1:8787/cb&response_type=code", nil)
	authReq.RemoteAddr = "10.0.0.9:1234"
	authRec := httptest.NewRecorder()
	mgr.HandleAuthorize(authRec, authReq, "https://hub.example.com")
	if authRec.Code != http.StatusTooManyRequests || authRec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 on rate-limited CIMD lookup, got %d (%q)", authRec.Code, authRec.Header().Get("Retry-After"))
	}
}
