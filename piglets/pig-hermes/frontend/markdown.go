package frontend

import (
	"fmt"
	"math"
	"net/url"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	reMdFenceOpen        = regexp.MustCompile(`^\s*(` + "`{3,}|~{3,}" + `)(.*)$`)
	reMdFenceClose       = regexp.MustCompile(`^\s*(` + "`{3,}|~{3,}" + `)\s*$`)
	reMdHeading          = regexp.MustCompile(`^\s{0,3}(#{1,6})\s+(.*?)(?:\s+#+\s*)?$`)
	reMdSetext           = regexp.MustCompile(`^\s{0,3}(=+|-+)\s*$`)
	reMdFootnoteDef      = regexp.MustCompile(`^\[\^([^\]]+)\]:\s*(.*)$`)
	reMdFootnoteCont     = regexp.MustCompile(`^\s{2,}\S`)
	reMdDefItem          = regexp.MustCompile(`^\s*:\s+(.+)$`)
	reMdBullet           = regexp.MustCompile(`^(\s*)[-+*]\s+(.*)$`)
	reMdTask             = regexp.MustCompile(`^\[( |x|X)\]\s+(.*)$`)
	reMdNumbered         = regexp.MustCompile(`^(\s*)(\d+)[.)]\s+(.*)$`)
	reMdQuote            = regexp.MustCompile(`^\s*(?:>\s*)+`)
	reMdTableDivCell     = regexp.MustCompile(`^:?-{3,}:?$`)
	reMdTablePipeOnly    = regexp.MustCompile(`^[|\s:-]+$`)
	reMdMathBlockOpen    = regexp.MustCompile(`^\s*(\$\$|\\\[)(.*)$`)
	reMdMathCloseDollar  = regexp.MustCompile(`^(.*?)\$\$\s*$`)
	reMdMathCloseBracket = regexp.MustCompile(`^(.*?)\\\]\s*$`)
	reMdMediaLine        = regexp.MustCompile(`^\s*[` + "`" + `"']?MEDIA:\s*(\S+?)[` + "`" + `"']?\s*$`)
	reMdAudioDirective   = regexp.MustCompile(`^\s*\[\[audio_as_voice\]\]\s*$`)
	reMdDetailsTag       = regexp.MustCompile(`(?i)^</?details\b`)
	reMdSummaryTag       = regexp.MustCompile(`(?i)^<summary>(.*?)</summary>$`)
	reMdStandaloneHTML   = regexp.MustCompile(`^</?[^>]+>$`)
	reMdLocalMediaPath   = regexp.MustCompile(`^(?:/|[A-Za-z]:[\\/])`)
	reMdDomainURL        = regexp.MustCompile(`(?i)^(?:www\.)?[a-z0-9](?:[a-z0-9-]*\.)+[a-z]{2,}(?::\d+)?(?:[/?#][^\s]*)?$`)
	reMdAutolinkEmail    = regexp.MustCompile(`^[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$`)
	reMdTrailingURLPunct = regexp.MustCompile(`[),.;:!?]+$`)
)

// normalizeExternalUrl ports upstream ui-tui/src/lib/externalLink.ts:normalizeExternalUrl.
func normalizeExternalUrl(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || strings.HasPrefix(strings.ToLower(trimmed), "http://") || strings.HasPrefix(strings.ToLower(trimmed), "https://") {
		return trimmed
	}
	if reMdDomainURL.MatchString(trimmed) {
		return "https://" + trimmed
	}
	return trimmed
}

// parseSafeExternalURL validates http(s) URLs with non-empty hostnames,
// porting upstream ui-tui/src/lib/openExternalUrl.ts:parseSafeUrl.
func parseSafeExternalURL(raw string) (string, bool) {
	norm := normalizeExternalUrl(raw)
	if norm == "" {
		return "", false
	}
	u, err := url.Parse(norm)
	if err != nil {
		return "", false
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "http" && scheme != "https") || u.Hostname() == "" {
		return "", false
	}
	return u.String(), true
}

// openExternalURL opens a validated http(s) URL using the OS handler without a shell,
// porting upstream ui-tui/src/lib/openExternalUrl.ts:openExternalUrl.
func openExternalURL(raw string) bool {
	safe, ok := parseSafeExternalURL(raw)
	if !ok {
		return false
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", safe)
	case "windows":
		cmd = exec.Command("explorer.exe", safe)
	default:
		cmd = exec.Command("xdg-open", safe)
	}
	return cmd.Start() == nil
}

type mdBlockKind int

const (
	mdKindNone mdBlockKind = iota
	mdKindBlank
	mdKindCode
	mdKindHeading
	mdKindList
	mdKindParagraph
	mdKindQuote
	mdKindRule
	mdKindTable
)

// renderMarkdownLines renders Markdown source into word-wrapped, ANSI-styled
// terminal lines fitting within contentWidth cells, porting upstream
// ui-tui/src/components/markdown.tsx (blocks, inline spans, GFM tables with
// 3-tier proportional allocation + narrow vertical card fallback, math, media,
// HTML details/summary, footnotes, definition lists, task lists, nested quotes).
func renderMarkdownLines(src string, contentWidth int, p palette) []string {
	return renderMarkdownLinesOpts(src, contentWidth, p, false)
}

