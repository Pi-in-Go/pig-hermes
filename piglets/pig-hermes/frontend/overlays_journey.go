package frontend

import (
	"fmt"
	"strings"
)

// Native full-screen renderer for the /journey learning timeline, ported from
// upstream ui-tui/src/components/journey.tsx.

type hermesJourneyRun struct {
	Text  string  `json:"text"`
	Style string  `json:"style"`
	Alpha float64 `json:"alpha"`
	Hex   string  `json:"hex,omitempty"`
}

type hermesJourneyLegendItem struct {
	Glyph string `json:"glyph"`
	Style string `json:"style,omitempty"`
	Color string `json:"color,omitempty"`
	Label string `json:"label"`
}

type hermesJourneyBucketNode struct {
	ID        string `json:"id"`
	Glyph     string `json:"glyph"`
	Label     string `json:"label"`
	FullLabel string `json:"full_label,omitempty"`
	Meta      string `json:"meta"`
	Body      string `json:"body,omitempty"`
	Style     string `json:"style"`
}

type hermesJourneyAxis struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

type hermesJourneyTreeRow struct {
	Kind           string                   `json:"kind"`
	BucketLabel    string                   `json:"bucket_label,omitempty"`
	BucketColor    string                   `json:"bucket_color,omitempty"`
	BucketCategory string                   `json:"bucket_category,omitempty"`
	BucketSkills   int                      `json:"bucket_skills,omitempty"`
	BucketMemories int                      `json:"bucket_memories,omitempty"`
	Node           *hermesJourneyBucketNode `json:"node,omitempty"`
	Last           bool                     `json:"last,omitempty"`
}

type hermesJourneyOverlayData struct {
	Grid          [][]hermesJourneyRun      `json:"grid,omitempty"`
	Legend        []hermesJourneyLegendItem `json:"legend,omitempty"`
	Categories    []hermesJourneyLegendItem `json:"categories,omitempty"`
	Axis          hermesJourneyAxis         `json:"axis"`
	Summary       []string                  `json:"summary,omitempty"`
	Count         int                       `json:"count"`
	Tree          []hermesJourneyTreeRow    `json:"tree,omitempty"`
	Cursor        int                       `json:"cursor"`
	Mode          string                    `json:"mode,omitempty"`
	Item          *hermesJourneyBucketNode  `json:"item,omitempty"`
	ItemBucket    string                    `json:"item_bucket,omitempty"`
	ItemScroll    int                       `json:"item_scroll,omitempty"`
	ConfirmDelete bool                      `json:"confirm_delete,omitempty"`
	Notice        string                    `json:"notice,omitempty"`
	Err           string                    `json:"err,omitempty"`
}

func journeyRowText(row []hermesJourneyRun) string {
	var b strings.Builder
	for _, r := range row {
		b.WriteString(r.Text)
	}
	return b.String()
}

func renderJourneyRuns(row []hermesJourneyRun, pal starmapPalette, p palette) string {
	var b strings.Builder
	for _, r := range row {
		if r.Text == "" {
			continue
		}
		if r.Style == "bg" {
			// Background padding cells are invisible against the canvas.
			b.WriteString(r.Text)
			continue
		}
		color := ""
		if r.Hex != "" {
			color = starmapFadeHex(pal, r.Hex, r.Alpha)
		} else if r.Style == "label" {
			// The label ink is shared with the chart runs; use theme gold like the
			// desktop so bar rows keep contrast against category hues.
			color = starmapFadeInk(pal, "label", r.Alpha)
		} else {
			color = starmapFadeInk(pal, r.Style, r.Alpha)
		}
		if color == "" {
			b.WriteString(r.Text)
			continue
		}
		b.WriteString(fg(color, r.Text))
	}
	return b.String()
}

func journeyLegendLine(items []hermesJourneyLegendItem, pal starmapPalette, p palette, gap string) string {
	parts := make([]string, 0, len(items))
	for _, it := range items {
		color := ""
		if it.Color != "" {
			color = starmapFadeHex(pal, it.Color, 1)
		} else if it.Style != "" {
			color = starmapFadeInk(pal, it.Style, 1)
		}
		if color == "" {
			color = p.muted
		}
		parts = append(parts, fg(color, it.Glyph+" ")+fg(p.muted, it.Label))
	}
	return strings.Join(parts, gap)
}

