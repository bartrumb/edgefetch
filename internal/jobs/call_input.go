package jobs

import (
	"encoding/base64"
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

const maxQueryChars = 256

// callInput is a jobs search request after checking.
type callInput struct {
	query   string
	company string
	domains []string
	// scoped is set when the search is limited to a company or domains.
	scoped bool

	places           []string // locations other than "remote"
	remote           *bool
	includeHybrid    bool
	minBase          *float64
	minBaseMode      string
	basis            string
	strictPay        bool
	postedWithinDays *float64
	exclude          []JobExcludeEntry

	limit          int
	offset         int
	boardOffset    int
	hasBoardOffset bool
	icimsPage      string
	resume         *continuation

	includeBuiltIn     bool
	includePublicFeeds bool
	fallbackSearch     bool
	target             string
	site               string
}

func (in *callInput) wantsRemote() bool { return in.remote != nil && *in.remote }

func inputProblem(code, message string) map[string]any {
	return map[string]any{"ok": false, "error": code, "message": message}
}

var (
	reURLScheme        = newLazyRegexp(`(?i)^https?://`)
	rePathOnward       = newLazyRegexp(`/.*$`)
	reDomainName       = newLazyRegexp(`(?i)^[a-z0-9.-]+\.[a-z]{2,}$`)
	reIcimsCursor      = newLazyRegexp(`(?i)^pr=([0-9]+)$`)
	reBoardMatchCursor = newLazyRegexp(`(?i)^board:([0-9]+):match:([0-9]+)$`)
	reBoardCursor      = newLazyRegexp(`(?i)^board:([0-9]+)$`)
	reMatchCursor      = newLazyRegexp(`(?i)^match:([0-9]+)$`)
	reOnlyDigits       = newLazyRegexp(`^[0-9]+$`)
	remoteLocation     = map[string]bool{"remote": true, "anywhere": true, "work from home": true, "wfh": true}
)

// boundedText reads a text field. ok is false when it is too long.
func boundedText(v any, maxChars int) (string, bool) {
	s, _ := v.(string)
	if len(s) > 4096 && lenUTF16(s) > 4096 {
		return "", false
	}
	s = trimSpaceJS(s)
	return s, len(s) <= maxChars || lenUTF16(s) <= maxChars
}

func firstItems(v any, n int) []any {
	var list []any
	switch typed := v.(type) {
	case []any:
		list = typed
	case []string:
		for _, s := range typed {
			list = append(list, s)
		}
	}
	return list[:min(len(list), n)]
}

func readCallInput(payload map[string]any) (callInput, map[string]any) {
	in := callInput{
		includeHybrid: payload["includeHybrid"] == true, strictPay: payload["strictPay"] == true,
		includeBuiltIn: payload["includeBuiltIn"] == true, includePublicFeeds: payload["includePublicFeeds"] == true,
		fallbackSearch: payload["fallbackSearch"] == true, limit: 20, minBaseMode: "floor",
	}
	var ok bool
	if in.query, ok = boundedText(payload["query"], maxQueryChars); !ok {
		return in, inputProblem("invalid_query", "`query` must be at most 256 characters.")
	}
	if in.company, ok = boundedText(payload["company"], 128); !ok {
		return in, inputProblem("invalid_company", "`company` must be at most 128 characters.")
	}
	in.target, _ = payload["target"].(string)
	in.site, _ = payload["site"].(string)
	for _, v := range firstItems(payload["domains"], 25) {
		d, isText := v.(string)
		if !isText || lenUTF16(d) > 256 || len(in.domains) == 10 {
			continue
		}
		d = strings.ToLower(rePathOnward.ReplaceAllString(reURLScheme.ReplaceAllString(trimSpaceJS(d), ""), ""))
		if reDomainName.MatchString(d) {
			in.domains = append(in.domains, d)
		}
	}
	in.scoped = in.company != "" || len(in.domains) > 0

	remoteNamed := false
	for _, v := range firstItems(payload["locations"], 32) {
		s, _ := v.(string)
		s = strings.ToLower(trimSpaceJS(sliceUTF16Max(s, 160)))
		if remoteLocation[s] {
			remoteNamed = true
		} else if s != "" {
			in.places = append(in.places, s)
		}
	}
	if b, isBool := payload["remote"].(bool); isBool {
		in.remote = &b
	} else if remoteNamed {
		in.remote = boolPtr(true)
	}
	if f, isNum := number(payload["minBase"]); isNum && f > 0 {
		in.minBase = &f
	}
	if mode := payload["minBaseMode"]; mode == "ceiling" || mode == "overlap" {
		in.minBaseMode = mode.(string)
	}
	if rawBasis, isText := payload["basis"].(string); isText {
		switch strings.ToLower(trimSpaceJS(rawBasis)) {
		case "base", "total", "ote", "all":
			in.basis = strings.ToLower(trimSpaceJS(rawBasis))
		}
	}
	if f, isNum := number(payload["postedWithinDays"]); isNum && f > 0 {
		in.postedWithinDays = &f
	}
	if f, isNum := number(payload["limit"]); isNum {
		in.limit = int(min(50, max(1, math.Floor(f))))
	}
	in.readPosition(payload)
	for _, v := range firstItems(payload["exclude"], 200) {
		if entry, isMap := v.(map[string]any); isMap {
			field := func(k string, n int) string {
				s, _ := entry[k].(string)
				return trimSpaceJS(sliceUTF16Max(s, n))
			}
			in.exclude = append(in.exclude, JobExcludeEntry{
				Company: strings.ToLower(field("company", 256)), Title: strings.ToLower(field("title", 256)), URL: cleanURLKey(field("url", 2048)),
			})
		}
	}
	return in, nil
}

// readPosition reads where the search starts: a matched-result offset / "match:<n>" cursor,
// a raw boardOffset / numeric board cursor, an iCIMS page, or the rest of a broad search.
func (in *callInput) readPosition(payload map[string]any) {
	cursor, _ := payload["cursor"].(string)
	cursor = trimSpaceJS(cursor)
	if m := reIcimsCursor.FindStringSubmatch(cursor); m != nil {
		in.icimsPage = m[1]
	}
	if f, isNum := number(payload["boardOffset"]); isNum && f >= 0 {
		in.boardOffset = int(min(10000, math.Floor(f)))
		in.hasBoardOffset = true
	} else if m := reBoardMatchCursor.FindStringSubmatch(cursor); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			n = 10000
		}
		in.boardOffset = min(10000, n)
	} else if m := reBoardCursor.FindStringSubmatch(cursor); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			n = 10000
		}
		in.boardOffset = min(10000, n)
	} else if reOnlyDigits.MatchString(cursor) {
		n, err := strconv.Atoi(cursor)
		if err != nil {
			n = 10000
		}
		in.boardOffset = min(10000, n)
	}
	if f, isNum := number(payload["offset"]); isNum && f >= 0 {
		in.offset = int(min(10000, math.Floor(f)))
	} else if m := reBoardMatchCursor.FindStringSubmatch(cursor); m != nil {
		n, err := strconv.Atoi(m[2])
		if err != nil {
			n = 10000
		}
		in.offset = min(10000, n)
	} else if m := reMatchCursor.FindStringSubmatch(cursor); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			n = 10000
		}
		in.offset = min(10000, n)
	}
	if !in.scoped {
		in.resume = decodeContinuation(cursor, in.continuationQuery())
	}
}

