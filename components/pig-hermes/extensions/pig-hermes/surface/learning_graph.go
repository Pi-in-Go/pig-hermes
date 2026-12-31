package surface

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Port of upstream agent/learning_graph.py: assemble the "learning made visible"
// graph: learned profile skills (agent-created, /learn, or used) plus
// MEMORY.md / USER.md chunks, with related_skills and lexical memory↔skill edges.

type learningGraphNode struct {
	ID           string `json:"id"`
	Label        string `json:"label"`
	Kind         string `json:"kind"` // "skill" | "memory"
	Timestamp    *int64 `json:"timestamp"`
	Category     string `json:"category"`
	UseCount     int    `json:"useCount"`
	State        string `json:"state"`
	CreatedBy    string `json:"createdBy"`
	Pinned       bool   `json:"pinned"`
	MemorySource string `json:"memorySource,omitempty"`

	// Internal fields used by rendering and mutations; never serialized.
	Path        string   `json:"-"`
	Body        string   `json:"-"`
	Fingerprint string   `json:"-"`
	Source      string   `json:"-"` // skill: "base" | "profile"
	Related     []string `json:"-"`
}

type learningEdge struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

type learningCluster struct {
	Category string `json:"category"`
	Count    int    `json:"count"`
}

type learningMemoryCard struct {
	Source      string `json:"source"`
	Timestamp   *int64 `json:"timestamp"`
	Title       string `json:"title"`
	Body        string `json:"body"`
	Fingerprint string `json:"fingerprint"`
}

type learningStats struct {
	Nodes            int     `json:"nodes"`
	RelatedEdges     int     `json:"related_edges"`
	EdgesPerNode     float64 `json:"edges_per_node"`
	LinkedNodes      int     `json:"linked_nodes"`
	IsolatedPct      float64 `json:"isolated_pct"`
	Categories       int     `json:"categories"`
	AgentCreated     int     `json:"agent_created"`
	Used             int     `json:"used"`
	TopCategories    [][]any `json:"top_categories"`
	MemoryNodes      int     `json:"memory_nodes"`
	MemorySkillEdges int     `json:"memory_skill_edges"`
	LearnedSkills    int     `json:"learned_skills"`
}

type learningGraph struct {
	Nodes    []learningGraphNode  `json:"nodes"`
	Edges    []learningEdge       `json:"edges"`
	Clusters []learningCluster    `json:"clusters"`
	Memory   []learningMemoryCard `json:"memory"`
	Stats    learningStats        `json:"stats"`
}

type skillFrontmatter struct {
	Name          string
	Description   string
	Category      string
	RelatedSkills []string
}

func parseSkillFrontmatterFields(raw string) skillFrontmatter {
	var fm skillFrontmatter
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	inFrontmatter := false
	sawOpen := false
	var activeListKey string
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !sawOpen {
			if i == 0 && trimmed == "---" {
				inFrontmatter = true
				sawOpen = true
				continue
			}
			continue
		}
		if inFrontmatter && trimmed == "---" {
			break
		}
		if !inFrontmatter {
			continue
		}
		if strings.HasPrefix(trimmed, "- ") && activeListKey != "" {
			item := strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
			item = strings.Trim(item, `"'`)
			if item != "" {
				switch activeListKey {
				case "related_skills":
					fm.RelatedSkills = append(fm.RelatedSkills, item)
				}
			}
			continue
		}
		activeListKey = ""
		key, val, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		switch key {
		case "name":
			if v := strings.Trim(val, `"'`); v != "" {
				fm.Name = v
			}
		case "description":
			if v := strings.Trim(val, `"'`); v != "" && fm.Description == "" {
				fm.Description = v
			}
		case "category":
			if v := strings.Trim(val, `"'`); v != "" {
				fm.Category = v
			}
		case "related_skills":
			fm.RelatedSkills = parseFrontmatterList(val)
			if len(fm.RelatedSkills) == 0 && val == "" {
				activeListKey = "related_skills"
			}
		}
	}
	if !sawOpen {
		// No frontmatter: first non-heading line is the description.
		for _, line := range lines {
			t := strings.TrimSpace(line)
			if t != "" && !strings.HasPrefix(t, "#") {
				fm.Description = t
				break
			}
		}
	} else if fm.Description == "" {
		// Fall back to the first body line after the frontmatter block.
		bodyStart := false
		for i, line := range lines {
			if i == 0 {
				continue
			}
			t := strings.TrimSpace(line)
			if !bodyStart {
				if t == "---" {
					bodyStart = true
				}
				continue
			}
			if t != "" && !strings.HasPrefix(t, "#") {
				fm.Description = strings.TrimSpace(t)
				break
			}
		}
	}
	return fm
}

