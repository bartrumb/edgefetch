package extract

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"io"
	"math/rand"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// DSL v2 batch 26 parity: frozen copies of the deleted wave2d version/status-ranking Go formatters
// (`deps_dev_json`, `snapcraft_json`, `chocolatey_xml`, `repology_json`) and comparators, verified
// against the live pure-data dslV2 manifests via fixture-seeded differential mutation fuzzing.

var legacyWave2dRxPrerelease = newLazyRegexp(`(?i)(?:^|[-._])(?:alpha|beta|rc|dev|pre|preview|nightly|canary|snapshot)(?:[-._0-9]|$)`)

func legacyWave2dIsPrerelease(v string) bool {
	s := strings.TrimSpace(v)
	if s == "" {
		return false
	}
	return legacyWave2dRxPrerelease.MatchString(s)
}

func legacyWave2dParseSemverCore(v string) ([]int, bool) {
	s := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V"))
	if s == "" {
		return nil, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] == '-' || s[i] == '+' {
			s = s[:i]
			break
		}
	}
	parts := strings.Split(s, ".")
	if len(parts) == 0 || len(parts) > 6 {
		return nil, false
	}
	nums := make([]int, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			return nil, false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil, false
		}
		nums = append(nums, n)
	}
	return nums, true
}

func legacyWave2dCompareVersions(a, b string) int {
	pa, okA := legacyWave2dParseSemverCore(a)
	pb, okB := legacyWave2dParseSemverCore(b)
	if okA && okB {
		maxL := len(pa)
		if len(pb) > maxL {
			maxL = len(pb)
		}
		for i := 0; i < maxL; i++ {
			va, vb := 0, 0
			if i < len(pa) {
				va = pa[i]
			}
			if i < len(pb) {
				vb = pb[i]
			}
			if va != vb {
				if va > vb {
					return 1
				}
				return -1
			}
		}
		preA := legacyWave2dIsPrerelease(a)
		preB := legacyWave2dIsPrerelease(b)
		if preA != preB {
			if !preA {
				return 1
			}
			return -1
		}
		return strings.Compare(a, b)
	}
	if okA != okB {
		if okA {
			return 1
		}
		return -1
	}
	return strings.Compare(a, b)
}

func legacyWave2dDecodePkgName(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.Contains(s, "%") {
		if dec, err := url.PathUnescape(s); err == nil && strings.TrimSpace(dec) != "" {
			s = dec
		}
	}
	return SanitizeSchemaPlainField(s, 200)
}

func legacyWave2dFinalize(doc *DeclarativeFormattedDoc, handled bool) (*DeclarativeFormattedDoc, bool) {
	if !handled || doc == nil || strings.TrimSpace(doc.Markdown) == "" {
		return nil, false
	}
	return waveCommonFinalizeDoc(doc, wave2dDevFinalizeOpts), true
}

func frozenDepsDevFormatJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(obj, &wave2dDevJSONErrorOpts) {
		return nil, false
	}
	if vk, okVK := obj["versionKey"].(map[string]any); okVK {
		system := strings.ToLower(wave2dDevPlain(vk["system"], 32))
		pkgName := legacyWave2dDecodePkgName(jsonScalarToString(vk["name"]))
		ver := wave2dPlainVersion(vk["version"])
		if pkgName == "" || ver == "" {
			return nil, false
		}
		pubAt := wave2dDevNormalizeDate(wave2dDevPlain(obj["publishedAt"], 48))
		licenses := wave2dDevStringSlice(obj["licenses"], 8)
		advisories := 0
		if adv, okA := obj["advisoryKeys"].([]any); okA {
			advisories = len(adv)
		}
		isDef, _ := obj["isDefault"].(bool)
		isDep, _ := obj["isDeprecated"].(bool)

		title := pkgName + " " + ver
		if system != "" {
			title = system + ": " + title
		}
		var blocks []string
		blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
		var bullets []string
		if system != "" {
			bullets = append(bullets, "- **System**: `"+system+"`")
		}
		bullets = append(bullets, "- **Version**: `"+ver+"`")
		if isDef {
			bullets = append(bullets, "- **Default**: true")
		}
		if isDep {
			bullets = append(bullets, "- **Deprecated**: true")
		}
		if pubAt != "" {
			bullets = append(bullets, "- **Published**: "+pubAt)
		}
		if len(licenses) > 0 {
			bullets = append(bullets, "- **Licenses**: "+strings.Join(licenses, ", "))
		}
		bullets = append(bullets, "- **Advisories**: "+strconv.Itoa(advisories))
		blocks = append(blocks, strings.Join(bullets, "\n"))

		rec := map[string]any{
			"source":     "deps-dev",
			"system":     system,
			"name":       pkgName,
			"version":    ver,
			"isDefault":  isDef,
			"advisories": advisories,
		}
		if pubAt != "" {
			rec["publishedAt"] = pubAt
		}
		if len(licenses) > 0 {
			rec["licenses"] = licenses
		}
		return legacyWave2dFinalize(&DeclarativeFormattedDoc{
			Title:         title,
			PublishedTime: pubAt,
			Markdown:      strings.Join(blocks, "\n\n"),
			Records:       []map[string]any{rec},
			Total:         wave2dDevIntPtr(1),
			Returned:      wave2dDevIntPtr(1),
			Truncated:     wave2dDevBoolPtr(false),
		}, true)
	}

	pk, okPK := obj["packageKey"].(map[string]any)
	if !okPK {
		return nil, false
	}
	system := strings.ToLower(wave2dDevPlain(pk["system"], 32))
	pkgName := legacyWave2dDecodePkgName(jsonScalarToString(pk["name"]))
	if pkgName == "" {
		return nil, false
	}
	rawVers, _ := obj["versions"].([]any)
	if len(rawVers) == 0 {
		return nil, false
	}

	type depsVer struct {
		version      string
		publishedAt  string
		isDefault    bool
		isDeprecated bool
	}
	var parsedVers []depsVer
	var defaultVer *depsVer
	var latestNonDepStable *depsVer
	var latestNonDep *depsVer
	var latestAny *depsVer

	for _, el := range rawVers {
		vm, okVM := el.(map[string]any)
		if !okVM {
			continue
		}
		vkMap, _ := vm["versionKey"].(map[string]any)
		ver := wave2dPlainVersion(vkMap["version"])
		if ver == "" {
			continue
		}
		item := depsVer{
			version:      ver,
			publishedAt:  wave2dDevNormalizeDate(wave2dDevPlain(vm["publishedAt"], 48)),
			isDefault:    vm["isDefault"] == true,
			isDeprecated: vm["isDeprecated"] == true,
		}
		parsedVers = append(parsedVers, item)
		cp := item
		latestAny = &cp
		if item.isDefault {
			defaultVer = &cp
		}
		if !item.isDeprecated {
			if latestNonDep == nil || legacyWave2dCompareVersions(item.version, latestNonDep.version) > 0 {
				latestNonDep = &cp
			}
			if !legacyWave2dIsPrerelease(item.version) {
				if latestNonDepStable == nil || legacyWave2dCompareVersions(item.version, latestNonDepStable.version) > 0 {
					latestNonDepStable = &cp
				}
			}
		}
	}
	if len(parsedVers) == 0 {
		return nil, false
	}

	chosen := defaultVer
	if chosen == nil {
		chosen = latestNonDepStable
	}
	if chosen == nil {
		chosen = latestNonDep
	}
	if chosen == nil {
		chosen = latestAny
	}

	var ordered []depsVer
	ordered = append(ordered, *chosen)
	for i := len(parsedVers) - 1; i >= 0 && len(ordered) < wave2dDevMaxRecords; i-- {
		it := parsedVers[i]
		if it.version == chosen.version {
			continue
		}
		ordered = append(ordered, it)
	}

	var recs []map[string]any
	var rows [][]string
	for _, it := range ordered {
		rec := map[string]any{
			"source":       "deps-dev",
			"system":       system,
			"name":         pkgName,
			"version":      it.version,
			"isDefault":    it.isDefault,
			"isDeprecated": it.isDeprecated,
		}
		if it.publishedAt != "" {
			rec["publishedAt"] = it.publishedAt
		}
		recs = append(recs, rec)
		defLabel := "false"
		if it.isDefault {
			defLabel = "true"
		}
		rows = append(rows, []string{it.version, defLabel, wave2dDevFirstNonEmpty(it.publishedAt, "-")})
	}

	title := pkgName + " " + chosen.version
	if system != "" {
		title = system + ": " + title
	}
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	if system != "" {
		bullets = append(bullets, "- **System**: `"+system+"`")
	}
	bullets = append(bullets, "- **Selected Version**: `"+chosen.version+"`")
	if chosen.isDefault {
		bullets = append(bullets, "- **Default Release**: true")
	}
	if chosen.publishedAt != "" {
		bullets = append(bullets, "- **Published**: "+chosen.publishedAt)
	}
	bullets = append(bullets, "- **Total Versions**: "+strconv.Itoa(len(parsedVers)))
	blocks = append(blocks, strings.Join(bullets, "\n"))
	blocks = append(blocks, "## Versions\n\n"+formatDeclarativeGFMTable([]string{"Version", "Default", "Published"}, rows))

	total := len(parsedVers)
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:         title,
		PublishedTime: chosen.publishedAt,
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       recs,
		Total:         wave2dDevIntPtr(total),
		Returned:      wave2dDevIntPtr(len(recs)),
		Truncated:     wave2dDevBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return legacyWave2dFinalize(doc, true)
}

func frozenSnapcraftFormatJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	obj, ok := parsed.(map[string]any)
	if !ok || waveCommonIsJSONError(obj, &wave2dDevJSONErrorOpts) {
		return nil, false
	}
	if errList, okE := obj["error-list"].([]any); okE && len(errList) > 0 {
		return nil, false
	}
	snapObj, _ := obj["snap"].(map[string]any)
	name := wave2dDevFirstNonEmpty(wave2dDevPlain(obj["name"], 120), wave2dDevPlain(snapObj["name"], 120))
	if name == "" {
		return nil, false
	}
	dispTitle := wave2dDevFirstNonEmpty(wave2dDevPlain(snapObj["title"], 160), name)
	summary := wave2dDevPlain(snapObj["summary"], 400)
	desc := wave2dDevPlain(snapObj["description"], 2000)
	license := wave2dDevPlain(snapObj["license"], 160)
	publisher := ""
	if pub, okP := snapObj["publisher"].(map[string]any); okP {
		publisher = wave2dDevFirstNonEmpty(wave2dDevPlain(pub["display-name"], 160), wave2dDevPlain(pub["username"], 100))
	}

	type snapCh struct {
		channel     string
		risk        string
		version     string
		confinement string
		releasedAt  string
		arch        string
		rank        int
	}
	riskRank := func(r string) int {
		switch strings.ToLower(r) {
		case "stable":
			return 4
		case "candidate":
			return 3
		case "beta":
			return 2
		case "edge":
			return 1
		default:
			return 0
		}
	}

	var channels []snapCh
	var chosen *snapCh
	if chMap, okC := obj["channel-map"].([]any); okC {
		for _, el := range chMap {
			cm, okCM := el.(map[string]any)
			if !okCM {
				continue
			}
			chInfo, _ := cm["channel"].(map[string]any)
			risk := wave2dDevPlain(chInfo["risk"], 32)
			chName := wave2dDevPlain(chInfo["name"], 64)
			arch := wave2dDevPlain(chInfo["architecture"], 32)
			ver := wave2dDevPlain(cm["version"], 64)
			conf := wave2dDevPlain(cm["confinement"], 32)
			relAt := wave2dDevNormalizeDate(wave2dDevPlain(chInfo["released-at"], 48))
			if ver == "" {
				continue
			}
			item := snapCh{
				channel:     chName,
				risk:        risk,
				version:     ver,
				confinement: conf,
				releasedAt:  relAt,
				arch:        arch,
				rank:        riskRank(risk),
			}
			channels = append(channels, item)
			cp := item
			if chosen == nil || item.rank > chosen.rank || (item.rank == chosen.rank && legacyWave2dCompareVersions(item.version, chosen.version) > 0) {
				chosen = &cp
			}
		}
	}

	title := dispTitle
	ver := ""
	pubDate := ""
	if chosen != nil {
		ver = chosen.version
		pubDate = chosen.releasedAt
		title += " " + ver
	}
	title += " (Snapcraft)"

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Snap**: `"+name+"` (`sudo snap install "+name+"`)")
	if ver != "" {
		bullets = append(bullets, "- **Version**: `"+ver+"` (channel: `"+wave2dDevFirstNonEmpty(chosen.channel, chosen.risk, "stable")+"`)")
	}
	if publisher != "" {
		bullets = append(bullets, "- **Publisher**: "+escapeDeclMarkdownBrackets(publisher))
	}
	if license != "" {
		bullets = append(bullets, "- **License**: "+escapeDeclMarkdownBrackets(license))
	}
	if pubDate != "" {
		bullets = append(bullets, "- **Released**: "+pubDate)
	}
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if summary != "" {
		blocks = append(blocks, summary)
	}
	if desc != "" && desc != summary {
		blocks = append(blocks, desc)
	}

	sort.SliceStable(channels, func(i, j int) bool {
		if channels[i].rank != channels[j].rank {
			return channels[i].rank > channels[j].rank
		}
		return legacyWave2dCompareVersions(channels[i].version, channels[j].version) > 0
	})
	var recs []map[string]any
	var rows [][]string
	for _, ch := range channels {
		if len(recs) >= wave2dDevMaxRecords {
			break
		}
		rec := map[string]any{
			"source":    "os-package-pack",
			"ecosystem": "snapcraft",
			"name":      name,
			"channel":   wave2dDevFirstNonEmpty(ch.channel, ch.risk),
			"risk":      ch.risk,
			"version":   ch.version,
		}
		if ch.arch != "" {
			rec["arch"] = ch.arch
		}
		if ch.releasedAt != "" {
			rec["releasedAt"] = ch.releasedAt
		}
		recs = append(recs, rec)
		rows = append(rows, []string{wave2dDevFirstNonEmpty(ch.channel, ch.risk, "-"), ch.version, wave2dDevFirstNonEmpty(ch.arch, "-"), wave2dDevFirstNonEmpty(ch.confinement, "-")})
	}
	if len(rows) > 0 {
		blocks = append(blocks, "## Channels\n\n"+formatDeclarativeGFMTable([]string{"Channel", "Version", "Arch", "Confinement"}, rows))
	}
	if len(recs) == 0 {
		recs = append(recs, map[string]any{"source": "os-package-pack", "ecosystem": "snapcraft", "name": name})
	}

	total := len(channels)
	if total == 0 {
		total = len(recs)
	}
	truncated := total > len(recs)
	return legacyWave2dFinalize(&DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(wave2dDevFirstNonEmpty(summary, desc), 300),
		Author:        publisher,
		PublishedTime: pubDate,
		Markdown:      strings.Join(blocks, "\n\n"),
		Records:       recs,
		Total:         wave2dDevIntPtr(total),
		Returned:      wave2dDevIntPtr(len(recs)),
		Truncated:     wave2dDevBoolPtr(truncated),
	}, true)
}

