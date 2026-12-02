package browser

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode"
)

const (
	observeMaxElements   = 300
	observeMaxFrameDepth = 3
	observeMaxAXFrames   = 8
	observeMaxOverlays   = 256
	observeNameRunes     = 80
	observeTextScanNodes = 2000
)

// observeComputedStyles is the computed-style projection requested from DOMSnapshot.captureSnapshot; indices below
// must match its order.
var observeComputedStyles = []string{"display", "visibility", "opacity", "position", "pointer-events", "cursor", "background-color", "background-image"}

const (
	styVisibility = 1
	styOpacity    = 2
	styPosition   = 3
	styPointer    = 4
	styCursor     = 5
	styBgColor    = 6
	styBgImage    = 7
)

var observeInteractiveRoles = map[string]bool{
	"button": true, "link": true, "checkbox": true, "radio": true, "switch": true, "tab": true,
	"menuitem": true, "menuitemcheckbox": true, "menuitemradio": true, "option": true, "combobox": true,
	"textbox": true, "searchbox": true, "slider": true, "spinbutton": true, "treeitem": true, "listbox": true,
}

type snapRareString struct {
	Index []int `json:"index"`
	Value []int `json:"value"`
}

// snapRareString also models RareIntegerData (same index/value shape).
type snapRareBool struct {
	Index []int `json:"index"`
}

type snapDocument struct {
	DocumentURL int `json:"documentURL"`
	FrameID     int `json:"frameId"`
	Nodes       struct {
		ParentIndex          []int          `json:"parentIndex"`
		NodeType             []int          `json:"nodeType"`
		NodeName             []int          `json:"nodeName"`
		NodeValue            []int          `json:"nodeValue"`
		BackendNodeID        []int64        `json:"backendNodeId"`
		Attributes           [][]int        `json:"attributes"`
		InputValue           snapRareString `json:"inputValue"`
		InputChecked         snapRareBool   `json:"inputChecked"`
		IsClickable          snapRareBool   `json:"isClickable"`
		ContentDocumentIndex snapRareString `json:"contentDocumentIndex"`
	} `json:"nodes"`
	Layout struct {
		NodeIndex   []int       `json:"nodeIndex"`
		Styles      [][]int     `json:"styles"`
		Bounds      [][]float64 `json:"bounds"`
		PaintOrders []int       `json:"paintOrders"`
	} `json:"layout"`
	ScrollOffsetX float64 `json:"scrollOffsetX"`
	ScrollOffsetY float64 `json:"scrollOffsetY"`
	ContentWidth  float64 `json:"contentWidth"`
	ContentHeight float64 `json:"contentHeight"`
}

type domSnapshot struct {
	Documents []snapDocument `json:"documents"`
	Strings   []string       `json:"strings"`
}

type axValue struct {
	Value any `json:"value"`
}

type axNode struct {
	Ignored          bool     `json:"ignored"`
	Role             *axValue `json:"role"`
	Name             *axValue `json:"name"`
	Value            *axValue `json:"value"`
	BackendDOMNodeID int64    `json:"backendDOMNodeId"`
	Properties       []struct {
		Name  string  `json:"name"`
		Value axValue `json:"value"`
	} `json:"properties"`
}

type axInfo struct {
	role, name, value string
	disabled          bool
	checked           string
}

type observedElement struct {
	ref         elementRef
	role, name  string
	value, href string
	checked     string
	disabled    bool
	password    bool
	showValue   bool
	x, y, w, h  float64
}

type observeOverlay struct {
	idx          int
	paint        int
	x, y, w, h   float64
	fullViewport bool
}

type oopifSnapshot struct {
	cdpSessionID string
	frameID      string
	snap         *domSnapshot
	ax           map[int64]axInfo
}

