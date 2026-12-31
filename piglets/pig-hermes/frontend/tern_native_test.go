package frontend

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"github.com/MichaelKinsy/pigpen/piglets/pig-tern/frontend/terntest"
	fe "github.com/Pi-in-Go/PiG/extensions/sdk/frontend"
	"github.com/stencil-hq/tern/sdk/go/tern"
	"strings"
	"testing"
	"time"
)

func encodeTestB64Status(prefix string, v any) string {
	raw, _ := json.Marshal(v)
	return prefix + "b64:" + base64.StdEncoding.EncodeToString(raw)
}

func encodeTestOverlayB64(kind string, data any) []string {
	raw, _ := json.Marshal(hermesOverlayEnvelope{Kind: kind, Data: mustRawJSON(data)})
	payload := hermesOverlayB64Prefix + base64.StdEncoding.EncodeToString(raw)
	var lines []string
	for len(payload) > 0 {
		n := min(len(payload), 48)
		lines = append(lines, payload[:n])
		payload = payload[n:]
	}
	return lines
}

func assertNoHermesMarkers(t *testing.T, ops []any) {
	t.Helper()
	raw, _ := json.Marshal(ops)
	s := string(raw)
	if strings.Contains(s, "__HERMES_") {
		t.Fatalf("raw __HERMES_ marker leaked into wire ops: %s", s)
	}
}

