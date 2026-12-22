package hostgaps

import "testing"

func TestAskedMemberEmptyReply(t *testing.T) {
	nowMs := int64(1_700_000_000_000)
	asked := Read("14", "10", "true", nowMs)

	reply := asked.MemberEmptyReply(true)
	if reply["ok"] != true {
		t.Fatalf("ok = %v, want true", reply["ok"])
	}
	if reply["configured"] != true {
		t.Fatalf("configured = %v, want true", reply["configured"])
	}
	if reply["windowDays"] != 14 {
		t.Fatalf("windowDays = %v, want 14", reply["windowDays"])
	}
	if reply["sinceMs"] != asked.SinceMs {
		t.Fatalf("sinceMs = %v, want %d", reply["sinceMs"], asked.SinceMs)
	}
	hosts, ok := reply["hosts"].([]Gap)
	if !ok || len(hosts) != 0 {
		t.Fatalf("hosts = %#v, want empty []Gap", reply["hosts"])
	}

	unconfigured := asked.MemberEmptyReply(false)
	if unconfigured["configured"] != false {
		t.Fatalf("configured = %v, want false", unconfigured["configured"])
	}
}
