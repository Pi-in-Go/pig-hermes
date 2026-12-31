package surface

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Port of upstream agent/learning_graph_render.py: terminal renderer for the
// learning timeline (learned skills + memories) — date-row timeline bar chart
// with skill/memory bars colored by dominant category, numbered markers, a
// cumulative trajectory sparkline, plus per-slice bucket metadata the TUI walks
// as a tree, legend/summary/axis trimmings.

const (
	journeyLeadInConst = 0.06
	journeyAgeOld      = 0.42
	journeyAgeMid      = 0.74
	journeyAgeNew      = 0.95
	journeyAgeMidPt    = 0.52
	journeyLabelKeys   = "123456789abc"
)

type journeyRun struct {
	Text  string  `json:"text"`
	Style string  `json:"style"` // bg|skill|memory|label|dim
	Alpha float64 `json:"alpha"`
	Hex   string  `json:"hex,omitempty"`
}

type journeyLegendItem struct {
	Glyph string `json:"glyph"`
	Style string `json:"style,omitempty"`
	Color string `json:"color,omitempty"`
	Label string `json:"label"`
}

type journeyBucketNode struct {
	ID        string `json:"id"`
	Glyph     string `json:"glyph"`
	Label     string `json:"label"`
	FullLabel string `json:"full_label,omitempty"`
	Meta      string `json:"meta"`
	Body      string `json:"body,omitempty"`
	Style     string `json:"style"`
}

type journeyBucketRow struct {
	Index    int                 `json:"index"`
	Label    string              `json:"label"`
	Date     string              `json:"date"`
	Skills   int                 `json:"skills"`
	Memories int                 `json:"memories"`
	Total    int                 `json:"total"`
	Category string              `json:"category,omitempty"`
	Color    string              `json:"color,omitempty"`
	Nodes    []journeyBucketNode `json:"nodes"`
}

type journeyAxis struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

type journeyTreeRow struct {
	Kind           string             `json:"kind"` // "gap" | "slice" | "node"
	BucketLabel    string             `json:"bucket_label,omitempty"`
	BucketColor    string             `json:"bucket_color,omitempty"`
	BucketCategory string             `json:"bucket_category,omitempty"`
	BucketSkills   int                `json:"bucket_skills,omitempty"`
	BucketMemories int                `json:"bucket_memories,omitempty"`
	Node           *journeyBucketNode `json:"node,omitempty"`
	Last           bool               `json:"last,omitempty"`
}

type journeyOverlayData struct {
	Grid          [][]journeyRun      `json:"grid,omitempty"`
	Legend        []journeyLegendItem `json:"legend,omitempty"`
	Categories    []journeyLegendItem `json:"categories,omitempty"`
	Axis          journeyAxis         `json:"axis"`
	Summary       []string            `json:"summary,omitempty"`
	Count         int                 `json:"count"`
	Tree          []journeyTreeRow    `json:"tree,omitempty"`
	Cursor        int                 `json:"cursor"`
	Mode          string              `json:"mode,omitempty"`
	Item          *journeyBucketNode  `json:"item,omitempty"`
	ItemBucket    string              `json:"item_bucket,omitempty"`
	ItemScroll    int                 `json:"item_scroll,omitempty"`
	ConfirmDelete bool                `json:"confirm_delete,omitempty"`
	Notice        string              `json:"notice,omitempty"`
	Err           string              `json:"err,omitempty"`
}

type journeyChartBucket struct {
	label string
	nodes []*learningGraphNode
	rec   float64
	ts    float64
}

func (b *journeyChartBucket) memories() int {
	n := 0
	for _, node := range b.nodes {
		if node.Kind == "memory" {
			n++
		}
	}
	return n
}

func (b *journeyChartBucket) skills() int { return len(b.nodes) - b.memories() }

func (b *journeyChartBucket) category() string {
	counts := map[string]int{}
	order := []string{}
	for _, n := range b.nodes {
		if n.Kind == "memory" {
			continue
		}
		cat := n.Category
		if cat == "" {
			cat = "skill"
		}
		if _, ok := counts[cat]; !ok {
			order = append(order, cat)
		}
		counts[cat]++
	}
	if len(order) == 0 {
		return ""
	}
	best := order[0]
	for _, cat := range order[1:] {
		if counts[cat] > counts[best] {
			best = cat
		}
	}
	return best
}