func renderMarkdownLinesOpts(src string, contentWidth int, p palette, compact bool) []string {
	if contentWidth < 12 {
		contentWidth = 12
	}
	trimmed := strings.TrimRight(src, "\n")
	if trimmed == "" {
		return nil
	}
	lines := strings.Split(ensureEmojiPresentation(trimmed), "\n")
	out := make([]string, 0, len(lines))

	prevKind := mdKindNone
	addGap := func() {
		if len(out) > 0 && prevKind != mdKindBlank {
			out = append(out, "")
			prevKind = mdKindBlank
		}
	}
	startBlock := func(kind mdBlockKind) {
		if prevKind != mdKindNone && prevKind != mdKindBlank && prevKind != kind {
			addGap()
		}
		prevKind = kind
	}

	i := 0
	for i < len(lines) {
		line := lines[i]
		trimmedLine := strings.TrimSpace(line)

		if trimmedLine == "" {
			if !compact {
				addGap()
			}
			i++
			continue
		}

		// [[audio_as_voice]] directive stripped silently.
		if reMdAudioDirective.MatchString(line) {
			i++
			continue
		}

		// MEDIA: <path|url> rendered as `▸ ` + clickable OSC-8 hyperlink.
		if m := reMdMediaLine.FindStringSubmatch(line); len(m) == 2 {
			startBlock(mdKindParagraph)
			media := m[1]
			target := media
			if reMdLocalMediaPath.MatchString(media) {
				target = "file://" + media
			}
			link := osc8Hyperlink(target, "\x1b[4m"+fg(p.accent, sanitizeControlChars(media))+"\x1b[24m")
			out = append(out, fg(p.muted, "▸ ")+link)
			i++
			continue
		}

		// Fenced code block (``` or ~~~, nested-length aware).
		if m := reMdFenceOpen.FindStringSubmatch(line); len(m) == 3 {
			fenceChar := m[1][0]
			fenceLen := len(m[1])
			lang := strings.ToLower(strings.TrimSpace(m[2]))
			var block []string
			for i++; i < len(lines); i++ {
				if cm := reMdFenceClose.FindStringSubmatch(lines[i]); len(cm) == 2 {
					if cm[1][0] == fenceChar && len(cm[1]) >= fenceLen {
						break
					}
				}
				block = append(block, lines[i])
			}
			if i < len(lines) {
				i++
			}

			// Recursive ```md / ```markdown block.
			if lang == "md" || lang == "markdown" {
				startBlock(mdKindParagraph)
				sub := renderMarkdownLinesOpts(strings.Join(block, "\n"), contentWidth, p, compact)
				out = append(out, sub...)
				continue
			}

			startBlock(mdKindCode)
			isDiff := lang == "diff"
			if lang != "" && !isDiff {
				out = append(out, "  "+fg(p.muted, "─ "+lang))
			}
			innerW := contentWidth - 2
			if innerW < 8 {
				innerW = 8
			}
			for _, l := range block {
				clean := sanitizePlain(l)
				chunks := hardWrapPlain(clean, innerW)
				for _, ch := range chunks {
					if isDiff {
						out = append(out, "  "+renderFencedDiffLine(ch, p))
					} else {
						out = append(out, "  "+highlightCodeLine(ch, lang, p)+resetAll)
					}
				}
			}
			continue
		}

		// Display math: $$...$$ or \[...\] (single-line or multi-line with unclosed fallback).
		if m := reMdMathBlockOpen.FindStringSubmatch(line); len(m) == 3 {
			opener := m[1]
			headRest := m[2]
			closeRe := reMdMathCloseBracket
			if opener == "$$" {
				closeRe = reMdMathCloseDollar
			}
			if sm := closeRe.FindStringSubmatch(headRest); len(sm) == 2 {
				inner := strings.TrimSpace(sm[1])
				startBlock(mdKindCode)
				if inner != "" {
					out = append(out, "  "+renderMathBoxed(texToUnicode(inner), p.accent))
				}
				i++
				continue
			}
			closeIdx := -1
			for j := i + 1; j < len(lines); j++ {
				if closeRe.MatchString(lines[j]) {
					closeIdx = j
					break
				}
			}
			if closeIdx < 0 {
				startBlock(mdKindParagraph)
				out = append(out, renderInlineParagraph(line, contentWidth, p, p.text)...)
				i++
				continue
			}
			var mathBlock []string
			if strings.TrimSpace(headRest) != "" {
				mathBlock = append(mathBlock, headRest)
			}
			for j := i + 1; j < closeIdx; j++ {
				mathBlock = append(mathBlock, lines[j])
			}
			if tm := closeRe.FindStringSubmatch(lines[closeIdx]); len(tm) == 2 {
				tail := strings.TrimRight(tm[1], " \t")
				if strings.TrimSpace(tail) != "" {
					mathBlock = append(mathBlock, tail)
				}
			}
			startBlock(mdKindCode)
			for _, ml := range mathBlock {
				out = append(out, "  "+renderMathBoxed(texToUnicode(ml), p.accent))
			}
			i = closeIdx + 1
			continue
		}

		// ATX Heading (#..###### with optional trailing #s).
		if m := reMdHeading.FindStringSubmatch(line); len(m) == 3 {
			startBlock(mdKindHeading)
			headingText := strings.TrimSpace(m[2])
			wrapped := wrapPlainWords(headingText, contentWidth)
			for _, w := range wrapped {
				out = append(out, "\x1b[1m"+fgSeq(p.accent)+styleInlineMarkdownWithBase(w, p, p.accent)+"\x1b[22;39m")
			}
			i++
			continue
		}

		// Setext Heading (line underlined by === or ---).
		if i+1 < len(lines) && reMdSetext.MatchString(lines[i+1]) {
			startBlock(mdKindHeading)
			wrapped := wrapPlainWords(trimmedLine, contentWidth)
			for _, w := range wrapped {
				out = append(out, "\x1b[1m"+fgSeq(p.accent)+styleInlineMarkdownWithBase(w, p, p.accent)+"\x1b[22;39m")
			}
			i += 2
			continue
		}

		// Horizontal rule (--- / *** / ___).
		if isHorizontalRule(trimmedLine) {
			startBlock(mdKindRule)
			ruleW := 36
			if contentWidth < ruleW {
				ruleW = contentWidth
			}
			out = append(out, fg(p.muted, strings.Repeat("─", ruleW)))
			i++
			continue
		}

		// Footnote definition: [^id]: text (+ indented continuation lines).
		if m := reMdFootnoteDef.FindStringSubmatch(line); len(m) == 3 {
			startBlock(mdKindList)
			prefix := fmt.Sprintf("[%s] ", m[1])
			avail := max(contentWidth-visibleWidth(prefix), 10)
			wrapped := wrapPlainWords(m[2], avail)
			for idx, w := range wrapped {
				if idx == 0 {
					out = append(out, fg(p.muted, prefix)+fg(p.muted, styleInlineMarkdownWithBase(w, p, p.muted)))
				} else {
					out = append(out, "  "+fg(p.muted, styleInlineMarkdownWithBase(w, p, p.muted)))
				}
			}
			i++
			for i < len(lines) && reMdFootnoteCont.MatchString(lines[i]) {
				cont := strings.TrimSpace(lines[i])
				for _, w := range wrapPlainWords(cont, max(contentWidth-2, 10)) {
					out = append(out, "  "+fg(p.muted, styleInlineMarkdownWithBase(w, p, p.muted)))
				}
				i++
			}
			continue
		}

		// Definition list: term line followed by `: definition` lines.
		if i+1 < len(lines) && reMdDefItem.MatchString(lines[i+1]) {
			startBlock(mdKindList)
			for _, w := range wrapPlainWords(trimmedLine, contentWidth) {
				out = append(out, fgBold(p.text, w))
			}
			i++
			for i < len(lines) {
				dm := reMdDefItem.FindStringSubmatch(lines[i])
				if len(dm) != 2 {
					break
				}
				avail := max(contentWidth-3, 10)
				wrapped := wrapPlainWords(dm[1], avail)
				for idx, w := range wrapped {
					if idx == 0 {
						out = append(out, fg(p.muted, " · ")+styleInlineMarkdownWithBase(w, p, p.text))
					} else {
						out = append(out, "   "+styleInlineMarkdownWithBase(w, p, p.text))
					}
				}
				i++
			}
			continue
		}

		// Unordered bullet / GFM task list item.
		if m := reMdBullet.FindStringSubmatch(line); len(m) == 3 {
			startBlock(mdKindList)
			depth := mdIndentDepth(m[1]) * 2
			if depth > 8 {
				depth = 8
			}
			marker := "•"
			body := m[2]
			if tm := reMdTask.FindStringSubmatch(body); len(tm) == 3 {
				if tm[1] == "x" || tm[1] == "X" {
					marker = "☑"
				} else {
					marker = "☐"
				}
				body = tm[2]
			}
			firstPrefix := strings.Repeat(" ", depth) + fg(p.muted, marker+" ")
			contPrefix := strings.Repeat(" ", depth+visibleWidth(marker)+1)
			avail := max(contentWidth-depth-visibleWidth(marker)-1, 10)
			for idx, w := range wrapPlainWords(body, avail) {
				if idx == 0 {
					out = append(out, firstPrefix+styleInlineMarkdownWithBase(w, p, p.text))
				} else {
					out = append(out, contPrefix+styleInlineMarkdownWithBase(w, p, p.text))
				}
			}
			i++
			continue
		}

		// Ordered numbered list item (1. or 1)).
		if m := reMdNumbered.FindStringSubmatch(line); len(m) == 4 {
			startBlock(mdKindList)
			depth := mdIndentDepth(m[1]) * 2
			if depth > 8 {
				depth = 8
			}
			marker := m[2] + "."
			firstPrefix := strings.Repeat(" ", depth) + fg(p.muted, marker+" ")
			contPrefix := strings.Repeat(" ", depth+len(marker)+1)
			avail := max(contentWidth-depth-len(marker)-1, 10)
			for idx, w := range wrapPlainWords(m[3], avail) {
				if idx == 0 {
					out = append(out, firstPrefix+styleInlineMarkdownWithBase(w, p, p.text))
				} else {
					out = append(out, contPrefix+styleInlineMarkdownWithBase(w, p, p.text))
				}
			}
			i++
			continue
		}

		// Nested blockquotes (>, >>, ...).
		if reMdQuote.MatchString(line) {
			startBlock(mdKindQuote)
			for i < len(lines) && reMdQuote.MatchString(lines[i]) {
				prefix := reMdQuote.FindString(lines[i])
				depth := strings.Count(prefix, ">")
				indent := max(depth-1, 0) * 2
				body := lines[i][len(prefix):]
				avail := max(contentWidth-indent-2, 10)
				for _, w := range wrapPlainWords(body, avail) {
					out = append(out, strings.Repeat(" ", indent)+fg(p.muted, "│ ")+fg(p.muted, styleInlineMarkdownWithBase(w, p, p.muted)))
				}
				i++
			}
			continue
		}

		// GFM table (divider-led).
		if strings.Contains(line, "|") && i+1 < len(lines) && isTableDividerRow(lines[i+1]) {
			startBlock(mdKindTable)
			aligns := parseTableAlignments(lines[i+1])
			rows := [][]string{splitTableRow(line)}
			for i += 2; i < len(lines) && strings.Contains(lines[i], "|") && strings.TrimSpace(lines[i]) != ""; i++ {
				rows = append(rows, splitTableRow(lines[i]))
			}
			out = append(out, renderMarkdownTable(rows, aligns, contentWidth, p)...)
			continue
		}

		// HTML <details> / <summary> / standalone tag.
		if reMdDetailsTag.MatchString(trimmedLine) {
			i++
			continue
		}
		if sm := reMdSummaryTag.FindStringSubmatch(trimmedLine); len(sm) == 2 {
			startBlock(mdKindParagraph)
			out = append(out, fg(p.muted, "▶ "+sm[1]))
			i++
			continue
		}
		if reMdStandaloneHTML.MatchString(trimmedLine) {
			startBlock(mdKindParagraph)
			out = append(out, fg(p.muted, trimmedLine))
			i++
			continue
		}

		// Pipe-led table (without explicit divider).
		if strings.Contains(line, "|") && strings.HasPrefix(trimmedLine, "|") {
			startBlock(mdKindTable)
			var rows [][]string
			var aligns []tableAlign
			for i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "|") {
				row := strings.TrimSpace(lines[i])
				if reMdTablePipeOnly.MatchString(row) {
					if len(aligns) == 0 && isTableDividerRow(row) {
						aligns = parseTableAlignments(row)
					}
				} else {
					rows = append(rows, splitTableRow(row))
				}
				i++
			}
			if len(rows) > 0 {
				out = append(out, renderMarkdownTable(rows, aligns, contentWidth, p)...)
			}
			continue
		}

		// Normal paragraph line.
		startBlock(mdKindParagraph)
		out = append(out, renderInlineParagraph(line, contentWidth, p, p.text)...)
		i++
	}

	return out
}

