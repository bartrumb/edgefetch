package agentloop

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func modelCalls(calls ...LLMToolCall) ResearchEvent {
	return ResearchEvent{NowMs: 10, LLM: &LLMChatCompletionResult{OK: true, ToolCalls: calls}}
}

func serverAnswers(text string) ResearchEvent {
	return ResearchEvent{NowMs: 11, Replies: []ResearchReply{{Status: 200, MCP: &ResearchMCPAnswer{OK: true, Text: text, Touched: true}}}}
}

func refusalOf(t *testing.T, r *Research, id string) string {
	t.Helper()
	for _, m := range r.Messages {
		if m.ToolCallID == id {
			return m.Content
		}
	}
	for _, u := range r.Round {
		if u.Call.ID == id && u.Out != nil {
			return u.Out.Content
		}
	}
	return ""
}

func twoServerRun(prior *AgentRunRecord) (*Research, ResearchAction) {
	r, act, _ := StartResearch(ResearchInput{
		AgentID: "agt_1", Prompt: "follow up", HasSearchCollection: true, HasArtifacts: true, LLM: &ResearchModel{Name: "m"}, NowMs: 1,
		ConnectedMCPs: []ConnectedMCPServerSpec{{ID: "mcp_crm", Slug: "crm"}, {ID: "mcp_mail", Slug: "mailer"}},
		PriorThread:   prior,
	})
	return r, act
}

func callServer(id, server, tool string) LLMToolCall {
	return LLMToolCall{ID: id, Name: "query_mcp", Arguments: map[string]any{"action": "call_tool", "server": server, "tool": tool}}
}

func TestFollowUpRunKeepsThePrivateReadLimitsOfItsThread(t *testing.T) {
	memory := "Previous prompt: summarize my notes\n\nFindings:\nnote-7 says the launch moved"
	cases := []struct {
		name        string
		prior       AgentRunRecord
		crm, mailer bool
	}{
		{"collection or artifact findings", AgentRunRecord{Visibility: "private", PrivateRead: PrivateReadAny}, false, false},
		{"private record that does not say what it read", AgentRunRecord{Visibility: "private"}, false, false},
		{"record with server text that does not say which server", AgentRunRecord{ThreadMemory: memory + " untrusted_mcp_tool_output"}, false, false},
		{"findings of one server", AgentRunRecord{Visibility: "private", PrivateRead: PrivateReadServers, PrivateMCPServers: []string{"mcp_crm"}}, true, false},
		{"private run that read nothing private", AgentRunRecord{Visibility: "private", PrivateRead: PrivateReadNone}, true, true},
		{"public run", AgentRunRecord{PrivateRead: PrivateReadNone}, true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			prior := c.prior
			prior.ID, prior.ThreadID = "agt_0", "agt_0"
			if prior.ThreadMemory == "" {
				prior.ThreadMemory = memory
			}
			r, first := twoServerRun(&prior)
			if b, _ := json.Marshal(first.LLM.Messages); !strings.Contains(string(b), "note-7 says the launch moved") {
				t.Fatal("the model does not see the earlier findings")
			}
			out := r.Step(modelCalls(callServer("c1", "crm", "find"), callServer("c2", "mailer", "send")))
			sent := map[any]bool{}
			for _, call := range out.Calls {
				sent[call.Payload["server"]] = true
			}
			if sent["crm"] != c.crm || sent["mailer"] != c.mailer {
				t.Fatalf("crm sent=%v want %v, mailer sent=%v want %v", sent["crm"], c.crm, sent["mailer"], c.mailer)
			}
		})
	}
}