func parseFrontmatterList(val string) []string {
	val = strings.TrimSpace(val)
	if val == "" {
		return nil
	}
	if strings.HasPrefix(val, "[") {
		val = strings.TrimSuffix(strings.TrimPrefix(val, "["), "]")
	}
	var out []string
	for _, part := range strings.Split(val, ",") {
		item := strings.TrimSpace(part)
		item = strings.Trim(item, `"'`)
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

func loadSkillUsageMap(skillsDir string) map[string]map[string]any {
	usage := map[string]map[string]any{}
	if strings.TrimSpace(skillsDir) == "" {
		return usage
	}
	raw, err := os.ReadFile(filepath.Join(skillsDir, ".usage.json"))
	if err != nil {
		return usage
	}
	raw = []byte(strings.TrimPrefix(string(raw), "\ufeff"))
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return usage
	}
	for name, v := range parsed {
		if rec, ok := v.(map[string]any); ok {
			usage[name] = rec
		}
	}
	return usage
}

var _usageTSKeys = []string{"last_activity_at", "last_used_at", "last_viewed_at", "last_patched_at", "created_at"}

func parseUsageTimestamp(v any) (int64, bool) {
	if v == nil {
		return 0, false
	}
	switch x := v.(type) {
	case float64:
		return int64(x), true
	case int64:
		return x, true
	case int:
		return int64(x), true
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0, false
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return int64(f), true
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
			if ts, err := time.Parse(layout, s); err == nil {
				return ts.Unix(), true
			}
		}
	}
	return 0, false
}

func usageRecordTimestamp(rec map[string]any) (int64, bool) {
	for _, key := range _usageTSKeys {
		if ts, ok := parseUsageTimestamp(rec[key]); ok {
			return ts, true
		}
	}
	return 0, false
}

func bundledSkillNames(skillsDir string) map[string]bool {
	out := map[string]bool{}
	if strings.TrimSpace(skillsDir) == "" {
		return out
	}
	raw, err := os.ReadFile(filepath.Join(skillsDir, ".bundled_manifest"))
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if k, _, ok := strings.Cut(line, ":"); ok {
			if name := strings.TrimSpace(k); name != "" {
				out[name] = true
			}
		}
	}
	return out
}

func walkSkillFiles(skillsDir string) []string {
	var out []string
	if strings.TrimSpace(skillsDir) == "" {
		return out
	}
	root := skillsDir
	if resolved, err := filepath.EvalSymlinks(skillsDir); err == nil && resolved != "" {
		root = resolved
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return out
	}
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if path != root && strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.EqualFold(d.Name(), "SKILL.md") {
			out = append(out, path)
		}
		return nil
	})
	return out
}

func skillPathCategory(skillFile, skillsRoot string) string {
	rel, err := filepath.Rel(skillsRoot, filepath.Dir(skillFile))
	if err != nil {
		return "general"
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) >= 2 && parts[0] != "" && parts[0] != "." {
		return parts[0]
	}
	return "general"
}

func learningMemoryFingerprint(entry string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(entry)))
	return hex.EncodeToString(sum[:])[:12]
}