func journeySliceMeta(row hermesJourneyTreeRow) string {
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
	return meta
}

func renderJourneyTreeRowLine(row hermesJourneyTreeRow, active bool, innerW int, pal starmapPalette, p palette) string {
	if row.Kind == "gap" {
		return ""
	}
	if row.Kind == "slice" {
		meta := journeySliceMeta(row)
		plain := row.BucketLabel + meta
		if active {
			return renderChipLine(plain, innerW, true, p.muted, p)
		}
		labelColor := p.label
		if row.BucketColor != "" {
			labelColor = starmapFadeHex(pal, row.BucketColor, 0.85)
		}
		return fg(labelColor, row.BucketLabel) + fg(p.muted, meta)
	}
	node := row.Node
	if node == nil {
		return ""
	}
	rail := " ├─ "
	if row.Last {
		rail = " └─ "
	}
	label := node.FullLabel
	if label == "" {
		label = node.Label
	}
	text := node.Glyph + " " + label
	meta := "  " + node.Meta
	if node.Body != "" {
		meta += "  ›"
	}
	plain := rail + text + meta
	if active {
		return renderChipLine(plain, innerW, true, p.muted, p)
	}
	ink := starmapFadeInk(pal, node.Style, 1)
	if ink == "" {
		ink = p.text
	}
	return fg(p.muted, rail) + fg(ink, text) + fg(p.muted, meta)
}

func journeyCursorNode(d hermesJourneyOverlayData) *hermesJourneyBucketNode {
	if d.Cursor < 0 || d.Cursor >= len(d.Tree) {
		return nil
	}
	row := d.Tree[d.Cursor]
	if row.Kind != "node" {
		return nil
	}
	return row.Node
}

