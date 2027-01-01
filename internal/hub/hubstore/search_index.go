package hubstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
	"github.com/bartrumb/edgefetch/v2/internal/passages"
)

const (
	bm25K1 = 1.2
	bm25B  = 0.75
)

// CollectionHit represents one BM25-ranked Markdown chunk hit from a local collection.
type CollectionHit struct {
	URL        string  `json:"url"`
	Title      string  `json:"title"`
	Snippet    string  `json:"snippet"`
	Score      float64 `json:"score"`
	ChunkIndex int     `json:"chunkIndex"`
	Collection string  `json:"collection"`
}

type persistedPageRecord struct {
	PageID            string   `json:"pageId"`
	URL               string   `json:"url"`
	Host              string   `json:"host"`
	Title             string   `json:"title"`
	DisplayCollection string   `json:"displayCollection"`
	Chunks            []string `json:"chunks"`
	UpdatedAt         int64    `json:"updatedAt"`
}

type persistedBM25State struct {
	Collections map[string]map[string]*persistedPageRecord `json:"collections"`
}

type bm25Posting struct {
	docIdx int
	tf     int
}

type indexedChunkDoc struct {
	pageID     string
	url        string
	host       string
	title      string
	collection string
	chunkIdx   int
	text       string
	docLen     int
}

type memCollectionIndex struct {
	docs        []indexedChunkDoc
	postings    map[string][]bm25Posting
	totalTokens int
}

// CollectionIndex implements a thread-safe, tenant-isolated pure-Go BM25 inverted index.
type CollectionIndex struct {
	mu          sync.RWMutex
	persistPath string
	pages       map[string]map[string]*persistedPageRecord
	built       map[string]*memCollectionIndex
}

