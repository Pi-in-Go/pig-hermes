package surface

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/memory"
)

// ── /journey, /learning, /memory-graph ───────────────────────────────────────

func buildJourneyTree(buckets []journeyBucketRow) []journeyTreeRow {
	var tree []journeyTreeRow
	for i, bucket := range buckets {
		if i > 0 {
			tree = append(tree, journeyTreeRow{Kind: "gap"})
		}
		b := bucket
		tree = append(tree, journeyTreeRow{
			Kind:           "slice",
			BucketLabel:    b.Label,
			BucketColor:    b.Color,
			BucketCategory: b.Category,
			BucketSkills:   b.Skills,
			BucketMemories: b.Memories,
		})
		for j := range b.Nodes {
			n := b.Nodes[j]
			tree = append(tree, journeyTreeRow{
				Kind:        "node",
				BucketLabel: bucket.Label,
				Node:        &n,
				Last:        j == len(b.Nodes)-1,
			})
		}
	}
	return tree
}

type journeyOverlayComponent struct {
	graph         learningGraph
	rendered      journeyRendered
	tree          []journeyTreeRow
	layoutWidth   int
	layoutHeight  int
	cursor        int
	mode          string // "timeline" | "item"
	itemScroll    int
	confirmDelete bool
	notice        string
	initialized   bool
	heightFn      func() int
}

func newJourneyOverlayComponent(graph learningGraph, notice string, heightFn func() int) *journeyOverlayComponent {
	c := &journeyOverlayComponent{
		graph:    graph,
		mode:     "timeline",
		notice:   notice,
		heightFn: heightFn,
	}
	c.ensureLayout(100)
	// Open on the newest entry, matching upstream Journey.
	if len(c.tree) > 0 {
		c.cursor = len(c.tree) - 1
	}
	return c
}

func (c *journeyOverlayComponent) terminalHeight() int {
	if c.heightFn != nil {
		if h := c.heightFn(); h > 0 {
			return h
		}
	}
	return 24
}

func (c *journeyOverlayComponent) ensureLayout(width int) {
	if width < 40 {
		width = 40
	}
	termRows := c.terminalHeight()
	if termRows < 16 {
		termRows = 16
	}
	cols := width - 3
	if cols < 40 {
		cols = 40
	}
	rows := termRows - 2
	chartRows := int(math.Floor(float64(rows) * 0.32))
	if chartRows < 5 {
		chartRows = 5
	}
	if chartRows > 8 {
		chartRows = 8
	}
	if c.initialized && c.layoutWidth == cols && c.layoutHeight == chartRows {
		return
	}
	c.rendered = renderJourneyFrames(c.graph, cols, chartRows)
	c.tree = buildJourneyTree(c.rendered.Buckets)
	c.layoutWidth = cols
	c.layoutHeight = chartRows
	c.initialized = true
	if len(c.tree) == 0 {
		c.cursor = 0
	} else {
		c.cursor = snapJourneyCursor(c.tree, c.cursor)
	}
	// Preserve newest-entry default on first layout.
	if c.cursor == 0 && len(c.tree) > 0 {
		last := len(c.tree) - 1
		for last > 0 && c.tree[last].Kind == "gap" {
			last--
		}
		c.cursor = last
	}
}

func journeyCursorOnRealRow(tree []journeyTreeRow, idx int) bool {
	return idx >= 0 && idx < len(tree) && tree[idx].Kind != "gap"
}

func stepJourneyTree(tree []journeyTreeRow, from, dir int) int {
	i := from + dir
	for i >= 0 && i < len(tree) && tree[i].Kind == "gap" {
		i += dir
	}
	if i < 0 || i >= len(tree) {
		return from
	}
	return i
}