// observeBuilder walks a DOMSnapshot (main document first, child frames inline at their <iframe>) and collects
// visible, unoccluded interactive elements in document order.
type observeBuilder struct {
	snap     *domSnapshot
	ax       map[int64]axInfo
	oopifs   map[int64]*oopifSnapshot
	mainURL  *url.URL
	vpW, vpH float64
	mainEnd  []int
	overlays []observeOverlay
	out      []observedElement
	total    int
}

func (b *observeBuilder) str(i int) string {
	if i < 0 || i >= len(b.snap.Strings) {
		return ""
	}
	return b.snap.Strings[i]
}

func rareStringMap(r snapRareString) map[int]int {
	m := make(map[int]int, len(r.Index))
	for k, ni := range r.Index {
		if k < len(r.Value) {
			m[ni] = r.Value[k]
		}
	}
	return m
}

func rareBoolSet(r snapRareBool) map[int]bool {
	m := make(map[int]bool, len(r.Index))
	for _, ni := range r.Index {
		m[ni] = true
	}
	return m
}

// subtreeEnds returns, for pre-ordered nodes, the largest index inside each node's subtree (linear time).
func subtreeEnds(parent []int) []int {
	end := make([]int, len(parent))
	for i := range end {
		end[i] = i
	}
	for i := len(parent) - 1; i > 0; i-- {
		if p := parent[i]; p >= 0 && p < i && end[i] > end[p] {
			end[p] = end[i]
		}
	}
	return end
}

func (b *observeBuilder) attrs(d *snapDocument, i int) map[string]string {
	if i >= len(d.Nodes.Attributes) {
		return nil
	}
	flat := d.Nodes.Attributes[i]
	m := make(map[string]string, len(flat)/2)
	for k := 0; k+1 < len(flat); k += 2 {
		m[strings.ToLower(b.str(flat[k]))] = b.str(flat[k+1])
	}
	return m
}

func (b *observeBuilder) style(d *snapDocument, li, idx int) string {
	if li < 0 || li >= len(d.Layout.Styles) || idx >= len(d.Layout.Styles[li]) {
		return ""
	}
	return b.str(d.Layout.Styles[li][idx])
}

func transparentColor(c string) bool {
	c = strings.ReplaceAll(strings.TrimSpace(strings.ToLower(c)), " ", "")
	return c == "" || c == "transparent" || strings.HasPrefix(c, "rgba(") && strings.HasSuffix(c, ",0)")
}

func tagRole(tag string, a map[string]string) string {
	switch tag {
	case "a":
		return "link"
	case "button", "summary":
		return "button"
	case "select":
		if _, ok := a["multiple"]; ok {
			return "listbox"
		}
		return "combobox"
	case "textarea":
		return "textbox"
	case "input":
		switch strings.ToLower(strings.TrimSpace(a["type"])) {
		case "checkbox", "radio":
			return strings.ToLower(strings.TrimSpace(a["type"]))
		case "button", "submit", "reset", "image":
			return "button"
		case "range":
			return "slider"
		case "number":
			return "spinbutton"
		case "search":
			return "searchbox"
		case "file":
			return "file"
		}
		return "textbox"
	}
	if ce, ok := a["contenteditable"]; ok && !strings.EqualFold(ce, "false") {
		return "textbox"
	}
	return ""
}

func strongInteractive(tag string, a map[string]string, axRole string) bool {
	switch tag {
	case "a":
		_, ok := a["href"]
		return ok
	case "button", "select", "textarea", "summary":
		return true
	case "input":
		return !strings.EqualFold(strings.TrimSpace(a["type"]), "hidden")
	case "option":
		return false
	}
	if observeInteractiveRoles[strings.ToLower(strings.TrimSpace(a["role"]))] || observeInteractiveRoles[axRole] {
		return true
	}
	if ce, ok := a["contenteditable"]; ok && !strings.EqualFold(ce, "false") {
		return true
	}
	if ti, ok := a["tabindex"]; ok {
		if n, err := strconv.Atoi(strings.TrimSpace(ti)); err == nil && n >= 0 {
			return true
		}
	}
	return false
}