func truncateRunes(s string, n int) string {
	if n < 0 {
		n = 0
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

func readMemoryChunks(path string) []string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	text := strings.TrimPrefix(string(raw), "\ufeff")
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(text, "\n§\n") {
		if t := strings.TrimSpace(part); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func memoryCardsForDir(memoriesDir string) []learningMemoryCard {
	var cards []learningMemoryCard
	if strings.TrimSpace(memoriesDir) == "" {
		return cards
	}
	files := []struct {
		name   string
		source string
	}{
		{"MEMORY.md", "memory"},
		{"USER.md", "profile"},
	}
	for _, f := range files {
		path := filepath.Join(memoriesDir, f.name)
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		fileTS := info.ModTime().Unix()
		for idx, chunk := range readMemoryChunks(path) {
			lines := strings.Split(strings.ReplaceAll(chunk, "\r\n", "\n"), "\n")
			first := strings.TrimSpace(lines[0])
			first = strings.TrimLeft(first, "# ")
			first = strings.TrimSpace(first)
			title := first
			if utf8.RuneCountInString(first) > 80 {
				title = truncateRunes(first, 80) + "…"
			}
			ts := fileTS + int64(idx)
			cards = append(cards, learningMemoryCard{
				Source:      f.source,
				Timestamp:   &ts,
				Title:       title,
				Body:        truncateRunes(chunk, 1200),
				Fingerprint: learningMemoryFingerprint(chunk),
			})
		}
	}
	return cards
}

func memoryNodeID(card learningMemoryCard, index int) string {
	return fmt.Sprintf("memory:%s:%d:%s", card.Source, index, card.Fingerprint)
}

var _learningTokenRe = regexp.MustCompile(`[^a-z0-9]+`)

func learningTokens(text string) map[string]bool {
	out := map[string]bool{}
	for _, tok := range _learningTokenRe.Split(strings.ToLower(text), -1) {
		if len(tok) >= 3 {
			out[tok] = true
		}
	}
	return out
}

func hasLearningSignal(node learningGraphNode) bool {
	return node.Source != "base" && (node.CreatedBy == "agent" || node.CreatedBy == "learn" || node.UseCount > 0)
}

func pyRoundToEven(x float64) float64 {
	return math.RoundToEven(x)
}

func roundTo(x float64, digits int) float64 {
	p := math.Pow(10, float64(digits))
	return pyRoundToEven(x*p) / p
}

// buildLearningGraph constructs the upstream learning-graph payload from the
// profile's skills directory and memories directory.
func buildLearningGraph(skillsDir, memoriesDir string) learningGraph {
	graph := learningGraph{
		Nodes:    []learningGraphNode{},
		Edges:    []learningEdge{},
		Clusters: []learningCluster{},
		Memory:   []learningMemoryCard{},
	}
	usage := loadSkillUsageMap(skillsDir)
	bundled := bundledSkillNames(skillsDir)
	root := skillsDir
	if resolved, err := filepath.EvalSymlinks(skillsDir); err == nil && resolved != "" {
		root = resolved
	}

	seenNames := map[string]bool{}
	var learnedSkills []learningGraphNode
	for _, path := range walkSkillFiles(skillsDir) {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		fm := parseSkillFrontmatterFields(string(raw))
		name := strings.TrimSpace(fm.Name)
		if name == "" {
			name = filepath.Base(filepath.Dir(path))
		}
		if name == "" || seenNames[name] {
			continue
		}
		seenNames[name] = true
		source := "profile"
		if bundled[name] {
			source = "base"
		}
		cat := strings.TrimSpace(fm.Category)
		if cat == "" {
			cat = skillPathCategory(path, root)
		}
		rec := usage[name]
		var ts *int64
		if t, ok := usageRecordTimestamp(rec); ok {
			ts = &t
		} else if info, err := os.Stat(path); err == nil {
			t := info.ModTime().Unix()
			ts = &t
		}
		useCount := 0
		if rec != nil {
			switch v := rec["use_count"].(type) {
			case float64:
				useCount = int(v)
			case int:
				useCount = v
			case string:
				useCount, _ = strconv.Atoi(strings.TrimSpace(v))
			}
		}
		state := "active"
		if rec != nil {
			if s, ok := rec["state"].(string); ok && s != "" {
				state = s
			}
		}
		createdBy := ""
		pinned := false
		if rec != nil {
			if s, ok := rec["created_by"].(string); ok {
				createdBy = s
			}
			if b, ok := rec["pinned"].(bool); ok {
				pinned = b
			}
		}
		node := learningGraphNode{
			ID:        name,
			Label:     name,
			Kind:      "skill",
			Timestamp: ts,
			Category:  cat,
			UseCount:  useCount,
			State:     state,
			CreatedBy: createdBy,
			Pinned:    pinned,
			Path:      path,
			Source:    source,
			Related:   append([]string(nil), fm.RelatedSkills...),
		}
		if hasLearningSignal(node) {
			learnedSkills = append(learnedSkills, node)
		}
	}

	cards := memoryCardsForDir(memoriesDir)
	graph.Memory = cards

	var nodes []*learningGraphNode
	for i := range learnedSkills {
		nodes = append(nodes, &learnedSkills[i])
	}

	// Skill related_skills edges (undirected, both endpoints exist, deduped).
	skillByID := map[string]*learningGraphNode{}
	for _, n := range nodes {
		skillByID[n.ID] = n
	}
	seenEdge := map[string]bool{}
	var skillEdges [][2]string
	for _, n := range nodes {
		for _, target := range n.Related {
			if target == "" || target == n.ID {
				continue
			}
			if _, ok := skillByID[target]; !ok {
				continue
			}
			a, b := n.ID, target
			if b < a {
				a, b = b, a
			}
			key := a + "\x00" + b
			if seenEdge[key] {
				continue
			}
			seenEdge[key] = true
			skillEdges = append(skillEdges, [2]string{a, b})
		}
	}

	// Memory→skill lexical edges: top-4 per card (name hit weighs 6).
	type tokenizedSkill struct {
		name   string
		tokens map[string]bool
		lower  string
	}
	skillMeta := make([]tokenizedSkill, 0, len(nodes))
	for _, n := range nodes {
		skillMeta = append(skillMeta, tokenizedSkill{name: n.ID, tokens: learningTokens(n.ID), lower: strings.ToLower(n.ID)})
	}
	var memoryEdges [][2]string
	for idx, card := range cards {
		text := strings.ToLower(card.Title + "\n" + card.Body)
		textTokens := learningTokens(text)
		type scoredSkill struct {
			score int
			name  string
		}
		var scored []scoredSkill
		for _, sm := range skillMeta {
			score := 0
			if strings.Contains(text, sm.lower) {
				score += 6
			}
			for tok := range sm.tokens {
				if textTokens[tok] {
					score++
				}
			}
			if score > 0 {
				scored = append(scored, scoredSkill{score: score, name: sm.name})
			}
		}
		sort.SliceStable(scored, func(i, j int) bool {
			if scored[i].score != scored[j].score {
				return scored[i].score > scored[j].score
			}
			return scored[i].name < scored[j].name
		})
		if len(scored) > 4 {
			scored = scored[:4]
		}
		for _, s := range scored {
			memoryEdges = append(memoryEdges, [2]string{memoryNodeID(card, idx), s.name})
		}
	}

	for _, e := range skillEdges {
		graph.Edges = append(graph.Edges, learningEdge{Source: e[0], Target: e[1]})
	}
	for _, e := range memoryEdges {
		graph.Edges = append(graph.Edges, learningEdge{Source: e[0], Target: e[1]})
	}

	// Graph nodes: learned skills first, then memory cards.
	for i := range learnedSkills {
		graph.Nodes = append(graph.Nodes, learnedSkills[i])
	}
	for i, card := range cards {
		body := card.Body
		graph.Nodes = append(graph.Nodes, learningGraphNode{
			ID:           memoryNodeID(card, i),
			Label:        card.Title,
			Kind:         "memory",
			Timestamp:    card.Timestamp,
			Category:     "memory",
			UseCount:     0,
			State:        "active",
			CreatedBy:    "memory",
			Pinned:       false,
			MemorySource: card.Source,
			Body:         body,
			Fingerprint:  card.Fingerprint,
		})
	}

	// Clusters: skill categories in encountered order, then memory.
	catOrder := []string{}
	catCounts := map[string]int{}
	for _, n := range learnedSkills {
		if _, ok := catCounts[n.Category]; !ok {
			catOrder = append(catOrder, n.Category)
		}
		catCounts[n.Category]++
	}
	if len(cards) > 0 {
		catOrder = append(catOrder, "memory")
		catCounts["memory"] = len(cards)
	}
	sort.SliceStable(catOrder, func(i, j int) bool {
		return catCounts[catOrder[i]] > catCounts[catOrder[j]]
	})
	for _, cat := range catOrder {
		graph.Clusters = append(graph.Clusters, learningCluster{Category: cat, Count: catCounts[cat]})
	}

	// Density stats over learned skills + skill edges.
	n := len(learnedSkills)
	denom := n
	if denom == 0 {
		denom = 1
	}
	linked := map[string]bool{}
	for _, e := range skillEdges {
		linked[e[0]] = true
		linked[e[1]] = true
	}
	catSet := map[string]bool{}
	agentCreated, used := 0, 0
	for _, s := range learnedSkills {
		catSet[s.Category] = true
		if s.CreatedBy == "agent" {
			agentCreated++
		}
		if s.UseCount > 0 {
			used++
		}
	}
	type catPair struct {
		cat   string
		count int
	}
	var pairs []catPair
	for _, cat := range catOrderSkills(learnedSkills) {
		pairs = append(pairs, catPair{cat: cat, count: catCounts[cat]})
	}
	sort.SliceStable(pairs, func(i, j int) bool { return pairs[i].count > pairs[j].count })
	if len(pairs) > 8 {
		pairs = pairs[:8]
	}
	top := make([][]any, 0, len(pairs))
	for _, p := range pairs {
		top = append(top, []any{p.cat, p.count})
	}
	graph.Stats = learningStats{
		Nodes:            n,
		RelatedEdges:     len(skillEdges),
		EdgesPerNode:     roundTo(float64(len(skillEdges))/float64(denom), 3),
		LinkedNodes:      len(linked),
		IsolatedPct:      roundTo(100*float64(denom-len(linked))/float64(denom), 1),
		Categories:       len(catSet),
		AgentCreated:     agentCreated,
		Used:             used,
		TopCategories:    top,
		MemoryNodes:      len(cards),
		MemorySkillEdges: len(memoryEdges),
		LearnedSkills:    n,
	}
	return graph
}

func catOrderSkills(nodes []learningGraphNode) []string {
	var order []string
	seen := map[string]bool{}
	for _, n := range nodes {
		if !seen[n.Category] {
			seen[n.Category] = true
			order = append(order, n.Category)
		}
	}
	return order
}