func TestTernNativeWelcomeToolsAndStructuredTranscript(t *testing.T) {
	host := terntest.NewHost(t)
	host.OpenReady(Frontend(), nil)
	// Structured transcript options are advertised through Or().
	st, ok := host.Session().(fe.StructuredTranscriptSession)
	if !ok {
		t.Fatalf("session %T does not implement StructuredTranscriptSession", host.Session())
	}
	opts := st.StructuredTranscript()
	if !opts.Toasts || !opts.AssistantTurns || !opts.FormCards {
		t.Fatalf("StructuredTranscript = %+v, want all true", opts)
	}

	// Seed ChromeState and WelcomeData through their dock carrier widgets (the sole carrier)
	// alongside the footer; DockLinesMapper decodes and hides the carriers.
	wd := WelcomeData{
		Version:     "2026.9.24",
		Profile:     "work",
		SessionID:   "abc12345",
		Cwd:         "/tmp/hermes-proj",
		ToolsCount:  6,
		SkillsCount: 3,
		Toolsets: []WelcomeToolsetEntry{
			{Name: "file_tools", Count: 4, Tools: []string{"read_file", "write_file", "patch", "search_files"}},
			{Name: "terminal", Count: 2, Tools: []string{"terminal", "process_manage"}},
		},
		MCPServers: []WelcomeMCPEntry{
			{Name: "github", Connected: true, Tools: 4},
		},
	}
	cs := ChromeState{
		Profile:         "work",
		ReasoningEffort: "high",
		Fast:            true,
		Yolo:            true,
		FocusMode:       true,
		Goal:            "ship tern native",
		Compressions:    2,
		BgTasks:         1,
	}

	dockOps := host.ApplyOps(
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionDock,
			ID:     "hermes_chrome_state",
			Index:  0,
			Node:   fe.Lines{Lines: []string{encodeTestB64Status(hermesChromeStatePrefix, cs)}},
		},
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionDock,
			ID:     "hermes_welcome_data",
			Index:  1,
			Node:   fe.Lines{Lines: []string{encodeTestB64Status(hermesWelcomeDataPrefix, wd)}},
		},
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionDock,
			ID:     "footer",
			Index:  2,
			Node: fe.Footer{
				Model:         "claude-sonnet-5.5",
				ThinkingLevel: "high",
				Cwd:           "/tmp/hermes-proj",
				GitBranch:     "main",
				ContextUsage:  fe.ContextUsage{Tokens: 25000, ContextWindow: 100000, Percent: 25},
				ExtensionStatuses: []string{
					"☤ work · default · mem 12%",
				},
			},
		},
	)
	// FooterFilter must strip machine-state __HERMES_* payloads from the status strip.
	for _, op := range dockOps {
		raw, _ := json.Marshal(op)
		s := string(raw)
		if strings.Contains(s, hermesChromeStatePrefix) || strings.Contains(s, hermesWelcomeDataPrefix) {
			t.Fatalf("machine status leaked into footer wire op: %s", s)
		}
	}

	// Sidebar overlay should appear in Tern's layer with real session/context/inventory fields.
	sidebars := terntest.NodesByRole(dockOps, "hermes.sidebar")
	if len(sidebars) != 1 {
		t.Fatalf("expected 1 hermes.sidebar overlay, got %d", len(sidebars))
	}
	if sidebars[0]["k"] != tern.KindOverlay {
		t.Fatalf("sidebar kind = %v, want %q", sidebars[0]["k"], tern.KindOverlay)
	}
	if len(terntest.NodesByRole(dockOps, "hermes.sidebar.session")) != 1 {
		t.Fatalf("expected hermes.sidebar.session KV node")
	}
	if len(terntest.NodesByRole(dockOps, "hermes.sidebar.context")) != 1 {
		t.Fatalf("expected hermes.sidebar.context node")
	}
	if len(terntest.NodesByRole(dockOps, "hermes.sidebar.inventory")) != 1 {
		t.Fatalf("expected hermes.sidebar.inventory KV node")
	}

	// Startup header becomes pig-hermes's branded welcome card (never upstream vendor name).
	ops := host.ApplyOps(fe.Op{
		Kind:   fe.Insert,
		Region: fe.RegionMain,
		ID:     "header",
		Index:  0,
		Node: fe.Lines{
			Lines: []string{"  pig v0.9.0", "  ctrl+o expand · esc interrupt"},
			Click: &fe.Area{Row: 0, Column: 0, Rows: 2, Columns: 6},
		},
	})
	welcomes := terntest.NodesByRole(ops, "hermes.welcome")
	if len(welcomes) != 1 {
		t.Fatalf("expected 1 hermes.welcome node, got %d", len(welcomes))
	}
	if welcomes[0]["k"] != tern.KindCard {
		t.Fatalf("welcome kind = %v, want %q", welcomes[0]["k"], tern.KindCard)
	}
	head := terntest.StringProp(welcomes[0], "head")
	if !strings.Contains(head, "☤ pig-hermes") {
		t.Fatalf("welcome head = %q, want ☤ pig-hermes", head)
	}
	if strings.Contains(strings.ToLower(head), "nous") {
		t.Fatalf("welcome head %q must not contain upstream vendor name", head)
	}
	if len(terntest.NodesByKind(ops, tern.KindKV)) == 0 {
		t.Fatalf("expected KV metadata inside welcome card when WelcomeData is present")
	}

	// Toasts, compaction rule, boot-toast suppression, and AssistantTurn + per-turn footer.
	ops = host.ApplyOps(
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionMain,
			ID:     "toast_warn",
			Index:  1,
			Node:   fe.Toast{Level: fe.ToastWarning, Text: "approvals: yolo mode active"},
		},
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionMain,
			ID:     "toast_compact",
			Index:  2,
			Node:   fe.Toast{Level: fe.ToastInfo, Text: "Context compressed (42k -> 12k tokens)"},
		},
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionMain,
			ID:     "toast_boot",
			Index:  3,
			Node:   fe.Toast{Level: fe.ToastInfo, Text: "Piglet pig-hermes hid 7 built-in tools"},
		},
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionMain,
			ID:     "turn1",
			Index:  4,
			Node: fe.AssistantTurn{
				Parts: []fe.AssistantPart{
					{ID: "m0", Markdown: &fe.MarkdownText{Role: fe.RoleAssistant, Text: "Done."}},
				},
				TurnUsage: &fe.TurnUsage{Duration: 2400 * time.Millisecond},
			},
		},
	)
	var noticeNodes []map[string]any
	for _, n := range terntest.NodesByKind(ops, tern.KindAnsi) {
		if terntest.Props(n)["chatPart"] == "notice" {
			noticeNodes = append(noticeNodes, n)
		}
	}
	if len(noticeNodes) != 1 {
		t.Fatalf("expected 1 regular notice node for the toast, got %d", len(noticeNodes))
	}
	textRaw, _ := terntest.Prop(noticeNodes[0], "text")
	text, _ := textRaw.(string)
	if !strings.Contains(text, "approvals: yolo mode active") {
		t.Fatalf("regular toast notice text = %q, want approvals warning", text)
	}
	if rules := terntest.NodesByRole(ops, "hermes.compaction"); len(rules) != 1 || rules[0]["k"] != tern.KindRule {
		t.Fatalf("expected 1 hermes.compaction rule node, got %#v", rules)
	}
	if footers := terntest.NodesByRole(ops, "hermes.turn.footer"); len(footers) != 1 || footers[0]["k"] != tern.KindText {
		t.Fatalf("expected 1 hermes.turn.footer text node, got %#v", footers)
	}
}