func snapJourneyCursor(tree []journeyTreeRow, idx int) int {
	if len(tree) == 0 {
		return 0
	}
	if idx < 0 {
		idx = 0
	}
	if idx >= len(tree) {
		idx = len(tree) - 1
	}
	if tree[idx].Kind != "gap" {
		return idx
	}
	next := stepJourneyTree(tree, idx, 1)
	if next == idx {
		return stepJourneyTree(tree, idx, -1)
	}
	return next
}

func (c *journeyOverlayComponent) activeNode() (*journeyBucketNode, string) {
	if !journeyCursorOnRealRow(c.tree, c.cursor) {
		return nil, ""
	}
	row := c.tree[c.cursor]
	if row.Kind != "node" || row.Node == nil {
		return nil, ""
	}
	return row.Node, row.BucketLabel
}

func (c *journeyOverlayComponent) pageSize() int {
	termRows := c.terminalHeight()
	page := termRows - 16
	if page < 5 {
		page = 5
	}
	return page
}

func (c *journeyOverlayComponent) Render(width int) []string {
	c.ensureLayout(width)
	payload := journeyOverlayData{
		Grid:          c.rendered.Grid,
		Legend:        c.rendered.Legend,
		Categories:    c.rendered.Categories,
		Axis:          c.rendered.Axis,
		Summary:       c.rendered.Summary,
		Count:         c.rendered.Count,
		Tree:          c.tree,
		Cursor:        c.cursor,
		Mode:          c.mode,
		Notice:        c.notice,
		ConfirmDelete: c.confirmDelete,
		ItemScroll:    c.itemScroll,
	}
	if c.mode == "item" {
		if node, bucket := c.activeNode(); node != nil {
			cp := *node
			payload.Item = &cp
			payload.ItemBucket = bucket
		} else {
			payload.Mode = "timeline"
		}
	}
	return encodeHermesOverlay("journey", payload, width)
}

func (c *journeyOverlayComponent) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	if c.confirmDelete {
		if data == "y" || data == "Y" {
			if node, _ := c.activeNode(); node != nil {
				return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "delete", "id": node.ID}}, nil
			}
		}
		c.confirmDelete = false
		return sdk.RemoteComponentResult{}, nil
	}

	if data == "q" || data == "\x03" {
		return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "close"}}, nil
	}

	active, _ := c.activeNode()
	if active != nil && data == "d" {
		c.notice = ""
		c.confirmDelete = true
		return sdk.RemoteComponentResult{}, nil
	}
	if active != nil && data == "e" {
		c.notice = ""
		return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "edit", "id": active.ID}}, nil
	}

	if c.mode == "item" {
		page := c.pageSize()
		switch data {
		case "\x1b", "\x1b[D", "h":
			c.mode = "timeline"
			c.itemScroll = 0
		case "\x1b[A", "k":
			c.itemScroll -= 2
		case "\x1b[B", "j":
			c.itemScroll += 2
		case "\x1b[5~", "\x15":
			c.itemScroll -= page
		case "\x1b[6~", "\x04", " ":
			c.itemScroll += page
		case "g":
			c.itemScroll = 0
		case "G":
			c.itemScroll = 1 << 20
		}
		if c.itemScroll < 0 {
			c.itemScroll = 0
		}
		return sdk.RemoteComponentResult{}, nil
	}

	page := c.pageSize()
	switch data {
	case "\x1b", "\x1b[D", "h":
		return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "close"}}, nil
	case "\x1b[A", "k":
		c.cursor = stepJourneyTree(c.tree, c.cursor, -1)
		c.notice = ""
	case "\x1b[B", "j":
		c.cursor = stepJourneyTree(c.tree, c.cursor, 1)
		c.notice = ""
	case "\x1b[5~", "\x15":
		c.cursor = snapJourneyCursor(c.tree, c.cursor-page)
		c.notice = ""
	case "\x1b[6~", "\x04":
		c.cursor = snapJourneyCursor(c.tree, c.cursor+page)
		c.notice = ""
	case "g":
		c.cursor = 0
		for c.cursor < len(c.tree) && c.tree[c.cursor].Kind == "gap" {
			c.cursor++
		}
	case "G":
		c.cursor = len(c.tree) - 1
		for c.cursor > 0 && c.tree[c.cursor].Kind == "gap" {
			c.cursor--
		}
	case "\r", "\n", "\x1b[C", "l":
		if active != nil && active.Body != "" {
			c.mode = "item"
			c.itemScroll = 0
		}
	}
	return sdk.RemoteComponentResult{}, nil
}

