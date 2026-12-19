// Package inlinebody decides which stored bodies go back into a fetch reply. The rest stay stored, and the caller pages
// them.
package inlinebody

// Result is one entry of a reply.
type Result struct {
	// Bytes is the size of the body that is already there.
	Bytes int `json:"bytes"`
	// Missing is set when the body is stored and not in the reply. ContentBytes is its size as far as it is known.
	Missing      bool `json:"missing"`
	ContentBytes int  `json:"contentBytes"`
	// Whole is set for a binary body, and for one the caller wants in one piece however large it is.
	Whole bool `json:"whole"`
	// Extracted is set when the node sent the text of the page, so the body is not needed.
	Extracted bool `json:"extracted"`
}

// Choose returns the results whose body is to be loaded, in their order, and the bytes left for them. budget is for all
// bodies in the reply and perItem, when it is not zero, for each body that is not wanted whole.
func Choose(results []Result, budget, perItem int) (load []int, left int) {
	load, left = []int{}, budget
	for _, r := range results {
		left -= r.Bytes
	}
	for i, r := range results {
		limit := budget
		if !r.Whole && perItem > 0 {
			limit = min(budget, perItem)
		}
		if r.Missing && (r.Whole || !r.Extracted) && r.ContentBytes <= limit {
			load = append(load, i)
		}
	}
	return load, left
}
