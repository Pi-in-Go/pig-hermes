package surface_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/surface"
)

func TestCustomFrontendOpensJourneySkillsAndSessionsOverlays(t *testing.T) {
	restore := surface.SetCustomFrontendCheckForTest(func(sdk.Context) bool { return true })
	defer restore()
	t.Setenv("PIG_CODING_AGENT_SESSION_DIR", filepath.Join(t.TempDir(), "pig-sessions"))
	t.Setenv("PIG_CODING_AGENT_DIR", "")
	t.Setenv("PIG_HOME", "")

	h, p := setupGapSurface(t, paths.ProfilePaths{}, "", func(method string, args map[string]any) (any, string) {
		if method == "ui.custom" {
			return map[string]any{"action": "cancel"}, ""
		}
		return map[string]any{}, ""
	})

	// Seed a learned skill (usage signal) so the journey graph is non-empty.
	skillDir := filepath.Join(p.SkillsDir, "coding", "go-test")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: go-test\ndescription: Go tests\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.SkillsDir, ".usage.json"), []byte(`{"go-test":{"created_by":"agent","use_count":1}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	countCustom := func() int {
		h.mu.Lock()
		defer h.mu.Unlock()
		n := 0
		for _, c := range h.calls {
			if c.Method == "ui.custom" {
				n++
			}
		}
		return n
	}

	h.runCommand("journey", "")
	if countCustom() != 1 {
		t.Fatalf("expected /journey to open a ui.custom overlay, got %d ui.custom calls", countCustom())
	}
	h.runCommand("skills", "")
	if countCustom() != 2 {
		t.Fatalf("expected bare /skills to open a ui.custom overlay, got %d ui.custom calls", countCustom())
	}
	h.runCommand("sessions", "")
	if countCustom() != 3 {
		t.Fatalf("expected bare /sessions to open a ui.custom overlay, got %d ui.custom calls", countCustom())
	}
}

func TestMoaUsageAndJourneyJSONParity(t *testing.T) {
	restore := surface.SetCustomFrontendCheckForTest(func(sdk.Context) bool { return false })
	defer restore()

	h, p := setupGapSurface(t, paths.ProfilePaths{}, "", nil)
	h.runCommand("moa", "")
	usage := "Usage: /moa <prompt>  (runs one prompt through the default MoA preset, then restores your model; pick a preset from the model picker to switch for the session)"
	if got := strings.TrimSpace(h.lastShownText()); !strings.Contains(got, usage) {
		t.Fatalf("/moa bare usage mismatch:\n got: %q\nwant: %q", got, usage)
	}

	// /journey --json prints the upstream build_learning_graph payload shape.
	skillDir := filepath.Join(p.SkillsDir, "coding", "agent-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: agent-skill\ndescription: demo\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.SkillsDir, ".usage.json"), []byte(`{"agent-skill":{"created_by":"agent","use_count":2,"last_activity_at":"2026-01-05T00:00:00Z"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.MemoriesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.MemoriesDir, "MEMORY.md"), []byte("Agent-skill memory\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.runCommand("journey", "--json")
	var payload struct {
		Nodes []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"nodes"`
		Stats struct {
			LearnedSkills int `json:"learned_skills"`
			MemoryNodes   int `json:"memory_nodes"`
		} `json:"stats"`
	}
	if err := json.Unmarshal([]byte(h.lastShownText()), &payload); err != nil {
		t.Fatalf("journey --json output is not valid JSON: %v\n%s", err, h.lastShownText())
	}
	if payload.Stats.LearnedSkills != 1 || payload.Stats.MemoryNodes != 1 || len(payload.Nodes) != 2 {
		t.Fatalf("unexpected journey --json payload: %+v", payload)
	}
}
