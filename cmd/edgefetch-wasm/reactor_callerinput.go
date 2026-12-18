package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/callerinput"
)

func handleCallerInputRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "caller_private": // is the answer for this caller alone?
		var p struct {
			Payload map[string]any `json:"payload"`
			UserID  string         `json:"userId"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{
			"private": callerinput.IsPrivate(p.Payload, p.UserID),
			"headers": len(callerinput.Headers(p.Payload["headers"])) > 0,
		}, true, nil

	case "caller_cookies": // the refusal of a request with session cookies
		var p struct {
			Payload      map[string]any `json:"payload"`
			CookieHeader bool           `json:"cookieHeader"`
			Private      bool           `json:"private"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		if !p.CookieHeader && !callerinput.HasCookies(p.Payload) {
			return map[string]any{"refusal": nil}, true, nil
		}
		return map[string]any{"refusal": callerinput.CookiesRefused(p.Private)}, true, nil
	}
	return nil, false, nil
}