func frozenRepologyFormatJSON(parsed any, origURL string) (*DeclarativeFormattedDoc, bool) {
	if obj, isObj := parsed.(map[string]any); isObj {
		if waveCommonIsJSONError(obj, &wave2dDevJSONErrorOpts) {
			return nil, false
		}
		return nil, false
	}
	arr, isArr := parsed.([]any)
	if !isArr || len(arr) == 0 {
		return nil, false
	}

	type repRow struct {
		repo       string
		name       string
		version    string
		status     string
		summary    string
		licenses   []string
		vulnerable bool
		rank       int
	}
	statusRank := func(s string) int {
		switch strings.ToLower(s) {
		case "newest":
			return 5
		case "unique":
			return 4
		case "outdated":
			return 3
		case "legacy":
			return 2
		case "devel":
			return 1
		default:
			return 0
		}
	}

	var items []repRow
	for _, el := range arr {
		m, okM := el.(map[string]any)
		if !okM {
			continue
		}
		repo := wave2dDevPlain(m["repo"], 80)
		ver := wave2dDevPlain(m["version"], 64)
		name := wave2dDevFirstNonEmpty(wave2dDevPlain(m["visiblename"], 140), wave2dDevPlain(m["srcname"], 140))
		if repo == "" || ver == "" {
			continue
		}
		st := strings.ToLower(wave2dDevPlain(m["status"], 32))
		vuln, _ := m["vulnerable"].(bool)
		items = append(items, repRow{
			repo:       repo,
			name:       name,
			version:    ver,
			status:     st,
			summary:    wave2dDevPlain(m["summary"], 400),
			licenses:   wave2dDevStringSlice(m["licenses"], 5),
			vulnerable: vuln,
			rank:       statusRank(st),
		})
	}
	if len(items) == 0 {
		return nil, false
	}

	sort.SliceStable(items, func(i, j int) bool {
		if items[i].rank != items[j].rank {
			return items[i].rank > items[j].rank
		}
		return legacyWave2dCompareVersions(items[i].version, items[j].version) > 0
	})

	lead := items[0]
	projName := wave2dDevFirstNonEmpty(lead.name, ExtractSlugTitleFromURL(origURL), "Repology Project")
	if u, err := url.Parse(origURL); err == nil {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 2 && parts[0] == "project" && parts[1] != "" {
			projName = SanitizeSchemaPlainField(parts[1], 140)
		} else if len(parts) > 0 && parts[len(parts)-1] != "" && parts[len(parts)-1] != "versions" {
			projName = SanitizeSchemaPlainField(parts[len(parts)-1], 140)
		}
	}

	var recs []map[string]any
	var rows [][]string
	for _, it := range items {
		if len(recs) >= wave2dDevMaxRecords {
			break
		}
		rec := map[string]any{
			"source":     "repology",
			"repo":       it.repo,
			"name":       wave2dDevFirstNonEmpty(it.name, projName),
			"version":    it.version,
			"status":     it.status,
			"vulnerable": it.vulnerable,
		}
		if len(it.licenses) > 0 {
			rec["licenses"] = it.licenses
		}
		recs = append(recs, rec)
		rows = append(rows, []string{it.repo, wave2dDevFirstNonEmpty(it.name, projName), it.version, wave2dDevFirstNonEmpty(it.status, "-")})
	}

	title := projName + " " + lead.version + " (Repology)"
	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	var bullets []string
	bullets = append(bullets, "- **Newest Version**: `"+lead.version+"` (status: `"+wave2dDevFirstNonEmpty(lead.status, "unknown")+"`)")
	bullets = append(bullets, "- **Package Entries**: "+strconv.Itoa(len(items)))
	blocks = append(blocks, strings.Join(bullets, "\n"))
	if lead.summary != "" {
		blocks = append(blocks, lead.summary)
	}
	blocks = append(blocks, formatDeclarativeGFMTable([]string{"Repository", "Package", "Version", "Status"}, rows))

	total := len(items)
	truncated := total > len(recs)
	doc := &DeclarativeFormattedDoc{
		Title:       title,
		Description: sliceRunesMax(lead.summary, 300),
		Markdown:    strings.Join(blocks, "\n\n"),
		Records:     recs,
		Total:       wave2dDevIntPtr(total),
		Returned:    wave2dDevIntPtr(len(recs)),
		Truncated:   wave2dDevBoolPtr(truncated),
	}
	if truncated {
		doc.NextCursor = strconv.Itoa(len(recs))
	}
	return legacyWave2dFinalize(doc, true)
}