func openJourneyOverlay(ctx sdk.Context, graph learningGraph, notice string) (map[string]any, bool) {
	if !customFrontendCheck(ctx) {
		return nil, false
	}
	heightFn := func() int {
		if h := ctx.Height(); h > 0 {
			return h
		}
		return 24
	}
	comp := newJourneyOverlayComponent(graph, notice, heightFn)
	raw, err := ctx.Custom(comp, sdk.RemoteOverlayOptions{
		Overlay: true,
	})
	if err != nil {
		return nil, false
	}
	if m, ok := raw.(map[string]any); ok {
		return m, true
	}
	return nil, false
}

// ── Journey command + node mutations ─────────────────────────────────────────

func (s *state) buildJourneyGraph() learningGraph {
	return buildLearningGraph(s.paths.SkillsDir, s.paths.MemoriesDir)
}

func (s *state) collectJourneyNodes() []learningGraphNode {
	return s.buildJourneyGraph().Nodes
}

func parseJourneyMemoryID(id string) (source string, globalIndex int, fingerprint string, ok bool) {
	parts := strings.Split(id, ":")
	if len(parts) != 3 && len(parts) != 4 {
		return "", 0, "", false
	}
	if parts[0] != "memory" || (parts[1] != "memory" && parts[1] != "profile") {
		return "", 0, "", false
	}
	idx, err := strconv.Atoi(parts[2])
	if err != nil {
		return "", 0, "", false
	}
	if len(parts) == 4 {
		fingerprint = parts[3]
	}
	return parts[1], idx, fingerprint, true
}

func memorySourceFileName(source string) string {
	if source == "profile" {
		return "USER.md"
	}
	return "MEMORY.md"
}

func resolveJourneyMemoryChunk(memoriesDir, source string, globalIndex int, fingerprint string) (path, chunk string, err error) {
	path = filepath.Join(memoriesDir, memorySourceFileName(source))
	if _, statErr := os.Stat(path); statErr != nil {
		return "", "", fmt.Errorf("%s not found", memorySourceFileName(source))
	}
	chunks := readMemoryChunks(path)
	if fingerprint != "" {
		for _, ch := range chunks {
			if learningMemoryFingerprint(ch) == fingerprint {
				return path, ch, nil
			}
		}
		return "", "", fmt.Errorf("memory node id is stale — refresh the graph")
	}
	// Legacy id without fingerprint: resolve by combined card position.
	if source == "profile" {
		memChunks := readMemoryChunks(filepath.Join(memoriesDir, "MEMORY.md"))
		globalIndex -= len(memChunks)
	}
	if globalIndex < 0 || globalIndex >= len(chunks) {
		return "", "", fmt.Errorf("memory node id is stale — refresh the graph")
	}
	return path, chunks[globalIndex], nil
}

