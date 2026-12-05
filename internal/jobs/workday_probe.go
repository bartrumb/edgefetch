package jobs

import (
	"encoding/json"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/classify"
)

// maxWorkdayErrorBodyBytes bounds the Workday CXS error envelope we are willing to parse. Real envelopes are a few
// hundred bytes; anything larger is not one.
const maxWorkdayErrorBodyBytes = 2048

var reWorkdayCxsErrorCode = newLazyRegexp(`^S\d{1,4}$`)

// IsWorkdayDefinitiveMiss reports whether a Workday CXS API answer for a `workday-board` / `workday-job` pre-fetch spec
// is a definitive "this tenant/site (or posting) does not exist" answer. The jobs tool guesses Workday site names
// (`External`, `<TENANT>ExternalCareerSite`, ...) and Workday answers an unknown site deterministically, so the hub
// treats a true result as `not_found`: no HTML fallback fetch, no retry on another executor, no error span.
//
// Accepted shapes (a WAF challenge page must never match, so every case requires a JSON object or an empty body that
// classify.ClassifyWAF does not flag):
//   - 422 (board or job): an empty body, or a JSON object whose `httpStatus`, when present, is 422. Workday answers a
//     CXS jobs search for an unknown site with 422; a 422 to the same request is the same on every executor.
//   - 500 (board or job): the structured envelope only, `{"errorCode":"S<n>","errorCaseId":"...","httpStatus":500}`
//     or `{"errorCode":"INTERNAL_SERVER_ERROR","message":"..."}`; a bare 500 may be a real outage.
//   - 403 (job only): the closed/unpublished requisition envelope `{"errorCode":"S22","errorCaseId":"...",
//     "httpStatus":403}`; any other 403 may be a WAF block and is left alone.
//
// 404/410 are handled generically by callers and are not repeated here.
func IsWorkdayDefinitiveMiss(specID string, status int, contentType, body string) bool {
	if specID != "workday-board" && specID != "workday-job" {
		return false
	}
	if status != 403 && status != 422 && status != 500 {
		return false
	}
	if len(body) > maxWorkdayErrorBodyBytes {
		return false
	}
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if ct != "" && !strings.Contains(ct, "json") {
		return false
	}
	var header map[string][]string
	if ct != "" {
		header = map[string][]string{"Content-Type": {contentType}}
	}
	if classify.ClassifyWAF(status, header, []byte(body)) != nil {
		return false
	}
	trimmed := strings.TrimSpace(body)
	if trimmed == "" {
		return status == 422
	}
	if !strings.HasPrefix(trimmed, "{") {
		return false
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(trimmed), &env); err != nil || env == nil {
		return false
	}
	errorCode, _ := env["errorCode"].(string)
	caseID, _ := env["errorCaseId"].(string)
	httpStatus, hasHTTPStatus := env["httpStatus"].(float64)
	isCxsCode := reWorkdayCxsErrorCode.MatchString(errorCode)

	switch status {
	case 422:
		_, rawHasStatus := env["httpStatus"]
		if rawHasStatus && (!hasHTTPStatus || httpStatus != 422) {
			return false
		}
		return true
	case 500:
		if caseID != "" && isCxsCode && hasHTTPStatus && httpStatus == 500 {
			return true
		}
		msg, _ := env["message"].(string)
		return errorCode == "INTERNAL_SERVER_ERROR" && msg != ""
	case 403:
		return specID == "workday-job" && caseID != "" && errorCode == "S22" && hasHTTPStatus && httpStatus == 403
	}
	return false
}
