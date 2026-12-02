package main

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestReactorFleetPlanOp(t *testing.T) {
	payload, err := json.Marshal(map[string]any{
		"candidates": []map[string]any{
			{"siteId": "site-arm64", "publicIp": "70.131.10.132", "lastJobAt": 200, "connectedAt": 10},
			{"siteId": "site-win-vm", "publicIp": "174.86.20.64", "lastJobAt": 300, "connectedAt": 20},
			{"siteId": "site-x86", "publicIp": "70.131.10.25", "lastJobAt": 100, "connectedAt": 30},
		},
		"statsList": []map[string]any{
			{"siteId": "site-x86", "lastJobAt": 100, "jobsOk": 2, "jobsErr": 0},
			{"siteId": "site-x86", "lastJobAt": 450, "jobsOk": 5, "jobsErr": 1},
		},
		"now":       450,
		"lastStamp": 450,
		"shardHint": "crates.io",
		"shards":    []string{"s1", "s2", "s3"},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, handled, rErr := handleHubPolicyRPC("fleet_plan", payload)
	if !handled || rErr != nil {
		t.Fatalf("fleet_plan failed: handled=%v err=%v", handled, rErr)
	}
	raw, _ := json.Marshal(res)
	var out struct {
		Order       []string `json:"order"`
		NextStamp   int64    `json:"nextStamp"`
		ShardOrder  []string `json:"shardOrder"`
		FoldedStats struct {
			SiteID    string `json:"siteId"`
			LastJobAt int64  `json:"lastJobAt"`
			JobsOK    int64  `json:"jobsOk"`
			JobsErr   int64  `json:"jobsErr"`
		} `json:"foldedStats"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(out.Order, []string{"site-x86", "site-arm64", "site-win-vm"}) {
		t.Fatalf("unexpected order: %v", out.Order)
	}
	if out.NextStamp != 451 || out.FoldedStats.JobsOK != 5 || out.FoldedStats.JobsErr != 1 {
		t.Fatalf("unexpected folded stats / nextStamp: %+v", out)
	}
	if len(out.ShardOrder) != 3 {
		t.Fatalf("unexpected shardOrder: %v", out.ShardOrder)
	}
}
