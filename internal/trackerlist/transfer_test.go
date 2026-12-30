package trackerlist

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNext(t *testing.T) {
	const text = "text/plain; charset=utf-8"
	for _, tc := range []struct {
		name          string
		answer        Answer
		next, problem string
	}{
		{"list", Answer{Status: 200, ContentType: text}, "", ""},
		{"page", Answer{Status: 200, ContentType: "text/html"}, "", "invalid content-type"},
		{"no type", Answer{Status: 200}, "", "invalid content-type"},
		{"failure", Answer{Status: 503, ContentType: text}, "", "unexpected HTTP status 503"},
		{"moved", Answer{Status: 301, Location: "/new.txt"}, "https://easylist.to/new.txt", ""},
		{"moved to nowhere", Answer{Status: 301}, "", "missing location"},
		{"moved again", Answer{Status: 302, Location: "/new.txt", Redirects: 2}, "", "too many redirects"},
		{"moved to another site", Answer{Status: 302, Location: "https://example.com/list"}, "", "disallowed redirect"},
		{"moved to plain HTTP", Answer{Status: 302, Location: "http://easylist.to/list"}, "", "disallowed redirect"},
		{"moved to an invalid address", Answer{Status: 302, Location: "https://[x"}, "", "invalid redirect"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.answer.Asked = SourceURL
			next, err := tc.answer.Next()
			if next != tc.next || (err == nil) != (tc.problem == "") || err != nil && !strings.Contains(err.Error(), tc.problem) {
				t.Errorf("got %q, %v", next, err)
			}
		})
	}
}

func TestFrames(t *testing.T) {
	list := Packed{Version: "1", SHA256: "ab", HostCount: 2, FetchedAt: 3, Hosts: strings.Repeat("A", maxSingleFrame)}
	if got := list.Frames(); len(got) != 1 || !strings.HasPrefix(got[0], `{"type":"tracker_list","version":"1","sha256":"ab","hostCount":2,"fetchedAt":3,`) {
		t.Errorf("%d frames: %.100s", len(got), got[0])
	}
	list.Hosts += strings.Repeat("B", 250_000)
	frames, data := list.Frames(), ""
	for i, frame := range frames {
		var part struct {
			Type   string
			Index  int `json:"chunkIndex"`
			Chunks int `json:"totalChunks"`
			Data   string
		}
		if err := json.Unmarshal([]byte(frame), &part); err != nil || part.Type != "tracker_list_chunk" || part.Index != i || part.Chunks != 3 {
			t.Fatalf("frame %d: %v %.120s", i, err, frame)
		}
		data += part.Data
	}
	if len(frames) != 3 || data != list.Hosts {
		t.Errorf("%d frames with %d characters", len(frames), len(data))
	}
	if got := (Packed{Version: "1"}).Frames(); got == nil || len(got) != 0 {
		t.Errorf("no hosts: %#v", got)
	}
}

func TestDisabled(t *testing.T) {
	if !Disabled("", " OFF ") || Disabled("", "on", "1") || Disabled() {
		t.Error("Disabled reads the settings wrongly")
	}
}

func TestReadStoredRejectsOversizedBodyAndExcessHosts(t *testing.T) {
	huge := strings.Repeat("a", MaxBytes+1)
	if _, err := ReadStored(huge); err == nil || !strings.Contains(err.Error(), "maximum size") {
		t.Fatalf("expected maximum size error, got %v", err)
	}
	if _, err := ReadStored("a.example\nb.example\n"); err == nil {
		t.Fatal("expected error for host count below MinHosts")
	}
}