// cleanObserveText collapses whitespace/control characters and truncates to maxRunes.
func cleanObserveText(s string, maxRunes int) string {
	var sb strings.Builder
	space := false
	n := 0
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			space = sb.Len() > 0
			continue
		}
		if space {
			sb.WriteByte(' ')
			n++
			space = false
		}
		if r == '"' {
			r = '\''
		}
		if n >= maxRunes {
			sb.WriteString("…")
			break
		}
		sb.WriteRune(r)
		n++
	}
	return sb.String()
}

func (b *observeBuilder) subtreeText(d *snapDocument, i int, end []int) string {
	var sb strings.Builder
	last := end[i]
	if last-i > observeTextScanNodes {
		last = i + observeTextScanNodes
	}
	for k := i + 1; k <= last && k < len(d.Nodes.NodeType); k++ {
		if d.Nodes.NodeType[k] == 3 && k < len(d.Nodes.NodeValue) {
			sb.WriteString(b.str(d.Nodes.NodeValue[k]))
			sb.WriteByte(' ')
			if sb.Len() > 4*observeNameRunes {
				break
			}
		}
	}
	return sb.String()
}

func (b *observeBuilder) displayHref(docURL *url.URL, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(strings.ToLower(raw), "javascript:") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return cleanObserveText(raw, 120)
	}
	if docURL != nil {
		u = docURL.ResolveReference(u)
	}
	out := u.String()
	if b.mainURL != nil && strings.EqualFold(u.Scheme, b.mainURL.Scheme) && strings.EqualFold(u.Host, b.mainURL.Host) {
		out = u.EscapedPath()
		if out == "" {
			out = "/"
		}
		if u.RawQuery != "" {
			out += "?" + u.RawQuery
		}
		if u.Fragment != "" {
			out += "#" + u.EscapedFragment()
		}
	}
	return cleanObserveText(out, 120)
}

// collectOverlays records positioned (fixed/absolute), painted, hit-testable boxes of the main document that can
// occlude earlier-painted content (cookie banners, modal backdrops).
func (b *observeBuilder) collectOverlays(d *snapDocument, hidden []bool) {
	for li, ni := range d.Layout.NodeIndex {
		if len(b.overlays) >= observeMaxOverlays {
			return
		}
		if ni < 0 || ni >= len(hidden) || d.Nodes.NodeType[ni] != 1 || hidden[ni] || li >= len(d.Layout.PaintOrders) || li >= len(d.Layout.Bounds) {
			continue
		}
		pos := b.style(d, li, styPosition)
		if pos != "fixed" && pos != "absolute" {
			continue
		}
		if b.style(d, li, styVisibility) != "visible" || b.style(d, li, styPointer) == "none" {
			continue
		}
		bgImg := b.style(d, li, styBgImage)
		if transparentColor(b.style(d, li, styBgColor)) && (bgImg == "" || bgImg == "none") {
			continue
		}
		bd := d.Layout.Bounds[li]
		if len(bd) < 4 || bd[2] < 1 || bd[3] < 1 {
			continue
		}
		o := observeOverlay{idx: ni, paint: d.Layout.PaintOrders[li], x: bd[0], y: bd[1], w: bd[2], h: bd[3]}
		o.fullViewport = pos == "fixed" && b.vpW > 0 && b.vpH > 0 && bd[2] >= 0.9*b.vpW && bd[3] >= 0.9*b.vpH
		b.overlays = append(b.overlays, o)
	}
}

