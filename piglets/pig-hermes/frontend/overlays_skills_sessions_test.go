package frontend

import (
	"strings"
	"testing"
)

func TestHermesSkillsHubOverlayUpstreamLayout(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	p := defaultPalette()

	// Category stage.
	cat := renderHermesSkillsHubOverlay(hermesSkillsHubOverlayData{
		Stage:         "category",
		Categories:    []string{"apple", "coding"},
		CategoryCount: []int{4, 2},
		Selected:      1,
	}, 100, p)
	catPlain := stripANSI(strings.Join(cat, "\n"))
	for _, want := range []string{
		"Skills Hub",
		"select a category",
		"  1. apple · 4 skills",
		"▸ 2. coding · 2 skills",
		"↑/↓ select · Enter open · 1-9,0 quick · Esc/q cancel",
	} {
		if !strings.Contains(catPlain, want) {
			t.Fatalf("skills hub category missing %q:\n%s", want, catPlain)
		}
	}

	// Skill stage.
	skill := renderHermesSkillsHubOverlay(hermesSkillsHubOverlayData{
		Stage:       "skill",
		SelectedCat: "coding",
		Skills:      []string{"go-test", "refactor"},
		Selected:    1,
	}, 100, p)
	skillPlain := stripANSI(strings.Join(skill, "\n"))
	for _, want := range []string{
		"coding",
		"2 skill(s)",
		"  1. go-test",
		"▸ 2. refactor",
		"↑/↓ select · Enter open · 1-9,0 quick · Esc back · q close",
	} {
		if !strings.Contains(skillPlain, want) {
			t.Fatalf("skills hub skill stage missing %q:\n%s", want, skillPlain)
		}
	}

	// Actions stage: name, category, description, path line and upstream hint.
	actions := renderHermesSkillsHubOverlay(hermesSkillsHubOverlayData{
		Stage:       "actions",
		SelectedCat: "coding",
		SkillName:   "refactor",
		SkillDesc:   "Refactor code",
		SkillPath:   "/tmp/skills/coding/refactor/SKILL.md",
	}, 100, p)
	actionsPlain := stripANSI(strings.Join(actions, "\n"))
	for _, want := range []string{
		"refactor",
		"coding",
		"Refactor code",
		"path: /tmp/skills/coding/refactor/SKILL.md",
		"i reinspect · x reinstall · Enter/Esc back · q close",
	} {
		if !strings.Contains(actionsPlain, want) {
			t.Fatalf("skills hub actions missing %q:\n%s", want, actionsPlain)
		}
	}
	if strings.Contains(actionsPlain, "Skill:") {
		t.Fatalf("actions head must be the bare skill name like upstream, got:\n%s", actionsPlain)
	}

	// Error in actions stage uses upstream errorLine prefix.
	withErr := renderHermesSkillsHubOverlay(hermesSkillsHubOverlayData{
		Stage:     "actions",
		SkillName: "refactor",
		Err:       "permission denied",
	}, 100, p)
	if plain := stripANSI(strings.Join(withErr, "\n")); !strings.Contains(plain, "error: permission denied") {
		t.Fatalf("skills hub action error missing error prefix:\n%s", plain)
	}

	// Empty hub omits the title and reports noSkillsInstalled() + hintCancel.
	empty := renderHermesSkillsHubOverlay(hermesSkillsHubOverlayData{Stage: "category"}, 100, p)
	emptyPlain := stripANSI(strings.Join(empty, "\n"))
	for _, want := range []string{
		"No skills installed yet. Type /skills browse to see the catalog, or /skills install",
		"<name>.",
		"Esc/q cancel",
	} {
		if !strings.Contains(emptyPlain, want) {
			t.Fatalf("empty skills hub missing %q:\n%s", want, emptyPlain)
		}
	}
	if strings.Contains(emptyPlain, "Skills Hub") {
		t.Fatalf("empty skills hub must not render the title box:\n%s", emptyPlain)
	}

	// Category-level error likewise renders just the error line and cancel hint.
	errView := renderHermesSkillsHubOverlay(hermesSkillsHubOverlayData{Stage: "category", Err: "scan failed"}, 100, p)
	errPlain := stripANSI(strings.Join(errView, "\n"))
	if !strings.Contains(errPlain, "error: scan failed") || !strings.Contains(errPlain, "Esc/q cancel") {
		t.Fatalf("skills hub category error missing expected lines:\n%s", errPlain)
	}
}

