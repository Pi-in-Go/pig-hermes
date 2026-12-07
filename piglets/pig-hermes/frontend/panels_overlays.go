package frontend

import (
	"fmt"
	"strings"
)

// TodoItem represents one task in Hermes's TodoPanel, matching upstream types.ts.
type TodoItem struct {
	ID      string
	Content string
	Status  string // "pending", "in_progress", "completed", "cancelled"
	Parent  string
}

// todoGlyph ports upstream ui-tui/src/lib/todo.ts:todoGlyph.
func todoGlyph(status string) string {
	switch status {
	case "completed":
		return "[x]"
	case "cancelled":
		return "[-]"
	case "in_progress":
		return "[>]"
	default:
		return "[ ]"
	}
}

// todoTone ports upstream ui-tui/src/lib/todo.ts:todoTone ("active", "body", "dim").
func todoTone(status string) string {
	switch status {
	case "in_progress":
		return "active"
	case "pending":
		return "body"
	default:
		return "dim"
	}
}

type todoTreeNode struct {
	item  TodoItem
	depth int
}

// todoTree orders nested todos in DFS order (parents before children; dangling/cyclic
// parents degrade to depth 0), porting upstream ui-tui/src/lib/todo.ts:todoTree.
func todoTree(todos []TodoItem) []todoTreeNode {
	ids := make(map[string]struct{}, len(todos))
	for _, t := range todos {
		ids[t.ID] = struct{}{}
	}
	kids := make(map[string][]TodoItem)
	var roots []TodoItem
	for _, t := range todos {
		if t.Parent != "" && t.Parent != t.ID {
			if _, ok := ids[t.Parent]; ok {
				kids[t.Parent] = append(kids[t.Parent], t)
				continue
			}
		}
		roots = append(roots, t)
	}
	var out []todoTreeNode
	seen := make(map[string]struct{}, len(todos))
	var walk func(item TodoItem, depth int)
	walk = func(item TodoItem, depth int) {
		if _, ok := seen[item.ID]; ok {
			return
		}
		seen[item.ID] = struct{}{}
		out = append(out, todoTreeNode{item: item, depth: depth})
		for _, k := range kids[item.ID] {
			walk(k, depth+1)
		}
	}
	for _, r := range roots {
		walk(r, 0)
	}
	for _, t := range todos {
		if _, ok := seen[t.ID]; !ok {
			seen[t.ID] = struct{}{}
			out = append(out, todoTreeNode{item: t, depth: 0})
		}
	}
	return out
}

// renderTodoPanel renders upstream ui-tui/src/components/todoPanel.tsx:TodoPanel.
func renderTodoPanel(todos []TodoItem, collapsed bool, incomplete bool, width int, p palette) []string {
	if len(todos) == 0 {
		return nil
	}
	done := 0
	pending := 0
	for _, t := range todos {
		switch t.Status {
		case "completed":
			done++
		case "pending", "in_progress":
			pending++
		}
	}
	glyph := "▾ "
	if collapsed {
		glyph = "▸ "
	}
	header := fg(p.accent, glyph) + fgBold(p.text, "Tasks") + " " + fg(p.muted, fmt.Sprintf("(%d/%d)", done, len(todos)))
	if incomplete && pending > 0 {
		if pending == 1 {
			header += " " + fg(p.dim, "(1 incomplete)")
		} else {
			header += " " + fg(p.dim, fmt.Sprintf("(%d incomplete)", pending))
		}
	}
	out := []string{truncateANSI(" "+header, width)}
	if collapsed {
		return out
	}
	for _, node := range todoTree(todos) {
		depth := min(node.depth, 4)
		indent := "   " + strings.Repeat("  ", depth)
		tone := todoTone(node.item.Status)
		colorHex := p.muted
		switch tone {
		case "active":
			colorHex = p.text
		case "body":
			colorHex = p.label
		}
		row := indent + fg(colorHex, todoGlyph(node.item.Status)+" "+sanitizePlain(node.item.Content))
		if tone == "dim" {
			row = "\x1b[2m" + row + "\x1b[22m"
		}
		out = append(out, truncateANSI(row, width))
	}
	return out
}

// renderAccordionHeader renders upstream ui-tui/src/components/accordion.tsx header.
func renderAccordionHeader(title string, open bool, count int, suffix string, width int, p palette) string {
	glyph := "▸ "
	if open {
		glyph = "▾ "
	}
	row := fg(p.accent, glyph) + fgBold(p.accent, title)
	if count >= 0 {
		row += fg(p.muted, fmt.Sprintf(" (%d)", count))
	}
	if suffix != "" {
		row += fg(p.muted, " "+suffix)
	}
	return truncateANSI(" "+row, width)
}

const queueWindowSize = 3

// getQueueWindow computes the 3-row sliding window over queued messages,
// porting upstream ui-tui/src/components/queuedMessages.tsx:getQueueWindow.
func getQueueWindow(queueLen int, editIdx int) (start, end int, showLead, showTail bool) {
	if editIdx < 0 {
		start = 0
	} else {
		maxStart := max(queueLen-queueWindowSize, 0)
		start = min(max(editIdx-1, 0), maxStart)
	}
	end = min(queueLen, start+queueWindowSize)
	return start, end, start > 0, end < queueLen
}