// occluded reports whether every sampled point of the box is covered by a later-painted, unrelated overlay.
func (b *observeBuilder) occluded(anchor, paint int, x, y, w, h float64) bool {
	if len(b.overlays) == 0 {
		return false
	}
	pts := [5][2]float64{
		{x + w/2, y + h/2},
		{x + w*0.25, y + h*0.25}, {x + w*0.75, y + h*0.25},
		{x + w*0.25, y + h*0.75}, {x + w*0.75, y + h*0.75},
	}
	for _, pt := range pts {
		covered := false
		for _, o := range b.overlays {
			if o.paint <= paint {
				continue
			}
			if (o.idx <= anchor && anchor <= b.mainEnd[o.idx]) || (anchor < o.idx && o.idx <= b.mainEnd[anchor]) {
				continue // ancestor or descendant of the element (or its iframe)
			}
			if o.fullViewport || (pt[0] >= o.x && pt[0] <= o.x+o.w && pt[1] >= o.y && pt[1] <= o.y+o.h) {
				covered = true
				break
			}
		}
		if !covered {
			return false
		}
	}
	return true
}

// walk visits document docIdx in pre-order. ox/oy translate its coordinates into the main document; for child
// documents anchor/paint are the hosting <iframe>'s main-document node index and paint order.
func (b *observeBuilder) walk(docIdx, depth int, ox, oy float64, anchor, anchorPaint int, seen map[int]bool) {
	if docIdx < 0 || docIdx >= len(b.snap.Documents) || seen[docIdx] {
		return
	}
	seen[docIdx] = true
	d := &b.snap.Documents[docIdx]
	n := len(d.Nodes.ParentIndex)
	if len(d.Nodes.NodeType) < n || len(d.Nodes.NodeName) < n || len(d.Nodes.BackendNodeID) < n {
		return
	}
	isMain := depth == 0
	end := subtreeEnds(d.Nodes.ParentIndex)
	if isMain {
		b.mainEnd = end
	}
	layoutOf := make([]int, n)
	for i := range layoutOf {
		layoutOf[i] = -1
	}
	for li, ni := range d.Layout.NodeIndex {
		if ni >= 0 && ni < n && layoutOf[ni] < 0 {
			layoutOf[ni] = li
		}
	}
	hidden := make([]bool, n)
	inStrong := make([]bool, n)
	strong := make([]bool, n)
	for i := 0; i < n; i++ {
		if p := d.Nodes.ParentIndex[i]; p >= 0 && p < i {
			hidden[i] = hidden[p]
			inStrong[i] = inStrong[p] || strong[p]
		}
		if li := layoutOf[i]; li >= 0 && b.style(d, li, styOpacity) == "0" {
			hidden[i] = true
		}
		if d.Nodes.NodeType[i] == 1 {
			tag := strings.ToLower(b.str(d.Nodes.NodeName[i]))
			strong[i] = strongInteractive(tag, b.attrs(d, i), b.ax[d.Nodes.BackendNodeID[i]].role)
		}
	}
	if isMain {
		b.collectOverlays(d, hidden)
	}
	frameID := b.str(d.FrameID)
	var docURL *url.URL
	if u, err := url.Parse(b.str(d.DocumentURL)); err == nil {
		docURL = u
	}
	inputValue := rareStringMap(d.Nodes.InputValue)
	checked := rareBoolSet(d.Nodes.InputChecked)
	clickable := rareBoolSet(d.Nodes.IsClickable)
	contentDoc := rareStringMap(d.Nodes.ContentDocumentIndex)

	for i := 0; i < n; i++ {
		if d.Nodes.NodeType[i] != 1 {
			continue
		}
		li := layoutOf[i]
		if li < 0 || hidden[i] || li >= len(d.Layout.Bounds) || len(d.Layout.Bounds[li]) < 4 {
			continue
		}
		bd := d.Layout.Bounds[li]
		x, y, w, h := bd[0]+ox, bd[1]+oy, bd[2], bd[3]
		paint := anchorPaint
		elAnchor := anchor
		if isMain {
			elAnchor = i
			if li < len(d.Layout.PaintOrders) {
				paint = d.Layout.PaintOrders[li]
			}
		}
		visible := b.style(d, li, styVisibility) == "visible" && w >= 1 && h >= 1 && x+w > 0 && y+h > 0
		if visible && isMain && d.ContentWidth > 0 && d.ContentHeight > 0 && (x >= d.ContentWidth || y >= d.ContentHeight) {
			visible = false
		}
		tag := strings.ToLower(b.str(d.Nodes.NodeName[i]))
		a := b.attrs(d, i)
		weak := !strong[i] && clickable[i] && !inStrong[i] && b.style(d, li, styCursor) == "pointer"
		if visible && (strong[i] || weak) {
			isField := tag == "input" || tag == "textarea" || tag == "select"
			if b.style(d, li, styPointer) == "none" && !isField {
				visible = false
			}
			if visible && b.occluded(elAnchor, paint, x, y, w, h) {
				visible = false
			}
			if visible {
				b.total++
				if len(b.out) < observeMaxElements {
					b.out = append(b.out, b.describe(d, i, tag, a, end, docURL, frameID, inputValue, checked, weak, x, y, w, h))
				}
			}
		}
		if cd, ok := contentDoc[i]; ok && depth+1 < observeMaxFrameDepth && w >= 1 && h >= 1 && b.style(d, li, styVisibility) == "visible" {
			if cd >= 0 && cd < len(b.snap.Documents) {
				child := &b.snap.Documents[cd]
				childAnchor, childPaint := anchor, anchorPaint
				if isMain {
					childAnchor, childPaint = i, paint
				}
				b.walk(cd, depth+1, x-child.ScrollOffsetX, y-child.ScrollOffsetY, childAnchor, childPaint, seen)
			}
		} else if tag == "iframe" && len(b.oopifs) > 0 && depth+1 < observeMaxFrameDepth && w >= 1 && h >= 1 && b.style(d, li, styVisibility) == "visible" {
			bid := d.Nodes.BackendNodeID[i]
			if oopif := b.oopifs[bid]; oopif != nil && oopif.snap != nil && len(oopif.snap.Documents) > 0 {
				childDoc := &oopif.snap.Documents[0]
				childAnchor, childPaint := anchor, anchorPaint
				if isMain {
					childAnchor, childPaint = i, paint
				}
				cb := &observeBuilder{
					snap:     oopif.snap,
					ax:       oopif.ax,
					mainURL:  b.mainURL,
					vpW:      b.vpW,
					vpH:      b.vpH,
					mainEnd:  b.mainEnd,
					overlays: b.overlays,
				}
				cb.walk(0, depth+1, x-childDoc.ScrollOffsetX, y-childDoc.ScrollOffsetY, childAnchor, childPaint, make(map[int]bool, len(oopif.snap.Documents)))
				b.total += cb.total
				for _, cel := range cb.out {
					if len(b.out) >= observeMaxElements {
						break
					}
					cel.ref.cdpSessionID = oopif.cdpSessionID
					cel.ref.iframeBackendNodeID = bid
					if cel.ref.frameID == "" {
						cel.ref.frameID = oopif.frameID
					}
					b.out = append(b.out, cel)
				}
			}
		}
	}
}