type journeyRecency struct {
	rec   map[string]float64
	timed bool
	minTs *float64
	maxTs *float64
}

func journeyNodeTS(n *learningGraphNode) (float64, bool) {
	if n == nil || n.Timestamp == nil {
		return 0, false
	}
	return float64(*n.Timestamp), true
}

func journeyClamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func journeyLerp(a, b, t float64) float64 { return a + (b-a)*t }

func journeySmoothstep(p float64) float64 {
	p = journeyClamp(p, 0, 1)
	return p * p * (3 - 2*p)
}

func journeyLeadIn(ratio float64) float64 {
	return journeyLeadInConst + (1-journeyLeadInConst)*ratio
}

func journeyRecencyInk(rec float64) float64 {
	t := journeyClamp(rec, 0, 1)
	if t <= journeyAgeMidPt {
		return journeyLerp(journeyAgeOld, journeyAgeMid, journeySmoothstep(t/journeyAgeMidPt))
	}
	return journeyLerp(journeyAgeMid, journeyAgeNew, journeySmoothstep((t-journeyAgeMidPt)/(1-journeyAgeMidPt)))
}

func journeyFormatDate(ts *float64) string {
	if ts == nil || *ts == 0 {
		return "unknown"
	}
	dt := time.Unix(int64(*ts), 0).UTC()
	return fmt.Sprintf("%d %s", dt.Day(), dt.Format("Jan 2006"))
}

func computeJourneyRecency(nodes []*learningGraphNode) journeyRecency {
	var known []float64
	for _, n := range nodes {
		if ts, ok := journeyNodeTS(n); ok {
			known = append(known, ts)
		}
	}
	var minTs, maxTs *float64
	if len(known) > 0 {
		lo, hi := known[0], known[0]
		for _, t := range known[1:] {
			if t < lo {
				lo = t
			}
			if t > hi {
				hi = t
			}
		}
		minTs, maxTs = &lo, &hi
	}
	timed := minTs != nil && maxTs != nil && *maxTs > *minTs
	ordered := append([]*learningGraphNode(nil), nodes...)
	sort.SliceStable(ordered, func(i, j int) bool {
		ti, oki := journeyNodeTS(ordered[i])
		tj, okj := journeyNodeTS(ordered[j])
		if !oki {
			ti = math.Inf(1)
		}
		if !okj {
			tj = math.Inf(1)
		}
		if ti != tj {
			return ti < tj
		}
		return ordered[i].ID < ordered[j].ID
	})
	last := len(ordered) - 1
	if last < 1 {
		last = 1
	}
	ordRatio := map[string]float64{}
	for i, n := range ordered {
		if len(ordered) > 1 {
			ordRatio[n.ID] = float64(i) / float64(last)
		} else {
			ordRatio[n.ID] = 0
		}
	}
	span := 0.0
	if minTs != nil && maxTs != nil && *maxTs > *minTs {
		span = *maxTs - *minTs
	}
	rec := map[string]float64{}
	for _, n := range nodes {
		ts, ok := journeyNodeTS(n)
		ratio := ordRatio[n.ID]
		if span != 0 && minTs != nil && ok {
			ratio = journeyClamp((ts-*minTs)/span, 0, 1)
		}
		rec[n.ID] = journeyLeadIn(ratio)
	}
	return journeyRecency{rec: rec, timed: timed, minTs: minTs, maxTs: maxTs}
}

func journeyDateAt(rec journeyRecency, reveal float64) *float64 {
	if !rec.timed || rec.minTs == nil || rec.maxTs == nil {
		return nil
	}
	v := math.RoundToEven(*rec.minTs + journeyClamp(reveal, 0, 1)*(*rec.maxTs-*rec.minTs))
	return &v
}

func journeyHexToRGB(s string) (int, int, int) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) < 6 {
		return 255, 215, 0
	}
	var r, g, b int
	if _, err := fmt.Sscanf(s[:6], "%02x%02x%02x", &r, &g, &b); err != nil {
		return 255, 215, 0
	}
	return r, g, b
}

func journeyRGBToHex(r, g, b float64) string {
	clampByte := func(v float64) int {
		v = journeyClamp(v, 0, 255)
		return int(math.RoundToEven(v))
	}
	return fmt.Sprintf("#%02X%02X%02X", clampByte(r), clampByte(g), clampByte(b))
}

