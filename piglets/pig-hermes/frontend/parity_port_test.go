package frontend

import (
	"bytes"
	"strings"
	"testing"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

func TestMarkdownMathUnicodeAndBoxed(t *testing.T) {
	got := texToUnicode(`\forall x \in \mathbb{R}, \frac{a+b}{c} \le \infty \implies x^{2} + x_{1} = \boxed{42}`)
	for _, want := range []string{"∀", "∈", "ℝ", "(a+b)/c", "≤", "∞", "⟹", "²", "₁", mathBoxOpen + "42" + mathBoxClose} {
		if !strings.Contains(got, want) {
			t.Fatalf("texToUnicode missing %q in %q", want, got)
		}
	}
	// Word-boundary protection: \pix must not turn into πx.
	if out := texToUnicode(`\pix + \pi`); out != `\pix + π` {
		t.Fatalf("word boundary failed: got %q", out)
	}
	// Multi-char fallback script: ^{i\pi} -> ^(iπ)
	if out := texToUnicode(`e^{i\pi}`); out != "e^(iπ)" {
		t.Fatalf("script fallback failed: got %q", out)
	}
	// Display math + inline math inside markdown.
	p := defaultPalette()
	md := "Inline $x^2 + \\alpha$ and \\(\\beta\\).\n\n$$\n\\sum_{i=1}^{n} i = \\frac{n(n+1)}{2}\n$$\n\nPrice is $5 to $10."
	lines := renderMarkdownLines(md, 80, p)
	plain := stripANSI(strings.Join(lines, "\n"))
	if !strings.Contains(plain, "x² + α") || !strings.Contains(plain, "β") {
		t.Fatalf("inline math not rendered: %s", plain)
	}
	if !strings.Contains(plain, "∑ᵢ₌₁ⁿ") || !strings.Contains(plain, "(n(n+1))/2") {
		t.Fatalf("display math not rendered: %s", plain)
	}
	if !strings.Contains(plain, "$5 to $10") {
		t.Fatalf("currency was mistakenly parsed as math: %s", plain)
	}
}

func TestMarkdownAllBlockAndInlineTypes(t *testing.T) {
	p := defaultPalette()
	md := strings.Join([]string{
		"[[audio_as_voice]]",
		"MEDIA: /tmp/demo.png",
		"Setext Title",
		"============",
		"A ~~strike~~, ==mark==, __bold__, __init__, _italic_, foo_bar_baz, ^2^, ~n~, ![alt](https://img.example/a.png), [Docs](https://example.com), <user@example.com>, https://hermes.example/test., [^1].",
		"",
		"- [ ] todo open",
		"- [x] todo done",
		"1) first item",
		"",
		">> nested quote",
		"",
		"Term",
		": definition line",
		"",
		"[^1]: footnote body",
		"  continuation line",
		"",
		"<details>",
		"<summary>Click me</summary>",
		"</details>",
		"",
		"```diff",
		"@@ -1,1 +1,1 @@",
		"-old",
		"+new",
		"```",
		"",
		"~~~md",
		"# Nested Heading",
		"~~~",
	}, "\n")
	lines := renderMarkdownLines(md, 100, p)
	joined := strings.Join(lines, "\n")
	plain := stripANSI(joined)

	if strings.Contains(plain, "audio_as_voice") {
		t.Fatalf("audio directive was not stripped:\n%s", plain)
	}
	for _, want := range []string{
		"▸ /tmp/demo.png",
		"Setext Title",
		"__init__",
		"foo_bar_baz",
		"^2",
		"_n",
		"[image: alt] https://img.example/a.png",
		"Docs",
		"user@example.com",
		"https://hermes.example/test.",
		"[1]",
		"☐ todo open",
		"☑ todo done",
		"1. first item",
		"│ nested quote",
		"Term",
		" · definition line",
		"[1] footnote body",
		"▶ Click me",
		"Nested Heading",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("missing %q in markdown output:\n%s", want, plain)
		}
	}
	if !strings.Contains(joined, "\x1b]8;;file:///tmp/demo.png\x1b\\") {
		t.Fatalf("MEDIA line missing OSC-8 file:// hyperlink:\n%q", joined)
	}
	if !strings.Contains(joined, "\x1b]8;;https://example.com\x1b\\") {
		t.Fatalf("markdown link missing OSC-8 hyperlink")
	}
}

