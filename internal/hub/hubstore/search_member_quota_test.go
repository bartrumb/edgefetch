package hubstore

import (
	"fmt"
	"strings"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
)

// sectionsPage returns Markdown that splits into about one passage per section.
func sectionsPage(tag string, sections int) string {
	paragraph := strings.Repeat("lorem ipsum dolor sit amet consectetur ", 40)
	var b strings.Builder
	for i := range sections {
		fmt.Fprintf(&b, "## Section %s-%d\n\n%s\n\n", tag, i, paragraph)
	}
	return b.String()
}

func storedChunks(idx *CollectionIndex, keys ...string) (total int) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	for _, key := range keys {
		for _, page := range idx.pages[key] {
			total += len(page.Chunks)
		}
	}
	return total
}

func TestMemberSearchQuotaIsOneForAllCollectionsOfTheMember(t *testing.T) {
	idx, err := NewCollectionIndex("")
	if err != nil {
		t.Fatal(err)
	}
	limits := hubrules.CallerConcurrencyLimits()
	first, _ := ResolveCollectionKey("gh_2", false, "c1")
	second, _ := ResolveCollectionKey("gh_2", false, "c2")
	other, _ := ResolveCollectionKey("gh_3", false, "c1")
	owner, _ := ResolveCollectionKey("owner", true, "c1")

	stored, _ := idx.ReplacePageChunks(first, "c1", "https://example.com/p", "t", sectionsPage("a", 200))
	if stored < 100 {
		t.Fatalf("stored %d passages, want a page of many", stored)
	}
	room := limits.MaxMemberSearchChunks - stored
	if !idx.CheckMemberQuota(second, room, 0) {
		t.Error("the member's second collection refuses what is left of the quota")
	}
	if idx.CheckMemberQuota(second, room+1, 0) {
		t.Error("the member's second collection accepts more than what is left of the quota")
	}
	if !idx.CheckMemberQuota(other, limits.MaxMemberSearchChunks, 0) {
		t.Error("what one member stored counts against another member")
	}
	if !idx.CheckMemberQuota(owner, limits.MaxMemberSearchChunks, 0) {
		t.Error("what a member stored counts against the owner's collection of the same name")
	}
}

// holdPassages puts a page of n short passages into the index without building its search data, which would make a
// test that fills a quota slow.
func holdPassages(idx *CollectionIndex, key string, n int) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.pages[key] == nil {
		idx.pages[key] = map[string]*persistedPageRecord{}
	}
	chunks := make([]string, n)
	for i := range chunks {
		chunks[i] = "filler"
	}
	idx.pages[key]["held"] = &persistedPageRecord{PageID: "held", URL: "https://example.com/held", Chunks: chunks}
}

func TestPageThatTakesAMemberPastTheQuotaIsNotStored(t *testing.T) {
	idx, err := NewCollectionIndex("")
	if err != nil {
		t.Fatal(err)
	}
	limits := hubrules.CallerConcurrencyLimits()
	first, _ := ResolveCollectionKey("gh_2", false, "c1")
	second, _ := ResolveCollectionKey("gh_2", false, "c2")
	third, _ := ResolveCollectionKey("gh_2", false, "c3")
	other, _ := ResolveCollectionKey("gh_3", false, "c1")
	owner, _ := ResolveCollectionKey("owner", true, "c1")

	page := sectionsPage("fill", 40)
	perPage, _ := idx.ReplacePageChunks(first, "c1", "https://example.com/p/0", "t", page)
	if perPage < 20 {
		t.Fatalf("the page has %d passages, want many", perPage)
	}
	// The member's two other collections hold the rest of the quota but for one page and a half.
	held := limits.MaxMemberSearchChunks - 2*perPage - perPage/2
	holdPassages(idx, second, held/2)
	holdPassages(idx, third, held-held/2)

	if n, _ := idx.ReplacePageChunks(second, "c2", "https://example.com/p/1", "t", page); n != perPage {
		t.Fatalf("the page that still fits stored %d passages, want %d", n, perPage)
	}
	total := storedChunks(idx, first, second, third)
	for _, c := range []struct{ key, name string }{{first, "c1"}, {second, "c2"}, {third, "c3"}} {
		if n, _ := idx.ReplacePageChunks(c.key, c.name, "https://example.com/p/2", "t", page); n != 0 {
			t.Errorf("collection %s stored %d passages although the member has room for %d", c.name, n, limits.MaxMemberSearchChunks-total)
		}
	}
	fourth, _ := ResolveCollectionKey("gh_2", false, "c4")
	if n, _ := idx.ReplacePageChunks(fourth, "c4", "https://example.com/new", "t", page); n != 0 || storedChunks(idx, fourth) != 0 {
		t.Errorf("a new collection of the full member stored %d passages", n)
	}
	if now := storedChunks(idx, first, second, third); now != total || now > limits.MaxMemberSearchChunks {
		t.Errorf("the member holds %d passages after the refusals, had %d, limit %d", now, total, limits.MaxMemberSearchChunks)
	}

	// Storing a page again replaces its passages, so it needs no more room than it has.
	if n, _ := idx.ReplacePageChunks(first, "c1", "https://example.com/p/0", "t", sectionsPage("again", 40)); n == 0 {
		t.Error("a page the member already stored could not be stored again")
	}
	// A page that is refused keeps what it had.
	if n, _ := idx.ReplacePageChunks(first, "c1", "https://example.com/p/0", "t", sectionsPage("grown", 400)); n != 0 || storedChunks(idx, first, second, third) != total {
		t.Errorf("a page that grew past the quota stored %d passages; the member holds %d, had %d", n, storedChunks(idx, first, second, third), total)
	}
	if hits := idx.Search(first, "again", 5, ""); len(hits) == 0 {
		t.Error("the earlier passages of the refused page are gone")
	}
	for name, key := range map[string]string{"another member": other, "the owner": owner} {
		if n, _ := idx.ReplacePageChunks(key, "c1", "https://example.com/p", "t", page); n == 0 {
			t.Errorf("%s could not store a page while a different member is at the quota", name)
		}
	}
}

func TestMemberSearchQuotaAlsoCountsBytes(t *testing.T) {
	idx, err := NewCollectionIndex("")
	if err != nil {
		t.Fatal(err)
	}
	limits := hubrules.CallerConcurrencyLimits()
	first, _ := ResolveCollectionKey("gh_2", false, "c1")
	second, _ := ResolveCollectionKey("gh_2", false, "c2")
	idx.mu.Lock()
	idx.pages[first] = map[string]*persistedPageRecord{"held": {PageID: "held", Chunks: []string{strings.Repeat("x", int(limits.MaxMemberSearchBytes)-100)}}}
	idx.mu.Unlock()
	if n, _ := idx.ReplacePageChunks(second, "c2", "https://example.com/p", "t", sectionsPage("a", 4)); n != 0 {
		t.Errorf("stored %d passages in another collection although the member's bytes are used up", n)
	}
	if n, _ := idx.ReplacePageChunks(second, "c2", "https://example.com/small", "t", "tiny"); n != 1 {
		t.Errorf("a page that fits in the bytes left stored %d passages, want 1", n)
	}
}