const (
	continuationPrefix   = "jc1."
	maxContinuationURLs  = 60
	maxContinuationChars = 16384
)

// continuation is the rest of a broad search: the query it belongs to, and the boards and postings not read yet.
type continuation struct {
	Query    string   `json:"q"`
	Boards   []string `json:"b"`
	Postings []string `json:"p"`
}

func (s *continuation) size() int {
	if s == nil {
		return 0
	}
	return len(s.Boards) + len(s.Postings)
}

func (in *callInput) continuationQuery() string {
	return MarshalNoEscape([]any{strings.ToLower(in.query), in.remote})
}

func (s *continuation) encode() string {
	return continuationPrefix + base64.RawURLEncoding.EncodeToString([]byte(MarshalNoEscape(s)))
}

// decodeContinuation reads a cursor made by encode for the same query. Only https URLs are kept, and the caller keeps
// only known job-board hosts, so a hand-made cursor cannot point the hub at other sites.
func decodeContinuation(cursor, query string) *continuation {
	body, ok := strings.CutPrefix(cursor, continuationPrefix)
	if !ok || len(cursor) > maxContinuationChars {
		return nil
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(strings.NewReplacer("-", "+", "_", "/").Replace(body), "="))
	if err != nil {
		return nil
	}
	var parsed struct {
		Query    any   `json:"q"`
		Boards   []any `json:"b"`
		Postings []any `json:"p"`
	}
	if json.Unmarshal(raw, &parsed) != nil || parsed.Query != query || parsed.Boards == nil || parsed.Postings == nil {
		return nil
	}
	clean := func(list []any) []string {
		out := []string{}
		for _, v := range list {
			if s, isText := v.(string); isText && len(out) < maxContinuationURLs && lenUTF16(s) <= 2048 && strings.HasPrefix(s, "https://") {
				out = append(out, s)
			}
		}
		return out
	}
	return &continuation{Query: query, Boards: clean(parsed.Boards), Postings: clean(parsed.Postings)}
}
