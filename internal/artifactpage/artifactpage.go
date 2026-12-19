// Package artifactpage reads what a caller of read_artifact asks for and cuts the page out of a stored text.
package artifactpage

import (
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
)

const (
	defaultLimit = 65_536
	maxLimit     = 1 << 20
)

// Kind is what an artifact ID names.
type Kind string

const (
	Body     Kind = "body"     // a stored body
	Markdown Kind = "markdown" // Markdown stored under the hash of its text
	Set      Kind = "set"      // a large download in parts
)

// InvalidID is the answer to an ID of another form.
var InvalidID = callerinput.Refusal{
	Status: 400, Code: "invalid_artifact_id",
	Message: "artifactId must be a 64-character lowercase hex SHA-256 (or md:<sha256> for derived Markdown, set:<sha256> for a large download).",
}

// ReadID reads an artifact ID. ok is false when it has no valid form.
func ReadID(id string) (kind Kind, sha string, ok bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	kind, sha = Body, id
	if rest, found := strings.CutPrefix(id, "md:"); found {
		kind, sha = Markdown, rest
	} else if rest, found := strings.CutPrefix(id, artifactset.IDPrefix); found {
		kind, sha = Set, rest
	}
	return kind, sha, artifactset.IsSHA256(sha)
}

// Limit is the page size for what a caller asked for, where 0 is the default.
func Limit(asked int) int {
	if asked == 0 {
		asked = defaultLimit
	}
	return min(max(asked, 1), maxLimit)
}

// Page is the place of one page in a text.
type Page struct {
	Start int `json:"start"`
	End   int `json:"end"`
	// Next is where the next page starts, nil at the end of the text.
	Next *int `json:"next"`
}

// Cut places a page in a text of total units. splits reports whether a cut before unit i would divide a character: a
// page never does, so it may start one character earlier, and ends earlier unless it would then be empty.
func Cut(total, offset, limit int, splits func(i int) bool) Page {
	inside := func(i int) bool { return i > 0 && i < total && splits(i) }
	p := Page{Start: min(max(offset, 0), total)}
	for inside(p.Start) {
		p.Start--
	}
	p.End = min(total, p.Start+limit)
	if inside(p.End) {
		for p.End > p.Start && inside(p.End) {
			p.End--
		}
		if p.End == p.Start {
			for p.End++; inside(p.End); p.End++ {
			}
		}
	}
	if p.End < total {
		p.Next = &p.End
	}
	return p
}
