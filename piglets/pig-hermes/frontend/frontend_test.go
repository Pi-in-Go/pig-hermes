package frontend

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

func TestParseAutocompleteAndFloatBoxAboveComposer(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{
		Out:     &buf,
		Columns: 100,
	})
	if err != nil || sess == nil {
		t.Fatalf("Open failed: sess=%v err=%v", sess, err)
	}
	defer func() { _ = sess.Close() }()

	// Simulate PiG TuiSurface frame when user has typed "/mo" and autocomplete is open.
	frame := fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "header", Index: 0, Node: fe.Lines{Lines: []string{"PIG-HERMES HEADER"}}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock", Index: 0, Node: fe.Lines{Lines: nil}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 1, Node: fe.Editor{Text: "/mo", Cursor: 3, Sendable: true}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock.below", Index: 2, Node: fe.Lines{Lines: []string{
				"  → model          <provider/model> — Select model (opens selector UI)",
				"    scoped-models  Enable/disable models for Ctrl+P cycling",
				"    import         Import a JSONL session",
			}}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 3, Node: fe.Footer{
				Cwd:           "~/work/pigpen",
				GitBranch:     "feat/pig-hermes",
				Model:         "claude-sonnet-5.5",
				ThinkingLevel: "high",
				ContextUsage:  fe.ContextUsage{Tokens: 12000, Percent: 12, ContextWindow: 100000},
			}},
		},
	}
	if err := sess.Apply(frame); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	plain := stripANSI(buf.String())
	// Verify double-bordered FloatBox characters exist
	if !strings.Contains(plain, "╔") || !strings.Contains(plain, "║") || !strings.Contains(plain, "╚") {
		t.Fatalf("expected double-bordered FloatBox for autocomplete, got:\n%s", plain)
	}
	// Verify slash-prefixed command name and description appear inside the FloatBox
	if !strings.Contains(plain, "/model") || !strings.Contains(plain, "Select model") {
		t.Fatalf("expected /model suggestion inside FloatBox, got:\n%s", plain)
	}
	// Verify FloatBox appears ABOVE the StatusRule and ❯ composer!
	boxEnd := strings.Index(plain, "╚")
	statusIdx := strings.Index(plain, "ready")
	promptIdx := strings.Index(plain, "❯ /mo")
	if boxEnd < 0 || statusIdx < 0 || promptIdx < 0 {
		t.Fatalf("missing expected regions: boxEnd=%d statusIdx=%d promptIdx=%d\n%s", boxEnd, statusIdx, promptIdx, plain)
	}
	if !(boxEnd < statusIdx && statusIdx < promptIdx) {
		t.Fatalf("expected order FloatBox (╚ at %d) < StatusRule (ready at %d) < Composer (❯ /mo at %d)", boxEnd, statusIdx, promptIdx)
	}
	// Verify StatusRule includes formatted model, context %, and cwd (branch)
	if !strings.Contains(plain, "sonnet 5.5 high") || !strings.Contains(plain, "12k/100k") || !strings.Contains(plain, "12%") || !strings.Contains(plain, "feat/pig-hermes") {
		t.Fatalf("StatusRule missing expected segments:\n%s", plain)
	}
}

func TestSelectorAndSettingsRenderInFloatBox(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 90})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()

	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "selector.1", Index: 0, Node: fe.Selector{
				Title:      "Select Model",
				Searchable: true,
				Query:      "claude",
				Selected:   "m1",
				Items: []fe.SelectorItem{
					{ID: "m1", Label: "claude-sonnet-5.5", Detail: "github-copilot", Checked: true},
					{ID: "m2", Label: "claude-opus-5.5", Detail: "github-copilot"},
				},
			}},
		},
	}); err != nil {
		t.Fatalf("Apply selector: %v", err)
	}
	plain := stripANSI(buf.String())
	if !strings.Contains(plain, "╔") || !strings.Contains(plain, "Select Model") || !strings.Contains(plain, "claude-sonnet-5.5") {
		t.Fatalf("expected FloatBox selector, got:\n%s", plain)
	}
}

func TestStockTUIFallbackEnvVar(t *testing.T) {
	sess, err := Frontend().Open(fe.Env{
		Getenv: func(k string) string {
			if k == "PIG_HERMES_STOCK_TUI" {
				return "1"
			}
			return ""
		},
	})
	if err != nil || sess != nil {
		t.Fatalf("expected nil session fallback when PIG_HERMES_STOCK_TUI=1, got sess=%v err=%v", sess, err)
	}
}

func TestTallTranscriptAndResizeViewportSafety(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 80})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()
	s := sess.(*session)
	s.mu.Lock()
	s.rows = 20 // small viewport to exercise tall transcript clamping
	s.mu.Unlock()

	// Alt-screen must be entered on Open.
	if !strings.Contains(buf.String(), "\x1b[?1049h") {
		t.Fatalf("expected alt-screen enter sequence \\x1b[?1049h, got %q", buf.String())
	}

	// Insert 45 transcript lines (> 20 rows).
	lines := make([]string, 45)
	for i := range lines {
		lines[i] = "transcript line"
	}
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "m1", Index: 0, Node: fe.Lines{Lines: lines}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply initial tall frame: %v", err)
	}

	// Simulate terminal width change: must repaint cleanly at new width.
	buf.Reset()
	s.mu.Lock()
	s.cols = 100
	err = s.paintLocked()
	s.mu.Unlock()
	if err != nil {
		t.Fatalf("paintLocked after resize: %v", err)
	}
	if !strings.Contains(buf.String(), "\x1b[2J\x1b[H") {
		t.Fatalf("expected clean redraw on width change, got %q", buf.String())
	}

	// Open autocomplete FloatBox, then close it: row-level diff repaints cleanly without leaking stale FloatBox rows.
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock.below", Index: 1, Node: fe.Lines{Lines: []string{
				"  → model  Select model",
				"    memory Bounded memory",
			}}},
		},
	}); err != nil {
		t.Fatalf("Apply open autocomplete: %v", err)
	}
	buf.Reset()
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Update, Region: fe.RegionDock, ID: "dock.below", Index: 1, Node: fe.Lines{Lines: nil}},
		},
	}); err != nil {
		t.Fatalf("Apply close autocomplete: %v", err)
	}
	if strings.Contains(stripANSI(strings.Join(s.prevLines, "\n")), "╔") {
		t.Fatalf("expected FloatBox border to be cleared after autocomplete closes")
	}
}

