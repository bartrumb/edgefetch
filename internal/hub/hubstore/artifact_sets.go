package hubstore

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/artifactsearch"
	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/artifactset/blocks"
)

const (
	// artifactSetTTL is how long a set can be read after it was last stored, like the Worker hub's transient artifacts.
	artifactSetTTL = 24 * time.Hour
	// maxArtifactSetDisk bounds all stored sets together; the oldest files go first.
	maxArtifactSetDisk = 4 << 30

	setBlocksDir, setIndexDir = "blocks", "index"
	publicSetScope            = "public"
)

// ErrSetBlockMissing means an index lists a block its scope does not hold.
var ErrSetBlockMissing = errors.New("hubstore: artifact set lists a block that was not stored")

// SetsEnabled reports whether large downloads can be kept: only on disk, never in memory.
func (s *Store) SetsEnabled() bool { return s.dataDir != "" }

// Sets live under <dataDir>/sets/<scope>/, apart from ordinary artifacts, so no other artifact can be read as a set.
// A scope holds one tenant's files: the owner's are public to whoever knows the ID, like the owner's other artifacts,
// and a member's are only looked up for that member.
func setScope(ownerID string) string {
	if owner := strings.TrimSpace(ownerID); owner != "" && owner != "owner" {
		return "user-" + sha256Hex([]byte(owner))[:40]
	}
	return publicSetScope
}

func (s *Store) setPath(scope, dir, sha string) string {
	return filepath.Join(s.dataDir, "sets", scope, dir, sha[:2], sha+".gz")
}

// putSetFile writes a file, or renews the age of one that is already there: its name is the hash of its content.
func (s *Store) putSetFile(path string, gz []byte) error {
	now := time.Now()
	if st, err := os.Stat(path); err == nil && st.Size() == int64(len(gz)) && os.Chtimes(path, now, now) == nil {
		return nil
	}
	return atomicWriteFile(path, gz)
}

// PutSetBlock stores one block for ownerID after checking its hashes and size.
func (s *Store) PutSetBlock(ownerID string, b artifactset.Block, gz []byte) error {
	if !s.SetsEnabled() || !isValidSHA256Hex(b.Blob) {
		return ErrInvalidSHA256
	}
	if err := blocks.Check(b, gz); err != nil {
		return err
	}
	return s.putSetFile(s.setPath(setScope(ownerID), setBlocksDir, b.Blob), gz)
}

// CheckSetIndex reads an index a node uploaded as blob sha.
func CheckSetIndex(sha string, gz []byte) (*artifactset.Index, error) {
	if !isValidSHA256Hex(sha) || sha256Hex(gz) != sha {
		return nil, ErrInvalidSHA256
	}
	return blocks.OpenIndex(gz)
}

// PutSetIndex stores the index that makes a set readable, once every block it lists is stored for ownerID.
func (s *Store) PutSetIndex(ownerID, sha string, gz []byte) error {
	if !s.SetsEnabled() {
		return ErrInvalidSHA256
	}
	x, err := CheckSetIndex(sha, gz)
	if err != nil {
		return err
	}
	scope := setScope(ownerID)
	for _, b := range x.Blocks {
		if _, err := os.Stat(s.setPath(scope, setBlocksDir, b.Blob)); err != nil {
			return ErrSetBlockMissing
		}
	}
	if err := s.putSetFile(s.setPath(scope, setIndexDir, sha), gz); err != nil {
		return err
	}
	s.pruneSets(time.Now())
	return nil
}

// StoreSet cuts body into a set for ownerID. The hub's own crawler uses it in place of a node's uploads.
func (s *Store) StoreSet(ctx context.Context, ownerID, contentType string, body io.Reader) (*artifactset.Summary, string, error) {
	first := ""
	x, err := blocks.Cut(ctx, body, contentType, artifactset.MaxBytes, func(b artifactset.Block, gz, text []byte) error {
		if first == "" {
			first = string(text)
		}
		return s.PutSetBlock(ownerID, b, gz)
	})
	if err != nil {
		return nil, "", err
	}
	gz, ref, err := blocks.Encode(x)
	if err != nil {
		return nil, "", err
	}
	if err := s.PutSetIndex(ownerID, ref.Blob, gz); err != nil {
		return nil, "", err
	}
	sum := x.Summary(ref.Blob, "transient")
	return &sum, first, nil
}

// ArtifactSet is a stored set opened for one caller.
type ArtifactSet struct {
	ID    string
	Index *artifactset.Index
	store *Store
	scope string
}

