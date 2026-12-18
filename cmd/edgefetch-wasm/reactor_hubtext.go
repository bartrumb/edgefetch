package main

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/passages"
	"github.com/bartrumb/edgefetch/v2/internal/politeness"
	"github.com/bartrumb/edgefetch/v2/internal/saferegex"
	"github.com/bartrumb/edgefetch/v2/internal/sitemap"
)

// handleHubTextRawRPC serves the hub's plain-text ops: one call per file, with the text passed raw.
func handleHubTextRawRPC(op string, meta json.RawMessage, rawStr string) (any, bool, error) {
	switch op {
	case "robots_parse":
		var p struct {
			UserAgent string `json:"userAgent"`
		}
		if err := json.Unmarshal(meta, &p); err != nil {
			return nil, true, err
		}
		e := politeness.ParseRobotsTxt(rawStr, p.UserAgent, time.Time{})
		return map[string]any{
			"rules":           encodeRobotsRules(e.Rules),
			"crawlDelayMs":    e.CrawlDelay.Milliseconds(),
			"disallowAiInput": e.DisallowAIInput,
		}, true, nil

	case "robots_allowed":
		var p struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal(meta, &p); err != nil {
			return nil, true, err
		}
		e := politeness.RobotsEntry{Rules: decodeRobotsRules(rawStr)}
		return map[string]any{"allowed": e.Allowed(p.Path)}, true, nil

	case "passages_split":
		var p struct {
			TargetChars  int `json:"targetChars"`
			OverlapChars int `json:"overlapChars"`
		}
		if err := json.Unmarshal(meta, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{"chunks": passages.Split(rawStr, p.TargetChars, p.OverlapChars)}, true, nil

	case "passages_rank":
		return rankPassages(meta, rawStr)

	case "sitemap_locs":
		var p struct {
			Limit int `json:"limit"` // 0 means all
		}
		if err := json.Unmarshal(meta, &p); err != nil {
			return nil, true, err
		}
		locs, next := []string{}, 0
		seen := map[string]bool{}
		sitemap.Locs(rawStr, func(raw string, end int) bool {
			if !seen[raw] {
				seen[raw] = true
				locs = append(locs, raw)
			}
			if p.Limit > 0 && len(locs) >= p.Limit {
				next = extract.UTF16Len(rawStr[:end])
				return false
			}
			return true
		})
		return map[string]any{"isIndex": sitemap.IsIndex(rawStr), "locs": locs, "next": next}, true, nil

	case "anchor_titles":
		return map[string]any{"titles": extract.AnchorTitles(rawStr)}, true, nil

	case "user_regex": // the JSON list of patterns is the raw text; null stands for a refused one
		var p struct {
			Flags string `json:"flags"`
		}
		var patterns []string
		if err := errors.Join(json.Unmarshal(meta, &p), json.Unmarshal([]byte(rawStr), &patterns)); err != nil {
			return nil, true, err
		}
		type compiled struct {
			RE2  string `json:"re2"`
			Hint string `json:"hint"`
		}
		out := make([]*compiled, len(patterns))
		for i, pattern := range patterns {
			if re2, hint, ok := saferegex.Compile(pattern, p.Flags); ok {
				out[i] = &compiled{re2, hint}
			}
		}
		return map[string]any{"patterns": out}, true, nil

	default:
		return nil, false, nil
	}
}

// rankPassages reads the chunks as "heading\ntext\n" back to back, with the UTF-16 length of each part in meta. Chunks
// that do not fit one engine input come in several calls: each returns the stats so far, and the last one ranks.
func rankPassages(meta json.RawMessage, raw string) (any, bool, error) {
	var p struct {
		Query   string           `json:"query"`
		TopK    int              `json:"topK"`
		Lengths []int            `json:"lengths"`
		Prior   []passages.Stats `json:"prior"`
		More    bool             `json:"more"`
	}
	if err := json.Unmarshal(meta, &p); err != nil {
		return nil, true, err
	}
	next := func(units int) string {
		end := 0
		for end < len(raw) && units > 0 {
			switch c := raw[end]; {
			case c < 0x80:
				end, units = end+1, units-1
			case c < 0xE0:
				end, units = end+2, units-1
			case c < 0xF0:
				end, units = end+3, units-1
			default:
				end, units = end+4, units-2
			}
		}
		end = min(end, len(raw))
		part := raw[:end]
		raw = raw[min(end+1, len(raw)):]
		return part
	}
	chunks := make([]passages.Chunk, len(p.Lengths)/2)
	for i := range chunks {
		chunks[i].Heading = next(p.Lengths[2*i])
		chunks[i].Text = next(p.Lengths[2*i+1])
	}
	terms := passages.QueryTerms(p.Query)
	stats := append(p.Prior, passages.CollectStats(chunks, terms)...)
	if p.More {
		return map[string]any{"stats": stats}, true, nil
	}
	ranked := passages.RankStats(stats, p.TopK)
	if len(terms) == 0 {
		for i := range ranked {
			ranked[i].Score = 1
		}
	}
	order := make([][2]float64, len(ranked))
	for i, r := range ranked {
		order[i] = [2]float64{float64(r.Index), r.Score}
	}
	return map[string]any{"ranked": order}, true, nil
}

// Rules travel as one "+pattern" (allow) or "-pattern" (disallow) per line. A pattern cannot contain a line break, and
// the largest robots.txt still fits one engine input, which a JSON list of rules would not.
func encodeRobotsRules(rules []politeness.RobotsRule) string {
	var b strings.Builder
	for i, r := range rules {
		if i > 0 {
			b.WriteByte('\n')
		}
		if r.Allow {
			b.WriteByte('+')
		} else {
			b.WriteByte('-')
		}
		b.WriteString(r.Pattern)
	}
	return b.String()
}

func decodeRobotsRules(lines string) []politeness.RobotsRule {
	rules := make([]politeness.RobotsRule, 0, strings.Count(lines, "\n")+1)
	for line := range strings.SplitSeq(lines, "\n") {
		if line != "" {
			rules = append(rules, politeness.RobotsRule{Pattern: line[1:], Allow: line[0] == '+'})
		}
	}
	return rules
}