func renderFencedDiffLine(line string, p palette) string {
	switch {
	case strings.HasPrefix(line, "+"):
		return bgSeq(p.diffAddedBg) + fgSeq(p.diffAddedWord) + line + resetAll
	case strings.HasPrefix(line, "-"):
		return bgSeq(p.diffRemovedBg) + fgSeq(p.diffRemovedWord) + line + resetAll
	case strings.HasPrefix(line, "@@"):
		return fg(p.muted, line)
	case strings.HasPrefix(line, " "):
		return fg(p.dim, line)
	default:
		return fg(p.text, line)
	}
}

func renderInlineParagraph(raw string, contentWidth int, p palette, baseHex string) []string {
	wrapped := wrapPlainWords(raw, contentWidth)
	out := make([]string, 0, len(wrapped))
	for _, w := range wrapped {
		out = append(out, styleInlineMarkdownWithBase(w, p, baseHex))
	}
	return out
}

func mdIndentDepth(ws string) int {
	expanded := strings.ReplaceAll(ws, "\t", "  ")
	return len(expanded) / 2
}

type tableAlign int

const (
	alignLeft tableAlign = iota
	alignCenter
	alignRight
)

func splitTableRow(row string) []string {
	s := strings.TrimSpace(row)
	s = strings.TrimPrefix(s, "|")
	s = strings.TrimSuffix(s, "|")
	parts := strings.Split(s, "|")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func isTableDividerRow(row string) bool {
	cells := splitTableRow(row)
	if len(cells) <= 1 {
		return false
	}
	for _, c := range cells {
		if !reMdTableDivCell.MatchString(c) {
			return false
		}
	}
	return true
}

func parseTableAlignments(row string) []tableAlign {
	cells := splitTableRow(row)
	aligns := make([]tableAlign, len(cells))
	for i, c := range cells {
		left := strings.HasPrefix(c, ":")
		right := strings.HasSuffix(c, ":")
		switch {
		case left && right:
			aligns[i] = alignCenter
		case right:
			aligns[i] = alignRight
		default:
			aligns[i] = alignLeft
		}
	}
	return aligns
}

func alignCellText(text string, width int, align tableAlign) string {
	w := visibleWidth(text)
	pad := width - w
	if pad <= 0 {
		return text
	}
	switch align {
	case alignRight:
		return strings.Repeat(" ", pad) + text
	case alignCenter:
		left := pad / 2
		right := pad - left
		return strings.Repeat(" ", left) + text + strings.Repeat(" ", right)
	default:
		return text + strings.Repeat(" ", pad)
	}
}

// renderMarkdownTable ports upstream ui-tui/src/components/markdown.tsx:renderTable
// with 3-tier proportional column width allocation, cell wrapping, column alignment,
// and narrow vertical card fallback.
func renderMarkdownTable(rows [][]string, aligns []tableAlign, cols int, p palette) []string {
	if len(rows) == 0 || len(rows[0]) == 0 {
		return nil
	}
	const (
		safetyMargin = 4
		minColWidth  = 3
		colGap       = 2
		paddingLeft  = 2
	)
	numCols := len(rows[0])
	normalized := make([][]string, len(rows))
	for ri, row := range rows {
		r := make([]string, numCols)
		for ci := range numCols {
			if ci < len(row) {
				r[ci] = row[ci]
			}
		}
		normalized[ri] = r
	}
	colAlign := func(ci int) tableAlign {
		if ci < len(aligns) {
			return aligns[ci]
		}
		return alignLeft
	}

	idealWidths := make([]int, numCols)
	minWidths := make([]int, numCols)
	for ci := range numCols {
		idealWidths[ci] = minColWidth
		minWidths[ci] = minColWidth
		for _, r := range normalized {
			plain := stripInlineMarkup(r[ci])
			if w := visibleWidth(plain); w > idealWidths[ci] {
				idealWidths[ci] = w
			}
			for _, word := range strings.Fields(plain) {
				if ww := visibleWidth(word); ww > minWidths[ci] {
					minWidths[ci] = ww
				}
			}
		}
	}

	gapOverhead := (numCols - 1) * colGap
	availableWidth := max(cols-paddingLeft-gapOverhead-safetyMargin, numCols*minColWidth)

	totalIdeal := 0
	totalMin := 0
	for ci := range numCols {
		totalIdeal += idealWidths[ci]
		totalMin += minWidths[ci]
	}

	colWidths := make([]int, numCols)
	needsWrap := false
	isHard := false

	switch {
	case totalIdeal <= availableWidth:
		copy(colWidths, idealWidths)
	case totalMin <= availableWidth:
		needsWrap = true
		extraSpace := availableWidth - totalMin
		overflows := make([]int, numCols)
		totalOverflow := 0
		for ci := range numCols {
			overflows[ci] = idealWidths[ci] - minWidths[ci]
			totalOverflow += overflows[ci]
		}
		if totalOverflow == 0 {
			copy(colWidths, minWidths)
		} else {
			type fracEntry struct {
				i    int
				frac float64
			}
			fracs := make([]fracEntry, numCols)
			sum := 0
			for ci := range numCols {
				raw := float64(minWidths[ci]) + (float64(overflows[ci])/float64(totalOverflow))*float64(extraSpace)
				fl := int(math.Floor(raw))
				colWidths[ci] = fl
				sum += fl
				fracs[ci] = fracEntry{i: ci, frac: raw - float64(fl)}
			}
			rem := availableWidth - sum
			sort.Slice(fracs, func(a, b int) bool { return fracs[a].frac > fracs[b].frac })
			for _, f := range fracs {
				if rem <= 0 {
					break
				}
				colWidths[f.i]++
				rem--
			}
		}
	default:
		needsWrap = true
		isHard = true
		scale := float64(availableWidth) / float64(totalMin)
		type fracEntry struct {
			i    int
			frac float64
		}
		fracs := make([]fracEntry, numCols)
		sum := 0
		for ci := range numCols {
			raw := float64(minWidths[ci]) * scale
			fl := max(int(math.Floor(raw)), minColWidth)
			colWidths[ci] = fl
			sum += fl
			fracs[ci] = fracEntry{i: ci, frac: raw - math.Floor(raw)}
		}
		rem := availableWidth - sum
		sort.Slice(fracs, func(a, b int) bool { return fracs[a].frac > fracs[b].frac })
		for _, f := range fracs {
			if rem <= 0 {
				break
			}
			colWidths[f.i]++
			rem--
		}
	}

	sepParts := make([]string, numCols)
	for ci, w := range colWidths {
		sepParts[ci] = strings.Repeat("─", max(1, w))
	}
	sep := strings.Join(sepParts, "  ")
	padLeft := strings.Repeat(" ", paddingLeft)

	if !needsWrap {
		out := make([]string, 0, len(normalized)+1)
		for ri, row := range normalized {
			var sb strings.Builder
			for ci, cell := range row {
				text := stripInlineMarkup(cell)
				sb.WriteString(alignCellText(text, colWidths[ci], colAlign(ci)))
				if ci < numCols-1 {
					sb.WriteString("  ")
				}
			}
			if ri == 0 {
				out = append(out, padLeft+fgBold(p.accent, sb.String()))
				if len(normalized) > 1 {
					out = append(out, padLeft+fg(p.muted, sep))
				}
			} else {
				out = append(out, padLeft+fg(p.text, sb.String()))
			}
		}
		return out
	}

	// Wrapping path.
	type entry struct {
		text string
		kind int // 0=header, 1=sep, 2=body
	}
	var entries []entry
	tallestBody := 0
	for ri, row := range normalized {
		cellLines := make([][]string, numCols)
		maxLines := 1
		for ci, cell := range row {
			cl := wrapTableCell(cell, colWidths[ci], isHard)
			cellLines[ci] = cl
			if len(cl) > maxLines {
				maxLines = len(cl)
			}
		}
		if ri > 0 && maxLines > tallestBody {
			tallestBody = maxLines
		}
		kind := 2
		if ri == 0 {
			kind = 0
		}
		for li := range maxLines {
			var sb strings.Builder
			for ci := range numCols {
				txt := ""
				if li < len(cellLines[ci]) {
					txt = cellLines[ci][li]
				}
				sb.WriteString(alignCellText(txt, colWidths[ci], colAlign(ci)))
				if ci < numCols-1 {
					sb.WriteString("  ")
				}
			}
			entries = append(entries, entry{text: sb.String(), kind: kind})
		}
		if ri == 0 && len(normalized) > 1 {
			entries = append(entries, entry{text: sep, kind: 1})
		}
	}

	maxLineW := 0
	for _, e := range entries {
		if w := visibleWidth(e.text); w > maxLineW {
			maxLineW = w
		}
	}
	safetyOverflow := maxLineW > cols-paddingLeft-safetyMargin
	maxRowLinesThreshold := 4
	if numCols <= 3 {
		maxRowLinesThreshold = 8
	} else if numCols <= 6 {
		maxRowLinesThreshold = 5
	}

	if tallestBody > maxRowLinesThreshold || safetyOverflow {
		// Narrow vertical card fallback.
		if len(normalized) <= 1 {
			headers := make([]string, numCols)
			for ci, h := range normalized[0] {
				headers[ci] = stripInlineMarkup(h)
			}
			return []string{padLeft + fgBold(p.accent, strings.Join(headers, " · "))}
		}
		headers := normalized[0]
		dataRows := normalized[1:]
		sepW := min(max(cols-paddingLeft-1, 1), 40)
		var out []string
		for ri, row := range dataRows {
			if ri > 0 {
				out = append(out, padLeft+fg(p.muted, strings.Repeat("─", sepW)))
			}
			for ci, header := range headers {
				label := stripInlineMarkup(header)
				if label == "" {
					label = fmt.Sprintf("Col %d", ci+1)
				}
				val := stripInlineMarkup(row[ci])
				avail := max(cols-paddingLeft-visibleWidth(label)-2, 10)
				wrapped := wrapPlainWords(val, avail)
				for wi, wl := range wrapped {
					if wi == 0 {
						out = append(out, padLeft+fgBold(p.accent, label+":")+" "+fg(p.text, wl))
					} else {
						out = append(out, padLeft+"  "+fg(p.text, wl))
					}
				}
			}
		}
		return out
	}

	out := make([]string, 0, len(entries))
	for _, e := range entries {
		switch e.kind {
		case 0:
			out = append(out, padLeft+fgBold(p.accent, e.text))
		case 1:
			out = append(out, padLeft+fg(p.muted, e.text))
		default:
			out = append(out, padLeft+fg(p.text, e.text))
		}
	}
	return out
}

func wrapTableCell(raw string, width int, hard bool) []string {
	text := stripInlineMarkup(raw)
	if width <= 0 || visibleWidth(text) <= width {
		return []string{text}
	}
	words := strings.Fields(text)
	var lines []string
	cur := ""
	curW := 0
	for _, word := range words {
		w := visibleWidth(word)
		if curW == 0 {
			if hard && w > width {
				parts := hardWrapPlain(word, width)
				for idx, part := range parts {
					if idx < len(parts)-1 {
						lines = append(lines, part)
					} else {
						cur = part
						curW = visibleWidth(part)
					}
				}
			} else {
				cur = word
				curW = w
			}
		} else if curW+1+w <= width {
			cur += " " + word
			curW += 1 + w
		} else {
			lines = append(lines, cur)
			if hard && w > width {
				parts := hardWrapPlain(word, width)
				cur = ""
				curW = 0
				for idx, part := range parts {
					if idx < len(parts)-1 {
						lines = append(lines, part)
					} else {
						cur = part
						curW = visibleWidth(part)
					}
				}
			} else {
				cur = word
				curW = w
			}
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	if len(lines) == 0 {
		return []string{""}
	}
	return lines
}

// stripInlineMarkup removes inline markdown syntax for table width calculation,
// matching upstream markdown.tsx:stripInlineMarkup.
func stripInlineMarkup(v string) string {
	return stripANSI(styleInlineMarkdownWithBase(v, defaultPalette(), ""))
}

func isHorizontalRule(s string) bool {
	if len(s) < 3 {
		return false
	}
	ch := s[0]
	if ch != '-' && ch != '*' && ch != '_' {
		return false
	}
	count := 0
	for i := range len(s) {
		if s[i] == ch {
			count++
		} else if s[i] != ' ' {
			return false
		}
	}
	return count >= 3
}

func parseATXHeading(s string) (int, string, bool) {
	level := 0
	for level < len(s) && level < 6 && s[level] == '#' {
		level++
	}
	if level == 0 || level >= len(s) || s[level] != ' ' {
		return 0, "", false
	}
	return level, strings.TrimSpace(s[level+1:]), true
}

func parseListItem(raw string) (leadSpaces int, marker, body string, ok bool) {
	for leadSpaces < len(raw) && raw[leadSpaces] == ' ' {
		leadSpaces++
	}
	rest := raw[leadSpaces:]
	if len(rest) >= 2 && (rest[0] == '-' || rest[0] == '*' || rest[0] == '+') && rest[1] == ' ' {
		return leadSpaces, "•", strings.TrimSpace(rest[2:]), true
	}
	dot := strings.Index(rest, ". ")
	if dot > 0 && dot <= 4 {
		allDigits := true
		for i := range dot {
			if rest[i] < '0' || rest[i] > '9' {
				allDigits = false
				break
			}
		}
		if allDigits {
			return leadSpaces, rest[:dot+1], strings.TrimSpace(rest[dot+2:]), true
		}
	}
	return 0, "", "", false
}

// styleInlineMarkdown renders all upstream inline markdown spans:
// images, OSC-8 links, autolinks, strikethrough, inline code, bold (** and __
// with dunder guard), italic (* and _ with identifier guard), ==highlight==,
// [^footnote], ^sup^, ~sub~, bare URLs, and inline LaTeX math ($...$ and \(...\)).
func styleInlineMarkdown(s string, p palette) string {
	return styleInlineMarkdownWithBase(s, p, "")
}

func isWordByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func renderInlineLink(rawURL, label string, p palette) string {
	target := sanitizeControlChars(normalizeExternalUrl(rawURL))
	display := strings.TrimSpace(label)
	if display == "" {
		display = strings.TrimPrefix(target, "mailto:")
	}
	display = sanitizeControlChars(display)
	styled := "\x1b[4m" + fg(p.accent, display) + "\x1b[24m"
	return osc8Hyperlink(target, styled)
}

func scanParenBalancedURL(s string, start int) (urlStr string, end int, ok bool) {
	i := start
	depth := 0
	for i < len(s) {
		ch := s[i]
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
			return "", 0, false
		}
		if ch == '(' {
			depth++
			i++
			continue
		}
		if ch == ')' {
			if depth == 0 {
				if i == start {
					return "", 0, false
				}
				return s[start:i], i + 1, true
			}
			depth--
			i++
			continue
		}
		i++
	}
	return "", 0, false
}

func styleInlineMarkdownWithBase(s string, p palette, baseHex string) string {
	var b strings.Builder
	b.Grow(len(s) + 32)
	writePlain := func(txt string) {
		if txt == "" {
			return
		}
		if baseHex != "" {
			b.WriteString(fg(baseHex, txt))
		} else {
			b.WriteString(txt)
		}
	}

	i := 0
	plainStart := 0
	flushPlain := func(end int) {
		if end > plainStart {
			writePlain(s[plainStart:end])
		}
	}

	for i < len(s) {
		ch := s[i]

		// 1. Image: ![alt](url)
		if ch == '!' && i+1 < len(s) && s[i+1] == '[' {
			if closeBr := strings.IndexByte(s[i+2:], ']'); closeBr >= 0 {
				afterBr := i + 2 + closeBr + 1
				if afterBr < len(s) && s[afterBr] == '(' {
					if u, end, ok := scanParenBalancedURL(s, afterBr+1); ok {
						flushPlain(i)
						alt := s[i+2 : i+2+closeBr]
						b.WriteString(fg(p.muted, "[image: "+alt+"] "+u))
						i = end
						plainStart = i
						continue
					}
				}
			}
		}

		// 2. Footnote ref: [^id] (before link so [^1] isn't eaten)
		if ch == '[' && i+1 < len(s) && s[i+1] == '^' {
			if closeBr := strings.IndexByte(s[i+2:], ']'); closeBr > 0 {
				id := s[i+2 : i+2+closeBr]
				flushPlain(i)
				b.WriteString(fg(p.muted, "["+id+"]"))
				i = i + 2 + closeBr + 1
				plainStart = i
				continue
			}
		}

		// 3. Link: [label](url)
		if ch == '[' {
			if closeBr := strings.IndexByte(s[i+1:], ']'); closeBr > 0 {
				afterBr := i + 1 + closeBr + 1
				if afterBr < len(s) && s[afterBr] == '(' {
					if u, end, ok := scanParenBalancedURL(s, afterBr+1); ok {
						flushPlain(i)
						label := s[i+1 : i+1+closeBr]
						b.WriteString(renderInlineLink(u, label, p))
						i = end
						plainStart = i
						continue
					}
				}
			}
		}

		// 4. Autolink: <https://...>, <mailto:...>, <user@host>
		if ch == '<' {
			if closeAng := strings.IndexByte(s[i+1:], '>'); closeAng > 0 {
				inner := s[i+1 : i+1+closeAng]
				if !strings.ContainsAny(inner, " \t\n\r") {
					low := strings.ToLower(inner)
					isURL := strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "mailto:")
					isEmail := !isURL && reMdAutolinkEmail.MatchString(inner)
					if isURL || isEmail {
						flushPlain(i)
						target := inner
						if isEmail {
							target = "mailto:" + inner
						}
						b.WriteString(renderInlineLink(target, strings.TrimPrefix(inner, "mailto:"), p))
						i = i + 1 + closeAng + 1
						plainStart = i
						continue
					}
				}
			}
		}

		// 5. Strikethrough: ~~text~~
		if ch == '~' && i+1 < len(s) && s[i+1] == '~' {
			if end := strings.Index(s[i+2:], "~~"); end > 0 {
				flushPlain(i)
				inner := s[i+2 : i+2+end]
				b.WriteString("\x1b[9m" + styleInlineMarkdownWithBase(inner, p, baseHex) + "\x1b[29m")
				i = i + 4 + end
				plainStart = i
				continue
			}
		}

		// 6. Inline code: `code` (no recursion)
		if ch == '`' {
			if end := strings.IndexByte(s[i+1:], '`'); end > 0 {
				flushPlain(i)
				b.WriteString(fg(p.accent, s[i+1:i+1+end]))
				i = i + 2 + end
				plainStart = i
				continue
			}
		}

		// 7. Bold: **text**
		if ch == '*' && i+1 < len(s) && s[i+1] == '*' {
			if end := strings.Index(s[i+2:], "**"); end > 0 {
				flushPlain(i)
				inner := s[i+2 : i+2+end]
				b.WriteString("\x1b[1m" + styleInlineMarkdownWithBase(inner, p, baseHex) + "\x1b[22m")
				i = i + 4 + end
				plainStart = i
				continue
			}
		}

		// 8. Bold: __text__ (with dunder-identifier guard)
		if ch == '_' && i+1 < len(s) && s[i+1] == '_' && (i == 0 || !isWordByte(s[i-1])) {
			if end := strings.Index(s[i+2:], "__"); end > 0 {
				afterClose := i + 4 + end
				inner := s[i+2 : i+2+end]
				isDunder := isIdentOnly(inner)
				if !isDunder && (afterClose >= len(s) || !isWordByte(s[afterClose])) {
					flushPlain(i)
					b.WriteString("\x1b[1m" + styleInlineMarkdownWithBase(inner, p, baseHex) + "\x1b[22m")
					i = afterClose
					plainStart = i
					continue
				}
			}
		}

		// 9. Italic: *text*
		if ch == '*' && i+1 < len(s) && s[i+1] != ' ' && s[i+1] != '*' {
			if end := strings.IndexByte(s[i+1:], '*'); end > 0 && s[i+end] != ' ' {
				flushPlain(i)
				inner := s[i+1 : i+1+end]
				b.WriteString("\x1b[3m" + styleInlineMarkdownWithBase(inner, p, baseHex) + "\x1b[23m")
				i = i + 2 + end
				plainStart = i
				continue
			}
		}

		// 10. Italic: _text_ (identifier underscore guard)
		if ch == '_' && (i == 0 || !isWordByte(s[i-1])) && i+1 < len(s) && s[i+1] != '_' {
			if end := strings.IndexByte(s[i+1:], '_'); end > 0 {
				afterClose := i + 2 + end
				if s[i+end] != '_' && (afterClose >= len(s) || !isWordByte(s[afterClose])) {
					flushPlain(i)
					inner := s[i+1 : i+1+end]
					b.WriteString("\x1b[3m" + styleInlineMarkdownWithBase(inner, p, baseHex) + "\x1b[23m")
					i = afterClose
					plainStart = i
					continue
				}
			}
		}

		// 11. Highlight: ==text==
		if ch == '=' && i+1 < len(s) && s[i+1] == '=' {
			if end := strings.Index(s[i+2:], "=="); end > 0 {
				flushPlain(i)
				inner := s[i+2 : i+2+end]
				b.WriteString(bgSeq(p.diffAddedBg) + fgSeq(p.diffAddedWord) + styleInlineMarkdownWithBase(inner, p, p.diffAddedWord) + resetAll)
				i = i + 4 + end
				plainStart = i
				continue
			}
		}

		// 12. Superscript: ^text^
		if ch == '^' && i+1 < len(s) && s[i+1] != ' ' && s[i+1] != '^' {
			if end := strings.IndexByte(s[i+1:], '^'); end > 0 {
				flushPlain(i)
				b.WriteString(fg(p.muted, "^"+s[i+1:i+1+end]))
				i = i + 2 + end
				plainStart = i
				continue
			}
		}

		// 13. Subscript: ~alnum{1,8}~ (kaomoji-safe)
		if ch == '~' && (i+1 < len(s) && s[i+1] != '~') {
			if end := strings.IndexByte(s[i+1:], '~'); end >= 1 && end <= 8 {
				inner := s[i+1 : i+1+end]
				if isAlnumASCII(inner) {
					flushPlain(i)
					b.WriteString(fg(p.muted, "_"+inner))
					i = i + 2 + end
					plainStart = i
					continue
				}
			}
		}

		// 14. Bare URL: https?://...
		if ch == 'h' && (strings.HasPrefix(s[i:], "https://") || strings.HasPrefix(s[i:], "http://")) {
			j := i
			for j < len(s) && s[j] != ' ' && s[j] != '\t' && s[j] != '\n' && s[j] != '\r' && s[j] != '<' {
				j++
			}
			raw := s[i:j]
			trimmedURL := reMdTrailingURLPunct.ReplaceAllString(raw, "")
			if len(trimmedURL) > len("http://") {
				flushPlain(i)
				b.WriteString(renderInlineLink(trimmedURL, "", p))
				if len(trimmedURL) < len(raw) {
					writePlain(raw[len(trimmedURL):])
				}
				i = j
				plainStart = i
				continue
			}
		}

		// 15. Inline math: $...$ (currency-safe: no adjacent space, not $$)
		if ch == '$' && (i == 0 || s[i-1] != '$') && i+1 < len(s) && s[i+1] != '$' && s[i+1] != ' ' && s[i+1] != '\t' {
			if end := strings.IndexByte(s[i+1:], '$'); end > 0 {
				closeIdx := i + 1 + end
				if closeIdx+1 >= len(s) || s[closeIdx+1] != '$' {
					if s[closeIdx-1] != ' ' && s[closeIdx-1] != '\t' {
						inner := s[i+1 : closeIdx]
						if !strings.ContainsRune(inner, '\n') {
							flushPlain(i)
							b.WriteString("\x1b[3m" + renderMathBoxed(texToUnicode(inner), p.accent) + "\x1b[23m")
							i = closeIdx + 1
							plainStart = i
							continue
						}
					}
				}
			}
		}

		// 16. Inline math: \(...\)
		if ch == '\\' && i+1 < len(s) && s[i+1] == '(' {
			if end := strings.Index(s[i+2:], `\)`); end > 0 {
				inner := s[i+2 : i+2+end]
				if !strings.ContainsRune(inner, '\n') {
					flushPlain(i)
					b.WriteString("\x1b[3m" + renderMathBoxed(texToUnicode(inner), p.accent) + "\x1b[23m")
					i = i + 4 + end
					plainStart = i
					continue
				}
			}
		}

		_, sz := utf8.DecodeRuneInString(s[i:])
		i += sz
	}

	flushPlain(len(s))
	return b.String()
}

func isIdentOnly(s string) bool {
	if s == "" || !isIdentStart(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isIdentByte(s[i]) {
			return false
		}
	}
	return true
}

func isAlnumASCII(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
		if r > 127 {
			return false
		}
	}
	return true
}

