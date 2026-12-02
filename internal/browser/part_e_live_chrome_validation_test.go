package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func isObserveStrokeRedPixel(img image.Image, x, y int) bool {
	b := img.Bounds()
	if x < b.Min.X || x >= b.Max.X || y < b.Min.Y || y >= b.Max.Y {
		return false
	}
	r16, g16, bl16, _ := img.At(x, y).RGBA()
	r, g, bl := int(r16>>8), int(g16>>8), int(bl16>>8)
	// observeBadgeFill = #d92d20 (217, 45, 32); allow JPEG 4:2:0 chroma smoothing on neutral #f8fafc/#e2e8f0 backgrounds.
	return r >= 150 && (r-g) >= 70 && (r-bl) >= 70
}

func countChildChromePIDs(binPath string) int {
	out, err := exec.Command("pgrep", "-f", binPath).Output()
	if err != nil {
		return 0
	}
	lines := strings.Fields(strings.TrimSpace(string(out)))
	return len(lines)
}

func TestLiveChromePartEAnnotatedBBox3PagesAnd50RunZeroProcessLeak(t *testing.T) {
	bin := strings.TrimSpace(os.Getenv("EDGEFETCH_TEST_CHROME"))
	if bin == "" {
		t.Skip("EDGEFETCH_TEST_CHROME not set; skipping live Part E annotated-JPEG bbox & 50-run process leak test")
	}
	acquireLiveChromeSlot(t)

	baselineChromePIDs := countChildChromePIDs(bin)

	xOriginSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><head><style>
body { margin: 0; padding: 14px; background: #f1f5f9; font: 15px sans-serif; color: #0f172a; }
button { padding: 10px 18px; background: #e2e8f0; color: #0f172a; border: 1px solid #64748b; border-radius: 4px; }
</style></head><body>
<button id="oopif_btn" onclick="window.parent.postMessage('oopif-trusted=' + event.isTrusted, '*')">Frame Action</button>
</body></html>`))
	}))
	defer xOriginSrv.Close()
	xOriginAddr := xOriginSrv.Listener.Addr().String()

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/page1-pricing":
			_, _ = w.Write([]byte(`<!doctype html><html><head><style>
body { margin: 32px; background: #f8fafc; font: 16px sans-serif; color: #0f172a; }
.grid { display: grid; grid-template-columns: repeat(3, 260px); gap: 28px; }
.card { padding: 20px; background: #ffffff; border: 1px solid #cbd5e1; }
button, a.cta { display: inline-block; padding: 10px 18px; background: #e2e8f0; color: #0f172a; border: 1px solid #475569; text-decoration: none; }
</style></head><body>
<div class="grid">
  <div class="card"><h2>Starter</h2><button id="b1">Choose Starter</button></div>
  <div class="card"><h2>Pro</h2><button id="b2">Choose Pro</button></div>
  <div class="card"><h2>Enterprise</h2><a class="cta" id="b3" href="/contact">Contact Sales</a></div>
</div>
</body></html>`))
		case "/page2-scrolled-form":
			_, _ = w.Write([]byte(`<!doctype html><html><head><style>
body { margin: 0; background: #f8fafc; font: 16px sans-serif; color: #0f172a; }
header { position: sticky; top: 0; height: 56px; background: #e2e8f0; padding: 12px 24px; box-sizing: border-box; }
.spacer { height: 520px; }
form { margin: 24px 48px; display: flex; flex-direction: column; gap: 18px; width: 340px; }
input, select, button { padding: 10px 14px; background: #ffffff; color: #0f172a; border: 1px solid #475569; font-size: 15px; }
.tail { height: 900px; }
</style></head><body>
<header><button id="hdr_btn">Docs Menu</button></header>
<div class="spacer"></div>
<form id="f">
  <input id="f_email" type="email" placeholder="Work email">
  <select id="f_plan"><option value="monthly">Monthly</option><option value="annual">Annual</option></select>
  <button id="f_submit" type="button">Start Trial</button>
</form>
<div class="tail"></div>
</body></html>`))
		case "/page3-oopif-toolbar":
			_, _ = w.Write([]byte(`<!doctype html><html><head><style>
body { margin: 28px; background: #f8fafc; font: 16px sans-serif; color: #0f172a; }
.bar { display: flex; gap: 24px; margin-bottom: 24px; }
button { padding: 10px 16px; background: #e2e8f0; color: #0f172a; border: 1px solid #475569; }
iframe { width: 360px; height: 90px; border: 1px solid #94a3b8; display: block; margin-bottom: 24px; }
</style></head><body>
<div class="bar">
  <button id="tb1">Refresh</button>
  <button id="tb2">Export CSV</button>
</div>
<iframe id="xfr" src="https://iframe.example.org/embed"></iframe>
<button id="tb3">Archive</button>
</body></html>`))
		case "/slow":
			time.Sleep(400 * time.Millisecond)
			_, _ = w.Write([]byte(`<!doctype html><html><body><button id="ok">OK</button></body></html>`))
		default:
			_, _ = w.Write([]byte(`<!doctype html><html><body><button id="ok">OK</button></body></html>`))
		}
	}))
	defer srv.Close()
	addr := srv.Listener.Addr().String()

	r := NewRenderer(bin, func(*url.URL) error { return nil }, "EdgeFetchPartE/2.8", 2, nil)
	enableNoSandboxOnRestrictedLinuxHost(r)
	r.extraFlags = []string{"--ignore-certificate-errors"}
	r.proxyDial = func(ctx context.Context, network, targetAddr string) (net.Conn, error) {
		host, _, _ := net.SplitHostPort(targetAddr)
		if strings.EqualFold(host, "iframe.example.org") {
			return (&net.Dialer{}).DialContext(ctx, network, xOriginAddr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}

	// PART 1: Annotated JPEG vs DOM getBoundingClientRect() across 3 live pages.
	type domRect struct {
		ID         string  `json:"id"`
		X          float64 `json:"x"`
		Y          float64 `json:"y"`
		W          float64 `json:"w"`
		H          float64 `json:"h"`
	}
	pages := []struct {
		name        string
		url         string
		preActions  []InteractAction
		rectIDs     []string
		iframeID    string
		iframeChild domRect // relative offset inside iframe
	}{
		{
			name:    "page1_pricing_grid",
			url:     "https://example.com/page1-pricing",
			rectIDs: []string{"b1", "b2", "b3"},
		},
		{
			name:       "page2_scrolled_sticky_form",
			url:        "https://example.com/page2-scrolled-form",
			preActions: []InteractAction{{Type: "executeJavascript", Script: "window.scrollTo(0, 420); 'scrolled'"}},
			rectIDs:    []string{"hdr_btn", "f_email", "f_plan", "f_submit"},
		},
		{
			name:     "page3_cross_origin_oopif_toolbar",
			url:      "https://example.com/page3-oopif-toolbar",
			rectIDs:  []string{"tb1", "tb2", "tb3"},
			iframeID: "xfr",
		},
	}

	const vpW, vpH = 1280, 800
	var maxAbsDx, maxAbsDy int
	totalCheckedEdges := 0

	for _, pg := range pages {
		idsJSON, _ := json.Marshal(pg.rectIDs)
		rectScript := fmt.Sprintf(`JSON.stringify((%s).map(id => {
			const el = document.getElementById(id);
			const r = el.getBoundingClientRect();
			return { id, x: r.x, y: r.y, w: r.width, h: r.height };
		}))`, string(idsJSON))

		acts := append([]InteractAction(nil), pg.preActions...)
		acts = append(acts,
			InteractAction{Type: "observe", Screenshot: true},
			InteractAction{Type: "executeJavascript", Script: rectScript},
		)
		out, err := r.Execute(context.Background(), Task{
			URL:                      pg.url,
			ViewportWidth:            vpW,
			ViewportHeight:           vpH,
			WaitForMs:                200,
			IncludeActionScreenshots: true,
			Actions:                  acts,
		})
		if err != nil {
			t.Fatalf("%s Execute failed: %v", pg.name, err)
		}
		if len(out.ActionScreenshots) != 1 {
			t.Fatalf("%s expected 1 annotated screenshot, got %d", pg.name, len(out.ActionScreenshots))
		}
		rawJPG, err := base64.StdEncoding.DecodeString(out.ActionScreenshots[0])
		if err != nil {
			t.Fatalf("%s decode base64: %v", pg.name, err)
		}
		img, err := jpeg.Decode(bytes.NewReader(rawJPG))
		if err != nil {
			t.Fatalf("%s decode jpeg: %v", pg.name, err)
		}
		sx := float64(img.Bounds().Dx()) / float64(vpW)
		sy := float64(img.Bounds().Dy()) / float64(vpH)

		jsIdx := len(out.JavascriptReturns) - 1
		var rects []domRect
		if err := json.Unmarshal([]byte(fmt.Sprint(out.JavascriptReturns[jsIdx].Value)), &rects); err != nil {
			t.Fatalf("%s unmarshal rects: %v", pg.name, err)
		}

		for _, rc := range rects {
			wantRightX := int(math.Round((rc.X + rc.W) * sx))
			wantBottomY := int(math.Round((rc.Y + rc.H) * sy))
			midX := int(math.Round((rc.X + rc.W*0.65) * sx)) // right of top-left badge
			midY := int(math.Round((rc.Y + rc.H*0.65) * sy)) // below top-left badge

			bestDx := 999
			for dx := -6; dx <= 6; dx++ {
				// strokeRect draws [x1-thick, x1), so right border pixels lie around wantRightX-1.
				if isObserveStrokeRedPixel(img, wantRightX-1+dx, midY) {
					if absInt(dx) < absInt(bestDx) {
						bestDx = dx
					}
				}
			}
			bestDy := 999
			for dy := -6; dy <= 6; dy++ {
				if isObserveStrokeRedPixel(img, midX, wantBottomY-1+dy) {
					if absInt(dy) < absInt(bestDy) {
						bestDy = dy
					}
				}
			}
			if bestDx == 999 || bestDy == 999 {
				t.Fatalf("%s element #%s rect=%+v: did not find red stroke near rightX=%d or bottomY=%d (bestDx=%d bestDy=%d)",
					pg.name, rc.ID, rc, wantRightX, wantBottomY, bestDx, bestDy)
			}
			if absInt(bestDx) > maxAbsDx {
				maxAbsDx = absInt(bestDx)
			}
			if absInt(bestDy) > maxAbsDy {
				maxAbsDy = absInt(bestDy)
			}
			totalCheckedEdges++
			t.Logf("[Part E BBox %s #%s] groundTruth=(%.1f,%.1f,%.1f,%.1f) dx=%dpx dy=%dpx",
				pg.name, rc.ID, rc.X, rc.Y, rc.W, rc.H, bestDx, bestDy)
			if absInt(bestDx) > 2 || absInt(bestDy) > 2 {
				t.Errorf("%s element #%s bounding-box offset exceeded 2px: dx=%d dy=%d", pg.name, rc.ID, bestDx, bestDy)
			}
		}
	}
	t.Logf("[Part E BBox Summary] pages=3 elementsChecked=%d maxAbsDx=%dpx maxAbsDy=%dpx",
		totalCheckedEdges, maxAbsDx, maxAbsDy)

	// PART 2: 50 live Chromium runs with injected errors, timeouts, and retained sessions -> 0 leaked sessions or chrome processes.
	for i := 0; i < 50; i++ {
		switch i % 5 {
		case 0: // Normal stateless observe + click
			_, err := r.Execute(context.Background(), Task{
				URL: "https://example.com/page1-pricing", ViewportWidth: 1024, ViewportHeight: 768, WaitForMs: 20,
				Actions: []InteractAction{{Type: "observe"}, {Type: "click", Ref: 1}},
			})
			if err != nil {
				t.Fatalf("live run %d (normal) failed: %v", i, err)
			}
		case 1: // Retained session followed by explicit CloseSession
			out, err := r.Execute(context.Background(), Task{
				URL: "https://example.com/page1-pricing", KeepSession: true, WaitForMs: 20,
				Actions: []InteractAction{{Type: "observe"}},
			})
			if err != nil || out.SessionID == "" {
				t.Fatalf("live run %d (keepSession) failed: err=%v sid=%q", i, err, out.SessionID)
			}
			_, _ = r.Execute(context.Background(), Task{SessionID: out.SessionID, CloseSession: true})
		case 2: // Action error (#missing selector) without KeepSession -> must dispose tab cleanly
			_, err := r.Execute(context.Background(), Task{
				URL: "https://example.com/page1-pricing", WaitForMs: 10,
				Actions: []InteractAction{{Type: "click", Selector: "#does-not-exist"}},
			})
			if err == nil {
				t.Fatalf("live run %d expected selector error", i)
			}
		case 3: // Context timeout during slow navigation -> must dispose tab cleanly
			tCtx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
			_, _ = r.Execute(tCtx, Task{URL: "https://example.com/slow", WaitForMs: 200})
			cancel()
		case 4: // Retained session with mid-step error, then closed
			out, err := r.Execute(context.Background(), Task{
				URL: "https://example.com/page1-pricing", KeepSession: true, WaitForMs: 10,
				Actions: []InteractAction{{Type: "observe"}},
			})
			if err != nil {
				t.Fatalf("live run %d step 1 failed: %v", i, err)
			}
			_, _ = r.Execute(context.Background(), Task{
				SessionID: out.SessionID, KeepSession: true,
				Actions: []InteractAction{{Type: "click", Ref: 999}},
			})
			_, _ = r.Execute(context.Background(), Task{SessionID: out.SessionID, CloseSession: true})
		}
	}

	r.mu.Lock()
	leakedSessions := len(r.sessions)
	r.mu.Unlock()
	if leakedSessions != 0 {
		t.Fatalf("expected 0 retained browser sessions after 50 live runs, got %d", leakedSessions)
	}

	if err := r.Close(); err != nil {
		t.Fatalf("r.Close(): %v", err)
	}
	// Give OS process table up to 1s to reap exited Chromium children.
	deadline := time.Now().Add(1500 * time.Millisecond)
	afterChromePIDs := countChildChromePIDs(bin)
	for afterChromePIDs > baselineChromePIDs && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		afterChromePIDs = countChildChromePIDs(bin)
	}
	t.Logf("[Part E Live Chrome 50-run leak check] leakedSessions=%d baselineChromePIDs=%d afterCloseChromePIDs=%d",
		leakedSessions, baselineChromePIDs, afterChromePIDs)
	if afterChromePIDs > baselineChromePIDs {
		t.Fatalf("leaked %d chrome processes (baseline=%d after=%d)", afterChromePIDs-baselineChromePIDs, baselineChromePIDs, afterChromePIDs)
	}
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