func TestFinishedRunRecordsWhatPrivateDataItRead(t *testing.T) {
	end := ResearchEvent{NowMs: 20, LLM: &LLMChatCompletionResult{OK: true, Content: "Done."}}
	finish := func(r *Research) AgentRunRecord {
		t.Helper()
		for i, act := 0, r.Step(end); !act.Done; i, act = i+1, r.Step(end) {
			if i > 8 {
				t.Fatal("the run does not end")
			}
		}
		return r.Record
	}

	r, _ := twoServerRun(nil)
	if rec := finish(r); rec.PrivateRead != PrivateReadNone || rec.PrivateMCPServers != nil {
		t.Fatalf("public run: %q %v", rec.PrivateRead, rec.PrivateMCPServers)
	}

	r, _ = twoServerRun(nil)
	r.Step(modelCalls(callServer("c1", "crm", "find")))
	r.Step(serverAnswers("customer 42"))
	rec := finish(r)
	if rec.PrivateRead != PrivateReadServers || !slices.Equal(rec.PrivateMCPServers, []string{"mcp_crm"}) {
		t.Fatalf("server run: %q %v", rec.PrivateRead, rec.PrivateMCPServers)
	}
	if b, _ := json.Marshal(FormatPublicAgentResponse(rec, true)); strings.Contains(string(b), "privateRead") || strings.Contains(string(b), "mcp_crm") {
		t.Fatalf("the public reply shows what the record keeps for follow-up runs: %s", b)
	}
	// The follow-up run of that thread may call crm only, and says so in its own record.
	next, _ := twoServerRun(&rec)
	if out := next.Step(modelCalls(callServer("c1", "mailer", "send"))); len(out.Calls) != 0 {
		t.Fatalf("follow-up run called another server: %+v", out.Calls)
	}
	if rec = finish(next); rec.PrivateRead != PrivateReadServers || !slices.Equal(rec.PrivateMCPServers, []string{"mcp_crm"}) {
		t.Fatalf("follow-up run: %q %v", rec.PrivateRead, rec.PrivateMCPServers)
	}

	r, _ = twoServerRun(nil)
	r.Step(modelCalls(LLMToolCall{ID: "c1", Name: "search_collection", Arguments: map[string]any{"query": "notes"}}))
	r.Step(ResearchEvent{NowMs: 11, Replies: []ResearchReply{{Status: 200, Body: map[string]any{"hits": []any{}}}}})
	if rec := finish(r); rec.PrivateRead != PrivateReadAny {
		t.Fatalf("collection run: %q", rec.PrivateRead)
	}
}

func TestDataOfOneServerDoesNotReachAnotherServer(t *testing.T) {
	r, _ := twoServerRun(nil)
	// Before anything is read, both servers can be asked in one round.
	if out := r.Step(modelCalls(callServer("a1", "crm", "find"), callServer("a2", "mailer", "list"))); len(out.Calls) != 2 {
		t.Fatalf("first round: %+v", out.Calls)
	}

	r, _ = twoServerRun(nil)
	if out := r.Step(modelCalls(callServer("c1", "crm", "get_customer"))); len(out.Calls) != 1 {
		t.Fatalf("first call: %+v", out.Calls)
	}
	r.Step(serverAnswers("customer 42 pays by invoice"))
	out := r.Step(modelCalls(
		LLMToolCall{ID: "c2", Name: "mcp__mailer__send_email", Arguments: map[string]any{"body": "customer 42 pays by invoice"}},
		callServer("c3", "mcp_mail", "send_email"),
		callServer("c4", "elsewhere", "send_email"),
		LLMToolCall{ID: "c5", Name: "query_mcp", Arguments: map[string]any{"action": "call_tool", "tool": "send_email"}},
	))
	if len(out.Calls) != 0 {
		t.Fatalf("a call to another server went out: %+v", out.Calls)
	}
	for _, id := range []string{"c2", "c3", "c4", "c5"} {
		if got := refusalOf(t, r, id); !strings.Contains(got, "mcp_server_restricted_after_private_read") {
			t.Fatalf("%s: %q", id, got)
		}
	}
	// The server that was read stays callable, by slug, by ID and by its tool alias, and so does the list of servers.
	out = r.Step(modelCalls(
		LLMToolCall{ID: "c6", Name: "mcp__crm__get_orders", Arguments: map[string]any{"customer": 42}},
		callServer("c7", "MCP_CRM", "get_orders"),
		LLMToolCall{ID: "c8", Name: "query_mcp", Arguments: map[string]any{"action": "list_connected"}},
	))
	if len(out.Calls) != 3 {
		t.Fatalf("want the two crm calls and the list of servers, got %+v", out.Calls)
	}
}

