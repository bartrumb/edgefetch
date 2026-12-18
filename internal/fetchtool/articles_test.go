package fetchtool

import (
	"fmt"
	"testing"
	"time"
)

func TestArticleLimitSurvivesOtherCallers(t *testing.T) {
	q := articleQuota{limit: 2}
	take := func(caller string, after time.Duration) bool {
		return q.take("en.wikipedia.org", caller, now.Add(after)) == nil
	}
	if !take("a", 0) || !take("a", time.Second) || take("a", 2*time.Second) || !take("b", 0) {
		t.Fatal("want two articles for each caller")
	}
	for i := range 2 * maxArticleCallers {
		take(fmt.Sprint("other", i), time.Minute)
	}
	if len(q.read) > maxArticleCallers {
		t.Errorf("%d callers kept", len(q.read))
	}
	if take("a", 2*time.Minute) || !take("b", 2*time.Minute) || take("b", 3*time.Minute) {
		t.Error("many other callers must not reset a limit")
	}
	if !take("a", articleWindow+2*time.Second) || !take("new", articleWindow+2*time.Minute) {
		t.Error("the limit is for an hour")
	}
}

func TestTakeArticle(t *testing.T) {
	const address = "https://en.wikipedia.org/wiki/Bicycle"
	for i := range articles.limit {
		if r := TakeArticle(address, "reader", now); r != nil {
			t.Fatalf("article %d: %v", i+1, r)
		}
	}
	if r := TakeArticle(address, "reader", now); r["outcome"] != "use_bulk_channel" || r["host"] != "en.wikipedia.org" {
		t.Errorf("past the limit: %v", r)
	}
	if TakeArticle("https://en.wikipedia.org/w/api.php", "reader", now) != nil || TakeArticle(address, "another", now) != nil {
		t.Error("only articles of this caller count")
	}
	p := NewPlan(Call{Args: map[string]any{"url": address}, Caller: "reader"}, now)
	if !p.IsError || p.Answer["status"] != 429 || p.Answer["error"] != "use_bulk_channel" {
		t.Errorf("%+v", p)
	}
}