func (s *state) deleteJourneyNode(graph learningGraph, id string) string {
	var node *learningGraphNode
	for i := range graph.Nodes {
		if graph.Nodes[i].ID == id {
			node = &graph.Nodes[i]
			break
		}
	}
	if node == nil && strings.HasPrefix(id, "memory:") {
		node = &learningGraphNode{ID: id, Kind: "memory"}
	}
	if node == nil {
		return fmt.Sprintf("node %q not found", id)
	}
	if node.Kind == "memory" {
		source, gidx, fp, ok := parseJourneyMemoryID(id)
		if !ok {
			return fmt.Sprintf("bad memory node id %q", id)
		}
		_, chunk, err := resolveJourneyMemoryChunk(s.paths.MemoriesDir, source, gidx, fp)
		if err != nil {
			return err.Error()
		}
		store := memory.NewStore(s.paths.MemoriesDir, 0, 0)
		target := memory.TargetMemory
		if source == "profile" {
			target = memory.TargetUser
		}
		if _, err := store.Apply(context.Background(), target, []memory.Operation{{Action: "remove", OldText: chunk}}); err != nil {
			return fmt.Sprintf("delete failed: %v", err)
		}
		return "deleted memory from " + memorySourceFileName(source)
	}
	if node.Pinned {
		return fmt.Sprintf("'%s' is pinned — unpin it first (hermes curator unpin %s)", node.ID, node.ID)
	}
	if node.Path == "" {
		return fmt.Sprintf("cannot delete node %q", id)
	}
	skillDir := filepath.Dir(node.Path)
	archiveDir := filepath.Join(s.paths.SkillsDir, ".archive")
	if err := os.MkdirAll(archiveDir, 0o755); err != nil {
		return fmt.Sprintf("failed to create archive dir: %v", err)
	}
	dest := filepath.Join(archiveDir, node.ID)
	if _, err := os.Stat(dest); err == nil {
		dest = filepath.Join(archiveDir, fmt.Sprintf("%s-%s", filepath.Base(skillDir), time.Now().UTC().Format("20060102150405")))
	}
	if err := os.Rename(skillDir, dest); err != nil {
		return fmt.Sprintf("delete failed: %v", err)
	}
	return fmt.Sprintf("archived '%s' — restore with: hermes curator restore %s", node.ID, node.ID)
}

func (s *state) editJourneyMemory(id, newText string) string {
	source, gidx, fp, ok := parseJourneyMemoryID(id)
	if !ok {
		return fmt.Sprintf("bad memory node id %q", id)
	}
	_, chunk, err := resolveJourneyMemoryChunk(s.paths.MemoriesDir, source, gidx, fp)
	if err != nil {
		return err.Error()
	}
	body := strings.TrimSpace(newText)
	if body == "" {
		return "empty memory — use delete to remove it"
	}
	store := memory.NewStore(s.paths.MemoriesDir, 0, 0)
	target := memory.TargetMemory
	if source == "profile" {
		target = memory.TargetUser
	}
	if _, err := store.Apply(context.Background(), target, []memory.Operation{{Action: "patch", OldText: chunk, Content: body}}); err != nil {
		return fmt.Sprintf("edit failed: %v", err)
	}
	return "updated memory in " + memorySourceFileName(source)
}

func (s *state) journeyNodeDetail(graph learningGraph, id string) string {
	for i := range graph.Nodes {
		n := &graph.Nodes[i]
		if n.ID != id {
			continue
		}
		if n.Kind == "memory" {
			source, gidx, fp, ok := parseJourneyMemoryID(id)
			if !ok {
				return fmt.Sprintf("bad memory node id %q", id)
			}
			if _, chunk, err := resolveJourneyMemoryChunk(s.paths.MemoriesDir, source, gidx, fp); err == nil {
				return chunk
			}
		}
		if n.Path != "" {
			if raw, err := os.ReadFile(n.Path); err == nil {
				return strings.TrimSpace(string(raw))
			}
		}
		return n.Body
	}
	return ""
}

