package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
)

type jsonFields = map[string]json.RawMessage

// handleAdminRPC serves the operations that read and check the requests of the dashboard.
func handleAdminRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "admin_operation": // what a request changes, if anything
		type input struct {
			Method string `json:"method"`
			Path   string `json:"path"`
		}
		return answer(payload, func(in input) any { return hubrules.ClassifyAdminRoute(in.Method, in.Path) })

	case "read_json_object": // the fields of a JSON body
		type input struct {
			Body    string `json:"body"`
			EmptyOK bool   `json:"emptyOk"`
		}
		return answer(payload, func(in input) any {
			fields, err := hubrules.ReadJSONObject(in.Body, in.EmptyOK)
			if err != nil {
				return map[string]any{"problem": hubrules.JSONProblem(err)}
			}
			return map[string]any{"value": fields}
		})

	case "read_user_change":
		type input struct {
			Settings    hubrules.Settings `json:"settings"`
			Op          hubrules.AdminOp  `json:"op"`
			Fields      jsonFields        `json:"fields"`
			QueryUserID string            `json:"queryUserId"`
			CallerID    string            `json:"callerId"`
		}
		return answer(payload, func(in input) any {
			change, refusal := in.Settings.ReadUserChange(in.Op, in.Fields, in.QueryUserID, in.CallerID)
			return map[string]any{"change": change, "refusal": refusal}
		})

	case "check_user_change":
		type input struct {
			Change          hubrules.UserChange `json:"change"`
			User            *hubrules.User      `json:"user"`
			StoreReason     string              `json:"storeReason"`
			Completed       bool                `json:"completed"`
			MutationAborted bool                `json:"mutationAborted"`
		}
		return answer(payload, func(in input) any {
			if in.Completed {
				return in.Change.Complete(in.User, in.MutationAborted)
			}
			return map[string]any{"refusal": in.Change.Check(in.User, in.StoreReason)}
		})

	case "read_caller_key":
		type input struct {
			Op     string                          `json:"op"`
			ID     string                          `json:"id"`
			Actor  string                          `json:"actor"`
			Keys   []hubrules.CallerKeySummaryInfo `json:"keys"`
			Fields jsonFields                      `json:"fields"`
			Rename bool                            `json:"rename"`
			Live   int                             `json:"live"`
		}
		return answer(payload, func(in input) any {
			if in.Op != "" {
				return hubrules.PlanCallerKeyChange(in.Op, in.ID, in.Actor, in.Keys, in.Fields)
			}
			key, refusal := hubrules.ReadCallerKey(in.Fields, in.Rename, in.Live)
			return map[string]any{"key": key, "refusal": refusal}
		})

	case "read_api_key_change":
		type input struct {
			Fields        jsonFields `json:"fields"`
			QueryProvider string     `json:"queryProvider"`
			Remove        bool       `json:"remove"`
		}
		return answer(payload, func(in input) any {
			provider, key, refusal := hubrules.ReadAPIKeyChange(in.Fields, in.QueryProvider, in.Remove)
			return map[string]any{"provider": provider, "apiKey": key, "refusal": refusal}
		})

	case "read_test_fetch":
		type input struct {
			Fields        jsonFields `json:"fields"`
			DefaultTarget string     `json:"defaultTarget"`
			Targets       []string   `json:"targets"`
		}
		return answer(payload, func(in input) any {
			request, problem := hubrules.ReadTestFetch(in.Fields, in.DefaultTarget, in.Targets)
			out := map[string]any{"request": request, "problem": problem}
			if problem == "" {
				out["callBody"] = hubrules.BuildTestFetchCall(request)
			}
			return out
		})

	case "admin_owner_login":
		type input struct {
			HasOwnerSecret bool   `json:"hasOwnerSecret"`
			BodyOK         bool   `json:"bodyOk"`
			FormBody       string `json:"formBody"`
			OwnerSecret    string `json:"ownerSecret"`
			ClientIP       string `json:"clientIp"`
		}
		return answer(payload, func(in input) any {
			return hubrules.CheckAdminOwnerLogin(in.HasOwnerSecret, in.BodyOK, in.FormBody, in.OwnerSecret, in.ClientIP)
		})

	case "admin_logout":
		type input struct {
			SignedIn    bool   `json:"signedIn"`
			BodyOK      bool   `json:"bodyOk"`
			FormBody    string `json:"formBody"`
			SessionCSRF string `json:"sessionCsrf"`
			CookieName  string `json:"cookieName"`
		}
		return answer(payload, func(in input) any {
			return hubrules.PlanAdminLogout(in.SignedIn, in.BodyOK, in.FormBody, in.SessionCSRF, in.CookieName)
		})

	case "read_affinity_clear":
		type input struct {
			Fields jsonFields `json:"fields"`
		}
		return answer(payload, func(in input) any {
			return hubrules.ReadAffinityClear(in.Fields)
		})

	case "read_telemetry_toggle":
		type input struct {
			Available bool       `json:"available"`
			Fields    jsonFields `json:"fields"`
		}
		return answer(payload, func(in input) any {
			return hubrules.ReadTelemetryToggle(in.Available, in.Fields)
		})

	case "tracker_refresh_outcome":
		type input struct {
			Available bool   `json:"available"`
			OK        bool   `json:"ok"`
			Updated   bool   `json:"updated"`
			Reason    string `json:"reason"`
		}
		return answer(payload, func(in input) any {
			return hubrules.TrackerRefreshOutcome(in.Available, in.OK, in.Updated, in.Reason)
		})

	case "read_grant_revoke":
		type input struct {
			Fields   jsonFields `json:"fields"`
			CallerID string     `json:"callerId"`
			Role     string     `json:"role"`
		}
		return answer(payload, func(in input) any {
			return hubrules.ReadGrantRevoke(in.Fields, in.CallerID, in.Role)
		})

	case "caller_body_too_large":
		type input struct {
			MaxBytes int `json:"maxBytes"`
		}
		return answer(payload, func(in input) any {
			return map[string]any{"message": hubrules.PayloadTooLargeMessage(in.MaxBytes)}
		})

	case "read_info_query":
		type input struct {
			Route   string `json:"route"`
			Role    string `json:"role"`
			HasMeta bool   `json:"hasMeta"`
			Days    any    `json:"days"`
			Limit   any    `json:"limit"`
		}
		return answer(payload, func(in input) any {
			return hubrules.ReadInfoQuery(in.Route, in.Role, in.HasMeta, in.Days, in.Limit)
		})

	case "hub_capabilities":
		return answer(payload, func(in hubrules.CapabilitiesInput) any {
			return hubrules.BuildCapabilities(in)
		})
	}
	return nil, false, nil
}

func handleAdminRawRPC(op string, meta json.RawMessage, text string) (any, bool, error) {
	if op != "preview_test_fetch" {
		return nil, false, nil
	}
	var in struct {
		Status int    `json:"status"`
		Via    string `json:"via"`
	}
	if err := json.Unmarshal(meta, &in); err != nil {
		return nil, true, err
	}
	return hubrules.FetchPreview(in.Status, in.Via, []byte(text)), true, nil
}