func (b *observeBuilder) describe(d *snapDocument, i int, tag string, a map[string]string, end []int, docURL *url.URL, frameID string,
	inputValue map[int]int, checked map[int]bool, weak bool, x, y, w, h float64,
) observedElement {
	bid := d.Nodes.BackendNodeID[i]
	ax := b.ax[bid]
	el := observedElement{ref: elementRef{backendNodeID: bid, frameID: frameID}, x: x, y: y, w: w, h: h}
	el.role = ax.role
	switch el.role {
	case "", "generic", "none", "presentation", "group", "paragraph", "StaticText", "Section", "LabelText", "DisclosureTriangle":
		el.role = tagRole(tag, a)
		if el.role == "" {
			if r := strings.ToLower(strings.TrimSpace(a["role"])); r != "" {
				el.role = r
			} else if weak {
				el.role = "clickable"
			} else {
				el.role = tag
			}
		}
	}
	name := ax.name
	for _, k := range []string{"aria-label", "placeholder", "title", "alt"} {
		if strings.TrimSpace(name) != "" {
			break
		}
		name = a[k]
	}
	if strings.TrimSpace(name) == "" && tag != "input" && tag != "textarea" && tag != "select" {
		name = b.subtreeText(d, i, end)
	}
	if strings.TrimSpace(name) == "" && tag == "input" {
		name = a["value"]
	}
	el.name = cleanObserveText(name, observeNameRunes)
	el.disabled = ax.disabled
	if _, ok := a["disabled"]; ok {
		el.disabled = true
	}
	itype := strings.ToLower(strings.TrimSpace(a["type"]))
	switch el.role {
	case "checkbox", "radio", "switch", "menuitemcheckbox", "menuitemradio":
		el.checked = ax.checked
		if tag == "input" {
			el.checked = strconv.FormatBool(checked[i])
		}
	case "textbox", "searchbox", "combobox", "spinbutton", "slider", "listbox":
		el.showValue = true
		if vi, ok := inputValue[i]; ok {
			el.value = b.str(vi)
		} else {
			el.value = ax.value
		}
		el.password = tag == "input" && itype == "password"
	case "link":
		el.href = b.displayHref(docURL, a["href"])
	}
	return el
}

