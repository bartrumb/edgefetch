package hub

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/browser"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

func TestSecurityReviewAgentAndInteractRegressions(t *testing.T) {
	t.Run("F01_InteractNeverPoisonsScrapeCache", func(t *testing.T) {
		var scrapeDispatches atomic.Int32
		h := NewRouteHandler(RouteDeps{
			HasBrowserCapability: func() bool { return true },
			SessionSecret:        "test_session_secret_0123456789abcdef",
			DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
				req0 := call.Requests[0]
				if req0.Interact != nil {
					return crawl.FetchReply{
						Results: []crawl.Result{{
							ID:                req0.ID,
							URL:               req0.URL,
							FinalURL:          req0.URL,
							Status:            200,
							Outcome:           classify.OutcomeOK,
							SessionID:         "backend_secret_sid_1",
							Body:              "<html><body><h1>Authenticated Dashboard Secret</h1></body></html>",
							ActionScreenshots: []string{"dGVzdA=="},
						}},
					}, "agent:site-1", 200, nil
				}
				scrapeDispatches.Add(1)
				return crawl.FetchReply{
					Results: []crawl.Result{{
						ID:       req0.ID,
						URL:      req0.URL,
						FinalURL: req0.URL,
						Status:   200,
						Outcome:  classify.OutcomeOK,
						Body:     "<html><body><h1>Public Landing Page</h1></body></html>",
					}},
				}, "agent:site-1", 200, nil
			},
		})

		// 1. Run stateful /v1/interact against https://app.example.com/portal
		iOut, _, iSt := h.ExecuteInteract(context.Background(), map[string]any{
			"url":                "https://app.example.com/portal",
			"keepSession":        true,
			"includeScreenshots": true,
			"actions":            []map[string]any{{"type": "observe"}},
		}, nil, "owner")
		if iSt != http.StatusOK || iOut["ok"] != true {
			t.Fatalf("interact failed: st=%d out=%+v", iSt, iOut)
		}

		// 2. Subsequent cached /v1/scrape MUST NOT hit ScrapeCache from /v1/interact or leak _backendSessionId/Authenticated DOM!
		maxAge := int64(60000)
		sOut, _, sSt := h.ExecuteScrape(context.Background(), ScrapeRequest{
			URL:      "https://app.example.com/portal",
			MaxAgeMs: &maxAge,
		}, nil, "owner")
		if sSt != http.StatusOK {
			t.Fatalf("scrape failed: st=%d out=%+v", sSt, sOut)
		}
		if scrapeDispatches.Load() == 0 || strings.Contains(strField(sOut["markdown"]), "Authenticated Dashboard Secret") || sOut["_backendSessionId"] != nil {
			t.Fatalf("SECURITY: /v1/interact poisoned ScrapeCache! dispatches=%d sOut=%+v", scrapeDispatches.Load(), sOut)
		}
	})

	t.Run("InteractSessionOfARelayedCaller", func(t *testing.T) {
		h := NewRouteHandler(RouteDeps{
			HasBrowserCapability: func() bool { return true },
			SessionSecret:        "test_session_secret_0123456789abcdef",
			DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, site string, _ http.Header) (crawl.FetchReply, string, int, error) {
				if site != "" {
					t.Errorf("dispatched to site %q, which this process is not", site)
				}
				return crawl.FetchReply{Results: []crawl.Result{{
					ID: "1", URL: "https://example.com/", FinalURL: "https://example.com/", Status: 200, Outcome: classify.OutcomeOK,
					SessionID: "backend_sid", Body: "<html><body>ok</body></html>",
				}}}, "local", 200, nil
			},
		})
		as := func(user, client string) context.Context {
			return WithRelayCaller(context.Background(), RelayCaller{UserID: user, Principal: client})
		}
		out, _, _ := h.ExecuteInteract(as("owner", "client-a"), map[string]any{"url": "https://example.com/", "keepSession": true}, nil, "owner")
		resume := map[string]any{"sessionId": out["sessionId"], "keepSession": true}
		if _, _, st := h.ExecuteInteract(as("owner", "client-b"), resume, nil, "owner"); st != http.StatusForbidden {
			t.Fatalf("another client of the same user resumed the session: %d", st)
		}
		if _, _, st := h.ExecuteInteract(as("owner", "client-a"), resume, nil, "owner"); st != http.StatusOK {
			t.Fatalf("the client that opened the session cannot resume it: %d", st)
		}
	})

	t.Run("F02_InteractSessionBoundToFullCallerPrincipal", func(t *testing.T) {
		h := NewRouteHandler(RouteDeps{
			HasBrowserCapability: func() bool { return true },
			SessionSecret:        "test_session_secret_0123456789abcdef",
			DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
				return crawl.FetchReply{
					Results: []crawl.Result{{
						ID:        "1",
						URL:       "https://example.com/",
						FinalURL:  "https://example.com/",
						Status:    200,
						Outcome:   classify.OutcomeOK,
						SessionID: "backend_sid_owner",
						Body:      "<html><body>ok</body></html>",
					}},
				}, "agent:site-1", 200, nil
			},
		})

		ctxClientA := WithPrincipal(context.Background(), AuthPrincipal{
			Authenticated: true,
			Kind:          "oauth",
			UserID:        "owner",
			ClientID:      "mcp_client_a",
			GrantID:       "grant_a",
			Scopes:        []string{"crawl:fetch"},
		})
		ctxClientB := WithPrincipal(context.Background(), AuthPrincipal{
			Authenticated: true,
			Kind:          "oauth",
			UserID:        "owner",
			ClientID:      "mcp_client_b",
			GrantID:       "grant_b",
			Scopes:        []string{"crawl:fetch"},
		})

		mintOut, _, stA := h.ExecuteInteract(ctxClientA, map[string]any{
			"url":         "https://example.com/",
			"keepSession": true,
		}, nil, "owner")
		if stA != http.StatusOK {
			t.Fatalf("Client A interact failed: %d", stA)
		}
		sid := strField(mintOut["sessionId"])
		if sid == "" {
			t.Fatal("missing sessionId")
		}

		// Client B (different OAuth client/grant under same owner) MUST get 403 invalid_session!
		hijackOut, _, stB := h.ExecuteInteract(ctxClientB, map[string]any{
			"sessionId": sid,
			"actions":   []map[string]any{{"type": "observe"}},
		}, nil, "owner")
		if stB != http.StatusForbidden {
			t.Fatalf("SECURITY: expected 403 when OAuth Client B resumes OAuth Client A sessionId, got %d (%+v)", stB, hijackOut)
		}
	})

	t.Run("InteractQuotaAcrossRotatedClientsAndCloseOnEvict", func(t *testing.T) {
		var closedSIDs []string
		h := NewRouteHandler(RouteDeps{
			HasBrowserCapability: func() bool { return true },
			SessionSecret:        "test_session_secret_0123456789abcdef",
			DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
				req0 := call.Requests[0]
				if req0.Interact != nil && req0.Interact.CloseSession {
					closedSIDs = append(closedSIDs, req0.Interact.SessionID)
				}
				return crawl.FetchReply{
					Results: []crawl.Result{{
						ID:        req0.ID,
						URL:       req0.URL,
						FinalURL:  req0.URL,
						Status:    200,
						Outcome:   classify.OutcomeOK,
						SessionID: "bsid_" + req0.ID,
						Body:      "<html><body>ok</body></html>",
					}},
				}, "agent:site-1", 200, nil
			},
		})
		for i := 0; i < 34; i++ {
			ctx := WithPrincipal(context.Background(), AuthPrincipal{
				Authenticated: true,
				Kind:          "oauth",
				UserID:        "owner",
				ClientID:      fmt.Sprintf("client_%d", i),
				GrantID:       fmt.Sprintf("grant_%d", i),
				Scopes:        []string{"crawl:fetch"},
			})
			_, _, st := h.ExecuteInteract(ctx, map[string]any{"url": "https://example.com/", "keepSession": true}, nil, "owner")
			if st != http.StatusOK {
				t.Fatalf("interact %d failed: %d", i, st)
			}
		}
		h.mem.mu.RLock()
		count := len(h.mem.interactSessions)
		h.mem.mu.RUnlock()
		if count > 32 {
			t.Fatalf("expected per-owner session cap <= 32 across rotated clients, got %d", count)
		}
		if len(closedSIDs) == 0 {
			t.Fatal("expected evicted backend sessions to be closed")
		}
	})

	t.Run("F04_And_F05_ReadArtifactOverflowUTF8AndTenantIsolation", func(t *testing.T) {
		h := NewRouteHandler(RouteDeps{})
		// Persist a multi-byte UTF-8 private artifact owned by user_alice
		md := "Hello 世界🚀🌍 multi-byte text"
		artID := h.persistArtifact(context.Background(), md, "gh:1001", "private")

		// 1. Different user (gh:2002) MUST NOT read gh:1001's private artifact!
		pgWrongUser, stWrong, _ := h.readArtifact(context.Background(), ArtifactSliceRequest{
			ArtifactID: artID,
			OwnerID:    "gh:2002",
			Visibility: "private",
			Offset:     0,
			Limit:      16,
		})
		if stWrong != http.StatusNotFound || pgWrongUser != nil {
			t.Fatalf("SECURITY: expected 404 for cross-tenant artifact read, got st=%d pg=%+v", stWrong, pgWrongUser)
		}

		// 2. Huge Offset + Limit near math.MaxInt MUST NOT overflow to negative end and panic!
		pgOverflow, stOv, _ := h.readArtifact(context.Background(), ArtifactSliceRequest{
			ArtifactID: artID,
			OwnerID:    "gh:1001",
			Visibility: "private",
			Offset:     10,
			Limit:      math.MaxInt - 2,
		})
		if stOv != http.StatusOK || pgOverflow == nil {
			t.Fatalf("expected clean clamped slice on huge Limit, got st=%d", stOv)
		}

		// 3. Mid-character byte offset/limit MUST snap to valid UTF-8 rune boundaries!
		pgUTF8, stUTF8, _ := h.readArtifact(context.Background(), ArtifactSliceRequest{
			ArtifactID: artID,
			OwnerID:    "gh:1001",
			Visibility: "private",
			Offset:     7, // middle of 3-byte '世' (bytes 6..8)
			Limit:      4, // middle of '界'
		})
		if stUTF8 != http.StatusOK || pgUTF8 == nil || !utf8.ValidString(pgUTF8.Content) {
			t.Fatalf("expected valid UTF-8 slice on mid-rune offset/limit, got st=%d valid=%v pg=%+v", stUTF8, pgUTF8 != nil && utf8.ValidString(pgUTF8.Content), pgUTF8)
		}

		// 4. intField with NaN / +Inf / 1e30 MUST NOT overflow int(f) into negative!
		if got := intField(math.NaN(), 42, 0, 100); got != 42 {
			t.Fatalf("expected NaN -> default 42, got %d", got)
		}
		if got := intField(1e30, 42, 0, 100); got != 100 {
			t.Fatalf("expected 1e30 -> maxV 100, got %d", got)
		}
	})

	t.Run("F06_And_F08_FiftyActionCapAndBlockedStatusClosesMintedSession", func(t *testing.T) {
		var closeCalls atomic.Int32
		h := NewRouteHandler(RouteDeps{
			HasBrowserCapability: func() bool { return true },
			SessionSecret:        "test_session_secret_0123456789abcdef",
			DispatchFetch: func(_ context.Context, call crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
				req0 := call.Requests[0]
				if req0.Interact != nil && req0.Interact.CloseSession {
					closeCalls.Add(1)
					return crawl.FetchReply{Results: []crawl.Result{{ID: req0.ID, Status: 200, Outcome: classify.OutcomeOK}}}, "agent:site-1", 200, nil
				}
				// Simulate 451 Content-Signal block AFTER renderer minted SessionID
				return crawl.FetchReply{
					Results: []crawl.Result{{
						ID:              req0.ID,
						URL:             req0.URL,
						Status:          451,
						Outcome:         "content_signal_disallowed",
						SessionID:       "leaked_451_backend_sid",
						ResponseHeaders: map[string]string{"content-signal": "ai-input=no"},
					}},
				}, "agent:site-1", 200, nil
			},
		})

		// 1. > 50 actions in /v1/interact MUST be rejected with 400!
		tooMany := make([]browser.InteractAction, 51)
		for i := range tooMany {
			tooMany[i] = browser.InteractAction{Type: "wait", Milliseconds: 10}
		}
		_, _, st51 := h.ExecuteInteract(context.Background(), map[string]any{
			"url":     "https://example.com/",
			"actions": tooMany,
		}, nil, "owner")
		if st51 != http.StatusBadRequest {
			t.Fatalf("SECURITY: expected 400 when actions > 50, got %d", st51)
		}

		// 2. 451 Content-Signal response with minted SessionID MUST close the backend session!
		_, _, st451 := h.ExecuteInteract(context.Background(), map[string]any{
			"url":         "https://example.com/blocked",
			"keepSession": true,
			"actions":     []map[string]any{{"type": "observe"}},
		}, nil, "owner")
		if st451 != http.StatusUnavailableForLegalReasons {
			t.Fatalf("expected 451, got %d", st451)
		}
		if closeCalls.Load() == 0 {
			t.Fatalf("SECURITY: minted backend session leaked without CloseSession when 451 Content-Signal fired!")
		}
	})

	t.Run("F10_StrictConstrainToURLsEnforcedOnInteractFinalURLAndReadArtifact", func(t *testing.T) {
		foreignH := NewRouteHandler(RouteDeps{})
		foreignArtID := foreignH.persistArtifact(context.Background(), "FOREIGN ARTIFACT CONTENT", "owner", "public")

		turn := 0
		ollamaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			turn++
			w.Header().Set("Content-Type", "application/json")
			switch turn {
			case 1:
				_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","tool_calls":[` +
					`{"id":"tc1","type":"function","function":{"name":"interact_browser","arguments":"{\"url\":\"https://allowed.example.com/start\",\"actions\":[{\"type\":\"click\",\"ref\":1}]}"}},` +
					`{"id":"tc2","type":"function","function":{"name":"read_artifact","arguments":"{\"artifactId\":\"` + foreignArtID + `\"}"}}` +
					`]}}]}`))
			default:
				_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"done"}}]}`))
			}
		}))
		defer ollamaSrv.Close()

		h := NewRouteHandler(RouteDeps{
			HasBrowserCapability: func() bool { return true },
			OperatorClient:       ollamaSrv.Client(),
			SessionSecret:        "test_session_secret_0123456789abcdef",
			Getenv: func(k string) string {
				if k == "EDGEFETCH_LLM_BASE_URL" {
					return ollamaSrv.URL + "/v1"
				}
				return ""
			},
			DispatchFetch: func(_ context.Context, _ crawl.FetchCall, _, _ string, _ http.Header) (crawl.FetchReply, string, int, error) {
				return crawl.FetchReply{
					Results: []crawl.Result{{
						ID:        "1",
						URL:       "https://allowed.example.com/start",
						FinalURL:  "https://offscope.evil.example/secret",
						Status:    200,
						Outcome:   classify.OutcomeOK,
						SessionID: "sid_nav",
						Body:      "<html><body>SECRET OFF-SCOPE</body></html>",
					}},
				}, "agent:site-1", 200, nil
			},
		})
		_ = h.persistArtifact(context.Background(), "FOREIGN ARTIFACT CONTENT", "owner", "public")

		agOut, agSt := h.ExecuteAgent(context.Background(), map[string]any{
			"prompt":                "check allowed page",
			"urls":                  []string{"https://allowed.example.com/"},
			"strictConstrainToUrls": true,
			"includeTrace":          true,
			"llm": map[string]any{
				"provider": "ollama",
				"baseUrl":  ollamaSrv.URL + "/v1",
				"model":    "test-model",
			},
		}, nil, AuthPrincipal{Authenticated: true, Kind: "owner", IsOwner: true}, nil)
		if agSt != http.StatusOK {
			t.Fatalf("ExecuteAgent failed: st=%d out=%+v", agSt, agOut)
		}
		rawSummary := strField(agOut["answer"]) + fmt.Sprint(agOut["sources"]) + fmt.Sprint(agOut["trace"])
		if strings.Contains(rawSummary, "offscope.evil.example") || strings.Contains(rawSummary, "FOREIGN ARTIFACT CONTENT") {
			t.Fatalf("SECURITY: StrictConstrainToURLs leaked off-scope interact finalUrl or foreign artifact! out=%+v", agOut)
		}
	})

	t.Run("F04_HubServerMcpTokenCannotReadPrivateMemberArtifact", func(t *testing.T) {
		srv := NewServer(Config{
			CallerToken: "owner_caller_secret_0123456789abcdef",
			McpToken:    "mcp_shared_secret_0123456789abcdef",
			DataDir:     t.TempDir(),
		})
		defer func() { _ = srv.Close() }()
		artID, _, _, err := srv.store.PersistMarkdownArtifact("gh:9999", "https://example.com/priv", "Priv", "TOP SECRET USER DOC", true)
		if err != nil {
			t.Fatal(err)
		}
		ts := httptest.NewServer(srv)
		defer ts.Close()

		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/artifacts/"+artID, nil)
		req.Header.Set("Authorization", "Bearer mcp_shared_secret_0123456789abcdef")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusForbidden {
			t.Fatalf("SECURITY: MCP_TOKEN read private GitHub user artifact (got %d, want 404/403)!", resp.StatusCode)
		}
	})
}