func TestTernNativeToolMappingAndGrouping(t *testing.T) {
	host := terntest.NewHost(t)
	host.OpenReady(Frontend(), nil)

	ops := host.ApplyOps(
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionMain,
			ID:     "t_term",
			Index:  0,
			Node: fe.ToolCard{
				Name:      "terminal",
				Status:    fe.ToolDone,
				Arguments: map[string]any{"command": "go test ./..."},
				Output:    "ok\n",
				Elapsed:   500 * time.Millisecond,
			},
		},
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionMain,
			ID:     "t_patch",
			Index:  1,
			Node: fe.ToolCard{
				Name:      "patch",
				Status:    fe.ToolDone,
				Arguments: map[string]any{"path": "main.go"},
				Diff:      &fe.Diff{Path: "main.go", Text: "@@ -1,1 +1,2 @@\n-old\n+new\n+more\n"},
			},
		},
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionMain,
			ID:     "t_todo",
			Index:  2,
			Node: fe.ToolCard{
				Name:   "todo_list",
				Status: fe.ToolDone,
				Arguments: map[string]any{
					"todos": []any{
						map[string]any{"id": "1", "content": "Wire Tern", "status": "completed"},
						map[string]any{"id": "2", "content": "Run tests", "status": "in_progress"},
					},
				},
			},
		},
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionMain,
			ID:     "t_del",
			Index:  3,
			Node: fe.ToolCard{
				Name:   "delegate_task",
				Status: fe.ToolRunning,
				Arguments: map[string]any{
					"identity": "researcher",
					"goal":     "Inspect upstream tool trail",
				},
			},
		},
	)

	if shells := terntest.NodesByRole(ops, "hermes.tool.terminal"); len(shells) != 1 || shells[0]["k"] != tern.KindShell {
		t.Fatalf("expected terminal -> KindShell, got %#v", shells)
	}
	if diffs := terntest.NodesByKind(ops, tern.KindDiff); len(diffs) != 1 {
		t.Fatalf("expected patch -> KindDiff child, got %#v", diffs)
	}
	if checks := terntest.NodesByRole(ops, "hermes.tool.todo_list"); len(checks) != 1 || checks[0]["k"] != tern.KindChecklist {
		t.Fatalf("expected todo_list -> KindChecklist, got %#v", checks)
	}
	if agents := terntest.NodesByRole(ops, "hermes.tool.delegate_task"); len(agents) != 1 || agents[0]["k"] != tern.KindAgent {
		t.Fatalf("expected delegate_task -> KindAgent, got %#v", agents)
	}

	// Two consecutive read/search tools fold into a single hermes.group.trail node.
	groupOps := host.ApplyOps(
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionMain,
			ID:     "r1",
			Index:  4,
			Node: fe.ToolCard{
				Name:      "read_file",
				Status:    fe.ToolDone,
				Arguments: map[string]any{"path": "a.go"},
				Output:    "package a",
			},
		},
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionMain,
			ID:     "r2",
			Index:  5,
			Node: fe.ToolCard{
				Name:      "search_files",
				Status:    fe.ToolDone,
				Arguments: map[string]any{"pattern": "Frontend"},
				Output:    "frontend.go:32",
			},
		},
	)
	groups := terntest.NodesByRole(groupOps, "hermes.group.trail")
	if len(groups) == 0 {
		t.Fatalf("expected consecutive read_file + search_files to fold into hermes.group.trail")
	}
	if terntest.StringProp(groups[0], "title") != "Tool calls" {
		t.Fatalf("group title = %q, want %q", terntest.StringProp(groups[0], "title"), "Tool calls")
	}
}

func TestTernNativeWorkingStopAndFormCard(t *testing.T) {
	host := terntest.NewHost(t)
	host.OpenReady(Frontend(), nil)

	// 1. Working row with Stop button wired to Env.Interrupt.
	dockOps := host.ApplyOps(
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionDock,
			ID:     "working",
			Index:  0,
			Node: fe.Working{
				Message:       "Thinking...",
				Interruptible: true,
				StartedAt:     time.Now().Add(-2 * time.Second),
			},
		},
	)
	stops := terntest.NodesByRole(dockOps, "hermes.working.stop")
	if len(stops) != 1 || stops[0]["k"] != tern.KindButton {
		t.Fatalf("expected hermes.working.stop button, got %#v", stops)
	}
	stopID, _ := stops[0]["id"].(string)
	host.Event(`{"ev":"action","sf":"pig","id":"` + stopID + `","act":"click"}`)
	host.Sync()
	if host.Interrupts() != 1 {
		t.Fatalf("Interrupts = %d, want 1", host.Interrupts())
	}

	// Remove working so session is idle; Ctrl+T is not hijacked by OnKey.
	_ = host.ApplyOps(fe.Op{Kind: fe.Remove, Region: fe.RegionDock, ID: "working"})
	if host.Session().HandleInput("\x14") {
		t.Fatalf("Ctrl+T must not be consumed by OnKey")
	}
	if len(host.Sends()) != 0 {
		t.Fatalf("unexpected sends = %v", host.Sends())
	}
	// 2. Inline approval FormCard renders numbered buttons and submits via Env.SubmitForm.
	formOps := host.ApplyOps(fe.Op{
		Kind:   fe.Insert,
		Region: fe.RegionMain,
		ID:     "form1",
		Index:  0,
		Node: fe.FormCard{
			FormID: "approve-cmd",
			Title:  "Approve dangerous command?",
			Sections: []fe.FormSection{{
				ID:          "s1",
				Description: "Command: rm -rf tmp/",
				Fields: []fe.FormField{{
					ID:       "decision",
					Kind:     "select",
					Label:    "Choice",
					Required: true,
					Options: []fe.FormOption{
						{Value: "once", Label: "Allow once"},
						{Value: "deny", Label: "Deny"},
					},
				}},
			}},
		},
	})
	cards := terntest.NodesByRole(formOps, "hermes.form")
	if len(cards) != 1 || cards[0]["k"] != tern.KindCard {
		t.Fatalf("expected hermes.form card, got %#v", cards)
	}
	choices := terntest.NodesByRole(formOps, "hermes.form.choice")
	if len(choices) != 2 {
		t.Fatalf("expected 2 hermes.form.choice buttons, got %d", len(choices))
	}
	choiceID, _ := choices[0]["id"].(string)
	host.Event(`{"ev":"action","sf":"pig","id":"` + choiceID + `","act":"hermes.pick.0"}`)
	host.Sync()
	submits := host.FormSubmits()
	if len(submits) != 1 || !submits[0].Submitted || submits[0].FormID != "approve-cmd" || submits[0].Values["decision"] != "once" {
		t.Fatalf("FormSubmits = %+v, want submitted decision=once", submits)
	}
}