func TestMarkdownWrappingFencesAndInlineStyling(t *testing.T) {
	p := defaultPalette()
	md := "# Heading One\n\nHere is a **bold** word, `inline_code`, *italic*, and a long sentence that must wrap cleanly across multiple lines without losing any trailing words.\n\n- bullet one\n- bullet two\n\n```go\nfmt.Println(\"hello\")\n```"
	lines := renderMarkdownNode(fe.MarkdownText{Role: fe.RoleAssistant, Text: md}, 48, p)
	if len(lines) < 9 {
		t.Fatalf("expected wrapped markdown output (>=9 lines), got %d:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	joined := strings.Join(lines, "\n")
	plain := stripANSI(joined)
	if !strings.Contains(plain, "Heading One") || !strings.Contains(plain, "trailing words.") {
		t.Fatalf("wrapped markdown lost content:\n%s", plain)
	}
	if strings.Contains(plain, "**bold**") || strings.Contains(plain, "`inline_code`") {
		t.Fatalf("inline markdown delimiters were not rendered:\n%s", plain)
	}
	if !strings.Contains(plain, "─ go") || !strings.Contains(plain, `fmt.Println("hello")`) {
		t.Fatalf("fenced code block missing:\n%s", plain)
	}
	if !strings.Contains(plain, "• bullet one") {
		t.Fatalf("bullet list marker missing:\n%s", plain)
	}
}

func TestToolCardRendersColoredUnifiedDiff(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	p := defaultPalette()
	tc := fe.ToolCard{
		Name:   "patch",
		Header: "patch main.go",
		Status: fe.ToolDone,
		Diff: &fe.Diff{
			Path: "main.go",
			Text: "@@ -1,2 +1,2 @@\n-oldLine()\n+newLine()\n",
		},
	}
	lines := renderToolCardNode(tc, 80, p)
	joined := strings.Join(lines, "\n")
	plain := stripANSI(joined)
	if !strings.Contains(plain, "diff main.go") || !strings.Contains(plain, "-oldLine()") || !strings.Contains(plain, "+newLine()") {
		t.Fatalf("expected unified diff in tool card, got:\n%s", plain)
	}
	// Green for + and red for - must be present in ANSI output.
	if !strings.Contains(joined, "\x1b[38;2;76;175;80m") || !strings.Contains(joined, "\x1b[38;2;239;83;80m") {
		t.Fatalf("expected truecolor green/red diff styling, got:\n%q", joined)
	}
}

func TestSoftWrappingComposerCursorTracking(t *testing.T) {
	p := defaultPalette()
	longText := "abcdefghijklmnopqrstuvwxyz0123456789"
	// Width 20 => contentW = 17 => wraps into 3 rows; place cursor at index 20 (second row).
	lines := renderComposer(fe.Editor{Text: longText, Cursor: 20, Sendable: true}, 20, p)
	if len(lines) != 3 {
		t.Fatalf("expected 3 wrapped composer rows, got %d: %q", len(lines), lines)
	}
	if !strings.Contains(stripANSI(lines[0]), "❯ ") {
		t.Fatalf("row 0 missing ❯ prompt: %q", stripANSI(lines[0]))
	}
	if !strings.Contains(lines[1], "\x1b[7mu\x1b[27m") {
		t.Fatalf("expected inverse cursor on 'u' (index 20) in row 1, got %q", lines[1])
	}
	// Full text must be preserved without truncation.
	var combined strings.Builder
	for _, l := range lines {
		plain := stripANSI(l)
		combined.WriteString(strings.TrimPrefix(strings.TrimPrefix(plain, " ❯ "), "   "))
	}
	if combined.String() != longText {
		t.Fatalf("wrapped composer lost text: got %q, want %q", combined.String(), longText)
	}
}

func TestHelpHintBoxAndStartupResourcePanel(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 90})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()
	s := sess.(*session)
	s.mu.Lock()
	s.rows = 40
	s.mu.Unlock()
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "res", Index: 0, Node: fe.Lines{Lines: []string{
				"[Context]",
				"  AGENTS.md",
				"[Skills]",
				"  commit, code-review",
				"[Extensions]",
				"  builtin:piglet",
			}}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "?", Cursor: 1, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	plain := stripANSI(buf.String())
	if !strings.Contains(plain, "╭── ☤ Session Context") || !strings.Contains(plain, "AGENTS.md") {
		t.Fatalf("expected rounded Session Context welcome panel, got:\n%s", plain)
	}
	if !strings.Contains(plain, "? quick help") || !strings.Contains(plain, "Common commands") || !strings.Contains(plain, "/details") {
		t.Fatalf("expected rounded ? HelpHint box above composer, got:\n%s", plain)
	}
	if strings.LastIndex(plain, "╰") > strings.LastIndex(plain, "❯ ?") {
		t.Fatalf("expected HelpHint box above ❯ ? composer:\n%s", plain)
	}
}

func TestAltScreenDefaultTerminalBgAndClose(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 80})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !strings.Contains(buf.String(), "\x1b[?1049h") {
		t.Fatalf("expected Open to enter alt-screen (\\x1b[?1049h), got %q", buf.String())
	}

	buf.Reset()
	if err := sess.Apply(fe.Frame{
		Theme: &fe.Theme{
			Name: "hermes-default",
			Dark: true,
			Colors: map[string]string{
				"pageBg": "#16141A",
			},
		},
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	// Empty viewport rows must use terminal default background (\x1b[49m), NOT an opaque dark-purple RGB fill.
	if strings.Contains(buf.String(), "\x1b[48;2;22;20;26m") {
		t.Fatalf("must NOT paint opaque full-screen purple background \\x1b[48;2;22;20;26m, got %q", buf.String())
	}
	if !strings.Contains(buf.String(), "\x1b[49m") {
		t.Fatalf("expected terminal default background reset \\x1b[49m on empty rows, got %q", buf.String())
	}

	buf.Reset()
	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !strings.Contains(buf.String(), "\x1b[?1049l") {
		t.Fatalf("expected Close to leave alt-screen (\\x1b[?1049l), got %q", buf.String())
	}
}

func TestScreenSessionAndStructuredTranscript(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 96})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()

	ss, ok := sess.(fe.ScreenSession)
	if !ok {
		t.Fatalf("session must implement fe.ScreenSession")
	}
	scr, avail := ss.Screen()
	if !avail || scr.Columns != 96 || scr.Rows <= 0 {
		t.Fatalf("unexpected Screen(): %+v avail=%v", scr, avail)
	}
	sess.Suspend()
	if _, availAfterSuspend := ss.Screen(); availAfterSuspend {
		t.Fatalf("expected Screen() to report false while suspended")
	}
	sess.Resume()
	if _, availAfterResume := ss.Screen(); !availAfterResume {
		t.Fatalf("expected Screen() to report true after Resume")
	}

	sts, ok := sess.(fe.StructuredTranscriptSession)
	if !ok {
		t.Fatalf("session must implement fe.StructuredTranscriptSession")
	}
	opts := sts.StructuredTranscript()
	if !opts.Toasts || !opts.AssistantTurns || !opts.FormCards {
		t.Fatalf("expected all StructuredTranscriptOptions true, got %+v", opts)
	}

	// Verify AssistantTurn, Toast (with boot-noise suppression), and FormCard rendering + SubmitForm.
	var submitted *fe.FormSubmit
	s := sess.(*session)
	s.env.SubmitForm = func(sub fe.FormSubmit) { submitted = &sub }

	buf.Reset()
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "t-noise", Index: 0, Node: fe.Toast{Level: fe.ToastInfo, Text: "Piglet pig-hermes hid 8 built-in tools"}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "t-real", Index: 1, Node: fe.Toast{Level: fe.ToastWarning, Text: "Context nearing 85%"}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "a-1", Index: 2, Node: fe.AssistantTurn{
				Parts: []fe.AssistantPart{
					{ID: "p1", Markdown: &fe.MarkdownText{Role: fe.RoleAssistant, Text: "Structured **reply**"}},
				},
			}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "f-1", Index: 3, Node: fe.FormCard{
				FormID: "form-42",
				Title:  "Choose mode",
				Sections: []fe.FormSection{{
					ID: "sec1",
					Fields: []fe.FormField{{
						ID:   "mode",
						Kind: "radio",
						Options: []fe.FormOption{
							{Value: "fast", Label: "Fast"},
							{Value: "deep", Label: "Deep"},
						},
					}},
				}},
			}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply structured nodes: %v", err)
	}
	plain := stripANSI(buf.String())
	if strings.Contains(plain, "hid 8 built-in tools") {
		t.Fatalf("expected PiG boot noise toast to be suppressed, got:\n%s", plain)
	}
	if !strings.Contains(plain, "Context nearing 85%") {
		t.Fatalf("expected real warning toast to render, got:\n%s", plain)
	}
	if !strings.Contains(plain, "Structured reply") {
		t.Fatalf("expected AssistantTurn markdown to render, got:\n%s", plain)
	}
	if !strings.Contains(plain, "Choose mode") || !strings.Contains(plain, "Fast") {
		t.Fatalf("expected FormCard to render, got:\n%s", plain)
	}
	// Navigate down to "Deep" and press Enter to submit.
	if !sess.HandleInput("\x1b[B") || !sess.HandleInput("\r") {
		t.Fatalf("expected FormCard to handle Down and Enter")
	}
	if submitted == nil || !submitted.Submitted || submitted.FormID != "form-42" || submitted.Values["mode"] != "deep" {
		t.Fatalf("unexpected FormSubmit: %+v", submitted)
	}
}