func TestMarkdownTablesAlignmentAndNarrowFallback(t *testing.T) {
	p := defaultPalette()
	table := "| Name | Count | Align |\n| :--- | :---: | ---: |\n| Alpha | 1 | 100 |\n| Beta | 22 | 5 |"
	wide := renderMarkdownLines(table, 80, p)
	widePlain := stripANSI(strings.Join(wide, "\n"))
	if !strings.Contains(widePlain, "─────") || !strings.Contains(widePlain, "Alpha") || !strings.Contains(widePlain, "  100") {
		t.Fatalf("wide table rendering unexpected:\n%s", widePlain)
	}
	// Very narrow width triggers vertical card fallback (`Header: value`).
	narrowTable := "| ColumnOne | ColumnTwo | ColumnThree | ColumnFour | ColumnFive |\n| --- | --- | --- | --- | --- |\n| LongValueAlpha | LongValueBeta | LongValueGamma | LongValueDelta | LongValueEpsilon |"
	narrow := renderMarkdownLines(narrowTable, 30, p)
	narrowPlain := stripANSI(strings.Join(narrow, "\n"))
	if !strings.Contains(narrowPlain, "ColumnOne:") || !strings.Contains(narrowPlain, "LongValueAlpha") {
		t.Fatalf("expected vertical card fallback on narrow table:\n%s", narrowPlain)
	}
}

func TestEmojiVS16Presentation(t *testing.T) {
	if got := ensureEmojiPresentation("☀ and ☀\uFE0F and ☀\uFE0E"); got != "☀\uFE0F and ☀\uFE0F and ☀\uFE0E" {
		t.Fatalf("unexpected VS16 normalization: %q", got)
	}
}

func TestTerminalCapabilitiesSyncOutputMouseAndColors(t *testing.T) {
	mkEnv := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	// DEC 2026 gating: off in tmux/Zellij, on in Ghostty/iTerm2/Kitty/VTE>=6800.
	if isSynchronizedOutputSupported(mkEnv(map[string]string{"TMUX": "/tmp/tmux", "TERM_PROGRAM": "ghostty"})) {
		t.Fatalf("expected DEC 2026 off inside TMUX")
	}
	if isSynchronizedOutputSupported(mkEnv(map[string]string{"ZELLIJ": "0", "TERM_PROGRAM": "WezTerm"})) {
		t.Fatalf("expected DEC 2026 off inside ZELLIJ")
	}
	if !isSynchronizedOutputSupported(mkEnv(map[string]string{"TERM_PROGRAM": "ghostty"})) {
		t.Fatalf("expected DEC 2026 on in ghostty")
	}
	if !isSynchronizedOutputSupported(mkEnv(map[string]string{"VTE_VERSION": "7200"})) {
		t.Fatalf("expected DEC 2026 on for VTE >= 6800")
	}

	// Mouse presets.
	if got := enableMouseTrackingFor(MouseModeOff); got != "" {
		t.Fatalf("expected empty off preset, got %q", got)
	}
	if got := enableMouseTrackingFor(MouseModeWheel); got != "\x1b[?1000h\x1b[?1006h" {
		t.Fatalf("unexpected wheel preset: %q", got)
	}
	if got := enableMouseTrackingFor(MouseModeButtons); got != "\x1b[?1000h\x1b[?1002h\x1b[?1006h" {
		t.Fatalf("unexpected buttons preset: %q", got)
	}
	if got := enableMouseTrackingFor(MouseModeAll); got != "\x1b[?1000h\x1b[?1002h\x1b[?1003h\x1b[?1006h" {
		t.Fatalf("unexpected all preset: %q", got)
	}

	// Color level clamping & Apple_Terminal 8-bit / dim fallback.
	vscodePol := resolveTerminalColorPolicy(mkEnv(map[string]string{"TERM_PROGRAM": "vscode", "TERM": "xterm-256color"}))
	if vscodePol.level != ColorLevelTrue {
		t.Fatalf("expected vscode level boost to truecolor, got %v", vscodePol.level)
	}
	tmuxPol := resolveTerminalColorPolicy(mkEnv(map[string]string{"TERM_PROGRAM": "vscode", "TMUX": "1", "COLORTERM": "truecolor"}))
	if tmuxPol.level != ColorLevel256 {
		t.Fatalf("expected tmux clamp to 256, got %v", tmuxPol.level)
	}
	applePol := resolveTerminalColorPolicy(mkEnv(map[string]string{"TERM_PROGRAM": "Apple_Terminal"}))
	if applePol.level != ColorLevel256 || !applePol.richAppleEightBit || applePol.useAnsiDim || applePol.dimFallbackHex == "" {
		t.Fatalf("unexpected Apple_Terminal policy: %+v", applePol)
	}
	downgraded := downgradeLineColors("\x1b[38;2;255;215;0mGold\x1b[0m", applePol)
	if !strings.Contains(downgraded, "\x1b[38;5;") || strings.Contains(downgraded, "38;2;") {
		t.Fatalf("expected 24-bit color downgraded to 256-color, got %q", downgraded)
	}
}