func TestHermesSessionsOverlayUpstreamLayoutAndMetadata(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	p := defaultPalette()

	base := hermesSessionsOverlayData{
		LiveCount:      1,
		ResumableCount: 2,
		Selected:       2, // first history row
		Rows: []hermesSessionRowData{
			{Kind: "live", ID: "sess-live", Current: true, Status: "working", Model: "anthropic/claude-sonnet-5", Title: "Live session"},
			{Kind: "history", ID: "sess-hist-1", Age: "2d ago", MessageCount: 8, Title: "Earlier thing"},
			{Kind: "history", ID: "sess-hist-2", Age: "today", MessageCount: 3, Title: ""},
		},
	}
	lines := renderHermesSessionsOverlay(base, 122, p)
	plain := stripANSI(strings.Join(lines, "\n"))
	for _, want := range []string{
		"Sessions",
		"1 live · 2 resumable",
		"new",
		"✎ draft",
		"current/default",
		"Start a new live session",
		"1.  current", "▶ working", "claude-sonnet-5", "Live session",
		"2.  sess-hist-1", "2d ago", "8 msgs", "Earlier thing",
		"3.  sess-hist-2", "today", "3 msgs", "(untitled)",
		"Resumable: Enter resume · d delete",
		"Select +new to type a prompt",
		"↑↓ move · Ctrl+N new · Ctrl+R refresh · Esc close",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("sessions overlay missing %q:\n%s", want, plain)
		}
	}

	// Delete confirmation and new-row prompt metadata.
	confirm := base
	confirm.Selected = 3
	confirm.Rows[2].ConfirmDel = true
	confirmPlain := stripANSI(strings.Join(renderHermesSessionsOverlay(confirm, 122, p), "\n"))
	if !strings.Contains(confirmPlain, "press d again to delete") {
		t.Fatalf("expected delete confirmation row:\n%s", confirmPlain)
	}
	confirm.Selected = 1
	confirm.Rows[2].ConfirmDel = false
	livePlain := stripANSI(strings.Join(renderHermesSessionsOverlay(confirm, 122, p), "\n"))
	if !strings.Contains(livePlain, "Session row: Enter switch · Ctrl+D close") {
		t.Fatalf("expected session-row hint for live selection:\n%s", livePlain)
	}

	newRow := base
	newRow.Selected = 0
	newRow.Draft = "fix the bug"
	newRow.DraftModel = "openai/gpt-5"
	newPlain := stripANSI(strings.Join(renderHermesSessionsOverlay(newRow, 122, p), "\n"))
	for _, want := range []string{
		"prompt › fix the bug",
		"New row: type prompt · Enter start · Tab model",
		"model: openai/gpt-5",
	} {
		if !strings.Contains(newPlain, want) {
			t.Fatalf("new-session row missing %q:\n%s", want, newPlain)
		}
	}

	empty := hermesSessionsOverlayData{LiveCount: 0, ResumableCount: 0, Selected: 0}
	emptyPlain := stripANSI(strings.Join(renderHermesSessionsOverlay(empty, 122, p), "\n"))
	if !strings.Contains(emptyPlain, "0 live · 0 resumable") ||
		!strings.Contains(emptyPlain, "no other sessions — Enter on +new to start one") {
		t.Fatalf("empty sessions overlay missing expected lines:\n%s", emptyPlain)
	}
}