func frozenChocolateyFormatODataXML(rawXML, origURL string) (*DeclarativeFormattedDoc, bool) {
	clean := strings.TrimSpace(strings.TrimPrefix(stripInvisibleAndNUL(rawXML), "\ufeff"))
	if clean == "" {
		return nil, false
	}
	probe := clean
	if len(probe) > 4096 {
		probe = probe[:4096]
	}
	low := strings.ToLower(probe)
	if strings.Contains(low, "<!doctype html") || strings.Contains(low, "<html") {
		return nil, false
	}
	if !strings.Contains(low, "<feed") && !strings.Contains(low, "<entry") {
		return nil, false
	}

	type chocoEntry struct {
		id          string
		version     string
		title       string
		description string
		authors     string
		projectURL  string
		published   string
		isLatest    bool
	}

	dec := xml.NewDecoder(strings.NewReader(clean))
	dec.Strict = false
	var stack []string
	var entries []chocoEntry
	var cur *chocoEntry
	tokens := 0

	for {
		tok, err := dec.Token()
		if err == io.EOF || err != nil {
			break
		}
		tokens++
		if tokens > wave2dDevMaxXMLTokens {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			stack = append(stack, name)
			if name == "entry" {
				cur = &chocoEntry{}
			}
		case xml.EndElement:
			name := strings.ToLower(t.Name.Local)
			if name == "entry" && cur != nil {
				if cur.id != "" || cur.title != "" {
					entries = append(entries, *cur)
				}
				cur = nil
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if cur == nil || len(stack) == 0 {
				continue
			}
			txt := strings.TrimSpace(string(t))
			if txt == "" {
				continue
			}
			switch stack[len(stack)-1] {
			case "id":
				if cur.id == "" && !strings.HasPrefix(txt, "http") {
					cur.id = SanitizeSchemaPlainField(txt, 140)
				}
			case "version":
				cur.version = wave2dPlainVersion(txt)
			case "title":
				if cur.title == "" {
					cur.title = SanitizeSchemaPlainField(txt, 200)
				}
			case "description":
				if cur.description == "" {
					cur.description = SanitizeSchemaPlainField(txt, 800)
				}
			case "authors":
				if cur.authors == "" {
					cur.authors = SanitizeSchemaPlainField(txt, 160)
				}
			case "projecturl":
				if cur.projectURL == "" {
					cur.projectURL = wave2dDevValidHTTPS(txt)
				}
			case "published", "lastupdated":
				if cur.published == "" {
					cur.published = wave2dDevNormalizeDate(txt)
				}
			case "islatestversion":
				cur.isLatest = strings.EqualFold(txt, "true")
			}
		}
	}
	if len(entries) == 0 {
		return nil, false
	}

	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].isLatest != entries[j].isLatest {
			return entries[i].isLatest
		}
		preI := legacyWave2dIsPrerelease(entries[i].version)
		preJ := legacyWave2dIsPrerelease(entries[j].version)
		if preI != preJ {
			return !preI
		}
		return legacyWave2dCompareVersions(entries[i].version, entries[j].version) > 0
	})

	lead := entries[0]
	pkgName := wave2dDevFirstNonEmpty(lead.title, lead.id)
	title := pkgName
	if lead.version != "" {
		title += " " + lead.version
	}
	title += " (Chocolatey)"

	var recs []map[string]any
	var rows [][]string
	var links []string
	for _, e := range entries {
		if len(recs) >= wave2dDevMaxRecords {
			break
		}
		rec := map[string]any{
			"source":    "os-package-pack",
			"ecosystem": "chocolatey",
			"id":        wave2dDevFirstNonEmpty(e.id, e.title),
			"version":   e.version,
		}
		if e.published != "" {
			rec["publishedAt"] = e.published
		}
		if e.projectURL != "" {
			rec["url"] = e.projectURL
			links = append(links, e.projectURL)
		}
		recs = append(recs, rec)
		rows = append(rows, []string{wave2dDevFirstNonEmpty(e.id, e.title), wave2dDevFirstNonEmpty(e.version, "-"), wave2dDevFirstNonEmpty(e.published, "-")})
	}

	var blocks []string
	blocks = append(blocks, "# "+escapeDeclMarkdownBrackets(title))
	if lead.id != "" {
		blocks = append(blocks, "- **Install**: `choco install "+lead.id+"`")
	}
	if lead.description != "" {
		blocks = append(blocks, lead.description)
	}
	blocks = append(blocks, formatDeclarativeGFMTable([]string{"Package", "Version", "Published"}, rows))

	total := len(entries)
	truncated := total > len(recs)
	return legacyWave2dFinalize(&DeclarativeFormattedDoc{
		Title:         title,
		Description:   sliceRunesMax(lead.description, 300),
		Author:        lead.authors,
		PublishedTime: lead.published,
		Markdown:      strings.Join(blocks, "\n\n"),
		Links:         links,
		Records:       recs,
		Total:         wave2dDevIntPtr(total),
		Returned:      wave2dDevIntPtr(len(recs)),
		Truncated:     wave2dDevBoolPtr(truncated),
	}, true)
}