func TestTernNativePickerAndFallbacks(t *testing.T) {
	// 1. Picker renders natively in Tern.
	host := terntest.NewHost(t)
	host.OpenReady(Frontend(), nil)
	ops := host.ApplyOps(
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionDock,
			ID:     "editor",
			Index:  0,
			Node: fe.Editor{
				Text:     "/mo",
				Cursor:   3,
				Sendable: true,
			},
		},
		fe.Op{
			Kind:   fe.Insert,
			Region: fe.RegionDock,
			ID:     "sel1",
			Index:  1,
			Node: fe.Selector{
				Title:    "Select provider",
				Selected: "p1",
				Items: []fe.SelectorItem{
					{ID: "p1", Label: "Anthropic", Checked: true},
					{ID: "p2", Label: "OpenAI"},
				},
			},
		},
	)
	if len(terntest.NodesByKind(ops, tern.KindPicker)) != 1 {
		t.Fatalf("expected native KindPicker node")
	}

	// 2. Non-Tern environment gets the ANSI session.
	var ansiBuf bytes.Buffer
	nonTernHost := terntest.NewHost(t)
	nonTernEnv := nonTernHost.NonTernEnv(nil)
	nonTernEnv.Out = &ansiBuf
	ansiSess, err := Frontend().Open(nonTernEnv)
	if err != nil || ansiSess == nil {
		t.Fatalf("non-Tern Open = (%v, %v), want ANSI session", ansiSess, err)
	}
	if err := ansiSess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "", Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("ANSI Apply: %v", err)
	}
	_ = ansiSess.Close()
	if strings.Contains(ansiBuf.String(), "\x1b_tsp;") {
		t.Fatalf("non-Tern session emitted TSP bytes")
	}
	if !strings.Contains(stripANSI(ansiBuf.String()), "❯") {
		t.Fatalf("non-Tern session did not render Hermes ANSI composer")
	}

	// 3. Opt-out PIG_TUI_NATIVE=0 stays on ANSI inside Tern.
	var optOutBuf bytes.Buffer
	optOutHost := terntest.NewHost(t)
	optOutEnv := optOutHost.Env(map[string]string{"PIG_TUI_NATIVE": "0"})
	optOutEnv.Out = &optOutBuf
	optOutSess, err := Frontend().Open(optOutEnv)
	if err != nil || optOutSess == nil {
		t.Fatalf("PIG_TUI_NATIVE=0 Open = (%v, %v), want ANSI session", optOutSess, err)
	}
	_ = optOutSess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "", Sendable: true}},
		},
	})
	_ = optOutSess.Close()
	if strings.Contains(optOutBuf.String(), "\x1b_tsp;") {
		t.Fatalf("PIG_TUI_NATIVE=0 emitted TSP bytes")
	}

	// 4. Opt-out PIG_HERMES_STOCK_TUI=1 declines both native and ANSI (returns nil, nil).
	stockHost := terntest.NewHost(t)
	stockSess, err := Frontend().Open(stockHost.Env(map[string]string{"PIG_HERMES_STOCK_TUI": "1"}))
	if err != nil || stockSess != nil {
		t.Fatalf("PIG_HERMES_STOCK_TUI=1 Open = (%v, %v), want (nil, nil)", stockSess, err)
	}

	// 5. Mid-run fallback hands over from native Tern to ANSI and replays retained state.
	fbHost := terntest.NewHost(t)
	fbHost.OpenReady(Frontend(), nil)
	_ = fbHost.ApplyOps(
		fe.Op{Kind: fe.Insert, Region: fe.RegionMain, ID: "u1", Index: 0, Node: fe.MarkdownText{Role: fe.RoleUser, Text: "hello hermes fallback"}},
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "draft", Cursor: 5, Sendable: true}},
	)
	fbHost.Out().Take()
	// Closing the surface from Tern's side ("gone" on surface "pig") triggers Env.Fallback -> Or() switches to ANSI.
	fbHost.Event(`{"ev":"gone","ids":["pig"]}`)
	fbHost.Eventually("mid-run ANSI fallback output", func() bool {
		_ = fbHost.Session().Apply(fe.Frame{
			Ops: []fe.Op{{
				Kind:   fe.Update,
				Region: fe.RegionDock,
				ID:     "editor",
				Node:   fe.Editor{Text: "after fallback", Cursor: 14, Sendable: true},
			}},
		})
		plain := stripANSI(fbHost.Out().Peek())
		return strings.Contains(plain, "hello hermes fallback") && strings.Contains(plain, "after fallback")
	})
	if fbs := fbHost.Fallbacks(); len(fbs) != 0 {
		t.Fatalf("unexpected outer Env.Fallback calls: %v", fbs)
	}
}