func journeyRGBToHSL(r, g, b int) (float64, float64, float64) {
	rf, gf, bf := float64(r)/255, float64(g)/255, float64(b)/255
	mx, mn := math.Max(rf, math.Max(gf, bf)), math.Min(rf, math.Min(gf, bf))
	light := (mx + mn) / 2
	d := mx - mn
	if d == 0 {
		return 0, 0, light
	}
	var s float64
	if light > 0.5 {
		s = d / (2 - mx - mn)
	} else {
		s = d / (mx + mn)
	}
	var h float64
	switch mx {
	case rf:
		h = (gf - bf) / d
		if gf < bf {
			h += 6
		}
	case gf:
		h = (bf-rf)/d + 2
	default:
		h = (rf-gf)/d + 4
	}
	return h * 60, s, light
}

func journeyHSLToRGB(h, s, l float64) (int, int, int) {
	hue := math.Mod(h, 360)
	if hue < 0 {
		hue += 360
	}
	c := (1 - math.Abs(2*l-1)) * s
	x := c * (1 - math.Abs(math.Mod(hue/60, 2)-1))
	m := l - c/2
	var r, g, b float64
	switch int(hue / 60) {
	case 0:
		r, g, b = c, x, 0
	case 1:
		r, g, b = x, c, 0
	case 2:
		r, g, b = 0, c, x
	case 3:
		r, g, b = 0, x, c
	case 4:
		r, g, b = x, 0, c
	default:
		r, g, b = c, 0, x
	}
	return int(math.RoundToEven((r + m) * 255)), int(math.RoundToEven((g + m) * 255)), int(math.RoundToEven((b + m) * 255))
}

func journeyNodeIsMemory(n *learningGraphNode) bool { return n != nil && n.Kind == "memory" }

func journeyNodeRawLabel(n *learningGraphNode) string {
	label := ""
	if n != nil {
		label = strings.TrimSpace(n.Label)
		if label == "" {
			label = strings.TrimSpace(n.ID)
		}
	}
	if label == "" {
		return "unknown"
	}
	return label
}

func journeyTruncateLabel(text string) string {
	if utf8.RuneCountInString(text) <= 26 {
		return text
	}
	r := []rune(text)
	return strings.TrimRightFunc(string(r[:23]), unicode.IsSpace) + "…"
}

func journeyNodeCard(n *learningGraphNode) journeyBucketNode {
	mem := journeyNodeIsMemory(n)
	text := journeyNodeRawLabel(n)
	var ts *float64
	if v, ok := journeyNodeTS(n); ok {
		ts = &v
	}
	date := journeyFormatDate(ts)
	meta := ""
	if mem {
		src := "memory"
		if n.MemorySource == "profile" {
			src = "profile memory"
		}
		meta = src + " · " + date
	} else {
		cat := n.Category
		if cat == "" {
			cat = "skill"
		}
		parts := []string{cat, date}
		if n.UseCount > 0 {
			parts = append(parts, fmt.Sprintf("x%d", n.UseCount))
		}
		if n.Pinned {
			parts = append(parts, "pinned")
		}
		meta = strings.Join(parts, " · ")
	}
	card := journeyBucketNode{
		ID:        n.ID,
		Label:     journeyTruncateLabel(text),
		FullLabel: text,
		Meta:      meta,
		Style:     "skill",
	}
	if mem {
		card.Glyph = "◆"
		card.Style = "memory"
	} else {
		card.Glyph = "●"
	}
	if mem {
		card.Body = n.Body
	}
	return card
}

func journeyNodeScore(n *learningGraphNode, rec float64) float64 {
	if journeyNodeIsMemory(n) {
		return 3.5 + rec
	}
	score := rec*2 + math.Sqrt(math.Max(0, float64(n.UseCount)))
	if n.Pinned {
		score += 2
	}
	return score
}

func journeyCategoryCounts(graph learningGraph) [][2]any {
	var out [][2]any
	for _, c := range graph.Clusters {
		if c.Category != "" && c.Category != "memory" {
			out = append(out, [2]any{c.Category, c.Count})
		}
	}
	if len(out) > 0 {
		return out
	}
	counts := map[string]int{}
	order := []string{}
	for _, n := range graph.Nodes {
		if n.Kind == "memory" {
			continue
		}
		cat := n.Category
		if cat == "" {
			cat = "skill"
		}
		if _, ok := counts[cat]; !ok {
			order = append(order, cat)
		}
		counts[cat]++
	}
	sort.SliceStable(order, func(i, j int) bool {
		if counts[order[i]] != counts[order[j]] {
			return counts[order[i]] > counts[order[j]]
		}
		return order[i] < order[j]
	})
	for _, cat := range order {
		out = append(out, [2]any{cat, counts[cat]})
	}
	return out
}