func (el observedElement) line(n int) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "[%d] %s", n, el.role)
	if el.name != "" {
		fmt.Fprintf(&sb, " %q", el.name)
	}
	if el.showValue {
		switch {
		case el.password && el.value != "":
			sb.WriteString(" value=<hidden>")
		default:
			fmt.Fprintf(&sb, " value=%q", cleanObserveText(el.value, 60))
		}
	}
	if el.checked != "" {
		sb.WriteString(" checked=" + el.checked)
	}
	if el.disabled {
		sb.WriteString(" disabled")
	}
	if el.href != "" {
		sb.WriteString(" -> " + el.href)
	}
	return sb.String()
}

func axString(v *axValue) string {
	if v == nil || v.Value == nil {
		return ""
	}
	switch t := v.Value.(type) {
	case string:
		return t
	case bool:
		return strconv.FormatBool(t)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	}
	return ""
}

func indexAXNodes(nodes []axNode, into map[int64]axInfo) {
	for _, nd := range nodes {
		if nd.BackendDOMNodeID == 0 {
			continue
		}
		info := axInfo{role: axString(nd.Role), name: axString(nd.Name), value: axString(nd.Value)}
		for _, p := range nd.Properties {
			switch p.Name {
			case "disabled":
				info.disabled = axString(&p.Value) == "true"
			case "checked":
				info.checked = axString(&p.Value)
			}
		}
		if nd.Ignored && info.name == "" {
			info.role = ""
		}
		into[nd.BackendDOMNodeID] = info
	}
}

// buildObservation turns a DOM snapshot plus AX info into numbered lines and the ref map. It is pure (no CDP) so it
// can be unit-tested directly.
func buildObservation(snap *domSnapshot, ax map[int64]axInfo, vpW, vpH float64) (lines string, refs map[int]elementRef, total int) {
	lines, refs, _, total = buildObservationWithOOPIFs(snap, ax, nil, vpW, vpH)
	return lines, refs, total
}