// wrapPlainWords wraps plain text at whitespace boundaries to maxW cells,
// hard-breaking single tokens wider than maxW.
func wrapPlainWords(s string, maxW int) []string {
	s = sanitizePlain(s)
	if maxW <= 1 {
		return []string{s}
	}
	if visibleWidth(s) <= maxW {
		return []string{s}
	}
	words := strings.Fields(s)
	if len(words) == 0 {
		return []string{""}
	}
	var lines []string
	var cur strings.Builder
	curW := 0
	for _, word := range words {
		ww := visibleWidth(word)
		if curW == 0 {
			if ww <= maxW {
				cur.WriteString(word)
				curW = ww
			} else {
				parts := hardWrapPlain(word, maxW)
				for idx, part := range parts {
					if idx < len(parts)-1 {
						lines = append(lines, part)
					} else {
						cur.WriteString(part)
						curW = visibleWidth(part)
					}
				}
			}
			continue
		}
		if curW+1+ww <= maxW {
			cur.WriteByte(' ')
			cur.WriteString(word)
			curW += 1 + ww
		} else {
			lines = append(lines, cur.String())
			cur.Reset()
			curW = 0
			if ww <= maxW {
				cur.WriteString(word)
				curW = ww
			} else {
				parts := hardWrapPlain(word, maxW)
				for idx, part := range parts {
					if idx < len(parts)-1 {
						lines = append(lines, part)
					} else {
						cur.WriteString(part)
						curW = visibleWidth(part)
					}
				}
			}
		}
	}
	if cur.Len() > 0 {
		lines = append(lines, cur.String())
	}
	return lines
}