func journeyCategoryColorMap(graph learningGraph) map[string]string {
	cmap := map[string]string{}
	for i, pair := range journeyCategoryCounts(graph) {
		cat, _ := pair[0].(string)
		r, g, b := journeyHSLToRGB(math.Mod(float64(i)*137.508, 360), 0.55, 0.62)
		cmap[cat] = journeyRGBToHex(float64(r), float64(g), float64(b))
	}
	return cmap
}

func journeyCategoryLegend(graph learningGraph) []journeyLegendItem {
	cmap := journeyCategoryColorMap(graph)
	counts := journeyCategoryCounts(graph)
	const limit = 4
	var out []journeyLegendItem
	for i, pair := range counts {
		if i >= limit {
			break
		}
		cat, _ := pair[0].(string)
		count, _ := pair[1].(int)
		out = append(out, journeyLegendItem{
			Glyph: "●",
			Color: cmap[cat],
			Label: fmt.Sprintf("%s (%d)", cat, count),
		})
	}
	if len(counts) > limit {
		out = append(out, journeyLegendItem{Glyph: "·", Label: fmt.Sprintf("+%d", len(counts)-limit)})
	}
	return out
}

func journeyBuildLegend(graph learningGraph) []journeyLegendItem {
	memories := 0
	for _, n := range graph.Nodes {
		if n.Kind == "memory" {
			memories++
		}
	}
	return []journeyLegendItem{
		{Glyph: "●", Style: "skill", Label: fmt.Sprintf("skills (%d)", len(graph.Nodes)-memories)},
		{Glyph: "◆", Style: "memory", Label: fmt.Sprintf("memories (%d)", memories)},
	}
}

func journeyAxisLabels(graph learningGraph) journeyAxis {
	rec := computeJourneyRecency(graphNodePointers(graph))
	if rec.timed {
		return journeyAxis{Start: journeyFormatDate(rec.minTs), End: journeyFormatDate(rec.maxTs)}
	}
	return journeyAxis{Start: "oldest", End: "now"}
}

func journeyPeriod(ts float64, granularity string) (string, string) {
	dt := time.Unix(int64(ts), 0).UTC()
	switch granularity {
	case "day":
		return fmt.Sprintf("%d-%02d-%02d", dt.Year(), int(dt.Month()), dt.Day()), fmt.Sprintf("%d %s", dt.Day(), dt.Format("Jan"))
	case "month":
		return fmt.Sprintf("%d-%02d", dt.Year(), int(dt.Month())), dt.Format("Jan 2006")
	default:
		return fmt.Sprintf("%d", dt.Year()), dt.Format("2006")
	}
}

func journeyFillEvenBins(buckets []*journeyChartBucket, nodes []*learningGraphNode, rec map[string]float64) {
	if len(buckets) == 0 {
		return
	}
	for _, n := range nodes {
		r := rec[n.ID]
		idx := int(journeyClamp(math.Floor(r*float64(len(buckets))), 0, float64(len(buckets)-1)))
		buckets[idx].nodes = append(buckets[idx].nodes, n)
	}
}