func TestTernNativeDockLinesMapper(t *testing.T) {
	host := terntest.NewHost(t)
	host.OpenReady(Frontend(), nil)

	todoJSON, _ := json.Marshal([]TodoItem{
		{ID: "1", Content: "Implement DockLinesMapper", Status: "completed"},
		{ID: "2", Content: "Verify overlays", Status: "in_progress"},
	})
	queueJSON, _ := json.Marshal([]string{"follow up on tests", "check README"})
	chromeCarrier := encodeTestB64Status(hermesChromeStatePrefix, ChromeState{Profile: "work", Yolo: true})
	welcomeCarrier := encodeTestB64Status(hermesWelcomeDataPrefix, WelcomeData{Profile: "work", ToolsCount: 5})

	ops := host.ApplyOps(
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "hermes_chrome_state", Index: 0, Node: fe.Lines{Lines: []string{chromeCarrier}}},
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "hermes_welcome_data", Index: 1, Node: fe.Lines{Lines: []string{welcomeCarrier}}},
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "hermes_input_rule", Index: 2, Node: fe.Lines{Lines: []string{"──── ☤ hermes · default ────"}}},
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "hermes_todo_dock", Index: 3, Node: fe.Lines{Lines: []string{hermesDockTodoPrefix + string(todoJSON)}}},
		fe.Op{Kind: fe.Insert, Region: fe.RegionDock, ID: "hermes_queue_dock", Index: 4, Node: fe.Lines{Lines: []string{hermesDockQueuePrefix + string(queueJSON)}}},
	)
	assertNoHermesMarkers(t, ops)

	if n := terntest.NodeByID(ops, "dock.hermes_chrome_state"); n != nil {
		t.Fatalf("chrome carrier should be hidden, got %#v", n)
	}
	if n := terntest.NodeByID(ops, "dock.hermes_welcome_data"); n != nil {
		t.Fatalf("welcome carrier should be hidden, got %#v", n)
	}
	if n := terntest.NodeByID(ops, "dock.hermes_input_rule"); n != nil {
		t.Fatalf("input rule should be hidden in Tern, got %#v", n)
	}
	if todos := terntest.NodesByRole(ops, "hermes.dock.todo"); len(todos) != 1 || todos[0]["k"] != tern.KindChecklist {
		t.Fatalf("expected 1 checklist[hermes.dock.todo], got %#v", todos)
	}
	if queues := terntest.NodesByRole(ops, "hermes.dock.queue"); len(queues) != 1 || queues[0]["k"] != tern.KindCard {
		t.Fatalf("expected 1 card[hermes.dock.queue], got %#v", queues)
	}
	if lists := terntest.NodesByKind(ops, tern.KindList); len(lists) != 1 {
		t.Fatalf("expected 1 list inside queue dock card, got %d", len(lists))
	}
}

