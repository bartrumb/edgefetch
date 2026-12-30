// Package hubstore stores artifacts, scrape cache entries, search indexes, job state, and
// tracker lists for the self-hosted Go hub (`--mode=hub`).
//
// It keeps gzipped content-addressed blobs on disk or in a memory-capped cache
// (`DefaultMaxMemBytes`), separates public keys from `private/<userId>/` keys, serves sanitized
// Markdown page slices and ETag-revalidated scrapes, indexes per-tenant document collections
// with BM25 (`CollectionIndex`), merges web search providers via Reciprocal Rank Fusion
// (`ExecuteWebSearch`), and validates and refreshes the EasyPrivacy tracker list in the
// background (`TrackerManager`).
package hubstore

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	DefaultMaxMemBytes      = 64 << 20
	MaxArtifactContentBytes = 16 << 20
	MaxArtifactStoredBytes  = 18 << 20
	MaxScrapeCacheEntries   = 2048
	MaxTrackedHostRecords   = 4096
	MaxMemArtifactRecords   = 4096
)

var (
	ErrInvalidSHA256       = errors.New("hubstore: invalid sha256 hex digest")
	ErrBlobDigestMismatch  = errors.New("hubstore: compressed blob sha256 mismatch")
	ErrContentHashMismatch = errors.New("hubstore: uncompressed content sha256 mismatch")
	ErrBlobTooLarge        = errors.New("hubstore: blob exceeds byte limit")
	ErrCorruptGzip         = errors.New("hubstore: corrupt gzip payload")
)

func nonNilMap[K comparable, V any](m map[K]V) map[K]V {
	if m == nil {
		return make(map[K]V)
	}
	return m
}

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	b, _ := json.Marshal(in)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return nonNilMap(out)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func isValidSHA256Hex(raw string) bool {
	_, err := hex.DecodeString(raw)
	return len(raw) == 64 && strings.ToLower(raw) == raw && err == nil
}

func sanitizeIdentifier(raw, fallback string, maxLen int) string {
	var sb strings.Builder
	for i, s := 0, strings.TrimSpace(raw); i < len(s) && sb.Len() < maxLen; i++ {
		if c := s[i]; (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == ':' || c == '-' {
			sb.WriteByte(c)
		} else {
			sb.WriteByte('_')
		}
	}
	if out := sb.String(); out != "" && out != "." && out != ".." {
		return out
	}
	return fallback
}

func hashedUserNamespace(userID string) string {
	return sha256Hex([]byte(userID))[:24]
}

func atomicWriteFile(destPath string, data []byte) error {
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_ = f.Chmod(0o600)
	_, wErr := f.Write(data)
	var sErr error
	if wErr == nil {
		sErr = f.Sync()
	}
	cErr := f.Close()
	if err := errors.Join(wErr, sErr, cErr); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := replaceFile(tmp, destPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func gzipCompressBytes(raw []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, wErr := zw.Write(raw)
	if err := errors.Join(wErr, zw.Close()); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func gunzipCapped(gzBytes []byte, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = MaxArtifactContentBytes
	}
	zr, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		return nil, ErrCorruptGzip
	}
	defer func() { _ = zr.Close() }()
	out, err := io.ReadAll(io.LimitReader(zr, int64(maxBytes)+1))
	if err != nil {
		return nil, ErrCorruptGzip
	}
	if len(out) > maxBytes {
		return nil, ErrBlobTooLarge
	}
	return out, nil
}
