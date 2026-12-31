package surface

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func decodeSkillsHubPayload(t *testing.T, lines []string) skillsHubOverlayData {
	t.Helper()
	var b strings.Builder
	found := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !found {
			if idx := strings.Index(trimmed, "__HERMES_OVERLAY_B64__:"); idx >= 0 {
				b.WriteString(trimmed[idx+len("__HERMES_OVERLAY_B64__:"):])
				found = true
			}
			continue
		}
		b.WriteString(trimmed)
	}
	if !found {
		t.Fatalf("no skills hub overlay payload in lines")
	}
	raw, err := base64.StdEncoding.DecodeString(b.String())
	if err != nil {
		t.Fatalf("decode skills hub base64: %v", err)
	}
	var env struct {
		Kind string          `json:"kind"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("decode skills hub envelope: %v", err)
	}
	if env.Kind != "skills_hub" {
		t.Fatalf("expected skills_hub overlay, got %q", env.Kind)
	}
	var payload skillsHubOverlayData
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		t.Fatalf("decode skills hub payload: %v", err)
	}
	return payload
}

func TestSkillsHubCategoriesFilterAndActions(t *testing.T) {
	p := journeyTestProfile(t)
	writeJourneySkill(t, p, "coding/go-test", "---\nname: go-test\ndescription: Go tests\n---\nbody\n")
	writeJourneySkill(t, p, "coding/refactor", "---\nname: refactor\ndescription: Refactor code\n---\nbody\n")
	writeJourneySkill(t, p, "apple/notes", "---\nname: notes\ndescription: Notes\n---\nbody\n")
	writeJourneySkill(t, p, "flat-skill", "---\nname: flat-skill\ndescription: Root level\n---\nbody\n")
	// Bundled kanban skill is hidden from the Skills Hub offer surface.
	writeJourneySkill(t, p, "devops/sdlc-review", "---\nname: sdlc-review\ndescription: Kanban review\nmetadata:\n  hermes:\n    requires_toolsets: [kanban]\nenvironments:\n  - kanban\n---\nbody\n")

	skills := discoverSkills(p.SkillsDir)
	cats, byCat := groupSkillsByCategory(skills, p.SkillsDir)
	if strings.Join(cats, ",") != "apple,coding,general" {
		t.Fatalf("unexpected skills hub categories (toolset-gated skill must be filtered): %v", cats)
	}
	if len(byCat["coding"]) != 2 || len(byCat["apple"]) != 1 || len(byCat["general"]) != 1 {
		t.Fatalf("unexpected category counts: %+v", byCat)
	}

	comp := &skillsHubComponent{
		categories: cats,
		byCategory: byCat,
		stage:      "category",
	}
	catPayload := decodeSkillsHubPayload(t, comp.Render(120))
	if catPayload.Stage != "category" || len(catPayload.Categories) != 3 || catPayload.CategoryCount[1] != 2 {
		t.Fatalf("unexpected category payload: %+v", catPayload)
	}

	// Logical number quick-select moves through the window (2 = coding) and opens it.
	if _, err := comp.HandleInput("2"); err != nil {
		t.Fatal(err)
	}
	if comp.stage != "skill" || comp.currentCat() != "coding" || comp.skillIdx != 0 {
		t.Fatalf("quick-select 2 should open coding, got stage=%q cat=%q idx=%d", comp.stage, comp.currentCat(), comp.skillIdx)
	}
	skillPayload := decodeSkillsHubPayload(t, comp.Render(120))
	if skillPayload.Stage != "skill" || skillPayload.SelectedCat != "coding" || len(skillPayload.Skills) != 2 {
		t.Fatalf("unexpected skill stage payload: %+v", skillPayload)
	}
	// Enter opens actions; 2 from skill list is quick-select to the second skill's actions.
	if _, err := comp.HandleInput("\x1b"); err != nil {
		t.Fatal(err)
	}
	if comp.stage != "category" {
		t.Fatalf("expected Esc/back to category, got %q", comp.stage)
	}
	if _, err := comp.HandleInput("2"); err != nil {
		t.Fatal(err)
	}
	if _, err := comp.HandleInput("2"); err != nil {
		t.Fatal(err)
	}
	if comp.stage != "actions" {
		t.Fatalf("quick-select 2 in coding should open refactor actions, got stage=%q", comp.stage)
	}
	if sk, _ := comp.currentSkill(); sk.Name != "refactor" {
		t.Fatalf("quick-select 2 in coding should open refactor actions, got skill=%q", sk.Name)
	}
	actionsPayload := decodeSkillsHubPayload(t, comp.Render(120))
	if actionsPayload.Stage != "actions" || actionsPayload.SkillName != "refactor" || actionsPayload.SelectedCat != "coding" ||
		!strings.HasSuffix(actionsPayload.SkillPath, filepath.Join("coding", "refactor", "SKILL.md")) {
		t.Fatalf("unexpected actions payload: %+v", actionsPayload)
	}

	// i reinspects metadata from disk; x returns the install/use action with path.
	skillPath := filepath.Join(p.SkillsDir, "coding", "refactor", "SKILL.md")
	if err := os.WriteFile(skillPath, []byte("---\nname: refactor\ndescription: Refreshed desc\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := comp.HandleInput("i"); err != nil {
		t.Fatal(err)
	}
	sk, _ := comp.currentSkill()
	if sk.Description != "Refreshed desc" || comp.err != "" {
		t.Fatalf("expected reinspect to refresh metadata, got desc=%q err=%q", sk.Description, comp.err)
	}
	res, err := comp.HandleInput("x")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Done {
		t.Fatal("expected x to finish the overlay")
	}
	val, _ := res.Value.(map[string]any)
	resolvedSkillPath := skillPath
	if resolved, err := filepath.EvalSymlinks(skillPath); err == nil && resolved != "" {
		resolvedSkillPath = resolved
	}
	if val["action"] != "install" || val["name"] != "refactor" || val["path"] != resolvedSkillPath {
		t.Fatalf("unexpected x action payload: %+v (want path %q)", val, resolvedSkillPath)
	}

	// Actions stage Enter/Esc returns to skill list; q cancels.
	comp.stage = "actions"
	if _, err := comp.HandleInput("\x1b"); err != nil {
		t.Fatal(err)
	}
	if comp.stage != "skill" {
		t.Fatalf("expected actions back to skill stage, got %q", comp.stage)
	}
	qRes, _ := comp.HandleInput("q")
	if val, _ := qRes.Value.(map[string]any); val["action"] != "cancel" {
		t.Fatalf("expected q to cancel, got %+v", qRes.Value)
	}

	// Plain fallback render mirrors the same category/skill/actions strings.
	comp.stage = "category"
	comp.catIdx = 0
	plain := strings.Join(comp.RenderPlain(80), "\n")
	for _, want := range []string{"Skills Hub", "select a category", "▸ 1. apple · 1 skills", "↑/↓ select · Enter open · 1-9,0 quick · Esc/q cancel"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("RenderPlain category missing %q:\n%s", want, plain)
		}
	}
}
