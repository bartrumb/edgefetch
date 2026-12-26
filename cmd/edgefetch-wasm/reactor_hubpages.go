package main

import (
	"encoding/json"

	"github.com/bartrumb/edgefetch/v2/internal/hubpages"
	"github.com/bartrumb/edgefetch/v2/internal/release"
)

// handleHubPagesRPC serves the pages of the Worker's hub and the decisions about its version and that of its nodes.
func handleHubPagesRPC(op string, payload json.RawMessage) (any, bool, error) {
	switch op {
	case "page_dashboard":
		p := hubpages.DashboardParams{Features: hubpages.WorkerFeatures()}
		return renderPage(payload, p, hubpages.Dashboard)
	case "page_login":
		return renderPage(payload, hubpages.LoginParams{}, hubpages.Login)
	case "page_sign_in_error":
		return renderPage(payload, hubpages.SignInErrorParams{}, hubpages.SignInError)
	case "page_consent":
		return renderPage(payload, hubpages.ConsentParams{}, hubpages.Consent)
	case "bot_document":
		var p hubpages.BotParams
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, true, err
		}
		return map[string]any{
			"document": hubpages.BotDocument(p),
			"html":     hubpages.BotPageHTML(p),
		}, true, nil
	case "release_check":
		var in release.CheckInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, true, err
		}
		return release.Check(in), true, nil
	}
	return nil, false, nil
}

func renderPage[P any](payload json.RawMessage, params P, render func(P) string) (any, bool, error) {
	if err := json.Unmarshal(payload, &params); err != nil {
		return nil, true, err
	}
	return map[string]string{"html": render(params)}, true, nil
}