func TestTernNativeOverlayMapperKeyboardMirror(t *testing.T) {
	host := terntest.NewHost(t)
	host.OpenReady(Frontend(), nil)

	// Mount editor so we can verify focus returns to it when an overlay closes.
	_ = host.ApplyOps(fe.Op{
		Kind:   fe.Insert,
		Region: fe.RegionDock,
		ID:     "editor",
		Index:  0,
		Node:   fe.Editor{Text: "", Sendable: true},
	})

	// Helper: feed raw key bytes through HandleInput; pass-through keys must NOT be
	// consumed by pig-tern so they reach PiG's key loop and the real overlay component.
	assertKeyPassesThrough := func(key string) {
		t.Helper()
		if host.Session().HandleInput(key) {
			t.Fatalf("key %q was consumed instead of passing through to PiG overlay", key)
		}
	}

	// 1. Pager (/diff): slice tracks Offset..Offset+PageSize; 'j' advances offset; Esc removes overlay & refocuses editor.
	diffAll := []string{"diff --git a/a.go b/a.go", "--- a/a.go", "+++ a/a.go", "@@ -1,2 +1,2 @@", "-old1", "+new1", "-old2", "+new2"}
	pager := hermesPagerOverlayData{Title: "Diff", Lines: diffAll, Offset: 0, PageSize: 4}
	ops := host.ApplyOps(fe.Op{
		Kind:   fe.Insert,
		Region: fe.RegionOverlay,
		ID:     "overlay.pager",
		Index:  0,
		Node:   fe.Overlay{Lines: encodeTestOverlayB64("pager", pager), Anchor: "center"},
	})
	assertNoHermesMarkers(t, ops)
	if len(terntest.NodesByRole(ops, "hermes.overlay.confirm")) != 0 {
		t.Fatalf("pager overlay must not emit Confirm button (Enter pages down, not confirm)")
	}
	pagerClose := terntest.NodesByRole(ops, "hermes.overlay.close")
	if len(pagerClose) != 1 {
		t.Fatalf("expected 1 Close button on pager overlay, got %d", len(pagerClose))
	}
	if d := terntest.NodesByRole(ops, "hermes.overlay.pager.diff"); len(d) != 1 || d[0]["k"] != tern.KindDiff {
		t.Fatalf("expected diff[hermes.overlay.pager.diff], got %#v", d)
	}
	assertKeyPassesThrough("j")
	pager.Offset = 2
	ops = host.ApplyOps(fe.Op{
		Kind:   fe.Update,
		Region: fe.RegionOverlay,
		ID:     "overlay.pager",
		Node:   fe.Overlay{Lines: encodeTestOverlayB64("pager", pager), Anchor: "center"},
	})
	assertNoHermesMarkers(t, ops)
	rawPager, _ := json.Marshal(ops)
	if !strings.Contains(string(rawPager), "lines 3-6 of 8") || !strings.Contains(string(rawPager), "+new1") {
		t.Fatalf("expected updated pager slice lines 3-6, got %s", string(rawPager))
	}
	closeID, _ := pagerClose[0]["id"].(string)
	host.Event(`{"ev":"action","sf":"pig","id":"` + closeID + `","act":"click"}`)
	host.Sync()
	acts := host.Actions()
	if len(acts) != 1 || acts[0].Node != "overlay.pager" || acts[0].Kind != fe.Dismiss || acts[0].Item != "" {
		t.Fatalf("pager Close Actions = %#v, want Dismiss on overlay.pager", acts)
	}
	assertKeyPassesThrough("\x1b")
	ops = host.ApplyOps(fe.Op{Kind: fe.Remove, Region: fe.RegionOverlay, ID: "overlay.pager"})
	hasEditorFocus := false
	for _, op := range ops {
		if arr, ok := op.([]any); ok && len(arr) >= 2 && arr[0] == "focus" && arr[1] == "dock.editor" {
			hasEditorFocus = true
		}
	}
	if !hasEditorFocus {
		t.Fatalf("expected focus op returning to dock.editor on overlay close, got %#v", ops)
	}

	// 2. Model picker (3-step): ↓ moves ProviderIdx, Enter advances to model stage, Esc closes.
	mp := hermesModelPickerOverlayData{
		Stage:        "provider",
		CurrentModel: "claude-sonnet-5.5",
		ProviderIdx:  0,
		Providers: []hermesModelProviderData{
			{Slug: "anthropic", Name: "Anthropic", Authenticated: true, IsCurrent: true, TotalModels: 4},
			{Slug: "openai", Name: "OpenAI", Authenticated: true, TotalModels: 6},
		},
	}
	ops = host.ApplyOps(fe.Op{
		Kind:   fe.Insert,
		Region: fe.RegionOverlay,
		ID:     "overlay.model",
		Index:  0,
		Node:   fe.Overlay{Lines: encodeTestOverlayB64("model_picker", mp), Anchor: "center"},
	})
	assertNoHermesMarkers(t, ops)
	mpConfirm := terntest.NodesByRole(ops, "hermes.overlay.confirm")
	if len(mpConfirm) != 1 || len(terntest.NodesByRole(ops, "hermes.overlay.close")) != 1 {
		t.Fatalf("model picker step 1 should have Confirm + Close buttons")
	}
	mpConfirmID, _ := mpConfirm[0]["id"].(string)
	host.Event(`{"ev":"action","sf":"pig","id":"` + mpConfirmID + `","act":"click"}`)
	host.Sync()
	acts = host.Actions()
	if len(acts) != 2 || acts[1].Node != "overlay.model" || acts[1].Kind != fe.Choose || acts[1].Item != "" {
		t.Fatalf("model picker Confirm Actions = %#v, want empty-item Choose on overlay.model", acts)
	}
	assertKeyPassesThrough("\x1b[B") // Down arrow
	mp.ProviderIdx = 1
	ops = host.ApplyOps(fe.Op{
		Kind:   fe.Update,
		Region: fe.RegionOverlay,
		ID:     "overlay.model",
		Node:   fe.Overlay{Lines: encodeTestOverlayB64("model_picker", mp), Anchor: "center"},
	})
	assertNoHermesMarkers(t, ops)
	rawMP1, _ := json.Marshal(ops)
	if !strings.Contains(string(rawMP1), `"selected":"1"`) || !strings.Contains(string(rawMP1), "▸ OpenAI") {
		t.Fatalf("expected model list selected=1 and ▸ OpenAI after down arrow, got %s", string(rawMP1))
	}
	assertKeyPassesThrough("\r") // Enter -> step 2/3
	mp.Stage = "model"
	mp.ProviderName = "OpenAI"
	mp.Models = []string{"gpt-5.3", "gpt-5.4"}
	mp.ModelIdx = 0
	ops = host.ApplyOps(fe.Op{
		Kind:   fe.Update,
		Region: fe.RegionOverlay,
		ID:     "overlay.model",
		Node:   fe.Overlay{Lines: encodeTestOverlayB64("model_picker", mp), Anchor: "center"},
	})
	assertNoHermesMarkers(t, ops)
	rawMP2, _ := json.Marshal(ops)
	if !strings.Contains(string(rawMP2), "step 2/3") || !strings.Contains(string(rawMP2), "gpt-5.3") {
		t.Fatalf("expected step 2/3 head and gpt-5.3, got %s", string(rawMP2))
	}
	assertKeyPassesThrough("\x1b")
	_ = host.ApplyOps(fe.Op{Kind: fe.Remove, Region: fe.RegionOverlay, ID: "overlay.model"})

	// 3. Sessions overlay: ↓ moves Selected, 'd' marks ConfirmDel, Esc closes.
	sess := hermesSessionsOverlayData{
		LiveCount:      1,
		ResumableCount: 1,
		Selected:       1,
		Rows: []hermesSessionRowData{
			{Kind: "live", ID: "s1", Current: true, Status: "idle", Model: "claude-sonnet-5.5", Title: "current"},
			{Kind: "history", ID: "s2", Age: "2h", MessageCount: 8, Title: "earlier"},
		},
	}
	ops = host.ApplyOps(fe.Op{
		Kind:   fe.Insert,
		Region: fe.RegionOverlay,
		ID:     "overlay.sessions",
		Index:  0,
		Node:   fe.Overlay{Lines: encodeTestOverlayB64("sessions", sess), Anchor: "center"},
	})
	assertNoHermesMarkers(t, ops)
	assertKeyPassesThrough("\x1b[B")
	assertKeyPassesThrough("d")
	sess.Selected = 2
	sess.Rows[1].ConfirmDel = true
	ops = host.ApplyOps(fe.Op{
		Kind:   fe.Update,
		Region: fe.RegionOverlay,
		ID:     "overlay.sessions",
		Node:   fe.Overlay{Lines: encodeTestOverlayB64("sessions", sess), Anchor: "center"},
	})
	assertNoHermesMarkers(t, ops)
	rawSess, _ := json.Marshal(ops)
	if !strings.Contains(string(rawSess), "press d again to delete") {
		t.Fatalf("expected delete confirmation in sessions mirror, got %s", string(rawSess))
	}
	assertKeyPassesThrough("\x1b")
	_ = host.ApplyOps(fe.Op{Kind: fe.Remove, Region: fe.RegionOverlay, ID: "overlay.sessions"})

	// 4. Skills Hub overlay: Enter advances category -> skill, Esc closes.
	sk := hermesSkillsHubOverlayData{
		Stage:         "category",
		Categories:    []string{"coding", "git"},
		CategoryCount: []int{3, 2},
		Selected:      0,
	}
	ops = host.ApplyOps(fe.Op{
		Kind:   fe.Insert,
		Region: fe.RegionOverlay,
		ID:     "overlay.skills",
		Index:  0,
		Node:   fe.Overlay{Lines: encodeTestOverlayB64("skills_hub", sk), Anchor: "center"},
	})
	assertNoHermesMarkers(t, ops)
	assertKeyPassesThrough("\r")
	sk.Stage = "skill"
	sk.SelectedCat = "coding"
	sk.Skills = []string{"go-test", "refactor"}
	sk.Selected = 1
	ops = host.ApplyOps(fe.Op{
		Kind:   fe.Update,
		Region: fe.RegionOverlay,
		ID:     "overlay.skills",
		Node:   fe.Overlay{Lines: encodeTestOverlayB64("skills_hub", sk), Anchor: "center"},
	})
	assertNoHermesMarkers(t, ops)
	rawSK, _ := json.Marshal(ops)
	if !strings.Contains(string(rawSK), `"selected":"1"`) || !strings.Contains(string(rawSK), "▸ 2. refactor") {
		t.Fatalf("expected skills list selected=1 and ▸ 2. refactor, got %s", string(rawSK))
	}
	// In skills actions stage, Enter goes back (not confirm), so Confirm button is omitted.
	sk.Stage = "actions"
	sk.SkillName = "refactor"
	ops = host.ApplyOps(fe.Op{
		Kind:   fe.Update,
		Region: fe.RegionOverlay,
		ID:     "overlay.skills",
		Node:   fe.Overlay{Lines: encodeTestOverlayB64("skills_hub", sk), Anchor: "center"},
	})
	assertNoHermesMarkers(t, ops)
	if len(terntest.NodesByRole(ops, "hermes.overlay.confirm")) != 0 {
		t.Fatalf("skills actions stage must omit Confirm button")
	}
	assertKeyPassesThrough("\x1b")
	_ = host.ApplyOps(fe.Op{Kind: fe.Remove, Region: fe.RegionOverlay, ID: "overlay.skills"})

	// 5. Unknown __HERMES_OVERLAY__ kind renders decoded read-only overlay with Esc hint (no raw markers).
	ops = host.ApplyOps(fe.Op{
		Kind:   fe.Insert,
		Region: fe.RegionOverlay,
		ID:     "overlay.unknown",
		Index:  0,
		Node:   fe.Overlay{Lines: encodeTestOverlayB64("future_panel", map[string]string{"note": "hello"}), Anchor: "center"},
	})
	assertNoHermesMarkers(t, ops)
	if dec := terntest.NodesByRole(ops, "hermes.overlay.decoded"); len(dec) != 1 || dec[0]["k"] != tern.KindOverlay {
		t.Fatalf("expected overlay[hermes.overlay.decoded], got %#v", dec)
	}
	_ = host.ApplyOps(fe.Op{Kind: fe.Remove, Region: fe.RegionOverlay, ID: "overlay.unknown"})

	// No inert Env.Act calls may have been ignored by the host.
	if ignored := host.IgnoredActions(); len(ignored) != 0 {
		t.Fatalf("Host.IgnoredActions() = %#v, want empty", ignored)
	}
}