// hardWrapPlain splits s into chunks of at most maxW terminal cells.
func hardWrapPlain(s string, maxW int) []string {
	s = sanitizePlain(s)
	if maxW <= 1 {
		return []string{s}
	}
	if s == "" {
		return []string{""}
	}
	var out []string
	var cur strings.Builder
	w := 0
	for _, r := range s {
		rw := runeWidth(r)
		if w > 0 && w+rw > maxW {
			out = append(out, cur.String())
			cur.Reset()
			w = 0
		}
		cur.WriteRune(r)
		w += rw
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// renderDiffLines renders a unified diff (ToolCard.Diff) with Hermes gutter
// and green/red/accent coloring for +, -, and @@ hunk lines.
func renderDiffLines(diffPath, diffText string, width int, p palette, expanded bool) []string {
	if strings.TrimSpace(diffText) == "" {
		return nil
	}
	rawLines := strings.Split(strings.TrimRight(diffText, "\n"), "\n")
	maxLines := len(rawLines)
	if !expanded && maxLines > 14 {
		maxLines = 14
	}
	gutter := " " + fg(p.dim, "┊   ")
	avail := width - 5
	if avail < 12 {
		avail = 12
	}
	out := make([]string, 0, maxLines+2)
	if diffPath != "" {
		out = append(out, gutter+fg(p.dim, "diff "+diffPath))
	}
	for i := range maxLines {
		l := sanitizePlain(rawLines[i])
		clipped := truncatePlain(l, avail)
		switch {
		case strings.HasPrefix(l, "+++") || strings.HasPrefix(l, "---"):
			out = append(out, gutter+fg(p.dim, clipped))
		case strings.HasPrefix(l, "@@"):
			out = append(out, gutter+fg(p.shell, clipped))
		case strings.HasPrefix(l, "+"):
			out = append(out, gutter+fg(p.ok, clipped))
		case strings.HasPrefix(l, "-"):
			out = append(out, gutter+fg(p.err, clipped))
		default:
			out = append(out, gutter+fg(p.muted, clipped))
		}
	}
	if len(rawLines) > maxLines {
		out = append(out, gutter+fg(p.dim, fmt.Sprintf("… +%d more diff lines (Ctrl+O to expand)", len(rawLines)-maxLines)))
	}
	return out
}

var codeKeywords = map[string]bool{
	"func": true, "return": true, "if": true, "else": true, "for": true, "range": true,
	"switch": true, "case": true, "default": true, "break": true, "continue": true,
	"type": true, "struct": true, "interface": true, "package": true, "import": true,
	"var": true, "const": true, "defer": true, "go": true, "select": true, "chan": true,
	"map": true, "nil": true, "true": true, "false": true, "def": true, "class": true,
	"async": true, "await": true, "from": true, "as": true, "try": true, "except": true,
	"finally": true, "with": true, "yield": true, "lambda": true, "None": true,
	"True": true, "False": true, "function": true, "let": true, "export": true,
	"new": true, "this": true, "throw": true, "catch": true, "fn": true, "pub": true,
	"mut": true, "impl": true, "trait": true, "match": true, "use": true,
	"mod": true, "enum": true, "where": true, "in": true, "not": true, "and": true, "or": true,
}

// highlightCodeLine applies lightweight syntax-aware truecolor tinting (comments,
// strings, keywords, numbers) on top of p.codeBg without breaking terminal cell width.
func highlightCodeLine(line, lang string, p palette) string {
	if line == "" {
		return ""
	}
	codeBg := bgSeq(p.codeBg)
	baseFg := fgSeq(p.text)
	kwFg := fgSeq(p.syntaxKeyword)
	strFg := fgSeq(p.syntaxString)
	numFg := fgSeq(p.syntaxNumber)
	cmtFg := fgSeq(p.syntaxComment)

	hashComments := false
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "py", "python", "sh", "bash", "zsh", "shell", "yaml", "yml", "toml", "rb", "ruby", "r":
		hashComments = true
	}

	var b strings.Builder
	b.Grow(len(line) + 32)
	b.WriteString(codeBg)
	b.WriteString(baseFg)

	for i := 0; i < len(line); {
		ch := line[i]
		// Line comments: // or # (for hash-comment languages)
		if (ch == '/' && i+1 < len(line) && line[i+1] == '/') || (hashComments && ch == '#') {
			b.WriteString(cmtFg)
			b.WriteString(line[i:])
			break
		}
		// Quoted strings ("...", '...', `...`)
		if ch == '"' || ch == '\'' || ch == '`' {
			quote := ch
			j := i + 1
			for j < len(line) {
				if line[j] == '\\' && quote != '`' && j+1 < len(line) {
					j += 2
					continue
				}
				if line[j] == quote {
					j++
					break
				}
				j++
			}
			b.WriteString(strFg)
			b.WriteString(line[i:j])
			b.WriteString(baseFg)
			i = j
			continue
		}
		// Numbers
		if ch >= '0' && ch <= '9' && (i == 0 || !isIdentByte(line[i-1])) {
			j := i + 1
			for j < len(line) && ((line[j] >= '0' && line[j] <= '9') || line[j] == '.' || line[j] == '_' ||
				(line[j] >= 'a' && line[j] <= 'f') || (line[j] >= 'A' && line[j] <= 'F') || line[j] == 'x' || line[j] == 'X') {
				j++
			}
			b.WriteString(numFg)
			b.WriteString(line[i:j])
			b.WriteString(baseFg)
			i = j
			continue
		}
		// Identifiers / keywords
		if isIdentStart(ch) {
			j := i + 1
			for j < len(line) && isIdentByte(line[j]) {
				j++
			}
			word := line[i:j]
			if codeKeywords[word] {
				b.WriteString(kwFg)
				b.WriteString(word)
				b.WriteString(baseFg)
			} else {
				b.WriteString(word)
			}
			i = j
			continue
		}
		r, sz := utf8.DecodeRuneInString(line[i:])
		b.WriteRune(r)
		i += sz
	}
	return b.String()
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isIdentByte(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}
