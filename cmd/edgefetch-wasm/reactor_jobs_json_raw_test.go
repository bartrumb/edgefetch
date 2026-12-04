package main

import (
	"encoding/json"
	"testing"

	"github.com/bartrumb/edgefetch/v2/internal/jobs"
)

func TestJobsFilterJSONRecordsRawWasmOp(t *testing.T) {
	body := `[{"id":"1","title":"Engineer"},{"id":"2","title":"Analyst"}]`
	out, handled, err := handlePhase2JobsRawRPC("jobs_filter_json_records_raw", json.RawMessage(`{"jsonFilter":"id=2"}`), body)
	if err != nil || !handled {
		t.Fatalf("handled=%v err=%v", handled, err)
	}
	res, _ := out.(map[string]any)["result"].(*jobs.JSONRecordsRawResult)
	if res == nil || res.JSON != `[{"id":"2","title":"Analyst"}]` || res.MatchedRecords != 1 || !res.FilterApplied {
		t.Fatalf("result %+v", res)
	}
}