func TestTranscriptScrollingPgUpPgDnMouseAndAutoReset(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 80})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()
	s := sess.(*session)
	s.mu.Lock()
	s.rows = 16
	s.mu.Unlock()

	lines := make([]string, 40)
	for i := range lines {
		lines[i] = "row-" + string(rune('A'+(i%26)))
	}
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "m1", Index: 0, Node: fe.Lines{Lines: lines}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	// PgUp scrolls into history and shows "Jump to latest ↓".
	buf.Reset()
	if !sess.HandleInput("\x1b[5~") {
		t.Fatalf("expected PgUp to be handled")
	}
	if s.scrollOffset <= 0 {
		t.Fatalf("expected positive scrollOffset after PgUp, got %d", s.scrollOffset)
	}
	if !strings.Contains(stripANSI(buf.String()), "Jump to latest ↓") {
		t.Fatalf("expected Jump to latest ↓ indicator when scrolled, got:\n%s", stripANSI(buf.String()))
	}

	// SGR mouse wheel down scrolls back toward bottom.
	prevOff := s.scrollOffset
	if !sess.HandleInput("\x1b[<65;10;10M") {
		t.Fatalf("expected SGR wheel down to be handled")
	}
	if s.scrollOffset >= prevOff {
		t.Fatalf("expected scrollOffset to decrease on wheel down: prev=%d cur=%d", prevOff, s.scrollOffset)
	}

	// PgUp again, then End jumps straight to latest (scrollOffset == 0).
	sess.HandleInput("\x1b[5~")
	if !sess.HandleInput("\x1b[F") || s.scrollOffset != 0 {
		t.Fatalf("expected End to jump to latest (scrollOffset=0), got %d", s.scrollOffset)
	}

	// PgUp again, then a new user prompt auto-resets scrollOffset to 0.
	sess.HandleInput("\x1b[5~")
	if s.scrollOffset == 0 {
		t.Fatalf("expected scrolled state before new prompt")
	}
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "u2", Index: 1, Node: fe.MarkdownText{Role: fe.RoleUser, Text: "next question"}},
		},
	}); err != nil {
		t.Fatalf("Apply new user prompt: %v", err)
	}
	if s.scrollOffset != 0 {
		t.Fatalf("expected new user prompt to auto-reset scrollOffset to 0, got %d", s.scrollOffset)
	}
}

func TestCollapsedToolCardPreviewAndExpandHint(t *testing.T) {
	p := defaultPalette()
	tc := fe.ToolCard{
		Name:     "read_file",
		Header:   "read_file main.go",
		Status:   fe.ToolDone,
		Expanded: false,
		Output:   "package main\nfunc main() {}\n",
	}
	plain := stripANSI(strings.Join(renderToolCardNode(tc, 90, p), "\n"))
	if !strings.Contains(plain, "package main") || !strings.Contains(plain, "Ctrl+O to expand") {
		t.Fatalf("expected collapsed tool preview and expand hint, got:\n%s", plain)
	}
}

func TestTabsControlCharsAndEmojiWidthSanitization(t *testing.T) {
	p := defaultPalette()

	// Tabs expand to 2 spaces and C0/C1 control characters are stripped.
	if got := sanitizePlain("\tfoo\x07\x1bbar\x7f\u0085baz"); got != "  foobarbaz" {
		t.Fatalf("sanitizePlain = %q, want %q", got, "  foobarbaz")
	}
	if got := visibleWidth("\tAB"); got != 4 {
		t.Fatalf("visibleWidth(\\tAB) = %d, want 4", got)
	}
	// Emoji presentation, CJK wide, and combining marks via sdk/tui.VisibleWidth.
	if got := visibleWidth("🚀"); got != 2 {
		t.Fatalf("visibleWidth(🚀) = %d, want 2", got)
	}
	if got := visibleWidth("e\u0301"); got != 1 {
		t.Fatalf("visibleWidth(e+combining acute) = %d, want 1", got)
	}
	if got := visibleWidth("漢字"); got != 4 {
		t.Fatalf("visibleWidth(漢字) = %d, want 4", got)
	}

	// Code fences with tabs and control chars never overflow width or emit raw tabs/BEL.
	md := "```go\n\tfmt.Println(\"hi\x07\")\n```"
	mdLines := renderMarkdownNode(fe.MarkdownText{Role: fe.RoleAssistant, Text: md}, 40, p)
	for _, l := range mdLines {
		if strings.ContainsAny(stripANSI(l), "\t\x07\r") {
			t.Fatalf("code fence leaked raw tab/control char: %q", l)
		}
		if w := visibleWidth(l); w > 40 {
			t.Fatalf("code fence line overflowed width 40 (%d): %q", w, stripANSI(l))
		}
	}

	// Diffs and expanded tool output sanitize tabs and control chars.
	diffLines := renderDiffLines("a.go", "+\tfmt.Println(\x07)\n", 40, p, true)
	for _, l := range diffLines {
		if strings.ContainsAny(stripANSI(l), "\t\x07\r") {
			t.Fatalf("diff leaked raw tab/control char: %q", l)
		}
	}
	tcLines := renderToolCardNode(fe.ToolCard{
		Name: "bash", Header: "bash", Status: fe.ToolDone, Expanded: true,
		Output: "\tcol1\tcol2\x07\n",
	}, 40, p)
	for _, l := range tcLines {
		if strings.ContainsAny(stripANSI(l), "\t\x07\r") {
			t.Fatalf("tool output leaked raw tab/control char: %q", l)
		}
	}
}

