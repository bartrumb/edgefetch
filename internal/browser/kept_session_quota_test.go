package browser

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// tabOnlyRenderer is a Renderer on a DevTools endpoint that can open and close tabs and nothing else.
func tabOnlyRenderer(t *testing.T) (*Renderer, *cdpConn, context.Context) {
	t.Helper()
	var (
		mu   sync.Mutex
		next int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			_, raw, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID        int64  `json:"id"`
				SessionID string `json:"sessionId"`
				Method    string `json:"method"`
			}
			if json.Unmarshal(raw, &req) != nil {
				continue
			}
			res := map[string]any{}
			mu.Lock()
			switch req.Method {
			case "Target.createBrowserContext":
				next++
				res["browserContextId"] = "ctx-" + string(rune('a'+next))
			case "Target.createTarget":
				res["targetId"] = "tgt-" + string(rune('a'+next))
			case "Target.attachToTarget":
				res["sessionId"] = "sid-" + string(rune('a'+next))
			case "Page.getFrameTree":
				res["frameTree"] = map[string]any{"frame": map[string]any{"id": "f-1", "url": "about:blank"}}
			}
			mu.Unlock()
			b, _ := json.Marshal(map[string]any{"id": req.ID, "sessionId": req.SessionID, "result": res})
			_ = conn.Write(r.Context(), websocket.MessageText, b)
		}
	}))
	t.Cleanup(srv.Close)
	r := NewRemoteRenderer("ws://"+strings.TrimPrefix(srv.URL, "http://"), func(*url.URL) error { return nil }, "EdgeFetchTest/1.0")
	t.Cleanup(func() { _ = r.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	cdp, err := r.ensureBrowser(ctx)
	if err != nil {
		t.Fatalf("ensureBrowser: %v", err)
	}
	return r, cdp, ctx
}

// keptSessions drives the pool of kept sessions with a clock of its own, so that "oldest" does not depend on timing.
type keptSessions struct {
	t   *testing.T
	r   *Renderer
	cdp *cdpConn
	ctx context.Context
	age time.Duration
}

func newKeptSessions(t *testing.T) *keptSessions {
	r, cdp, ctx := tabOnlyRenderer(t)
	return &keptSessions{t: t, r: r, cdp: cdp, ctx: ctx, age: time.Hour}
}

func (k *keptSessions) open(principal, user string) (*retainedSession, error) {
	return k.r.openSession(k.ctx, k.cdp, Task{URL: "https://example.com/", KeepSession: true, OwnerKey: principal, QuotaKey: user})
}

// keep opens a session and leaves it idle, each one newer than the one before. It returns "" when the pool refused it.
func (k *keptSessions) keep(principal, user string) string {
	k.t.Helper()
	s, err := k.open(principal, user)
	if errors.Is(err, ErrSessionPoolFull) {
		return ""
	}
	if err != nil {
		k.t.Fatalf("open for %s: %v", principal, err)
	}
	if !k.r.leaveSession(k.cdp, s, false) {
		return ""
	}
	k.age -= time.Second
	k.r.mu.Lock()
	s.lastUsed = time.Now().Add(-k.age)
	k.r.mu.Unlock()
	return s.id
}

func (k *keptSessions) alive(ids ...string) int {
	k.r.mu.Lock()
	defer k.r.mu.Unlock()
	n := 0
	for _, id := range ids {
		if _, ok := k.r.sessions[id]; ok {
			n++
		}
	}
	return n
}

func (k *keptSessions) heldBy(user string) int {
	k.r.mu.Lock()
	defer k.r.mu.Unlock()
	return k.r.countSessionsByOwnerLocked(user)
}

func TestKeptSessionLimitCountsAUserAcrossKeysAndGrants(t *testing.T) {
	k := newKeptSessions(t)
	others := []string{
		k.keep("gh_1|oauth|c1|g1", "gh_1"), k.keep("gh_1|oauth|c1|g1", "gh_1"),
		k.keep("gh_2|oauth|c9|g9", "gh_2"), k.keep("gh_3|api_key||", "gh_3"),
	}
	var last string
	for _, principal := range []string{"gh_7|oauth|clientA|grantA", "gh_7|oauth|clientB|grantB", "gh_7|api_key||"} {
		for i := 0; i < maxPerOwnerSessions; i++ {
			if last = k.keep(principal, "gh_7"); last == "" {
				t.Fatalf("%s could not replace one of the user's own idle sessions", principal)
			}
		}
	}
	if held := k.heldBy("gh_7"); held != maxPerOwnerSessions {
		t.Fatalf("one user keeps %d sessions under three keys, limit %d", held, maxPerOwnerSessions)
	}
	if left := k.alive(others...); left != len(others) {
		t.Fatalf("%d of %d idle sessions of other users are left", left, len(others))
	}
	// The key still decides who may resume a session: another grant of the same user may not.
	if _, err := k.r.resumeSession(k.ctx, k.cdp, Task{SessionID: last, OwnerKey: "gh_7|oauth|clientA|grantA", QuotaKey: "gh_7"}); err == nil {
		t.Fatal("a session was resumed under another key of the same user")
	}
}

func TestFullPoolGivesANewcomerOnePlaceAndNoMore(t *testing.T) {
	k := newKeptSessions(t)
	var others []string
	for i := 0; i < maxActiveSessions; i++ {
		user := "gh_1"
		if i >= maxPerOwnerSessions {
			user = "gh_2"
		}
		others = append(others, k.keep(user+"|oauth|c|g", user))
	}

	// A user without any session takes the place of the pool's oldest idle one.
	first, err := k.open("gh_7|oauth|c|g", "gh_7")
	if err != nil {
		t.Fatalf("newcomer: %v", err)
	}
	if k.alive(others[0]) != 0 || k.alive(others[1:]...) != len(others)-1 {
		t.Fatalf("the newcomer did not replace exactly the oldest idle session: %d of %d left", k.alive(others...), len(others))
	}
	if !k.r.leaveSession(k.cdp, first, false) {
		t.Fatal("the newcomer's session was not kept")
	}

	// While it uses that session, it gets no second one at the cost of the others.
	k.r.mu.Lock()
	first.inUse = true
	k.r.mu.Unlock()
	if _, err := k.open("gh_7|oauth|c|g", "gh_7"); !errors.Is(err, ErrSessionPoolFull) {
		t.Fatalf("second session while the first is in use: %v", err)
	}
	// Once its own session is idle, a new one replaces that.
	k.r.mu.Lock()
	first.inUse = false
	k.r.mu.Unlock()
	if id := k.keep("gh_7|oauth|c|g", "gh_7"); id == "" || k.alive(first.id) != 0 {
		t.Fatalf("a new session did not replace the user's own idle one: new=%q", id)
	}
	if left := k.alive(others[1:]...); left != len(others)-1 {
		t.Fatalf("%d of %d sessions of other users are left", left, len(others)-1)
	}
}

func TestSessionsOpenedAtOnceAreKeptOnlyWhereTheOwnerHasRoom(t *testing.T) {
	k := newKeptSessions(t)
	var others []string
	for i := 0; i < maxActiveSessions; i++ {
		others = append(others, k.keep("gh_1|oauth|c|g", []string{"gh_1", "gh_2"}[i/maxPerOwnerSessions]))
	}
	// Tabs that are open but not yet kept do not count, so several can be opened at once. Keeping them must not
	// cost other users more than the one place a newcomer gets.
	var opened []*retainedSession
	for i := 0; i < maxPerOwnerSessions; i++ {
		s, err := k.open("gh_7|oauth|c|g", "gh_7")
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		opened = append(opened, s)
	}
	for _, s := range opened {
		k.r.leaveSession(k.cdp, s, false)
	}
	if held := k.heldBy("gh_7"); held != 1 {
		t.Fatalf("the newcomer keeps %d sessions in a full pool, want 1", held)
	}
	if left := k.alive(others...); left != len(others)-1 {
		t.Fatalf("%d of %d sessions of other users are left, want %d", left, len(others), len(others)-1)
	}
}
