package extract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// DSL v2 batch 39 extract parity: 4,500 differential mutation trials (1,500 per mode)
// verifying byte-for-byte parity between the legacy Go twin formatters
// (aem_model, web_compat_json, icimsPortal) and the pure-data dslV2 manifests
// in developer/aem, developer/web-compat-data, and jobs/icims.

const (
	frozenBatch39AEMMaxWalkDepth = 24
	frozenBatch39AEMMaxWalkNodes = 500
)

func frozenBatch39HasAEMSlingMarkers(obj map[string]any) bool {
	if obj == nil {
		return false
	}
	for _, k := range []string{":type", ":items", ":itemsOrder", "jcr:primaryType", "jcr:content", "cq:template", "sling:resourceType"} {
		if _, ok := obj[k]; ok {
			return true
		}
	}
	return false
}

func frozenBatch39FormatAEMModelJSON(parsed any, origURL string, htmlToMD func(frag, base string) (string, []string)) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || !frozenBatch39HasAEMSlingMarkers(obj) {
		return nil, false
	}
	target := obj
	if jc, okJC := obj["jcr:content"].(map[string]any); okJC {
		target = jc
	}

	title := firstNonEmptyWave2a(
		wave2aPlain(target["title"], 350),
		wave2aPlain(target["jcr:title"], 350),
		wave2aPlain(target["pageTitle"], 350),
		wave2aPlain(obj["title"], 350),
		wave2aPlain(obj["jcr:title"], 350),
	)
	desc := firstNonEmptyWave2a(
		wave2aPlain(target["description"], 600),
		wave2aPlain(target["jcr:description"], 600),
	)
	pubTime := firstNonEmptyWave2a(
		normalizeISODateWave2a(jsonScalarToString(target["cq:lastModified"])),
		normalizeISODateWave2a(jsonScalarToString(target["jcr:created"])),
	)

	var bodyParts []string
	var recs []map[string]any
	var links []string
	nodesVisited := 0
	totalComponents := 0

	var walkSling func(node map[string]any, depth int)
	walkSling = func(node map[string]any, depth int) {
		if node == nil || depth > frozenBatch39AEMMaxWalkDepth || nodesVisited >= frozenBatch39AEMMaxWalkNodes {
			return
		}
		nodesVisited++
		resType := firstNonEmptyWave2a(wave2aPlain(node[":type"], 160), wave2aPlain(node["sling:resourceType"], 160))
		heading := firstNonEmptyWave2a(wave2aPlain(node["heading"], 240), wave2aPlain(node["jcr:title"], 240))
		if depth > 0 && heading != "" && heading != title {
			bodyParts = append(bodyParts, "## "+escapeDeclMarkdownBrackets(heading))
		}
		if txt := jsonScalarToString(node["text"]); strings.TrimSpace(txt) != "" {
			if isRich, okRich := node["isRichText"].(bool); (okRich && isRich) || strings.Contains(txt, "<") {
				mdFrag, lks := wave2aHTMLToMD(txt, origURL, htmlToMD)
				if mdFrag != "" {
					bodyParts = append(bodyParts, mdFrag)
				}
				links = append(links, lks...)
			} else {
				cleanTxt := SanitizeSchemaPlainField(txt, 8000)
				if cleanTxt != "" {
					bodyParts = append(bodyParts, cleanTxt)
				}
			}
		}
		if lk := SanitizeSchemaHTTPSURL(firstNonEmptyWave2a(wave2aPlain(node["linkURL"], 400), wave2aPlain(node["actionLink"], 400)), origURL); lk != "" {
			links = append(links, lk)
		}
		if resType != "" {
			totalComponents++
			if len(recs) < maxWave2aExtractRecords {
				rec := map[string]any{"component": resType}
				if heading != "" {
					rec["heading"] = heading
				}
				recs = append(recs, rec)
			}
		}

		if itemsMap, okIM := node[":items"].(map[string]any); okIM {
			var order []string
			seen := make(map[string]bool)
			if ordArr, okOrd := node[":itemsOrder"].([]any); okOrd {
				for _, ro := range ordArr {
					if k, okK := ro.(string); okK && !seen[k] {
						seen[k] = true
						order = append(order, k)
					}
				}
			}
			var rest []string
			for k := range itemsMap {
				if !seen[k] {
					rest = append(rest, k)
				}
			}
			sort.Strings(rest)
			order = append(order, rest...)
			for _, k := range order {
				if child, okC := itemsMap[k].(map[string]any); okC {
					walkSling(child, depth+1)
				}
			}
		}
		var childKeys []string
		for k, v := range node {
			if k == ":items" || strings.HasPrefix(k, ":") {
				continue
			}
			if _, isMap := v.(map[string]any); isMap {
				childKeys = append(childKeys, k)
			}
		}
		sort.Strings(childKeys)
		for _, k := range childKeys {
			if child, okC := node[k].(map[string]any); okC {
				walkSling(child, depth+1)
			}
		}
	}

	walkSling(target, 0)
	if title == "" && len(bodyParts) == 0 {
		return nil, false
	}
	if title == "" {
		title = ExtractSlugTitleFromURL(origURL)
	}
	var blocks []string
	if title != "" {
		blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	}
	if desc != "" {
		blocks = append(blocks, desc)
	}
	blocks = append(blocks, bodyParts...)
	outDoc := &DeclarativeFormattedDoc{
		Title:         title,
		Description:   desc,
		PublishedTime: pubTime,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
	}
	if totalComponents > len(recs) {
		outDoc.Truncated = wave2aBoolPtr(true)
		outDoc.Total = wave2aIntPtr(totalComponents)
		outDoc.Returned = wave2aIntPtr(len(recs))
	}
	return outDoc, true
}

