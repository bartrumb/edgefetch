// Package artifactset defines the index of a large download stored as many ordinary artifacts.
//
// A node cuts a body that is too large for one artifact into blocks of about 1 MiB, uploads each as its own gzip
// artifact, and then uploads this index. Clients see one artifact ID, `set:<sha256 of the stored index>`. The hubs use the
// same code to check an index and to find the blocks a page or a search needs: the Go hub directly, the Cloudflare
// Worker through cmd/edgefetch-wasm. This package must not import crypto or net (WASM size budget); hashing and cutting
// live in internal/artifactset/blocks.
//
// An index comes from a node, so it is untrusted until Parse accepts it, and its totals only describe the blocks it
// lists: a hub also checks that the same job uploaded every one of them.
package artifactset

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	// Version is the index format version. Type marks the JSON document as an index.
	Version = 1
	Type    = "edgefetch-artifact-set"
	// IDPrefix starts the artifact ID of a set.
	IDPrefix = "set:"

	// MaxBlockBytes is the most text in one block. One block is one WASM search feed and one R2 read.
	MaxBlockBytes = 1 << 20
	// MinBlockBytes is the least text in any block but the last, so a set cannot force many tiny reads.
	MinBlockBytes = MaxBlockBytes / 2
	// MaxBytes is the most text in one set.
	MaxBytes = 256 << 20
	// MaxBlocks is how many blocks MaxBytes needs when every cut falls MaxCutBack before the block is full.
	MaxBlocks = MaxBytes/(MaxBlockBytes-MaxCutBack) + 1
	// MaxCutBack is how far before the end of a full block the cutter looks for a newline.
	MaxCutBack = 64 << 10
	// MaxIndexBytes bounds the index JSON (about 220 bytes per block).
	MaxIndexBytes = 128 << 10

	// SearchBytesPerCall is how much text one search call reads before it returns a cursor.
	SearchBytesPerCall = 64 << 20

	maxContentTypeLen = 100
)

// Block describes one block. Blob is the SHA-256 of the stored gzip bytes (its artifact ID), Content that of the text.
type Block struct {
	Blob    string `json:"blob"`
	Content string `json:"content"`
	Bytes   int    `json:"bytes"`
	Chars   int    `json:"chars"` // UTF-16 code units
	Lines   int    `json:"lines"` // newlines
}

// Index is the stored JSON document.
type Index struct {
	Type        string  `json:"type"`
	V           int     `json:"v"`
	ContentType string  `json:"contentType"`
	SHA256      string  `json:"sha256"` // of the whole stored text
	Bytes       int     `json:"bytes"`
	Chars       int     `json:"chars"`
	Lines       int     `json:"lines"`
	Blocks      []Block `json:"blocks"`
}

// Summary is what a fetch or scrape result says about a stored set.
type Summary struct {
	ID            string `json:"id"`
	ContentType   string `json:"contentType,omitempty"`
	ContentSHA256 string `json:"contentSha256"`
	Bytes         int    `json:"bytes"`
	Chars         int    `json:"chars"`
	Lines         int    `json:"lines"`
	Blocks        int    `json:"blocks"`
	Retention     string `json:"retention,omitempty"`
}

// ID is the client-facing artifact ID of the index stored as blob sha.
func ID(sha string) string { return IDPrefix + sha }

// SHAFromID returns the index hash in a set ID. ok is false for every other kind of ID, and sha is empty when the ID
// has the prefix but no valid hash.
func SHAFromID(id string) (sha string, ok bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	rest, ok := strings.CutPrefix(id, IDPrefix)
	if !ok {
		return "", false
	}
	if !IsSHA256(rest) {
		return "", true
	}
	return rest, true
}

// IsSHA256 reports whether s is a lowercase hex SHA-256.
func IsSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// CleanContentType keeps the media type of a Content-Type header, or "" when it is not one.
func CleanContentType(s string) string {
	s, _, _ = strings.Cut(s, ";")
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) > maxContentTypeLen || strings.Count(s, "/") != 1 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && !strings.ContainsRune("/+-._", rune(c)) {
			return ""
		}
	}
	return s
}

