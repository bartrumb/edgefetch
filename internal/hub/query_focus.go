package hub

import (
	"regexp"
	"sort"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/jobs"
	"github.com/bartrumb/edgefetch/v2/internal/passages"
)

const focusPassages = 5

var reStartsWithHeading = regexp.MustCompile(`^#{1,6}\s+`)

// focusOnQuery replaces the Markdown with the passages that answer the query best, in page order, and lists those
// passages with their scores as `chunks`. A JSON array of records is searched record by record.
func focusOnQuery(out map[string]any, query string, records []jobs.JSONRecordChunk) {
	md := strField(out["markdown"])
	if query = strings.TrimSpace(query); query == "" || strings.TrimSpace(md) == "" {
		return
	}
	chunks, separator := passages.Split(md, passages.DefaultChunkChars, passages.DefaultChunkOverlap), "\n\n...\n\n"
	if len(records) > 0 {
		chunks, separator = nil, "\n\n---\n\n"
		for _, r := range records {
			chunks = append(chunks, passages.Chunk{Ordinal: r.Ordinal, Heading: r.Heading, Text: r.Text})
		}
	}
	ranked := passages.Rank(chunks, query, focusPassages)
	positive := ranked[:0]
	for _, c := range ranked {
		if c.Score > 0 {
			positive = append(positive, c)
		}
	}
	ranked = positive
	if len(ranked) == 0 {
		return
	}
	listed := make([]map[string]any, len(ranked))
	for i, c := range ranked {
		listed[i] = map[string]any{"ordinal": c.Ordinal, "heading": c.Heading, "text": c.Text, "score": c.Score}
		if len(records) > 0 {
			for _, r := range records {
				if r.Ordinal == c.Ordinal && r.RecordID != "" {
					listed[i]["recordId"] = r.RecordID
				}
			}
		}
	}
	inOrder := append([]passages.Chunk(nil), ranked...)
	sort.SliceStable(inOrder, func(i, j int) bool { return inOrder[i].Ordinal < inOrder[j].Ordinal })
	texts := make([]string, len(inOrder))
	for i, c := range inOrder {
		texts[i] = c.Text
		if len(records) > 0 {
			continue
		}
		texts[i] = strings.TrimSpace(c.Text)
		if c.Heading != "" && !reStartsWithHeading.MatchString(texts[i]) {
			texts[i] = "## " + c.Heading + "\n" + texts[i]
		}
	}
	out["markdown"], out["queryFiltered"], out["chunks"] = strings.Join(texts, separator), true, listed
	delete(out, "recordCount")
	delete(out, "totalRecords")
}