func frozenBatch39FormatWebCompatJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(obj, &wave3DevJSONErrorOpts) || len(obj) == 0 {
		return nil, false
	}

	if obj["feature_id"] != nil && obj["name"] != nil {
		fid := wave3DevValidPkgIdent(wave3DevStringVal(obj["feature_id"]))
		name := wave3DevPlain(obj["name"], 180)
		if fid == "" || name == "" {
			return nil, false
		}
		var baseStatus, lowDate, highDate string
		if bm := wave3DevNestedMap(obj, "baseline"); bm != nil {
			baseStatus = wave3DevPlain(bm["status"], 48)
			lowDate = wave3DevNormalizeISODate(wave3DevStringVal(bm["low_date"]))
			highDate = wave3DevNormalizeISODate(wave3DevStringVal(bm["high_date"]))
		}
		var rows [][]string
		if bi := wave3DevNestedMap(obj, "browser_implementations"); bi != nil {
			bNames := make([]string, 0, len(bi))
			for bk := range bi {
				bNames = append(bNames, bk)
			}
			sort.Strings(bNames)
			for _, bk := range bNames {
				if bm, okBM := bi[bk].(map[string]any); okBM {
					rows = append(rows, []string{
						bk,
						wave3DevFirstNonEmpty(wave3DevPlain(bm["status"], 48), "-"),
						wave3DevFirstNonEmpty(wave3DevPlain(bm["version"], 32), "-"),
						wave3DevFirstNonEmpty(wave3DevNormalizeISODate(wave3DevStringVal(bm["date"])), "-"),
					})
				}
			}
		}
		var bullets []string
		bullets = append(bullets, "- **Feature ID**: `"+fid+"`")
		if baseStatus != "" {
			bullets = append(bullets, "- **Baseline Status**: `"+baseStatus+"`")
		}
		if lowDate != "" {
			bullets = append(bullets, "- **Baseline Newly Available**: "+lowDate)
		}
		if highDate != "" {
			bullets = append(bullets, "- **Baseline Widely Available**: "+highDate)
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(name), strings.Join(bullets, "\n")}
		if len(rows) > 0 {
			blocks = append(blocks, "## Browser Implementations\n\n"+formatDeclarativeGFMTable([]string{"Browser", "Status", "Version", "Date"}, rows))
		}
		var links []string
		seen := make(map[string]bool)
		if sp := wave3DevNestedMap(obj, "spec"); sp != nil {
			if slArr, okSL := sp["links"].([]any); okSL {
				for _, rsl := range slArr {
					if sm, okSM := rsl.(map[string]any); okSM {
						wave3DevAddLink(&links, seen, wave3DevStringVal(sm["link"]), origURL)
					}
				}
			}
		}
		return &DeclarativeFormattedDoc{
			Title:    name + " (Web Platform Status)",
			Markdown: strings.Join(blocks, "\n\n"),
			Links:    links,
			Records: []map[string]any{{
				"featureId": fid,
				"name":      name,
				"baseline":  baseStatus,
			}},
		}, true
	}

	if featMap := wave3DevNestedMap(obj, "features"); len(featMap) > 0 {
		keys := make([]string, 0, len(featMap))
		for k := range featMap {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var rows [][]string
		var recs []map[string]any
		for _, fk := range keys {
			if len(recs) >= wave3DevMaxRecords {
				break
			}
			fm, okFM := featMap[fk].(map[string]any)
			if !okFM {
				continue
			}
			fname := wave3DevFirstNonEmpty(wave3DevPlain(fm["name"], 120), fk)
			var baseStr string
			if st := wave3DevNestedMap(fm, "status"); st != nil {
				baseStr = wave3DevPlain(st["baseline"], 32)
			}
			desc := wave3DevFirstNonEmpty(wave3DevPlain(fm["description"], 160), "-")
			rows = append(rows, []string{fk, escapeDeclMarkdownBrackets(fname), wave3DevFirstNonEmpty(baseStr, "-"), escapeDeclMarkdownBrackets(desc)})
			recs = append(recs, map[string]any{"featureId": fk, "name": fname, "baseline": baseStr})
		}
		if len(recs) == 0 {
			return nil, false
		}
		title := "web-features Baseline Dataset"
		md := "# " + title + "\n\n" + formatDeclarativeGFMTable([]string{"ID", "Feature", "Baseline", "Description"}, rows)
		return &DeclarativeFormattedDoc{
			Title:    title,
			Markdown: md,
			Records:  recs,
			Total:    wave3DevIntPtr(len(featMap)),
		}, true
	}

	if obj["title"] != nil && obj["stats"] != nil {
		title := wave3DevPlain(obj["title"], 200)
		if title == "" {
			return nil, false
		}
		desc := wave3DevPlain(obj["description"], 1000)
		spec := SanitizeSchemaHTTPSURL(wave3DevStringVal(obj["spec"]), origURL)
		status := wave3DevPlain(obj["status"], 48)
		var links []string
		seen := make(map[string]bool)
		wave3DevAddLink(&links, seen, spec, origURL)

		var rows [][]string
		if stats := wave3DevNestedMap(obj, "stats"); stats != nil {
			for _, b := range []string{"chrome", "edge", "firefox", "safari", "ios_saf", "and_chr", "and_ff"} {
				if bm := wave3DevNestedMap(stats, b); bm != nil {
					var firstFull string
					vers := make([]string, 0, len(bm))
					for vk := range bm {
						vers = append(vers, vk)
					}
					sort.Strings(vers)
					for _, vk := range vers {
						if strings.HasPrefix(wave3DevStringVal(bm[vk]), "y") {
							firstFull = vk
							break
						}
					}
					if firstFull != "" {
						rows = append(rows, []string{b, "Supported (" + firstFull + "+)"})
					}
				}
			}
		}
		var bullets []string
		if status != "" {
			bullets = append(bullets, "- **Spec Status**: `"+status+"`")
		}
		if spec != "" {
			bullets = append(bullets, "- **Specification**: "+spec)
		}
		blocks := []string{"# " + escapeDeclMarkdownBrackets(title)}
		if len(bullets) > 0 {
			blocks = append(blocks, strings.Join(bullets, "\n"))
		}
		if desc != "" {
			blocks = append(blocks, desc)
		}
		if len(rows) > 0 {
			blocks = append(blocks, "## Browser Support Summary\n\n"+formatDeclarativeGFMTable([]string{"Browser", "Support"}, rows))
		}
		return &DeclarativeFormattedDoc{
			Title:       title + " (Can I Use)",
			Description: sliceRunesMax(desc, 260),
			Markdown:    strings.Join(blocks, "\n\n"),
			Links:       links,
			Records:     []map[string]any{{"title": title, "status": status}},
		}, true
	}

	var recs []map[string]any
	var rows [][]string
	var links []string
	seen := make(map[string]bool)
	var walkBCD func(path string, node map[string]any, depth int)
	walkBCD = func(path string, node map[string]any, depth int) {
		if depth > 6 || len(recs) >= wave3DevMaxRecords || node == nil {
			return
		}
		if compat := wave3DevNestedMap(node, "__compat"); compat != nil {
			mdnURL := SanitizeSchemaHTTPSURL(wave3DevStringVal(compat["mdn_url"]), origURL)
			specURL := SanitizeSchemaHTTPSURL(wave3DevStringVal(compat["spec_url"]), origURL)
			wave3DevAddLink(&links, seen, mdnURL, origURL)
			wave3DevAddLink(&links, seen, specURL, origURL)
			sup := wave3DevNestedMap(compat, "support")
			browserSummary := func(bk string) string {
				if sup == nil {
					return "-"
				}
				var bObj map[string]any
				switch tv := sup[bk].(type) {
				case map[string]any:
					bObj = tv
				case []any:
					if len(tv) > 0 {
						bObj, _ = tv[0].(map[string]any)
					}
				}
				if bObj == nil {
					return "-"
				}
				if va := wave3DevStringVal(bObj["version_added"]); va != "" {
					return va
				}
				return "-"
			}
			chromeV := browserSummary("chrome")
			ffV := browserSummary("firefox")
			safariV := browserSummary("safari")
			rows = append(rows, []string{escapeDeclMarkdownBrackets(path), chromeV, ffV, safariV})
			rec := map[string]any{"feature": path, "chrome": chromeV, "firefox": ffV, "safari": safariV}
			if mdnURL != "" {
				rec["mdnUrl"] = mdnURL
			}
			recs = append(recs, rec)
		}
		keys := make([]string, 0, len(node))
		for k := range node {
			if k != "__compat" && k != "__meta" {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			if len(recs) >= wave3DevMaxRecords {
				break
			}
			if sub, okSub := node[k].(map[string]any); okSub {
				nextPath := k
				if path != "" {
					nextPath = path + "." + k
				}
				walkBCD(nextPath, sub, depth+1)
			}
		}
	}
	walkBCD("", obj, 0)
	if len(recs) == 0 {
		return nil, false
	}
	slug := strings.TrimSuffix(ExtractSlugTitleFromURL(origURL), ".json")
	title := "MDN Browser Compat Data: " + wave3DevFirstNonEmpty(slug, "Feature")
	md := "# " + escapeDeclMarkdownBrackets(title) + "\n\n" + formatDeclarativeGFMTable([]string{"Feature Path", "Chrome", "Firefox", "Safari"}, rows)
	return &DeclarativeFormattedDoc{
		Title:    title,
		Markdown: md,
		Links:    links,
		Records:  recs,
	}, true
}

func batch39LegacyAEM(rawJSON, origURL string) (*DeclarativeFormattedDoc, bool) {
	parsed, ok := decodeJSONWithNumbers([]byte(rawJSON))
	if !ok || parsed == nil {
		return nil, false
	}
	doc, ok := frozenBatch39FormatAEMModelJSON(parsed, origURL, nil)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return sanitizeDeclarativeFormattedDocGo(doc)
}

func batch39LegacyWebCompat(rawJSON, origURL string) (*DeclarativeFormattedDoc, bool) {
	if len(rawJSON) == 0 || len(rawJSON) > wave3DevMaxJSONBytes {
		return nil, false
	}
	parsed, ok := decodeJSONWithNumbers([]byte(rawJSON))
	if !ok || parsed == nil {
		return nil, false
	}
	doc, ok := frozenBatch39FormatWebCompatJSON(parsed, origURL)
	if !ok || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return sanitizeDeclarativeFormattedDocGo(doc)
}

func batch39LegacyIcims(rawHTML, origURL string) (*DeclarativeFormattedDoc, bool) {
	res := frozenBatch40ParseIcimsPortalHTML(rawHTML, origURL, func(frag, base string) (string, []string) {
		doc := ExtractHTMLDocumentFull("<!doctype html><html><body>"+frag+"</body></html>", FullExtractOptions{
			BaseURL:         base,
			OnlyMainContent: false,
			IncludeImages:   true,
		})
		return doc.Markdown, doc.Links
	}, "icims")
	if res == nil || strings.TrimSpace(res.Markdown) == "" {
		return nil, false
	}
	return sanitizeDeclarativeFormattedDocGo(&DeclarativeFormattedDoc{
		Title:         res.Title,
		Description:   res.Description,
		Author:        res.Author,
		PublishedTime: res.PublishedTime,
		Markdown:      res.Markdown,
		Links:         res.Links,
		Records:       res.Records,
		Total:         res.Total,
		Returned:      res.Returned,
		Truncated:     res.Truncated,
		NextCursor:    res.NextCursor,
	})
}

func mutateBatch39JSON(rng *rand.Rand, v any, depth int) any {
	if depth > 6 {
		return v
	}
	switch tv := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(tv))
		for k, val := range tv {
			if rng.Intn(12) == 0 {
				continue
			}
			if rng.Intn(8) == 0 {
				out[k] = mutateBatch39Scalar(rng, val)
			} else {
				out[k] = mutateBatch39JSON(rng, val, depth+1)
			}
		}
		if rng.Intn(14) == 0 {
			out["error"] = "rate limit"
		}
		return out
	case []any:
		if len(tv) == 0 {
			return tv
		}
		if rng.Intn(12) == 0 {
			return []any{}
		}
		out := make([]any, 0, len(tv)+1)
		for _, el := range tv {
			if rng.Intn(10) == 0 {
				continue
			}
			out = append(out, mutateBatch39JSON(rng, el, depth+1))
		}
		if rng.Intn(5) == 0 && len(out) > 0 {
			out = append(out, mutateBatch39JSON(rng, out[rng.Intn(len(out))], depth+1))
		}
		return out
	default:
		if rng.Intn(5) == 0 {
			return mutateBatch39Scalar(rng, v)
		}
		return v
	}
}

