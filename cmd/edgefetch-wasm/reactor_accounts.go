package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/hubrules"
)

// handleAccountRPC serves the operations that change stored users.
func handleAccountRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "write_user": // what a change makes of a stored user
		type input struct {
			Change  hubrules.UserWrite `json:"change"`
			Stored  *hubrules.User     `json:"stored"`
			Holders []hubrules.User    `json:"holders"`
		}
		return answer(payload, func(in input) any { return in.Change.Apply(in.Stored, in.Holders) })
	}
	return nil, false, nil
}