func TestAutoWrapAndMouseModeEscapeSequences(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 80})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	openSeq := buf.String()
	if !strings.Contains(openSeq, "\x1b[?7l") {
		t.Fatalf("expected auto-wrap disable \\x1b[?7l on enter, got %q", openSeq)
	}
	if !strings.Contains(openSeq, "\x1b[?1000h\x1b[?1002h\x1b[?1006h") {
		t.Fatalf("expected SGR buttons mouse enable on enter, got %q", openSeq)
	}

	buf.Reset()
	sess.Suspend()
	suspSeq := buf.String()
	if !strings.Contains(suspSeq, "\x1b[?1006l\x1b[?1003l\x1b[?1002l\x1b[?1000l") || !strings.Contains(suspSeq, "\x1b[?7h") {
		t.Fatalf("expected mouse disable + auto-wrap restore on Suspend, got %q", suspSeq)
	}

	buf.Reset()
	sess.Resume()
	resSeq := buf.String()
	if !strings.Contains(resSeq, "\x1b[?7l") || !strings.Contains(resSeq, "\x1b[?1000h\x1b[?1002h\x1b[?1006h") {
		t.Fatalf("expected auto-wrap disable + mouse enable on Resume, got %q", resSeq)
	}

	buf.Reset()
	_ = sess.Close()
	closeSeq := buf.String()
	if !strings.Contains(closeSeq, "\x1b[?1006l\x1b[?1003l\x1b[?1002l\x1b[?1000l") || !strings.Contains(closeSeq, "\x1b[?7h") {
		t.Fatalf("expected mouse disable + auto-wrap restore on Close, got %q", closeSeq)
	}
	// Opt-out via PIG_HERMES_NO_MOUSE=1 suppresses mouse reporting sequences.
	buf.Reset()
	noMouseSess, err := Frontend().Open(fe.Env{
		Out:     &buf,
		Columns: 80,
		Getenv: func(k string) string {
			if k == "PIG_HERMES_NO_MOUSE" {
				return "1"
			}
			return ""
		},
	})
	if err != nil {
		t.Fatalf("Open no-mouse: %v", err)
	}
	defer func() { _ = noMouseSess.Close() }()
	if strings.Contains(buf.String(), "\x1b[?1000h") || strings.Contains(buf.String(), "\x1b[?1006h") {
		t.Fatalf("expected PIG_HERMES_NO_MOUSE=1 to suppress mouse reporting, got %q", buf.String())
	}
}

func TestSelectorMultilineTitleDescriptionConfirmAndWindowing(t *testing.T) {
	p := defaultPalette()
	items := make([]fe.SelectorItem, 25)
	for i := range items {
		items[i] = fe.SelectorItem{
			ID:    "item-" + string(rune('A'+i)),
			Label: "Option " + string(rune('A'+i)),
		}
	}
	sel := fe.Selector{
		Title:       "Approve command execution?\nSecond title line that should wrap cleanly",
		Description: "Line one of approval description.\nLine two with extra details that wrap across multiple rows in the selector dialog.",
		Tabs: []fe.SelectorTab{
			{ID: "all", Label: "All"},
			{ID: "safe", Label: "Safe"},
		},
		Tab:        "all",
		Searchable: true,
		Query:      "opt",
		Confirm:    "Delete selected entry?\nThis action cannot be undone.",
		Loading:    true,
		Status:     "Showing filtered results\nPress Tab to switch scope",
		Selected:   items[12].ID,
		Items:      items,
	}
	lines := renderSelectorFloatBox(sel, 56, p)
	for _, l := range lines {
		if strings.Contains(l, "\n") || strings.Contains(l, "\r") {
			t.Fatalf("selector row contains raw newline: %q", l)
		}
	}
	plain := stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{
		"Approve command execution?",
		"Second title line",
		"Line one of approval description.",
		"Line two with extra details",
		"[All]",
		"Safe",
		"❯ opt",
		"Delete selected entry?",
		"This action cannot be undone.",
		"Loading…",
		"↑ 4 more",
		"↓ 5 more",
		"Showing filtered results",
		"Press Tab to switch scope",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("selector missing %q in:\n%s", want, plain)
		}
	}
}

func TestTallDockPreservesTopRowsAndOverlayNoExcessiveClipping(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 60})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()
	s := sess.(*session)
	s.mu.Lock()
	s.rows = 10
	s.mu.Unlock()

	// Build a tall dock widget (like OMH /dag or /bots) exceeding 10 rows.
	dockLines := make([]string, 20)
	dockLines[0] = "DAG HEADER ROW 0"
	for i := 1; i < len(dockLines); i++ {
		dockLines[i] = "dag node row"
	}
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock", Index: 0, Node: fe.Lines{Lines: dockLines}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 1, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply tall dock: %v", err)
	}
	s.mu.Lock()
	frame := s.composeFrameLocked(60, 10)
	s.mu.Unlock()
	if len(frame) != 10 {
		t.Fatalf("expected 10 frame rows, got %d", len(frame))
	}
	if !strings.Contains(stripANSI(frame[0]), "DAG HEADER ROW 0") {
		t.Fatalf("expected tall dock to preserve top header row, got row 0 = %q", stripANSI(frame[0]))
	}
	if !strings.Contains(stripANSI(frame[8]), "more dock rows") {
		t.Fatalf("expected truncation indicator above composer row of tall dock, got %q", stripANSI(frame[8]))
	}
	if !strings.Contains(stripANSI(frame[9]), "❯") {
		t.Fatalf("expected composer prompt row to remain visible at bottom of tall dock, got %q", stripANSI(frame[9]))
	}

	// Wide overlay (58 cols in 60-col terminal) must NOT be wrapped in a 6-cell FloatBox that clips it.
	wideLine := strings.Repeat("X", 58)
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Update, Region: fe.RegionDock, ID: "dock", Index: 0, Node: fe.Lines{Lines: nil}},
			{Kind: fe.Insert, Region: fe.RegionOverlay, ID: "overlay.1", Index: 0, Node: fe.Overlay{
				Lines: []string{wideLine},
				Width: 58,
			}},
		},
	}); err != nil {
		t.Fatalf("Apply wide overlay: %v", err)
	}
	s.mu.Lock()
	ovFrame := s.composeFrameLocked(60, 10)
	s.mu.Unlock()
	joinedOv := stripANSI(strings.Join(ovFrame, "\n"))
	if !strings.Contains(joinedOv, wideLine) {
		t.Fatalf("wide overlay line was clipped by FloatBox overhead:\n%s", joinedOv)
	}
}

func TestKittyKeysAndReleaseIgnored(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 80})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()
	s := sess.(*session)
	s.mu.Lock()
	s.rows = 14
	s.mu.Unlock()

	var submitted *fe.FormSubmit
	s.env.SubmitForm = func(sub fe.FormSubmit) { submitted = &sub }

	lines := make([]string, 30)
	for i := range lines {
		lines[i] = "line"
	}
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "m1", Index: 0, Node: fe.Lines{Lines: lines}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	// Kitty key-release event must be ignored (not handled).
	if sess.HandleInput("\x1b[5;1:3~") {
		t.Fatalf("expected Kitty PgUp release event to be ignored")
	}
	// Kitty PgUp with NumLock bit (1+128=129) + repeat event type (:2) must scroll.
	if !sess.HandleInput("\x1b[5;129:2~") || s.scrollOffset <= 0 {
		t.Fatalf("expected Kitty NumLock+repeat PgUp to scroll, scrollOffset=%d", s.scrollOffset)
	}
	// Kitty End (\x1b[1;129F) jumps to bottom.
	if !sess.HandleInput("\x1b[1;129F") || s.scrollOffset != 0 {
		t.Fatalf("expected Kitty NumLock End to jump to latest, scrollOffset=%d", s.scrollOffset)
	}

	// Kitty Esc (\x1b[27u) cancels an active FormCard, while Esc release (\x1b[27;1:3u) is ignored.
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "fc1", Index: 1, Node: fe.FormCard{
				FormID: "f-kitty",
				Title:  "Confirm",
				Sections: []fe.FormSection{{
					ID:     "s1",
					Fields: []fe.FormField{{ID: "ok", Kind: "radio", Options: []fe.FormOption{{Value: "yes", Label: "Yes"}}}},
				}},
			}},
		},
	}); err != nil {
		t.Fatalf("Apply FormCard: %v", err)
	}
	if sess.HandleInput("\x1b[27;1:3u") {
		t.Fatalf("expected Kitty Esc release to be ignored")
	}
	if submitted != nil {
		t.Fatalf("Esc release must not cancel form")
	}
	if !sess.HandleInput("\x1b[27u") {
		t.Fatalf("expected Kitty Esc press \\x1b[27u to cancel form")
	}
	if submitted == nil || submitted.Submitted || submitted.FormID != "f-kitty" {
		t.Fatalf("expected cancelled FormSubmit, got %+v", submitted)
	}
}

