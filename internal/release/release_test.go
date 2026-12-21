package release

import (
	"reflect"
	"testing"
)

func TestCompare(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"v2.7.0", "2.7.0", 0},
		{"2.10.0", "2.9.9", 1},
		{"2.7.4", "2.7.4-rc.10", 1},
		{"2.7.4-rc.10", "2.7.4-rc.9", 1},
		{"2.7.4-rc.2", "2.7.4-rc.10", -1},
		{"2.7.4-1", "2.7.4-beta", -1},
		{"2.7.4-rc", "2.7.4-rc.1", -1},
		{"2.7.4-rc.99999999999999999999999", "2.7.4-rc.100000000000000000000000", -1},
		{"2.7.4+build.5", "2.7.4", 0},
		{"4294967296.0.0", "4294967295.0.0", 1},
	} {
		if got, err := Compare(tc.a, tc.b); err != nil || got != tc.want {
			t.Errorf("Compare(%q, %q) = %d, %v; want %d", tc.a, tc.b, got, err, tc.want)
		}
		if got, err := Compare(tc.b, tc.a); err != nil || got != -tc.want {
			t.Errorf("Compare(%q, %q) = %d, %v; want %d", tc.b, tc.a, got, err, -tc.want)
		}
	}
	for _, bad := range []string{"", "dev", "1-beta", "1.2", "1.2.3+", "1.2.3+a..b", "1.2.3 4", "99999999999999999999.0.0"} {
		if _, err := Compare(bad, "1.0.0"); err == nil {
			t.Errorf("Compare accepted %q", bad)
		}
		if Newer(bad, "1.0.0") || Newer("1.0.0", bad) || AtLeast(bad, "0.0.1") {
			t.Errorf("%q must be neither newer nor older", bad)
		}
	}
	if !AtLeast("v2.9.4", "2.9.4") || AtLeast("2.9.4-rc.1", "2.9.4") {
		t.Error("AtLeast")
	}
}

const now = int64(1_700_000_000_000)

func reply(s string) *string { return &s }

func TestCheckAsksThenKeepsTheAnswer(t *testing.T) {
	in := CheckInput{CurrentVersion: "2.7.0", Now: now}
	first := Check(in)
	if first.FetchURL != "https://api.github.com/repos/bartrumb/edgefetch/releases/latest" || first.UserAgent != "EdgeFetch-Hub/2.7.0" {
		t.Fatalf("first call: %+v", first)
	}
	in.Reply = reply(`{"tag_name":"v2.7.0","html_url":"https://github.com/bartrumb/edgefetch/releases/tag/v2.7.0","draft":false}`)
	answered := Check(in)
	want := Status{
		Enabled: true, PillStatus: "up_to_date", PillLabel: "Up to date (v2.7.0)", CurrentVersion: "v2.7.0", LatestVersion: "v2.7.0",
		LatestTag: "v2.7.0", ReleaseURL: "https://github.com/bartrumb/edgefetch/releases/tag/v2.7.0", OutdatedAgents: []Node{},
		CheckedAt: now, SigningKeySPKIB64: SigningKeySPKI,
	}
	if !reflect.DeepEqual(answered.Status, want) {
		t.Fatalf("status = %+v", answered.Status)
	}

	in.Reply, in.Latest, in.Now = nil, answered.Latest, now+59*60_000
	in.Nodes = []Node{{"current", "2.7.0"}, {"old", "2.6.3"}, {"silent", ""}, {"unreadable", "1-beta"}, {"candidate", "2.7.0-rc.1"}}
	kept := Check(in)
	if kept.FetchURL != "" || kept.Status.PillLabel != "Update available (v2.7.0)" || kept.Status.HubUpdateAvailable {
		t.Fatalf("kept = %+v", kept)
	}
	if want := []Node{{"old", "v2.6.3"}, {"silent", "legacy"}, {"candidate", "v2.7.0-rc.1"}}; !reflect.DeepEqual(kept.Status.OutdatedAgents, want) {
		t.Fatalf("outdated = %+v", kept.Status.OutdatedAgents)
	}
	if in.Now = answered.ValidUntil; Check(in).FetchURL == "" {
		t.Fatal("an answer is kept for one hour only")
	}
}

func TestCheckHubVersion(t *testing.T) {
	latest := &Latest{Tag: "v2.7.0", CheckedAt: now}
	if s := Check(CheckInput{CurrentVersion: "v2.6.3", Latest: latest, Now: now}).Status; !s.HubUpdateAvailable || s.PillStatus != "update_available" {
		t.Fatalf("older hub: %+v", s)
	}
	if s := Check(CheckInput{CurrentVersion: "dev", Latest: latest, Now: now}).Status; s.HubUpdateAvailable || s.PillLabel != "Up to date (dev)" {
		t.Fatalf("a development build has no update: %+v", s)
	}
}

func TestCheckDisabled(t *testing.T) {
	for _, in := range []CheckInput{{Disable: "1"}, {Disable: " Yes "}, {Disable: "on"}, {DoNotTrack: "1"}} {
		in.CurrentVersion = "2.7.0"
		if out := Check(in); out.FetchURL != "" || out.Status.Enabled || out.Status.PillStatus != "disabled" || out.Status.PillLabel != "v2.7.0" {
			t.Errorf("%+v: %+v", in, out)
		}
	}
	if Check(CheckInput{Disable: "0", DoNotTrack: "off"}).FetchURL == "" {
		t.Error("an explicit no keeps the check on")
	}
}

func TestCheckFailedLookUp(t *testing.T) {
	for _, body := range []string{"", "not json", `{"tag_name":"v2.7.0","draft":true}`, `{"tag_name":"nightly"}`, `{"tag_name":5}`, `[]`} {
		out := Check(CheckInput{CurrentVersion: "2.7.0", Reply: reply(body), Now: now})
		if out.Status.PillStatus != "unknown" || out.Status.PillLabel != "v2.7.0" || out.ValidUntil != now+5*60_000 {
			t.Errorf("%q: %+v", body, out)
		}
		if again := Check(CheckInput{CurrentVersion: "2.7.0", Latest: out.Latest, Now: now + 60_000}); again.FetchURL != "" {
			t.Errorf("%q: asked again at once", body)
		}
	}
}

func TestReleasePage(t *testing.T) {
	const own = "https://github.com/bartrumb/edgefetch/releases/tag/v1.0.0"
	for raw, want := range map[string]string{
		"https://github.com/bartrumb/edgefetch/releases/tag/v1.0.0-notes": "https://github.com/bartrumb/edgefetch/releases/tag/v1.0.0-notes",
		"": own,
		"https://evil.example/bartrumb/edgefetch/releases/x":              own,
		"https://github.com@evil.example/bartrumb/edgefetch/releases/x":   own,
		"http://github.com/bartrumb/edgefetch/releases/x":                 own,
		"https://github.com/bartrumb/edgefetch/releases/../../../evil/x":  own,
		"https://github.com/bartrumb/edgefetch/releases/%2e%2e/%2e%2e/x":  own,
		`https://github.com/bartrumb/edgefetch/releases/..\..\evil`:       own,
		"javascript:alert(1)//github.com/bartrumb/edgefetch/releases/tag": own,
	} {
		if got := releasePage(raw, "v1.0.0"); got != want {
			t.Errorf("releasePage(%q) = %q", raw, got)
		}
	}
}
