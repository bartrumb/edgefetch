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
		return answer(payload, func(in input) any { return hubrules.ReadAdminOp(in.Method, in.Path) })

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

	case "optional_text": // a field that must be text if it is there
		type input struct {
			Fields jsonFields `json:"fields"`
			Name   string     `json:"name"`
		}
		return answer(payload, func(in input) any {
			text, ok := hubrules.OptionalText(in.Fields, in.Name)
			return map[string]any{"text": text, "ok": ok}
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
			Change      hubrules.UserChange `json:"change"`
			User        *hubrules.User      `json:"user"`
			StoreReason string              `json:"storeReason"`
		}
		return answer(payload, func(in input) any {
			return map[string]any{"refusal": in.Change.Check(in.User, in.StoreReason)}
		})

	case "read_caller_key":
		type input struct {
			Fields jsonFields `json:"fields"`
			Rename bool       `json:"rename"`
			Live   int        `json:"live"`
		}
		return answer(payload, func(in input) any {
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
			return map[string]any{"request": request, "problem": problem}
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