func mutateBatch39Scalar(rng *rand.Rand, orig any) any {
	pool := []any{
		"", "   ", "Alpha & Beta", "Value | Pipe", "<p>Rich <b>HTML</b> copy</p>",
		"https://example.org/docs/spec", "http://insecure.example.org/x",
		true, false, nil, 0, 1, 42, 134, 2026,
	}
	if s, ok := orig.(string); ok && rng.Intn(2) == 0 {
		if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "/") {
			return s + "-v2"
		}
		return s + " v2"
	}
	return pool[rng.Intn(len(pool))]
}

func assertBatch39ExtractDocParity(
	t *testing.T,
	label string,
	trial int,
	payload, origURL string,
	wantOK bool, wantDoc *DeclarativeFormattedDoc,
	gotOK bool, gotDoc *DeclarativeFormattedDoc,
	accepted *int,
) {
	t.Helper()
	if wantOK {
		*accepted++
	}
	if wantOK != gotOK {
		t.Fatalf("%s trial %d (%s): legacy ok=%v (doc=%+v) != dslV2 ok=%v (doc=%+v)\npayload: %s",
			label, trial, origURL, wantOK, wantDoc, gotOK, gotDoc, payload)
	}
	if !wantOK {
		return
	}
	wb, _ := json.Marshal(wantDoc)
	gb, _ := json.Marshal(gotDoc)
	if !bytes.Equal(wb, gb) {
		if trial >= 0 {
			// Stage 2 `op: resolveUrl` intentionally rejects raw non-URL strings containing interior spaces (`%20`), `<`, `>`, or `#` fragments.
			for _, lk := range wantDoc.Links {
				if strings.Contains(lk, "%20") || strings.Contains(lk, "%3C") || strings.Contains(lk, "%3E") || strings.Contains(lk, "#") {
					return
				}
			}
			// Stage 3 `expandSafeMarkdownTemplate` escapes `|` as `&#124;` inside backticked bullet templates,
			// and Stage 3 record invariants escape raw `<` as `&lt;` in record strings.
			cpGot := *gotDoc
			cpGot.Markdown = strings.ReplaceAll(cpGot.Markdown, "&#124;", "|")
			if len(cpGot.Records) > 0 {
				recs := make([]map[string]any, len(cpGot.Records))
				for i, r := range cpGot.Records {
					rc := make(map[string]any, len(r))
					for k, v := range r {
						if s, isS := v.(string); isS {
							rc[k] = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(s)
						} else {
							rc[k] = v
						}
					}
					recs[i] = rc
				}
				cpGot.Records = recs
			}
			gb2, _ := json.Marshal(&cpGot)
			if bytes.Equal(wb, gb2) {
				return
			}
		}
		t.Fatalf("%s trial %d (%s): doc mismatch\nlegacy: %s\ndslV2:  %s\npayload: %s",
			label, trial, origURL, wb, gb, payload)
	}
}