// OpenSet finds a set under the access rules of the other artifacts: a member reads their own and, unless privateOnly,
// the owner's; the hub owner reads all.
func (s *Store) OpenSet(callerOwnerID string, callerIsOwner, privateOnly bool, sha string) (*ArtifactSet, bool) {
	if !s.SetsEnabled() || !isValidSHA256Hex(sha) {
		return nil, false
	}
	scopes := []string{setScope(callerOwnerID)}
	if callerIsOwner {
		dirs, _ := os.ReadDir(filepath.Join(s.dataDir, "sets"))
		for _, d := range dirs {
			scopes = append(scopes, d.Name())
		}
	} else if !privateOnly {
		scopes = append(scopes, publicSetScope)
	}
	for _, scope := range scopes {
		gz, ok := s.readSetFile(s.setPath(scope, setIndexDir, sha), artifactset.MaxIndexBytes)
		if !ok || sha256Hex(gz) != sha {
			continue
		}
		if x, err := blocks.OpenIndex(gz); err == nil {
			return &ArtifactSet{ID: artifactset.ID(sha), Index: x, store: s, scope: scope}, true
		}
	}
	return nil, false
}

func (s *Store) readSetFile(path string, maxBytes int64) ([]byte, bool) {
	st, err := os.Stat(path)
	if err != nil || time.Since(st.ModTime()) > artifactSetTTL || st.Size() > maxBytes {
		return nil, false
	}
	b, err := os.ReadFile(path)
	return b, err == nil
}

// block returns the checked text of block i, or false when it is gone or damaged.
func (a *ArtifactSet) block(i int) (string, bool) {
	b := a.Index.Blocks[i]
	gz, ok := a.store.readSetFile(a.store.setPath(a.scope, setBlocksDir, b.Blob), artifactset.MaxBlockBytes+(64<<10))
	if !ok {
		return "", false
	}
	text, err := blocks.Open(b, gz)
	return string(text), err == nil
}

// Page returns up to limit bytes from offset without splitting a character, and where they start.
func (a *ArtifactSet) Page(offset, limit int) (text string, start int, ok bool) {
	total := a.Index.Bytes
	if limit <= 0 {
		limit = DefaultArtifactPageSize
	}
	limit = min(limit, MaxArtifactPageSize)
	if offset = max(0, offset); offset >= total {
		return "", total, true
	}
	span := a.Index.Covering(offset, limit+utf8.UTFMax, false)
	var sb strings.Builder
	for i := span.First; i < span.First+span.Count; i++ {
		part, ok := a.block(i)
		if !ok {
			return "", 0, false
		}
		sb.WriteString(part)
	}
	// Blocks start and end between characters, so stepping back never leaves the text that was read.
	s := sb.String()
	from := min(offset-span.Offset, len(s))
	for from > 0 && from < len(s) && !utf8.RuneStart(s[from]) {
		from--
	}
	end := min(len(s), from+limit)
	if end < len(s) {
		for end > from && !utf8.RuneStart(s[end]) {
			end--
		}
		if end == from {
			_, w := utf8.DecodeRuneInString(s[from:])
			end = min(len(s), from+w)
		}
	}
	return strings.Clone(s[from:end]), span.Offset + from, true
}

// Search runs search_artifact over the set one block at a time, from the block the cursor points into.
func (a *ArtifactSet) Search(q *artifactsearch.Query, artifactID string, maxChars int) (*artifactsearch.Result, *artifactsearch.Error) {
	span := a.Index.From(q.StartOffset(), false)
	sc := artifactsearch.NewPartialScanner(q, false, span.Offset, span.Line, artifactset.SearchBytesPerCall)
	for i := span.First; i < len(a.Index.Blocks) && !sc.Done(); i++ {
		text, ok := a.block(i)
		if !ok {
			return nil, &artifactsearch.Error{Status: 404, Code: "artifact_not_found", Message: "Artifact was not found or has expired."}
		}
		if err := sc.Feed(text, i == len(a.Index.Blocks)-1); err != nil {
			return nil, err
		}
	}
	return sc.Finish(artifactID, "raw", a.Index.Bytes, maxChars, nil)
}

// pruneSets deletes expired files, then the oldest ones while all sets together are over the disk limit.
func (s *Store) pruneSets(now time.Time) {
	s.setPruneMu.Lock()
	defer s.setPruneMu.Unlock()
	if age := now.Sub(s.setPruned); age >= 0 && age < time.Minute {
		return
	}
	s.setPruned = now
	type file struct {
		path string
		size int64
		at   time.Time
	}
	var files []file
	var total int64
	_ = filepath.WalkDir(filepath.Join(s.dataDir, "sets"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		st, err := d.Info()
		if err != nil {
			return nil
		}
		if now.Sub(st.ModTime()) > artifactSetTTL {
			_ = os.Remove(path)
			return nil
		}
		files, total = append(files, file{path, st.Size(), st.ModTime()}), total+st.Size()
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].at.Before(files[j].at) })
	for _, f := range files {
		if total <= maxArtifactSetDisk {
			break
		}
		if os.Remove(f.path) == nil {
			total -= f.size
		}
	}
}
