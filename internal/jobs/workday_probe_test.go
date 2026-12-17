package jobs

import (
	"strings"
	"testing"
)

func TestIsWorkdayDefinitiveMiss(t *testing.T) {
	const jsonCT = "application/json;charset=UTF-8"
	big := `{"errorCode":"S17","errorCaseId":"c1","httpStatus":422,"message":"` + strings.Repeat("x", 2100) + `"}`
	for _, tc := range []struct {
		name   string
		spec   string
		status int
		ct     string
		body   string
		want   bool
	}{
		// Unknown site on a synthetic tenant: the CXS jobs API answers 422.
		{"board 422 structured", "workday-board", 422, jsonCT, `{"errorCode":"S17","errorCaseId":"case-1","httpStatus":422,"message":"invalid site"}`, true},
		{"board 422 json without case id", "workday-board", 422, jsonCT, `{"errorCode":"HTTP_422","httpStatus":422,"message":"Unprocessable"}`, true},
		{"board 422 json minimal", "workday-board", 422, "", `{"httpStatus":422}`, true},
		{"board 422 empty body", "workday-board", 422, "", "", true},
		{"job 422 structured", "workday-job", 422, jsonCT, `{"errorCode":"S123","errorCaseId":"case-3","httpStatus":422}`, true},
		{"board 422 html waf page", "workday-board", 422, "text/html", `<html><title>Access denied</title></html>`, false},
		{"board 422 html body no ct", "workday-board", 422, "", `<html>blocked</html>`, false},
		{"board 422 json array", "workday-board", 422, jsonCT, `[1,2]`, false},
		{"board 422 json disagrees on status", "workday-board", 422, jsonCT, `{"httpStatus":403,"errorCode":"S22"}`, false},
		{"board 422 oversized", "workday-board", 422, jsonCT, big, false},
		{"board 500 structured", "workday-board", 500, jsonCT, `{"errorCode":"S1","errorCaseId":"c","httpStatus":500}`, true},
		{"board 500 internal server error", "workday-board", 500, jsonCT, `{"errorCode":"INTERNAL_SERVER_ERROR","message":"site not found"}`, true},
		{"board 500 generic json", "workday-board", 500, jsonCT, `{"error":"boom"}`, false},
		{"board 500 empty", "workday-board", 500, "", "", false},
		{"job 403 S22", "workday-job", 403, jsonCT, `{"errorCode":"S22","errorCaseId":"c","httpStatus":403,"message":"permission denied"}`, true},
		{"board 403 S22", "workday-board", 403, jsonCT, `{"errorCode":"S22","errorCaseId":"c","httpStatus":403}`, false},
		{"job 403 no case id", "workday-job", 403, jsonCT, `{"errorCode":"S22","httpStatus":403}`, false},
		{"board 429", "workday-board", 429, jsonCT, `{"httpStatus":429}`, false},
		{"board 200", "workday-board", 200, jsonCT, `{"total":0,"jobPostings":[]}`, false},
		{"other adapter", "greenhouse-board", 422, jsonCT, `{"httpStatus":422}`, false},
	} {
		if got := IsWorkdayDefinitiveMiss(tc.spec, tc.status, tc.ct, tc.body); got != tc.want {
			t.Errorf("%s: IsWorkdayDefinitiveMiss(%q, %d) = %v, want %v", tc.name, tc.spec, tc.status, got, tc.want)
		}
	}
}