func journeyBuildChartBuckets(nodes []*learningGraphNode, rec journeyRecency, maxRows int) []*journeyChartBucket {
	if len(nodes) == 0 {
		return nil
	}
	if !rec.timed {
		count := len(nodes)
		if maxRows < count {
			count = maxRows
		}
		buckets := make([]*journeyChartBucket, 0, count)
		for i := 0; i < count; i++ {
			buckets = append(buckets, &journeyChartBucket{label: fmt.Sprintf("#%d", i+1), ts: float64(i)})
		}
		sorted := append([]*learningGraphNode(nil), nodes...)
		sort.SliceStable(sorted, func(i, j int) bool { return rec.rec[sorted[i].ID] < rec.rec[sorted[j].ID] })
		journeyFillEvenBins(buckets, sorted, rec.rec)
		return buckets
	}

	var chosen []*journeyChartBucket
	for _, granularity := range []string{"day", "month", "year"} {
		groups := map[string]*journeyChartBucket{}
		var keys []string
		for _, n := range nodes {
			ts, ok := journeyNodeTS(n)
			if !ok {
				continue
			}
			key, label := journeyPeriod(ts, granularity)
			b, exists := groups[key]
			if !exists {
				b = &journeyChartBucket{label: label, ts: ts}
				groups[key] = b
				keys = append(keys, key)
			}
			b.nodes = append(b.nodes, n)
		}
		if len(groups) <= maxRows || (granularity == "day" && len(groups) <= 32) {
			sort.Strings(keys)
			chosen = make([]*journeyChartBucket, 0, len(keys))
			for _, key := range keys {
				chosen = append(chosen, groups[key])
			}
			break
		}
	}
	minTs, maxTs := rec.minTs, rec.maxTs
	if chosen == nil {
		nBins := maxRows
		if nBins < 1 {
			nBins = 1
		}
		chosen = make([]*journeyChartBucket, 0, nBins)
		for i := 0; i < nBins; i++ {
			var ts float64
			if minTs != nil && maxTs != nil {
				denom := float64(nBins - 1)
				if denom < 1 {
					denom = 1
				}
				ts = *minTs + (float64(i)/denom)*(*maxTs-*minTs)
			} else {
				ts = float64(i)
			}
			t := ts
			chosen = append(chosen, &journeyChartBucket{label: journeyFormatDate(&t), ts: ts})
		}
		journeyFillEvenBins(chosen, nodes, rec.rec)
	}
	span := 0.0
	if minTs != nil && maxTs != nil && *maxTs > *minTs {
		span = *maxTs - *minTs
	}
	for _, b := range chosen {
		if span != 0 && minTs != nil {
			b.rec = journeyLeadIn((b.ts - *minTs) / span)
		} else {
			b.rec = 1.0
		}
	}
	return chosen
}

func journeyBucketRows(buckets []*journeyChartBucket, graph learningGraph) []journeyBucketRow {
	cmap := journeyCategoryColorMap(graph)
	rows := make([]journeyBucketRow, 0, len(buckets))
	for idx, b := range buckets {
		cat := b.category()
		color := ""
		if cat != "" {
			color = cmap[cat]
		}
		nodes := append([]*learningGraphNode(nil), b.nodes...)
		sort.SliceStable(nodes, func(i, j int) bool {
			ti, oki := journeyNodeTS(nodes[i])
			if !oki || ti == 0 {
				ti = b.ts
			}
			tj, okj := journeyNodeTS(nodes[j])
			if !okj || tj == 0 {
				tj = b.ts
			}
			return ti < tj
		})
		row := journeyBucketRow{
			Index:    idx,
			Label:    b.label,
			Date:     journeyFormatDate(&b.ts),
			Skills:   b.skills(),
			Memories: b.memories(),
			Total:    len(b.nodes),
			Category: cat,
			Color:    color,
		}
		for _, n := range nodes {
			card := journeyNodeCard(n)
			row.Nodes = append(row.Nodes, card)
		}
		rows = append(rows, row)
	}
	return rows
}

func journeyTrajectoryRow(buckets []*journeyChartBucket, width int, reveal float64) []journeyRun {
	if len(buckets) == 0 {
		return nil
	}
	if width < 1 {
		width = 1
	}
	total := 0
	for _, b := range buckets {
		total += len(b.nodes)
	}
	if total == 0 {
		total = 1
	}
	cells := make([]string, width)
	for i := range cells {
		cells[i] = " "
	}
	visible := int(journeyClamp(math.Ceil(reveal*float64(len(buckets))), 0, float64(len(buckets))))
	acc, last := 0, 0
	for _, b := range buckets[:visible] {
		acc += len(b.nodes)
		p := int(math.RoundToEven((float64(acc) / float64(total)) * float64(width-1)))
		lo, hi := last, p
		if lo > hi {
			lo, hi = hi, lo
		}
		for x := lo; x <= hi; x++ {
			if x >= 0 && x < width && cells[x] == " " {
				cells[x] = "·"
			}
		}
		if p >= 0 && p < width {
			cells[p] = "✦"
		}
		last = p
	}
	return []journeyRun{
		{Text: "trajectory ", Style: "label", Alpha: 0.55},
		{Text: strings.Join(cells, ""), Style: "skill", Alpha: 0.48},
	}
}

