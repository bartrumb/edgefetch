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
			Form           json.RawMessage `json:"form"`
			SelfHost       string          `json:"selfHost"`
			ToTest         bool            `json:"toTest"`
			VaultMasterKey *string         `json:"vaultMasterKey"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		if p.ToTest {
			connector, refusal := mcpfed.ReadConnectorServer(p.Form, p.SelfHost)
			return map[string]any{"connector": connector, "refusal": refusal}, true, nil
		}
		connector, shouldVerify, requireVerify, refusal := mcpfed.ReadConnectorConnectForm(p.Form, p.SelfHost, p.VaultMasterKey)
		return map[string]any{
			"connector":     connector,
			"shouldVerify":  shouldVerify,
			"requireVerify": requireVerify,
			"refusal":       refusal,
		}, true, nil

	case "mcp_connector_row":
		var p struct {
			// Connector is the one to store, or nil to note a test of the existing one.
			Connector     *mcpfed.Connector          `json:"connector"`
			ID            string                     `json:"id"`
			UserID        string                     `json:"userId"`
			Existing      *mcpfed.StoredMCPServerRow `json:"existing"`
			Sealed        *mcpfed.SealVaultResult    `json:"sealed"`
			Test          *mcpfed.ConnectorTest      `json:"test"`
			RequireVerify bool                       `json:"requireVerify"`
			NowMs         int64                      `json:"nowMs"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		if p.RequireVerify && p.Test != nil && !p.Test.OK {
			status := p.Test.Status
			if status == 0 {
				status = 502
			}
			return map[string]any{
				"refusal": map[string]any{
					"ok":      false,
					"status":  status,
					"error":   p.Test.Error,
					"message": p.Test.Message,
				},
			}, true, nil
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

	case "mcp_connector_probe":
		var p struct {
			Form     json.RawMessage `json:"form"`
			SelfHost string          `json:"selfHost"`
			Probe    json.RawMessage `json:"probe"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		if len(p.Probe) > 0 && string(p.Probe) != "null" {
			status, body := mcpfed.FormatConnectorProbeReply(p.Probe)
			return map[string]any{"status": status, "body": body}, true, nil
		}
		remoteURL, confirmedAuthOrigin, refusal := mcpfed.ReadConnectorProbeForm(p.Form, p.SelfHost)
		return map[string]any{"remoteUrl": remoteURL, "confirmedAuthOrigin": confirmedAuthOrigin, "refusal": refusal}, true, nil

	case "mcp_connector_disconnect":
		var p struct {
			Form json.RawMessage `json:"form"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		slug, refusal := mcpfed.ReadConnectorDisconnect(p.Form)
		return map[string]any{"slug": slug, "refusal": refusal}, true, nil

	case "mcp_connector_test":
		var p struct {
			Mode         string                     `json:"mode"`
			Form         json.RawMessage            `json:"form"`
			SelfHost     string                     `json:"selfHost"`
			Server       *mcpfed.StoredMCPServerRow `json:"server"`
			Sent         mcpfed.ServerIdentity      `json:"sent"`
			Slug         string                     `json:"slug"`
			RemoteOrigin string                     `json:"remoteOrigin"`
			Test         *mcpfed.ConnectorTest      `json:"test"`
		}
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		if p.Mode == "retest" {
			return map[string]any{"refusal": mcpfed.CheckStoredConnectorRetest(p.Server, p.Sent)}, true, nil
		}
		if p.Mode == "reply" && p.Test != nil {
			status, body := mcpfed.FormatConnectorTestReply(p.Slug, p.RemoteOrigin, *p.Test)
			return map[string]any{"status": status, "body": body}, true, nil
		}
		savedRef, sent, server, refusal := mcpfed.ReadConnectorTestRequest(p.Form, p.SelfHost)
		return map[string]any{"savedRef": savedRef, "sent": sent, "server": server, "refusal": refusal}, true, nil
	}
	return nil, false, nil
}