func renderHermesJourneyOverlay(d hermesJourneyOverlayData, termWidth, termRows int, p palette) []string {
	if termWidth < 20 {
		termWidth = 80
	}
	if termRows < 8 {
		termRows = 24
	}
	pal := deriveStarmapPalette(p.primary, p.text)
	out := make([]string, termRows)
	put := func(row int, line string) {
		if row >= 0 && row < termRows {
			out[row] = truncateANSI(line, termWidth)
		}
	}

	activeNode := journeyCursorNode(d)
	activeLabel := ""
	if activeNode != nil {
		activeLabel = activeNode.FullLabel
		if activeLabel == "" {
			activeLabel = activeNode.Label
		}
	}
	statusLine := ""
	if d.ConfirmDelete {
		statusLine = " " + fg(p.err, fmt.Sprintf("delete %s? y/N", activeLabel))
	} else if d.Notice != "" {
		statusLine = " " + fg(p.accent, d.Notice)
	}
	itemHint := "↑↓/jk scroll · PgUp/PgDn page · e edit · d delete · Esc/← back · q close"
	timelineHint := func() string {
		parts := []string{"↑↓/jk move"}
		if activeNode != nil && activeNode.Body != "" {
			parts = append(parts, "Enter/→ open")
		}
		if activeNode != nil {
			parts = append(parts, "e edit", "d delete")
		}
		parts = append(parts, "g/G top/bottom", "q close")
		return strings.Join(parts, " · ")
	}

	if d.Mode == "item" && d.Item != nil {
		node := d.Item
		label := node.FullLabel
		if label == "" {
			label = node.Label
		}
		put(0, "")
		put(1, " "+fgBold(starmapFadeInk(pal, node.Style, 1), node.Glyph+" "+label))
		sub := strings.TrimSpace(d.ItemBucket)
		if sub != "" {
			sub += " · "
		}
		sub += node.Meta
		put(2, " "+fg(p.muted, sub))
		put(3, "")
		body := node.Body
		if strings.TrimSpace(body) == "" {
			body = "No additional detail recorded yet."
		}
		bodyLines := wrapMultilinePlain(body, termWidth-2)
		// Footer: optional status + hint + marginTop blank + bottom padding.
		footerExtra := 0
		if statusLine != "" {
			footerExtra = 1
		}
		footerStart := termRows - 3 - footerExtra
		bodyStart := 4
		bodyEnd := footerStart - 1 // marginTop blank above footer
		visibleRows := bodyEnd - bodyStart
		if visibleRows < 1 {
			visibleRows = 1
		}
		scroll := d.ItemScroll
		if scroll > len(bodyLines)-visibleRows {
			scroll = len(bodyLines) - visibleRows
		}
		if scroll < 0 {
			scroll = 0
		}
		for i := 0; i < visibleRows && scroll+i < len(bodyLines); i++ {
			put(bodyStart+i, " "+fg(p.text, bodyLines[scroll+i]))
		}
		if statusLine != "" {
			put(footerStart, statusLine)
		}
		put(termRows-2, " "+fg(p.muted, itemHint))
		put(termRows-1, "")
		return out
	}

	if d.Count == 0 {
		put(1, " "+fgBold(p.primary, "✦ Journey"))
		put(2, " "+fg(p.muted, "No learning yet — your learned skills and memories will start mapping out here as you use Hermes."))
		put(3, " "+fg(p.muted, "Esc/q close"))
		return out
	}

	cols := termWidth - 3
	if cols < 40 {
		cols = 40
	}
	rows := termRows - 2
	if rows < 16 {
		rows = 16
	}

	// Upstream Journey uses the last rendered frame, drops its trajectory row,
	// and crops the chart to MAX_CHART_ROWS (8).
	var chartGrid [][]hermesJourneyRun
	for _, row := range d.Grid {
		if strings.HasPrefix(strings.TrimLeft(journeyRowText(row), " "), "trajectory") {
			continue
		}
		chartGrid = append(chartGrid, row)
	}
	if len(chartGrid) > 8 {
		chartGrid = chartGrid[len(chartGrid)-8:]
	}
	listH := rows - len(chartGrid) - 10
	if len(d.Categories) > 0 {
		listH--
	}
	if listH < 3 {
		listH = 3
	}

	// Header: title + legend + category legend, then marginBottom blank.
	put(0, "")
	put(1, " "+fgBold(p.primary, "✦ Journey")+" "+fg(p.muted, "learned skills & memories over time"))
	put(2, " "+journeyLegendLine(d.Legend, pal, p, "   "))
	row := 3
	if len(d.Categories) > 0 {
		put(row, " "+journeyLegendLine(d.Categories, pal, p, "  "))
		row++
	}
	put(row, "")
	row++

	// Timeline chart + axis row, then marginBottom blank.
	for _, gridRow := range chartGrid {
		if len(gridRow) == 0 {
			put(row, "")
		} else {
			put(row, " "+renderJourneyRuns(gridRow, pal, p))
		}
		row++
	}
	axisGap := cols - 2 - visibleWidth(d.Axis.Start) - visibleWidth(d.Axis.End)
	if axisGap < 1 {
		axisGap = 1
	}
	put(row, " "+fg(p.muted, d.Axis.Start)+strings.Repeat(" ", axisGap)+fg(p.muted, d.Axis.End))
	row++
	put(row, "") // chart box marginBottom
	row++
	listStart := row

	// Footer at the bottom: marginTop blank, status/summary, main hint, bottom pad.
	summaryOrStatus := statusLine
	if summaryOrStatus == "" && len(d.Summary) > 0 {
		summaryOrStatus = " " + fg(p.muted, strings.Join(d.Summary, " · "))
	}
	footerExtra := 0
	if summaryOrStatus != "" {
		footerExtra = 1
	}
	footerStart := termRows - 3 - footerExtra
	listEnd := footerStart - 1 // blank marginTop above footer

	innerW := termWidth - 2
	if innerW < 10 {
		innerW = 10
	}
	start := 0
	if len(d.Tree) > listH {
		start = d.Cursor - listH/2
		maxStart := len(d.Tree) - listH
		if start > maxStart {
			start = maxStart
		}
		if start < 0 {
			start = 0
		}
	}
	for i := 0; i < listH; i++ {
		idx := start + i
		if idx >= len(d.Tree) {
			break
		}
		targetRow := listStart + i
		if targetRow >= listEnd {
			break
		}
		line := renderJourneyTreeRowLine(d.Tree[idx], idx == d.Cursor, innerW, pal, p)
		if line != "" {
			put(targetRow, " "+line)
		}
	}

	if summaryOrStatus != "" {
		put(footerStart, summaryOrStatus)
	}
	put(termRows-2, " "+fg(p.muted, timelineHint()))
	put(termRows-1, "")
	return out
}
