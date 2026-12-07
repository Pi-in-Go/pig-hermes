package frontend

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

func TestUpstreamSessionPanelAndWelcomeDataWidget(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 120, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()

	wd := WelcomeData{
		Toolsets: []WelcomeToolsetEntry{
			{Name: "browser-use", Count: 1, Tools: []string{"browser_exec"}},
			{Name: "file", Count: 4, Tools: []string{"patch", "read_file", "search_files", "write_file"}},
			{Name: "terminal", Count: 2, Tools: []string{"process_manage", "terminal"}},
		},
		Skills: []WelcomeSkillEntry{
			{Name: "go-test", Category: "coding"},
			{Name: "git-flow", Category: "git"},
		},
		SkillsCount: 2,
		ToolsCount:  7,
		Version:     "2026.9.24",
		ReleaseDate: "2026-09-24",
		SessionID:   "5b1b1019",
		Cwd:         "/tmp/demo-project",
	}
	rawWD, _ := json.Marshal(wd)
	// Simulate PiG's Text widget wrapping the long JSON across 120-column lines.
	wrapped := []string{}
	payload := "__HERMES_WELCOME_DATA__:" + string(rawWD)
	for len(payload) > 80 {
		wrapped = append(wrapped, payload[:80])
		payload = payload[80:]
	}
	if payload != "" {
		wrapped = append(wrapped, payload)
	}

	buf.Reset()
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock.above", Index: 0, Node: fe.Lines{Lines: wrapped}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 1, Node: fe.Footer{Model: "gpt-6.1-sol", Cwd: "/tmp/demo-project"}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 2, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	plain := stripANSI(buf.String())
	if strings.Contains(plain, "__HERMES_WELCOME_DATA__") || strings.Contains(plain, `"toolsets"`) {
		t.Fatalf("wrapped welcome JSON leaked into rendered screen:\n%s", plain)
	}
	for _, want := range []string{
		"PiG-Hermes v2026.9.24 (2026-09-24)",
		"▾ Available Tools",
		"browser-use: browser_exec",
		"file: patch, read_file, search_files, write_file",
		"▸ Available Skills (2) in 2 categories",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("expected %q in SessionPanel, got:\n%s", want, plain)
		}
	}
}

func TestChromeStateStatusbarHideBottomAndSegments(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 132})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()

	// 1. Rich chrome state: battery, focus, fast, reasoning effort, compressions, subagents, bg tasks.
	cs := ChromeState{
		StatusbarPosition: "top",
		FocusMode:         true,
		BatteryEnabled:    true,
		BatteryPct:        82,
		BatteryCharging:   true,
		ReasoningEffort:   "high",
		Fast:              true,
		Compressions:      2,
		ActiveSubagents:   1,
		BgTasks:           3,
	}
	rawCS, _ := json.Marshal(cs)
	buf.Reset()
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock.above", Index: 0, Node: fe.Lines{Lines: []string{"__HERMES_CHROME_STATE__:" + string(rawCS)}}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 1, Node: fe.Footer{
				Model:        "gpt-6.1-sol",
				Cwd:          "~/work",
				ContextUsage: fe.ContextUsage{Tokens: 5000, ContextWindow: 100000, Percent: 5},
			}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 2, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply rich status: %v", err)
	}
	plain := stripANSI(buf.String())
	for _, want := range []string{"⚡ 82%", "ready", "gpt 6.1 sol high fast", "◉ focus", "cmp 2", "3 bg", "⛓ 1"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("expected status rule segment %q, got:\n%s", want, plain)
		}
	}

	// 2. statusbar_hidden: true hides StatusRule completely.
	cs.StatusbarHidden = true
	cs.StatusbarPosition = "off"
	rawHidden, _ := json.Marshal(cs)
	buf.Reset()
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Update, Region: fe.RegionDock, ID: "dock.above", Index: 0, Node: fe.Lines{Lines: []string{"__HERMES_CHROME_STATE__:" + string(rawHidden)}}},
		},
	}); err != nil {
		t.Fatalf("Apply hidden status: %v", err)
	}
	hiddenPlain := stripANSI(buf.String())
	if strings.Contains(hiddenPlain, "gpt 6.1 sol") || strings.Contains(hiddenPlain, "─ ready") {
		t.Fatalf("expected StatusRule to be hidden when statusbar_hidden=true, got:\n%s", hiddenPlain)
	}
}