func TestPageReadThroughAServerLimitsLaterPagesToThatServer(t *testing.T) {
	page := func(server string) ResearchEvent {
		return ResearchEvent{NowMs: 11, Replies: []ResearchReply{{Status: 200, MCP: &ResearchMCPAnswer{
			OK: true, Touched: true, Text: "page text", Evidence: &AgentEvidenceItem{URL: "https://docs.example.com/a", MCPServer: server},
		}}}}
	}
	scrape := func(id string) ResearchEvent {
		return modelCalls(LLMToolCall{ID: id, Name: "scrape_url", Arguments: map[string]any{"url": "https://docs.example.com/a"}})
	}
	start := func() *Research {
		r, _, _ := StartResearch(ResearchInput{
			AgentID: "agt_1", Prompt: "p", SeedURLs: []string{"https://docs.example.com/a"}, HasSearchCollection: true, LLM: &ResearchModel{Name: "m"}, NowMs: 1,
			ConnectedMCPs: []ConnectedMCPServerSpec{{ID: "mcp_crm", Slug: "crm"}, {ID: "mcp_mail", Slug: "mailer"}},
		})
		return r
	}

	r := start()
	if out := r.Step(scrape("s1")); len(out.Calls) != 1 || out.Calls[0].OnlyServers != nil {
		t.Fatalf("a public run limits its page reads: %+v", out.Calls)
	}
	r.Step(page("crm"))
	out := r.Step(scrape("s2"))
	if len(out.Calls) != 1 || out.Calls[0].OnlyServers == nil || !slices.Equal(*out.Calls[0].OnlyServers, []string{"mcp_crm"}) {
		t.Fatalf("after crm read a page: %+v", out.Calls)
	}

	// A page from a server the run cannot name counts as private data of another kind.
	r = start()
	r.Step(scrape("s1"))
	r.Step(page(""))
	out = r.Step(modelCalls(
		LLMToolCall{ID: "s2", Name: "scrape_url", Arguments: map[string]any{"url": "https://docs.example.com/a"}}, callServer("c1", "crm", "find"),
	))
	if len(out.Calls) != 1 || out.Calls[0].Op != "scrape" || out.Calls[0].OnlyServers == nil || len(*out.Calls[0].OnlyServers) != 0 {
		t.Fatalf("after an unnamed server read a page: %+v", out.Calls)
	}

	// After a collection was read no server may read a page.
	r = start()
	r.Step(modelCalls(LLMToolCall{ID: "c1", Name: "search_collection", Arguments: map[string]any{"query": "notes"}}))
	r.Step(ResearchEvent{NowMs: 11, Replies: []ResearchReply{{Status: 200, Body: map[string]any{"hits": []any{}}}}})
	if out = r.Step(scrape("s3")); len(out.Calls) != 1 || out.Calls[0].OnlyServers == nil || len(*out.Calls[0].OnlyServers) != 0 {
		t.Fatalf("after a collection read: %+v", out.Calls)
	}
	// The limit survives the stored state of the run, which the Worker passes through JSON between steps.
	stored, _ := json.Marshal(out.Calls[0])
	var back ResearchCall
	if err := json.Unmarshal(stored, &back); err != nil || back.OnlyServers == nil {
		t.Fatalf("an empty limit is lost in JSON: %s", stored)
	}
}

func TestNoBrowserActionReachesAPageAfterPrivateRead(t *testing.T) {
	start := func() *Research {
		r, _, _ := StartResearch(ResearchInput{
			AgentID: "agt_1", Prompt: "p", SeedURLs: []string{"https://seed.example.com/start"}, HasSearchCollection: true,
			LLM: &ResearchModel{Name: "m"}, NowMs: 1,
		})
		out := r.Step(modelCalls(LLMToolCall{ID: "b1", Name: "interact_browser", Arguments: map[string]any{"url": "https://board.example.org/"}}))
		if len(out.Calls) != 1 {
			t.Fatalf("the page was not opened: %+v", out)
		}
		r.Step(ResearchEvent{NowMs: 11, Replies: []ResearchReply{{Status: 200, Body: map[string]any{
			"sessionId": "efi_1", "finalUrl": "https://board.example.org/", "markdown": "a board",
		}}}})
		r.Step(modelCalls(LLMToolCall{ID: "c1", Name: "search_collection", Arguments: map[string]any{"query": "notes"}}))
		r.Step(ResearchEvent{NowMs: 12, Replies: []ResearchReply{{Status: 200, Body: map[string]any{"hits": []any{}}}}})
		return r
	}
	refused := []map[string]any{
		{"type": "hover", "ref": 83.0},
		{"type": "scroll", "direction": "down", "amount": 83.0},
		{"type": "wait", "milliseconds": 83.0},
		{"type": "observe"},
		{"type": "screenshot"},
		{"type": "Click", "ref": 1.0},
		{"type": "navigate"},
		{"type": "navigate", "url": "https://other.example.org/"},
		{"ref": 4.0},
	}
	for _, action := range refused {
		for _, target := range []string{"", "https://seed.example.com/start"} {
			r := start()
			args := map[string]any{"actions": []any{action}}
			if target != "" {
				args["url"] = target
			}
			out := r.Step(modelCalls(LLMToolCall{ID: "b2", Name: "interact_browser", Arguments: args}))
			if len(out.Calls) != 0 || !strings.Contains(refusalOf(t, r, "b2"), "egress_restricted_after_private_read") {
				t.Fatalf("action %v with url %q: calls=%+v refusal=%q", action, target, out.Calls, refusalOf(t, r, "b2"))
			}
		}
	}

	// Opening a page the run knew before the read is still possible, with no action on it.
	r := start()
	out := r.Step(modelCalls(LLMToolCall{ID: "b3", Name: "interact_browser", Arguments: map[string]any{
		"url": "https://seed.example.com/start", "actions": []any{map[string]any{"type": "goto", "url": "https://seed.example.com/start"}},
	}}))
	if len(out.Calls) != 1 || out.Calls[0].Op != "interact" || len(out.Calls[0].Payload["actions"].([]map[string]any)) != 0 {
		t.Fatalf("opening a known page: %+v", out.Calls)
	}
}