func TestFormCardMultiFieldNavigationDefaultsAndEditorGuard(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 80})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()

	var submitted *fe.FormSubmit
	s := sess.(*session)
	s.env.SubmitForm = func(sub fe.FormSubmit) { submitted = &sub }

	card := fe.FormCard{
		FormID: "multi-1",
		Title:  "Deploy Config",
		Sections: []fe.FormSection{{
			ID: "s1",
			Fields: []fe.FormField{
				{
					ID:      "env",
					Kind:    "radio",
					Label:   "Environment",
					Default: "staging",
					Options: []fe.FormOption{
						{Value: "dev", Label: "Dev"},
						{Value: "staging", Label: "Staging"},
						{Value: "prod", Label: "Prod"},
					},
				},
				{
					ID:      "flags",
					Kind:    "checkbox",
					Label:   "Flags",
					Default: []string{"dry-run"},
					Options: []fe.FormOption{
						{Value: "dry-run", Label: "Dry Run"},
						{Value: "verbose", Label: "Verbose"},
					},
				},
				{
					ID:      "tag",
					Kind:    "text",
					Label:   "Release Tag",
					Default: "v1.",
				},
				{
					ID:      "replicas",
					Kind:    "number",
					Label:   "Replicas",
					Default: 2,
				},
			},
		}},
	}

	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "fc", Index: 0, Node: card},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "typing", Cursor: 6, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	// When dock editor has text, j/k/space must NOT be stolen by the form.
	if sess.HandleInput("j") || sess.HandleInput("k") || sess.HandleInput(" ") {
		t.Fatalf("form must not steal j/k/space when editor has active text")
	}

	// Clear editor text so form interaction is active.
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Update, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Clear editor: %v", err)
	}

	// Default "staging" should be active (optIdx == 1). Press Down to select "prod", Tab to flags.
	if !sess.HandleInput("\x1b[B") || !sess.HandleInput(" ") {
		t.Fatalf("expected Down+Space on radio field")
	}
	if !sess.HandleInput("\t") {
		t.Fatalf("expected Tab to advance to checkbox field")
	}
	// Move to second checkbox ("verbose") and toggle it on (keeping default "dry-run").
	if !sess.HandleInput("\x1b[B") || !sess.HandleInput(" ") {
		t.Fatalf("expected Down+Space on checkbox field")
	}
	// Tab to text field (default "v1."), type "2".
	if !sess.HandleInput("\t") || !sess.HandleInput("2") {
		t.Fatalf("expected Tab and typing on text field")
	}
	// Enter on non-last field advances to number field (default "2"), backspace and type "5", then Enter submits.
	if !sess.HandleInput("\r") {
		t.Fatalf("expected Enter on text field to advance to number field")
	}
	if submitted != nil {
		t.Fatalf("Enter on non-last field must advance, not submit early")
	}
	if !sess.HandleInput("\x7f") || !sess.HandleInput("5") || !sess.HandleInput("\r") {
		t.Fatalf("expected Backspace, '5', Enter on last number field")
	}
	if submitted == nil || !submitted.Submitted {
		t.Fatalf("expected submitted FormSubmit, got %+v", submitted)
	}
	if submitted.Values["env"] != "prod" {
		t.Fatalf("env = %v, want prod", submitted.Values["env"])
	}
	flags, _ := submitted.Values["flags"].([]string)
	if len(flags) != 2 || flags[0] != "dry-run" || flags[1] != "verbose" {
		t.Fatalf("flags = %#v, want [dry-run verbose]", submitted.Values["flags"])
	}
	if submitted.Values["tag"] != "v1.2" {
		t.Fatalf("tag = %v, want v1.2", submitted.Values["tag"])
	}
	if submitted.Values["replicas"] != float64(5) {
		t.Fatalf("replicas = %#v, want float64(5)", submitted.Values["replicas"])
	}
}

func TestNoColorStripsPassThroughColorSGR(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 80})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()

	// Pass-through extension/host lines with 24-bit RGB escapes.
	coloredLine := "\x1b[38;2;255;128;0mHermes\x1b[0m \x1b[48;2;10;20;30mstatus\x1b[0m"
	buf.Reset()
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "m1", Index: 0, Node: fe.Lines{Lines: []string{coloredLine}}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock.below", Index: 0, Node: fe.Lines{Lines: []string{coloredLine}}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 1, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	out := buf.String()
	if strings.Contains(out, "\x1b[38;") || strings.Contains(out, "\x1b[48;") || strings.Contains(out, "\x1b[1;") || strings.Contains(out, "\x1b[0m") {
		t.Fatalf("NO_COLOR=1 leaked ANSI SGR escape sequences: %q", out)
	}
}

func TestArgumentAutocompleteDoesNotPrefixSlash(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 80})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()
	s := sess.(*session)

	// Case 1: completing subcommand argument (`/skin `) must NOT prefix `/poseidon`.
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "/skin ", Cursor: 6, Sendable: true}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock.below", Index: 1, Node: fe.Lines{Lines: []string{
				"  → poseidon   Deep ocean palette",
				"    ares       Crimson palette",
			}}},
		},
	}); err != nil {
		t.Fatalf("Apply arg completion: %v", err)
	}
	s.mu.Lock()
	argFrame := stripANSI(strings.Join(s.composeFrameLocked(80, 20), "\n"))
	s.mu.Unlock()
	if strings.Contains(argFrame, "/poseidon") || strings.Contains(argFrame, "/ares") {
		t.Fatalf("argument autocomplete should not prefix '/':\n%s", argFrame)
	}
	if !strings.Contains(argFrame, "poseidon") {
		t.Fatalf("expected bare argument 'poseidon' in autocomplete:\n%s", argFrame)
	}

	// Case 2: completing slash command name (`/sk`) SHOULD prefix `/skin`.
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Update, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "/sk", Cursor: 3, Sendable: true}},
			{Kind: fe.Update, Region: fe.RegionDock, ID: "dock.below", Index: 1, Node: fe.Lines{Lines: []string{
				"  → skin       Switch skin",
				"    skills     List skills",
			}}},
		},
	}); err != nil {
		t.Fatalf("Apply cmd completion: %v", err)
	}
	s.mu.Lock()
	cmdFrame := stripANSI(strings.Join(s.composeFrameLocked(80, 20), "\n"))
	s.mu.Unlock()
	if !strings.Contains(cmdFrame, "/skin") {
		t.Fatalf("command autocomplete should prefix '/skin':\n%s", cmdFrame)
	}
}

func TestCompactViewportKeepsComposerVisible(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 18})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()
	s := sess.(*session)

	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock.above", Index: 0, Node: fe.Lines{Lines: []string{
				"banner row 1", "banner row 2", "banner row 3", "banner row 4", "banner row 5", "banner row 6",
			}}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 1, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	s.mu.Lock()
	frame := s.composeFrameLocked(18, 5)
	s.mu.Unlock()
	if len(frame) != 5 {
		t.Fatalf("expected 5 rows, got %d", len(frame))
	}
	if !strings.Contains(stripANSI(frame[4]), "❯") {
		t.Fatalf("expected composer prompt visible on row 4 at 18x5, got %q", stripANSI(frame[4]))
	}
}

