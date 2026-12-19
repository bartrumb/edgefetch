package hub

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bartrumb/edgefetch/v2/internal/agent"
	"github.com/bartrumb/edgefetch/v2/internal/artifactset"
	"github.com/bartrumb/edgefetch/v2/internal/artifactset/blocks"
	"github.com/bartrumb/edgefetch/v2/internal/crawl"
)

const setOwnerTok, setAgentTok = "owner_caller_secret_0123456789abcdef", "agent_secret_token_0123456789abcdef"

func getJSON(t *testing.T, method, target string, body io.Reader) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, target, body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+setOwnerTok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

// hubWithOrigin starts a hub whose pages all come from origin. They are fetched by a connected node (via "agent") or by
// the hub's own crawler.
func hubWithOrigin(t *testing.T, origin *httptest.Server, via string) (hubURL string) {
	t.Helper()
	silent := slog.New(slog.NewTextHandler(io.Discard, nil))
	newCrawler := func() *crawl.Crawler {
		c := crawl.NewCrawler(&http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // test origin
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, origin.Listener.Addr().String())
			},
		}, crawl.PublicHTTPS, crawl.DefaultUserAgent, silent)
		c.Sleep = func(context.Context, time.Duration) error { return nil }
		return c
	}
	fallback := newCrawler()
	t.Cleanup(func() { _ = fallback.Close() })
	srv := NewServer(Config{CallerToken: setOwnerTok, AgentToken: setAgentTok, DataDir: t.TempDir(), FallbackCrawler: fallback, Logger: silent})
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	if via == "agent" {
		connectNode(t, srv, ts.URL, "node-1", newCrawler())
	}
	return ts.URL
}

// connectNode runs a node that reads with c until the test ends.
func connectNode(t *testing.T, srv *Server, hubURL, siteID string, c *crawl.Crawler) {
	t.Helper()
	cfg, err := agent.LoadConfigFrom("", func(k string) string {
		return map[string]string{"EDGEFETCH_ALLOW_INSECURE_HUB": "1", "EDGEFETCH_HUB_URL": hubURL, "EDGEFETCH_AGENT_TOKEN": setAgentTok, "EDGEFETCH_SITE_ID": siteID}[k]
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done, connected := make(chan struct{}), make(chan struct{}, 8)
	t.Cleanup(func() { cancel(); <-done })
	go func() {
		defer close(done)
		silent := slog.New(slog.NewTextHandler(io.Discard, nil))
		_ = agent.RunAll(ctx, cfg, c, crawl.PublicHTTPS, http.DefaultTransport, silent, agent.RuntimeOpts{OnConnected: func() { connected <- struct{}{} }})
	}()
	select {
	case <-connected:
	case <-time.After(20 * time.Second):
		t.Fatal("agent did not connect")
	}
	// The node sees the open socket a moment before the hub lists it.
	for deadline := time.Now().Add(20 * time.Second); !srv.hasConnectedCandidate("", siteID, false); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("hub did not register the agent")
		}
	}
}

// One file over the byte cap goes origin -> crawler -> hub disk, then reads and searches back whole, whether a
// connected node or the hub's own crawler fetched it.
func TestLargeDownloadIsStoredReadAndSearched(t *testing.T) {
	var sb strings.Builder
	for i := range 230_000 {
		fmt.Fprintf(&sb, "{\"id\":%d,\"name\":\"Größe %d 😀\",\"note\":\"%s\"}\n", i, i, strings.Repeat("x", 60))
	}
	data := sb.String()
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rows.ndjson" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = io.WriteString(w, data)
	}))
	defer origin.Close()
	for _, via := range []string{"agent", "container"} {
		t.Run(via, func(t *testing.T) {
			hubURL := hubWithOrigin(t, origin, via)
			st, out := getJSON(t, http.MethodPost, hubURL+"/fetch?target="+via, strings.NewReader(
				`{"maxSeconds":60,"options":{"includeBody":true,"pauseMs":1,"maxBytes":65536},"requests":[{"id":"r1","url":"https://data.example.com/rows.ndjson","kind":"page"}]}`))
			results, _ := out["results"].([]any)
			if st != 200 || len(results) != 1 {
				t.Fatalf("fetch: %d %.400v", st, out)
			}
			res := results[0].(map[string]any)
			set, _ := res["artifactSet"].(map[string]any)
			body, _ := res["body"].(string)
			if res["outcome"] != "ok" || res["truncated"] != true || set == nil || set["bytes"] != float64(len(data)) || body == "" || !strings.HasPrefix(data, body) {
				t.Fatalf("result: outcome=%v problem=%v set=%v body=%d", res["outcome"], res["problem"], set, len(body))
			}
			id := set["id"].(string)

			// Paging gives back every byte. Odd limits put page ends inside characters and across blocks.
			var got strings.Builder
			for off := 0; ; {
				st, pg := getJSON(t, http.MethodGet, hubURL+"/v1/artifacts/"+url.PathEscape(id)+"?limit=262143&offset="+strconv.Itoa(off), nil)
				if st != 200 || pg["format"] != "raw" || pg["totalChars"] != float64(len(data)) || pg["offset"] != float64(off) {
					t.Fatalf("page at %d: %d %.300v", off, st, pg)
				}
				got.WriteString(pg["content"].(string))
				if pg["hasMore"] != true {
					break
				}
				off = int(pg["nextOffset"].(float64))
			}
			if got.String() != data {
				t.Fatal("pages do not add up to the download")
			}

			st, res1 := getJSON(t, http.MethodGet, hubURL+"/v1/artifacts/"+id+"/search?"+url.Values{"filter": {"id~^22999[89]$"}}.Encode(), nil)
			if m, _ := res1["matches"].([]any); st != 200 || len(m) != 2 || res1["totalMatchesComplete"] != true {
				t.Fatalf("filter: %d %.400v", st, res1)
			}
			want := strings.Index(data, "Größe 120000 ")
			st, res2 := getJSON(t, http.MethodGet, hubURL+"/v1/artifacts/"+id+"/search?"+url.Values{"text": {"Größe 120000 "}}.Encode(), nil)
			m, _ := res2["matches"].([]any)
			if st != 200 || len(m) != 1 || m[0].(map[string]any)["offset"] != float64(want) || m[0].(map[string]any)["line"] != 120001.0 {
				t.Fatalf("text at %d: %d %.400v", want, st, res2)
			}
		})
	}
}