func loadBatch26Manifest(t *testing.T, adapterID string) *DeclarativeAdapterManifest {
	t.Helper()
	reg := loadRegistry()
	if reg == nil || reg.byID == nil {
		t.Fatal("loadRegistry returned nil")
	}
	m := reg.byID[adapterID]
	if m == nil {
		t.Fatalf("manifest %q not found in registry", adapterID)
	}
	return m
}

// acceptDSLExecutableURISchemeSecurityImprovement accepts the intentional DSL Stage 3 security hardening where
// `enforceStandaloneMetaInvariants` / `enforceStandaloneRecordStringInvariants` clear top-level metadata or
// record string fields that start with an executable URI scheme (`javascript:`, `vbscript:`, `data:text/html`,
// `file:`, `blob:`), whereas legacy Go formatters left unvalidated scalar strings as-is.
func acceptDSLExecutableURISchemeSecurityImprovement(_ string, _ string, wantOK bool, wantDoc *DeclarativeFormattedDoc, gotOK bool, gotDoc *DeclarativeFormattedDoc) bool {
	hasExecScheme := func(s string) bool {
		low := strings.ToLower(strings.TrimSpace(s))
		return strings.HasPrefix(low, "javascript:") ||
			strings.HasPrefix(low, "vbscript:") ||
			strings.HasPrefix(low, "data:text/html") ||
			strings.HasPrefix(low, "file:") ||
			strings.HasPrefix(low, "blob:")
	}
	if wantOK && !gotOK && wantDoc != nil && hasExecScheme(wantDoc.Title) {
		return true
	}
	if !wantOK || !gotOK || wantDoc == nil || gotDoc == nil {
		return false
	}
	cp := *wantDoc
	if hasExecScheme(cp.Title) {
		cp.Title = ""
	}
	if hasExecScheme(cp.Description) {
		cp.Description = ""
	}
	if hasExecScheme(cp.Author) {
		cp.Author = ""
	}
	if hasExecScheme(cp.PublishedTime) {
		cp.PublishedTime = ""
	}
	if len(wantDoc.Records) > 0 {
		recs := make([]map[string]any, len(wantDoc.Records))
		for i, r := range wantDoc.Records {
			nr := make(map[string]any, len(r))
			for k, v := range r {
				if s, ok := v.(string); ok && hasExecScheme(s) {
					continue
				}
				if arr, ok := v.([]string); ok {
					filtered := make([]string, 0, len(arr))
					for _, el := range arr {
						if !hasExecScheme(el) {
							filtered = append(filtered, el)
						}
					}
					if len(filtered) == 0 {
						continue
					}
					nr[k] = filtered
					continue
				}
				if arr, ok := v.([]any); ok {
					filtered := make([]any, 0, len(arr))
					for _, el := range arr {
						if s, okS := el.(string); okS && hasExecScheme(s) {
							continue
						}
						filtered = append(filtered, el)
					}
					if len(filtered) == 0 {
						continue
					}
					nr[k] = filtered
					continue
				}
				nr[k] = v
			}
			recs[i] = nr
		}
		cp.Records = recs
	}
	wb, _ := json.Marshal(&cp)
	gb, _ := json.Marshal(gotDoc)
	return bytes.Equal(wb, gb)
}

func TestBatch26DepsDevDiffFuzzParity(t *testing.T) {
	m := loadBatch26Manifest(t, "deps-dev")
	runFixtureSeededJSONDiffFuzz(t, m, "developer/deps-dev", 2601, 2500, frozenDepsDevFormatJSON, acceptDSLExecutableURISchemeSecurityImprovement)
}

func TestBatch26RepologyDiffFuzzParity(t *testing.T) {
	m := loadBatch26Manifest(t, "repology")
	runFixtureSeededJSONDiffFuzz(t, m, "developer/repology", 2602, 2500, frozenRepologyFormatJSON, acceptDSLExecutableURISchemeSecurityImprovement)
}