func TestEmptyStartupBannerRendersHidesAfterUserTurnAndNoColor(t *testing.T) {
	// 1. Wide color terminal: emerald PIG + golden HERMES block-art banner + subtitle + welcome box,
	//    and NO opaque full-screen purple background RGB.
	t.Setenv("NO_COLOR", "")
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 120})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()

	buf.Reset()
	if err := sess.Apply(fe.Frame{
		Theme: &fe.Theme{
			Name:   "hermes-default",
			Dark:   true,
			Colors: map[string]string{"pageBg": "#16141A"},
		},
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 0, Node: fe.Footer{
				Model:     "claude-sonnet-4",
				Cwd:       "~/workspace/demo",
				GitBranch: "main",
			}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 1, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply startup: %v", err)
	}
	raw := buf.String()
	plain := stripANSI(raw)
	if !strings.Contains(plain, "██████┐ ██┐ ██████┐") || !strings.Contains(plain, "██┐  ██┐███████┐██████┐") {
		t.Fatalf("expected 6-row shadowed PIG HERMES block-art banner on empty startup, got:\n%s", plain)
	}
	if !strings.Contains(plain, "☤ PiG-Hermes · Messenger of the Digital Gods") {
		t.Fatalf("expected Hermes subtitle on empty startup, got:\n%s", plain)
	}
	if !strings.Contains(plain, "Available Tools") || !strings.Contains(plain, "browser-use:") || !strings.Contains(plain, "file: patch, read_file") {
		t.Fatalf("expected upstream SessionPanel with Available Tools, got:\n%s", plain)
	}
	// Must emit PiG emerald 3-stop gradient (#25C99B -> 37;201;155, #48A381 -> 72;163;129, #32775E -> 50;119;94)
	// AND Hermes 3-stop gold gradient (#FFD700 -> 255;215;0, #FFBF00 -> 255;191;0, #CD7F32 -> 205;127;50).
	for _, sgr := range []string{
		"\x1b[1;38;2;37;201;155m",
		"\x1b[1;38;2;72;163;129m",
		"\x1b[1;38;2;50;119;94m",
		"\x1b[1;38;2;255;215;0m",
		"\x1b[1;38;2;255;191;0m",
		"\x1b[1;38;2;205;127;50m",
	} {
		if !strings.Contains(raw, sgr) {
			t.Fatalf("expected PIG HERMES gradient SGR %q in startup banner", sgr)
		}
	}
	if strings.Contains(raw, "\x1b[48;2;22;20;26m") || strings.Contains(raw, "\x1b[48;2;20;20;34m") {
		t.Fatalf("must NOT emit opaque full-screen purple background codes, got %q", raw)
	}

	// 2. After a user message enters the transcript, the empty-startup banner must hide.
	buf.Reset()
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "u1", Index: 0, Node: fe.MarkdownText{Role: fe.RoleUser, Text: "explain this repo"}},
		},
	}); err != nil {
		t.Fatalf("Apply user turn: %v", err)
	}
	afterPlain := stripANSI(buf.String())
	if strings.Contains(afterPlain, "Messenger of the Digital Gods") || strings.Contains(afterPlain, "██████┐ ██┐ ██████┐") || strings.Contains(afterPlain, "██┐  ██┐███████┐██████┐") {
		t.Fatalf("expected empty-startup banner to hide after user turn, got:\n%s", afterPlain)
	}
	if !strings.Contains(afterPlain, "explain this repo") {
		t.Fatalf("expected user message in transcript, got:\n%s", afterPlain)
	}

	// 3. NO_COLOR=1: banner still renders in plain text with 0 color SGRs.
	t.Setenv("NO_COLOR", "1")
	var ncBuf bytes.Buffer
	ncSess, err := Frontend().Open(fe.Env{Out: &ncBuf, Columns: 120})
	if err != nil {
		t.Fatalf("Open NO_COLOR: %v", err)
	}
	defer func() { _ = ncSess.Close() }()
	ncBuf.Reset()
	if err := ncSess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 0, Node: fe.Footer{Model: "claude-sonnet-4", Cwd: "~/demo", GitBranch: "main"}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 1, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply NO_COLOR: %v", err)
	}
	ncRaw := ncBuf.String()
	if strings.Contains(ncRaw, "\x1b[38;") || strings.Contains(ncRaw, "\x1b[48;") || strings.Contains(ncRaw, "\x1b[49m") || strings.Contains(ncRaw, "\x1b[1;") || strings.Contains(ncRaw, "\x1b[0m") {
		t.Fatalf("NO_COLOR=1 startup banner leaked color SGR escape sequences: %q", ncRaw)
	}
	if !strings.Contains(ncRaw, "☤ PiG-Hermes · Messenger of the Digital Gods") {
		t.Fatalf("expected plain startup banner text under NO_COLOR=1, got:\n%s", ncRaw)
	}
}

func TestEmptyStartupBannerOMHBrandTouches(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 120})
	if err != nil {
		t.Fatalf("Open OMH: %v", err)
	}
	defer func() { _ = sess.Close() }()
	buf.Reset()
	if err := sess.Apply(fe.Frame{
		Mark: &fe.Mark{
			Width:  16,
			Height: 14,
			Pixels: []fe.MarkPixel{
				{X: 4, Y: 0, Color: "#FDE047"},
				{X: 1, Y: 5, Color: "#00CED1"},
				{X: 4, Y: 4, Color: "#48A381"},
			},
		},
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 0, Node: fe.Footer{
				Model:     "claude-sonnet-5.5",
				Cwd:       "~/piggy",
				GitBranch: "main",
			}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 1, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply OMH: %v", err)
	}
	raw := buf.String()
	plain := stripANSI(raw)
	for _, want := range []string{"Oh-My-Hermes PiG", "Crowned Winged-Pig", "Available Tools"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("expected OMH banner to include %q, got:\n%s", want, plain)
		}
	}
	// Must emit PiG emerald 3-stop gradient (#25C99B/#48A381/#32775E) and Hermes gold 3-stop gradient
	// (#FFD700/#FFBF00/#CD7F32).
	for _, sgr := range []string{
		"37;201;155",
		"72;163;129",
		"50;119;94",
		"255;215;0",
		"255;191;0",
		"205;127;50",
	} {
		if !strings.Contains(raw, sgr) {
			t.Fatalf("expected OMH banner to include color SGR %q", sgr)
		}
	}
	if !strings.Contains(plain, "█▀█ █ █▀▀") && !strings.Contains(plain, "██████┐ ██┐ ██████┐") {
		t.Fatalf("expected OMH banner to include emerald PIG block-art prefix, got:\n%s", plain)
	}
}

