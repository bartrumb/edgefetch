package agent

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"sync"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/artifactset/blocks"
)

// setHub records the parts it accepts; status decides the answer to each upload.
type setHub struct {
	mu        sync.Mutex
	kinds     []string
	parts     map[string][]byte
	active    int
	maxActive int
	status    func(n int, kind string) int
}

func (h *setHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	kind := r.Header.Get("X-Artifact-Kind")
	h.mu.Lock()
	h.kinds = append(h.kinds, kind)
	n := len(h.kinds)
	h.active++
	h.maxActive = max(h.maxActive, h.active)
	h.mu.Unlock()
	gz, _ := io.ReadAll(r.Body)
	code := h.status(n, kind)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.active--
	if code == http.StatusOK {
		h.parts[path.Base(r.URL.Path)] = gz
	}
	w.WriteHeader(code)
}

func storeTestSet(t *testing.T, text string, status func(n int, kind string) int) (*setHub, *artifactset.Summary, string, error) {
	t.Helper()
	hub := &setHub{parts: map[string][]byte{}, status: status}
	srv := httptest.NewServer(hub)
	t.Cleanup(srv.Close)
	u := &setUploader{
		client: srv.Client(), cfg: Config{HubURL: srv.URL, AgentToken: strings.Repeat("t", 32), SiteID: "n1"},
		jobID: "job_1", jobNonce: "nonce", retention: "transient", maxBytes: artifactset.MaxBytes,
		log: slog.New(slog.DiscardHandler),
	}
	set, first, err := u.StoreSet(context.Background(), "r1", "text/plain", strings.NewReader(text))
	return hub, set, first, err
}

func TestSetUploader(t *testing.T) {
	var sb strings.Builder
	for i := 0; sb.Len() < 7<<20; i++ {
		fmt.Fprintf(&sb, "row %d is here\n", i)
	}
	text := sb.String()
	ok := func(int, string) int { return http.StatusOK }

	t.Run("blocks first, index last, and the parts give the text back", func(t *testing.T) {
		// A busy hub answers 503 once; the upload is retried like any other.
		hub, set, first, err := storeTestSet(t, text, func(n int, _ string) int {
			if n == 2 {
				return http.StatusServiceUnavailable
			}
			return http.StatusOK
		})
		if err != nil {
			t.Fatal(err)
		}
		if last := hub.kinds[len(hub.kinds)-1]; last != "set-index" || strings.Count(strings.Join(hub.kinds, " "), "set-index") != 1 {
			t.Fatalf("upload order = %v", hub.kinds)
		}
		if hub.maxActive > setUploadConcurrency {
			t.Fatalf("%d uploads at once", hub.maxActive)
		}
		x, err := blocks.OpenIndex(hub.parts[strings.TrimPrefix(set.ID, "set:")])
		if err != nil {
			t.Fatal(err)
		}
		var got strings.Builder
		for _, b := range x.Blocks {
			raw, err := blocks.Open(b, hub.parts[b.Blob])
			if err != nil {
				t.Fatal(err)
			}
			got.Write(raw)
		}
		if got.String() != text || set.Bytes != len(text) || !strings.HasPrefix(text, first) || first == "" {
			t.Fatalf("set %+v does not hold the text", set)
		}
	})

	t.Run("a refused block stops the rest and writes no index", func(t *testing.T) {
		hub, set, _, err := storeTestSet(t, text, func(int, string) int { return http.StatusRequestEntityTooLarge })
		if err == nil || set != nil {
			t.Fatalf("set = %+v, err = %v", set, err)
		}
		if strings.Contains(strings.Join(hub.kinds, " "), "set-index") {
			t.Fatalf("index uploaded over missing blocks: %v", hub.kinds)
		}
	})

	t.Run("a refused index is a failure", func(t *testing.T) {
		_, set, _, err := storeTestSet(t, text, func(_ int, kind string) int {
			if kind == "set-index" {
				return http.StatusUnprocessableEntity
			}
			return http.StatusOK
		})
		if err == nil || set != nil {
			t.Fatalf("set = %+v, err = %v", set, err)
		}
	})

	t.Run("equal blocks are uploaded once", func(t *testing.T) {
		hub, set, _, err := storeTestSet(t, strings.Repeat("0123456789abcde\n", 4<<20/16), ok)
		if err != nil {
			t.Fatal(err)
		}
		if set.Blocks != 4 || len(hub.parts) != 2 {
			t.Fatalf("%d blocks in %d parts", set.Blocks, len(hub.parts))
		}
	})
}