type setPut struct {
	kind string
	ref  artifactset.Block
	gz   []byte
}

func makeSet(t *testing.T, text string) (parts []setPut, index setPut, x *artifactset.Index) {
	t.Helper()
	x, err := blocks.Cut(context.Background(), strings.NewReader(text), "text/plain", artifactset.MaxBytes, func(b artifactset.Block, gz, _ []byte) error {
		parts = append(parts, setPut{"set-block", b, gz})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	gz, ref, err := blocks.Encode(x)
	if err != nil {
		t.Fatal(err)
	}
	return parts, setPut{"set-index", ref, gz}, x
}

func TestSetPartUploadsAreCheckedAgainstTheJob(t *testing.T) {
	srv := NewServer(Config{CallerToken: setOwnerTok, AgentToken: setAgentTok, DataDir: t.TempDir()})
	defer func() { _ = srv.Close() }()
	newJob := func(id string, sets bool) {
		pj := &pendingJob{jobID: id, jobNonce: "nonce1", siteID: "site-1", doneCh: make(chan jobOutcome, 1), requests: []crawl.Request{{ID: "req-1"}}}
		if sets {
			pj.sets = &jobSets{ownerID: "owner", blocks: map[string]artifactset.Block{}, stored: map[string]artifactset.Summary{}}
		}
		srv.mu.Lock()
		srv.pending[id] = pj
		srv.mu.Unlock()
	}
	put := func(job string, p setPut) int {
		req := httptest.NewRequest(http.MethodPut, "/agent/artifacts/"+p.ref.Blob, bytes.NewReader(p.gz))
		for k, v := range map[string]string{
			"Authorization": "Bearer " + setAgentTok, "X-Agent-Site": "site-1", "X-Job-Id": job, "X-Job-Nonce": "nonce1",
			"X-Content-Sha256": p.ref.Content, "X-Content-Bytes": strconv.Itoa(p.ref.Bytes), "X-Artifact-Kind": p.kind,
			"X-Request-Id": "req-1", "X-Artifact-Retention": "transient",
		} {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec.Code
	}
	parts, index, _ := makeSet(t, strings.Repeat("a line of text\n", 100_000))

	newJob("job_plain", false)
	if code := put("job_plain", parts[0]); code != http.StatusNotFound {
		t.Fatalf("job without sets took a block: %d", code)
	}
	newJob("job_a", true)
	if code := put("job_a", index); code != http.StatusUnprocessableEntity {
		t.Fatalf("index before its blocks: %d", code)
	}
	for _, p := range parts {
		if code := put("job_a", p); code != http.StatusOK {
			t.Fatalf("block: %d", code)
		}
	}
	// The blocks are on disk now, but another job did not upload them.
	newJob("job_b", true)
	if code := put("job_b", index); code != http.StatusUnprocessableEntity {
		t.Fatalf("index over another job's blocks: %d", code)
	}
	if code := put("job_a", index); code != http.StatusOK {
		t.Fatalf("index: %d", code)
	}

	wrong := parts[0]
	wrong.ref.Bytes--
	badHash := parts[0]
	badHash.ref.Blob = strings.Repeat("a", 64)
	badContent := parts[0]
	badContent.ref.Content = strings.Repeat("b", 64)
	unknown := parts[0]
	unknown.kind = "set-other"
	tooBig := parts[0]
	tooBig.ref.Bytes = artifactset.MaxBlockBytes + 1
	notIndex := parts[len(parts)-1]
	notIndex.kind = "set-index"
	notIndex.ref.Bytes = 1000
	for name, p := range map[string]setPut{"size": wrong, "blob hash": badHash, "content hash": badContent, "kind": unknown, "too big": tooBig, "not an index": notIndex} {
		if code := put("job_a", p); code < 400 || code >= 500 {
			t.Errorf("%s: accepted with %d", name, code)
		}
	}

	srv.mu.Lock()
	srv.pending["job_a"].sets.used.StoredBytes = jobSetLimit.StoredBytes
	srv.mu.Unlock()
	if code := put("job_a", parts[0]); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("over the byte quota: %d", code)
	}

	// The reply only gets sets the job stored, with the hub's own description.
	_, _, stored, ok := srv.claimPendingJobReply("job_a", "nonce1", "site-1")
	forged := []crawl.Result{
		{ArtifactSet: &artifactset.Summary{ID: artifactset.ID(index.ref.Blob), Bytes: 7}},
		{ArtifactSet: &artifactset.Summary{ID: artifactset.ID(strings.Repeat("c", 64))}},
	}
	trustedSets(forged, stored)
	if !ok || forged[0].ArtifactSet == nil || forged[0].ArtifactSet.Bytes != 1_500_000 || forged[1].ArtifactSet != nil {
		t.Fatalf("trusted sets: %+v", forged)
	}
}

func TestArtifactSetAccessAndMissingParts(t *testing.T) {
	dir := t.TempDir()
	srv := NewServer(Config{CallerToken: setOwnerTok, DataDir: dir})
	defer func() { _ = srv.Close() }()
	rh := srv.routes
	text := strings.Repeat("secret needle line\n", 100_000)
	ctx := context.Background()
	mine, _, err := srv.store.StoreSet(ctx, "gh:1", "text/plain", strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	owners, _, err := srv.store.StoreSet(ctx, "owner", "text/plain", strings.NewReader("public "+text))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, owner, vis, id string
		isOwner, want        bool
	}{
		{"own", "gh:1", "", mine.ID, false, true},
		{"own, private only", "gh:1", "private", mine.ID, false, true},
		{"another member's", "gh:2", "", mine.ID, false, false},
		{"hub owner reads a member's", "owner", "", mine.ID, true, true},
		{"shared token is not the owner", "owner", "", mine.ID, false, false},
		{"the owner's", "gh:1", "", owners.ID, false, true},
		{"the owner's, private only", "gh:1", "private", owners.ID, false, false},
		{"without the prefix", "gh:1", "", strings.TrimPrefix(mine.ID, "set:"), false, false},
		{"bad hash", "owner", "", "set:../../etc", true, false},
	} {
		req := ArtifactSliceRequest{ArtifactID: tc.id, OwnerID: tc.owner, Visibility: tc.vis, CallerIsOwner: tc.isOwner, Limit: 100}
		_, st, _ := rh.readArtifact(ctx, req)
		_, sErr := rh.searchArtifact(ctx, req, map[string]any{"text": "needle"}, 40000)
		if (st == http.StatusOK) != tc.want || (sErr == nil) != tc.want {
			t.Errorf("%s: read %d, search %v", tc.name, st, sErr)
		}
	}

	// Content that looks like an index is not one, however it got into the ordinary store.
	_, index, _ := makeSet(t, text)
	if _, _, _, _, err := srv.store.PutRawBlob("raw", []byte(`{"type":"edgefetch-artifact-set"}`)); err != nil {
		t.Fatal(err)
	}
	if err := srv.store.PutGzipBlob("raw", index.ref.Blob, index.ref.Content, index.gz); err != nil {
		t.Fatal(err)
	}
	plain := ArtifactSliceRequest{ArtifactID: "set:" + index.ref.Blob, OwnerID: "owner", CallerIsOwner: false}
	if _, st, _ := rh.readArtifact(ctx, plain); st != http.StatusNotFound {
		t.Fatalf("ordinary artifact read as a set: %d", st)
	}

	// A lost or damaged block is an ordinary "not found or expired".
	files, _ := filepath.Glob(filepath.Join(dir, "sets", "user-*", "blocks", "*", "*.gz"))
	if len(files) != 2 {
		t.Fatalf("expected 2 blocks, got %d", len(files))
	}
	req := ArtifactSliceRequest{ArtifactID: mine.ID, OwnerID: "gh:1", Limit: 1 << 20}
	for _, f := range files {
		if err := os.WriteFile(f, []byte("junk"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, st, code := rh.readArtifact(ctx, req); st != http.StatusNotFound || code != "artifact_not_found" {
		t.Fatalf("damaged block: %d %s", st, code)
	}
}