func TestTranscriptSelectionSoftWrapRejoinAndHyperlinks(t *testing.T) {
	sel := transcriptSelection{
		anchor: &screenPoint{row: 0, col: 4},
		focus:  &screenPoint{row: 2, col: 10},
	}
	plainRows := []string{
		" ┊  hello world",
		" ┊  continued line",
		" ┊  second para",
	}
	softWrap := []bool{false, true, false}
	noSelect := []int{4, 4, 4}
	got := extractSelectedTranscriptText(&sel, plainRows, softWrap, noSelect)
	want := "hello worldcontinued line\nsecond"
	if got != want {
		t.Fatalf("soft-wrap rejoin mismatch:\ngot:  %q\nwant: %q", got, want)
	}

	// Hyperlink extraction (OSC-8 and plain URL).
	oscLine := "Visit " + osc8Hyperlink("https://hermes.ai/docs", "Docs") + " now"
	if u := extractHyperlinkAt(oscLine, 7); u != "https://hermes.ai/docs" {
		t.Fatalf("OSC-8 hyperlink extraction failed: got %q", u)
	}
	plainURL := "See https://example.org/path, thanks"
	if u := extractHyperlinkAt(plainURL, 10); u != "https://example.org/path" {
		t.Fatalf("plain URL extraction failed: got %q", u)
	}
}

