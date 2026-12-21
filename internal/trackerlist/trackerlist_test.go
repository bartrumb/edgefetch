package trackerlist

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// list builds a list with count made-up hosts after the given lines, padded to the least size.
func list(header string, count int, rules ...string) string {
	var b strings.Builder
	b.WriteString(header)
	for _, rule := range rules {
		b.WriteString(rule + "\n")
	}
	for i := range count {
		fmt.Fprintf(&b, "||t%05d.tracker.example^\n", i)
	}
	for b.Len() < MinBytes {
		b.WriteString("! padding so that the file has a realistic size\n")
	}
	return b.String()
}

const header = "[Adblock Plus 2.0]\n! Version: 202612180001\n! Title: EasyPrivacy\n! Last modified: 18 Dec 2026 00:00 UTC\n"

func TestParseReadsOnlyWholeHostRules(t *testing.T) {
	got, err := Parse(list(header, 5000,
		"||Upper.Tracker-One.example.^", "||dotless^", "||198.51.100.4^", "||co.uk^", "||github.io^",
		"||-bad.example.com^", "||wild*.example.com^", "||path.example.com/pixel.js^", "||option.example.com^$third-party",
		"@@||exception.example.com^", "example.com##.ad"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != "202612180001" || got.LastModified != "18 Dec 2026 00:00 UTC" {
		t.Errorf("header = %q, %q", got.Version, got.LastModified)
	}
	if len(got.Hosts) != 5001 || got.ParsedHosts != 5001 || !slices.Contains(got.Hosts, "upper.tracker-one.example") {
		t.Errorf("got %d hosts of %d", len(got.Hosts), got.ParsedHosts)
	}
	if !slices.IsSorted(got.Hosts) {
		t.Error("hosts are not sorted")
	}
}

func TestParseLeavesOutHostsThatMustLoad(t *testing.T) {
	got, err := Parse(list(header, 5000,
		"||challenges.cloudflare.com^", "||app.launchdarkly.com^", "||hub.example.com^", "||a.public.example.org^", "||second.example.net^"),
		0, "hub.example.com:8787", "https://public.example.org:8443, http://second.example.net")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Hosts) != 5000 || got.ParsedHosts != 5005 {
		t.Errorf("got %d hosts of %d, want 5000 of 5005", len(got.Hosts), got.ParsedHosts)
	}
}

func TestParseRefusesWhatIsNotAGoodList(t *testing.T) {
	for name, tc := range map[string]struct {
		text     string
		previous int
		want     string
	}{
		"too small":     {header, 0, "too small"},
		"too large":     {header + strings.Repeat("!", MaxBytes), 0, "exceeds maximum size"},
		"web page":      {list("\n<!DOCTYPE html>\n"+header, 5000), 0, "HTML document"},
		"other title":   {list(strings.Replace(header, "EasyPrivacy", "EasyPrivacyX", 1), 5000), 0, "! Title:"},
		"no version":    {list(strings.Replace(header, "! Version: 202612180001\n", "", 1), 5000), 0, "! Version:"},
		"bad version":   {list(strings.Replace(header, "202612180001", "20 26", 1), 5000), 0, "! Version:"},
		"too few hosts": {list(header, 4999), 0, "below minimum"},
		"too many":      {list(header, MaxHosts+1), 0, "exceeds maximum"},
		"large drop":    {list(header, 5000), 6300, "> 20%"},
		"large jump":    {list(header, 6100), 5000, "> 20%"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(tc.text, tc.previous); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want %q", err, tc.want)
			}
		})
	}
	if _, err := Parse(list(header, 5000), 6250); err != nil {
		t.Errorf("a change of exactly 20%% was refused: %v", err)
	}
}

func TestReadStoredFramesAndAnswerNext(t *testing.T) {
	var valid strings.Builder
	for i := range MinHosts {
		fmt.Fprintf(&valid, "t%05d.tracker.example\n", i)
	}
	hosts, err := ReadStored(valid.String())
	if err != nil || len(hosts) != MinHosts {
		t.Fatalf("ReadStored valid: len=%d err=%v", len(hosts), err)
	}
	if _, err := ReadStored("a.example\nb.example\n"); err == nil {
		t.Fatal("ReadStored accepted < MinHosts")
	}
	var tooMany strings.Builder
	for i := range MaxHosts + 1 {
		fmt.Fprintf(&tooMany, "t%06d.tracker.example\n", i)
	}
	if _, err := ReadStored(tooMany.String()); err == nil {
		t.Fatal("ReadStored accepted > MaxHosts")
	}

	emptyFrames := Packed{}.Frames()
	if emptyFrames == nil {
		t.Fatal("Packed.Frames() returned nil instead of non-nil empty slice")
	}
	if raw, _ := json.Marshal(emptyFrames); string(raw) != "[]" {
		t.Fatalf("empty Frames() marshaled as %s, want []", raw)
	}

	if _, err := (Answer{Asked: "", Status: 302, Location: "/x"}).Next(); err == nil {
		t.Error("Answer.Next accepted empty source URL")
	}
	if _, err := (Answer{Asked: SourceURL, Status: 302, Location: "https://user:pw@easylist.to/easylist/easyprivacy.txt"}).Next(); err == nil {
		t.Error("Answer.Next accepted redirect with userinfo")
	}
	if _, err := (Answer{Asked: SourceURL, Status: 200, ContentType: "text/plain-anything"}).Next(); err == nil {
		t.Error("Answer.Next accepted non-text/plain media type")
	}
	if next, err := (Answer{Asked: SourceURL, Status: 200, ContentType: "text/plain; charset=utf-8"}).Next(); err != nil || next != "" {
		t.Errorf("Answer.Next rejected valid text/plain; charset=utf-8: next=%q err=%v", next, err)
	}
}
