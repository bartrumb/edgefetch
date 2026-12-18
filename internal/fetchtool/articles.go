package fetchtool

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/extract"
)

const (
	articleWindow     = time.Hour
	maxArticleCallers = 4096
)

// articleQuota counts the Wikipedia articles each caller reads one by one. Wikimedia asks bulk readers to use its
// dumps instead.
type articleQuota struct {
	mu    sync.Mutex
	limit int
	read  map[string][]time.Time
}

var articles = articleQuota{limit: extract.DefaultWikipediaHourlyArticleLimit}

// TakeArticle counts address against the caller's hourly limit if it is a Wikipedia article. Past the limit it returns
// what to answer instead of the page, and otherwise nil.
func TakeArticle(address, caller string, now time.Time) map[string]any {
	article := extract.ParseWikipediaArticleURL(address)
	if article == nil {
		return nil
	}
	return articles.take(article.Host, caller, now)
}

func (q *articleQuota) take(host, caller string, now time.Time) map[string]any {
	if caller = strings.TrimSpace(caller); caller == "" {
		caller = "owner"
	}
	key := caller + "|" + host
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.read == nil {
		q.read = map[string][]time.Time{}
	}
	times := recent(q.read[key], now)
	if _, known := q.read[key]; !known && len(q.read) >= maxArticleCallers {
		for k, t := range q.read {
			if len(recent(t, now)) == 0 {
				delete(q.read, k)
			}
		}
		if len(q.read) >= maxArticleCallers { // forgetting a caller would lift that caller's limit
			return bulkChannels(host, q.limit)
		}
	}
	if len(times) >= q.limit {
		return bulkChannels(host, q.limit)
	}
	q.read[key] = append(times, now)
	return nil
}

func recent(times []time.Time, now time.Time) []time.Time {
	for len(times) > 0 && now.Sub(times[0]) >= articleWindow {
		times = times[1:]
	}
	return times
}

func bulkChannels(host string, limit int) map[string]any {
	const (
		enterprise = "https://enterprise.wikimedia.com/"
		dumps      = "https://dumps.wikimedia.org/"
		dataset    = "https://huggingface.co/datasets/wikimedia/wikipedia"
	)
	return map[string]any{
		"ok": false, "outcome": "use_bulk_channel", "error": "use_bulk_channel", "retryable": false,
		"host": host, "limitPerHour": limit, "requestsInWindow": limit,
		"message": fmt.Sprintf("Exceeded polite single-article limit (%d requests/hour on %s). For bulk or structured corpus work, "+
			"use Wikimedia Enterprise (%s), Wikimedia Dumps (%s), or the Hugging Face wikimedia/wikipedia dataset (%s).",
			limit, host, enterprise, dumps, dataset),
		"bulkChannels": map[string]any{"wikimediaEnterprise": enterprise, "dumps": dumps, "huggingFaceDataset": dataset},
	}
}