func TestRapidShiftLeftBurstExtendsSelectionWithoutStaleCursor(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	var buf bytes.Buffer
	var edits []fe.Edit
	sess, err := Frontend().Open(fe.Env{
		Out:     &buf,
		Columns: 100,
		Edit:    func(e fe.Edit) { edits = append(edits, e) },
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()

	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 0, Node: fe.Editor{Text: "hello world", Cursor: 11, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	// Send 5 Shift+Left sequences back-to-back BEFORE PiG sends any Apply(Editor) update,
	// reproducing tmux send-keys S-Left x5 in a single terminal read.
	for range 5 {
		if !sess.HandleInput("\x1b[1;2D") {
			t.Fatal("expected HandleInput to consume Shift+Left")
		}
	}
	s := sess.(*session)
	s.mu.Lock()
	lo, hi, hasSel := s.inputSel.selRange(len([]rune("hello world")))
	s.mu.Unlock()
	if !hasSel || lo != 6 || hi != 11 {
		t.Fatalf("expected selection [6,11) ('world') after 5x Shift+Left burst, got hasSel=%v [%d,%d)", hasSel, lo, hi)
	}
	if len(edits) != 5 || edits[4].Cursor != 6 {
		t.Fatalf("expected 5 cursor edits ending at 6, got %+v", edits)
	}
	// Verify rendered output highlights "world" in inverse video (\x1b[7m).
	raw := buf.String()
	if !strings.Contains(raw, "\x1b[7mw\x1b[27m\x1b[7morld\x1b[27m") && !strings.Contains(raw, "\x1b[7mworld\x1b[27m") {
		t.Fatalf("expected inverse selection over 'world' in ANSI output, got %q", raw)
	}
}

func TestFocusReportingLongUserMessageStreamCursorAndTabTitle(t *testing.T) {
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 100})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()

	// DEC 1004 focus enable on enter, CSI O / CSI I handled.
	if !strings.Contains(buf.String(), "\x1b[?1004h") {
		t.Fatalf("expected DEC 1004 focus reporting enable sequence")
	}
	if !sess.HandleInput("\x1b[O") {
		t.Fatal("expected CSI O (focus out) to be consumed")
	}
	s := sess.(*session)
	s.mu.Lock()
	focused := s.terminalFocused
	s.mu.Unlock()
	if focused {
		t.Fatal("expected terminalFocused=false after CSI O")
	}
	if !sess.HandleInput("\x1b[I") {
		t.Fatal("expected CSI I (focus in) to be consumed")
	}

	// Long user message (>8000 runes) collapses to 4-word prefix + [long message].
	longPrompt := "one two three four five six " + strings.Repeat("x", 8100)
	gotUser := formatUserDisplayText(longPrompt)
	if !strings.HasPrefix(gotUser, "one two three four") || !strings.Contains(gotUser, "[long message]") {
		t.Fatalf("unexpected long user message format: %q", gotUser)
	}

	// StreamCursor `▍` on streaming assistant message.
	p := defaultPalette()
	streamLines := renderMarkdownNode(fe.MarkdownText{Role: fe.RoleAssistant, Text: "streaming reply", Streaming: true}, 80, p)
	if len(streamLines) == 0 || !strings.Contains(stripANSI(streamLines[len(streamLines)-1]), "▍") {
		t.Fatalf("expected streaming cursor ▍ on streaming assistant turn, got %v", streamLines)
	}

	// Tab title composition.
	title := composeHermesTabTitle("☤", "fix bug", "gpt 6.1 sol", "~/work")
	if title != "☤ fix bug · gpt 6.1 sol · ~/work" {
		t.Fatalf("unexpected tab title: %q", title)
	}

	// Busy indicator styles.
	w := &fe.Working{Message: "Working...", StartedAt: time.Now().Add(-3 * time.Second)}
	if out := stripANSI(statusRuleBusyIndicator(w, 0, "unicode", p)); !strings.HasPrefix(out, "⠋") || strings.Contains(out, "pondering") {
		t.Fatalf("unicode indicator should be bare braille + duration, got %q", out)
	}
	if out := stripANSI(statusRuleBusyIndicator(w, 0, "ascii", p)); !strings.HasPrefix(out, "|") || !strings.Contains(out, "…") {
		t.Fatalf("ascii indicator should show frame + verb, got %q", out)
	}
}

func TestBase64ChromeStateVoiceOffAndCompactBanner(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 122, Version: "0.1.0"})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()

	cs := ChromeState{
		StatusbarPosition: "top",
		VoiceLabel:        "voice off",
		LiveSessionCount:  1,
	}
	rawCS, _ := json.Marshal(cs)
	payload := "__HERMES_CHROME_STATE__:b64:" + base64.StdEncoding.EncodeToString(rawCS)
	// Split across lines to simulate PiG's host wrapping long widget lines.
	var wrapped []string
	for len(payload) > 40 {
		wrapped = append(wrapped, payload[:40])
		payload = payload[40:]
	}
	if payload != "" {
		wrapped = append(wrapped, payload)
	}

	buf.Reset()
	if err := sess.Apply(fe.Frame{
		Ops: []fe.Op{
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "dock.above", Index: 0, Node: fe.Lines{Lines: wrapped}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 1, Node: fe.Footer{
				Model:     "gpt-6.1-sol",
				Cwd:       "/tmp/fleet-parity/pig-hermes/climb/git-repo",
				GitBranch: "main",
			}},
			{Kind: fe.Insert, Region: fe.RegionDock, ID: "editor", Index: 2, Node: fe.Editor{Text: "", Cursor: 0, Sendable: true}},
		},
	}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	plain := stripANSI(buf.String())
	if !strings.Contains(plain, "voice off") {
		t.Fatalf("expected 'voice off' decoded from wrapped b64 chrome state, got:\n%s", plain)
	}
	if !strings.Contains(plain, "…ermes/climb/git-repo (main)") {
		t.Fatalf("expected 28-char left-truncated cwd '…ermes/climb/git-repo (main)', got:\n%s", plain)
	}
}
