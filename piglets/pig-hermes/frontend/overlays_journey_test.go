package frontend

import (
	"encoding/json"
	"strings"
	"testing"
)

func journeyTestOverlayData() hermesJourneyOverlayData {
	mem := &hermesJourneyBucketNode{
		ID:        "memory:profile:0:abc123def456",
		Glyph:     "◆",
		Label:     "Profile fact",
		FullLabel: "Profile fact",
		Meta:      "profile memory · 2 Jan 2026",
		Body:      "Line one\nLine two",
		Style:     "memory",
	}
	skill := &hermesJourneyBucketNode{
		ID:        "agent-skill",
		Glyph:     "●",
		Label:     "agent-skill",
		FullLabel: "agent-skill",
		Meta:      "coding · 5 Jan 2026 · x2 · pinned",
		Style:     "skill",
	}
	return hermesJourneyOverlayData{
		Grid: [][]hermesJourneyRun{
			{
				{Text: "2 Jan ", Style: "label", Alpha: 0.8},
				{Text: "│ ", Style: "dim", Alpha: 0.55},
				{Text: "1", Style: "label", Alpha: 0.95},
				{Text: "━", Style: "skill", Alpha: 0.8, Hex: "#AABBCC"},
				{Text: "  1+1", Style: "skill", Alpha: 0.8},
			},
			{
				{Text: "5 Jan ", Style: "label", Alpha: 0.95},
				{Text: "│ ", Style: "dim", Alpha: 0.55},
				{Text: "2", Style: "label", Alpha: 0.95},
				{Text: "━", Style: "skill", Alpha: 0.95, Hex: "#AABBCC"},
				{Text: "  1  ◀ now", Style: "label", Alpha: 0.9},
			},
			{
				{Text: "  trajectory ", Style: "label", Alpha: 0.55},
				{Text: "·✦", Style: "skill", Alpha: 0.48},
			},
		},
		Legend: []hermesJourneyLegendItem{
			{Glyph: "●", Style: "skill", Label: "skills (1)"},
			{Glyph: "◆", Style: "memory", Label: "memories (1)"},
		},
		Categories: []hermesJourneyLegendItem{
			{Glyph: "●", Color: "#AABBCC", Label: "coding (1)"},
		},
		Axis:    hermesJourneyAxis{Start: "2 Jan 2026", End: "5 Jan 2026"},
		Summary: []string{"1 learned skills · 1 memories · 0 skill links", "busiest day 2 Jan · 1 learned"},
		Count:   2,
		Tree: []hermesJourneyTreeRow{
			{Kind: "slice", BucketLabel: "2 Jan", BucketColor: "#AABBCC", BucketCategory: "coding", BucketSkills: 1, BucketMemories: 1},
			{Kind: "node", BucketLabel: "2 Jan", Node: mem, Last: true},
			{Kind: "gap"},
			{Kind: "slice", BucketLabel: "5 Jan", BucketColor: "#AABBCC", BucketCategory: "coding", BucketSkills: 1},
			{Kind: "node", BucketLabel: "5 Jan", Node: skill, Last: true},
		},
		Cursor: 1,
		Mode:   "timeline",
	}
}

func encodeJourneyOverlay(t *testing.T, d hermesJourneyOverlayData) []string {
	t.Helper()
	raw, err := json.Marshal(hermesOverlayEnvelope{Kind: "journey", Data: mustRawJSON(d)})
	if err != nil {
		t.Fatalf("marshal journey overlay: %v", err)
	}
	return []string{hermesOverlayPrefix + string(raw)}
}

func TestHermesJourneyOverlayTimelineItemAndEmptyLayouts(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	p := defaultPalette()

	d := journeyTestOverlayData()
	got, ok := tryRenderHermesOverlay(encodeJourneyOverlay(t, d), 100, 40, p)
	if !ok {
		t.Fatal("expected journey overlay to be detected")
	}
	if len(got) != 40 {
		t.Fatalf("fullscreen journey overlay must fill %d rows, got %d", 40, len(got))
	}
	if stripANSI(got[0]) != "" || stripANSI(got[len(got)-1]) != "" {
		t.Fatalf("expected blank top/bottom padding rows, got top=%q bottom=%q", stripANSI(got[0]), stripANSI(got[len(got)-1]))
	}
	plain := stripANSI(strings.Join(got, "\n"))
	for _, want := range []string{
		"✦ Journey", "learned skills & memories over time",
		"● skills (1)", "◆ memories (1)", "coding (1)",
		"2 Jan ", "◀ now",
		"2 Jan 2026", "5 Jan 2026",
		"Profile fact", "agent-skill",
		"1 learned skills · 1 memories · 0 skill links · busiest day 2 Jan · 1 learned",
		"↑↓/jk move · Enter/→ open · e edit · d delete · g/G top/bottom · q close",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("journey timeline missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "__HERMES_") {
		t.Fatalf("raw overlay marker leaked:\n%s", plain)
	}

	// Active node row carries the selection chip background.
	activeRow := stripANSI(got[0])
	_ = activeRow
	foundChip := false
	for _, line := range got {
		if strings.Contains(line, "48;2;51;51;85") && strings.Contains(stripANSI(line), "Profile fact") {
			foundChip = true
			break
		}
	}
	if !foundChip {
		t.Fatalf("expected active journey row with selection chip background:\n%v", got)
	}

	// Pending delete confirmation replaces the summary line with the label prompt.
	confirm := d
	confirm.ConfirmDelete = true
	confirmPlain := stripANSI(strings.Join(renderHermesJourneyOverlay(confirm, 100, 40, p), "\n"))
	if !strings.Contains(confirmPlain, "delete Profile fact? y/N") {
		t.Fatalf("expected delete confirmation prompt:\n%s", confirmPlain)
	}
	if strings.Contains(confirmPlain, "busiest day") {
		t.Fatalf("summary must be hidden while confirm is pending:\n%s", confirmPlain)
	}

	// Item mode shows the memory body scrolled inside the pane.
	item := d
	item.Mode = "item"
	item.Item = d.Tree[1].Node
	item.ItemBucket = "2 Jan"
	itemPlain := stripANSI(strings.Join(renderHermesJourneyOverlay(item, 100, 40, p), "\n"))
	for _, want := range []string{
		"◆ Profile fact",
		"2 Jan · profile memory · 2 Jan 2026",
		"Line one", "Line two",
		"↑↓/jk scroll · PgUp/PgDn page · e edit · d delete · Esc/← back · q close",
	} {
		if !strings.Contains(itemPlain, want) {
			t.Fatalf("journey item view missing %q:\n%s", want, itemPlain)
		}
	}

	// Empty journey renders upstream's empty-state message.
	emptyPlain := stripANSI(strings.Join(renderHermesJourneyOverlay(hermesJourneyOverlayData{Count: 0}, 100, 40, p), "\n"))
	if !strings.Contains(emptyPlain, "✦ Journey") ||
		!strings.Contains(emptyPlain, "No learning yet — your learned skills and memories will start mapping out here as you use Hermes.") ||
		!strings.Contains(emptyPlain, "Esc/q close") {
		t.Fatalf("unexpected empty journey view:\n%s", emptyPlain)
	}
}