// renderQueuedMessages renders upstream ui-tui/src/components/queuedMessages.tsx.
func renderQueuedMessages(queued []string, editIdx int, width int, p palette) []string {
	if len(queued) == 0 {
		return nil
	}
	start, end, showLead, showTail := getQueueWindow(len(queued), editIdx)
	header := fmt.Sprintf("Queued (%d)", len(queued))
	if editIdx >= 0 && editIdx < len(queued) {
		header += fmt.Sprintf(" · editing #%d", editIdx+1)
	}
	out := []string{" " + fg(p.muted, header)}
	if showLead {
		out = append(out, "  "+fg(p.dim, "…"))
	}
	previewMax := max(width-10, 16)
	for i := start; i < end; i++ {
		active := i == editIdx
		prefix := "  "
		colorHex := p.muted
		if active {
			prefix = "▸ "
			colorHex = p.accent
		}
		preview := compactPreview(queued[i], previewMax)
		out = append(out, truncateANSI(" "+fg(colorHex, fmt.Sprintf("%s%d. %s", prefix, i+1, preview)), width))
	}
	if showTail {
		out = append(out, "   "+fg(p.dim, fmt.Sprintf("+%d more", len(queued)-end)))
	}
	return out
}

func compactPreview(s string, maxChars int) string {
	one := strings.Join(strings.Fields(s), " ")
	runes := []rune(one)
	if len(runes) == 0 {
		return ""
	}
	if len(runes) > maxChars && maxChars > 1 {
		return string(runes[:maxChars-1]) + "…"
	}
	return one
}

// subagentStatusGlyph ports upstream ui-tui/src/lib/subagentGlyph.ts:statusGlyph.
func subagentStatusGlyph(status string, p palette) (glyph string, colorHex string) {
	switch status {
	case "running":
		return "●", p.accent
	case "queued", "dispatched":
		return "○", p.muted
	case "finalizing":
		return "◐", p.accent
	case "completed":
		return "✓", p.ok
	case "interrupted", "cancelled":
		return "■", p.warn
	case "rejected":
		return "⊘", p.warn
	case "failed":
		return "✗", p.err
	case "timeout":
		return "⌛", p.warn
	case "error":
		return "⚠", p.err
	default:
		return "·", p.muted
	}
}

// processStatusGlyph ports upstream ui-tui/src/lib/processGlyph.ts:processGlyph.
func processStatusGlyph(status string, p palette) (glyph string, colorHex string) {
	switch status {
	case "running":
		return "⚙", p.accent
	case "done":
		return "✔", p.ok
	case "failed":
		return "✘", p.err
	case "killed":
		return "✘", p.warn
	default:
		return "?", p.muted
	}
}

// RewindBrowseState holds state for the inline RewindBrowse bar (Esc Esc / /rewind),
// porting upstream ui-tui/src/components/rewindBrowse.tsx.
type RewindBrowseState struct {
	Active  bool
	Targets []string // user prompt texts in chronological order
	Idx     int
}

func renderRewindBrowseBar(st RewindBrowseState, width int, p palette) string {
	if !st.Active || len(st.Targets) == 0 {
		return ""
	}
	idx := min(max(st.Idx, 0), len(st.Targets)-1)
	preview := compactPreview(st.Targets[idx], max(width-48, 12))
	hint := fmt.Sprintf("Rewind [%d/%d] %q · ←/→ prev/next · Enter edit · f fork · Esc back", idx+1, len(st.Targets), preview)
	return truncateANSI(" "+fg(p.muted, hint), width)
}

// renderSessionSwitcherRow formats a row in Hermes's ActiveSessionSwitcher,
// matching upstream ui-tui/src/components/activeSessionSwitcher.tsx status glyphs.
func sessionStatusGlyph(status string) string {
	switch status {
	case "idle":
		return "✓"
	case "starting":
		return "…"
	case "waiting":
		return "?"
	case "working":
		return "▶"
	default:
		return "·"
	}
}

// modelPickerCommand ports upstream ui-tui/src/components/modelPicker.tsx:modelPickerCommand.
func modelPickerCommand(model, providerSlug string, persistGlobal bool, reasoning string) string {
	scope := "--session"
	if persistGlobal {
		scope = "--global"
	}
	effort := ""
	if reasoning != "" {
		effort = " --reasoning " + reasoning
	}
	return fmt.Sprintf("%s --provider %s%s %s", model, providerSlug, effort, scope)
}

// renderSkillsHubBox renders Hermes's 3-stage SkillsHub FloatBox
// (category -> skill -> inspect/install actions) matching upstream skillsHub.tsx.
func renderSkillsHubBox(stage string, title string, items []string, selected int, detail string, width int, p palette) []string {
	boxW := min(max(width-6, 40), 90)
	if boxW > width {
		boxW = width
	}
	innerW := max(boxW-6, 12)
	lines := []string{fgBold(p.primary, title), ""}
	if stage == "actions" {
		if detail != "" {
			for _, dl := range wrapPlainWords(detail, innerW) {
				lines = append(lines, fg(p.text, dl))
			}
			lines = append(lines, "")
		}
		lines = append(lines, fg(p.muted, "i inspect · x install · Enter/Esc back"))
	} else {
		if len(items) == 0 {
			lines = append(lines, fg(p.muted, "No skills available."))
		} else {
			vis := 12
			start := 0
			if selected >= vis {
				start = selected - vis + 1
			}
			end := min(len(items), start+vis)
			for i := start; i < end; i++ {
				row := truncatePlain(items[i], innerW-4)
				if i == selected {
					lines = append(lines, bgSeq(p.selectedBg)+fgBold(p.primary, " ▸ "+row)+strings.Repeat(" ", max(innerW-visibleWidth(" ▸ "+row), 0))+resetAll)
				} else {
					lines = append(lines, "   "+fg(p.text, row))
				}
			}
		}
		lines = append(lines, "", fg(p.muted, "↑/↓ move · Enter select · Esc back"))
	}
	return renderFloatBox(lines, boxW, p.primary)
}
