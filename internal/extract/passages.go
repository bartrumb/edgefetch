package extract

import "sync/atomic"

// PassageRerankerFunc scores and trims a Markdown or text document for a query within maxChars.
type PassageRerankerFunc func(doc, query string, maxChars int) string

var registeredPassageReranker atomic.Pointer[PassageRerankerFunc]

// RegisterPassageReranker installs the shared BM25 passage scorer (from internal/passages) so callers
// can delegate to it without introducing an import cycle between internal/extract and internal/passages.
func RegisterPassageReranker(fn PassageRerankerFunc) {
	if fn == nil {
		registeredPassageReranker.Store(nil)
		return
	}
	registeredPassageReranker.Store(&fn)
}