func buildObservationWithOOPIFs(snap *domSnapshot, ax map[int64]axInfo, oopifs map[int64]*oopifSnapshot, vpW, vpH float64) (lines string, refs map[int]elementRef, boxes []observeBadgeBox, total int) {
	b := &observeBuilder{snap: snap, ax: ax, oopifs: oopifs, vpW: vpW, vpH: vpH}
	var rootScrollX, rootScrollY float64
	if len(snap.Documents) > 0 {
		rootScrollX = snap.Documents[0].ScrollOffsetX
		rootScrollY = snap.Documents[0].ScrollOffsetY
		if u, err := url.Parse(b.str(snap.Documents[0].DocumentURL)); err == nil {
			b.mainURL = u
		}
		b.walk(0, 0, 0, 0, 0, -1, make(map[int]bool, len(snap.Documents)))
	}
	refs = make(map[int]elementRef, len(b.out))
	boxes = make([]observeBadgeBox, 0, len(b.out))
	var sb strings.Builder
	for k, el := range b.out {
		refNum := k + 1
		refs[refNum] = el.ref
		boxes = append(boxes, observeBadgeBox{
			ref: refNum,
			x:   el.x - rootScrollX,
			y:   el.y - rootScrollY,
			w:   el.w,
			h:   el.h,
		})
		sb.WriteString(el.line(refNum))
		sb.WriteByte('\n')
	}
	if b.total > len(b.out) {
		fmt.Fprintf(&sb, "... %d more interactive elements not listed (cap %d); scroll and observe again\n", b.total-len(b.out), observeMaxElements)
	}
	if b.total == 0 {
		sb.WriteString("(no visible interactive elements)\n")
	}
	return strings.TrimRight(sb.String(), "\n"), refs, boxes, b.total
}

func validateOOPIFDocumentURL(ctx context.Context, sess *retainedSession, rawDocURL string) bool {
	trimmed := strings.TrimSpace(rawDocURL)
	if trimmed == "" || strings.HasPrefix(strings.ToLower(trimmed), "chrome-error://") {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return false
	}
	if sess != nil && sess.renderer != nil {
		if sess.renderer.allow != nil {
			if err := sess.renderer.allow(u); err != nil {
				return false
			}
		}
		if sess.renderer.CheckRobots != nil {
			if err := sess.renderer.CheckRobots(ctx, u.String()); err != nil {
				return false
			}
		}
	}
	return true
}

func captureOOPIFSnapshotsForObserve(ctx context.Context, cdp *cdpConn, sess *retainedSession, mainSnap *domSnapshot) map[int64]*oopifSnapshot {
	if sess == nil || mainSnap == nil || len(mainSnap.Documents) == 0 {
		return nil
	}
	oopifMap := sess.snapshotOOPIFSessions()
	if len(oopifMap) == 0 {
		return nil
	}
	byFrameID := make(map[string]*oopifSnapshot, len(oopifMap))
	var capturedList []*oopifSnapshot
	count := 0
	for targetOrFrameID, childSID := range oopifMap {
		if count >= observeMaxAXFrames || childSID == "" {
			break
		}
		count++
		var childSnap domSnapshot
		if err := cdp.call(ctx, childSID, "DOMSnapshot.captureSnapshot", map[string]any{
			"computedStyles":    observeComputedStyles,
			"includePaintOrder": true,
			"includeDOMRects":   true,
		}, &childSnap); err != nil || len(childSnap.Documents) == 0 {
			continue
		}
		docURL := ""
		if uIdx := childSnap.Documents[0].DocumentURL; uIdx >= 0 && uIdx < len(childSnap.Strings) {
			docURL = childSnap.Strings[uIdx]
		}
		if !validateOOPIFDocumentURL(ctx, sess, docURL) {
			continue
		}
		childAX := make(map[int64]axInfo)
		var tree struct {
			Nodes []axNode `json:"nodes"`
		}
		if err := cdp.call(ctx, childSID, "Accessibility.getFullAXTree", map[string]any{}, &tree); err == nil {
			indexAXNodes(tree.Nodes, childAX)
		}
		fid := targetOrFrameID
		if childSnap.Documents[0].FrameID >= 0 && childSnap.Documents[0].FrameID < len(childSnap.Strings) {
			if s := childSnap.Strings[childSnap.Documents[0].FrameID]; s != "" {
				fid = s
			}
		}
		entry := &oopifSnapshot{cdpSessionID: childSID, frameID: fid, snap: &childSnap, ax: childAX}
		byFrameID[fid] = entry
		byFrameID[targetOrFrameID] = entry
		capturedList = append(capturedList, entry)
	}
	if len(capturedList) == 0 {
		return nil
	}

	d0 := &mainSnap.Documents[0]
	contentDoc := rareStringMap(d0.Nodes.ContentDocumentIndex)
	var iframeBackendIDs []int64
	for i := 0; i < len(d0.Nodes.NodeName) && i < len(d0.Nodes.BackendNodeID); i++ {
		ni := d0.Nodes.NodeName[i]
		if ni < 0 || ni >= len(mainSnap.Strings) || !strings.EqualFold(mainSnap.Strings[ni], "iframe") {
			continue
		}
		if _, sameOrigin := contentDoc[i]; sameOrigin {
			continue
		}
		if bid := d0.Nodes.BackendNodeID[i]; bid > 0 {
			iframeBackendIDs = append(iframeBackendIDs, bid)
		}
	}
	if len(iframeBackendIDs) == 0 {
		return nil
	}

	out := make(map[int64]*oopifSnapshot, len(iframeBackendIDs))
	for _, bid := range iframeBackendIDs {
		var desc struct {
			Node struct {
				FrameID string `json:"frameId"`
			} `json:"node"`
		}
		if err := cdp.call(ctx, sess.cdpSessionID, "DOM.describeNode", map[string]any{"backendNodeId": bid}, &desc); err == nil && desc.Node.FrameID != "" {
			if matched := byFrameID[desc.Node.FrameID]; matched != nil {
				out[bid] = matched
			}
		}
	}
	return out
}