// Parse decodes and checks an index.
func Parse(raw []byte) (*Index, error) {
	if len(raw) > MaxIndexBytes {
		return nil, errors.New("index is too large")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var x Index
	if err := dec.Decode(&x); err != nil {
		return nil, fmt.Errorf("index is not valid JSON: %w", err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("index has trailing data")
	}
	if err := x.check(); err != nil {
		return nil, err
	}
	return &x, nil
}

func (x *Index) check() error {
	switch {
	case x.Type != Type || x.V != Version:
		return errors.New("not a supported index version")
	case x.ContentType != CleanContentType(x.ContentType):
		return errors.New("bad content type")
	case !IsSHA256(x.SHA256):
		return errors.New("bad content hash")
	case len(x.Blocks) == 0 || len(x.Blocks) > MaxBlocks:
		return errors.New("bad block count")
	}
	var total Block
	for i, b := range x.Blocks {
		switch {
		case !IsSHA256(b.Blob) || !IsSHA256(b.Content):
			return fmt.Errorf("block %d: bad hash", i)
		case b.Bytes < 1 || b.Bytes > MaxBlockBytes || (b.Bytes < MinBlockBytes && i < len(x.Blocks)-1):
			return fmt.Errorf("block %d: bad size", i)
		case b.Chars > b.Bytes || b.Chars*3 < b.Bytes: // UTF-8 takes one to three bytes per UTF-16 unit
			return fmt.Errorf("block %d: bad length", i)
		case b.Lines < 0 || b.Lines > b.Chars:
			return fmt.Errorf("block %d: bad line count", i)
		}
		total.Bytes += b.Bytes
		total.Chars += b.Chars
		total.Lines += b.Lines
	}
	if x.Bytes != total.Bytes || x.Chars != total.Chars || x.Lines != total.Lines || x.Bytes > MaxBytes {
		return errors.New("totals do not match the blocks")
	}
	return nil
}

// Summary describes the set to clients. sha is the blob hash of the index.
func (x *Index) Summary(sha, retention string) Summary {
	return Summary{
		ID: ID(sha), ContentType: x.ContentType, ContentSHA256: x.SHA256,
		Bytes: x.Bytes, Chars: x.Chars, Lines: x.Lines, Blocks: len(x.Blocks), Retention: retention,
	}
}

// BlockTuple formats one confirmed block entry as "<contentSha256>:<bytes>".
func BlockTuple(contentSHA256 string, byteLength int) string {
	return fmt.Sprintf("%s:%d", contentSHA256, byteLength)
}

// BlockTuples returns the `[blob, "<contentSha256>:<bytes>"]` pairs used to confirm a set index against a job.
func (x *Index) BlockTuples() [][2]string {
	out := make([][2]string, len(x.Blocks))
	for i, b := range x.Blocks {
		out[i] = [2]string{b.Blob, BlockTuple(b.Content, b.Bytes)}
	}
	return out
}

// Measure counts the UTF-16 code units and newlines of text.
func Measure(text []byte) (chars, lines int) {
	for _, c := range text {
		if c&0xC0 != 0x80 {
			chars++
			if c >= 0xF0 {
				chars++
			}
			if c == '\n' {
				lines++
			}
		}
	}
	return chars, lines
}

func (b Block) units(utf16 bool) int {
	if utf16 {
		return b.Chars
	}
	return b.Bytes
}

// Total is the length of the set in read_artifact offsets: UTF-16 code units on the Worker, bytes on the Go hub.
func (x *Index) Total(utf16 bool) int {
	if utf16 {
		return x.Chars
	}
	return x.Bytes
}

// Span is a run of blocks, and where the first one starts in the document.
type Span struct {
	First int `json:"first"`
	Count int `json:"count"`
	// Offset is the read_artifact offset of the first block and Line its 1-based line number.
	Offset int `json:"offset"`
	Line   int `json:"line"`
}

// Covering returns the blocks that hold offsets [off, off+n). Count is 0 past the end.
func (x *Index) Covering(off, n int, utf16 bool) Span {
	if off < 0 {
		off = 0
	}
	s := x.From(off, utf16)
	total := x.Total(utf16)
	if off >= total || n <= 0 {
		return s
	}
	end := total
	if n < end-off {
		end = off + n
	}
	for at := s.Offset; s.First+s.Count < len(x.Blocks) && at < end; s.Count++ {
		at += x.Blocks[s.First+s.Count].units(utf16)
	}
	return s
}

// From returns where the block holding off starts (the last block when off is past the end). Count is 0.
func (x *Index) From(off int, utf16 bool) Span {
	if off < 0 {
		off = 0
	}
	s := Span{Line: 1}
	for s.First < len(x.Blocks)-1 && s.Offset+x.Blocks[s.First].units(utf16) <= off {
		s.Offset += x.Blocks[s.First].units(utf16)
		s.Line += x.Blocks[s.First].Lines
		s.First++
	}
	return s
}
