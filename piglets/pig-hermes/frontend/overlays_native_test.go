package frontend

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

func TestNativeHermesOverlaysAndTitleStates(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	p := defaultPalette()

	// 1. Pager overlay (/tools & /status) renders double-line FloatBox with centered title & hint.
	pagerPayload, _ := json.Marshal(hermesOverlayEnvelope{
		Kind: "pager",
		Data: mustRawJSON(hermesPagerOverlayData{
			Title:    "Tools",
			Lines:    []string{"+----+", "| (^_^)/ Available Tools |", "  [file]", "    * read_file - Read a file."},
			Offset:   0,
			PageSize: 26,
		}),
	})
	// Simulate host wrapping in single-line ┌/│/└ frame — extractor must strip it and draw ╔═══╗.
	rawHostWrapped := []string{
		"┌────────────────────┐",
		"│" + hermesOverlayPrefix + string(pagerPayload[:20]) + "│",
		"│" + string(pagerPayload[20:]) + "│",
		"└────────────────────┘",
	}
	got, ok := tryRenderHermesOverlay(rawHostWrapped, 120, 40, p)
	if !ok {
		t.Fatal("expected pager overlay to be detected")
	}
	plain := stripANSI(strings.Join(got, "\n"))
	for _, want := range []string{"╔═══", "╚═══", "Tools", "(^_^)/ Available Tools", "Esc/q close (4 lines)"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("pager overlay missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "┌") {
		t.Fatalf("pager overlay should not leak host single-line frame:\n%s", plain)
	}

	// 2. Skills Hub overlay renders double-line FloatBox with numbered categories.
	skillsPayload, _ := json.Marshal(hermesOverlayEnvelope{
		Kind: "skills_hub",
		Data: mustRawJSON(hermesSkillsHubOverlayData{
			Stage:         "category",
			Categories:    []string{"apple", "creative"},
			CategoryCount: []int{4, 9},
			Selected:      0,
		}),
	})
	got, ok = tryRenderHermesOverlay([]string{hermesOverlayPrefix + string(skillsPayload)}, 120, 40, p)
	if !ok {
		t.Fatal("expected skills_hub overlay to be detected")
	}
	plain = stripANSI(strings.Join(got, "\n"))
	for _, want := range []string{"╔═══", "Skills Hub", "select a category", "▸ 1. apple · 4 skills", "2. creative · 9 skills", "↑/↓ select · Enter open · 1-9,0 quick · Esc/q cancel"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("skills_hub overlay missing %q:\n%s", want, plain)
		}
	}

	// 3. Sessions overlay renders +new pinned row, live row, resumable row, and upstream hints.
	sessPayload, _ := json.Marshal(hermesOverlayEnvelope{
		Kind: "sessions",
		Data: mustRawJSON(hermesSessionsOverlayData{
			LiveCount:      1,
			ResumableCount: 1,
			Selected:       1,
			Rows: []hermesSessionRowData{
				{Kind: "live", ID: "local-1", Current: true, Status: "idle", Model: "gpt-6.1-sol", Title: "(untitled)"},
				{Kind: "history", ID: "local-9aba", Age: "today", MessageCount: 3, Title: "fix tests"},
			},
		}),
	})
	got, ok = tryRenderHermesOverlay([]string{hermesOverlayPrefix + string(sessPayload)}, 120, 40, p)
	if !ok {
		t.Fatal("expected sessions overlay to be detected")
	}
	plain = stripANSI(strings.Join(got, "\n"))
	for _, want := range []string{"╔═══", "Sessions", "1 live · 1 resumable", "new", "✎ draft", "current", "✓ idle", "gpt-6.1-sol", "3 msgs", "Session row: Enter switch · Ctrl+D close", "↑↓ move · Ctrl+N new · Ctrl+R refresh · Esc close"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("sessions overlay missing %q:\n%s", want, plain)
		}
	}

	// 4. Model picker overlay renders provider catalog with (no key)/(needs setup) and ^g persist toggle.
	mpPayload, _ := json.Marshal(hermesOverlayEnvelope{
		Kind: "model_picker",
		Data: mustRawJSON(hermesModelPickerOverlayData{
			Stage:         "provider",
			CurrentModel:  "gpt-6.1-sol",
			PersistGlobal: true,
			ProviderIdx:   0,
			Providers: []hermesModelProviderData{
				{Slug: "github-copilot", Name: "github-copilot", Authenticated: true, IsCurrent: true, TotalModels: 33},
				{Slug: "nous", Name: "Nous Portal", AuthType: "oauth_device_code", Authenticated: false},
				{Slug: "fireworks", Name: "Fireworks AI", AuthType: "api_key", Authenticated: false},
			},
		}),
	})
	got, ok = tryRenderHermesOverlay([]string{hermesOverlayPrefix + string(mpPayload)}, 120, 40, p)
	if !ok {
		t.Fatal("expected model_picker overlay to be detected")
	}
	plain = stripANSI(strings.Join(got, "\n"))
	for _, want := range []string{"╔═══", "Select provider (step 1/3)", "Current: gpt-6.1-sol", "▸ 1. * github-copilot · 33 models", "2. ○ Nous Portal · (needs setup)", "3. ○ Fireworks AI · (no key)", "persist: global · ^g toggle"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("model_picker overlay missing %q:\n%s", want, plain)
		}
	}

	// 5. Window title states: idle, busy, approval/overlay, named session, long path.
	var buf bytes.Buffer
	sess, err := Frontend().Open(fe.Env{Out: &buf, Columns: 120})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = sess.Close() }()
	s := sess.(*session)

	// Idle with short cwd.
	_ = sess.Apply(fe.Frame{Ops: []fe.Op{
		{Kind: fe.Insert, Region: fe.RegionDock, ID: "footer", Index: 0, Node: fe.Footer{Model: "github-copilot/gpt-6.1-sol", Cwd: "~/tmp"}},
	}})
	s.mu.Lock()
	idleTitle := s.composeWindowTitleLocked()
	s.mu.Unlock()
	if idleTitle != "✓ gpt-6.1-sol · ~/tmp" {
		t.Fatalf("idle title = %q, want %q", idleTitle, "✓ gpt-6.1-sol · ~/tmp")
	}

	// Busy with named session + long path (>24 chars).
	longCwd := "/Users/example/projects/very-long-workspace-directory-name"
	_ = sess.Apply(fe.Frame{Ops: []fe.Op{
		{Kind: fe.Update, Region: fe.RegionDock, ID: "footer", Index: 0, Node: fe.Footer{
			Model:       "gpt-6.1-sol",
			Cwd:         longCwd,
			SessionName: "auth-refactor-session-with-very-long-name-12345",
		}},
		{Kind: fe.Insert, Region: fe.RegionDock, ID: "working", Index: 1, Node: fe.Working{Message: "Working"}},
	}})
	s.mu.Lock()
	busyTitle := s.composeWindowTitleLocked()
	s.mu.Unlock()
	if !strings.HasPrefix(busyTitle, "⏳ auth-refactor-session-with-… · gpt-6.1-sol · …") {
		t.Fatalf("busy named+long-path title = %q", busyTitle)
	}
}

func mustRawJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func TestToolsetsPagerEqualisedCatalogueMatchesUpstreamLayout(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	p := defaultPalette()
	lines := []string{
		"+----------------------------------------------------------+",
		"|                (^_^)b Available Toolsets                 |",
		"+----------------------------------------------------------+",
		"      a2a                [ 5 tools] - Plugin toolset: a2a",
		"      bot_room           [ 0 tools] - Verified text-only Group Chat turn capabilities",
		"  (*) browser            [ 4 tools] - Browser automation: drive a real browser with Python over CDP (navigate, click, type, extract, screenshots), raw CDP, dialogs and vault logins",
		"  (*) clarify            [ 1 tools] - Ask the user clarifying questions (multiple-choice or open-ended)",
	}
	got := renderHermesPagerOverlay(hermesPagerOverlayData{
		Title:    "Toolsets",
		Lines:    lines,
		Offset:   0,
		PageSize: 26,
	}, 122, 40, p)
	plain := make([]string, len(got))
	for i, l := range got {
		plain[i] = stripANSI(l)
	}
	joined := strings.Join(plain, "\n")
	for _, want := range []string{
		"Toolsets",
		"+----------------------------------------------------------+",
		"|                (^_^)b Available Toolsets                 |",
		"  (*) browser            [ 4 tools] - Browser automation: drive a real browser with Python over CDP (navigate,",
		"  click, type, extract, screenshots), raw CDP, dialogs and vault logins",
		"end · ↑↓/jk · b/PgUp back · g top · Esc/q close (7 lines)",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("equalised toolsets pager missing %q:\n%s", want, joined)
		}
	}
}
