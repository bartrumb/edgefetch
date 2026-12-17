package main

import "testing"

func TestJobsProbePolicyWasmOp(t *testing.T) {
	for _, tc := range []struct {
		call string
		key  string
		want bool
	}{
		{`{"op":"jobs_probe_policy","payload":{"kind":"retry_other_executor","status":422,"outcome":"error"}}`, "retry", false},
		{`{"op":"jobs_probe_policy","payload":{"kind":"retry_other_executor","status":404,"outcome":"not_found"}}`, "retry", false},
		{`{"op":"jobs_probe_policy","payload":{"kind":"retry_other_executor","status":429,"outcome":"rate_limited"}}`, "retry", true},
		{`{"op":"jobs_probe_policy","payload":{"kind":"retry_other_executor","status":503,"outcome":"error"}}`, "retry", true},
		{`{"op":"jobs_probe_policy","payload":{"kind":"retry_other_executor","status":0,"outcome":"error"}}`, "retry", true},
		{`{"op":"jobs_probe_policy","payload":{"kind":"workday_definitive_miss","specId":"workday-board","status":422,"contentType":"application/json","body":"{\"errorCode\":\"S17\",\"errorCaseId\":\"c\",\"httpStatus\":422}"}}`, "ok", true},
		{`{"op":"jobs_probe_policy","payload":{"kind":"workday_definitive_miss","specId":"workday-board","status":422,"contentType":"text/html","body":"<html>denied</html>"}}`, "ok", false},
	} {
		out := callSalaryEfCall(t, tc.call)
		if out[tc.key] != tc.want {
			t.Fatalf("%s: got %v, want %s=%v", tc.call, out, tc.key, tc.want)
		}
	}
}
