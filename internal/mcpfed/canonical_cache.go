package mcpfed

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	// MaxCanonicalJSONDepth caps nesting depth for canonical JSON argument serialization.
	MaxCanonicalJSONDepth = 32
	// FederatedMCPCacheKeyPrefix versions length-prefixed private MCP call_tool cache key preimages.
	FederatedMCPCacheKeyPrefix = "mcpfed:v1"
)

// FederatedMCPCacheKey represents a strictly per-user private cache key and canonical preimage.
type FederatedMCPCacheKey struct {
	UserID        string `json:"userId"`
	ServerSlug    string `json:"serverSlug"`
	ToolName      string `json:"toolName"`
	CanonicalArgs string `json:"canonicalArgs"`
	Preimage      string `json:"preimage"`
	Visibility    string `json:"visibility"`
}

func nextUTF16Unit(s string, pos *int, pending *uint16, hasPending *bool) (uint16, bool) {
	if *hasPending {
		*hasPending = false
		return *pending, true
	}
	if *pos >= len(s) {
		return 0, false
	}
	b := s[*pos]
	if b < 0x80 {
		*pos++
		return uint16(b), true
	}
	r, w := utf8.DecodeRuneInString(s[*pos:])
	*pos += w
	if r >= 0x10000 {
		r1, r2 := utf16.EncodeRune(r)
		*pending = uint16(r2)
		*hasPending = true
		return uint16(r1), true
	}
	return uint16(r), true
}

func compareUTF16(a, b string) int {
	ia, ib := 0, 0
	for ia < len(a) && ib < len(b) && a[ia] < 0x80 && b[ib] < 0x80 {
		if a[ia] != b[ib] {
			if a[ia] < b[ib] {
				return -1
			}
			return 1
		}
		ia++
		ib++
	}
	var pendA, pendB uint16
	var hasPendA, hasPendB bool
	for {
		ua, okA := nextUTF16Unit(a, &ia, &pendA, &hasPendA)
		ub, okB := nextUTF16Unit(b, &ib, &pendB, &hasPendB)
		if !okA && !okB {
			return 0
		}
		if !okA {
			return -1
		}
		if !okB {
			return 1
		}
		if ua != ub {
			if ua < ub {
				return -1
			}
			return 1
		}
	}
}

func writeCanonicalFloat64(buf *bytes.Buffer, f float64) error {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return errors.New("non-finite float in canonical JSON")
	}
	if f == 0 {
		buf.WriteByte('0')
		return nil
	}
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	buf.Write(b)
	return nil
}

func writeCanonicalJSON(buf *bytes.Buffer, v any, depth int) error {
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
		return nil
	case bool:
		if x {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
		return nil
	case string:
		writeUnescapedJSONString(buf, x)
		return nil
	case json.Number:
		s := strings.TrimSpace(string(x))
		if s == "" {
			return errors.New("empty json.Number in canonical JSON")
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			if n == 0 {
				buf.WriteByte('0')
			} else {
				buf.WriteString(strconv.FormatInt(n, 10))
			}
			return nil
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return fmt.Errorf("invalid json.Number %q: %w", s, err)
		}
		return writeCanonicalFloat64(buf, f)
	case float64:
		return writeCanonicalFloat64(buf, x)
	case float32:
		return writeCanonicalFloat64(buf, float64(x))
	case int:
		buf.WriteString(strconv.Itoa(x))
		return nil
	case int64:
		buf.WriteString(strconv.FormatInt(x, 10))
		return nil
	case uint64:
		buf.WriteString(strconv.FormatUint(x, 10))
		return nil
	case SpecialSentinel:
		return fmt.Errorf("non-canonical JSON sentinel %q", x.Kind)
	case OrderedObject:
		if depth+1 > MaxCanonicalJSONDepth {
			return errors.New("JSON nesting depth exceeded limit")
		}
		dedup := make(OrderedObject, 0, len(x))
		indexByKey := make(map[string]int, len(x))
		for _, entry := range x {
			if idx, exists := indexByKey[entry.Key]; exists {
				dedup[idx].Value = entry.Value
			} else {
				indexByKey[entry.Key] = len(dedup)
				dedup = append(dedup, entry)
			}
		}
		sort.Slice(dedup, func(i, j int) bool {
			return compareUTF16(dedup[i].Key, dedup[j].Key) < 0
		})
		buf.WriteByte('{')
		for i, entry := range dedup {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeUnescapedJSONString(buf, entry.Key)
			buf.WriteByte(':')
			if err := writeCanonicalJSON(buf, entry.Value, depth+1); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
		return nil
	case map[string]any:
		if depth+1 > MaxCanonicalJSONDepth {
			return errors.New("JSON nesting depth exceeded limit")
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			return compareUTF16(keys[i], keys[j]) < 0
		})
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeUnescapedJSONString(buf, k)
			buf.WriteByte(':')
			if err := writeCanonicalJSON(buf, x[k], depth+1); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
		return nil
	case map[string]string:
		if depth+1 > MaxCanonicalJSONDepth {
			return errors.New("JSON nesting depth exceeded limit")
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			return compareUTF16(keys[i], keys[j]) < 0
		})
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeUnescapedJSONString(buf, k)
			buf.WriteByte(':')
			writeUnescapedJSONString(buf, x[k])
		}
		buf.WriteByte('}')
		return nil
	case []any:
		if depth+1 > MaxCanonicalJSONDepth {
			return errors.New("JSON nesting depth exceeded limit")
		}
		buf.WriteByte('[')
		for i, elem := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalJSON(buf, elem, depth+1); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	case []string:
		if depth+1 > MaxCanonicalJSONDepth {
			return errors.New("JSON nesting depth exceeded limit")
		}
		buf.WriteByte('[')
		for i, elem := range x {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeUnescapedJSONString(buf, elem)
		}
		buf.WriteByte(']')
		return nil
	default:
		b, err := MarshalUnescapedJSON(v)
		if err != nil {
			return err
		}
		parsed, err := ParseOrderedJSON(b, MaxCanonicalJSONDepth-depth)
		if err != nil {
			return err
		}
		return writeCanonicalJSON(buf, parsed, depth)
	}
}

