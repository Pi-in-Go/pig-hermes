package surface

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
)

func TestModelPickerCanonicalOrderMatchesUpstream(t *testing.T) {
	available := []map[string]any{
		{"provider": "github-copilot", "id": "gpt-6.1-sol"},
		{"provider": "local-gateway", "id": "m1"},
		{"provider": "anthropic", "id": "claude-sonnet-4-5"},
	}
	rows, initIdx := buildUpstreamModelPickerProviders(available, "github-copilot", "gpt-6.1-sol")
	// The active non-canonical provider ("github-copilot") maps onto the canonical
	// "custom" ("Custom endpoint") row (index 44), leaving only "local-gateway" as extra.
	if len(rows) != len(upstreamProviderCatalog)+1 {
		t.Fatalf("expected %d rows, got %d", len(upstreamProviderCatalog)+1, len(rows))
	}
	// Canonical catalog providers must come first in upstream order.
	if rows[0].Slug != "nous" || rows[1].Slug != "fireworks" || rows[2].Slug != "openrouter" {
		t.Fatalf("expected canonical catalog first (nous, fireworks, openrouter), got %q, %q, %q", rows[0].Slug, rows[1].Slug, rows[2].Slug)
	}
	// Authenticated canonical provider keeps its canonical slot and is marked authenticated.
	if rows[5].Slug != "anthropic" || !rows[5].Authenticated || rows[5].TotalModels != 1 {
		t.Fatalf("expected anthropic authenticated at index 5, got %+v", rows[5])
	}
	// Active non-canonical provider maps to canonical "custom" ("Custom endpoint") and is focused.
	if rows[44].Slug != "custom" || rows[44].Name != "Custom endpoint" || !rows[44].IsCurrent || rows[44].TotalModels != 1 {
		t.Fatalf("expected active custom provider at index 44, got %+v", rows[44])
	}
	if initIdx != 44 {
		t.Fatalf("expected initIdx=44 (active Custom endpoint row), got %d", initIdx)
	}
	// Remaining non-canonical PiG providers appear after the 50 canonical rows.
	extra := rows[len(upstreamProviderCatalog):]
	if len(extra) != 1 || extra[0].Slug != "local-gateway" {
		t.Fatalf("expected remaining extra provider after canonical catalog, got %+v", extra)
	}
}

func TestFilterHermesWelcomeToolsExcludesAmbientUserExtensionTools(t *testing.T) {
	active := []string{
		"read_file", "write_file", "patch", "search_files",
		"fetch_content", "get_search_content",
		"tool_search", "tool_describe", "tool_call",
		"mcp__github__list_issues",
	}
	got := filterHermesWelcomeTools(active)
	for _, name := range got {
		if name == "fetch_content" || name == "get_search_content" {
			t.Fatalf("ambient user extension tool %q should be excluded from welcome panel, got %v", name, got)
		}
	}
	if len(got) != 8 {
		t.Fatalf("expected 8 Hermes + MCP tools, got %d (%v)", len(got), got)
	}
}

func TestFirstSentenceKeepsAbbreviationsIntact(t *testing.T) {
	in := "Run a browser-use CLI command (e.g. 'open <url>', 'snapshot') with cleanup. Second sentence here."
	got := firstSentence(in)
	if !strings.Contains(got, "(e.g. 'open <url>'") {
		t.Fatalf("firstSentence cut at e.g.: %q", got)
	}
	if strings.Contains(got, "Second sentence") {
		t.Fatalf("firstSentence should stop after first sentence: %q", got)
	}

	in2 := "Drive a real browser for JS pages, logins, forms and clicks (Browser Use CLI). `code` runs as Python."
	got2 := firstSentence(in2)
	want2 := "Drive a real browser for JS pages, logins, forms and clicks (Browser Use CLI)."
	if got2 != want2 {
		t.Fatalf("got %q, want %q", got2, want2)
	}
}

func TestJourneyAndExportImportCommands(t *testing.T) {
	tmp := t.TempDir()
	p := paths.ProfilePaths{
		Home:        tmp,
		RootHome:    tmp,
		ProfilesDir: filepath.Join(tmp, "profiles"),
		ProfileName: "default",
		SkillsDir:   filepath.Join(tmp, "skills"),
		MemoriesDir: filepath.Join(tmp, "memories"),
		ConfigFile:  filepath.Join(tmp, "config.yaml"),
	}
	_ = os.MkdirAll(filepath.Join(p.SkillsDir, "coding", "my-skill"), 0o755)
	_ = os.WriteFile(filepath.Join(p.SkillsDir, "coding", "my-skill", "SKILL.md"), []byte("---\nname: my-skill\ndescription: test\n---\nbody\n"), 0o644)
	_ = os.WriteFile(filepath.Join(p.SkillsDir, ".usage.json"), []byte(`{"my-skill":{"created_by":"agent","use_count":1,"last_activity_at":"2026-01-05T00:00:00Z"}}`), 0o600)
	_ = os.MkdirAll(p.MemoriesDir, 0o755)
	_ = os.WriteFile(filepath.Join(p.MemoriesDir, "MEMORY.md"), []byte("Fact one\n§\nFact two\n"), 0o600)
	_ = os.WriteFile(p.ConfigFile, []byte("skin: hermes-default\n"), 0o600)
	_ = os.WriteFile(filepath.Join(tmp, ".env"), []byte("SECRET_KEY=topsecret\n"), 0o600)

	st := &state{paths: p}
	nodes := st.collectJourneyNodes()
	if len(nodes) < 3 {
		t.Fatalf("expected at least 3 journey nodes (1 skill + 2 memories), got %d", len(nodes))
	}

	// Test profile export excludes .env and imports cleanly into profiles/<name>.
	archivePath := filepath.Join(tmp, "out", "default.tar.gz")
	if err := exportProfileArchive("default", tmp, archivePath); err != nil {
		t.Fatalf("exportProfileArchive: %v", err)
	}
	importedDir, importedName, err := importProfileArchive(archivePath, p.ProfilesDir, "cloned")
	if err != nil {
		t.Fatalf("importProfileArchive: %v", err)
	}
	if importedName != "cloned" {
		t.Fatalf("expected importedName=cloned, got %q", importedName)
	}
	if _, err := os.Stat(filepath.Join(importedDir, "config.yaml")); err != nil {
		t.Fatalf("expected config.yaml in imported profile: %v", err)
	}
	if _, err := os.Stat(filepath.Join(importedDir, ".env")); err == nil {
		t.Fatalf("expected .env to be excluded from exported archive")
	}
}