func TestTernNativeInlineClarifyAndApprovalCards(t *testing.T) {
	var acts []fe.Action
	uiState := &hermesNativeUIState{
		act: func(a fe.Action) { acts = append(acts, a) },
	}

	encodeInline := func(v any) string {
		raw, _ := json.Marshal(v)
		return hermesInlineEndPrefix + "b64:" + base64.StdEncoding.EncodeToString(raw)
	}

	clarifyLines := []string{
		" ask 1 question",
		" ▸ Which output format?",
		encodeInline(map[string]any{
			"kind":     "clarify",
			"title":    "Which output format?",
			"choices":  []string{"Markdown table", "JSON summary"},
			"selected": 0,
		}),
		"/private/tmp/work (main)",
		"☤ default · default · mem 0%",
	}
	host := terntest.NewHost(t)
	host.OpenReady(Frontend(), nil)
	ops := host.ApplyOps(fe.Op{
		Kind:   fe.Insert,
		Region: fe.RegionDock,
		ID:     "dock",
		Index:  0,
		Node:   fe.Lines{Lines: clarifyLines},
	})
	assertNoHermesMarkers(t, ops)
	if cards := terntest.NodesByRole(ops, "hermes.inline.clarify"); len(cards) != 1 {
		t.Fatalf("expected 1 hermes.inline.clarify card in Tern ops, got %#v", cards)
	}
	if btns := terntest.NodesByRole(ops, "hermes.inline.clarify.choice"); len(btns) != 2 {
		t.Fatalf("expected 2 choice buttons in Tern ops, got %#v", btns)
	}
	rawOps, _ := json.Marshal(ops)
	if !strings.Contains(string(rawOps), "JSON summary") {
		t.Fatalf("expected JSON summary in Tern ops, got %s", string(rawOps))
	}
	card, ok := decodeHermesInlinePromptCard("dock", clarifyLines, uiState)
	if !ok {
		t.Fatalf("expected inline clarify card decode")
	}
	if rawCard, _ := json.Marshal(card); !strings.Contains(string(rawCard), "Which output format?") {
		t.Fatalf("expected title in decoded card, got %s", string(rawCard))
	}
	uiState.invokeAct(fe.Action{Node: "dock", Kind: fe.Choose, Item: "2"})
	if len(acts) != 1 || acts[0].Kind != fe.Choose || acts[0].Item != "2" || acts[0].Node != "dock" {
		t.Fatalf("unexpected clarify click action: %+v", acts)
	}

	// 2. Inline Approval prompt decodes as a native Tern Card with command + choice buttons and drops trailing footer.
	acts = nil
	approvalLines := []string{
		"╔═ ⚠ approval required · delete in root path ═╗",
		"║ rm -rf /tmp/x                               ║",
		"╚═════════════════════════════════════════════╝",
		encodeInline(map[string]any{
			"kind":     "approval",
			"title":    "⚠ approval required · delete in root path",
			"command":  "rm -rf /tmp/x",
			"choices":  []string{"Allow once", "Deny"},
			"selected": 0,
		}),
		"/private/tmp/work (main)",
		"☤ default · default · mem 0%",
	}
	ops2 := host.ApplyOps(fe.Op{
		Kind:   fe.Update,
		Region: fe.RegionDock,
		ID:     "dock",
		Node:   fe.Lines{Lines: approvalLines},
	})
	assertNoHermesMarkers(t, ops2)
	if cards := terntest.NodesByRole(ops2, "hermes.inline.approval"); len(cards) != 1 {
		t.Fatalf("expected 1 hermes.inline.approval card in Tern ops, got %#v", cards)
	}
	if btns := terntest.NodesByRole(ops2, "hermes.inline.approval.choice"); len(btns) != 2 {
		t.Fatalf("expected 2 approval choice buttons in Tern ops, got %#v", btns)
	}
	uiState.invokeAct(fe.Action{Node: "dock", Kind: fe.Choose, Item: "1"})
	if len(acts) != 1 || acts[0].Kind != fe.Choose || acts[0].Item != "1" {
		t.Fatalf("unexpected approval click action: %+v", acts)
	}
}