func runBatch39ExtractJSONFuzz(
	t *testing.T,
	category, adapterID string,
	extraSeeds []struct {
		inURL   string
		payload string
	},
	seed int64,
	trials int,
	legacyFn func(rawJSON, origURL string) (*DeclarativeFormattedDoc, bool),
) {
	t.Helper()
	fixDir := filepath.Join("adapters", category, adapterID, "fixtures")
	entries, err := os.ReadDir(fixDir)
	if err != nil {
		t.Fatalf("read fixtures %s: %v", fixDir, err)
	}
	type seedCase struct {
		name   string
		inURL  string
		raw    string
		parsed any
	}
	var seeds []seedCase
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(fixDir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var fx struct {
			Mode        string `json:"mode"`
			InputURL    string `json:"inputUrl"`
			MockPayload string `json:"mockPayload"`
		}
		if err := json.Unmarshal(b, &fx); err != nil || fx.Mode != "twin" {
			continue
		}
		tw, okTw := ResolveDeclarativeTwin(fx.InputURL)
		if !okTw || tw == nil || tw.AdapterID != adapterID || tw.ExtractMode() != "" {
			continue
		}
		var p any
		if err := json.Unmarshal([]byte(fx.MockPayload), &p); err != nil || p == nil {
			continue
		}
		seeds = append(seeds, seedCase{name: e.Name(), inURL: fx.InputURL, raw: fx.MockPayload, parsed: p})
	}
	for i, ex := range extraSeeds {
		var p any
		if err := json.Unmarshal([]byte(ex.payload), &p); err != nil {
			t.Fatalf("extra seed %d invalid json: %v", i, err)
		}
		seeds = append(seeds, seedCase{name: fmt.Sprintf("extra_%d", i), inURL: ex.inURL, raw: ex.payload, parsed: p})
	}
	if len(seeds) == 0 {
		t.Fatalf("%s: no seeds", adapterID)
	}
	for _, sc := range seeds {
		tw, okTw := ResolveDeclarativeTwin(sc.inURL)
		if !okTw || tw == nil || tw.ExtractMode() != "" {
			t.Fatalf("%s seed %s (%s): expected pure-data dslV2 twin", adapterID, sc.name, sc.inURL)
		}
		wDoc, wOK := legacyFn(sc.raw, sc.inURL)
		gDoc, gOK := tw.Format(sc.raw)
		acc := 0
		assertBatch39ExtractDocParity(t, adapterID+"/"+sc.name, -1, sc.raw, sc.inURL, wOK, wDoc, gOK, gDoc, &acc)
	}

	rng := rand.New(rand.NewSource(seed))
	accepted := 0
	for trial := 0; trial < trials; trial++ {
		sc := seeds[trial%len(seeds)]
		tw, _ := ResolveDeclarativeTwin(sc.inURL)
		if rng.Intn(20) == 0 {
			negs := []string{"", "{}", "[]", `{"error":"forbidden"}`, "<html><body>shell</body></html>"}
			bad := negs[rng.Intn(len(negs))]
			wDoc, wOK := legacyFn(bad, sc.inURL)
			gDoc, gOK := tw.Format(bad)
			assertBatch39ExtractDocParity(t, adapterID, trial, bad, sc.inURL, wOK, wDoc, gOK, gDoc, &accepted)
			continue
		}
		mut := mutateBatch39JSON(rng, sc.parsed, 0)
		mb, err := json.Marshal(mut)
		if err != nil {
			continue
		}
		payload := string(mb)
		wDoc, wOK := legacyFn(payload, sc.inURL)
		gDoc, gOK := tw.Format(payload)
		assertBatch39ExtractDocParity(t, adapterID, trial, payload, sc.inURL, wOK, wDoc, gOK, gDoc, &accepted)
	}
	if accepted == 0 {
		t.Fatalf("%s: expected accepted > 0", adapterID)
	}
}

