package memoryskills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/events"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/memory"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/internal/testctx"
)

func TestProjectTrustStateGate(t *testing.T) {
	t.Setenv("PIG_CODING_AGENT_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	home := t.TempDir()
	repo := t.TempDir()
	t.Setenv("HERMES_HOME", home)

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

	t.Run("trusted_loads_context_and_skills_without_notice", func(t *testing.T) {
		ctx := testctx.NewWithTrustState(t, repo, testctx.ProjectTrustStateTrusted, true)
		ctxSec, skSec := runPrompt(ctx, cfg)
		if !strings.Contains(ctxSec, "PROJECT_SECRET_INSTRUCTIONS") {
			t.Fatalf("trusted did not load project context: %q", ctxSec)
		}
		if !strings.Contains(skSec, "repo-skill") {
			t.Fatalf("trusted did not load project skill: %q", skSec)
		}
		if notice := untrustedProjectNotice(ctx, repo, p, cfg); notice != "" {
			t.Fatalf("expected no notice for trusted project, got %q", notice)
		}
	})

	t.Run("refused_blocks_context_and_skills_and_warns_even_with_ui", func(t *testing.T) {
		ctx := testctx.NewWithTrustState(t, repo, testctx.ProjectTrustStateRefused, true)
		ctxSec, skSec := runPrompt(ctx, cfg)
		if strings.Contains(ctxSec, "PROJECT_SECRET_INSTRUCTIONS") {
			t.Fatalf("refused leaked project context: %q", ctxSec)
		}
		if strings.Contains(skSec, "repo-skill") {
			t.Fatalf("refused leaked project skill: %q", skSec)
		}
		notice := untrustedProjectNotice(ctx, repo, p, cfg)
		if !strings.Contains(notice, ".hermes.md") || !strings.Contains(notice, "skill:repo-skill") || !strings.Contains(notice, "/trust") {
			t.Fatalf("unexpected refused notice: %q", notice)
		}
	})

	t.Run("undecided_blocks_context_and_skills_and_warns_without_ui", func(t *testing.T) {
		ctx := testctx.NewWithTrustState(t, repo, testctx.ProjectTrustStateUndecided, false)
		ctxSec, skSec := runPrompt(ctx, cfg)
		if strings.Contains(ctxSec, "PROJECT_SECRET_INSTRUCTIONS") {
			t.Fatalf("undecided leaked project context: %q", ctxSec)
		}
		if strings.Contains(skSec, "repo-skill") {
			t.Fatalf("undecided leaked project skill: %q", skSec)
		}
		notice := untrustedProjectNotice(ctx, repo, p, cfg)
		if !strings.Contains(notice, ".hermes.md") || !strings.Contains(notice, "skill:repo-skill") || !strings.Contains(notice, "/trust") {
			t.Fatalf("unexpected undecided no-UI notice: %q", notice)
		}
	})

	t.Run("old_host_without_projectTrustState_fails_closed", func(t *testing.T) {
		ctx := testctx.NewWithTrustState(t, repo, "", false)
		ctxSec, skSec := runPrompt(ctx, cfg)
		if strings.Contains(ctxSec, "PROJECT_SECRET_INSTRUCTIONS") {
			t.Fatalf("old host leaked project context: %q", ctxSec)
		}
		if strings.Contains(skSec, "repo-skill") {
			t.Fatalf("old host leaked project skill: %q", skSec)
		}
		if IsProjectTrustedExplicit(ctx, repo) {
			t.Fatalf("old host must be treated as not trusted")
		}
	})

	t.Run("trusted_project_dirs_loads_skills_on_undecided_not_refused", func(t *testing.T) {
		cfgWithDir := config.Default()
		cfgWithDir.Raw = map[string]string{"skills.trusted_project_dirs": repo}

		ctxUndecided := testctx.NewWithTrustState(t, repo, testctx.ProjectTrustStateUndecided, false)
		ctxSec, skSec := runPrompt(ctxUndecided, cfgWithDir)
		if strings.Contains(ctxSec, "PROJECT_SECRET_INSTRUCTIONS") {
			t.Fatalf("trusted_project_dirs should not unlock context files without PiG trust")
		}
		if !strings.Contains(skSec, "repo-skill") {
			t.Fatalf("trusted_project_dirs did not load project skill: %q", skSec)
		}

		ctxRefused := testctx.NewWithTrustState(t, repo, testctx.ProjectTrustStateRefused, true)
		_, skSecRefused := runPrompt(ctxRefused, cfgWithDir)
		if strings.Contains(skSecRefused, "repo-skill") {
			t.Fatalf("refused should block project skill even when in trusted_project_dirs")
		}
	})
}