func TestEmptyStartupBannerSetupRequiredVsWelcomeAndHermesHome(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	hermesHome := t.TempDir()
	if err := os.WriteFile(filepath.Join(hermesHome, "config.yaml"), []byte("model:\n  default: gpt-6.1-sol\n"), 0o600); err != nil {
		t.Fatalf("write config.yaml: %v", err)
	}
	if err := os.WriteFile(filepath.Join(hermesHome, "SOUL.md"), []byte("Be concise."), 0o600); err != nil {
		t.Fatalf("write SOUL.md: %v", err)
	}
	for _, sk := range []string{"alpha", "beta"} {
		if err := os.MkdirAll(filepath.Join(hermesHome, "skills", sk), 0o755); err != nil {
			t.Fatalf("mkdir skill %s: %v", sk, err)
		}
	}
	t.Setenv("HERMES_HOME", hermesHome)

	// 1. Unconfigured models (empty, "unknown", "default") must render the Setup Required box.
	for _, unconfigured := range []string{"", "unknown", "default"} {
		var buf bytes.Buffer
		sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 120})
		if err != nil {
			t.Fatalf("Open(%q): %v", unconfigured, err)
		}
		buf.Reset()
		if err := sess.Apply(fe.Frame{
			Ops: []fe.Op{
				{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 0, Node: fe.Footer{
					Model:     unconfigured,
					Cwd:       "~/workspace/demo",
					GitBranch: "main",
				}},
				{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 1, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
			},
		}); err != nil {
			_ = sess.Close()
			t.Fatalf("Apply(%q): %v", unconfigured, err)
		}
		_ = sess.Close()
		plain := stripANSI(buf.String())
		for _, want := range []string{
			"Setup Required",
			"Hermes needs a model provider before the TUI can start a session.",
			"Actions",
			"/setup",
			"run the first-time setup wizard in-place (adds a provider)",
			"/model",
			"pick a model (needs a session — add a provider first)",
			"Ctrl+C",
			"exit and run `pig-hermes setup` manually",
			"Run `pig-hermes dashboard` to configure providers & models in the web UI.",
		} {
			if !strings.Contains(plain, want) {
				t.Fatalf("model=%q: expected Setup Required box to contain %q, got:\n%s", unconfigured, want, plain)
			}
		}
		if strings.Contains(plain, "Session ready on") {
			t.Fatalf("model=%q: Setup Required box must not show 'Session ready on', got:\n%s", unconfigured, plain)
		}
	}

	// 2. Real active model must render upstream SessionPanel with braille art, model, CWD,
	//    Available Tools, Available Skills, and /help for commands.
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 120})
	if err != nil {
		t.Fatalf("Open active: %v", err)
	}
	defer func() { _ = sess.Close() }()
	buf.Reset()
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 0, Node: fe.Footer{
				Model:     "gpt-6.1-sol",
				Cwd:       "~/workspace/demo",
				GitBranch: "main",
			}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 1, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply active: %v", err)
	}
	plain := stripANSI(buf.String())
	for _, want := range []string{
		"PiG-Hermes",
		"Available Tools",
		"browser-use: browser_exec",
		"file: patch, read_file, search_files, write_file",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("expected SessionPanel to contain %q, got:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "Setup Required") {
		t.Fatalf("active model must not show Setup Required, got:\n%s", plain)
	}
}

func TestRound5TurnParityRendering(t *testing.T) {
	p := paletteFromTheme(&fe.Theme{})
	// 1. Thinking collapses by default matching upstream thinking.tsx:741.
	th := fe.Thinking{Text: "Checking notes.txt before patching."}
	thLines := renderThinkingNode(th, 100, p)
	if len(thLines) != 1 || !strings.Contains(stripANSI(thLines[0]), "▸ Thinking") {
		t.Fatalf("expected single collapsed Thinking line, got %#v", thLines)
	}

	// 2. Shell compound summary, todo_list planning count, and bare Clarify preview.
	if got := hermesToolArgPreview(fe.ToolCard{Name: "terminal", Arguments: map[string]any{"command": "sleep 4 && echo MID_OK"}}); got != "sleep 4 + 1 command" {
		t.Fatalf("shell preview = %q, want %q", got, "sleep 4 + 1 command")
	}
	if got := hermesToolArgPreview(fe.ToolCard{Name: "todo_list", Arguments: map[string]any{"todos": []any{map[string]any{"id": "1"}, map[string]any{"id": "2"}}}}); got != "planning 2 task(s)" {
		t.Fatalf("todo_list preview = %q, want %q", got, "planning 2 task(s)")
	}
	if got := hermesToolArgPreview(fe.ToolCard{Name: "clarify", Arguments: map[string]any{"question": "Pick one"}}); got != "Pick one" {
		t.Fatalf("clarify preview = %q, want %q", got, "Pick one")
	}

	// 3. Long inline diff header wraps onto two lines instead of truncating b/<path>.
	longPath := "/private/var/folders/_l/very-long-temp-directory-path/work/notes.txt"
	diffLines := renderUpstreamInlineDiff(longPath, "@@ -1,1 +1,1 @@\n-beta\n+BETA\n", 90, p)
	if len(diffLines) < 2 || !strings.Contains(stripANSI(diffLines[0]), "→") || !strings.Contains(stripANSI(diffLines[1]), "b/") {
		t.Fatalf("expected wrapped a/→ and b/ diff header lines, got %#v", diffLines)
	}

	// 4. Outer host overlay frame stripped when inner component already uses ╔...╗.
	wrapped := []string{
		"┌ Approval Required ─────────┐",
		"│╔═ ⚠ approval required ═════│",
		"│║ rm -rf /tmp/x             │",
		"│╚═══════════════════════════│",
		"│                            │",
		"└────────────────────────────┘",
	}
	unwrapped := stripOuterHostBoxIfDoubleFramed(wrapped)
	if len(unwrapped) != 3 || !strings.Contains(unwrapped[0], "╔═") {
		t.Fatalf("expected 3 unwrapped double-bordered lines, got %#v", unwrapped)
	}
}

func TestRound7InlineDialogFooterStripAndSigmaGrouping(t *testing.T) {
	// 1a. trimInlineDialogAtMarker cuts strictly at __HERMES_INLINE_END__: and preserves
	//     dialog lines that look like paths (e.g. "/etc/hosts (system)").
	blob := []string{
		" ask 1 question",
		" ▸ /etc/hosts (system)",
		" 0/1 answered · ↑/↓ select · Enter confirm and continue · Esc cancel",
		"__HERMES_INLINE_END__:b64:eyJraW5kIjoiY2xhcmlmeSJ9",
		"/private/tmp/work (main) • Inspect notes.txt",
		"↑1.2k ↓85 1.0%/128k (auto)                    (stub) stub-hermes-1 • medium",
		"☤ default · default · mem 0%",
	}
	got := trimInlineDialogAtMarker(blob)
	if len(got) != 3 || got[1] != " ▸ /etc/hosts (system)" {
		t.Fatalf("expected 3 dialog lines preserving path-like row, got %d: %#v", len(got), got)
	}
	// 1b. Marker at very end with no trailing footer after it.
	noFooter := []string{
		" ▸ /etc/hosts (system)",
		"__HERMES_INLINE_END__:b64:eyJraW5kIjoiY2xhcmlmeSJ9",
	}
	gotNoFooter := trimInlineDialogAtMarker(noFooter)
	if len(gotNoFooter) != 1 || gotNoFooter[0] != " ▸ /etc/hosts (system)" {
		t.Fatalf("expected 1 line with no footer after marker, got %#v", gotNoFooter)
	}
	// 1c. No marker present leaves lines untouched (even if last line looks like a path).
	noMarker := []string{"/etc/hosts (system)"}
	if gotUnchanged := trimInlineDialogAtMarker(noMarker); len(gotUnchanged) != 1 {
		t.Fatalf("expected lines without marker untouched, got %#v", gotUnchanged)
	}
	// 2. Thinking-only AssistantTurn groups with following ToolCard into `├─ ▸ Thinking / ├─ ▾ Tool calls / └─ Σ ~N total`.
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 120})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "a1", Index: 0, Node: fe.AssistantTurn{
				Parts: []fe.AssistantPart{{Thinking: &fe.Thinking{Text: "Let me inspect notes.txt first."}}},
			}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "t1", Index: 1, Node: fe.ToolCard{
				Name: "read_file", Arguments: map[string]any{"path": "notes.txt"}, Output: "alpha\nbeta\n", Status: fe.ToolDone,
			}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 0, Node: fe.Footer{Model: "stub-hermes-1", Cwd: "/tmp/work"}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 1, Node: fe.Editor{Text: "", Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	plain := stripANSI(buf.String())
	for _, want := range []string{"├─ ▸ Thinking", "├─ ▾ Tool calls (1)", "└─ Σ ~"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("expected grouped ToolTrail containing %q, got:\n%s", want, plain)
		}
	}
}