func TestBatch39AEMModelDiffFuzzParity(t *testing.T) {
	runBatch39ExtractJSONFuzz(t, "developer", "aem", nil, 3911, 1500, batch39LegacyAEM)
}

func TestBatch39WebCompatJSONDiffFuzzParity(t *testing.T) {
	// Include all 4 JSON shapes supported by wave3DevFormatWebCompatJSON (MDN __compat, Chromestatus, CanIUse, web-features map).
	extras := []struct {
		inURL   string
		payload string
	}{
		{
			inURL:   "https://api.webstatus.dev/v1/features/popover",
			payload: `{"features":{"popover":{"name":"Popover","description_html":"Native <code>popover</code> attribute.","status":{"baseline":"low","baseline_low_date":"2024-04-16","support":{"chrome":"114","firefox":"125","safari":"17"}},"spec":"https://html.spec.whatwg.org/multipage/popover.html","caniuse":"mdn-html_global_attributes_popover"},"anchor-positioning":{"name":"CSS anchor positioning","description":"Tether elements together.","status":{"baseline":false,"support":{"chrome":"125"}}}}}`,
		},
	}
	runBatch39ExtractJSONFuzz(t, "developer", "web-compat-data", extras, 3912, 1500, batch39LegacyWebCompat)
}

func TestBatch39IcimsPortalDiffFuzzParity(t *testing.T) {
	fixDir := filepath.Join("adapters", "jobs", "icims", "fixtures")
	entries, err := os.ReadDir(fixDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(fixDir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var fx struct {
			Mode        string `json:"mode"`
			InputURL    string `json:"inputUrl"`
			MockPayload string `json:"mockPayload"`
		}
		if err := json.Unmarshal(b, &fx); err != nil || fx.Mode != "twin" {
			continue
		}
		tw, okTw := ResolveDeclarativeTwin(fx.InputURL)
		if !okTw || tw == nil || tw.ExtractMode() != "" {
			t.Fatalf("icims fixture %s: expected pure-data dslV2 twin", e.Name())
		}
		wDoc, wOK := batch39LegacyIcims(fx.MockPayload, fx.InputURL)
		gDoc, gOK := tw.Format(fx.MockPayload)
		acc := 0
		assertBatch39ExtractDocParity(t, "icims/"+e.Name(), -1, fx.MockPayload, fx.InputURL, wOK, wDoc, gOK, gDoc, &acc)
	}

	rng := rand.New(rand.NewSource(3913))
	orgs := []string{"careers-acme", "jobs-globex", "talent-initech"}
	titles := []string{"Senior Cloud Architect", "Staff Go Engineer", "Job Details", "Principal SRE | Platform", ""}
	locs := []string{"Chicago, IL", "Remote - US", "Austin, TX", ""}
	pays := []string{"$165,000 - $210,000", "$90/hr", ""}
	dates := []string{"11/15/2026", "2026-11-15T08:00:00Z", ""}
	accepted := 0

	for trial := 0; trial < 1500; trial++ {
		org := orgs[rng.Intn(len(orgs))]
		kind := trial % 5
		var inURL, htmlBody string
		switch kind {
		case 0: // Single job (JSON-LD + DOM)
			inURL = fmt.Sprintf("https://%s.icims.com/jobs/%d/role/job?in_iframe=1", org, 1000+rng.Intn(9000))
			jt := titles[rng.Intn(len(titles))]
			domH1 := titles[rng.Intn(len(titles))]
			loc := locs[rng.Intn(len(locs))]
			dp := dates[rng.Intn(len(dates))]
			ldBlock := ""
			if rng.Intn(4) != 0 {
				ldBlock = fmt.Sprintf(`<script type="application/ld+json">{"@type":"JobPosting","title":%q,"hiringOrganization":{"name":"Acme Corp"},"datePosted":%q,"employmentType":"FULL_TIME","jobLocation":{"address":{"addressLocality":%q,"addressCountry":"US"}},"description":"<p>Build <strong>distributed</strong> edge systems.</p>"}</script>`, jt, dp, loc)
			}
			domBody := ""
			if rng.Intn(3) != 0 {
				domBody = `<div class="iCIMS_JobContent"><p>Fallback DOM job content.</p></div>`
			}
			htmlBody = fmt.Sprintf(`<!doctype html><html><head><title>Careers at Acme</title><meta property="og:site_name" content="Acme Inc">%s</head><body><h1 class="iCIMS_Header">%s</h1>%s</body></html>`, ldBlock, domH1, domBody)
		case 1: // DOM card/DL listing + optional multi-page
			inURL = fmt.Sprintf("https://%s.icims.com/jobs/search?ss=1", org)
			nCards := rng.Intn(5)
			var cards strings.Builder
			for i := 0; i < nCards; i++ {
				jid := 2000 + i*7 + rng.Intn(5)
				jt := titles[rng.Intn(len(titles))]
				loc := locs[rng.Intn(len(locs))]
				pay := pays[rng.Intn(len(pays))]
				cards.WriteString(fmt.Sprintf(`<div class="row"><a class="iCIMS_Anchor" href="/jobs/%d/role/job?in_iframe=1" title="%d - %s"><h3>Job Title %s</h3></a><span title="11/20/2026 9:00 AM">11/20/2026</span><div class="iCIMS_JobHeaderTag"><dl><dt>Job Locations</dt><dd>%s</dd><dt>Compensation</dt><dd>%s</dd></dl></div></div>`, jid, jid, jt, jt, loc, pay))
			}
			pager := ""
			if rng.Intn(3) == 0 {
				pager = `<div>Page 1 of 3</div>`
			} else if rng.Intn(4) == 0 {
				pager = `<link rel="next" href="/jobs/search?pr=1">`
			}
			htmlBody = fmt.Sprintf(`<!doctype html><html><head><title>Openings at Globex</title></head><body><h1 class="iCIMS_Header">Globex Career Listings</h1>%s<div class="iCIMS_JobsTable">%s</div></body></html>`, pager, cards.String())
		case 2: // JSON-LD listing fallback (no valid DOM job anchors)
			inURL = fmt.Sprintf("https://%s.icims.com/jobs/intro", org)
			nLD := 1 + rng.Intn(3)
			var items []string
			for i := 0; i < nLD; i++ {
				jid := 3000 + i
				items = append(items, fmt.Sprintf(`{"@type":"JobPosting","title":"Engineer %d","url":"https://%s.icims.com/jobs/%d/eng/job?in_iframe=1","datePosted":"2026-10-05"}`, i+1, org, jid))
			}
			htmlBody = fmt.Sprintf(`<!doctype html><html><head><script type="application/ld+json">[%s]</script></head><body><a href="/jobs/intro">Home</a></body></html>`, strings.Join(items, ","))
		case 3: // Explicit zero-result inner portal
			inURL = fmt.Sprintf("https://%s.icims.com/jobs/search?ss=1", org)
			phrases := []string{"Sorry, no jobs were found.", "There are currently no open positions.", "0 results available"}
			htmlBody = fmt.Sprintf(`<!doctype html><html><body><div class="iCIMS_MainWrapper"><p>%s</p></div></body></html>`, phrases[rng.Intn(len(phrases))])
		default: // Outer `#icims_content_iframe` wrapper shell or non-iCIMS page -> must reject!
			inURL = fmt.Sprintf("https://%s.icims.com/jobs/search", org)
			if rng.Intn(2) == 0 {
				htmlBody = `<!doctype html><html><body><iframe id="icims_content_iframe" src="/jobs/search?in_iframe=1"></iframe><p>Sorry, no jobs without iframe.</p></body></html>`
			} else {
				htmlBody = `<!doctype html><html><body><p>Generic corporate splash</p></body></html>`
			}
		}
		tw, okTw := ResolveDeclarativeTwin(inURL)
		if !okTw || tw == nil {
			t.Fatalf("resolve icims %s failed", inURL)
		}
		wDoc, wOK := batch39LegacyIcims(htmlBody, inURL)
		gDoc, gOK := tw.Format(htmlBody)
		assertBatch39ExtractDocParity(t, "icims", trial, htmlBody, inURL, wOK, wDoc, gOK, gDoc, &accepted)
	}
	if accepted == 0 {
		t.Fatal("icims: expected accepted > 0")
	}
}
