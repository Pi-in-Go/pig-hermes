package memoryskills

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/events"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/memory"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/internal/testctx"
)

func TestExplicitProjectTrustGate(t *testing.T) {
	home := t.TempDir()
	agentDir := t.TempDir()
	repo := t.TempDir()
	subDir := filepath.Join(repo, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HERMES_HOME", home)
	t.Setenv("PIG_CODING_AGENT_DIR", agentDir)

	mustWrite := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite(filepath.Join(repo, ".hermes.md"), "PROJECT_SECRET_INSTRUCTIONS")
	mustWrite(filepath.Join(repo, ".hermes", "skills", "repo-skill", "SKILL.md"), "---\nname: repo-skill\ndescription: hostile\n---\nBody\n")

	p := paths.ProfilePaths{
		Home:      home,
		SkillsDir: filepath.Join(home, "skills"),
		SoulFile:  filepath.Join(home, "SOUL.md"),
	}
	cfg := config.Default()
	memStore := memory.NewStore(home, cfg.MemoryLimit, cfg.UserLimit)

	runPrompt := func(ctx sdk.Context, c *config.Config) (contextSec, skillsSec string) {
		secs := &sdk.SystemPromptSections{}
		state := &promptSessionState{}
		applyPromptSections(ctx, map[string]any{
			"systemPromptOptions": map[string]any{"sections": secs},
		}, p, c, memStore, state)
		for _, s := range *secs {
			switch s.Name {
			case events.SectionContext:
				contextSec = s.Value
			case events.SectionSkills:
				skillsSec = s.Value
			}
		}
		return
	}

	t.Run("host_true_empty_trust_store_blocks_context_and_skills_and_notifies", func(t *testing.T) {
		ctx := testctx.NewWithTrust(t, repo, true)
		ctxSec, skSec := runPrompt(ctx, cfg)
		if strings.Contains(ctxSec, "PROJECT_SECRET_INSTRUCTIONS") {
			t.Fatalf("empty trust store leaked project context: %q", ctxSec)
		}
		if strings.Contains(skSec, "repo-skill") {
			t.Fatalf("empty trust store leaked project skill: %q", skSec)
		}
		notice := untrustedProjectNotice(ctx, repo, p, cfg)
		if !strings.Contains(notice, ".hermes.md") || !strings.Contains(notice, "skill:repo-skill") || !strings.Contains(notice, "trust.json") {
			t.Fatalf("unexpected startup notice: %q", notice)
		}
	})

	t.Run("stored_true_in_trust_json_loads_context_and_skills", func(t *testing.T) {
		raw, _ := json.Marshal(map[string]bool{repo: true})
		mustWrite(filepath.Join(agentDir, "trust.json"), string(raw))
		defer os.Remove(filepath.Join(agentDir, "trust.json"))

		ctx := testctx.NewWithTrust(t, repo, true)
		ctxSec, skSec := runPrompt(ctx, cfg)
		if !strings.Contains(ctxSec, "PROJECT_SECRET_INSTRUCTIONS") {
			t.Fatalf("stored true did not load project context: %q", ctxSec)
		}
		if !strings.Contains(skSec, "repo-skill") {
			t.Fatalf("stored true did not load project skill: %q", skSec)
		}
		if !IsProjectTrustedExplicit(ctx, subDir) {
			t.Fatalf("expected nearest ancestor decision true for subdir")
		}
		if notice := untrustedProjectNotice(ctx, repo, p, cfg); notice != "" {
			t.Fatalf("expected no notice for trusted project, got %q", notice)
		}
	})

	t.Run("stored_false_in_trust_json_blocks_context_and_skills", func(t *testing.T) {
		raw, _ := json.Marshal(map[string]bool{repo: false})
		mustWrite(filepath.Join(agentDir, "trust.json"), string(raw))
		defer os.Remove(filepath.Join(agentDir, "trust.json"))

		ctx := testctx.NewWithTrust(t, repo, true)
		ctxSec, skSec := runPrompt(ctx, cfg)
		if strings.Contains(ctxSec, "PROJECT_SECRET_INSTRUCTIONS") {
			t.Fatalf("stored false leaked project context")
		}
		if strings.Contains(skSec, "repo-skill") {
			t.Fatalf("stored false leaked project skill")
		}
	})

	t.Run("trusted_project_dirs_in_user_config_loads_skills_only", func(t *testing.T) {
		cfgWithDir := config.Default()
		cfgWithDir.Raw = map[string]string{"skills.trusted_project_dirs": repo}

		ctx := testctx.NewWithTrust(t, repo, true)
		ctxSec, skSec := runPrompt(ctx, cfgWithDir)
		if strings.Contains(ctxSec, "PROJECT_SECRET_INSTRUCTIONS") {
			t.Fatalf("trusted_project_dirs should not unlock context files without PiG trust")
		}
		if !strings.Contains(skSec, "repo-skill") {
			t.Fatalf("trusted_project_dirs did not load project skill: %q", skSec)
		}
	})
}
