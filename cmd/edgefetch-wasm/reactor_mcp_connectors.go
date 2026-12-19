package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/mcpfed"
)

// handleMcpConnectorRPC serves the connectors that members add on the admin page.
func handleMcpConnectorRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "mcp_connector_form":
		var p struct {
			Form     json.RawMessage `json:"form"`
			SelfHost string          `json:"selfHost"`
			// ToTest reads the server only: a connector can be tested before it has a name.
			ToTest bool `json:"toTest"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		var connector any
		var refusal *mcpfed.FormRefusal
		if p.ToTest {
			connector, refusal = mcpfed.ReadConnectorServer(p.Form, p.SelfHost)
		} else {
			connector, refusal = mcpfed.ReadConnector(p.Form, p.SelfHost)
		}
		return map[string]any{"connector": connector, "refusal": refusal}, true, nil

	case "mcp_connector_row":
		var p struct {
			// Connector is the one to store, or nil to note a test of the existing one.
			Connector *mcpfed.Connector          `json:"connector"`
			ID        string                     `json:"id"`
			UserID    string                     `json:"userId"`
			Existing  *mcpfed.StoredMCPServerRow `json:"existing"`
			Sealed    *mcpfed.SealVaultResult    `json:"sealed"`
			Test      *mcpfed.ConnectorTest      `json:"test"`
			NowMs     int64                      `json:"nowMs"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		var row mcpfed.StoredMCPServerRow
		if p.Connector != nil {
			row = p.Connector.Row(p.ID, p.UserID, p.Existing, p.NowMs)
		} else if p.Existing != nil {
			row = *p.Existing
		}
		if p.Sealed != nil {
			row.EncryptedCredentials, row.SecretVersion = &p.Sealed.Ciphertext, &p.Sealed.SecretVersion
		}
		if p.Test != nil {
			row.RecordTest(*p.Test, p.NowMs)
		}
		return map[string]any{"row": row, "server": mcpfed.ToPublicMCPServerSummary(row)}, true, nil
	}
	return nil, false, nil
}