func (s *state) cmdJourney(ctx sdk.Context, args string) error {
	fields := strings.Fields(strings.TrimSpace(args))
	graph := s.buildJourneyGraph()

	for _, f := range fields {
		if f == "--json" {
			raw, _ := json.MarshalIndent(graph, "", "  ")
			s.show(ctx, string(raw))
			return nil
		}
	}

	if len(fields) == 0 {
		if safeHasUI(ctx) && customFrontendCheck(ctx) {
			notice := ""
			for {
				picked, ok := openJourneyOverlay(ctx, graph, notice)
				if !ok {
					break
				}
				action, _ := picked["action"].(string)
				switch action {
				case "delete":
					id, _ := picked["id"].(string)
					notice = s.deleteJourneyNode(graph, id)
					graph = s.buildJourneyGraph()
					continue
				case "edit":
					id, _ := picked["id"].(string)
					content := s.journeyNodeDetail(graph, id)
					if content == "" {
						s.show(ctx, fmt.Sprintf("cannot edit %s", id))
						return nil
					}
					s.show(ctx, fmt.Sprintf("%s\n\nEdit with `/journey edit %s <text>` (memories) or edit the SKILL.md directly.", content, id))
					return nil
				default:
					return nil
				}
			}
		}
		// Inline fallback for hosts without the native Journey pane.
		if len(graph.Nodes) == 0 {
			s.show(ctx, "No learning yet — your learned skills and memories will start mapping out here as you use Hermes.")
			return nil
		}
		rendered := renderJourneyFrames(graph, 88, 24)
		var b strings.Builder
		b.WriteString("✦ Journey · learned skills & memories over time\n")
		b.WriteString("  ● skills / ◆ memories\n")
		for _, line := range rendered.Summary {
			fmt.Fprintf(&b, "  %s\n", line)
		}
		for _, row := range buildJourneyTree(rendered.Buckets) {
			switch row.Kind {
			case "slice":
				skWord, memWord := "skills", "memories"
				if row.BucketSkills == 1 {
					skWord = "skill"
				}
				if row.BucketMemories == 1 {
					memWord = "memory"
				}
				meta := fmt.Sprintf(" · %d %s · %d %s", row.BucketSkills, skWord, row.BucketMemories, memWord)
				if row.BucketCategory != "" {
					meta += " · " + row.BucketCategory
				}
				fmt.Fprintf(&b, "  %s%s\n", row.BucketLabel, meta)
			case "node":
				rail := "├─"
				if row.Last {
					rail = "└─"
				}
				fmt.Fprintf(&b, "   %s %s %s  %s\n", rail, row.Node.Glyph, row.Node.FullLabel, row.Node.Meta)
			}
		}
		s.show(ctx, strings.TrimRight(b.String(), "\n"))
		return nil
	}

	sub := strings.ToLower(fields[0])
	switch sub {
	case "list", "ls":
		if len(graph.Nodes) == 0 {
			s.show(ctx, "No learning yet.")
			return nil
		}
		var b strings.Builder
		for _, n := range graph.Nodes {
			card := journeyNodeCard(&n)
			fmt.Fprintf(&b, "%-34s  %s %-40s  %s\n", n.ID, card.Glyph, card.FullLabel, card.Meta)
		}
		s.show(ctx, strings.TrimRight(b.String(), "\n"))
		return nil

	case "delete", "rm":
		if len(fields) < 2 {
			s.show(ctx, "Usage: /journey delete <id>")
			return nil
		}
		s.show(ctx, s.deleteJourneyNode(graph, fields[1]))
		return nil

	case "edit":
		if len(fields) < 2 {
			s.show(ctx, "Usage: /journey edit <id> [new text]")
			return nil
		}
		id := fields[1]
		var node *learningGraphNode
		for i := range graph.Nodes {
			if graph.Nodes[i].ID == id {
				node = &graph.Nodes[i]
				break
			}
		}
		if node == nil {
			s.show(ctx, fmt.Sprintf("node %q not found (run `/journey list` to see ids)", id))
			return nil
		}
		if len(fields) >= 3 && node.Kind == "memory" {
			s.show(ctx, s.editJourneyMemory(id, strings.Join(fields[2:], " ")))
			return nil
		}
		content := s.journeyNodeDetail(graph, id)
		s.show(ctx, fmt.Sprintf("Node %s (%s)\n  Path: %s\n\n%s", id, node.Kind, node.Path, content))
		return nil

	default:
		s.show(ctx, "Usage: /journey [list | delete <id> | edit <id> | --json]")
		return nil
	}
}
