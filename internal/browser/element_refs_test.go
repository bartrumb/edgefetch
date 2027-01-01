package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// fakeCDPCall records one request the code under test sent.
type fakeCDPCall struct {
	Method string
	Params map[string]any
}

// fakeCDPTransport is an in-process cdpTransport whose replies come from handler(method, params).
type fakeCDPTransport struct {
	in      chan []byte
	done    chan struct{}
	once    sync.Once
	mu      sync.Mutex
	calls   []fakeCDPCall
	handler func(method string, params map[string]any) (any, error)
}

func newFakeCDP(t *testing.T, handler func(method string, params map[string]any) (any, error)) (*cdpConn, *fakeCDPTransport) {
	t.Helper()
	tr := &fakeCDPTransport{in: make(chan []byte, 256), done: make(chan struct{}), handler: handler}
	c := newCDPConn(tr)
	t.Cleanup(func() { _ = c.close() })
	return c, tr
}

func (f *fakeCDPTransport) readFrame() ([]byte, error) {
	select {
	case b := <-f.in:
		return b, nil
	case <-f.done:
		return nil, errors.New("closed")
	}
}

func (f *fakeCDPTransport) writeFrame(_ context.Context, payload []byte) error {
	var req struct {
		ID        int64          `json:"id"`
		SessionID string         `json:"sessionId"`
		Method    string         `json:"method"`
		Params    map[string]any `json:"params"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return err
	}
	f.mu.Lock()
	f.calls = append(f.calls, fakeCDPCall{Method: req.Method, Params: req.Params})
	f.mu.Unlock()
	res, err := f.handler(req.Method, req.Params)
	env := map[string]any{"id": req.ID, "sessionId": req.SessionID}
	if err != nil {
		env["error"] = map[string]any{"code": -32000, "message": err.Error()}
	} else {
		if res == nil {
			res = map[string]any{}
		}
		env["result"] = res
	}
	b, _ := json.Marshal(env)
	f.in <- b
	return nil
}

func (f *fakeCDPTransport) close() error {
	f.once.Do(func() { close(f.done) })
	return nil
}

func (f *fakeCDPTransport) callsTo(method string) []fakeCDPCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []fakeCDPCall
	for _, c := range f.calls {
		if c.Method == method {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeCDPTransport) sawFunction(substr string) bool {
	for _, c := range f.callsTo("Runtime.callFunctionOn") {
		if fd, _ := c.Params["functionDeclaration"].(string); strings.Contains(fd, substr) {
			return true
		}
	}
	return false
}

// snapBuilder assembles a DOMSnapshot fixture with an interned string table.
type snapBuilder struct {
	strs  []string
	index map[string]int
}

func (s *snapBuilder) id(v string) int {
	if s.index == nil {
		s.index = map[string]int{}
	}
	if i, ok := s.index[v]; ok {
		return i
	}
	s.strs = append(s.strs, v)
	s.index[v] = len(s.strs) - 1
	return len(s.strs) - 1
}

type fxNode struct {
	parent     int
	nodeType   int
	name       string
	value      string
	backend    int64
	attrs      []string
	bounds     []float64 // nil = no layout
	paint      int
	style      map[string]string
	inputVal   *string
	clickable  bool
	contentDoc int
}

func (s *snapBuilder) doc(url, frameID string, nodes []fxNode) snapDocument {
	var d snapDocument
	d.DocumentURL = s.id(url)
	d.FrameID = s.id(frameID)
	d.ContentWidth, d.ContentHeight = 1366, 3000
	for i, n := range nodes {
		d.Nodes.ParentIndex = append(d.Nodes.ParentIndex, n.parent)
		d.Nodes.NodeType = append(d.Nodes.NodeType, n.nodeType)
		d.Nodes.NodeName = append(d.Nodes.NodeName, s.id(n.name))
		d.Nodes.NodeValue = append(d.Nodes.NodeValue, s.id(n.value))
		d.Nodes.BackendNodeID = append(d.Nodes.BackendNodeID, n.backend)
		var at []int
		for _, a := range n.attrs {
			at = append(at, s.id(a))
		}
		d.Nodes.Attributes = append(d.Nodes.Attributes, at)
		if n.inputVal != nil {
			d.Nodes.InputValue.Index = append(d.Nodes.InputValue.Index, i)
			d.Nodes.InputValue.Value = append(d.Nodes.InputValue.Value, s.id(*n.inputVal))
		}
		if n.clickable {
			d.Nodes.IsClickable.Index = append(d.Nodes.IsClickable.Index, i)
		}
		if n.contentDoc > 0 {
			d.Nodes.ContentDocumentIndex.Index = append(d.Nodes.ContentDocumentIndex.Index, i)
			d.Nodes.ContentDocumentIndex.Value = append(d.Nodes.ContentDocumentIndex.Value, n.contentDoc)
		}
		if n.bounds != nil {
			st := map[string]string{"display": "block", "visibility": "visible", "opacity": "1", "position": "static",
				"pointer-events": "auto", "cursor": "auto", "background-color": "rgba(0, 0, 0, 0)", "background-image": "none"}
			for k, v := range n.style {
				st[k] = v
			}
			var sty []int
			for _, k := range observeComputedStyles {
				sty = append(sty, s.id(st[k]))
			}
			d.Layout.NodeIndex = append(d.Layout.NodeIndex, i)
			d.Layout.Styles = append(d.Layout.Styles, sty)
			d.Layout.Bounds = append(d.Layout.Bounds, n.bounds)
			d.Layout.PaintOrders = append(d.Layout.PaintOrders, n.paint)
		}
	}
	return d
}

func strp(s string) *string { return &s }

func el(parent int, name string, backend int64, bounds []float64, paint int, attrs ...string) fxNode {
	return fxNode{parent: parent, nodeType: 1, name: name, backend: backend, bounds: bounds, paint: paint, attrs: attrs}
}

func txt(parent int, v string) fxNode {
	return fxNode{parent: parent, nodeType: 3, name: "#text", value: v}
}

// observeFixture is a page with: a link, a hidden button, a zero-size input, a search box, a button covered by a
// fixed cookie banner (whose own "Accept" button stays), a pointer-cursor clickable div, a button under an opacity:0
// wrapper, an iframe with one button, an off-document link, and a password field.
func observeFixture() (*domSnapshot, map[int64]axInfo) {
	sb := &snapBuilder{}
	vis := func(n fxNode, st map[string]string) fxNode { n.style = st; return n }
	main := []fxNode{
		{parent: -1, nodeType: 9, name: "#document", backend: 1},         // 0
		el(0, "HTML", 2, []float64{0, 0, 1366, 3000}, 1),                 // 1
		el(1, "BODY", 3, []float64{0, 0, 1366, 3000}, 2),                 // 2
		el(2, "A", 10, []float64{10, 10, 80, 20}, 3, "href", "/pricing"), // 3
		txt(3, "Pricing"), // 4
		vis(el(2, "BUTTON", 11, []float64{10, 40, 80, 20}, 4), map[string]string{"visibility": "hidden"}),                                                                                 // 5
		el(2, "INPUT", 12, []float64{10, 70, 0, 0}, 5, "type", "text"),                                                                                                                    // 6
		{parent: 2, nodeType: 1, name: "INPUT", backend: 13, bounds: []float64{10, 100, 200, 30}, paint: 6, attrs: []string{"type", "text", "placeholder", "Search"}, inputVal: strp("")}, // 7
		el(2, "BUTTON", 14, []float64{10, 800, 100, 40}, 7),                                                                                                                               // 8 (covered by banner)
		vis(el(2, "DIV", 15, []float64{0, 780, 1366, 120}, 50), map[string]string{"position": "fixed", "background-color": "rgb(255, 255, 255)"}),                                         // 9 banner
		el(9, "BUTTON", 16, []float64{1200, 800, 100, 40}, 51),                                                                                                                            // 10 Accept
		txt(10, "Accept"), // 11
		{parent: 2, nodeType: 1, name: "DIV", backend: 17, bounds: []float64{10, 200, 60, 20}, paint: 8, clickable: true, style: map[string]string{"cursor": "pointer"}}, // 12 Menu
		txt(12, "Menu"), // 13
		vis(el(2, "DIV", 18, []float64{10, 300, 200, 50}, 9), map[string]string{"opacity": "0"}),                                                                                                       // 14
		el(14, "BUTTON", 19, []float64{10, 300, 100, 40}, 10),                                                                                                                                          // 15 invisible via ancestor
		{parent: 2, nodeType: 1, name: "IFRAME", backend: 20, bounds: []float64{400, 400, 300, 200}, paint: 11, contentDoc: 1},                                                                         // 16
		el(2, "A", 21, []float64{-500, 10, 80, 20}, 12, "href", "https://other.example/x"),                                                                                                             // 17 off-document
		{parent: 2, nodeType: 1, name: "INPUT", backend: 22, bounds: []float64{10, 600, 200, 30}, paint: 13, attrs: []string{"type", "password", "aria-label", "Password"}, inputVal: strp("hunter2")}, // 18
		{parent: 2, nodeType: 1, name: "INPUT", backend: 23, bounds: []float64{10, 650, 20, 20}, paint: 14, attrs: []string{"type", "checkbox", "aria-label", "Remember"}},                             // 19
	}
	child := []fxNode{
		{parent: -1, nodeType: 9, name: "#document", backend: 100},
		el(0, "HTML", 101, []float64{0, 0, 300, 200}, 1),
		el(1, "BODY", 102, []float64{0, 0, 300, 200}, 2),
		el(2, "BUTTON", 103, []float64{20, 20, 100, 30}, 3),
		txt(3, "Frame btn"),
	}
	snap := &domSnapshot{}
	snap.Documents = []snapDocument{
		sb.doc("https://shop.example/", "main-frame", main),
		sb.doc("https://shop.example/frame", "child-frame", child),
	}
	snap.Strings = sb.strs
	ax := map[int64]axInfo{
		13: {role: "textbox", name: "Search"},
		16: {role: "button", name: "Accept"},
		17: {role: "generic"},
	}
	return snap, ax
}

func TestObserveNumberingFilteringAndOcclusion(t *testing.T) {
	snap, ax := observeFixture()
	lines, refs, total := buildObservation(snap, ax, 1366, 900)
	want := []string{
		`[1] link "Pricing" -> /pricing`,
		`[2] textbox "Search" value=""`,
		`[3] button "Accept"`,
		`[4] clickable "Menu"`,
		`[5] button "Frame btn"`,
		`[6] textbox "Password" value=<hidden>`,
		`[7] checkbox "Remember" checked=false`,
	}
	if got := strings.Split(lines, "\n"); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("observe lines mismatch:\n got:\n%s\nwant:\n%s", lines, strings.Join(want, "\n"))
	}
	if total != len(want) || len(refs) != len(want) {
		t.Fatalf("total=%d refs=%d, want %d", total, len(refs), len(want))
	}
	if refs[1].backendNodeID != 10 || refs[1].frameID != "main-frame" {
		t.Fatalf("ref 1 = %+v", refs[1])
	}
	if refs[5].backendNodeID != 103 || refs[5].frameID != "child-frame" {
		t.Fatalf("iframe ref 5 = %+v", refs[5])
	}
	if strings.Contains(lines, "hunter2") {
		t.Fatal("password value leaked into observe output")
	}

	// A full-viewport fixed modal backdrop occludes everything painted before it, wherever it is on the page.
	snap2, ax2 := observeFixture()
	d := &snap2.Documents[0]
	sb := &snapBuilder{strs: snap2.Strings}
	for i, s := range snap2.Strings {
		if sb.index == nil {
			sb.index = map[string]int{}
		}
		if _, ok := sb.index[s]; !ok {
			sb.index[s] = i
		}
	}
	modal := fxNode{parent: 2, nodeType: 1, name: "DIV", backend: 90, bounds: []float64{0, 0, 1366, 900}, paint: 60,
		style: map[string]string{"position": "fixed", "background-color": "rgba(0, 0, 0, 0.5)"}}
	extra := sb.doc("https://shop.example/", "main-frame", []fxNode{modal})
	d.Nodes.ParentIndex = append(d.Nodes.ParentIndex, 2)
	d.Nodes.NodeType = append(d.Nodes.NodeType, 1)
	d.Nodes.NodeName = append(d.Nodes.NodeName, extra.Nodes.NodeName[0])
	d.Nodes.NodeValue = append(d.Nodes.NodeValue, extra.Nodes.NodeValue[0])
	d.Nodes.BackendNodeID = append(d.Nodes.BackendNodeID, 90)
	d.Nodes.Attributes = append(d.Nodes.Attributes, nil)
	d.Layout.NodeIndex = append(d.Layout.NodeIndex, len(d.Nodes.ParentIndex)-1)
	d.Layout.Styles = append(d.Layout.Styles, extra.Layout.Styles[0])
	d.Layout.Bounds = append(d.Layout.Bounds, extra.Layout.Bounds[0])
	d.Layout.PaintOrders = append(d.Layout.PaintOrders, 60)
	snap2.Strings = sb.strs
	lines2, _, total2 := buildObservation(snap2, ax2, 1366, 900)
	if total2 != 0 || !strings.Contains(lines2, "no visible interactive elements") {
		t.Fatalf("expected modal backdrop to occlude everything, got %d:\n%s", total2, lines2)
	}
}

func TestObserveCapsAt300(t *testing.T) {
	sb := &snapBuilder{}
	nodes := []fxNode{
		{parent: -1, nodeType: 9, name: "#document", backend: 1},
		el(0, "HTML", 2, []float64{0, 0, 1366, 30000}, 1),
		el(1, "BODY", 3, []float64{0, 0, 1366, 30000}, 2),
	}
	for i := 0; i < 305; i++ {
		nodes = append(nodes, el(2, "BUTTON", int64(1000+i), []float64{10, float64(10 + i*50), 80, 30}, 3+i, "aria-label", fmt.Sprintf("b%d", i)))
	}
	d := sb.doc("https://shop.example/", "main", nodes)
	d.ContentHeight = 30000
	snap := &domSnapshot{Documents: []snapDocument{d}, Strings: sb.strs}
	lines, refs, total := buildObservation(snap, nil, 1366, 900)
	if total != 305 || len(refs) != observeMaxElements {
		t.Fatalf("total=%d refs=%d", total, len(refs))
	}
	if !strings.Contains(lines, `[300] button "b299"`) || strings.Contains(lines, "[301]") || !strings.Contains(lines, "5 more interactive elements") {
		t.Fatalf("unexpected capped output tail: %q", lines[len(lines)-200:])
	}
}

// clickHandler simulates Chrome for the trusted-click path. quads/hit/connected control the branch under test.
type clickSim struct {
	quads     [][]float64
	hit       string
	connected bool
	snapshot  *domSnapshot
	ax        []map[string]any
}

func (c *clickSim) handle(method string, p map[string]any) (any, error) {
	switch method {
	case "Page.getFrameTree":
		return map[string]any{"frameTree": map[string]any{"frame": map[string]any{"id": "f-main", "url": "https://example.com/"}}}, nil
	case "Page.createIsolatedWorld":
		return map[string]any{"executionContextId": 42}, nil
	case "DOM.resolveNode":
		if bid, _ := p["backendNodeId"].(float64); bid == 404 {
			return nil, errors.New("No node with given id found")
		}
		if bid, ok := p["backendNodeId"].(float64); ok {
			return map[string]any{"object": map[string]any{"objectId": fmt.Sprintf("obj-%d", int(bid))}}, nil
		}
		return map[string]any{"object": map[string]any{"objectId": "obj-sel"}}, nil
	case "DOM.getDocument":
		return map[string]any{"root": map[string]any{"nodeId": 1}}, nil
	case "DOM.querySelector":
		if p["selector"] == "#missing" {
			return map[string]any{"nodeId": 0}, nil
		}
		return map[string]any{"nodeId": 7}, nil
	case "DOM.getContentQuads":
		return map[string]any{"quads": c.quads}, nil
	case "Runtime.callFunctionOn":
		fd, _ := p["functionDeclaration"].(string)
		switch {
		case strings.Contains(fd, "isConnected"):
			return map[string]any{"result": map[string]any{"type": "boolean", "value": c.connected}}, nil
		case strings.Contains(fd, "elementFromPoint"):
			return map[string]any{"result": map[string]any{"type": "string", "value": c.hit}}, nil
		}
		return map[string]any{"result": map[string]any{"type": "string", "value": "ok"}}, nil
	case "DOMSnapshot.captureSnapshot":
		return c.snapshot, nil
	case "Accessibility.getFullAXTree":
		return map[string]any{"nodes": c.ax}, nil
	}
	return map[string]any{}, nil
}

func newRefSession() *retainedSession {
	return &retainedSession{cdpSessionID: "s-ref", mainFrameID: "main-frame", viewportWidth: 1366, viewportHeight: 900}
}

func TestObserveThenRefClickDispatchesTrustedMouseAtQuadCentre(t *testing.T) {
	snap, _ := observeFixture()
	sim := &clickSim{
		quads:     [][]float64{{100, 200, 140, 200, 140, 220, 100, 220}},
		hit:       "hit",
		connected: true,
		snapshot:  snap,
		ax:        []map[string]any{{"backendDOMNodeId": 13, "role": map[string]any{"value": "textbox"}, "name": map[string]any{"value": "Search"}}},
	}
	cdp, tr := newFakeCDP(t, sim.handle)
	sess := newRefSession()
	r := &Renderer{}
	ctx := context.Background()

	obs, err := r.runActionStep(ctx, cdp, sess, nil, 0, InteractAction{Type: "observe"}, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("observe: %v", err)
	}
	if obs.ElementCount != 7 || !strings.HasPrefix(obs.Elements, `[1] link "Pricing" -> /pricing`) {
		t.Fatalf("observe result = %+v", obs)
	}
	if got := len(tr.callsTo("Accessibility.getFullAXTree")); got != 2 {
		t.Fatalf("expected one AX tree call per frame (2), got %d", got)
	}

	res, err := r.runActionStep(ctx, cdp, sess, nil, 1, InteractAction{Type: "click", Ref: 3, WaitMs: 1}, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("click ref: %v", err)
	}
	if res.Dispatch != "trusted" {
		t.Fatalf("dispatch = %q, want trusted", res.Dispatch)
	}
	resolves := tr.callsTo("DOM.resolveNode")
	if len(resolves) != 1 || resolves[0].Params["backendNodeId"] != float64(16) {
		t.Fatalf("ref 3 must resolve backendNodeId 16 (Accept), got %+v", resolves)
	}
	mouse := tr.callsTo("Input.dispatchMouseEvent")
	if len(mouse) != 3 {
		t.Fatalf("expected 3 mouse events, got %d", len(mouse))
	}
	for i, typ := range []string{"mouseMoved", "mousePressed", "mouseReleased"} {
		m := mouse[i].Params
		if m["type"] != typ || m["x"] != float64(120) || m["y"] != float64(210) {
			t.Fatalf("mouse event %d = %+v", i, m)
		}
		if i > 0 && (m["button"] != "left" || m["clickCount"] != float64(1)) {
			t.Fatalf("mouse event %d missing left/clickCount=1: %+v", i, m)
		}
	}
	if tr.sawFunction("this.click()") {
		t.Fatal("trusted path must not also run el.click()")
	}
	if len(tr.callsTo("DOM.scrollIntoViewIfNeeded")) != 1 {
		t.Fatal("expected DOM.scrollIntoViewIfNeeded before reading quads")
	}

	// Hover by ref moves the pointer only.
	hv, err := r.runActionStep(ctx, cdp, sess, nil, 2, InteractAction{Type: "hover", Ref: 1, WaitMs: 1}, nil, nil, nil, nil)
	if err != nil || hv.Dispatch != "trusted" {
		t.Fatalf("hover ref: %+v %v", hv, err)
	}
	if mouse := tr.callsTo("Input.dispatchMouseEvent"); len(mouse) != 4 || mouse[3].Params["type"] != "mouseMoved" {
		t.Fatalf("hover should add exactly one mouseMoved, got %d events", len(mouse))
	}

	// Fill by ref routes through Runtime.callFunctionOn with the value as an argument.
	if _, err := r.runActionStep(ctx, cdp, sess, nil, 3, InteractAction{Type: "fill", Ref: 2, Value: "shoes", WaitMs: 1}, nil, nil, nil, nil); err != nil {
		t.Fatalf("fill ref: %v", err)
	}
	var sawFill bool
	for _, c := range tr.callsTo("Runtime.callFunctionOn") {
		if fd, _ := c.Params["functionDeclaration"].(string); strings.Contains(fd, `new Event("input"`) {
			args, _ := c.Params["arguments"].([]any)
			if len(args) == 1 && args[0].(map[string]any)["value"] == "shoes" && c.Params["objectId"] == "obj-13" {
				sawFill = true
			}
		}
	}
	if !sawFill {
		t.Fatal("fill by ref did not set value on backendNodeId 13")
	}
}

func TestClickFallsBackToSyntheticClick(t *testing.T) {
	cases := map[string]*clickSim{
		"no quads":     {quads: nil, hit: "hit", connected: true},
		"zero size":    {quads: [][]float64{{5, 5, 5, 5, 5, 5, 5, 5}}, hit: "hit", connected: true},
		"occluded":     {quads: [][]float64{{0, 0, 10, 0, 10, 10, 0, 10}}, hit: "occluded", connected: true},
		"off viewport": {quads: [][]float64{{0, 2000, 10, 2000, 10, 2010, 0, 2010}}, hit: "hit", connected: true},
	}
	for name, sim := range cases {
		t.Run(name, func(t *testing.T) {
			cdp, tr := newFakeCDP(t, sim.handle)
			sess := newRefSession()
			sess.setElementRefs(map[int]elementRef{1: {backendNodeID: 42, frameID: "main-frame"}})
			res, err := (&Renderer{}).runActionStep(context.Background(), cdp, sess, nil, 0, InteractAction{Type: "click", Ref: 1, WaitMs: 1}, nil, nil, nil, nil)
			if err != nil {
				t.Fatalf("click: %v", err)
			}
			if res.Dispatch != "synthetic" {
				t.Fatalf("dispatch = %q, want synthetic", res.Dispatch)
			}
			if n := len(tr.callsTo("Input.dispatchMouseEvent")); n != 0 {
				t.Fatalf("expected no trusted mouse events, got %d", n)
			}
			if !tr.sawFunction("this.click()") {
				t.Fatal("expected el.click() fallback via Runtime.callFunctionOn")
			}
		})
	}

	// Selector click resolved through DOM.querySelector also uses the trusted path; a missing node is reported.
	sim := &clickSim{quads: [][]float64{{0, 0, 10, 0, 10, 10, 0, 10}}, hit: "hit", connected: true}
	cdp, tr := newFakeCDP(t, sim.handle)
	sess := newRefSession()
	res, err := (&Renderer{}).runActionStep(context.Background(), cdp, sess, nil, 0, InteractAction{Type: "click", Selector: "#go", WaitMs: 1}, nil, nil, nil, nil)
	if err != nil || res.Dispatch != "trusted" || len(tr.callsTo("Input.dispatchMouseEvent")) != 3 {
		t.Fatalf("selector click: %+v %v", res, err)
	}
	if _, err := (&Renderer{}).runActionStep(context.Background(), cdp, sess, nil, 1, InteractAction{Type: "click", Selector: "#missing", WaitMs: 1}, nil, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "selector_not_found") {
		t.Fatalf("expected selector_not_found, got %v", err)
	}

	// When the CDP DOM domain is unavailable the original Runtime.evaluate el.click() path still runs.
	cdpLegacy, trLegacy := newFakeCDP(t, func(method string, p map[string]any) (any, error) {
		if method == "Runtime.evaluate" {
			if expr, _ := p["expression"].(string); strings.Contains(expr, "el.click()") {
				return map[string]any{"result": map[string]any{"type": "string", "value": "ok"}}, nil
			}
		}
		return map[string]any{}, nil
	})
	res, err = (&Renderer{}).runActionStep(context.Background(), cdpLegacy, newRefSession(), nil, 0, InteractAction{Type: "click", Selector: "#go", WaitMs: 1}, nil, nil, nil, nil)
	if err != nil || res.Dispatch != "synthetic" || len(trLegacy.callsTo("Input.dispatchMouseEvent")) != 0 {
		t.Fatalf("legacy selector click: %+v %v", res, err)
	}
}

func TestStaleRefReturnsRecoverableError(t *testing.T) {
	sim := &clickSim{quads: [][]float64{{0, 0, 10, 0, 10, 10, 0, 10}}, hit: "hit", connected: true}
	r := &Renderer{}
	ctx := context.Background()
	click := func(sess *retainedSession, cdp *cdpConn, ref int) error {
		_, err := r.runActionStep(ctx, cdp, sess, nil, 0, InteractAction{Type: "click", Ref: ref, WaitMs: 1}, nil, nil, nil, nil)
		return err
	}

	// Never observed.
	cdp, tr := newFakeCDP(t, sim.handle)
	if err := click(newRefSession(), cdp, 1); !errors.Is(err, ErrStaleRef) || !strings.Contains(err.Error(), "stale_ref: call observe again") {
		t.Fatalf("unobserved ref: %v", err)
	}

	// Top-level navigation clears every ref before any CDP lookup happens.
	sess := newRefSession()
	sess.setElementRefs(map[int]elementRef{1: {backendNodeID: 42, frameID: "main-frame"}, 2: {backendNodeID: 43, frameID: "child-frame"}, 3: {backendNodeID: 44, frameID: "main-frame"}})
	sess.noteFrameNavigated(json.RawMessage(`{"frame":{"id":"child-frame","parentId":"main-frame","url":"https://shop.example/f2"}}`))
	if err := click(sess, cdp, 2); !errors.Is(err, ErrStaleRef) {
		t.Fatalf("child-frame ref after frame navigation: %v", err)
	}
	if err := click(sess, cdp, 1); err != nil {
		t.Fatalf("main-frame ref must survive a child-frame navigation: %v", err)
	}
	sess.noteFrameNavigated(json.RawMessage(`{"frame":{"id":"main-frame","loaderId":"l2","url":"https://shop.example/next"}}`))
	before := len(tr.callsTo("DOM.resolveNode"))
	if err := click(sess, cdp, 3); !errors.Is(err, ErrStaleRef) {
		t.Fatalf("ref after navigation: %v", err)
	}
	if len(tr.callsTo("DOM.resolveNode")) != before || len(tr.callsTo("Input.dispatchMouseEvent")) != 3 {
		t.Fatal("stale ref must not touch the page")
	}

	// Node gone (resolveNode error) or detached (isConnected=false) is stale, never retargeted.
	sess.setElementRefs(map[int]elementRef{1: {backendNodeID: 404, frameID: "main-frame"}})
	if err := click(sess, cdp, 1); !errors.Is(err, ErrStaleRef) {
		t.Fatalf("unresolvable node: %v", err)
	}
	detached := &clickSim{quads: sim.quads, hit: "hit", connected: false}
	cdpD, trD := newFakeCDP(t, detached.handle)
	sess.setElementRefs(map[int]elementRef{1: {backendNodeID: 42, frameID: "main-frame"}})
	if err := click(sess, cdpD, 1); !errors.Is(err, ErrStaleRef) {
		t.Fatalf("detached node: %v", err)
	}
	if len(trD.callsTo("Input.dispatchMouseEvent")) != 0 || trD.sawFunction("this.click()") {
		t.Fatal("detached node must not be clicked")
	}
	// Ref outside the last observe's range, and fill/press/scroll/hover with stale refs.
	if err := click(sess, cdpD, 99); !errors.Is(err, ErrStaleRef) {
		t.Fatalf("unknown ref: %v", err)
	}
	for _, typ := range []string{"fill", "write", "press", "scroll", "hover"} {
		_, err := r.runActionStep(ctx, cdpD, sess, nil, 0, InteractAction{Type: typ, Ref: 99, WaitMs: 1}, nil, nil, nil, nil)
		if !errors.Is(err, ErrStaleRef) {
			t.Fatalf("%s with stale ref: %v", typ, err)
		}
	}
}

func TestObservePrioritizesViewportWhenScrolledPastCapAndSupportsSelectorScope(t *testing.T) {
	sb := &snapBuilder{}
	nodes := []fxNode{
		{parent: -1, nodeType: 9, name: "#document", backend: 1},
		el(0, "HTML", 2, []float64{0, 0, 1366, 20000}, 1),
		el(1, "BODY", 3, []float64{0, 0, 1366, 20000}, 2),
		el(2, "DIV", 4, []float64{0, 0, 1366, 15000}, 3, "id", "top-list"),
	}
	// 320 buttons inside #top-list at y = 10..12810.
	for i := 0; i < 320; i++ {
		idx := len(nodes)
		nodes = append(nodes, el(3, "BUTTON", int64(1000+i), []float64{10, float64(10 + i*40), 120, 30}, 4+i))
		nodes = append(nodes, txt(idx, fmt.Sprintf("Top %d", i)))
	}
	// A #filters container near the bottom at y = 16000 with 2 target buttons past index 300.
	filterDiv := len(nodes)
	nodes = append(nodes, el(2, "SECTION", 5000, []float64{0, 16000, 1366, 400}, 500, "id", "filters", "class", "panel"))
	btnA := len(nodes)
	nodes = append(nodes, el(filterDiv, "BUTTON", 5001, []float64{10, 16020, 120, 30}, 501))
	nodes = append(nodes, txt(btnA, "Apply Filter"))
	btnB := len(nodes)
	nodes = append(nodes, el(filterDiv, "BUTTON", 5002, []float64{150, 16060, 120, 30}, 502))
	nodes = append(nodes, txt(btnB, "Reset Filter"))

	doc := sb.doc("https://shop.example/catalog", "main-frame", nodes)
	doc.ContentHeight = 20000
	doc.ScrollOffsetY = 15950 // scrolled directly onto #filters
	snap := &domSnapshot{Documents: []snapDocument{doc}, Strings: sb.strs}

	// 1. Scrolled observe (>300 total) must include viewport elements past index 300 in ascending document order.
	lines, refs, _, total := buildObservationWithOptions(snap, nil, nil, 1366, 900, "", nil, false)
	if total != 322 || len(refs) != 300 {
		t.Fatalf("scrolled observe total=%d refs=%d, want 322/300", total, len(refs))
	}
	if !strings.Contains(lines, `"Apply Filter"`) || !strings.Contains(lines, `"Reset Filter"`) {
		t.Fatalf("scrolled observe missed in-viewport elements past DOM index 300:\n%s", lines[max(0, len(lines)-400):])
	}
	if !strings.Contains(lines, "selector on observe") {
		t.Fatalf("expected updated truncation hint mentioning selector, got tail:\n%s", lines[max(0, len(lines)-200):])
	}
	if strings.Index(lines, `"Apply Filter"`) > strings.Index(lines, `"Reset Filter"`) {
		t.Fatalf("viewport-prioritized elements must stay in document order")
	}

	// 2. Selector-scoped observe (#filters) returns only the 2 buttons inside #filters.
	scopedLines, scopedRefs, _, scopedTotal := buildObservationWithOptions(snap, nil, nil, 1366, 900, "#filters", nil, false)
	if scopedTotal != 2 || len(scopedRefs) != 2 {
		t.Fatalf("selector #filters observe total=%d refs=%d, want 2/2; lines=%s", scopedTotal, len(scopedRefs), scopedLines)
	}
	if !strings.Contains(scopedLines, `[1] button "Apply Filter"`) || !strings.Contains(scopedLines, `[2] button "Reset Filter"`) {
		t.Fatalf("unexpected selector-scoped lines:\n%s", scopedLines)
	}

	// 3. CDP DOM.querySelectorAll path in observePage resolves container backendNodeId and scopes observe.
	cdp, tr := newFakeCDP(t, func(method string, params map[string]any) (any, error) {
		switch method {
		case "DOMSnapshot.captureSnapshot":
			return snap, nil
		case "Accessibility.getFullAXTree":
			return map[string]any{"nodes": []any{}}, nil
		case "DOM.getDocument":
			return map[string]any{"root": map[string]any{"nodeId": 1}}, nil
		case "DOM.querySelectorAll":
			if params["selector"] == "section.panel" {
				return map[string]any{"nodeIds": []int64{42}}, nil
			}
			return map[string]any{"nodeIds": []int64{}}, nil
		case "DOM.describeNode":
			return map[string]any{"node": map[string]any{"backendNodeId": 5000}}, nil
		}
		return map[string]any{}, nil
	})
	sess := newRefSession()
	cdpLines, _, cdpTotal, err := observePage(context.Background(), cdp, sess, "section.panel")
	if err != nil || cdpTotal != 2 || !strings.Contains(cdpLines, `"Apply Filter"`) {
		t.Fatalf("CDP selector observe failed: total=%d err=%v lines=%s", cdpTotal, err, cdpLines)
	}
	if len(tr.callsTo("DOM.querySelectorAll")) != 1 {
		t.Fatalf("expected 1 DOM.querySelectorAll call, got %d", len(tr.callsTo("DOM.querySelectorAll")))
	}

	// 4. Verify select/fill scripts sync option `selected` attribute for serialized HTML.
	if !strings.Contains(fillObjectFn, `toggleAttribute("selected"`) {
		t.Fatalf("fillObjectFn must sync option selected attribute")
	}
}