func journeyBarLengths(b *journeyChartBucket, maxTotal, barW int) (int, int, int) {
	total := len(b.nodes)
	barLen := 0
	if total > 0 {
		barLen = int(math.Max(1, math.RoundToEven((float64(total)/float64(maxTotal))*float64(barW))))
	}
	skillLen := 0
	if b.skills() > 0 {
		skillLen = int(math.Max(1, math.RoundToEven((float64(b.skills())/float64(total))*float64(barLen))))
	}
	if b.memories() > 0 && skillLen == barLen && barLen > 1 {
		skillLen = barLen - 1
	}
	return barLen, skillLen, barLen - skillLen
}

func renderJourneyGraphFrame(graph learningGraph, cols, rows int, reveal float64) (grid [][]journeyRun, date string, visible int) {
	reveal = journeyClamp(reveal, 0, 1)
	if cols < 44 {
		cols = 44
	}
	if rows < 14 {
		rows = 14
	}
	nodes := graphNodePointers(graph)
	if len(nodes) == 0 {
		return [][]journeyRun{{{Text: "no learning yet — keep using Hermes and it maps out here", Style: "dim", Alpha: 0.7}}}, "", 0
	}
	rec := computeJourneyRecency(nodes)
	cmap := journeyCategoryColorMap(graph)
	maxChartRows := rows - 3
	if maxChartRows < 4 {
		maxChartRows = 4
	}
	buckets := journeyBuildChartBuckets(nodes, rec, maxChartRows)
	visibleBuckets := int(journeyClamp(math.Ceil(reveal*float64(len(buckets))), 0, float64(len(buckets))))
	maxTotal := 1
	for _, b := range buckets {
		if len(b.nodes) > maxTotal {
			maxTotal = len(b.nodes)
		}
	}
	if maxTotal == 0 {
		maxTotal = 1
	}
	labelW := 0
	for _, b := range buckets {
		if n := utf8.RuneCountInString(b.label); n > labelW {
			labelW = n
		}
	}
	if labelW > 9 {
		labelW = 9
	}
	barW := cols - labelW - 16
	if barW < 14 {
		barW = 14
	}
	labelCount := 0
	for i, bucket := range buckets {
		if i >= visibleBuckets {
			break
		}
		visible += len(bucket.nodes)
		ink := journeyRecencyInk(bucket.rec)
		cat := bucket.category()
		catHex := ""
		if cat != "" {
			catHex = cmap[cat]
		}
		barLen, skillLen, memoryLen := journeyBarLengths(bucket, maxTotal, barW)
		row := []journeyRun{
			{Text: fmt.Sprintf("%*s ", labelW, bucket.label), Style: "label", Alpha: ink},
			{Text: "│ ", Style: "dim", Alpha: 0.55},
		}
		if len(bucket.nodes) > 0 && labelCount < 6 {
			marker := string(journeyLabelKeys[labelCount])
			labelCount++
			row = append(row, journeyRun{Text: marker, Style: "label", Alpha: 0.95})
		} else if len(bucket.nodes) > 0 {
			glyph, style, hex := "◆", "memory", ""
			if bucket.skills() > 0 {
				glyph, style, hex = "✦", "skill", catHex
			}
			row = append(row, journeyRun{Text: glyph, Style: style, Alpha: ink, Hex: hex})
		}
		if skillLen > 0 {
			row = append(row, journeyRun{Text: strings.Repeat("━", skillLen), Style: "skill", Alpha: ink, Hex: catHex})
		}
		if memoryLen > 0 {
			text := "◆"
			if memoryLen > 1 {
				text = "◆" + strings.Repeat("━", memoryLen-2) + "◆"
			}
			row = append(row, journeyRun{Text: text, Style: "memory", Alpha: math.Max(0.65, ink)})
		}
		if barLen < barW {
			row = append(row, journeyRun{Text: strings.Repeat(" ", barW-barLen), Style: "bg", Alpha: 1.0})
		}
		row = append(row,
			journeyRun{Text: "  ", Style: "bg", Alpha: 1.0},
			journeyRun{Text: fmt.Sprintf("%d", bucket.skills()), Style: "skill", Alpha: math.Max(0.72, ink)},
		)
		if bucket.memories() > 0 {
			row = append(row,
				journeyRun{Text: "+", Style: "dim", Alpha: 0.6},
				journeyRun{Text: fmt.Sprintf("%d", bucket.memories()), Style: "memory", Alpha: math.Max(0.72, ink)},
			)
		}
		if i == visibleBuckets-1 {
			row = append(row, journeyRun{Text: "  ◀ now", Style: "label", Alpha: 0.9})
		} else if len(bucket.nodes) == maxTotal && maxTotal > 1 {
			row = append(row, journeyRun{Text: "  ☄ peak", Style: "label", Alpha: 0.75})
		}
		grid = append(grid, row)
	}
	for i := visibleBuckets; i < len(buckets); i++ {
		grid = append(grid, []journeyRun{})
	}
	traj := []journeyRun{{Text: strings.Repeat(" ", labelW+2), Style: "bg", Alpha: 1.0}}
	traj = append(traj, journeyTrajectoryRow(buckets, maxInt(12, cols-labelW-13), reveal)...)
	grid = append(grid, traj)
	return grid, journeyFormatDate(journeyDateAt(rec, reveal)), visible
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func journeyPeakDay(graph learningGraph) string {
	counts := map[string]int{}
	labels := map[string]string{}
	order := []string{}
	for _, n := range graph.Nodes {
		ts, ok := journeyNodeTS(&n)
		if !ok {
			continue
		}
		key, label := journeyPeriod(ts, "day")
		if _, exists := counts[key]; !exists {
			order = append(order, key)
		}
		counts[key]++
		labels[key] = label
	}
	if len(order) == 0 {
		return ""
	}
	best := order[0]
	for _, key := range order[1:] {
		if counts[key] > counts[best] {
			best = key
		}
	}
	return fmt.Sprintf("busiest day %s · %d learned", labels[best], counts[best])
}

func journeyBuildSummary(graph learningGraph) []string {
	stats := graph.Stats
	learned := stats.LearnedSkills
	if learned == 0 {
		learned = stats.Nodes
	}
	first := fmt.Sprintf("%d learned skills · %d memories · %d skill links", learned, stats.MemoryNodes, stats.RelatedEdges)
	lines := []string{first}
	var extra []string
	if stats.MemorySkillEdges > 0 {
		extra = append(extra, fmt.Sprintf("%d memory↔skill links", stats.MemorySkillEdges))
	}
	if peak := journeyPeakDay(graph); peak != "" {
		extra = append(extra, peak)
	}
	if len(extra) > 0 {
		lines = append(lines, strings.Join(extra, " · "))
	}
	return lines
}

func journeyGraphNodePointers(graph learningGraph) []*learningGraphNode {
	return graphNodePointers(graph)
}

func graphNodePointers(graph learningGraph) []*learningGraphNode {
	// Graph nodes are copied from a value slice; return stable pointers in callers
	// by indexing a shared copy is not possible, so this helper is unused for
	// mutation; callers use it only for read-only rendering where labels/ids stay
	// identical. To keep pointer identity for rec map keys (ID strings), copies
	// are fine.
	out := make([]*learningGraphNode, 0, len(graph.Nodes))
	for i := range graph.Nodes {
		out = append(out, &graph.Nodes[i])
	}
	return out
}

type journeyRendered struct {
	Grid       [][]journeyRun
	Legend     []journeyLegendItem
	Categories []journeyLegendItem
	Axis       journeyAxis
	Summary    []string
	Buckets    []journeyBucketRow
	Count      int
}

func renderJourneyFrames(graph learningGraph, cols, rows int) journeyRendered {
	if cols < 20 {
		cols = 20
	}
	if rows < 10 {
		rows = 10
	}
	nodes := journeyGraphNodePointers(graph)
	rec := computeJourneyRecency(nodes)
	maxRows := rows - 3
	if maxRows < 4 {
		maxRows = 4
	}
	buckets := journeyBuildChartBuckets(nodes, rec, maxRows)
	grid, _, _ := renderJourneyGraphFrame(graph, cols, rows, 1.0)
	return journeyRendered{
		Grid:       grid,
		Legend:     journeyBuildLegend(graph),
		Categories: journeyCategoryLegend(graph),
		Axis:       journeyAxisLabels(graph),
		Summary:    journeyBuildSummary(graph),
		Buckets:    journeyBucketRows(buckets, graph),
		Count:      len(graph.Nodes),
	}
}