func TestBatch26SnapcraftDiffFuzzParity(t *testing.T) {
	m := loadBatch26Manifest(t, "os-package-pack")
	files, _ := filepath.Glob(filepath.Join("adapters", "developer/os-package-pack", "fixtures", "snapcraft*.json"))
	type seedCase struct {
		inURL  string
		parsed any
	}
	var seeds []seedCase
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var fx struct {
			Mode        string `json:"mode"`
			InputURL    string `json:"inputUrl"`
			MockPayload string `json:"mockPayload"`
		}
		if err := json.Unmarshal(raw, &fx); err != nil || fx.Mode != "twin" {
			continue
		}
		if p, ok := decodeJSONWithNumbers([]byte(fx.MockPayload)); ok {
			seeds = append(seeds, seedCase{inURL: fx.InputURL, parsed: p})
		}
	}
	if len(seeds) == 0 {
		t.Fatal("no snapcraft twin fixture seeds found")
	}
	rng := rand.New(rand.NewSource(2603))
	accepted := 0
	for i := 0; i < 2500; i++ {
		sc := seeds[i%len(seeds)]
		mut := diffFuzzMutateJSON(rng, sc.parsed, 0)
		if rng.Intn(3) == 0 {
			mut = diffFuzzMutateJSON(rng, mut, 0)
		}
		payloadBytes, err := json.Marshal(mut)
		if err != nil {
			continue
		}
		payload := string(payloadBytes)
		reparsed, okDec := decodeJSONWithNumbers(payloadBytes)
		if !okDec {
			continue
		}
		u, _ := url.Parse(sc.inURL)
		host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
		tw, okTw := resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
		if !okTw || tw == nil {
			t.Fatalf("resolveManifestTwinOnParsedURL(%s) failed", sc.inURL)
		}
		wantDoc, wantOK := frozenSnapcraftFormatJSON(reparsed, tw.FetchURL)
		gotDoc, gotOK := tw.Format(payload)
		if wantOK {
			accepted++
		}
		if wantOK != gotOK {
			if acceptDSLExecutableURISchemeSecurityImprovement(payload, tw.FetchURL, wantOK, wantDoc, gotOK, gotDoc) {
				continue
			}
			t.Fatalf("snapcraft trial %d (%s): legacy ok=%v != dslV2 ok=%v\npayload: %s", i, tw.FetchURL, wantOK, gotOK, payload)
		}
		if !wantOK {
			continue
		}
		wantBytes, _ := json.Marshal(wantDoc)
		gotBytes, _ := json.Marshal(gotDoc)
		if !bytes.Equal(wantBytes, gotBytes) {
			if acceptDSLExecutableURISchemeSecurityImprovement(payload, tw.FetchURL, wantOK, wantDoc, gotOK, gotDoc) {
				continue
			}
			t.Fatalf("snapcraft trial %d (%s): doc mismatch\nlegacy: %s\ndslV2:  %s\npayload: %s", i, tw.FetchURL, wantBytes, gotBytes, payload)
		}
	}
	if accepted == 0 {
		t.Fatal("snapcraft: 0 mutated payloads accepted")
	}
}