func TestCtrlCThreeWayComposerRule(t *testing.T) {
	// 1. Draft while idle -> clears draft (does not interrupt or exit).
	var edits []fe.Edit
	interrupts := 0
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{
		Out:       &buf,
		Columns:   100,
		Edit:      func(e fe.Edit) { edits = append(edits, e) },
		Interrupt: func() { interrupts++ },
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()
	_ = sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "hello draft", Cursor: 11, Sendable: true}},
		},
	})
	if consumed := sess.HandleInput("\x03"); !consumed {
		t.Fatalf("draft while idle: expected Ctrl+C consumed")
	}
	if len(edits) != 1 || edits[0].Text != "" || edits[0].To != 11 || interrupts != 0 {
		t.Fatalf("draft while idle: edits=%+v interrupts=%d", edits, interrupts)
	}

	// 2. Draft while busy -> STILL clears draft (never interrupts mid-stream).
	edits = nil
	_ = sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "working", Index: 1, Node: fe.Working{Message: "Working"}},
		},
	})
	if consumed := sess.HandleInput("\x03"); !consumed {
		t.Fatalf("draft while busy: expected Ctrl+C consumed")
	}
	if len(edits) != 1 || edits[0].Text != "" || interrupts != 0 {
		t.Fatalf("draft while busy: edits=%+v interrupts=%d (want clear, 0 interrupts)", edits, interrupts)
	}

	// 3. Empty composer while busy -> interrupts active turn.
	edits = nil
	_ = sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Update, Region: fe.RegionDock, ID: "editor", Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	})
	if consumed := sess.HandleInput("\x03"); !consumed {
		t.Fatalf("empty while busy: expected Ctrl+C consumed")
	}
	if interrupts != 1 || len(edits) != 0 {
		t.Fatalf("empty while busy: interrupts=%d edits=%+v (want 1 interrupt)", interrupts, edits)
	}

	// 4. Empty composer while idle -> falls through (returns false) for PiG exit path.
	interrupts = 0
	_ = sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Remove, Region: fe.RegionDock, ID: "working"},
		},
	})
	if consumed := sess.HandleInput("\x03"); consumed {
		t.Fatalf("empty while idle: expected Ctrl+C to fall through (false) to exit path")
	}
	if interrupts != 0 || len(edits) != 0 {
		t.Fatalf("empty while idle: interrupts=%d edits=%+v", interrupts, edits)
	}
}

func TestRound8MidTurnToolTrailHidesThinkingAndSigmaUntilSettled(t *testing.T) {
	p := paletteFromTheme(&fe.Theme{})
	th := &fe.Thinking{Text: "Checking workspace."}
	running := []fe.ToolCard{{Name: "terminal", Arguments: map[string]any{"command": "sleep 4"}, Status: fe.ToolRunning}}
	midLines := renderToolTrailGroup(th, running, 100, p)
	midPlain := stripANSI(strings.Join(midLines, "\n"))
	if strings.Contains(midPlain, "Thinking") || strings.Contains(midPlain, "Σ") {
		t.Fatalf("mid-turn running tool must hide Thinking and Σ total, got:\n%s", midPlain)
	}
	if !strings.Contains(midPlain, "└─ ▾ Tool calls (1)") {
		t.Fatalf("mid-turn running tool expected `└─ ▾ Tool calls (1)`, got:\n%s", midPlain)
	}

	done := []fe.ToolCard{{Name: "terminal", Arguments: map[string]any{"command": "sleep 4"}, Output: "MID_OK\n", Status: fe.ToolDone}}
	doneLines := renderToolTrailGroup(th, done, 100, p)
	donePlain := stripANSI(strings.Join(doneLines, "\n"))
	for _, want := range []string{"├─ ▸ Thinking", "├─ ▾ Tool calls (1)", "└─ Σ ~"} {
		if !strings.Contains(donePlain, want) {
			t.Fatalf("settled tool expected %q, got:\n%s", want, donePlain)
		}
	}
}

func TestRound10InterruptDropsCancelledTrailAndInlineDiffSplitsGroup(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 120})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()

	// 1. Cancelled tool followed by "Operation aborted" drops the cancelled trail and renders `·  interrupted`.
	_ = sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "u1", Index: 0, Node: fe.MarkdownText{Role: fe.RoleUser, Text: "sleep 12"}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "t1", Index: 1, Node: fe.ToolCard{Name: "terminal", Arguments: map[string]any{"command": "sleep 12"}, Status: fe.ToolCancelled}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "a1", Index: 2, Node: fe.AssistantTurn{TerminalError: []string{"Operation aborted"}}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 0, Node: fe.Footer{Model: "stub-hermes-1", Cwd: "/tmp/work"}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 1, Node: fe.Editor{Text: "", Sendable: true}},
		},
	})
	plain := stripANSI(buf.String())
	if strings.Contains(plain, "Tool calls") || strings.Contains(plain, "⊘ Terminal") {
		t.Fatalf("interrupted turn should drop cancelled tool trail, got:\n%s", plain)
	}
	if !strings.Contains(plain, "·  interrupted") {
		t.Fatalf("interrupted turn should show `·  interrupted`, got:\n%s", plain)
	}

	// 2. Patch with inline diff followed by Terminal splits into two separate ToolTrail groups.
	buf.Reset()
	var buf2 bytes.Buffer
	sess2, err := Frontend().Open(fe.Env{Out: &buf2, Columns: 120})
	if err != nil {
		t.Fatalf("Open2: %v", err)
	}
	defer func() { _ = sess2.Close() }()
	_ = sess2.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "p1", Index: 0, Node: fe.ToolCard{
				Name: "patch", Arguments: map[string]any{"path": "notes.txt"},
				Diff: &fe.Diff{Path: "notes.txt", Text: "@@ -1,1 +1,1 @@\n-beta\n+BETA\n"}, Status: fe.ToolDone,
			}},
			{Kind: fe.Insert, Region: fe.RegionMain, ID: "c1", Index: 1, Node: fe.ToolCard{
				Name: "terminal", Arguments: map[string]any{"command": "echo OK"}, Output: "OK\n", Status: fe.ToolDone,
			}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 0, Node: fe.Footer{Model: "stub-hermes-1", Cwd: "/tmp/work"}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 1, Node: fe.Editor{Text: "", Sendable: true}},
		},
	})
	plain2 := stripANSI(buf2.String())
	if strings.Count(plain2, "Tool calls (1)") < 2 {
		t.Fatalf("expected Patch and Terminal split into 2 separate `Tool calls (1)` trails, got:\n%s", plain2)
	}
}
