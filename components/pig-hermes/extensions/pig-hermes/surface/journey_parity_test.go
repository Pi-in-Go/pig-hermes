package surface

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
)

func journeyTestProfile(t *testing.T) paths.ProfilePaths {
	t.Helper()
	home := t.TempDir()
	return paths.ProfilePaths{
		Home:        home,
		RootHome:    home,
		ProfilesDir: filepath.Join(home, "profiles"),
		ProfileName: "default",
		SkillsDir:   filepath.Join(home, "skills"),
		MemoriesDir: filepath.Join(home, "memories"),
		ConfigFile:  filepath.Join(home, "config.yaml"),
	}
}

func writeJourneySkill(t *testing.T, p paths.ProfilePaths, rel, content string) {
	t.Helper()
	full := filepath.Join(p.SkillsDir, filepath.FromSlash(rel), "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeJourneyMemories(t *testing.T, p paths.ProfilePaths, memoryFile, userFile string, memoryTime, userTime time.Time) {
	t.Helper()
	if err := os.MkdirAll(p.MemoriesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if memoryFile != "" {
		path := filepath.Join(p.MemoriesDir, "MEMORY.md")
		if err := os.WriteFile(path, []byte(memoryFile), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, memoryTime, memoryTime); err != nil {
			t.Fatal(err)
		}
	}
	if userFile != "" {
		path := filepath.Join(p.MemoriesDir, "USER.md")
		if err := os.WriteFile(path, []byte(userFile), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, userTime, userTime); err != nil {
			t.Fatal(err)
		}
	}
}

func decodeJourneyOverlayPayload(t *testing.T, lines []string) journeyOverlayData {
	t.Helper()
	var b strings.Builder
	found := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(stripANSIForTest(line))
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
		t.Fatalf("no overlay payload in lines: %#v", lines)
	}
	raw, err := base64.StdEncoding.DecodeString(b.String())
	if err != nil {
		t.Fatalf("decode journey overlay base64: %v", err)
	}
	var env struct {
		Kind string          `json:"kind"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("decode journey overlay envelope: %v", err)
	}
	if env.Kind != "journey" {
		t.Fatalf("expected journey overlay, got %q", env.Kind)
	}
	var payload journeyOverlayData
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		t.Fatalf("decode journey overlay data: %v", err)
	}
	return payload
}

func stripANSIForTest(s string) string {
	// encodeHermesOverlay emits plain prefix lines; host framing may wrap them in
	// single-line box borders, so drop those without needing a full ANSI parser.
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "│")
	s = strings.TrimSuffix(s, "│")
	return strings.TrimSpace(s)
}

func TestLearningGraphJourneyRenderAndMutations(t *testing.T) {
	p := journeyTestProfile(t)

	usage := map[string]any{
		"agent-skill": map[string]any{
			"created_by":       "agent",
			"use_count":        2,
			"pinned":           true,
			"last_activity_at": "2026-01-05T00:00:00Z",
		},
		"used-skill": map[string]any{
			"created_by":       "installed",
			"use_count":        1,
			"last_activity_at": "2026-01-03T00:00:00Z",
		},
		"learned-skill": map[string]any{
			"created_by":       "learn",
			"last_activity_at": "2026-01-04T00:00:00Z",
		},
		"idle-skill": map[string]any{
			"created_by":       "installed",
			"last_activity_at": "2026-01-04T00:00:00Z",
		},
		"bundled-one": map[string]any{
			"created_by": "agent",
			"use_count":  10,
		},
		"archived-skill": map[string]any{
			"created_by": "agent",
		},
	}
	usageRaw, _ := json.Marshal(usage)
	if err := os.MkdirAll(p.SkillsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.SkillsDir, ".usage.json"), usageRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.SkillsDir, ".bundled_manifest"), []byte("bundled-one:abc123\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	writeJourneySkill(t, p, "coding/agent-skill", `---
name: agent-skill
description: Builds sorting helpers.
metadata:
  hermes:
    related_skills: [used-skill]
---
body
`)
	writeJourneySkill(t, p, "coding/used-skill", "---\nname: used-skill\ndescription: Used helper.\n---\nbody\n")
	writeJourneySkill(t, p, "research/learned-skill", "---\nname: learned-skill\ndescription: Learned helper.\n---\nbody\n")
	writeJourneySkill(t, p, "coding/idle-skill", "---\nname: idle-skill\ndescription: Never used.\n---\nbody\n")
	writeJourneySkill(t, p, "bundled-one", "---\nname: bundled-one\ndescription: Bundled.\n---\nbody\n")
	writeJourneySkill(t, p, ".archive/archived-skill", "---\nname: archived-skill\ndescription: Old.\n---\nbody\n")

	writeJourneyMemories(t, p,
		"Python coding note\nAgent-skill builds sorting tools.\n§\nSecond memory about travel\n",
		"Profile fact about testing\n",
		time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
	)

	graph := buildLearningGraph(p.SkillsDir, p.MemoriesDir)
	var ids []string
	for _, n := range graph.Nodes {
		ids = append(ids, n.ID)
	}
	wantPrefix := []string{"agent-skill", "used-skill", "learned-skill", "memory:memory:0:", "memory:memory:1:", "memory:profile:2:"}
	if len(ids) != len(wantPrefix) {
		t.Fatalf("expected %d journey nodes, got %d (%v)", len(wantPrefix), len(ids), ids)
	}
	for i, prefix := range wantPrefix {
		if !strings.HasPrefix(ids[i], prefix) {
			t.Fatalf("node %d = %q, want prefix %q", i, ids[i], prefix)
		}
	}
	if graph.Stats.LearnedSkills != 3 || graph.Stats.MemoryNodes != 3 || graph.Stats.RelatedEdges != 1 {
		t.Fatalf("unexpected journey stats: %+v", graph.Stats)
	}
	if graph.Stats.MemorySkillEdges != 3 || graph.Stats.AgentCreated != 1 || graph.Stats.Used != 2 || graph.Stats.Categories != 2 {
		t.Fatalf("unexpected journey stats details: %+v", graph.Stats)
	}
	if graph.Stats.IsolatedPct != 33.3 || graph.Stats.EdgesPerNode != 0.333 {
		t.Fatalf("unexpected density stats: %+v", graph.Stats)
	}
	for _, n := range graph.Nodes {
		if n.ID == "idle-skill" || n.ID == "bundled-one" || n.ID == "archived-skill" {
			t.Fatalf("journey graph must exclude idle/bundled/archived skills, got %q", n.ID)
		}
	}
	memoryCards := graph.Memory
	if len(memoryCards) != 3 {
		t.Fatalf("expected 3 memory cards, got %d", len(memoryCards))
	}
	if memoryCards[0].Title != "Python coding note" || memoryCards[2].Source != "profile" || memoryCards[2].Title != "Profile fact about testing" {
		t.Fatalf("unexpected memory cards: %+v", memoryCards)
	}

	// Compact JSON matches the upstream build_learning_graph shape.
	rawGraph, _ := json.Marshal(graph)
	if !strings.Contains(string(rawGraph), `"learned_skills":3`) ||
		!strings.Contains(string(rawGraph), `"memory_skill_edges":3`) ||
		!strings.Contains(string(rawGraph), `"memorySource":"profile"`) {
		t.Fatalf("unexpected journey graph JSON: %s", string(rawGraph))
	}

	rendered := renderJourneyFrames(graph, 60, 8)
	if rendered.Count != 6 {
		t.Fatalf("expected rendered count 6, got %d", rendered.Count)
	}
	if len(rendered.Summary) != 2 ||
		rendered.Summary[0] != "3 learned skills · 3 memories · 1 skill links" ||
		rendered.Summary[1] != "3 memory↔skill links · busiest day 4 Jan · 3 learned" {
		t.Fatalf("unexpected journey summary: %#v", rendered.Summary)
	}
	if rendered.Axis.Start != "2 Jan 2026" || rendered.Axis.End != "5 Jan 2026" {
		t.Fatalf("unexpected journey axis: %+v", rendered.Axis)
	}
	if len(rendered.Legend) != 2 || rendered.Legend[0].Label != "skills (3)" || rendered.Legend[1].Label != "memories (3)" {
		t.Fatalf("unexpected journey legend: %+v", rendered.Legend)
	}
	if len(rendered.Categories) != 2 || rendered.Categories[0].Label != "coding (2)" || rendered.Categories[1].Label != "research (1)" {
		t.Fatalf("unexpected journey category legend: %+v", rendered.Categories)
	}
	if len(rendered.Buckets) != 4 {
		t.Fatalf("expected 4 day buckets, got %d", len(rendered.Buckets))
	}
	if rendered.Buckets[0].Label != "2 Jan" || rendered.Buckets[3].Label != "5 Jan" {
		t.Fatalf("unexpected bucket labels: %q .. %q", rendered.Buckets[0].Label, rendered.Buckets[3].Label)
	}
	// Bar chart: 4 bucket rows + trajectory row; the last visible bucket ends ◀ now.
	if len(rendered.Grid) != 5 {
		t.Fatalf("expected 5 grid rows (4 buckets + trajectory), got %d", len(rendered.Grid))
	}
	var gridText []string
	for _, row := range rendered.Grid {
		var rb strings.Builder
		for _, run := range row {
			rb.WriteString(run.Text)
		}
		gridText = append(gridText, rb.String())
	}
	joinedGrid := strings.Join(gridText, "\n")
	for _, want := range []string{"2 Jan", "3 Jan", "4 Jan", "5 Jan", "◀ now", "trajectory", "✦"} {
		if !strings.Contains(joinedGrid, want) {
			t.Fatalf("journey chart missing %q:\n%s", want, joinedGrid)
		}
	}
	tree := buildJourneyTree(rendered.Buckets)
	if len(tree) != 13 {
		t.Fatalf("expected 13 tree rows (4 slices + 6 nodes + 3 gaps), got %d", len(tree))
	}
	if tree[0].Kind != "slice" || tree[1].Kind != "node" || tree[1].Node.Glyph != "◆" || tree[1].Node.FullLabel != "Profile fact about testing" {
		t.Fatalf("unexpected first tree rows: %+v %+v", tree[0], tree[1])
	}
	if tree[len(tree)-1].Kind != "node" || tree[len(tree)-1].Node.ID != "agent-skill" {
		t.Fatalf("expected newest entry last, got %+v", tree[len(tree)-1])
	}

	// Overlay component: opens on newest entry, supports open/item/delete/edit/close.
	comp := newJourneyOverlayComponent(graph, "", func() int { return 30 })
	payload := decodeJourneyOverlayPayload(t, comp.Render(100))
	if payload.Count != 6 || payload.Cursor != len(payload.Tree)-1 {
		t.Fatalf("expected journey cursor on newest entry, got cursor=%d tree=%d", payload.Cursor, len(payload.Tree))
	}
	if payload.Mode != "timeline" || len(payload.Summary) != 2 {
		t.Fatalf("unexpected journey payload: mode=%q summary=%v", payload.Mode, payload.Summary)
	}
	// Move up to the previous node (skipping gap rows).
	_, _ = comp.HandleInput("\x1b[A")
	afterUp := decodeJourneyOverlayPayload(t, comp.Render(100))
	if afterUp.Cursor >= payload.Cursor || afterUp.Tree[afterUp.Cursor].Kind == "gap" {
		t.Fatalf("expected up to land on a real row before cursor %d, got %d (%+v)", payload.Cursor, afterUp.Cursor, afterUp.Tree[afterUp.Cursor])
	}
	// Jump to a memory node, open its item body.
	for i, row := range comp.tree {
		if row.Kind == "node" && row.Node != nil && row.Node.ID == "memory:memory:0:"+comp.graph.Memory[0].Fingerprint {
			comp.cursor = i
			break
		}
	}
	if _, err := comp.HandleInput("\r"); err != nil {
		t.Fatal(err)
	}
	itemPayload := decodeJourneyOverlayPayload(t, comp.Render(100))
	if itemPayload.Mode != "item" || itemPayload.Item == nil || !strings.Contains(itemPayload.Item.Body, "Agent-skill builds sorting tools.") {
		t.Fatalf("expected memory item body, got mode=%q item=%+v", itemPayload.Mode, itemPayload.Item)
	}
	// d arms delete; y confirms with the active node id.
	_, _ = comp.HandleInput("d")
	confirmPayload := decodeJourneyOverlayPayload(t, comp.Render(100))
	if !confirmPayload.ConfirmDelete {
		t.Fatal("expected confirm-delete state after d")
	}
	res, _ := comp.HandleInput("y")
	if !res.Done {
		t.Fatal("expected delete confirmation to finish the overlay")
	}
	val, _ := res.Value.(map[string]any)
	if val["action"] != "delete" || !strings.HasPrefix(val["id"].(string), "memory:memory:0:") {
		t.Fatalf("unexpected delete action: %+v", val)
	}
	// e requests edit of the active node; q closes.
	comp.confirmDelete = false
	editRes, _ := comp.HandleInput("e")
	if val, _ := editRes.Value.(map[string]any); val["action"] != "edit" {
		t.Fatalf("expected edit action, got %+v", editRes.Value)
	}
	closeRes, _ := comp.HandleInput("q")
	if val, _ := closeRes.Value.(map[string]any); val["action"] != "close" {
		t.Fatalf("expected close action, got %+v", closeRes.Value)
	}
	var _ sdk.RemoteComponent = comp

	// Mutations: edit memory chunk, delete memory chunk, archive skill, refuse pinned delete.
	st := &state{paths: p}
	memID := "memory:memory:0:" + graph.Memory[0].Fingerprint
	if msg := st.editJourneyMemory(memID, "Updated coding note"); msg != "updated memory in MEMORY.md" {
		t.Fatalf("unexpected memory edit message: %q", msg)
	}
	memRaw, _ := os.ReadFile(filepath.Join(p.MemoriesDir, "MEMORY.md"))
	if !strings.Contains(string(memRaw), "Updated coding note") || strings.Contains(string(memRaw), "Python coding note") {
		t.Fatalf("memory edit did not rewrite chunk: %q", string(memRaw))
	}
	graphAfterEdit := buildLearningGraph(p.SkillsDir, p.MemoriesDir)
	if msg := st.deleteJourneyNode(graphAfterEdit, memID); msg != "memory node id is stale — refresh the graph" {
		t.Fatalf("expected stale memory id after text change, got %q", msg)
	}
	freshMemNode := graphAfterEdit.Nodes[len(graphAfterEdit.Nodes)-3]
	if msg := st.deleteJourneyNode(graphAfterEdit, freshMemNode.ID); msg != "deleted memory from MEMORY.md" {
		t.Fatalf("unexpected memory delete message: %q", msg)
	}
	memRaw, _ = os.ReadFile(filepath.Join(p.MemoriesDir, "MEMORY.md"))
	if strings.Contains(string(memRaw), "Updated coding note") {
		t.Fatalf("memory delete left chunk behind: %q", string(memRaw))
	}
	// Pinned skill delete is refused.
	if msg := st.deleteJourneyNode(graphAfterEdit, "agent-skill"); !strings.Contains(msg, "is pinned") {
		t.Fatalf("expected pinned refusal, got %q", msg)
	}
	// Archiving an unpinned skill moves it under skills/.archive/<name>.
	if msg := st.deleteJourneyNode(graphAfterEdit, "used-skill"); !strings.Contains(msg, "archived 'used-skill'") {
		t.Fatalf("unexpected skill archive message: %q", msg)
	}
	if _, err := os.Stat(filepath.Join(p.SkillsDir, ".archive", "used-skill", "SKILL.md")); err != nil {
		t.Fatalf("expected archived skill at .archive/used-skill: %v", err)
	}
	graphAfterArchive := buildLearningGraph(p.SkillsDir, p.MemoriesDir)
	for _, n := range graphAfterArchive.Nodes {
		if n.ID == "used-skill" {
			t.Fatal("archived skill must not appear in refreshed journey graph")
		}
	}
}

func TestJourneySkillFrontmatterFields(t *testing.T) {
	fm := parseSkillFrontmatterFields(`---
name: demo
description: Demo skill
category: top-cat
related_skills: [alpha, "beta"]
metadata:
  hermes:
    category: nested-cat
---
body
`)
	if fm.Name != "demo" || fm.Description != "Demo skill" {
		t.Fatalf("unexpected name/description: %+v", fm)
	}
	if fm.RelatedSkills == nil || !reflect.DeepEqual(fm.RelatedSkills, []string{"alpha", "beta"}) {
		t.Fatalf("unexpected related_skills: %#v", fm.RelatedSkills)
	}
	if fm.Category != "nested-cat" {
		t.Fatalf("expected later nested category override, got %q", fm.Category)
	}
	block := parseSkillFrontmatterFields("---\nname: x\nrelated_skills:\n  - one\n  - two\n---\n")
	if !reflect.DeepEqual(block.RelatedSkills, []string{"one", "two"}) {
		t.Fatalf("unexpected block related_skills: %#v", block.RelatedSkills)
	}
}