func TestBatch26ChocolateyXMLDiffFuzzParity(t *testing.T) {
	m := loadBatch26Manifest(t, "os-package-pack")
	inURL := "https://community.chocolatey.org/api/v2/Packages()?$filter=(tolower(Id)%20eq%20'git')"
	u, _ := url.Parse(inURL)
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	rawParts := splitNonEmptyEscapedSegments(u.EscapedPath())
	tw, okTw := resolveManifestTwinOnParsedURL(m, u, host, rawParts, DeclarativeResolveOptions{})
	if !okTw || tw == nil {
		t.Fatalf("resolveManifestTwinOnParsedURL(%s) failed", inURL)
	}

	rng := rand.New(rand.NewSource(2604))
	xmlEsc := func(s string) string {
		r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
		return r.Replace(s)
	}
	dates := []string{
		"2026-10-15T12:00:00Z",
		"2026-02-30T00:00:00Z",
		"2026-11-01",
		"Mon, 02 Nov 2026 15:04:05 GMT",
		"not-a-date",
		"",
	}
	urls := []string{
		"https://gitforwindows.org",
		"https://gitforwindows.org/docs",
		"http://insecure.example.com",
		"javascript:alert(1)",
		"",
	}
	ids := []string{"git", "git.install", "https://community.chocolatey.org/Packages(Id='git')", "", "   "}
	titles := []string{"Git", "Git &gt; Windows [x64]", "", "   "}

	accepted := 0
	for trial := 0; trial < 1500; trial++ {
		if trial%25 == 0 {
			// Negative / HTML / empty probes.
			bad := []string{
				"",
				"<!doctype html><html><body><entry><title>Git</title></entry></body></html>",
				"<rss><channel><item><title>x</title></item></channel></rss>",
				"<feed></feed>",
			}[rng.Intn(4)]
			wDoc, wOK := frozenChocolateyFormatODataXML(bad, inURL)
			gDoc, gOK := tw.Format(bad)
			if wOK != gOK {
				t.Fatalf("chocolatey negative trial %d: legacy ok=%v (doc=%+v) != dsl ok=%v (doc=%+v)", trial, wOK, wDoc, gOK, gDoc)
			}
			continue
		}

		nEntries := 1 + rng.Intn(8)
		if rng.Intn(12) == 0 {
			nEntries = 26 + rng.Intn(4)
		}
		var sb strings.Builder
		useFeed := rng.Intn(5) > 0
		if useFeed {
			sb.WriteString(`<?xml version="1.0" encoding="utf-8"?><feed xmlns:d="http://schemas.microsoft.com/ado/2007/08/dataservices" xmlns:m="http://schemas.microsoft.com/ado/2007/08/dataservices/metadata">`)
		}
		for j := 0; j < nEntries; j++ {
			sb.WriteString("<entry>")
			idVal := ids[rng.Intn(len(ids))]
			titleVal := titles[rng.Intn(len(titles))]
			verVal := batch23VersionGen(rng)
			descVal := []string{"Fast version control &gt; system", "", "Line 1\nLine 2"}[rng.Intn(3)]
			authVal := []string{"Johannes Schindelin", "", "Team [Git]"}[rng.Intn(3)]
			pubVal := dates[rng.Intn(len(dates))]
			updVal := dates[rng.Intn(len(dates))]
			urlVal := urls[rng.Intn(len(urls))]
			latestVal := []string{"true", "false", "TRUE", ""}[rng.Intn(4)]

			if rng.Intn(2) == 0 {
				sb.WriteString("<id>https://community.chocolatey.org/api/v2/Packages(Id='git')</id>")
			}
			if titleVal != "" && rng.Intn(2) == 0 {
				sb.WriteString("<title>" + xmlEsc(titleVal) + "</title>")
			}
			if pubVal != "" && rng.Intn(2) == 0 {
				sb.WriteString("<published>" + xmlEsc(pubVal) + "</published>")
			}
			sb.WriteString("<m:properties>")
			if idVal != "" {
				sb.WriteString("<d:Id>" + xmlEsc(idVal) + "</d:Id>")
			}
			if titleVal != "" {
				sb.WriteString("<d:Title>" + xmlEsc(titleVal) + "</d:Title>")
			}
			sb.WriteString("<d:Version>" + xmlEsc(verVal) + "</d:Version>")
			if descVal != "" {
				sb.WriteString("<d:Description>" + xmlEsc(descVal) + "</d:Description>")
			}
			if authVal != "" {
				sb.WriteString("<d:Authors>" + xmlEsc(authVal) + "</d:Authors>")
			}
			if urlVal != "" {
				sb.WriteString("<d:ProjectUrl>" + xmlEsc(urlVal) + "</d:ProjectUrl>")
			}
			if updVal != "" {
				sb.WriteString("<d:LastUpdated>" + xmlEsc(updVal) + "</d:LastUpdated>")
			}
			if latestVal != "" {
				sb.WriteString("<d:IsLatestVersion>" + xmlEsc(latestVal) + "</d:IsLatestVersion>")
			}
			sb.WriteString("</m:properties></entry>")
			if !useFeed {
				break
			}
		}
		if useFeed {
			sb.WriteString("</feed>")
		}
		rawXML := sb.String()
		wantDoc, wantOK := frozenChocolateyFormatODataXML(rawXML, inURL)
		gotDoc, gotOK := tw.Format(rawXML)
		if wantOK {
			accepted++
		}
		if wantOK != gotOK {
			if acceptDSLExecutableURISchemeSecurityImprovement(rawXML, inURL, wantOK, wantDoc, gotOK, gotDoc) {
				continue
			}
			t.Fatalf("chocolatey trial %d: legacy ok=%v != dslV2 ok=%v\nxml: %s", trial, wantOK, gotOK, rawXML)
		}
		if !wantOK {
			continue
		}
		wantBytes, _ := json.Marshal(wantDoc)
		gotBytes, _ := json.Marshal(gotDoc)
		if !bytes.Equal(wantBytes, gotBytes) {
			if acceptDSLExecutableURISchemeSecurityImprovement(rawXML, inURL, wantOK, wantDoc, gotOK, gotDoc) {
				continue
			}
			t.Fatalf("chocolatey trial %d: doc mismatch\nlegacy: %s\ndslV2:  %s\nxml: %s", trial, wantBytes, gotBytes, rawXML)
		}
	}
	if accepted == 0 {
		t.Fatal("chocolatey: 0 mutated XML payloads accepted")
	}
}