func sanitizeCollectionIdentifier(raw, fallback string, maxLen int) string {
	var sb strings.Builder
	for i, s := 0, strings.TrimSpace(raw); i < len(s) && sb.Len() < maxLen; i++ {
		if c := s[i]; (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' {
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

// ResolveCollectionKey resolves a raw collection identifier into a tenant-isolated storage key and clean display name.
func ResolveCollectionKey(userID string, isOwner bool, rawCollection string) (storageKey, displayCollection string) {
	clean := sanitizeCollectionIdentifier(rawCollection, "default", 64)
	trimmedUser := strings.TrimSpace(userID)
	if isOwner || trimmedUser == "" || trimmedUser == "owner" {
		return clean, clean
	}
	safeUser := hashedUserNamespace(trimmedUser)
	return "u:" + safeUser + ":" + clean, clean
}

// NewCollectionIndex initializes a BM25 collection index backed by `<dataDir>/state/collections_bm25.json` when dataDir != "".
func NewCollectionIndex(dataDir string) (*CollectionIndex, error) {
	idx := &CollectionIndex{
		pages: make(map[string]map[string]*persistedPageRecord),
		built: make(map[string]*memCollectionIndex),
	}
	trimmed := strings.TrimSpace(dataDir)
	if trimmed == "" {
		return idx, nil
	}
	cleanDir := filepath.Clean(trimmed)
	stateDir := filepath.Join(cleanDir, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return nil, fmt.Errorf("hubstore: create bm25 state dir: %w", err)
	}
	idx.persistPath = filepath.Join(stateDir, "collections_bm25.json")
	raw, err := os.ReadFile(idx.persistPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return idx, nil
		}
		return nil, fmt.Errorf("hubstore: read bm25 index %s: %w", idx.persistPath, err)
	}
	if len(raw) > 0 {
		var st persistedBM25State
		if err := json.Unmarshal(raw, &st); err != nil {
			return nil, fmt.Errorf("hubstore: decode bm25 index %s: %w", idx.persistPath, err)
		}
		if st.Collections != nil {
			idx.pages = st.Collections
		}
		for storageKey := range idx.pages {
			idx.rebuildCollectionLocked(storageKey)
		}
	}
	return idx, nil
}

func (idx *CollectionIndex) saveLocked() error {
	if idx.persistPath == "" {
		return nil
	}
	raw, err := json.Marshal(persistedBM25State{Collections: idx.pages})
	if err != nil {
		return err
	}
	return atomicWriteFile(idx.persistPath, raw)
}

func extractURLHostname(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Hostname() == "" {
		return ""
	}
	return strings.TrimRight(strings.ToLower(u.Hostname()), ".")
}

func tokenizeBM25(text string) []string {
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tok := cur.String()
			if utf8.RuneCountInString(tok) >= 2 {
				tokens = append(tokens, tok)
			}
			cur.Reset()
		}
	}
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(unicode.ToLower(r))
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

// splitPage returns the passages of a page. A passage that goes on from an earlier one starts with the heading of both.
func splitPage(markdown string) []string {
	var texts []string
	for _, c := range passages.Split(markdown, passages.DefaultChunkChars, passages.DefaultChunkOverlap) {
		if c.Heading != "" && !strings.HasPrefix(c.Text, "#") {
			c.Text = "# " + c.Heading + "\n\n" + c.Text
		}
		texts = append(texts, c.Text)
	}
	return texts
}

func (idx *CollectionIndex) rebuildCollectionLocked(storageKey string) {
	pageMap := idx.pages[storageKey]
	if len(pageMap) == 0 {
		delete(idx.built, storageKey)
		return
	}
	pageKeys := make([]string, 0, len(pageMap))
	for k := range pageMap {
		pageKeys = append(pageKeys, k)
	}
	slices.Sort(pageKeys)

	mc := &memCollectionIndex{
		postings: make(map[string][]bm25Posting),
	}
	for _, pk := range pageKeys {
		pr := pageMap[pk]
		for ci, chText := range pr.Chunks {
			docIdx := len(mc.docs)
			titleToks := tokenizeBM25(pr.Title)
			bodyToks := tokenizeBM25(chText)
			tfMap := make(map[string]int, len(titleToks)+len(bodyToks))
			for _, t := range titleToks {
				tfMap[t] += 2
			}
			for _, t := range bodyToks {
				tfMap[t]++
			}
			docLen := len(titleToks)*2 + len(bodyToks)
			if docLen == 0 {
				docLen = 1
			}
			mc.totalTokens += docLen
			mc.docs = append(mc.docs, indexedChunkDoc{
				pageID:     pr.PageID,
				url:        pr.URL,
				host:       pr.Host,
				title:      pr.Title,
				collection: pr.DisplayCollection,
				chunkIdx:   ci,
				text:       chText,
				docLen:     docLen,
			})
			for tok, tf := range tfMap {
				mc.postings[tok] = append(mc.postings[tok], bm25Posting{docIdx: docIdx, tf: tf})
			}
		}
	}
	idx.built[storageKey] = mc
}

// ReplacePageChunks sanitizes title & Markdown, splits it into passages, and atomically replaces prior chunks for (storageKey, pageURL).
// Every way to store a page ends here, so this is where a member's quota holds: a page that would take the member past
// it is not stored, the page's earlier passages stay, and chunkCount is 0.
func (idx *CollectionIndex) ReplacePageChunks(storageKey, displayCollection, pageURL, title, markdown string) (chunkCount int, pageID string) {
	if strings.TrimSpace(storageKey) == "" {
		storageKey = "default"
	}
	if strings.TrimSpace(displayCollection) == "" {
		displayCollection = "default"
	}
	cleanURL := strings.TrimSpace(pageURL)
	pageID = sha256Hex([]byte(storageKey + "\x00" + cleanURL))
	cleanTitle := passages.Title(extract.SanitizeScrapedMeta(title))
	cleanMD := extract.SanitizeScrapedMarkdown(markdown)
	chunks := splitPage(cleanMD)
	if len(chunks) == 0 && cleanTitle != "" {
		chunks = []string{cleanTitle}
	}

	idx.mu.Lock()
	defer idx.mu.Unlock()
	if member := memberKeyPrefix(storageKey); member != "" && len(chunks) > 0 {
		limits := hubrules.CallerConcurrencyLimits()
		usedChunks, usedBytes := idx.memberUsageLocked(member, pageID)
		if usedChunks+len(chunks) > limits.MaxMemberSearchChunks || usedBytes+chunkBytes(chunks) > limits.MaxMemberSearchBytes {
			return 0, pageID
		}
	}
	collPages, ok := idx.pages[storageKey]
	if !ok {
		collPages = make(map[string]*persistedPageRecord)
		idx.pages[storageKey] = collPages
	}
	if len(chunks) == 0 {
		delete(collPages, pageID)
	} else {
		collPages[pageID] = &persistedPageRecord{
			PageID:            pageID,
			URL:               cleanURL,
			Host:              extractURLHostname(cleanURL),
			Title:             cleanTitle,
			DisplayCollection: displayCollection,
			Chunks:            chunks,
			UpdatedAt:         time.Now().UnixMilli(),
		}
	}
	idx.rebuildCollectionLocked(storageKey)
	_ = idx.saveLocked()
	return len(chunks), pageID
}

// memberKeyPrefix returns what the storage keys of all collections of one member start with (see ResolveCollectionKey),
// or "" for a collection of the owner.
func memberKeyPrefix(storageKey string) string {
	rest, isMember := strings.CutPrefix(storageKey, "u:")
	user, _, hasName := strings.Cut(rest, ":")
	if !isMember || !hasName || user == "" {
		return ""
	}
	return "u:" + user + ":"
}

func chunkBytes(chunks []string) (total int64) {
	for _, ch := range chunks {
		total += int64(len(ch))
	}
	return total
}

// memberUsageLocked counts what a member has stored in all their collections, without the page exceptPageID: a page
// that is stored again replaces its earlier passages. A page ID contains its storage key, so it names one page.
func (idx *CollectionIndex) memberUsageLocked(memberPrefix, exceptPageID string) (chunks int, bytes int64) {
	for key, pages := range idx.pages {
		if !strings.HasPrefix(key, memberPrefix) {
			continue
		}
		for id, pr := range pages {
			if id != exceptPageID {
				chunks += len(pr.Chunks)
				bytes += chunkBytes(pr.Chunks)
			}
		}
	}
	return chunks, bytes
}

// CheckMemberQuota reports whether adding addChunks / addBytes to storageKey stays within the limits of a member. A
// member's quota is one for all their collections, so that a new collection name does not start a new one. For the
// owner it counts the one collection.
func (idx *CollectionIndex) CheckMemberQuota(storageKey string, addChunks int, addBytes int64) bool {
	if strings.TrimSpace(storageKey) == "" {
		storageKey = "default"
	}
	limits := hubrules.CallerConcurrencyLimits()
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	var totalChunks int
	var totalBytes int64
	if member := memberKeyPrefix(storageKey); member != "" {
		totalChunks, totalBytes = idx.memberUsageLocked(member, "")
	} else {
		for _, pr := range idx.pages[storageKey] {
			totalChunks += len(pr.Chunks)
			totalBytes += chunkBytes(pr.Chunks)
		}
	}
	return totalChunks+addChunks <= limits.MaxMemberSearchChunks && totalBytes+addBytes <= limits.MaxMemberSearchBytes
}

// Search ranks chunks in storageKey via BM25 (`k1=1.2`, `b=0.75`) with prefix-match fallback and optional host filtering.
func (idx *CollectionIndex) Search(storageKey, query string, limit int, hostFilter string) []CollectionHit {
	if strings.TrimSpace(storageKey) == "" {
		storageKey = "default"
	}
	var rawLimit *float64
	if limit > 0 {
		f := float64(limit)
		rawLimit = &f
	}
	limit = passages.ClampSearchLimit(rawLimit)
	rawTerms := tokenizeBM25(query)
	if len(rawTerms) == 0 {
		return []CollectionHit{}
	}
	seenQ := make(map[string]bool, len(rawTerms))
	qTerms := make([]string, 0, min(16, len(rawTerms)))
	for _, t := range rawTerms {
		if !seenQ[t] {
			seenQ[t] = true
			qTerms = append(qTerms, t)
			if len(qTerms) >= 16 {
				break
			}
		}
	}

	wantHost := strings.TrimRight(strings.ToLower(strings.TrimSpace(hostFilter)), ".")
	if strings.Contains(wantHost, "://") {
		wantHost = extractURLHostname(wantHost)
	}

	idx.mu.RLock()
	mc := idx.built[storageKey]
	if mc == nil || len(mc.docs) == 0 {
		idx.mu.RUnlock()
		return []CollectionHit{}
	}
	totalDocs := len(mc.docs)
	avgDocLen := float64(mc.totalTokens) / float64(totalDocs)
	if avgDocLen <= 0 {
		avgDocLen = 1
	}

	scores := make(map[int]float64)
	for _, qt := range qTerms {
		if plist, ok := mc.postings[qt]; ok && len(plist) > 0 {
			df := float64(len(plist))
			idf := math.Log(1.0 + (float64(totalDocs)-df+0.5)/(df+0.5))
			for _, p := range plist {
				dl := float64(mc.docs[p.docIdx].docLen)
				tf := float64(p.tf)
				tfNorm := (tf * (bm25K1 + 1.0)) / (tf + bm25K1*(1.0-bm25B+bm25B*(dl/avgDocLen)))
				scores[p.docIdx] += idf * tfNorm
			}
			continue
		}
		// Prefix match fallback when exact postings are empty.
		mergedTF := make(map[int]int)
		for tok, plist := range mc.postings {
			if strings.HasPrefix(tok, qt) {
				for _, p := range plist {
					mergedTF[p.docIdx] += p.tf
				}
			}
		}
		if len(mergedTF) > 0 {
			df := float64(len(mergedTF))
			idf := 0.85 * math.Log(1.0+(float64(totalDocs)-df+0.5)/(df+0.5))
			for docIdx, tfInt := range mergedTF {
				dl := float64(mc.docs[docIdx].docLen)
				tf := float64(tfInt)
				tfNorm := (tf * (bm25K1 + 1.0)) / (tf + bm25K1*(1.0-bm25B+bm25B*(dl/avgDocLen)))
				scores[docIdx] += idf * tfNorm
			}
		}
	}

	hits := make([]CollectionHit, 0, len(scores))
	for docIdx, sc := range scores {
		if sc <= 0 {
			continue
		}
		d := mc.docs[docIdx]
		if wantHost != "" && d.host != wantHost && !strings.HasSuffix(d.host, "."+wantHost) {
			continue
		}
		snippet, _ := passages.Snippet(d.text, qTerms)
		hits = append(hits, CollectionHit{
			URL:        d.url,
			Title:      d.title,
			Snippet:    extract.SanitizeScrapedMeta(snippet),
			Score:      math.Round(sc*10000) / 10000,
			ChunkIndex: d.chunkIdx,
			Collection: d.collection,
		})
	}
	idx.mu.RUnlock()

	slices.SortFunc(hits, func(a, b CollectionHit) int {
		if a.Score != b.Score {
			if b.Score > a.Score {
				return 1
			}
			return -1
		}
		if c := strings.Compare(a.URL, b.URL); c != 0 {
			return c
		}
		return a.ChunkIndex - b.ChunkIndex
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}