func TestClickToToggleToolTrailAndComposerSelectionRedo(t *testing.T) {
	var buf bytes.Buffer
	var edits []fe.Edit
	undone := 0
	sess, err := Frontend().Open(fe.Env{
		Out:     &buf,
		Columns: 80,
		Edit:    func(e fe.Edit) { edits = append(edits, e) },
		Undo:    func() { undone++ },
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer sess.Close()
	s := sess.(*session)

	if err := sess.Apply(fe.Frame{Ops: []fe.Op{
		{Region: fe.RegionMain, Kind: fe.Insert, Index: 0, ID: "tc1", Node: fe.ToolCard{
			Name: "terminal", Header: "terminal", Arguments: map[string]any{"command": "echo hi"}, Status: fe.ToolDone,
		}},
		{Region: fe.RegionDock, Kind: fe.Insert, Index: 0, ID: "editor", Node: fe.Editor{
			Text: "hello world", Cursor: 5, Sendable: true,
		}},
	}}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	// Click on the Tool calls header row to collapse it.
	if len(s.lastToggleHits) == 0 {
		t.Fatalf("expected toggle hitbox for Tool calls header")
	}
	hitRow := s.lastToggleHits[0].viewportRow
	// Press + release at hitRow (1-based SGR coords).
	s.HandleInput("\x1b[<0;5;" + itoa(hitRow+1) + "M")
	s.HandleInput("\x1b[<0;5;" + itoa(hitRow+1) + "m")
	if !strings.Contains(stripANSI(strings.Join(s.lastComposed, "\n")), "▸ Tool calls (1)") {
		t.Fatalf("expected Tool calls header to collapse on click:\n%s", stripANSI(strings.Join(s.lastComposed, "\n")))
	}

	// Shift+Right extends composer selection; Backspace deletes selected range.
	if !s.HandleInput("\x1b[1;2C") {
		t.Fatalf("expected Shift+Right to be handled")
	}
	if !s.inputSel.hasRange() {
		t.Fatalf("expected active composer selection after Shift+Right")
	}
	// Ctrl+Z pushes redo snapshot and calls env.Undo; Ctrl+Y restores via env.Edit.
	s.HandleInput("\x1a")
	if undone != 1 {
		t.Fatalf("expected Undo to be called once, got %d", undone)
	}
	editsBefore := len(edits)
	s.HandleInput("\x19")
	if len(edits) <= editsBefore {
		t.Fatalf("expected Ctrl+Y redo to emit fe.Edit")
	}
}

func itoa(n int) string {
	return strings.TrimSpace(string(rune('0'+n/10)) + string(rune('0'+n%10)))
}

func TestTodoPanelQueuedMessagesAndOverlays(t *testing.T) {
	p := defaultPalette()
	todos := []TodoItem{
		{ID: "1", Content: "Parent task", Status: "in_progress"},
		{ID: "2", Content: "Child done", Status: "completed", Parent: "1"},
		{ID: "3", Content: "Pending item", Status: "pending"},
	}
	todoLines := renderTodoPanel(todos, false, true, 80, p)
	todoPlain := stripANSI(strings.Join(todoLines, "\n"))
	if !strings.Contains(todoPlain, "Tasks (1/3)") || !strings.Contains(todoPlain, "(2 incomplete)") || !strings.Contains(todoPlain, "[>] Parent task") || !strings.Contains(todoPlain, "[x] Child done") {
		t.Fatalf("unexpected TodoPanel output:\n%s", todoPlain)
	}

	// QueuedMessages 3-row sliding window.
	qLines := renderQueuedMessages([]string{"one", "two", "three", "four", "five"}, 2, 80, p)
	qPlain := stripANSI(strings.Join(qLines, "\n"))
	if !strings.Contains(qPlain, "Queued (5) · editing #3") || !strings.Contains(qPlain, "▸ 3. three") || !strings.Contains(qPlain, "+1 more") {
		t.Fatalf("unexpected QueuedMessages output:\n%s", qPlain)
	}

	// Paste chip formatting & shiftSpan.
	chip := pasteTokenLabel("line one\nline two\nline three\nline four", 4)
	if !strings.HasPrefix(chip, "[[ ") || !strings.Contains(chip, "+4 lines") || !strings.HasSuffix(chip, " ]]") {
		t.Fatalf("unexpected paste chip: %q", chip)
	}
	if sp, ok := shiftPasteSpan("abCDxy", "a1bCDxy", pasteSpan{start: 2, end: 4}); !ok || sp.start != 3 || sp.end != 5 {
		t.Fatalf("shiftPasteSpan failed: %+v %v", sp, ok)
	}

	// ModelPicker command builder & SkillsHub box.
	if cmd := modelPickerCommand("gpt-5", "openai", true, "high"); cmd != "gpt-5 --provider openai --reasoning high --global" {
		t.Fatalf("unexpected modelPickerCommand: %q", cmd)
	}
	hub := renderSkillsHubBox("category", "Skills Hub", []string{"coding", "research"}, 0, "", 80, p)
	if !strings.Contains(stripANSI(strings.Join(hub, "\n")), "▸ coding") {
		t.Fatalf("unexpected SkillsHub output")
	}

	// RewindBrowse Esc-Esc activation.
	var buf bytes.Buffer
	sess, _ := Frontend().Open(fe.Env{Out: &buf, Columns: 80})
	defer sess.Close()
	s := sess.(*session)
	_ = sess.Apply(fe.Frame{Ops: []fe.Op{
		{Region: fe.RegionMain, Kind: fe.Insert, Index: 0, ID: "u1", Node: fe.MarkdownText{Role: fe.RoleUser, Text: "first prompt"}},
		{Region: fe.RegionMain, Kind: fe.Insert, Index: 1, ID: "u2", Node: fe.MarkdownText{Role: fe.RoleUser, Text: "second prompt"}},
		{Region: fe.RegionDock, Kind: fe.Insert, Index: 0, ID: "editor", Node: fe.Editor{Text: "", Sendable: true}},
	}})
	s.HandleInput("\x1b")
	s.HandleInput("\x1b")
	if !s.rewind.Active || s.rewind.Idx != 1 {
		t.Fatalf("expected Esc-Esc to activate RewindBrowse on latest prompt, got %+v", s.rewind)
	}
	s.HandleInput("h")
	if s.rewind.Idx != 0 {
		t.Fatalf("expected h to move to older prompt, got %d", s.rewind.Idx)
	}
}