// observePage captures the DOM snapshot + accessibility trees (including attached cross-origin OOPIFs), numbers the
// visible interactive elements, and replaces the session's ref map.
func observePage(ctx context.Context, cdp *cdpConn, sess *retainedSession) (string, []observeBadgeBox, int, error) {
	sid := sess.cdpSessionID
	var snap domSnapshot
	if err := cdp.call(ctx, sid, "DOMSnapshot.captureSnapshot", map[string]any{
		"computedStyles":    observeComputedStyles,
		"includePaintOrder": true,
		"includeDOMRects":   true,
	}, &snap); err != nil {
		return "", nil, 0, fmt.Errorf("observe snapshot: %w", err)
	}
	ax := make(map[int64]axInfo)
	frames := 0
	for di, d := range snap.Documents {
		if frames >= observeMaxAXFrames {
			break
		}
		params := map[string]any{}
		if di > 0 {
			fid := ""
			if d.FrameID >= 0 && d.FrameID < len(snap.Strings) {
				fid = snap.Strings[d.FrameID]
			}
			if fid == "" {
				continue
			}
			params["frameId"] = fid
		}
		var tree struct {
			Nodes []axNode `json:"nodes"`
		}
		frames++
		if err := cdp.call(ctx, sid, "Accessibility.getFullAXTree", params, &tree); err != nil {
			if ctx.Err() != nil {
				return "", nil, 0, ctx.Err()
			}
			continue // degrade to DOM-derived roles and names
		}
		indexAXNodes(tree.Nodes, ax)
	}
	oopifs := captureOOPIFSnapshotsForObserve(ctx, cdp, sess, &snap)
	sess.mu.Lock()
	vpW, vpH := float64(sess.viewportWidth), float64(sess.viewportHeight)
	sess.mu.Unlock()
	if vpW <= 0 {
		vpW = 1366
	}
	if vpH <= 0 {
		vpH = 900
	}
	lines, refs, boxes, total := buildObservationWithOOPIFs(&snap, ax, oopifs, vpW, vpH)
	sess.setElementRefs(refs)
	return lines, boxes, total, nil
}
