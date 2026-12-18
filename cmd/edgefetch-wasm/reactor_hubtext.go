package main

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/politeness"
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

	default:
		return nil, false, nil
	}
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