// CanonicalizeJSONValue serializes a Go/OrderedObject value into compact deterministic unescaped JSON
// with keys sorted lexicographically by UTF-16 code units, -0 normalized to 0, and depth capped at 32.
func CanonicalizeJSONValue(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeCanonicalJSON(&buf, v, 0); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// CanonicalizeJSONBytes parses raw JSON (up to depth 32) and emits compact deterministic canonical JSON.
func CanonicalizeJSONBytes(raw []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("empty JSON input")
	}
	parsed, err := ParseOrderedJSON(trimmed, MaxCanonicalJSONDepth)
	if err != nil {
		return nil, err
	}
	return CanonicalizeJSONValue(parsed)
}

// BuildFederatedMCPCacheKey validates caller identity and builds a strictly private length-prefixed
// cache key preimage (userId, server, tool, canonicalArgs) without importing crypto/*.
func BuildFederatedMCPCacheKey(userID, serverSlug, toolName string, rawArgs json.RawMessage) (FederatedMCPCacheKey, error) {
	cleanUserID := strings.TrimSpace(userID)
	if cleanUserID == "" {
		return FederatedMCPCacheKey{}, errors.New("userId is required for private MCP cache key")
	}
	cleanSlug := strings.ToLower(strings.TrimSpace(serverSlug))
	if !IsValidMCPConnectorSlug(cleanSlug) {
		return FederatedMCPCacheKey{}, fmt.Errorf("invalid serverSlug %q for MCP cache key", serverSlug)
	}
	cleanTool := strings.TrimSpace(toolName)
	if !IsSafeMCPIdentifier(cleanTool) {
		return FederatedMCPCacheKey{}, fmt.Errorf("invalid toolName %q for MCP cache key", toolName)
	}

	trimmedArgs := bytes.TrimSpace(rawArgs)
	canonArgs := "{}"
	if len(trimmedArgs) > 0 {
		b, err := CanonicalizeJSONBytes(trimmedArgs)
		if err != nil {
			return FederatedMCPCacheKey{}, fmt.Errorf("canonicalize args: %w", err)
		}
		canonArgs = string(b)
	}

	preimage := fmt.Sprintf(
		"%s|%d:%s|%d:%s|%d:%s|%d:%s",
		FederatedMCPCacheKeyPrefix,
		len(cleanUserID), cleanUserID,
		len(cleanSlug), cleanSlug,
		len(cleanTool), cleanTool,
		len(canonArgs), canonArgs,
	)

	return FederatedMCPCacheKey{
		UserID:        cleanUserID,
		ServerSlug:    cleanSlug,
		ToolName:      cleanTool,
		CanonicalArgs: canonArgs,
		Preimage:      preimage,
		Visibility:    "private",
	}, nil
}
