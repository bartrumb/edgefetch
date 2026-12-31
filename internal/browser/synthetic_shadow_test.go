package browser

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// syntheticShadowPage emulates LWC synthetic shadow (Salesforce Experience Cloud, e.g. help.salesforce.com
// <c-hc-knowledge-article>): the host's shadowRoot is a DocumentFragment-backed object whose real DOM is empty,
// its content is reachable only through the root's own childNodes/querySelector accessors, and the page patches
// Node.prototype.childNodes so the host reports no children. It also holds a native open shadow root whose
// content appears only after a delay, to exercise shadow-piercing waitSelector.
const syntheticShadowPage = `<!doctype html><html><head><title>Synthetic Shadow Check</title></head><body>
<main>
	<h1>Light DOM Heading</h1>
	<c-synthetic-article id="synthetic-host"><div class="article-headers">Resolution</div><div class="article-content"><p>SYNTHETIC_SHADOW_ARTICLE_BODY</p></div></c-synthetic-article>
	<div id="native-host"></div>
</main>
<script>
(() => {
	const nativeCN = Object.getOwnPropertyDescriptor(Node.prototype, "childNodes").get;
	const nativeSR = Object.getOwnPropertyDescriptor(Element.prototype, "shadowRoot").get;
	const host = document.getElementById("synthetic-host");
	const owner = new WeakMap();
	const proto = Object.create(DocumentFragment.prototype);
	Object.defineProperty(proto, "childNodes", { configurable: true, get() { return nativeCN.call(owner.get(this)); } });
	proto.querySelector = function (s) { return owner.get(this).querySelector(s); };
	proto.querySelectorAll = function (s) { return owner.get(this).querySelectorAll(s); };
	const root = document.createDocumentFragment();
	Object.setPrototypeOf(root, proto);
	owner.set(root, host);
	const emptyKids = document.createDocumentFragment().childNodes;
	Object.defineProperty(Node.prototype, "childNodes", { configurable: true, get() { return this === host ? emptyKids : nativeCN.call(this); } });
	Object.defineProperty(Element.prototype, "shadowRoot", { configurable: true, get() { return this === host ? root : nativeSR.call(this); } });

	const native = document.getElementById("native-host").attachShadow({ mode: "open" });
	native.innerHTML = "<p>NATIVE_SHADOW_" + "EARLY</p>";
	setTimeout(() => {
		const p = document.createElement("p");
		p.className = "late-native-shadow";
		p.textContent = "NATIVE_SHADOW_" + "LATE";
		native.appendChild(p);
	}, 400);
})();
</script>
</body></html>`

// Regression: help.salesforce.com rendered with rendered:true but only the JSON-LD teaser because the DOM
// serializer read shadow-root children through the (LWC-patched) Node.prototype.childNodes getter, which returns
// the empty native fragment of a synthetic shadow root. Waiting longer never helped. The serializer must also
// fall back to the root's own childNodes, and waitSelector must see content inside open shadow roots.
func TestLiveChromiumSerializesSyntheticShadowRootsAndPiercesShadowForWaitSelectorIfInstalled(t *testing.T) {
	t.Parallel()
	bin := FindChromeBinary()
	if bin == "" {
		t.Skip("no local Chrome/Chromium binary installed")
	}
	acquireLiveChromeSlot(t)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(syntheticShadowPage))
	}))
	defer srv.Close()

	srvAddr := srv.Listener.Addr().String()
	r := NewRenderer(bin, func(_ *url.URL) error { return nil }, "EdgeFetch-Test/2.8.31", 1, nil)
	r.SetAllowNoSandbox(true)
	r.extraFlags = []string{"--ignore-certificate-errors"}
	r.proxyDial = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srvAddr)
	}
	defer func() { _ = r.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	// A selector that exists only inside a (late-populated) native shadow root must satisfy a bounded wait
	// action; document.querySelector alone never sees it and the action would fail with a timeout.
	out, err := r.Execute(ctx, Task{
		URL:       "https://example.com/article",
		WaitForMs: 50,
		Actions:   []InteractAction{{Type: "wait", Selector: ".late-native-shadow", WaitMs: 5000}},
	})
	if err != nil {
		if strings.Contains(err.Error(), "sandbox") {
			t.Skipf("skipping live Chromium sandbox constraint: %v", err)
		}
		t.Fatalf("Execute with shadow-root wait selector failed: %v", err)
	}
	for _, want := range []string{"Light DOM Heading", "SYNTHETIC_SHADOW_ARTICLE_BODY", "NATIVE_SHADOW_EARLY", "NATIVE_SHADOW_LATE"} {
		if !strings.Contains(out.HTML, want) {
			t.Fatalf("rendered HTML missing %q:\n%s", want, out.HTML)
		}
	}
	// The fallback must not double-serialize native shadow roots or synthetic hosts.
	for _, once := range []string{"SYNTHETIC_SHADOW_ARTICLE_BODY", "NATIVE_SHADOW_EARLY"} {
		if n := strings.Count(out.HTML, once); n != 1 {
			t.Fatalf("expected %q exactly once, got %d:\n%s", once, n, out.HTML)
		}
	}
	// In an isolated world, main-world synthetic shadow prototype patches do not hide light-DOM children,
	// while native open shadow roots still serialize inside <div data-shadow-root="open">.
	if !strings.Contains(out.HTML, `<c-synthetic-article id="synthetic-host"><div class="article-headers">`) {
		t.Fatalf("synthetic shadow content missing under host:\n%s", out.HTML)
	}
	if !strings.Contains(out.HTML, `<div id="native-host"><div data-shadow-root="open">`) {
		t.Fatalf("native open shadow root not wrapped in data-shadow-root:\n%s", out.HTML)
	}
}
