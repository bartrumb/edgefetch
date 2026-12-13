package crawl

import (
	"bytes"
	"context"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

const (
	// maxSetStoreTime bounds how long storing one large body may delay its result.
	maxSetStoreTime = 30 * time.Second
	// setStoreReserve is kept free at the end of the call so the result still reaches the hub.
	setStoreReserve = 2 * time.Second
)

// SetStore stores a large text body as an artifact set (internal/artifactset) for the request with this ID. It returns
// the set and the text of its first block. The agent uploads to the hub; the Go hub's own crawler writes to its disk.
type SetStore interface {
	StoreSet(ctx context.Context, requestID, contentType string, body io.Reader) (*artifactset.Summary, string, error)
}

type setStoreCtxKey struct{}

// WithSetStore lets requests with StoreLarge keep bodies over the byte cap in store.
func WithSetStore(ctx context.Context, store SetStore) context.Context {
	if store == nil {
		return ctx
	}
	return context.WithValue(ctx, setStoreCtxKey{}, store)
}

func setStoreFor(ctx context.Context, r Request) SetStore {
	if !r.StoreLarge {
		return nil
	}
	store, _ := ctx.Value(setStoreCtxKey{}).(SetStore)
	return store
}

// storeSet stores a spooled body. Every failure only costs the stored copy: the caller still has the result it had.
func storeSet(ctx context.Context, store SetStore, r Request, contentType string, size int64, body io.ReadSeeker) (*artifactset.Summary, string) {
	if store == nil || size > artifactset.MaxBytes {
		return nil, ""
	}
	limit := maxSetStoreTime
	if deadline, ok := ctx.Deadline(); ok {
		limit = min(limit, time.Until(deadline)-setStoreReserve)
	}
	if limit <= 0 {
		return nil, ""
	}
	if _, err := body.Seek(0, io.SeekStart); err != nil {
		return nil, ""
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	set, first, err := store.StoreSet(ctx, r.ID, contentType, body)
	if err != nil {
		return nil, ""
	}
	return set, first
}

// wantsLargeText reports whether a body over the byte cap that no site adapter handles may be stored as text. HTML is
// left out: a page that large needs extraction, not paging. Challenges and error pages never qualify.
func wantsLargeText(r Request, resp *http.Response, prefix []byte) bool {
	switch r.Kind {
	case classify.KindRender, classify.KindPDF, classify.KindBinary, classify.KindCatalog:
		return false
	}
	return r.SiteDoc == nil && !hasFormat(r.Formats, "base64") && !hasFormat(r.Formats, "rawBase64") &&
		servedNormally(resp, prefix) && isLargeText(resp, prefix)
}

func servedNormally(resp *http.Response, prefix []byte) bool {
	return resp.StatusCode == http.StatusOK &&
		resp.Header.Get("cf-mitigated") == "" &&
		classify.ClassifyWAF(resp.StatusCode, resp.Header, prefix) == nil
}

// isLargeText accepts text, JSON, XML, CSV and NDJSON by media type, and untyped downloads by file name.
func isLargeText(resp *http.Response, prefix []byte) bool {
	ct, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil {
		ct, _, _ = strings.Cut(strings.ToLower(resp.Header.Get("Content-Type")), ";")
		ct = strings.TrimSpace(ct)
	}
	sub := ct[strings.IndexByte(ct, '/')+1:]
	switch {
	case strings.Contains(ct, "html"):
		return false
	case strings.HasPrefix(ct, "text/"), strings.HasSuffix(sub, "+json"), strings.HasSuffix(sub, "+xml"):
	case strings.HasPrefix(ct, "application/"):
		switch strings.TrimPrefix(sub, "x-") {
		case "json", "ndjson", "jsonl", "jsonlines", "json-seq", "json-lines", "xml", "csv", "yaml", "sql", "geo+json", "rss+xml", "atom+xml":
		case "octet-stream", "binary", "download":
			if !hasTextExtension(resp) {
				return false
			}
		default:
			return false
		}
	case ct == "":
		if !hasTextExtension(resp) {
			return false
		}
	default:
		return false
	}
	head := prefix[:min(len(prefix), 64<<10)]
	for i := 0; i < utf8.UTFMax-1 && len(head) > 0 && !utf8.Valid(head); i++ {
		head = head[:len(head)-1] // the cut may fall inside a character
	}
	start := bytes.ToLower(bytes.TrimSpace(bytes.TrimPrefix(head[:min(len(head), 512)], []byte("\ufeff"))))
	return bytes.IndexByte(head, 0) < 0 && !bytes.HasPrefix(start, []byte("<!doctype html")) && !bytes.HasPrefix(start, []byte("<html"))
}

func hasTextExtension(resp *http.Response) bool {
	if resp.Request == nil || resp.Request.URL == nil {
		return false
	}
	switch strings.ToLower(path.Ext(resp.Request.URL.Path)) {
	case ".json", ".ndjson", ".jsonl", ".geojson", ".csv", ".tsv", ".txt", ".xml", ".log", ".md", ".yaml", ".yml", ".sql":
		return true
	}
	return false
}
