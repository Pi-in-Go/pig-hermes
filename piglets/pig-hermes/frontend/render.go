package frontend

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

// completionItem is a parsed autocomplete suggestion row extracted from PiG's
// dock.below SelectList output so we can redraw it inside Hermes's FloatBox
// above the ❯ composer.
type completionItem struct {
	selected bool
	name     string
	desc     string
}

var selectLineRe = regexp.MustCompile(`^\s*(→|❯)?\s*(\S+)(?:\s{2,}(.*))?$`)

// stripRightScrollbar removes a trailing modern SelectList scrollbar glyph
// (`█`, `┃`, `│`, `░`, `▒`, `▓`) separated by whitespace from the end of a SelectList row.
func stripRightScrollbar(plain string) string {
	trimmed := strings.TrimRight(plain, " \t")
	for _, glyph := range []string{"█", "┃", "│", "░", "▒", "▓", "▐", "▌"} {
		if strings.HasSuffix(trimmed, glyph) {
			trimmed = strings.TrimRight(strings.TrimSuffix(trimmed, glyph), " \t")
			break
		}
	}
	return trimmed
}

// parseAutocompleteLines extracts structured autocomplete rows from the leading
// lines of PiG's dock.below node (which PiG's Editor.frontendParts emits when
// the autocomplete popup is open in either classic "→ " or modern "❯ " style).
//
// Returns (items, remainingFooterOrWidgetLines).
func parseAutocompleteLines(lines []string) ([]completionItem, []string) {
	if len(lines) == 0 {
		return nil, nil
	}
	hasMarker := false
	scanLimit := len(lines)
	if scanLimit > 22 {
		scanLimit = 22
	}
	for i := 0; i < scanLimit; i++ {
		plain := strings.TrimSpace(stripANSI(lines[i]))
		if strings.HasPrefix(plain, "→ ") || strings.HasPrefix(plain, "❯ ") {
			hasMarker = true
			break
		}
	}
	if !hasMarker {
		return nil, lines
	}

	var items []completionItem
	consumed := 0
	for i, raw := range lines {
		plain := stripRightScrollbar(stripANSI(raw))
		trimmed := strings.TrimSpace(plain)
		if trimmed == "" {
			consumed = i + 1
			continue
		}
		// PiG SelectList scroll indicator line: "(1/12)" or "  (1/12) ↑↓..."
		if strings.HasPrefix(trimmed, "(") && strings.Contains(trimmed, "/") && strings.Contains(trimmed, ")") {
			consumed = i + 1
			break
		}
		// Heuristic: if we hit our Hermes footer line (contains "☤" or "⚔" or "/ cmds"),
		// stop consuming autocomplete rows.
		if strings.Contains(trimmed, "/ cmds") || strings.Contains(trimmed, "enter steer") {
			break
		}
		m := selectLineRe.FindStringSubmatch(plain)
		if m == nil {
			break
		}
		name := m[2]
		desc := strings.TrimSpace(m[3])
		if desc == name {
			desc = ""
		}
		items = append(items, completionItem{
			selected: m[1] == "→" || m[1] == "❯",
			name:     name,
			desc:     desc,
		})
		consumed = i + 1
	}
	if len(items) == 0 {
		return nil, lines
	}
	return items, lines[consumed:]
}

// renderCompletionsFloatBox renders Hermes's floating double-bordered command
// suggestion box ABOVE the composer, matching ui-tui/src/components/appOverlays.tsx:
//   - Double border (╔═══╗ / ║ ... ║ / ╚═══╝) in theme.primary
//   - Two-column aligned layout: command name (bold label color) + description (muted)
//   - Active row highlighted with theme.selectedBg chip
func renderCompletionsFloatBox(items []completionItem, width int, p palette, isSlash bool) []string {
	if len(items) == 0 {
		return nil
	}
	boxInnerW := width - 6 // 1 left margin + "║ " + inner + " ║" + 1 right margin
	if boxInnerW < 20 {
		boxInnerW = 20
	}

	// Compute aligned name column width.
	// Compute aligned name column width matching upstream appOverlays.tsx:
	// `const nameW = Math.max(...visible.map(item => stringWidth(item.display))) + 2`
	// where each row renders `" " + display` inside a `width={nameW}` track (1 leading
	// space + display + at least 1 trailing space before description).
	nameW := 0
	displays := make([]string, len(items))
	for i, it := range items {
		disp := it.name
		if isSlash && !strings.HasPrefix(disp, "/") {
			disp = "/" + disp
		}
		displays[i] = disp
		if w := visibleWidth(disp); w > nameW {
			nameW = w
		}
	}
	nameW += 2 // matches upstream: 1 leading space + disp + 1 space gap
	if maxName := boxInnerW / 2; nameW > maxName && maxName >= 10 {
		nameW = maxName
	}
	descW := boxInnerW - nameW
	if descW < 8 {
		descW = 8
	}

	rows := make([]string, 0, len(items))
	for i, it := range items {
		disp := truncatePlain(displays[i], nameW-2)
		namePad := nameW - 1 - visibleWidth(disp)
		if namePad < 1 {
			namePad = 1
		}
		var descLines []string
		if strings.TrimSpace(it.desc) != "" {
			descLines = wrapPlainWords(sanitizePlain(it.desc), descW)
			// Upstream wrap-ansi keeps a trailing space on the boundary when line 0
			// fills descW exactly (e.g. `/rollback`), indenting line 1 by 1 space.
			if len(descLines) > 1 && visibleWidth(descLines[0]) == descW {
				descLines[1] = " " + descLines[1]
			}
		}
		if len(descLines) == 0 {
			descLines = []string{""}
		}
		if len(descLines) > 2 {
			descLines = descLines[:2]
			descLines[1] = truncatePlain(descLines[1], descW)
		}

		for li, dl := range descLines {
			if it.selected {
				bg := bgSeq(p.selectedBg)
				var nameCol string
				if li == 0 {
					nameCol = "\x1b[1m" + fgSeq(p.label) + " " + disp + "\x1b[22m" + strings.Repeat(" ", namePad)
				} else {
					nameCol = strings.Repeat(" ", 1+visibleWidth(disp)+namePad)
				}
				descCol := fgSeq(p.text) + dl
				line := bg + nameCol + descCol
				if w := visibleWidth(line); w < boxInnerW {
					line += strings.Repeat(" ", boxInnerW-w)
				}
				rows = append(rows, line+resetAll)
			} else {
				var nameCol string
				if li == 0 {
					nameCol = fgBold(p.label, " "+disp) + strings.Repeat(" ", namePad)
				} else {
					nameCol = strings.Repeat(" ", 1+visibleWidth(disp)+namePad)
				}
				descCol := fg(p.muted, dl)
				rows = append(rows, nameCol+descCol)
			}
		}
	}

	return renderFloatBox(rows, width, p.primary)
}

// hermesPlaceholders matches upstream ui-tui/src/i18n/en/chrome.ts:composer.placeholders.
// Upstream selects one slot once per launch (`ui-tui/src/content/placeholders.ts`).
var hermesPlaceholders = []string{
	"Ask me anything…",
	`Try "explain this codebase"`,
	`Try "write a test for…"`,
	`Try "refactor the auth module"`,
	`Try "/help" for commands`,
	`Try "fix the lint errors"`,
	`Try "how does the config loader work?"`,
}

func pickHermesPlaceholder() string {
	return hermesPlaceholders[rand.IntN(len(hermesPlaceholders))]
}

// countLocalSessions counts persisted session files for the current working
// directory under `~/.pig/agent/sessions/<cwd-slug>/`, matching upstream's
// per-workspace session count (never scanning all projects).
func countLocalSessions(getenv func(string) string) int {
	get := os.Getenv
	if getenv != nil {
		get = getenv
	}
	home := strings.TrimSpace(get("HOME"))
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	cwd, err := os.Getwd()
	if home == "" || err != nil || cwd == "" {
		return 0
	}
	slug := "--" + strings.Trim(strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(cwd), "-") + "--"
	sessionsDir := filepath.Join(home, ".pig", "agent", "sessions", slug)
	entries, err := os.ReadDir(sessionsDir)
	if err != nil {
		return 0
	}
	count := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
			count++
		}
	}
	return count
}

// shortHermesModelLabel ports upstream ui-tui/src/components/appChrome.tsx:shortModelLabel.
func shortHermesModelLabel(model string) string {
	m := strings.TrimSpace(model)
	if idx := strings.LastIndex(m, "/"); idx >= 0 {
		m = m[idx+1:]
	}
	m = strings.TrimPrefix(m, "claude-")
	m = strings.TrimPrefix(m, "claude_")
	m = strings.TrimPrefix(m, "anthropic-")
	m = strings.TrimPrefix(m, "anthropic_")
	m = strings.ReplaceAll(m, "-", " ")
	m = strings.ReplaceAll(m, "_", " ")
	return strings.TrimSpace(m)
}

func fmtHermesDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	secs := int(d.Seconds())
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	mins := secs / 60
	remSecs := secs % 60
	if mins < 60 {
		if remSecs == 0 {
			return fmt.Sprintf("%dm", mins)
		}
		return fmt.Sprintf("%dm %ds", mins, remSecs)
	}
	hrs := mins / 60
	remMins := mins % 60
	if remMins == 0 {
		return fmt.Sprintf("%dh", hrs)
	}
	return fmt.Sprintf("%dh %dm", hrs, remMins)
}

func fmtCompactCount(n int) string {
	if n >= 1_000_000 {
		v := float64(n) / 1_000_000.0
		if v >= 10 {
			return fmt.Sprintf("%.0fm", v)
		}
		return fmt.Sprintf("%.1fm", v)
	}
	if n >= 1000 {
		v := float64(n) / 1000.0
		if v >= 100 {
			return fmt.Sprintf("%.0fk", v)
		}
		s := fmt.Sprintf("%.1f", v)
		s = strings.TrimSuffix(s, ".0")
		return s + "k"
	}
	return fmt.Sprintf("%d", n)
}

func truncateLeftCwd(cwd string, maxW int) string {
	if maxW <= 2 || visibleWidth(cwd) <= maxW {
		return cwd
	}
	runes := []rune(cwd)
	for len(runes) > 1 && visibleWidth("…"+string(runes)) > maxW {
		runes = runes[1:]
	}
	return "…" + string(runes)
}

// renderStatusRule renders Hermes's single-line StatusRule matching
// ui-tui/src/components/appChrome.tsx:StatusRule:
//
//	─ ready │ gpt 6.1 sol │ 13.9k/272k │ [█░░░░░░░░░] 5% │ 20s │ ◎ 27% │ 2 sessions   ─ …/work
func renderStatusRule(footer *fe.Footer, working *fe.Working, spinFrame int, width int, p palette) string {
	return renderStatusRuleWithMeta(footer, working, spinFrame, width, p, time.Time{}, 0)
}

func renderStatusRuleWithMeta(footer *fe.Footer, working *fe.Working, spinFrame int, width int, p palette, startedAt time.Time, sessionCount int) string {
	if width < 10 {
		return ""
	}
	const mutedGold = "#B8860B"
	sep := fg(mutedGold, " │ ")
	var leftParts []string

	// 1. Status / busy indicator slot (upstream: lowercase "ready" in #4CAF50)
	if working != nil {
		frame := "⠋"
		frames := working.Frames
		if len(frames) == 0 {
			frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
		}
		frame = frames[spinFrame%len(frames)]
		msg := strings.TrimSpace(working.Message)
		if msg == "" {
			msg = "working…"
		}
		leftParts = append(leftParts, fg(p.accent, frame+" "+msg))
	} else {
		leftParts = append(leftParts, fg(p.ok, "ready"))
	}

	// 2. Model (+ thinking level) formatted like upstream `shortModelLabel`
	var rightLabel string
	var rightIsTitle bool
	if footer != nil {
		model := strings.TrimSpace(footer.Model)
		if footer.Routed.Model != "" {
			model = footer.Routed.Model
		}
		if model != "" && model != "unknown" {
			modelDisp := shortHermesModelLabel(model)
			if tl := strings.TrimSpace(footer.ThinkingLevel); tl != "" && tl != "off" && tl != "medium" {
				modelDisp = modelDisp + " " + tl
			}
			leftParts = append(leftParts, fg(mutedGold, modelDisp))
		}

		// 3. Context tokens + usage bar + % (only when context tokens > 0, matching upstream)
		if footer.ContextUsage.ContextWindow > 0 && !footer.ContextUsage.Unknown && footer.ContextUsage.Tokens > 0 {
			leftParts = append(leftParts, fg(mutedGold, fmtCompactCount(footer.ContextUsage.Tokens)+"/"+fmtCompactCount(footer.ContextUsage.ContextWindow)))
			pct := footer.ContextUsage.Percent
			if pct < 0 {
				pct = 0
			}
			if pct > 100 {
				pct = 100
			}
			barColor := "#8FBC8F"
			switch {
			case pct >= 95:
				barColor = p.err
			case pct >= 80:
				barColor = p.warn
			}
			filled := int(pct/10.0 + 0.5)
			if filled > 10 {
				filled = 10
			}
			bar := fg(barColor, "["+strings.Repeat("█", filled)+strings.Repeat("░", 10-filled)+"]")
			leftParts = append(leftParts, fmt.Sprintf("%s %s", bar, fg(barColor, fmt.Sprintf("%.0f%%", pct))))
		}

		// 4. Session elapsed duration
		if !startedAt.IsZero() && width >= 76 {
			leftParts = append(leftParts, fg(mutedGold, fmtHermesDuration(time.Since(startedAt))))
		}

		// 5. Idle time since last completed turn (`✓ 58s`)
		if !footer.LastTurnEndedAt.IsZero() && working == nil && width >= 80 {
			leftParts = append(leftParts, fg(mutedGold, "✓ "+fmtHermesDuration(time.Since(footer.LastTurnEndedAt))))
		}

		// 6. Latest cache-hit rate (`◎ 27%`)
		if footer.LatestCacheHitRate != nil && width >= 96 {
			ch := int(*footer.LatestCacheHitRate + 0.5)
			chColor := mutedGold
			if ch >= 70 {
				chColor = "#8FBC8F"
			} else if ch >= 40 {
				chColor = p.primary
			}
			leftParts = append(leftParts, fg(chColor, fmt.Sprintf("◎ %d%%", ch)))
		}

		// 7. Time to first output latency (`◷ 1.9s`)
		if footer.LastTurnFirstOutput > 0 && width >= 104 {
			leftParts = append(leftParts, fg(mutedGold, fmt.Sprintf("◷ %.1fs", footer.LastTurnFirstOutput.Seconds())))
		}

		// 8. Output throughput (`↑ 3 t/s`)
		if footer.LastTurnTokensPerSec > 0 && width >= 110 {
			leftParts = append(leftParts, fg(mutedGold, fmt.Sprintf("↑ %.0f t/s", footer.LastTurnTokensPerSec)))
		}

		// 9. Session count (when > 1, matching upstream `N sessions`)
		if sessionCount > 1 && width >= 88 {
			leftParts = append(leftParts, fg(p.accent, fmt.Sprintf("%d sessions", sessionCount)))
		}
		// 7. Right label: session name or cwd (branch)
		if footer.SessionName != "" {
			rightLabel = footer.SessionName
			rightIsTitle = true
		} else if footer.Cwd != "" {
			rightLabel = footer.Cwd
			if footer.GitBranch != "" {
				rightLabel += " (" + footer.GitBranch + ")"
			}
		}
	}

	left := " " + fg(p.border, "─") + " " + strings.Join(leftParts, sep)
	if rightLabel == "" {
		return truncateANSI(left, width)
	}

	// Upstream left-truncates long cwd paths with `…` to max ~30 chars, and right-truncates
	// session titles with `…` (with a leading space after `─ `) so the status rule stays balanced.
	if !rightIsTitle && visibleWidth(rightLabel) > 28 {
		rightLabel = truncateLeftCwd(rightLabel, 28)
	} else if rightIsTitle && visibleWidth(rightLabel) > 42 {
		rightLabel = truncatePlain(rightLabel, 42)
	}
	rightStyled := fg(p.label, rightLabel)
	if rightIsTitle {
		rightStyled = fgBold(p.accent, " "+rightLabel)
	}
	right := " " + fg(p.border, "─") + " " + rightStyled + " "
	leftW := visibleWidth(left)
	rightW := visibleWidth(right)
	gap := width - leftW - rightW
	if gap >= 2 {
		return left + strings.Repeat(" ", gap) + right
	}
	// Narrow terminal: right-truncate session titles (left-truncate cwd paths) or drop right label
	availRight := width - leftW - 4
	if availRight >= 8 {
		if rightIsTitle {
			clipped := truncatePlain(rightLabel, availRight-1)
			return left + " " + fg(p.border, "─") + "  " + fgBold(p.accent, clipped)
		}
		clipped := truncateLeftCwd(rightLabel, availRight)
		return left + " " + fg(p.border, "─") + " " + fg(p.label, clipped)
	}
	return truncateANSI(left, width)
}

// composerHighlightMask marks leading/inline `/cmd` and `@ref` tokens in text
// so the composer accents them in `p.accent` (#FFBF00), matching upstream
// ui-tui/src/domain/composerHighlights.ts.
func composerHighlightMask(runes []rune) []bool {
	n := len(runes)
	mask := make([]bool, n)
	i := 0
	for i < n {
		// Highlight collapsed paste/image chips `[[ ... ]]`.
		if i+1 < n && runes[i] == '[' && runes[i+1] == '[' {
			j := i + 2
			for j+1 < n && !(runes[j] == ']' && runes[j+1] == ']') {
				j++
			}
			if j+1 < n && runes[j] == ']' && runes[j+1] == ']' {
				for k := i; k <= j+1; k++ {
					mask[k] = true
				}
				i = j + 2
				continue
			}
		}
		atBoundary := i == 0 || runes[i-1] == ' ' || runes[i-1] == '\t' || runes[i-1] == '\n'
		if atBoundary && (runes[i] == '/' || runes[i] == '@') {
			start := i
			i++
			for i < n && runes[i] != ' ' && runes[i] != '\t' && runes[i] != '\n' {
				i++
			}
			// Bare `/` at end or `/alpha...` (not paths like `/usr/local`) or any `@...`
			tok := string(runes[start:i])
			highlight := false
			if runes[start] == '@' {
				highlight = true
			} else if tok == "/" && i == n {
				highlight = true
			} else if len(tok) > 1 && !strings.Contains(tok[1:], "/") {
				r1 := runes[start+1]
				if (r1 >= 'a' && r1 <= 'z') || (r1 >= 'A' && r1 <= 'Z') {
					highlight = true
				}
			}
			if highlight {
				for k := start; k < i; k++ {
					mask[k] = true
				}
			}
			continue
		}
		i++
	}
	return mask
}

func renderComposerSegmentWithSel(runes []rune, mask []bool, start, end int, lineBaseRune int, selLo, selHi int, hasSel bool, p palette) string {
	if start >= end {
		return ""
	}
	var b strings.Builder
	i := start
	for i < end {
		hl := mask[i]
		absI := lineBaseRune + i
		inSel := hasSel && absI >= selLo && absI < selHi
		j := i + 1
		for j < end {
			absJ := lineBaseRune + j
			if mask[j] != hl || (hasSel && absJ >= selLo && absJ < selHi) != inSel {
				break
			}
			j++
		}
		chunk := string(runes[i:j])
		if inSel {
			b.WriteString("\x1b[7m" + chunk + "\x1b[27m")
		} else if hl {
			b.WriteString(fg(p.accent, chunk))
		} else {
			b.WriteString(fg(p.text, chunk))
		}
		i = j
	}
	return b.String()
}

// renderComposer renders Hermes's borderless `❯ ` composer (or `$ ` in bash mode)
// and returns the rendered lines plus the caret's (row, col) offset within those lines.
func renderComposerWithCursor(ed fe.Editor, width int, p palette, defaultPlaceholder string) ([]string, int, int) {
	return renderComposerWithCursorAndSel(ed, width, p, defaultPlaceholder, 0, 0, false)
}

func renderComposerWithCursorAndSel(ed fe.Editor, width int, p palette, defaultPlaceholder string, selLo, selHi int, hasSel bool) ([]string, int, int) {
	return renderComposerWithCursorAndSelPrompt(ed, width, p, defaultPlaceholder, selLo, selHi, hasSel, "❯")
}

func renderComposerWithCursorAndSelPrompt(ed fe.Editor, width int, p palette, defaultPlaceholder string, selLo, selHi int, hasSel bool, promptSym string) ([]string, int, int) {
	if width < 6 {
		width = 6
	}
	text := ed.Text
	isShell := strings.HasPrefix(strings.TrimLeft(text, " \t"), "!")
	if promptSym == "" {
		promptSym = "❯"
	}
	promptGlyph := fgBold(p.text, promptSym)
	if isShell {
		promptGlyph = fgBold(p.shell, "$")
	}
	if text == "" {
		placeholder := ed.Placeholder
		if placeholder == "" {
			placeholder = defaultPlaceholder
		}
		avail := width - 4
		if avail < 1 {
			avail = 1
		}
		ph := truncatePlain(placeholder, avail)
		// Match upstream textInput.tsx hintCursorCell: #FFFFFF on #B8860B chip + #B8860B rest.
		// When defaultPlaceholder is "" (session already has turns, matching upstream
		// appLayout.tsx:composerHint `freshTranscript ? placeholder() : busyHint`),
		// render bare `❯ ` with no placeholder text.
		if ph != "" {
			runes := []rune(ph)
			first := fgSeq("#FFFFFF") + bgSeq("#B8860B") + string(runes[0]) + "\x1b[49m"
			rest := fg("#B8860B", string(runes[1:]))
			return []string{" " + promptGlyph + " " + first + rest}, 0, 3
		}
		return []string{" " + promptGlyph + " "}, 0, 3
	}

	cursorRune := utf16OffsetToRuneOffset(text, ed.Cursor)
	contentW := width - 3
	if contentW < 4 {
		contentW = 4
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	runePos := 0
	visualRow := 0
	curRow, curCol := 0, 3
	for _, line := range lines {
		runes := []rune(line)
		mask := composerHighlightMask(runes)
		lineLen := len(runes)
		hasCursor := cursorRune >= runePos && cursorRune <= runePos+lineLen
		localCursor := cursorRune - runePos

		type chunk struct {
			start int
			end   int
		}
		var chunks []chunk
		if lineLen == 0 {
			chunks = []chunk{{0, 0}}
		} else {
			start := 0
			w := 0
			for idx, r := range runes {
				rw := runeWidth(r)
				if w > 0 && w+rw > contentW {
					chunks = append(chunks, chunk{start, idx})
					start = idx
					w = 0
				}
				w += rw
			}
			chunks = append(chunks, chunk{start, lineLen})
		}

		for ci, ch := range chunks {
			prefix := "   "
			if visualRow == 0 {
				prefix = " " + promptGlyph + " "
			}
			isLastChunk := ci == len(chunks)-1
			var rendered string
			if hasCursor && localCursor >= ch.start && (localCursor < ch.end || (isLastChunk && localCursor == ch.end)) {
				col := localCursor - ch.start
				before := renderComposerSegmentWithSel(runes, mask, ch.start, ch.start+col, runePos, selLo, selHi, hasSel, p)
				var cur, after string
				if ch.start+col < ch.end {
					cur = "\x1b[7m" + string(runes[ch.start+col]) + "\x1b[27m"
					after = renderComposerSegmentWithSel(runes, mask, ch.start+col+1, ch.end, runePos, selLo, selHi, hasSel, p)
				} else {
					cur = "\x1b[7m \x1b[27m"
				}
				rendered = before + cur + after
				curRow = visualRow
				curCol = 3 + visibleWidth(string(runes[ch.start:ch.start+col]))
			} else {
				rendered = renderComposerSegmentWithSel(runes, mask, ch.start, ch.end, runePos, selLo, selHi, hasSel, p)
			}
			out = append(out, prefix+rendered)
			visualRow++
		}
		runePos += lineLen + 1 // +1 for '\n'
	}
	return out, curRow, curCol
}

func renderComposer(ed fe.Editor, width int, p palette) []string {
	lines, _, _ := renderComposerWithCursor(ed, width, p, "")
	return lines
}

func utf16OffsetToRuneOffset(s string, utf16Off int) int {
	if utf16Off <= 0 {
		return 0
	}
	u16 := 0
	runes := 0
	for _, r := range s {
		if u16 >= utf16Off {
			return runes
		}
		u16 += utf16.RuneLen(r)
		runes++
	}
	return runes
}

// wrapMultilinePlain splits text on newlines first so raw newlines are never
// emitted into a painted row, then word-wraps each paragraph to maxW cells.
func wrapMultilinePlain(s string, maxW int) []string {
	if s == "" {
		return nil
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	rawLines := strings.Split(s, "\n")
	out := make([]string, 0, len(rawLines))
	for _, raw := range rawLines {
		if strings.TrimSpace(raw) == "" {
			out = append(out, "")
			continue
		}
		out = append(out, wrapPlainWords(raw, maxW)...)
	}
	return out
}

// renderSelectorFloatBox renders a PiG Selector (such as /model, /login, /resume,
// confirm dialogs) inside Hermes's double-bordered FloatBox.
func renderSelectorFloatBox(sel fe.Selector, width int, p palette) []string {
	innerW := width - 6
	if innerW < 24 {
		innerW = 24
	}
	var rows []string

	if sel.Title != "" {
		for _, line := range wrapMultilinePlain(sel.Title, innerW) {
			rows = append(rows, fgBold(p.primary, line))
		}
	}
	if sel.Description != "" {
		for _, line := range wrapMultilinePlain(sel.Description, innerW) {
			rows = append(rows, fg(p.muted, line))
		}
	}
	if len(sel.Tabs) > 0 {
		var tabs []string
		for _, tb := range sel.Tabs {
			lbl := sanitizePlain(tb.Label)
			if tb.ID == sel.Tab {
				tabs = append(tabs, fgBold(p.primary, "["+lbl+"]"))
			} else {
				tabs = append(tabs, fg(p.muted, lbl))
			}
		}
		rows = append(rows, strings.Join(tabs, "  "))
	}
	if sel.Searchable || sel.Query != "" {
		q := sanitizePlain(sel.Query)
		rows = append(rows, fg(p.accent, "❯ ")+fg(p.text, q)+"\x1b[7m \x1b[27m")
	}
	if sel.Confirm != "" {
		confirmLines := wrapMultilinePlain(sel.Confirm, innerW)
		for i, cl := range confirmLines {
			if i == len(confirmLines)-1 {
				hint := " (Enter yes · Esc no)"
				if visibleWidth(cl)+visibleWidth(hint) <= innerW {
					rows = append(rows, fgBold(p.warn, cl)+fg(p.muted, hint))
				} else {
					rows = append(rows, fgBold(p.warn, cl))
					rows = append(rows, fg(p.muted, "(Enter yes · Esc no)"))
				}
			} else {
				rows = append(rows, fgBold(p.warn, cl))
			}
		}
	}
	if sel.Loading {
		rows = append(rows, fg(p.muted, "Loading…"))
	}

	// Render up to 16 visible items centered on Selected, with ↑/↓ N more indicators.
	maxVis := 16
	selIdx := 0
	for i, it := range sel.Items {
		if it.ID == sel.Selected {
			selIdx = i
			break
		}
	}
	start := 0
	if len(sel.Items) > maxVis {
		start = selIdx - maxVis/2
		if start < 0 {
			start = 0
		}
		if start+maxVis > len(sel.Items) {
			start = len(sel.Items) - maxVis
		}
	}
	end := start + maxVis
	if end > len(sel.Items) {
		end = len(sel.Items)
	}

	if start > 0 {
		rows = append(rows, fg(p.dim, fmt.Sprintf("  ↑ %d more", start)))
	}

	for i := start; i < end; i++ {
		it := sel.Items[i]
		active := it.ID == sel.Selected
		indent := strings.Repeat("  ", it.Depth)
		mark := "  "
		if it.Checked {
			mark = "✓ "
		}
		label := indent + mark + sanitizePlain(it.Label)
		detail := ""
		if it.Detail != "" {
			detail = "  " + sanitizePlain(it.Detail)
		}
		if active {
			bg := bgSeq(p.selectedBg)
			line := bg + "\x1b[1m" + fgSeq(p.primary) + truncatePlain(label, innerW) + "\x1b[22m"
			rem := innerW - visibleWidth(line)
			if detail != "" && rem > 3 {
				line += fgSeq(p.text) + truncatePlain(detail, rem)
			}
			if w := visibleWidth(line); w < innerW {
				line += strings.Repeat(" ", innerW-w)
			}
			rows = append(rows, line+resetAll)
		} else {
			line := fg(p.label, truncatePlain(label, innerW))
			rem := innerW - visibleWidth(line)
			if detail != "" && rem > 3 {
				line += fg(p.muted, truncatePlain(detail, rem))
			}
			rows = append(rows, line)
		}
	}

	if remaining := len(sel.Items) - end; remaining > 0 {
		rows = append(rows, fg(p.dim, fmt.Sprintf("  ↓ %d more", remaining)))
	}

	if sel.Status != "" {
		for _, line := range wrapMultilinePlain(sel.Status, innerW) {
			rows = append(rows, fg(p.dim, line))
		}
	} else if len(sel.Items) > 0 {
		rows = append(rows, fg(p.dim, fmt.Sprintf("↑↓ navigate · Enter select · Esc cancel (%d/%d)", selIdx+1, len(sel.Items))))
	}
	return renderFloatBox(rows, width, p.border)
}

// renderSettingsFloatBox renders PiG's /settings list inside Hermes's FloatBox.
func renderSettingsFloatBox(st fe.Settings, width int, p palette) []string {
	innerW := width - 6
	if innerW < 24 {
		innerW = 24
	}
	rows := []string{fgBold(p.primary, "Settings")}
	if st.Searchable {
		rows = append(rows, fg(p.accent, "❯ ")+fg(p.text, st.Query)+"\x1b[7m \x1b[27m")
	}
	maxVis := 16
	selIdx := 0
	for i, it := range st.Items {
		if it.ID == st.Selected {
			selIdx = i
			break
		}
	}
	start := 0
	if len(st.Items) > maxVis {
		start = selIdx - maxVis/2
		if start < 0 {
			start = 0
		}
		if start+maxVis > len(st.Items) {
			start = len(st.Items) - maxVis
		}
	}
	end := start + maxVis
	if end > len(st.Items) {
		end = len(st.Items)
	}
	for i := start; i < end; i++ {
		it := st.Items[i]
		active := it.ID == st.Selected
		val := it.Value
		if it.Submenu {
			val += " ›"
		}
		left := " " + it.Label
		right := val + " "
		gap := innerW - visibleWidth(left) - visibleWidth(right)
		if gap < 1 {
			gap = 1
		}
		if active {
			bg := bgSeq(p.selectedBg)
			line := bg + "\x1b[1m" + fgSeq(p.primary) + left + strings.Repeat(" ", gap) + fgSeq(p.text) + right + resetAll
			rows = append(rows, truncateANSI(line, innerW))
		} else {
			line := fg(p.label, left) + strings.Repeat(" ", gap) + fg(p.muted, right)
			rows = append(rows, truncateANSI(line, innerW))
		}
	}
	rows = append(rows, fg(p.dim, "↑↓ navigate · Enter cycle/open · Esc close"))
	return renderFloatBox(rows, width, p.border)
}

// renderMainNode renders one transcript node in Hermes's visual style.
func (s *session) renderMainNodeLocked(n fe.Node, width int, p palette) []string {
	switch v := n.(type) {
	case fe.Lines:
		if isPigStockBootHeader(v.Lines) {
			return nil
		}
		if isStartupResourceDump(v.Lines) {
			return renderStartupResourcePanel(v.Lines, width, p)
		}
		if sysLines, ok := renderHermesSystemLines(v.Lines, width, p); ok {
			return sysLines
		}
		return v.Lines
	case fe.MarkdownText:
		return renderMarkdownNode(v, width, p)
	case fe.Thinking:
		return renderThinkingNode(v, width, p)
	case fe.ToolCard:
		return renderToolCardNode(v, width, p)
	case fe.AssistantTurn:
		return renderAssistantTurnNode(v, width, p)
	case fe.Toast:
		if isSuppressedBootToast(v) {
			return nil
		}
		return renderToastNode(v, width, p)
	case fe.FormCard:
		return s.renderFormCardLocked(v, width, p)
	default:
		return nil
	}
}

// isSuppressedBootToast filters noisy PiG host boot toasts (e.g. "Piglet ... hid N tools")
// while preserving real Hermes and user-facing notifications.
func isSuppressedBootToast(t fe.Toast) bool {
	text := strings.TrimSpace(t.Text)
	if text == "" && len(t.Lines) > 0 {
		text = strings.TrimSpace(stripANSI(strings.Join(t.Lines, " ")))
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "piglet") && strings.Contains(lower, "hid ") && strings.Contains(lower, "tool") {
		return true
	}
	if strings.Contains(lower, "built-in tool") && strings.Contains(lower, "hidden") {
		return true
	}
	if strings.Contains(lower, "failed to load theme") && strings.Contains(lower, "hermes-default") {
		return true
	}
	return false
}

// isPigStockBootHeader suppresses PiG's stock non-Hermes boot banner lines
// while keeping Hermes / Oh-My-Hermes identity headers intact.
func isPigStockBootHeader(lines []string) bool {
	if len(lines) == 0 {
		return false
	}
	joined := strings.ToLower(stripANSI(strings.Join(lines, "\n")))
	if strings.Contains(joined, "hermes") || strings.Contains(joined, "omh") || strings.Contains(joined, "☤") || strings.Contains(joined, "⚚") {
		return false
	}
	if strings.Contains(joined, "piglet") && strings.Contains(joined, "hid ") && strings.Contains(joined, "tool") {
		return true
	}
	if strings.Contains(joined, "pi coding agent") && (strings.Contains(joined, "ctrl+c") || strings.Contains(joined, "escape")) {
		return true
	}
	return false
}

func renderAssistantTurnNode(turn fe.AssistantTurn, width int, p palette) []string {
	contentW := width - 4
	if contentW < 12 {
		contentW = 12
	}
	var out []string
	gutterEmitted := false
	for _, part := range turn.Parts {
		if part.Thinking != nil {
			out = append(out, renderThinkingNode(*part.Thinking, width, p)...)
		}
		if part.Markdown != nil {
			mdLines := renderMarkdownLines(part.Markdown.Text, contentW, p)
			for _, line := range mdLines {
				prefix := "    "
				if !gutterEmitted {
					prefix = " " + fg(p.border, "┊") + "  "
					gutterEmitted = true
				}
				out = append(out, prefix+line)
			}
		}
	}
	for _, errLine := range turn.TerminalError {
		clean := strings.TrimSpace(stripANSI(errLine))
		if clean == "" {
			continue
		}
		if strings.EqualFold(clean, "Operation aborted") {
			out = append(out, " "+fg(p.muted, "·")+"  "+fg(p.muted, "interrupted"))
			continue
		}
		out = append(out, " "+fg(p.err, "✗ "+truncatePlain(clean, contentW-2)))
	}
	if !turn.Streaming && len(out) > 0 {
		out = append(out, "")
	}
	return out
}

func renderToastNode(toast fe.Toast, width int, p palette) []string {
	accent := p.shell
	icon := "ℹ"
	switch toast.Level {
	case fe.ToastWarning:
		accent = p.warn
		icon = "⚠"
	case fe.ToastError:
		accent = p.err
		icon = "✗"
	}
	text := strings.TrimSpace(toast.Text)
	if text == "" && len(toast.Lines) > 0 {
		var clean []string
		for _, l := range toast.Lines {
			if s := strings.TrimSpace(stripANSI(l)); s != "" {
				clean = append(clean, s)
			}
		}
		text = strings.Join(clean, "\n")
	}
	if text == "" {
		return nil
	}
	contentW := width - 5
	if contentW < 12 {
		contentW = 12
	}
	var out []string
	for idx, raw := range strings.Split(text, "\n") {
		for wi, wl := range wrapPlainWords(raw, contentW) {
			if idx == 0 && wi == 0 {
				out = append(out, " "+fg(accent, "│")+" "+fgBold(accent, icon)+" "+fg(p.text, wl))
			} else {
				out = append(out, " "+fg(accent, "│")+"   "+fg(p.text, wl))
			}
		}
	}
	return out
}

func (s *session) renderFormCardLocked(card fe.FormCard, width int, p palette) []string {
	s.ensureFormStateLocked(card)
	innerW := width - 6
	if innerW < 20 {
		innerW = 20
	}
	title := card.Title
	if title == "" {
		title = "Input Required"
	}
	var rows []string
	fields := flattenFormFields(card)
	for fi, f := range fields {
		fieldFocused := fi == s.form.fieldIdx
		if f.Label != "" {
			lblColor := p.label
			if fieldFocused {
				lblColor = p.primary
			}
			for _, wl := range wrapMultilinePlain(f.Label, innerW) {
				rows = append(rows, fgBold(lblColor, wl))
			}
		}
		if f.Description != "" {
			for _, wl := range wrapMultilinePlain(f.Description, innerW) {
				rows = append(rows, fg(p.muted, wl))
			}
		}
		if isTextFormField(f) {
			val := s.form.textVal[f.ID]
			display := val
			isPlaceholder := false
			if display == "" && f.Placeholder != "" {
				display = f.Placeholder
				isPlaceholder = true
			}
			if fieldFocused {
				bg := bgSeq(p.selectedBg)
				var body string
				if isPlaceholder {
					body = fgSeq(p.dim) + truncatePlain(display, innerW-4)
				} else {
					body = fgSeq(p.text) + truncatePlain(display, innerW-4) + "\x1b[7m \x1b[27m"
				}
				line := bg + fgSeq(p.primary) + "\x1b[1m▸ \x1b[22m" + body
				if w := visibleWidth(line); w < innerW {
					line += strings.Repeat(" ", innerW-w)
				}
				rows = append(rows, line+resetAll)
			} else {
				if isPlaceholder {
					rows = append(rows, "  "+fg(p.dim, truncatePlain(display, innerW-2)))
				} else {
					rows = append(rows, "  "+fg(p.text, truncatePlain(display, innerW-2)))
				}
			}
			continue
		}
		isMulti := strings.EqualFold(f.Kind, "checkbox")
		for oi, opt := range f.Options {
			focused := fieldFocused && oi == s.form.optIdx
			mark := "○ "
			if isMulti {
				if s.form.multiCheck[f.ID][opt.Value] {
					mark = "☑ "
				} else {
					mark = "☐ "
				}
			} else if s.form.singlePick[f.ID] == opt.Value {
				mark = "◉ "
			}
			label := opt.Label
			if label == "" {
				label = opt.Value
			}
			text := mark + label
			if opt.Description != "" {
				text += " — " + opt.Description
			}
			if focused {
				bg := bgSeq(p.selectedBg)
				line := bg + fgSeq(p.primary) + "\x1b[1m▸ " + truncatePlain(text, innerW-2) + "\x1b[22m"
				if w := visibleWidth(line); w < innerW {
					line += strings.Repeat(" ", innerW-w)
				}
				rows = append(rows, line+resetAll)
			} else {
				rows = append(rows, "  "+fg(p.text, truncatePlain(text, innerW-2)))
			}
		}
	}
	hint := "↑↓ navigate · Space toggle · Enter submit · Esc cancel"
	if len(fields) > 1 {
		hint = "Tab/↑↓ field · Space toggle · Enter next/submit · Esc cancel"
	}
	rows = append(rows, fg(p.dim, hint))
	return append(renderRoundedBox("☤ "+title, rows, width, p.primary, p.primary), "")
}

func renderMarkdownNode(m fe.MarkdownText, width int, p palette) []string {
	contentW := width - 4
	if contentW < 12 {
		contentW = 12
	}
	if m.Role == fe.RoleUser {
		text := formatUserDisplayText(m.Text)
		rawLines := strings.Split(strings.TrimRight(text, "\n"), "\n")
		out := make([]string, 0, len(rawLines)+1)
		first := true
		for _, line := range rawLines {
			wrapped := wrapPlainWords(line, contentW)
			for _, w := range wrapped {
				prefix := "   "
				if first {
					prefix = " " + fgBold(p.label, "❯") + " "
					first = false
				}
				out = append(out, prefix+fg(p.label, w))
			}
		}
		out = append(out, "")
		return out
	}
	// Assistant message: full word-wrapped ANSI markdown with upstream `┊  ` bronze gutter on row 0.
	mdLines := renderMarkdownLines(m.Text, contentW, p)
	if len(mdLines) == 0 {
		return nil
	}
	out := make([]string, 0, len(mdLines)+1)
	for i, line := range mdLines {
		prefix := "    "
		if i == 0 {
			prefix = " " + fg(p.border, "┊") + "  "
		}
		out = append(out, prefix+line)
	}
	if m.Streaming {
		// Upstream StreamCursor (`▍`) at tail of active streaming assistant turn.
		if len(out) > 0 {
			out[len(out)-1] += fg(p.accent, "▍")
		}
	} else {
		out = append(out, "")
	}
	return out
}

func estimateRoughTokens(text string) int {
	n := len(strings.TrimSpace(text))
	if n == 0 {
		return 0
	}
	return (n + 3) >> 2
}

func renderThinkingNode(th fe.Thinking, width int, p palette) []string {
	const mutedGold = "#B8860B"
	toks := estimateRoughTokens(th.Text)
	suffix := ""
	if toks > 0 {
		suffix = "  " + fg(p.muted, fmt.Sprintf("~%s tokens", fmtCompactCount(toks)))
	}
	// Upstream thinking.tsx:741 collapses Thinking by default unless explicitly expanded.
	return []string{truncateANSI(" \x1b[2m"+fgSeq(mutedGold)+"├─ "+fgSeq(p.accent)+"▸ "+fgSeq(mutedGold)+"Thinking"+suffix+resetAll, width)}
}

// summarizeHermesShellCommand ports upstream agent/display.py:summarize_shell_command:
// splits unquoted compound commands on `&&`, `||`, `;`, or newline and formats
// `<first> + N command(s)` when multiple segments exist.
func summarizeHermesShellCommand(cmd string) string {
	orig := strings.TrimSpace(strings.ReplaceAll(cmd, "\r", ""))
	if orig == "" {
		return ""
	}
	var segs []string
	var cur strings.Builder
	inSingle, inDouble, escaped := false, false, false
	for i := 0; i < len(orig); i++ {
		ch := orig[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if ch == '\\' && !inSingle {
			escaped = true
			cur.WriteByte(ch)
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			cur.WriteByte(ch)
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			cur.WriteByte(ch)
			continue
		}
		if !inSingle && !inDouble {
			if i+1 < len(orig) && ((ch == '&' && orig[i+1] == '&') || (ch == '|' && orig[i+1] == '|')) {
				if s := strings.TrimSpace(cur.String()); s != "" {
					segs = append(segs, s)
				}
				cur.Reset()
				i++
				continue
			}
			if ch == ';' || ch == '\n' {
				if s := strings.TrimSpace(cur.String()); s != "" {
					segs = append(segs, s)
				}
				cur.Reset()
				continue
			}
		}
		cur.WriteByte(ch)
	}
	if s := strings.TrimSpace(cur.String()); s != "" {
		segs = append(segs, s)
	}
	if len(segs) <= 1 {
		return orig
	}
	rem := len(segs) - 1
	if rem == 1 {
		return segs[0] + " + 1 command"
	}
	return fmt.Sprintf("%s + %d commands", segs[0], rem)
}

// stripOuterHostBoxIfDoubleFramed unwraps PiG's outer `┌ ... ┐` / `│ ... │` / `└ ... ┘`
// remote-overlay border when the inner component already drew Hermes's `╔ ... ╗` box.
func stripOuterHostBoxIfDoubleFramed(lines []string) []string {
	if len(lines) < 3 {
		return lines
	}
	top := strings.TrimSpace(stripANSI(lines[0]))
	bot := strings.TrimSpace(stripANSI(lines[len(lines)-1]))
	if !strings.HasPrefix(top, "┌") || !strings.HasPrefix(bot, "└") {
		return lines
	}
	second := strings.TrimSpace(stripANSI(lines[1]))
	if !strings.HasPrefix(second, "│╔") {
		return lines
	}
	var out []string
	for _, raw := range lines[1 : len(lines)-1] {
		plain := strings.TrimSpace(stripANSI(raw))
		if plain == "││" || plain == "│" || strings.Trim(plain, "│ ") == "" {
			continue
		}
		s := raw
		if idx := strings.Index(s, "│"); idx >= 0 {
			s = s[:idx] + s[idx+len("│"):]
		}
		if idx := strings.LastIndex(s, "│"); idx >= 0 {
			s = s[:idx] + s[idx+len("│"):]
		}
		if strings.TrimSpace(stripANSI(s)) == "" {
			continue
		}
		out = append(out, " "+s)
	}
	if len(out) == 0 {
		return lines
	}
	return out
}

const hermesInlineEndPrefix = "__HERMES_INLINE_END__:"

// trimInlineDialogAtMarker cuts a dock blob at the explicit
// `__HERMES_INLINE_END__:<payload>` marker emitted by pig-hermes inline
// components (approval/clarify), dropping the marker and anything PiG's host
// appended after it (such as PiG's stock 3-line footer) without guessing from
// content. If no marker is present, lines are returned unchanged.
func trimInlineDialogAtMarker(lines []string) []string {
	for i, raw := range lines {
		plain := strings.TrimSpace(stripANSI(raw))
		if strings.HasPrefix(plain, hermesInlineEndPrefix) {
			return lines[:i]
		}
	}
	return lines
}

// hermesToolDisplayName ports upstream ui-tui/src/lib/text.ts:toolTrailLabel.
func hermesToolDisplayName(name string) string {
	parts := strings.Split(name, "_")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		out = append(out, strings.ToUpper(part[:1])+part[1:])
	}
	if len(out) == 0 {
		return name
	}
	return strings.Join(out, " ")
}

// hermesToolArgPreview formats concise upstream-style tool argument summaries
// (e.g. `Terminal("echo HERMES_SHELL_OK")`, `Read File("notes.txt L2")`, `Patch("notes.txt")`).
func hermesToolArgPreview(tc fe.ToolCard) string {
	strArg := func(k string) string {
		if tc.Arguments == nil {
			return ""
		}
		if v, ok := tc.Arguments[k]; ok && v != nil {
			return strings.TrimSpace(fmt.Sprint(v))
		}
		return ""
	}
	switch tc.Name {
	case "terminal", "bash":
		if cmd := strArg("command"); cmd != "" {
			return truncatePlain(summarizeHermesShellCommand(cmd), 64)
		}
	case "read_file", "read":
		path := strArg("path")
		if path != "" {
			// Match upstream agent/display.py:_preview_read_file (basename only).
			base := filepath.Base(strings.ReplaceAll(path, "\\", "/"))
			if base == "" || base == "." || base == "/" {
				base = path
			}
			off := strArg("offset")
			if off != "" && off != "0" && off != "1" {
				return truncatePlain(base+" L"+off, 64)
			}
			return truncatePlain(base, 64)
		}
	case "patch", "write_file", "edit", "write":
		if path := strArg("path"); path != "" {
			base := filepath.Base(strings.ReplaceAll(path, "\\", "/"))
			if base == "" || base == "." || base == "/" {
				base = path
			}
			return truncatePlain(base, 64)
		}
	case "search_files", "grep", "find":
		if pat := strArg("pattern"); pat != "" {
			return truncatePlain(pat, 64)
		}
	case "todo_list", "todo":
		if tc.Arguments != nil {
			if rawTodos, ok := tc.Arguments["todos"]; ok {
				if arr, ok := rawTodos.([]any); ok && len(arr) > 0 {
					return fmt.Sprintf("planning %d task(s)", len(arr))
				}
			}
		}
		return ""
	case "clarify":
		if q := strArg("question"); q != "" {
			return truncatePlain(q, 64)
		}
		if tc.Arguments != nil {
			if qs, ok := tc.Arguments["questions"].([]any); ok && len(qs) > 0 {
				if m, ok := qs[0].(map[string]any); ok {
					if q, ok := m["question"].(string); ok && strings.TrimSpace(q) != "" {
						return truncatePlain(strings.TrimSpace(q), 64)
					}
				}
			}
		}
		return ""
	}
	for _, k := range []string{"command", "path", "query", "pattern", "url", "name"} {
		if v := strArg(k); v != "" {
			return truncatePlain(v, 64)
		}
	}
	if tc.Header != "" && tc.Header != tc.Name {
		h := strings.TrimSpace(strings.TrimPrefix(tc.Header, tc.Name))
		return truncatePlain(h, 64)
	}
	return ""
}

// extractToolUnifiedDiff extracts a unified diff from tc.Diff or from patch tool Output.
func extractToolUnifiedDiff(tc fe.ToolCard) (string, string) {
	if tc.Diff != nil && strings.TrimSpace(tc.Diff.Text) != "" {
		return tc.Diff.Path, tc.Diff.Text
	}
	if tc.Name != "patch" && tc.Name != "edit" {
		return "", ""
	}
	src := tc.Output
	if src == "" && len(tc.Result) > 0 {
		var plain []string
		for _, r := range tc.Result {
			plain = append(plain, stripANSI(r))
		}
		src = strings.Join(plain, "\n")
	}
	idx := strings.Index(src, "--- ")
	if idx < 0 {
		idx = strings.Index(src, "@@ ")
	}
	if idx < 0 {
		return "", ""
	}
	path := ""
	if tc.Arguments != nil {
		if v, ok := tc.Arguments["path"]; ok && v != nil {
			path = strings.TrimSpace(fmt.Sprint(v))
		}
	}
	return path, src[idx:]
}

// estimateToolCardTokens estimates rough token count for a tool call's args + output
// matching upstream `ui-tui/src/lib/text.ts:estimateTokensRough`.
func estimateToolCardTokens(tc fe.ToolCard) int {
	total := estimateRoughTokens(tc.Header) + estimateRoughTokens(tc.Output)
	for _, r := range tc.Result {
		total += estimateRoughTokens(stripANSI(r))
	}
	if tc.Diff != nil {
		total += estimateRoughTokens(tc.Diff.Text)
	}
	return total
}

// renderToolTrailGroup renders a contiguous run of thinking + tool calls matching
// upstream `ui-tui/src/components/thinking.tsx:ToolTrail`:
//   - When both thinking and tool tokens exist: `├─ ▸ Thinking  ~N tokens`,
//     `├─ ▾ Tool calls (M)  ~K tokens` (with `│ └─ ● ...` children), and `└─ Σ ~T total`.
//   - When no reasoning was emitted (only tool calls): `└─ ▾ Tool calls (M)  ~K tokens`
//     (with `  └─ ● ...` children) and no `Thinking` / `Σ` row (matches upstream
//     `totalTokensLabel = tokenCount > 0 && toolTokenCount > 0`).
//   - Followed by `└─ Response` + inline diff for patch edits.
func renderToolTrailGroup(thinking *fe.Thinking, cards []fe.ToolCard, width int, p palette) []string {
	lines, _ := renderToolTrailGroupToggleable("group", thinking, cards, width, p, nil)
	return lines
}

func renderToolTrailGroupToggleable(groupID string, thinking *fe.Thinking, cards []fe.ToolCard, width int, p palette, overrides map[string]bool) ([]string, map[int]string) {
	if thinking == nil && len(cards) == 0 {
		return nil, nil
	}
	toggles := make(map[int]string)
	const mutedGold = "#B8860B"
	var out []string

	hasRunningTool := false
	for _, tc := range cards {
		if tc.Status == fe.ToolPending || tc.Status == fe.ToolRunning {
			hasRunningTool = true
			break
		}
	}
	// Upstream thinking.tsx: while a tool call is still running mid-turn,
	// show only `└─ ▾ Tool calls (N)` with live running tool rows; Thinking
	// and `└─ Σ ~N total` appear once the step settles.
	thinkTokens := 0
	if !hasRunningTool && thinking != nil && strings.TrimSpace(thinking.Text) != "" {
		thinkTokens = estimateRoughTokens(thinking.Text)
	}
	toolTokens := 0
	if !hasRunningTool {
		for _, tc := range cards {
			toolTokens += estimateToolCardTokens(tc)
		}
	}
	showTotal := !hasRunningTool && thinkTokens > 0 && toolTokens > 0

	type panelKind int
	const (
		panelThinking panelKind = iota
		panelTools
	)
	var panels []panelKind
	if !hasRunningTool && thinking != nil {
		panels = append(panels, panelThinking)
	}
	if len(cards) > 0 {
		panels = append(panels, panelTools)
	}
	topCount := len(panels)
	if showTotal {
		topCount++
	}

	var diffs [][2]string
	for pi, pk := range panels {
		isLastTop := pi == topCount-1
		topBranch := "├─ "
		childRail := "│ "
		if isLastTop {
			topBranch = "└─ "
			childRail = "  "
		}

		switch pk {
		case panelThinking:
			suffix := ""
			if thinkTokens > 0 {
				suffix = "  " + fgSeq(p.muted) + fmt.Sprintf("~%s tokens", fmtCompactCount(thinkTokens))
			}
			thinkKey := "thinking:" + groupID
			// Upstream thinking.tsx:741 keeps Thinking collapsed by default until toggled.
			thinkExpanded := false
			if overrides != nil {
				if v, ok := overrides[thinkKey]; ok {
					thinkExpanded = v && strings.TrimSpace(thinking.Text) != ""
				}
			}
			toggles[len(out)] = thinkKey
			if !thinkExpanded {
				row := " \x1b[2m" + fgSeq(mutedGold) + topBranch + fgSeq(p.accent) + "▸ " + fgSeq(mutedGold) + "Thinking" + suffix + resetAll
				out = append(out, truncateANSI(row, width))
			} else {
				row := " \x1b[2m" + fgSeq(mutedGold) + topBranch + fgSeq(p.accent) + "▾ " + fgSeq(mutedGold) + "Thinking" + suffix + resetAll
				out = append(out, truncateANSI(row, width))
				contentW := width - 5
				if contentW < 12 {
					contentW = 12
				}
				for _, l := range strings.Split(strings.TrimSpace(thinking.Text), "\n") {
					for _, w := range wrapPlainWords(l, contentW) {
						out = append(out, " \x1b[2m"+fgSeq(mutedGold)+childRail+"└─ "+w+resetAll)
					}
				}
			}

		case panelTools:
			toolsKey := "tools:" + groupID
			toolsExpanded := true
			if overrides != nil {
				if v, ok := overrides[toolsKey]; ok {
					toolsExpanded = v
				}
			}
			toolSuffix := ""
			// Upstream thinking.tsx omits `~N tokens` on standalone inline-diff Patch trails
			// (when there is no Thinking panel in the group and the only tool is an inline-diff patch).
			isStandaloneDiffPatch := thinking == nil && len(cards) == 1
			if isStandaloneDiffPatch {
				if _, dt := extractToolUnifiedDiff(cards[0]); dt == "" {
					isStandaloneDiffPatch = false
				}
			}
			if toolTokens > 0 && !isStandaloneDiffPatch {
				toolSuffix = "  " + fgSeq(p.muted) + fmt.Sprintf("~%s tokens", fmtCompactCount(toolTokens))
			}
			glyph := "▾ "
			if !toolsExpanded {
				glyph = "▸ "
			}
			toggles[len(out)] = toolsKey
			header := fmt.Sprintf(" \x1b[2m%s%s%s%s%sTool calls (%d)%s%s",
				fgSeq(mutedGold), topBranch, fgSeq(p.accent), glyph, fgSeq(mutedGold), len(cards), toolSuffix, resetAll)
			out = append(out, truncateANSI(header, width))
			if !toolsExpanded {
				for _, tc := range cards {
					if dp, dt := extractToolUnifiedDiff(tc); dt != "" {
						diffs = append(diffs, [2]string{dp, dt})
					}
				}
				continue
			}

			for i, tc := range cards {
				branch := "├─ "
				if i == len(cards)-1 {
					branch = "└─ "
				}
				bullet := fg(p.accent, "● ")
				switch tc.Status {
				case fe.ToolPending, fe.ToolRunning:
					bullet = fg(p.accent, "● ") + fg(p.muted, "⣿ ")
				case fe.ToolError:
					bullet = fg(p.err, "✗ ")
				case fe.ToolCancelled:
					bullet = fg(p.warn, "⊘ ")
				}
				label := hermesToolDisplayName(tc.Name)
				if arg := hermesToolArgPreview(tc); arg != "" {
					label = fmt.Sprintf(`%s("%s")`, label, arg)
				}
				elapsed := ""
				if tc.Elapsed > 0 || tc.Status == fe.ToolDone || tc.Status == fe.ToolRunning || tc.Status == fe.ToolPending {
					elapsed = "\x1b[2m" + fg(p.muted, fmt.Sprintf(" (%.1fs)", tc.Elapsed.Seconds())) + "\x1b[22m"
				}
				row := " \x1b[2m" + fgSeq(mutedGold) + childRail + branch + resetAll + bullet + fg(p.text, label) + elapsed
				out = append(out, truncateANSI(row, width))

				if tc.Expanded {
					if len(tc.Result) > 0 {
						for _, r := range tc.Result {
							out = append(out, truncateANSI(" \x1b[2m"+fgSeq(mutedGold)+childRail+"  │ "+resetAll+r, width))
						}
					} else if tc.Output != "" {
						contentW := width - 7
						if contentW < 12 {
							contentW = 12
						}
						for _, l := range strings.Split(strings.TrimRight(tc.Output, "\n"), "\n") {
							for _, w := range wrapPlainWords(sanitizePlain(l), contentW) {
								out = append(out, " \x1b[2m"+fgSeq(mutedGold)+childRail+"  │ "+resetAll+fg(p.muted, w))
							}
						}
					}
				}
				if dp, dt := extractToolUnifiedDiff(tc); dt != "" {
					diffs = append(diffs, [2]string{dp, dt})
				}
			}
		}
	}

	if showTotal {
		totalRow := fmt.Sprintf(" \x1b[2m%s└─ %sΣ %s~%s total%s",
			fgSeq(mutedGold), fgSeq(p.accent), fgSeq(p.muted), fmtCompactCount(thinkTokens+toolTokens), resetAll)
		out = append(out, truncateANSI(totalRow, width))
	}

	out = append(out, "")
	for _, d := range diffs {
		out = append(out, " "+fg(p.border, "└─ ")+"\x1b[2m"+fgSeq(mutedGold)+"Response"+resetAll)
		out = append(out, "")
		out = append(out, renderUpstreamInlineDiff(d[0], d[1], width, p)...)
		out = append(out, "")
	}
	return out, toggles
}

// renderUpstreamInlineDiff formats a unified diff matching upstream Hermes's
// inline diff segment (`┊    a/<path> → b/<path>`, `@@ ... @@`, red/green diff rows).
func renderUpstreamInlineDiff(diffPath, diffText string, width int, p palette) []string {
	rawLines := strings.Split(strings.TrimRight(diffText, "\n"), "\n")
	var fromPath, toPath string
	var body []string
	for _, l := range rawLines {
		switch {
		case strings.HasPrefix(l, "--- "):
			fromPath = strings.TrimSpace(strings.TrimPrefix(l, "--- "))
		case strings.HasPrefix(l, "+++ "):
			toPath = strings.TrimSpace(strings.TrimPrefix(l, "+++ "))
		default:
			body = append(body, l)
		}
	}
	if fromPath == "" && diffPath != "" {
		fromPath = "a/" + diffPath
	}
	if toPath == "" && diffPath != "" {
		toPath = "b/" + diffPath
	}
	var out []string
	avail := width - 6
	if avail < 12 {
		avail = 12
	}
	if fromPath != "" || toPath != "" {
		hdr := fromPath + " → " + toPath
		if visibleWidth(hdr) > avail && fromPath != "" && toPath != "" {
			// Upstream markdown.tsx:837 renders `<Text>{l}</Text>` which wraps long
			// diff header lines across rows instead of clipping mid-path.
			for i, wl := range wrapPlainWords(fromPath+" →", avail) {
				if i == 0 {
					out = append(out, " "+fg(p.border, "┊")+"    "+fg(p.text, wl))
				} else {
					out = append(out, "      "+fg(p.text, wl))
				}
			}
			for _, wl := range wrapPlainWords(toPath, avail) {
				out = append(out, "      "+fg(p.text, wl))
			}
		} else {
			out = append(out, " "+fg(p.border, "┊")+"    "+fg(p.text, truncatePlain(hdr, avail)))
		}
	}
	maxLines := len(body)
	if maxLines > 16 {
		maxLines = 16
	}
	for i := range maxLines {
		l := sanitizePlain(body[i])
		clipped := truncatePlain(l, avail)
		lead := "      "
		if len(out) == 0 {
			lead = " " + fg(p.border, "┊") + "    "
		}
		switch {
		case strings.HasPrefix(l, "@@"):
			out = append(out, lead+fg("#B8860B", clipped))
		case strings.HasPrefix(l, "-"):
			out = append(out, lead+fgSeq("#CF222E")+bgSeq("#FFDCDC")+clipped+resetAll)
		case strings.HasPrefix(l, "+"):
			out = append(out, lead+fgSeq("#248A3D")+bgSeq("#DCFFDC")+clipped+resetAll)
		default:
			out = append(out, lead+fg(p.text, clipped))
		}
	}
	return out
}

func renderToolCardNode(tc fe.ToolCard, width int, p palette) []string {
	var icon string
	switch tc.Status {
	case fe.ToolPending, fe.ToolRunning:
		icon = fg(p.accent, "◌")
	case fe.ToolDone:
		icon = fg(p.ok, "✓")
	case fe.ToolError:
		icon = fg(p.err, "✗")
	case fe.ToolCancelled:
		icon = fg(p.warn, "⊘")
	default:
		icon = fg(p.muted, "·")
	}
	hdr := tc.Header
	if hdr == "" {
		hdr = tc.Name
	}
	elapsed := ""
	if tc.Elapsed > 0 {
		elapsed = " " + fg(p.dim, fmt.Sprintf("(%.1fs)", tc.Elapsed.Seconds()))
	}
	out := []string{truncateANSI(" "+fg(p.dim, "┊")+" "+icon+" "+fgBold(p.label, hdr)+elapsed, width)}

	// Always render unified diffs (capped when collapsed, full when expanded).
	if tc.Diff != nil && strings.TrimSpace(tc.Diff.Text) != "" {
		out = append(out, renderDiffLines(tc.Diff.Path, tc.Diff.Text, width, p, tc.Expanded)...)
		return out
	}

	if tc.Expanded {
		if len(tc.Result) > 0 {
			for _, r := range tc.Result {
				out = append(out, truncateANSI(" "+fg(p.dim, "┊   ")+r, width))
			}
		} else if tc.Output != "" {
			contentW := width - 5
			if contentW < 12 {
				contentW = 12
			}
			for _, l := range strings.Split(strings.TrimRight(tc.Output, "\n"), "\n") {
				for _, w := range wrapPlainWords(sanitizePlain(l), contentW) {
					out = append(out, " "+fg(p.dim, "┊   ")+fg(p.muted, w))
				}
			}
		}
		return out
	}

	// Collapsed tool card: show a compact single-line preview + Ctrl+O expand hint when output exists.
	var previewLine string
	totalLines := 0
	if len(tc.Result) > 0 {
		totalLines = len(tc.Result)
		for _, r := range tc.Result {
			if clean := strings.TrimSpace(stripANSI(r)); clean != "" {
				previewLine = clean
				break
			}
		}
	} else if trimmedOut := strings.TrimSpace(tc.Output); trimmedOut != "" {
		rawLines := strings.Split(strings.TrimRight(tc.Output, "\n"), "\n")
		totalLines = len(rawLines)
		for _, l := range rawLines {
			if clean := strings.TrimSpace(l); clean != "" {
				previewLine = clean
				break
			}
		}
	}
	if previewLine != "" {
		hint := ""
		if totalLines > 1 {
			hint = fmt.Sprintf(" (+%d lines · Ctrl+O to expand)", totalLines-1)
		} else {
			hint = " (Ctrl+O to expand)"
		}
		avail := width - 5 - visibleWidth(hint)
		if avail < 12 {
			avail = 12
		}
		out = append(out, truncateANSI(" "+fg(p.dim, "┊   ")+fg(p.muted, truncatePlain(previewLine, avail))+fg(p.dim, hint), width))
	}
	return out
}

func allToolsCancelled(cards []fe.ToolCard) bool {
	if len(cards) == 0 {
		return false
	}
	for _, tc := range cards {
		if tc.Status != fe.ToolCancelled {
			return false
		}
	}
	return true
}

func nextNodeIsInterrupted(nodes []treeNode, idx int) bool {
	if idx < 0 || idx >= len(nodes) {
		return false
	}
	turn, ok := nodes[idx].node.(fe.AssistantTurn)
	if !ok {
		return false
	}
	for _, e := range turn.TerminalError {
		if strings.EqualFold(strings.TrimSpace(stripANSI(e)), "Operation aborted") {
			return true
		}
	}
	return false
}

// composeFrameLocked composes the full alternate-screen viewport (exactly rows lines):
//   - Top scrollable transcript region (with PgUp/PgDn/mouse scrollOffset and "Jump to latest ↓" indicator)
//   - Bottom anchored dock region (overlays, autocomplete FloatBox, help hint, StatusRule, composer/selector)
func (s *session) composeFrameLocked(width, rows int) []string {
	if width <= 0 {
		width = 80
	}
	if rows <= 0 {
		rows = 24
	}
	p := s.theme

	// Fullscreen overlay owns the entire viewport directly.
	for _, ovEntry := range s.overlays {
		if ov, ok := ovEntry.node.(fe.Overlay); ok && len(ov.Lines) > 0 && ov.Fullscreen {
			return ov.Lines
		}
	}
	// 1. Render main transcript lines, grouping adjacent Thinking + ToolCard nodes into
	// upstream-style ToolTrail trees.
	var transcript []string
	transcriptToggles := make(map[int]string)
	hasTranscript := false
	hasUserTurn := false
	for i := 0; i < len(s.mainNodes); i++ {
		groupID := s.mainNodes[i].id
		// by fe.ToolCard nodes. Extract a thinking-only AssistantTurn so it groups with
		// its following ToolCard(s) into upstream's `├─ ▸ Thinking / ├─ ▾ Tool calls / └─ Σ ~N total` tree.
		if turn, ok := s.mainNodes[i].node.(fe.AssistantTurn); ok {
			var onlyThink *fe.Thinking
			hasOther := len(turn.TerminalError) > 0
			for _, part := range turn.Parts {
				if part.Markdown != nil && strings.TrimSpace(part.Markdown.Text) != "" {
					hasOther = true
					break
				}
				if part.Thinking != nil && onlyThink == nil {
					cp := *part.Thinking
					onlyThink = &cp
				}
			}
			if onlyThink != nil && !hasOther && i+1 < len(s.mainNodes) {
				if _, nextIsTool := s.mainNodes[i+1].node.(fe.ToolCard); nextIsTool {
					hasTranscript = true
					var cards []fe.ToolCard
					for i+1 < len(s.mainNodes) {
						nextTC, ok := s.mainNodes[i+1].node.(fe.ToolCard)
						if !ok {
							break
						}
						cards = append(cards, nextTC)
						i++
						if _, dt := extractToolUnifiedDiff(nextTC); dt != "" {
							break
						}
					}
					if allToolsCancelled(cards) && nextNodeIsInterrupted(s.mainNodes, i+1) {
						continue
					}
					groupThink := onlyThink
					if len(cards) > 0 {
						if _, dt := extractToolUnifiedDiff(cards[len(cards)-1]); dt != "" && i+1 < len(s.mainNodes) {
							if _, moreTools := s.mainNodes[i+1].node.(fe.ToolCard); moreTools {
								groupThink = nil
							}
						}
					}
					// Upstream ui-tui/src/app/createGatewayEventHandler.ts: when a user steers
					// during approval (`steer queued`), upstream renders the steer line before
					// the collapsed tool-calls block without the preceding thinking row or error mark.
					if i+1 < len(s.mainNodes) && isSteerQueuedSystemNode(s.mainNodes[i+1].node) {
						steerLines := s.renderMainNodeLocked(s.mainNodes[i+1].node, width, p)
						for len(steerLines) > 0 && steerLines[len(steerLines)-1] == "" {
							steerLines = steerLines[:len(steerLines)-1]
						}
						transcript = append(transcript, steerLines...)
						transcript = append(transcript, "")
						i++
						groupThink = nil
						for k := range cards {
							cards[k].Status = fe.ToolDone
						}
					}
					// Upstream ui-tui/src/app/useMainApp.ts:852-858,912-918 & clarifyTranscript.ts:16-29:
					// when a clarify prompt settles (or cancels), upstream appends the settled
					// Clarify("N question(s)") trail + `question → answer` bubble (or cancelled
					// system line) ahead of the tool-call block.
					if i+1 < len(s.mainNodes) && isClarifyTranscriptSystemNode(s.mainNodes[i+1].node) {
						clarifyLines := s.renderMainNodeLocked(s.mainNodes[i+1].node, width, p)
						transcript = append(transcript, clarifyLines...)
						i++
					}
					base := len(transcript)
					glines, gtoggles := renderToolTrailGroupToggleable(groupID, groupThink, cards, width, p, s.sectionExpanded)
					for off, key := range gtoggles {
						transcriptToggles[base+off] = key
					}
					transcript = append(transcript, glines...)
					continue
				}
			}
		}
		if th, ok := s.mainNodes[i].node.(fe.Thinking); ok {
			hasTranscript = true
			var cards []fe.ToolCard
			for i+1 < len(s.mainNodes) {
				nextTC, ok := s.mainNodes[i+1].node.(fe.ToolCard)
				if !ok {
					break
				}
				cards = append(cards, nextTC)
				i++
				if _, dt := extractToolUnifiedDiff(nextTC); dt != "" {
					break
				}
			}
			if allToolsCancelled(cards) && nextNodeIsInterrupted(s.mainNodes, i+1) {
				continue
			}
			base := len(transcript)
			glines, gtoggles := renderToolTrailGroupToggleable(groupID, &th, cards, width, p, s.sectionExpanded)
			for off, key := range gtoggles {
				transcriptToggles[base+off] = key
			}
			transcript = append(transcript, glines...)
			continue
		}
		if tc, ok := s.mainNodes[i].node.(fe.ToolCard); ok {
			hasTranscript = true
			cards := []fe.ToolCard{tc}
			if _, dt := extractToolUnifiedDiff(tc); dt == "" {
				for i+1 < len(s.mainNodes) {
					nextTC, ok := s.mainNodes[i+1].node.(fe.ToolCard)
					if !ok {
						break
					}
					cards = append(cards, nextTC)
					i++
					if _, dt2 := extractToolUnifiedDiff(nextTC); dt2 != "" {
						break
					}
				}
			}
			if allToolsCancelled(cards) && nextNodeIsInterrupted(s.mainNodes, i+1) {
				continue
			}
			var trailingThink *fe.Thinking
			var trailingMarkdown []fe.MarkdownText
			hasDiff := len(cards) > 0 && func() bool { _, dt := extractToolUnifiedDiff(cards[len(cards)-1]); return dt != "" }()
			if !hasDiff && i+1 < len(s.mainNodes) {
				if nextTurn, ok := s.mainNodes[i+1].node.(fe.AssistantTurn); ok && len(nextTurn.TerminalError) == 0 {
					var th *fe.Thinking
					var mds []fe.MarkdownText
					for _, part := range nextTurn.Parts {
						if part.Thinking != nil && th == nil && strings.TrimSpace(part.Thinking.Text) != "" {
							cp := *part.Thinking
							th = &cp
						} else if part.Markdown != nil && strings.TrimSpace(part.Markdown.Text) != "" {
							mds = append(mds, *part.Markdown)
						}
					}
					if th != nil && len(mds) > 0 {
						trailingThink = th
						trailingMarkdown = mds
						i++
					}
				}
			}
			base := len(transcript)
			glines, gtoggles := renderToolTrailGroupToggleable(groupID, trailingThink, cards, width, p, s.sectionExpanded)
			for off, key := range gtoggles {
				transcriptToggles[base+off] = key
			}
			transcript = append(transcript, glines...)
			for _, md := range trailingMarkdown {
				transcript = append(transcript, renderMarkdownNode(md, width, p)...)
			}
			continue
		}
		nodeID := s.mainNodes[i].id
		if md, ok := s.mainNodes[i].node.(fe.MarkdownText); ok && md.Role == fe.RoleUser {
			if hasUserTurn {
				for len(transcript) > 0 && transcript[len(transcript)-1] == "" {
					transcript = transcript[:len(transcript)-1]
				}
				transcript = append(transcript, "", " "+fg(p.border, "───"), "")
			}
			hasUserTurn = true
		}
		lines := s.renderMainNodeLocked(s.mainNodes[i].node, width, p)
		if len(lines) > 0 {
			hasTranscript = true
			if isHermesSystemNode(s.mainNodes[i].node) {
				if s.slashEchoByNodeID == nil {
					s.slashEchoByNodeID = make(map[string]string)
				}
				echo, ok := s.slashEchoByNodeID[nodeID]
				if !ok && s.pendingSlashEcho != "" {
					echo = s.pendingSlashEcho
					s.slashEchoByNodeID[nodeID] = echo
					s.pendingSlashEcho = ""
				}
				if echo != "" {
					echoLine := " " + fg(p.muted, "·") + "  " + fg(p.muted, echo)
					if len(lines) == 1 && lines[0] == "HERMES:SLASH_ECHO_ONLY" {
						lines = []string{echoLine}
					} else {
						lines = append([]string{echoLine, ""}, lines...)
					}
				} else if len(lines) == 1 && lines[0] == "HERMES:SLASH_ECHO_ONLY" {
					lines = nil
				}
			}
		}
		transcript = append(transcript, lines...)
	}
	var (
		aboveLines []string
		working    *fe.Working
		editor     *fe.Editor
		selector   *fe.Selector
		settings   *fe.Settings
		belowLines []string
		footer     *fe.Footer
	)
	for _, entry := range s.dockNodes {
		switch v := entry.node.(type) {
		case fe.Lines:
			if entry.id == "dock.below" {
				belowLines = append(belowLines, v.Lines...)
			} else {
				// Intercept structured dock channels (__HERMES_CHROME_STATE__:,
				// __HERMES_WELCOME_DATA__:, __HERMES_DOCK_TODO__:, __HERMES_DOCK_QUEUE__:)
				// that PiG's Text widget wraps to terminal width before handing to frontend.
				// Reassemble wrapped JSON payloads spanning consecutive lines.
				var pendingTag string
				var pendingJSON strings.Builder
				decodeStructuredPayload := func(raw string) []byte {
					if strings.HasPrefix(raw, "b64:") {
						if dec, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(raw, "b64:")); err == nil {
							return dec
						}
						return nil
					}
					return []byte(raw)
				}
				flushStructured := func() bool {
					if pendingTag == "" {
						return false
					}
					data := decodeStructuredPayload(pendingJSON.String())
					if len(data) == 0 {
						return false
					}
					switch pendingTag {
					case "__HERMES_CHROME_STATE__:":
						var cs ChromeState
						if json.Unmarshal(data, &cs) == nil {
							s.chromeState = &cs
							pendingTag = ""
							pendingJSON.Reset()
							return true
						}
					case "__HERMES_WELCOME_DATA__:":
						var wd WelcomeData
						if json.Unmarshal(data, &wd) == nil {
							s.welcomeData = &wd
							pendingTag = ""
							pendingJSON.Reset()
							return true
						}
					case "__HERMES_DOCK_TODO__:":
						var items []TodoItem
						if json.Unmarshal(data, &items) == nil {
							if len(items) > 0 {
								aboveLines = append(aboveLines, renderTodoPanel(items, false, working == nil, width, p)...)
							}
							pendingTag = ""
							pendingJSON.Reset()
							return true
						}
					case "__HERMES_DOCK_QUEUE__:":
						var queued []string
						if json.Unmarshal(data, &queued) == nil {
							if len(queued) > 0 {
								aboveLines = append(aboveLines, renderQueuedMessages(queued, -1, width, p)...)
							}
							pendingTag = ""
							pendingJSON.Reset()
							return true
						}
					}
					return false
				}
				for _, l := range v.Lines {
					plain := strings.TrimSpace(stripANSI(l))
					if strings.Contains(plain, "☤ hermes ·") || strings.Contains(plain, "⚔ hermes ·") || strings.Contains(plain, "Ψ hermes ·") || strings.Contains(plain, "◉ hermes ·") || strings.Contains(plain, "✦ hermes ·") {
						continue
					}
					matchedTag := ""
					for _, tag := range []string{
						"__HERMES_CHROME_STATE__:",
						"__HERMES_WELCOME_DATA__:",
						"__HERMES_DOCK_TODO__:",
						"__HERMES_DOCK_QUEUE__:",
					} {
						if strings.HasPrefix(plain, tag) {
							matchedTag = tag
							break
						}
					}
					if matchedTag != "" {
						pendingTag = matchedTag
						pendingJSON.Reset()
						pendingJSON.WriteString(strings.TrimPrefix(plain, matchedTag))
						flushStructured()
						continue
					}
					if pendingTag != "" {
						pendingJSON.WriteString(plain)
						flushStructured()
						continue
					}
					aboveLines = append(aboveLines, l)
				}
			}
		case fe.Working:
			w := v
			working = &w
		case fe.Editor:
			ed := v
			editor = &ed
		case fe.Selector:
			sel := v
			selector = &sel
		case fe.Settings:
			st := v
			settings = &st
		case fe.Footer:
			f := v
			footer = &f
			s.lastFooter = &f
		}
	}
	if footer == nil && s.lastFooter != nil {
		cp := *s.lastFooter
		footer = &cp
	}
	// Prefer PiG's structured fe.Editor.Autocomplete node (no line scraping);
	// fall back to parseAutocompleteLines only for legacy/unit-test frames.
	var completions []completionItem
	var trailingBelow []string
	isSlashCompletion := false
	if editor != nil && editor.Autocomplete != nil && len(editor.Autocomplete.Items) > 0 {
		ac := editor.Autocomplete
		isSlashCompletion = ac.IsSlash
		maxVis := ac.MaxVisible
		if maxVis <= 0 || maxVis > 16 {
			maxVis = 16
		}
		start := ac.FirstVisible
		if start < 0 {
			start = 0
		}
		if start > len(ac.Items) {
			start = 0
		}
		end := start + maxVis
		if end > len(ac.Items) {
			end = len(ac.Items)
		}
		visible := ac.Items[start:end]
		completions = make([]completionItem, 0, len(visible))
		for i, it := range visible {
			name := it.Label
			if name == "" {
				name = it.Value
			}
			desc := strings.TrimSpace(it.Description)
			if desc == name {
				desc = ""
			}
			completions = append(completions, completionItem{
				selected: start+i == ac.Selected,
				name:     name,
				desc:     desc,
			})
		}
		// Discard any SelectList mirror lines from dock.below while keeping trailing widgets.
		_, trailingBelow = parseAutocompleteLines(belowLines)
	} else {
		completions, trailingBelow = parseAutocompleteLines(belowLines)
		if editor != nil {
			trimmed := strings.TrimLeft(editor.Text, " \t")
			isSlashCompletion = strings.HasPrefix(trimmed, "/") && !strings.ContainsAny(trimmed, " \t")
		}
	}

	var dock []string
	hasHermesOverlay := false
	var nativeOverlayLines []string
	for _, ovEntry := range s.overlays {
		if ov, ok := ovEntry.node.(fe.Overlay); ok && len(ov.Lines) > 0 {
			if nl, ok := tryRenderHermesOverlay(ov.Lines, width, rows, p); ok {
				hasHermesOverlay = true
				nativeOverlayLines = append(nativeOverlayLines, nl...)
			}
		}
	}
	// Render any non-empty widgets above the dock (suppressed while a native
	// Hermes overlay is open so host editor-frame lines don't leak above it).
	hasDoubleFramedOverlay := false
	for _, ovEntry := range s.overlays {
		if ov, ok := ovEntry.node.(fe.Overlay); ok && len(ov.Lines) > 0 {
			unwrapped := stripOuterHostBoxIfDoubleFramed(ov.Lines)
			if len(unwrapped) > 0 && strings.HasPrefix(strings.TrimSpace(stripANSI(unwrapped[0])), "╔") {
				hasDoubleFramedOverlay = true
				break
			}
		}
	}
	if !hasHermesOverlay && !hasDoubleFramedOverlay {
		// When an inline dialog (Overlay: false) replaces the editor slot, PiG's
		// TuiSurface falls back to a single `dock` fe.Lines blob containing the
		// dialog lines, our explicit `__HERMES_INLINE_END__:` marker, and PiG's
		// trailing stock footer. Cut at the marker; never guess from content.
		filteredAbove := aboveLines
		if editor == nil && len(filteredAbove) > 0 {
			filteredAbove = trimInlineDialogAtMarker(filteredAbove)
		}
		for _, l := range filteredAbove {
			if strings.TrimSpace(stripANSI(l)) != "" {
				dock = append(dock, l)
			}
		}
	}
	if editor == nil && len(trailingBelow) > 0 {
		trailingBelow = nil
	}

	// Render non-fullscreen overlays above the composer.
	// Native Hermes FloatBox overlays (`hasHermesOverlay`) are composited over
	// the bottom of the full viewport (matching upstream Ink `position="absolute" bottom="100%"`
	// inside FloatingOverlays), so the SessionPanel and StatusRule right tail stay visible.
	if !hasHermesOverlay {
		for _, ovEntry := range s.overlays {
			if ov, ok := ovEntry.node.(fe.Overlay); ok && len(ov.Lines) > 0 {
				ovLines := stripOuterHostBoxIfDoubleFramed(ov.Lines)
				firstPlain := strings.TrimSpace(stripANSI(ovLines[0]))
				alreadyFramed := strings.HasPrefix(firstPlain, "┌") || strings.HasPrefix(firstPlain, "╭") || strings.HasPrefix(firstPlain, "╔")
				maxLineW := 0
				for _, l := range ovLines {
					if lw := visibleWidth(l); lw > maxLineW {
						maxLineW = lw
					}
				}
				if !alreadyFramed && width >= 12 && maxLineW <= width-6 {
					dock = append(dock, renderFloatBox(ovLines, width, p.border)...)
				} else {
					dock = append(dock, ovLines...)
				}
			}
		}
	}

	// Render autocomplete FloatBox ABOVE the composer (exact hermes --tui placement!).
	if len(completions) > 0 {
		dock = append(dock, renderCompletionsFloatBox(completions, width, p, isSlashCompletion)...)
	}
	// Hermes `?` Quick HelpHint rounded box is composited over the bottom of the
	// transcript viewport (matching upstream helpHint.tsx `position="absolute" bottom="100%"`),
	// so the SessionPanel's right border stays visible beside the 96-col card.
	var helpHintOverlay []string
	if len(completions) == 0 && selector == nil && settings == nil && editor != nil && editor.Text == "?" {
		box := renderHelpHintBox(width, p)
		if !hasTranscript {
			helpHintOverlay = box
		} else {
			dock = append(dock, box...)
		}
	}
	if s.rewind.Active {
		if bar := renderRewindBrowseBar(s.rewind, width, p); bar != "" {
			dock = append(dock, bar)
		}
	}
	// ComposerHintRow: backtrack prime hint or sticky prompt `↳ <prompt>` when scrolled up.
	if !s.rewind.Active && len(completions) == 0 && selector == nil && settings == nil && len(s.overlays) == 0 {
		if !s.lastEscAt.IsZero() && time.Since(s.lastEscAt) <= 500*time.Millisecond {
			dock = append(dock, truncateANSI(" "+fg(p.muted, "Press Esc again to browse earlier prompts (/rewind)"), width))
		} else if s.scrollOffset > 0 {
			if sticky := s.stickyPromptForScrollLocked(); sticky != "" {
				dock = append(dock, truncateANSI(" "+fg(p.label, "↳ ")+fg(p.muted, sticky), width))
			}
		}
	}

	// Collect any non-empty extension footer/status lines from trailingBelow.
	var extFooterLines []string
	for _, l := range trailingBelow {
		if strings.TrimSpace(stripANSI(l)) != "" {
			extFooterLines = append(extFooterLines, l)
		}
	}
	// Render Hermes StatusRule directly above the composer.
	// When structured autocomplete is open (live PiG runtime), upstream floats
	// the completions FloatBox over the StatusRule directly above `❯ /...`.
	hideStatusForCompletions := len(completions) > 0 && (editor != nil && editor.Autocomplete != nil)
	statusBarPos := "top"
	statusBarHidden := false
	if s.chromeState != nil {
		if s.chromeState.StatusbarHidden || strings.EqualFold(s.chromeState.StatusbarPosition, "off") {
			statusBarHidden = true
		} else if strings.EqualFold(s.chromeState.StatusbarPosition, "bottom") {
			statusBarPos = "bottom"
		}
	}
	var statusRuleLine string
	if !hideStatusForCompletions && !statusBarHidden {
		liveCount := s.sessionCount
		if s.chromeState != nil && s.chromeState.LiveSessionCount > 0 {
			liveCount = s.chromeState.LiveSessionCount
		}
		if footer != nil || len(extFooterLines) == 0 {
			statusRuleLine = renderStatusRuleFull(footer, working, s.chromeState, s.spinFrame, width, p, s.startedAt, liveCount)
		} else {
			statusRuleLine = renderMergedExtStatusRule(extFooterLines[0], working, s.spinFrame, width, p)
		}
	}
	if statusRuleLine != "" && statusBarPos == "top" {
		if hasTranscript && rows >= 10 {
			if len(dock) == 0 {
				// Match upstream appLayout.tsx: 1-row ComposerHintRow + 1 blank above StatusRule.
				dock = append(dock, "", "")
			} else if editor == nil {
				// Inline prompt (approval / clarify) active in dock: upstream places 1 blank line
				// above the card and 3 blank lines between the card and StatusRule (appLayout.tsx).
				dock = append([]string{""}, dock...)
				dock = append(dock, "", "", "")
			}
		}
		dock = append(dock, statusRuleLine)
	}
	// Render composer, selector, or settings.
	var composerLines []string
	composerStartInDock := -1
	composerCurRow, composerCurCol := -1, -1
	switch {
	case selector != nil:
		dock = append(dock, renderSelectorFloatBox(*selector, width, p)...)
	case settings != nil:
		dock = append(dock, renderSettingsFloatBox(*settings, width, p)...)
	case editor != nil:
		composerStartInDock = len(dock)
		// Upstream appLayout.tsx:composerHint only shows the rotating placeholder
		// on a fresh transcript (before any turn); once a turn exists, show bare `❯ `.
		ph := s.placeholder
		if working != nil {
			ph = "Ctrl+C to interrupt…"
		} else if hasTranscript {
			ph = ""
		}
		selLo, selHi, hasSel := s.inputSel.selRange(len([]rune(editor.Text)))
		promptSym := "❯"
		if s.welcomeData != nil {
			switch strings.ToLower(strings.TrimSpace(s.welcomeData.Skin)) {
			case "ares":
				promptSym = "⚔"
			case "poseidon":
				promptSym = "Ψ"
			case "sisyphus":
				promptSym = "◉"
			case "charizard":
				promptSym = "✦"
			}
		}
		composerLines, composerCurRow, composerCurCol = renderComposerWithCursorAndSelPrompt(*editor, width, p, ph, selLo, selHi, hasSel, promptSym)
		dock = append(dock, composerLines...)
	}
	if statusRuleLine != "" && statusBarPos == "bottom" {
		dock = append(dock, statusRuleLine)
	}
	// Any extra trailing widgets below the composer (beyond the merged footer line).
	if !hasHermesOverlay && footer == nil && len(extFooterLines) > 1 {
		dock = append(dock, extFooterLines[1:]...)
	}

	// 3. When dock exceeds the viewport height, keep the top/header rows visible
	// instead of slicing off the top from the bottom, while reserving the bottom
	// row for the composer prompt when no modal (selector/settings/overlay) is open.
	if len(dock) > rows {
		hasModal := selector != nil || settings != nil || len(s.overlays) > 0
		keepComposer := !hasModal && len(composerLines) > 0
		if rows <= 1 {
			if keepComposer {
				dock = composerLines[:1]
			} else {
				dock = dock[:rows]
			}
		} else if rows <= 2 {
			if keepComposer {
				dock = []string{dock[0], composerLines[len(composerLines)-1]}
			} else {
				dock = dock[:rows]
			}
		} else if keepComposer {
			// Reserve the bottom row for the composer so the prompt never gets pushed off-screen
			// in compact viewports (e.g. 60x18 or 18x5).
			if rows >= 4 && len(aboveLines) > 0 {
				omitted := len(dock) - len(composerLines) - (rows - 2)
				if omitted < 1 {
					omitted = len(dock) - (rows - 1)
				}
				clippedDock := make([]string, 0, rows)
				clippedDock = append(clippedDock, dock[:rows-2]...)
				clippedDock = append(clippedDock, " "+fg(p.dim, fmt.Sprintf("↓ %d more dock rows (resize terminal to view all)", omitted)))
				clippedDock = append(clippedDock, composerLines[len(composerLines)-1])
				dock = clippedDock
			} else {
				topBudget := rows - 1
				clippedDock := make([]string, 0, rows)
				if topBudget > 0 {
					clippedDock = append(clippedDock, dock[:topBudget]...)
				}
				clippedDock = append(clippedDock, composerLines[len(composerLines)-1])
				dock = clippedDock
			}
		} else {
			// Keep the top (rows-1) lines of the dock and add a subtle truncation hint on the last row.
			omitted := len(dock) - (rows - 1)
			clippedDock := make([]string, 0, rows)
			clippedDock = append(clippedDock, dock[:rows-1]...)
			clippedDock = append(clippedDock, " "+fg(p.dim, fmt.Sprintf("↓ %d more dock rows (resize terminal to view all)", omitted)))
			dock = clippedDock
		}
	}
	// 4. Slice scrollable transcript into remaining viewport rows above dock.
	// Upstream appLayout.tsx renders the intro (Banner + SessionPanel) as the first
	// item inside the transcript ScrollBox, so it stays above the conversation in
	// scrollback after the first turn (and scrolls off the top as turns grow).
	transcriptH := rows - len(dock)
	if transcriptH < 0 {
		transcriptH = 0
	}
	if transcriptH > 0 {
		extFooter := ""
		if len(extFooterLines) > 0 {
			extFooter = stripANSI(extFooterLines[0])
		}
		if !hasTranscript {
			if width < 104 && len(completions) == 0 && selector == nil && settings == nil && !hasHermesOverlay && len(s.overlays) == 0 && len(helpHintOverlay) == 0 {
				// Narrow terminal (e.g. 80x24) with no overlay open: render full intro
				// and let StickyScroll show the tail of SessionPanel, matching upstream.
				transcript = renderEmptyStartupBannerWithData(footer, extFooter, s.mark, s.welcomeData, s.chromeState, s.env.Version, width, max(transcriptH, 40), p, s.welcomeToolsOpen, s.welcomeSkillsOpen)
				transcript = append(transcript, "")
			} else {
				transcript = renderEmptyStartupBannerWithData(footer, extFooter, s.mark, s.welcomeData, s.chromeState, s.env.Version, width, transcriptH, p, s.welcomeToolsOpen, s.welcomeSkillsOpen)
			}
		} else {
			intro := renderEmptyStartupBannerWithData(footer, extFooter, s.mark, s.welcomeData, s.chromeState, s.env.Version, width, 40, p, s.welcomeToolsOpen, s.welcomeSkillsOpen)
			if len(intro) > 0 {
				// Upstream branding.tsx:515 (`marginBottom={1}`) gives 1 blank line
				// before user prompts (which emit their own leading blank in blockLayout),
				// and 2 blank lines before bare slash-command system rows (`/profile`, `/queue`, `/version`).
				leadBlanks := 1
				if !hasUserTurn {
					leadBlanks = 2
				}
				introShift := len(intro) + leadBlanks
				shifted := make(map[int]string, len(transcriptToggles))
				for idx, key := range transcriptToggles {
					shifted[idx+introShift] = key
				}
				transcriptToggles = shifted
				combined := make([]string, 0, len(intro)+leadBlanks+len(transcript))
				combined = append(combined, intro...)
				for range leadBlanks {
					combined = append(combined, "")
				}
				combined = append(combined, transcript...)
				for len(combined) > len(intro)+leadBlanks && combined[len(combined)-1] == "" {
					combined = combined[:len(combined)-1]
				}
				transcript = combined
			}
		}
	}
	if len(transcript) > transcriptH {
		s.maxScroll = len(transcript) - transcriptH
	} else {
		s.maxScroll = 0
	}
	if s.scrollOffset > s.maxScroll {
		s.scrollOffset = s.maxScroll
	}
	if s.scrollOffset < 0 {
		s.scrollOffset = 0
	}

	var visibleTranscript []string
	transcriptSliceStart := 0
	transcriptTopPad := 0
	if transcriptH > 0 {
		if s.scrollOffset > 0 && transcriptH >= 2 {
			// Reserve 1 bottom row of the transcript viewport for the scroll indicator.
			contentH := transcriptH - 1
			end := len(transcript) - s.scrollOffset
			if end < 0 {
				end = 0
			}
			start := end - contentH
			if start < 0 {
				start = 0
			}
			transcriptSliceStart = start
			visibleTranscript = append(visibleTranscript, transcript[start:end]...)
			for len(visibleTranscript) < contentH {
				visibleTranscript = append(visibleTranscript, "")
			}
			badge := fmt.Sprintf(" ↑ scrolled %d/%d lines · Jump to latest ↓ (End / PgDn) ", s.scrollOffset, s.maxScroll)
			pad := (width - visibleWidth(badge)) / 2
			if pad < 0 {
				pad = 0
			}
			visibleTranscript = append(visibleTranscript, strings.Repeat(" ", pad)+bgSeq(p.selectedBg)+fgBold(p.primary, badge)+resetAll)
		} else {
			// StickyScroll: show the tail of transcript (top-aligned when shorter than viewport,
			// matching upstream ScrollBox stickyScroll).
			start := 0
			if len(transcript) > transcriptH {
				start = len(transcript) - transcriptH
			}
			transcriptSliceStart = start
			slice := transcript[start:]
			visibleTranscript = append(visibleTranscript, slice...)
			for len(visibleTranscript) < transcriptH {
				visibleTranscript = append(visibleTranscript, "")
			}
		}
		// Upstream TranscriptScrollbar (ui-tui/src/components/appChrome.tsx:919-985):
		// paint 1-col track (`│`) and thumb (`┃`) on the right edge when transcript overflows.
		if (len(transcript) > transcriptH || (width < 104 && !hasTranscript && len(transcript) > transcriptH-2)) && width >= 20 {
			if width < 104 && !hasTranscript && len(visibleTranscript) >= 20 {
				// tail of the SessionPanel (from cwd line through bottom border + 1 blank).
				scrollVP := len(visibleTranscript) - 2
				sliceStart := len(transcript) - scrollVP
				if sliceStart < 0 {
					sliceStart = 0
				}
				for i := range scrollVP {
					if sliceStart+i < len(transcript) {
						visibleTranscript[i] = transcript[sliceStart+i]
					} else {
						visibleTranscript[i] = ""
					}
				}
				visibleTranscript[scrollVP] = ""
				visibleTranscript[scrollVP+1] = ""
				applyTranscriptScrollbar(visibleTranscript[:scrollVP], len(transcript), sliceStart, width, p)
			} else {
				applyTranscriptScrollbar(visibleTranscript, len(transcript), transcriptSliceStart, width, p)
			}
		}
		// Composite `?` Quick HelpHint over the bottom of the transcript viewport.
		if len(helpHintOverlay) > 0 {
			compositeLeftOverlay(visibleTranscript, helpHintOverlay, width)
		}
	}
	out := make([]string, 0, rows)
	out = append(out, visibleTranscript...)
	out = append(out, dock...)
	if len(out) > rows {
		out = out[:rows]
	}
	for len(out) < rows {
		out = append(out, "")
	}
	if hasHermesOverlay && len(nativeOverlayLines) > 0 {
		if len(nativeOverlayLines) == rows {
			out = append([]string(nil), nativeOverlayLines...)
		} else {
			// Upstream ui-tui/src/app/App.tsx renders modal overlays (like ModelPicker)
			// in place of the bottom dock (StatusRule + Composer), so clear the bottom
			// dock row before compositing to avoid bleeding the status rule's cwd tail.
			if len(out) > 0 {
				out[len(out)-1] = ""
			}
			compositeLeftOverlay(out, nativeOverlayLines, width)
		}
	}
	// Record viewport geometry, plain text rows, and apply active transcript selection highlight.
	s.lastTranscriptH = len(visibleTranscript)
	if composerStartInDock >= 0 && selector == nil && settings == nil && len(s.overlays) == 0 {
		s.lastComposerStart = len(visibleTranscript) + composerStartInDock
		s.lastComposerRows = len(composerLines)
	} else {
		s.lastComposerStart = -1
		s.lastComposerRows = 0
	}
	s.lastComposed = append(s.lastComposed[:0], out...)
	s.lastPlainRows = make([]string, len(out))
	s.lastSoftWrap = make([]bool, len(out))
	s.lastNoSelectLeft = make([]int, len(out))
	s.lastToggleHits = s.lastToggleHits[:0]
	for r, line := range out {
		plain := stripANSI(line)
		s.lastPlainRows[r] = plain
		if r < s.lastTranscriptH {
			// Map viewport row back to transcript line index to find stable toggle keys.
			tIdx := transcriptSliceStart + (r - transcriptTopPad)
			if key, ok := transcriptToggles[tIdx]; ok && r >= transcriptTopPad {
				s.lastToggleHits = append(s.lastToggleHits, toggleHitbox{viewportRow: r, sectionKey: key})
			}
			// Gutter exclusion for transcript rails (`┊ `, `│ `).
			trimmedL := strings.TrimLeft(plain, " ")
			if strings.HasPrefix(trimmedL, "┊") || strings.HasPrefix(trimmedL, "│") {
				lead := len(plain) - len(trimmedL)
				s.lastNoSelectLeft[r] = lead + 2
			}
		}
	}
	if start, end, ok := s.transcriptSel.bounds(); ok {
		for r := start.row; r <= end.row && r < len(out); r++ {
			if r < 0 {
				continue
			}
			cStart := 0
			if r == start.row {
				cStart = start.col
			}
			if r < len(s.lastNoSelectLeft) && cStart < s.lastNoSelectLeft[r] {
				cStart = s.lastNoSelectLeft[r]
			}
			cEnd := width - 1
			if r == end.row {
				cEnd = end.col
			}
			out[r] = highlightSelectionOnRow(out[r], cStart, cEnd, p.selectedBg)
		}
	}

	if composerStartInDock >= 0 && composerCurRow >= 0 && selector == nil && settings == nil && len(s.overlays) == 0 {
		r := len(visibleTranscript) + composerStartInDock + composerCurRow
		if r >= rows {
			r = rows - 1
		}
		c := composerCurCol
		if c < 0 {
			c = 0
		}
		if c >= width {
			c = width - 1
		}
		s.cursorRow = r
		s.cursorCol = c
	} else {
		s.cursorRow = -1
		s.cursorCol = -1
	}
	return out
}

// pigBlockPrefix / hermesBlockBanner / omhBlockBanner match hermes --tui's exact
// 6-row shadowed ANSI Shadow block-art font (`ui-tui/src/banner.ts:46-53`) so
// font size, 3D shadow depth, and top-left placement are 1:1 with `hermes --tui`,
// while using single-line shadow characters (`┐│┘└─`) instead of `╔`/`╚` so the
// banner never collides with FloatBox double-border spatial checks.
var pigBlockPrefix = []string{
	"██████┐ ██┐ ██████┐ ",
	"██┌──██┐██│██┌────┘ ",
	"██████┌┘██│██│  ███┐",
	"██┌───┘ ██│██│   ██│",
	"██│     ██│└██████┌┘",
	"└─┘     └─┘ └─────┘ ",
}
var pigCompactPrefix = []string{
	"█▀█ █ █▀▀",
	"█▀▀ █ █▄█",
	"▀   ▀ ▀▀▀",
}

var hermesBlockBanner = []string{
	"██┐  ██┐███████┐██████┐ ███┐   ███┐███████┐███████┐",
	"██│  ██│██┌────┘██┌──██┐████┐ ████│██┌────┘██┌────┘",
	"███████│█████┐  ██████┌┘██┌████┌██│█████┐  ███████┐",
	"██┌──██│██┌──┘  ██┌──██┐██│└██┌┘██│██┌──┘  └────██│",
	"██│  ██│███████┐██│  ██│██│ └─┘ ██│███████┐███████│",
	"└─┘  └─┘└──────┘└─┘  └─┘└─┘     └─┘└──────┘└──────┘",
}
var hermesCompactBanner = []string{
	"█ █ █▀▀ █▀█ █▀▄▀█ █▀▀ █▀",
	"█▀█ █▀▀ █▀▄ █ ▀ █ █▀▀ ▄█",
	"▀ ▀ ▀▀▀ ▀ ▀ ▀   ▀ ▀▀▀ ▀▀",
}

var omhBlockBanner = []string{
	" ██████┐ ██┐  ██┐     ███┐   ███┐██┐   ██┐     ██┐  ██┐███████┐██████┐ ███┐   ███┐███████┐███████┐",
	"██┌───██┐██│  ██│     ████┐ ████│└██┐ ██┌┘     ██│  ██│██┌────┘██┌──██┐████┐ ████│██┌────┘██┌────┘",
	"██│   ██│███████│████┐██┌████┌██│ └████┌┘ ████┐███████│█████┐  ██████┌┘██┌████┌██│█████┐  ███████┐",
	"██│   ██│██┌──██│└───┘██│└██┌┘██│  └██┌┘  └───┘██┌──██│██┌──┘  ██┌──██┐██│└██┌┘██│██┌──┘  └────██│",
	"└██████┌┘██│  ██│     ██│ └─┘ ██│   ██│        ██│  ██│███████┐██│  ██│██│ └─┘ ██│███████┐███████│",
	" └─────┘ └─┘  └─┘     └─┘     └─┘   └─┘        └─┘  └─┘└──────┘└─┘  └─┘└─┘     └─┘└──────┘└──────┘",
}

var omhCompactBanner = []string{
	"▄▀▄ █ █   █▄ ▄█ █ █   █ █ █▀▀ █▀█ █▀▄▀█ █▀▀ █▀",
	"█ █ █▀█ ▀ █ ▀ █  █  ▀ █▀█ █▀▀ █▀▄ █ ▀ █ █▀▀ ▄█",
	" ▀  ▀ ▀   ▀   ▀  ▀    ▀ ▀ ▀▀▀ ▀ ▀ ▀   ▀ ▀▀▀ ▀▀",
}

// defaultPigMascotRows is PiG's canonical 16x14 emerald pig head (pig-default),
// paired with the crowned winged-pig mark when oh-my-hermes-pig is active.
var defaultPigMascotRows = []string{
	"................",
	"...OOOO..OOOO...",
	"...OeeO..OeeO...",
	"..OeePPPPPPeeO..",
	".OPPPpPPPPpPPPO.",
	".OPPWWPPPPWWPPO.",
	".OPPWKPPPPKWPPO.",
	".OPbbPssssPbbPO.",
	".OPPPsKssKsPPPO.",
	".OPPPPssssPPPPO.",
	".OPPPPPPPPPPPPO.",
	"..OPPPPPPPPPPO..",
	"...OOOOOOOOOO...",
	"................",
}

var omhCrownedPigRows = []string{
	"....Y..YY..Y....",
	"....GYGRRGYG....",
	"....GGGGGGGG....",
	"..OeOOOOOOOOeO..",
	"WWOPPPpPPpPPPOWW",
	"WCOPPWWPPWWPPOCW",
	".COPPWKPPKWPPOC.",
	"..OPbPssssPbPO..",
	"..OPPsKssKsPPO..",
	"..OPPPssssPPPO..",
	"..OPPPPPPPPPPO..",
	"...OPPPPPPPPO...",
	"....OOOOOOOO....",
	"................",
}

var pigBrandPalette = map[byte]string{
	'Y': "#FDE047",
	'G': "#F59E0B",
	'R': "#F43F5E",
	'O': "#18151D",
	'K': "#18151D",
	'P': "#48A381",
	'p': "#64BE9E",
	's': "#32775E",
	'b': "#82DBBA",
	'e': "#48A381",
	'W': "#FEFEFE",
	'C': "#00CED1",
}

func isOMHRuntime(footer *fe.Footer, mark fe.Mark) bool {
	_ = footer
	// Check for crowned winged-pig gold/sky pixels in frame.Mark.
	for _, px := range mark.Pixels {
		c := strings.ToUpper(px.Color)
		if c == "#FDE047" || c == "#00CED1" {
			return true
		}
	}
	if len(os.Args) > 0 {
		base := strings.ToLower(os.Args[0])
		if strings.Contains(base, "oh-my-hermes") || strings.Contains(base, "omh") {
			return true
		}
	}
	return false
}

func renderPigMascotHalfBlocks(isOMH bool, mark fe.Mark) []string {
	const w, h = 16, 14
	var grid [h][w]string
	if len(mark.Pixels) > 0 && mark.Width == w && mark.Height == h {
		for _, px := range mark.Pixels {
			if px.X >= 0 && px.X < w && px.Y >= 0 && px.Y < h && px.Color != "" {
				grid[px.Y][px.X] = px.Color
			}
		}
	} else {
		src := defaultPigMascotRows
		if isOMH {
			src = omhCrownedPigRows
		}
		for y, row := range src {
			for x := 0; x < len(row) && x < w; x++ {
				if hex, ok := pigBrandPalette[row[x]]; ok {
					grid[y][x] = hex
				}
			}
		}
	}
	nc := noColorEnabled()
	rows := make([]string, h/2)
	for row := 0; row < h/2; row++ {
		topY := row * 2
		botY := topY + 1
		var b strings.Builder
		for x := 0; x < w; x++ {
			tc := grid[topY][x]
			bc := grid[botY][x]
			if nc {
				switch {
				case tc == "" && bc == "":
					b.WriteByte(' ')
				case tc != "" && bc == "":
					b.WriteRune('▀')
				case tc == "" && bc != "":
					b.WriteRune('▄')
				default:
					b.WriteRune('█')
				}
				continue
			}
			switch {
			case tc == "" && bc == "":
				b.WriteByte(' ')
			case tc != "" && bc == "":
				b.WriteString(fg(tc, "▀"))
			case tc == "" && bc != "":
				b.WriteString(fg(bc, "▄"))
			case tc == bc:
				b.WriteString(fg(tc, "█"))
			default:
				b.WriteString(fgSeq(tc) + bgSeq(bc) + "▀" + resetAll)
			}
		}
		rows[row] = b.String()
	}
	return rows
}

// renderEmptyStartupBanner renders the emerald PIG + golden HERMES (or OH-MY-HERMES)
// block-art banner paired with PiG's canonical emerald/crowned-winged pig mark,
// subtitle, and amber-bordered welcome box on empty startup (before first user turn).
// extractExtFooterMeta pulls real model and cwd (branch) from the Hermes extension's
// custom footer line (`⚚ default │ gpt-6.1-sol │ [...] 0% │ dir (branch) │ Σ0`)
// when PiG's stock fe.Footer node has been replaced by an extension footer.
func extractExtFooterMeta(extFooter string) (model, loc string) {
	if strings.TrimSpace(extFooter) == "" {
		return "", ""
	}
	parts := strings.Split(extFooter, "│")
	for i, raw := range parts {
		seg := strings.TrimSpace(raw)
		if seg == "" {
			continue
		}
		if i == 0 && (strings.Contains(seg, "⚚") || strings.Contains(seg, "☤")) {
			continue
		}
		if strings.Contains(seg, "░") || strings.Contains(seg, "█") || strings.HasPrefix(seg, "Σ") || strings.HasPrefix(seg, "/") || strings.Contains(seg, "OMH[") {
			continue
		}
		if model == "" && !strings.Contains(seg, "(") && !strings.Contains(seg, "/") && !strings.HasPrefix(seg, "~") {
			model = seg
			continue
		}
		if loc == "" && (strings.Contains(seg, "(") || strings.Contains(seg, "/") || strings.HasPrefix(seg, "~")) {
			loc = seg
		}
	}
	return model, loc
}

func isModelUnconfigured(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	return m == "" || m == "unknown" || m == "default"
}

// detectHermesHomeSummary inspects HERMES_HOME or ~/.hermes for drop-in
// upstream artifacts (config.yaml, SOUL.md, skills/) and returns a compact
// summary line when present, or "" when no Hermes home artifacts exist.
func detectHermesHomeSummary() string {
	root := strings.TrimSpace(os.Getenv("HERMES_HOME"))
	displayRoot := root
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil || strings.TrimSpace(home) == "" {
			return ""
		}
		root = filepath.Join(home, ".hermes")
		displayRoot = "~/.hermes"
	} else {
		if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(root, home) {
			rel := strings.TrimPrefix(root, home)
			if rel == "" || strings.HasPrefix(rel, string(filepath.Separator)) {
				displayRoot = "~" + filepath.ToSlash(rel)
			}
		}
		if len(displayRoot) > 36 {
			displayRoot = "…/" + filepath.Base(root)
		}
	}

	var parts []string
	hasPrimary := false
	if info, err := os.Stat(filepath.Join(root, "config.yaml")); err == nil && !info.IsDir() {
		parts = append(parts, "config.yaml")
		hasPrimary = true
	}
	if info, err := os.Stat(filepath.Join(root, "SOUL.md")); err == nil && !info.IsDir() {
		parts = append(parts, "SOUL.md")
		hasPrimary = true
	}
	if !hasPrimary {
		return ""
	}
	if entries, err := os.ReadDir(filepath.Join(root, "skills")); err == nil {
		skillCount := 0
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				skillCount++
			}
		}
		if skillCount == 1 {
			parts = append(parts, "1 skill")
		} else if skillCount > 1 {
			parts = append(parts, fmt.Sprintf("%d skills", skillCount))
		}
	}
	return "Hermes home " + displayRoot + " · " + strings.Join(parts, " · ")
}

func renderEmptyStartupBanner(footer *fe.Footer, extFooter string, mark fe.Mark, width, maxRows int, p palette) []string {
	return renderEmptyStartupBannerWithData(footer, extFooter, mark, nil, nil, "", width, maxRows, p, true, false)
}

func renderEmptyStartupBannerWithData(footer *fe.Footer, extFooter string, mark fe.Mark, welcome *WelcomeData, chrome *ChromeState, appVersion string, width, maxRows int, p palette, toolsOpen, skillsOpen bool) []string {
	if maxRows <= 0 || width < 16 {
		return nil
	}
	const (
		pigTop      = "#25C99B" // PiG emerald bright (top rows)
		pigMid      = "#48A381" // PiG emerald mid    (middle rows)
		pigBot      = "#32775E" // PiG emerald deep   (bottom rows)
		goldPrimary = "#FFD700" // hermes DARK_SEEDS.primary (top rows)
		goldAccent  = "#FFBF00" // hermes DARK_SEEDS.accent  (middle rows)
		bronzeEdge  = "#CD7F32" // hermes DARK_SEEDS.border  (bottom rows + box edge)
		creamText   = "#FFF8DC" // hermes DARK_SEEDS.text
		omhSky      = "#00CED1"
	)
	isOMH := isOMHRuntime(footer, mark)

	var out []string

	stopFor := func(i, total int, top, mid, bot string) string {
		if total <= 3 {
			switch i {
			case 0:
				return top
			case 1:
				return mid
			default:
				return bot
			}
		}
		switch {
		case i < 2:
			return top
		case i < 4:
			return mid
		default:
			return bot
		}
	}

	renderDualBanner := func(left, right []string, sep string) {
		total := len(right)
		for i, rline := range right {
			pg := stopFor(i, total, pigTop, pigMid, pigBot)
			gg := stopFor(i, total, goldPrimary, goldAccent, bronzeEdge)
			out = append(out, " "+fgBold(pg, left[i])+sep+fgBold(gg, rline))
		}
	}

	if maxRows >= 12 {
		out = append(out, "")
	}

	// Upstream ui-tui/src/components/branding.tsx:Banner responsive tiers:
	// - Full 6-row block art when cols >= 104 (upstream LOGO_WIDTH+2 = 104)
	// - Compact 3-row ruled banner when cols >= 58 (COMPACT_FROM = 58)
	// - Text fallback below 58.
	useCompactRuleBanner := !isOMH && width >= 58 && width < 104
	switch {
	case isOMH && width >= 122 && maxRows >= 9:
		renderDualBanner(pigBlockPrefix, omhBlockBanner, "  ")
	case !isOMH && width >= 104 && maxRows >= 9:
		renderDualBanner(pigBlockPrefix, hermesBlockBanner, "  ")
	case useCompactRuleBanner && maxRows >= 4:
		w := max(28, width-4)
		brand := "PiG-Hermes"
		tag := "PiG-Hermes · Messenger of the Digital Gods"
		f := truncatePlain(brand, max(1, w-4))
		slack := max(0, w-visibleWidth(f)-2)
		left := slack / 2
		topRule := strings.Repeat("─", left) + " " + f + " " + strings.Repeat("─", slack-left)
		tf := truncatePlain(tag, w)
		tslack := max(0, w-visibleWidth(tf))
		tleft := tslack / 2
		midLine := strings.Repeat(" ", tleft) + tf + strings.Repeat(" ", tslack-tleft)
		botRule := strings.Repeat("─", w)
		out = append(out, " "+fg(goldPrimary, topRule))
		out = append(out, " "+fg("#B8860B", midLine))
		out = append(out, " "+fg(goldPrimary, botRule))
	case isOMH && width >= 60 && maxRows >= 6:
		renderDualBanner(pigCompactPrefix, omhCompactBanner, "  ")
	case !isOMH && width >= 38 && maxRows >= 6:
		renderDualBanner(pigCompactPrefix, hermesCompactBanner, "  ")
	default:
		title := "HERMES"
		if isOMH {
			title = "OH-MY-HERMES"
		}
		out = append(out, " "+fgBold(pigTop, "PIG")+" "+fgBold(goldPrimary, title))
	}

	if !useCompactRuleBanner && len(out) < maxRows {
		subtitle := "☤ PiG-Hermes · Messenger of the Digital Gods"
		if isOMH {
			subtitle = "☤ Oh-My-Hermes PiG · Crowned Winged-Pig Orchestration"
		}
		out = append(out, " "+fg("#B8860B", truncatePlain(subtitle, width-2)))
	}
	// Upstream SessionPanel: two-column rounded box with caduceus braille art +
	// model/cwd/session on the left and brand header + Available Tools / Skills
	// accordions on the right (matching ui-tui/src/components/branding.tsx).
	if maxRows-len(out) >= 4 && width >= 36 {
		out = append(out, "")
		box := renderUpstreamSessionPanel(footer, extFooter, welcome, chrome, appVersion, isOMH, width, p, toolsOpen, skillsOpen)
		if len(out)+len(box) <= maxRows {
			out = append(out, box...)
		} else if len(out)+len(box) > maxRows && maxRows > len(out)+2 {
			// Clip cleanly to available rows (e.g. when a FloatBox overlay shrinks transcriptH,
			// matching upstream slash_scroll.txt where the top of SessionPanel stays visible).
			out = append(out, box[:maxRows-len(out)]...)
		}
	}

	if len(out) > maxRows {
		out = out[:maxRows]
	}
	return out
}

// isStartupResourceDump detects PiG's startup [Context]/[Skills]/[Prompts]/[Extensions]
// text block so the Hermes frontend can frame it inside a rounded ╭───╮ panel.
func isStartupResourceDump(lines []string) bool {
	hits := 0
	for _, l := range lines {
		plain := strings.TrimSpace(stripANSI(l))
		switch plain {
		case "[Context]", "[Skills]", "[Prompts]", "[Extensions]", "[Themes]":
			hits++
		}
	}
	return hits >= 2
}

func renderStartupResourcePanel(lines []string, width int, p palette) []string {
	var inner []string
	innerW := width - 6
	if innerW < 20 {
		innerW = 20
	}
	for _, l := range lines {
		plain := strings.TrimRight(stripANSI(l), " \t")
		trimmed := strings.TrimSpace(plain)
		if trimmed == "" {
			if len(inner) > 0 && inner[len(inner)-1] != "" {
				inner = append(inner, "")
			}
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			label := strings.TrimSuffix(strings.TrimPrefix(trimmed, "["), "]")
			inner = append(inner, fgBold(p.label, label))
			continue
		}
		for _, w := range wrapPlainWords(trimmed, innerW-2) {
			inner = append(inner, "  "+fg(p.muted, w))
		}
	}
	for len(inner) > 0 && inner[len(inner)-1] == "" {
		inner = inner[:len(inner)-1]
	}
	if len(inner) == 0 {
		return lines
	}
	return append(renderRoundedBox("☤ Session Context", inner, width, p.border, p.primary), "")
}

// renderHelpHintBox renders Hermes's `?` quick help card (matching
// ui-tui/src/components/helpHint.tsx) in a rounded primary-colored box above
// the composer.
func renderHelpHintBox(width int, p palette) []string {
	commands := [][2]string{
		{"/help", "full list of commands + hotkeys"},
		{"/clear", "start a new session"},
		{"/resume", "switch live or resume past sessions"},
		{"/details", "control transcript detail level"},
		{"/copy", "copy selection or last assistant message"},
		{"/quit", "exit pig-hermes"},
	}
	hotkeys := [][2]string{
		{"Cmd+C", "copy selection"},
		{"Ctrl+C", "clear draft / interrupt / exit"},
		{"Cmd+D", "exit"},
		{"Cmd+G / Alt+G", "open $EDITOR (Alt+G fallback for VSCode/Cursor)"},
		{"Cmd+L", "redraw / repaint"},
		{"Cmd+V / /paste", "paste text; /paste attaches clipboard image"},
		{"Esc Esc", "discard draft (recall with ↑)"},
		{"Esc Esc", "empty composer, idle: Esc then Esc browses earlier prompts to edit (/rewind)"},
	}

	labelW := 0
	for _, kv := range commands {
		if w := visibleWidth(kv[0]); w > labelW {
			labelW = w
		}
	}
	for _, kv := range hotkeys {
		if w := visibleWidth(kv[0]); w > labelW {
			labelW = w
		}
	}
	colW := labelW + 2

	inner := []string{
		fgBold(p.primary, "? quick help") + fg(p.muted, "  ·  type /help for the full panel  ·  backspace to dismiss"),
		"",
		fgBold(p.accent, "Common commands"),
	}
	for _, kv := range commands {
		pad := colW - visibleWidth(kv[0])
		if pad < 1 {
			pad = 1
		}
		inner = append(inner, fg(p.label, kv[0])+strings.Repeat(" ", pad)+fg(p.muted, kv[1]))
	}
	inner = append(inner, "", fgBold(p.accent, "Hotkeys"))
	for _, kv := range hotkeys {
		pad := colW - visibleWidth(kv[0])
		if pad < 1 {
			pad = 1
		}
		inner = append(inner, fg(p.label, kv[0])+strings.Repeat(" ", pad)+fg(p.muted, kv[1]))
	}
	// Auto-size box width to fit widest row (matching upstream ui-tui/src/components/helpHint.tsx
	// alignSelf="flex-start", borderStyle="round", paddingX=1 -> maxContentW + 4 border/pad + 2 outer).
	maxContentW := 0
	for _, l := range inner {
		if w := visibleWidth(l); w > maxContentW {
			maxContentW = w
		}
	}
	boxW := maxContentW + 6
	if boxW > width {
		boxW = width
	}
	return renderRoundedBox("", inner, boxW, p.primary, p.primary)
}

// renderMergedExtStatusRule formats pig-hermes's extension footer line into
// Hermes's single horizontal StatusRule above the ❯ composer, prepending the
// live busy spinner when a Working node is active.
func renderMergedExtStatusRule(extLine string, working *fe.Working, spinFrame int, width int, p palette) string {
	prefix := " " + fg(p.border, "─") + " "
	if working != nil {
		frames := working.Frames
		if len(frames) == 0 {
			frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
		}
		frame := frames[spinFrame%len(frames)]
		msg := strings.TrimSpace(working.Message)
		if msg == "" {
			msg = "Working…"
		}
		prefix += fg(p.accent, frame+" "+msg) + fg(p.dim, " │ ")
	}
	return truncateANSI(prefix+strings.TrimLeft(extLine, " "), width)
}

// paintLocked renders the current tree to the full alternate-screen viewport
// using DEC 2026 synchronized updates, default-terminal-background row padding
// (paintRowOnBg), and row-level differential painting.
func (s *session) paintLocked() error {
	if s.env.Out == nil {
		return nil
	}
	cols := s.cols
	if cols <= 0 {
		cols = 80
	}
	rows := s.rows
	if rows <= 0 {
		rows = 24
	}

	s.enterAltScreenLocked()

	lines := s.composeFrameLocked(cols, rows)
	if len(lines) > rows {
		lines = lines[:rows]
	}
	for len(lines) < rows {
		lines = append(lines, "")
	}
	noColor := noColorEnabled() || (s.env.Getenv != nil && s.env.Getenv("NO_COLOR") != "") || s.colorPolicy.level == ColorLevelNone
	painted := make([]string, rows)
	for i, line := range lines {
		if noColor {
			line = stripANSI(line)
		} else if s.colorPolicy.level < ColorLevelTrue {
			line = downgradeLineColors(line, s.colorPolicy)
		}
		painted[i] = paintRowOnBg(line, s.theme.background, cols)
		if noColor {
			painted[i] = stripANSI(painted[i])
		} else if s.colorPolicy.level < ColorLevelTrue {
			painted[i] = downgradeLineColors(painted[i], s.colorPolicy)
		}
	}
	fullRedraw := len(s.prevLines) != rows || s.prevWidth != cols || s.prevHeight != rows
	if !fullRedraw && slicesEqual(painted, s.prevLines) {
		return nil
	}

	var b strings.Builder
	if s.syncOutput {
		b.WriteString(decBSU) // begin sync update (gated on terminal capability)
	}
	b.WriteString("\x1b[?25l") // hide hardware cursor during paint

	if fullRedraw {
		b.WriteString("\x1b[2J\x1b[H")
		for i, line := range painted {
			if i > 0 {
				b.WriteString("\r\n")
			}
			b.WriteString(line)
		}
	} else {
		for i, line := range painted {
			if s.prevLines[i] == line {
				continue
			}
			fmt.Fprintf(&b, "\x1b[%d;1H", i+1)
			b.WriteString(line)
		}
	}
	if s.cursorRow >= 0 && s.cursorCol >= 0 {
		fmt.Fprintf(&b, "\x1b[%d;%dH\x1b[?25h", s.cursorRow+1, s.cursorCol+1)
	} else {
		b.WriteString("\x1b[?25l")
	}
	if title := s.composeWindowTitleLocked(); title != "" && title != s.lastWindowTitle {
		s.lastWindowTitle = title
		fmt.Fprintf(&b, "\x1b]2;%s\x07", title)
	}
	if s.syncOutput {
		b.WriteString(decESU) // end sync update
	}
	_, err := io.WriteString(s.env.Out, b.String())
	if err != nil {
		return err
	}
	s.prevLines = append(s.prevLines[:0], painted...)
	s.prevWidth = cols
	s.prevHeight = rows
	return nil
}

func slicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// composeWindowTitleLocked formats the terminal window title matching upstream
// ui-tui/src/app/useMainApp.ts + domain/paths.ts:composeTabTitle:
//
//	`<marker> <session name> · <model> · <cwd>` (omitting empty segments).
func (s *session) composeWindowTitleLocked() string {
	var footer *fe.Footer
	var working *fe.Working
	for _, entry := range s.dockNodes {
		switch v := entry.node.(type) {
		case fe.Footer:
			cp := v
			footer = &cp
		case fe.Working:
			cp := v
			working = &cp
		}
	}
	if footer == nil && s.lastFooter != nil {
		cp := *s.lastFooter
		footer = &cp
	}
	model := ""
	cwd := ""
	sessionName := ""
	if footer != nil {
		model = strings.TrimSpace(footer.Model)
		if idx := strings.LastIndex(model, "/"); idx >= 0 {
			model = model[idx+1:]
		}
		cwd = strings.TrimSpace(footer.Cwd)
		sessionName = strings.TrimSpace(footer.SessionName)
	}
	if sessionName == "" && s.chromeState != nil {
		sessionName = strings.TrimSpace(s.chromeState.SessionTitle)
	}
	if cwd == "" && s.welcomeData != nil {
		cwd = strings.TrimSpace(s.welcomeData.Cwd)
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if model == "" {
		return "Hermes"
	}
	marker := "✓"
	if working != nil {
		marker = "⏳"
	} else if len(s.overlays) > 0 {
		isBrowsingOverlay := false
		for _, ovEntry := range s.overlays {
			if ov, ok := ovEntry.node.(fe.Overlay); ok && len(ov.Lines) > 0 {
				if _, ok := extractHermesOverlayJSON(ov.Lines); ok {
					isBrowsingOverlay = true
					break
				}
			}
		}
		if !isBrowsingOverlay {
			marker = "⚠"
		}
	}
	var segs []string
	if sessionName != "" {
		rs := []rune(sessionName)
		if len(rs) > 28 {
			sessionName = string(rs[:27]) + "…"
		}
		segs = append(segs, sessionName)
	}
	segs = append(segs, model)
	if cwd != "" {
		short := cwd
		if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(short, home) {
			short = "~" + short[len(home):]
		}
		rs := []rune(short)
		if len(rs) > 24 {
			short = "…" + string(rs[len(rs)-23:])
		}
		segs = append(segs, short)
	}
	return marker + " " + strings.Join(segs, " · ")
}

// renderHermesSystemLines intercepts PiG's stock `[hermes-surface]` / `[hermes-plugin]`
// custom message blocks and renders them in upstream Hermes's ` ·  <text>` format
// (matching ui-tui/src/components/messageLine.tsx + domain/roles.ts).
func renderHermesSystemLines(lines []string, width int, p palette) ([]string, bool) {
	if len(lines) == 0 {
		return nil, false
	}
	firstIdx := -1
	for i, l := range lines {
		trimmed := strings.TrimSpace(stripANSI(l))
		if trimmed == "" {
			continue
		}
		if trimmed == "[hermes-surface]" || trimmed == "[hermes-plugin]" {
			firstIdx = i
		}
		break
	}
	if firstIdx < 0 {
		return nil, false
	}
	// Upstream ui-tui/src/components/messageLine.tsx wraps system messages inside
	// transcriptBodyWidth = width - 4 (1 lead space + `·` + 2 spaces) minus 1 scrollbar col = width - 6.
	bodyW := width - 6
	if bodyW < 16 {
		bodyW = 16
	}
	var bodyLines []string
	for _, raw := range lines[firstIdx+1:] {
		plain := strings.TrimRight(stripANSI(raw), " \t")
		bodyLines = append(bodyLines, strings.TrimLeft(plain, " "))
	}
	for len(bodyLines) > 0 && strings.TrimSpace(bodyLines[0]) == "" {
		bodyLines = bodyLines[1:]
	}
	if len(bodyLines) > 0 && strings.TrimSpace(bodyLines[0]) == "HERMES:SLASH_ECHO_ONLY" {
		return []string{"HERMES:SLASH_ECHO_ONLY"}, true
	}
	if len(bodyLines) > 0 && strings.TrimSpace(bodyLines[0]) == "HERMES:HELP_PANEL" {
		return renderHermesHelpPanel(bodyLines[1:], width, p), true
	}
	if len(bodyLines) > 0 && strings.TrimSpace(bodyLines[0]) == "HERMES:CLARIFY_SETTLED" {
		return renderHermesClarifySettled(bodyLines[1:], width, p), true
	}
	if len(bodyLines) > 0 && strings.TrimSpace(bodyLines[0]) == "HERMES:CLARIFY_CANCELLED" {
		return renderHermesClarifyCancelled(lines[firstIdx+1:], width, p), true
	}
	// Upstream ui-tui/src/components/messageLine.tsx:27,88,197-208:
	// system messages longer than SYSTEM_COLLAPSE_CHARS (400) collapse by default
	// to ` ·  ▸ <firstLine> — <N> chars`.
	const systemCollapseChars = 400
	fullText := strings.TrimSpace(strings.Join(bodyLines, "\n"))
	// Match JavaScript UTF-16 `.length` (ui-tui/src/components/messageLine.tsx:201)
	// so non-BMP emoji like 🎭 (U+1F3AD) count as 2 code units.
	utf16Len := 0
	for _, r := range fullText {
		if r > 0xFFFF {
			utf16Len += 2
		} else {
			utf16Len++
		}
	}
	if utf16Len > systemCollapseChars {
		firstLine := strings.TrimSpace(bodyLines[0])
		if r := []rune(firstLine); len(r) > 120 {
			firstLine = string(r[:120])
		}
		if firstLine == "" {
			firstLine = "System message"
		}
		summary := fmt.Sprintf("%s — %s chars", firstLine, fmtCommaInt(utf16Len))
		return []string{" " + fg(p.muted, "·") + "  " + fg(p.accent, "▸ ") + fg(p.muted, truncatePlain(summary, max(10, bodyW-2)))}, true
	}
	var out []string
	firstContent := true
	for _, raw := range lines[firstIdx+1:] {
		plain := strings.TrimRight(stripANSI(raw), " \t")
		trimmed := strings.TrimSpace(plain)
		if trimmed == "" {
			if !firstContent {
				out = append(out, "")
			}
			continue
		}
		body := strings.TrimLeft(plain, " ")
		wrapped := wrapPreserveSpaces(body, bodyW)
		for _, w := range wrapped {
			if firstContent {
				out = append(out, " "+fg(p.muted, "·")+"  "+fg(p.muted, w))
				firstContent = false
			} else {
				out = append(out, "    "+fg(p.muted, w))
			}
		}
	}
	if firstContent {
		return nil, true
	}
	return out, true
}

// wrapPreserveSpaces wraps s at space runs without collapsing multiple internal
// spaces, matching Ink's Text wrap="wrap" behavior (e.g. `Queue is empty.  Usage:`
// and `Usage: /moa <prompt>  (runs ...)`).
func wrapPreserveSpaces(s string, maxW int) []string {
	if maxW <= 1 || visibleWidth(s) <= maxW {
		return []string{s}
	}
	var lines []string
	rest := s
	for visibleWidth(rest) > maxW {
		// Find the last space position where prefix width <= maxW.
		runes := []rune(rest)
		w := 0
		breakIdx := -1
		limitIdx := len(runes)
		for i, r := range runes {
			rw := runeWidth(r)
			if w+rw > maxW {
				limitIdx = i
				break
			}
			w += rw
			if r == ' ' {
				breakIdx = i
			}
		}
		if breakIdx > 0 {
			lines = append(lines, strings.TrimRight(string(runes[:breakIdx]), " "))
			// Mirror Ink/wrap-ansi: when the space falls on the exact maxW boundary
			// (breakIdx+1 == limitIdx), wrap-ansi keeps 1 leading space on the next line.
			next := string(runes[breakIdx+1:])
			if breakIdx+1 == limitIdx {
				rest = " " + strings.TrimLeft(next, " ")
			} else {
				rest = strings.TrimLeft(next, " ")
			}
		} else {
			if limitIdx <= 0 {
				limitIdx = 1
			}
			lines = append(lines, string(runes[:limitIdx]))
			rest = string(runes[limitIdx:])
		}
	}
	if rest != "" {
		lines = append(lines, rest)
	}
	return lines
}

func renderHermesHelpPanel(lines []string, width int, p palette) []string {
	boxW := width - 4
	if boxW < 40 {
		boxW = max(24, width-2)
	}
	innerW := boxW - 6
	if innerW < 20 {
		innerW = 20
	}
	const keyColW = 20
	var inner []string
	inner = append(inner, "")
	firstSection := true
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, "TITLE:"):
			if !firstSection {
				inner = append(inner, "")
			}
			firstSection = false
			inner = append(inner, fgBold(p.accent, strings.TrimPrefix(trimmed, "TITLE:")))
		case strings.HasPrefix(trimmed, "TEXT:"):
			if !firstSection {
				inner = append(inner, "")
			}
			firstSection = false
			inner = append(inner, fg(p.muted, truncatePlain(strings.TrimPrefix(trimmed, "TEXT:"), innerW)))
		case strings.HasPrefix(trimmed, "ROW:"):
			rest := strings.TrimPrefix(trimmed, "ROW:")
			k, v, _ := strings.Cut(rest, "§§")
			if k == "+Enter" {
				k = `\+Enter`
			}
			kw := visibleWidth(k)
			var line string
			if kw < keyColW {
				line = fg(p.label, k) + strings.Repeat(" ", keyColW-kw) + fg(p.muted, v)
			} else {
				line = fg(p.label, k) + fg(p.muted, v)
			}
			inner = append(inner, truncateANSI(line, innerW))
		}
	}
	inner = append(inner, "")
	borderTop := " " + fg(p.border, "╭"+strings.Repeat("─", boxW-2)+"╮")
	borderBot := " " + fg(p.border, "╰"+strings.Repeat("─", boxW-2)+"╯")
	out := make([]string, 0, len(inner)+4)
	out = append(out, borderTop)
	for _, row := range inner {
		out = append(out, " "+fg(p.border, "│")+"  "+padOrClipVisible(row, innerW)+"  "+fg(p.border, "│"))
	}
	out = append(out, borderBot, "", "")
	return out
}

func isHermesSystemNode(n fe.Node) bool {
	v, ok := n.(fe.Lines)
	if !ok {
		return false
	}
	for _, l := range v.Lines {
		trimmed := strings.TrimSpace(stripANSI(l))
		if trimmed == "" {
			continue
		}
		return trimmed == "[hermes-surface]" || trimmed == "[hermes-plugin]"
	}
	return false
}

// applyTranscriptScrollbar paints upstream's 1-col right-edge scrollbar (`│` track,
// `┃` thumb) onto visibleTranscript when total > len(visibleTranscript).
func applyTranscriptScrollbar(visible []string, total, top, width int, p palette) {
	vp := len(visible)
	if vp <= 0 || total <= vp || width < 10 {
		return
	}
	thumb := (vp*vp + total/2) / total
	if thumb < 1 {
		thumb = 1
	}
	if thumb > vp {
		thumb = vp
	}
	travel := vp - thumb
	if travel < 1 {
		travel = 1
	}
	denom := total - vp
	if denom < 1 {
		denom = 1
	}
	thumbTop := (top*travel + denom/2) / denom
	if thumbTop < 0 {
		thumbTop = 0
	}
	if thumbTop+thumb > vp {
		thumbTop = vp - thumb
	}
	contentW := width - 1
	for r := 0; r < vp; r++ {
		glyph := fg(p.dim, "│")
		if r >= thumbTop && r < thumbTop+thumb {
			glyph = fg(p.border, "┃")
		}
		base := visible[r]
		vis := visibleWidth(base)
		if vis > contentW {
			base = truncateANSI(base, contentW)
			vis = visibleWidth(base)
		}
		if vis < contentW {
			base += strings.Repeat(" ", contentW-vis)
		}
		visible[r] = base + glyph
	}
}

// compositeLeftOverlay composites a left-anchored overlay (such as `?` quick help)
// over the bottom rows of visibleTranscript while preserving any background cells
// to the right of the overlay (matching upstream Ink `position="absolute" bottom="100%"`).
func compositeLeftOverlay(visible, overlay []string, width int) {
	vp := len(visible)
	oh := len(overlay)
	if vp == 0 || oh == 0 {
		return
	}
	startRow := vp - oh
	if startRow < 0 {
		overlay = overlay[-startRow:]
		startRow = 0
	}
	for i, ovLine := range overlay {
		r := startRow + i
		if r < 0 || r >= vp {
			continue
		}
		ovW := visibleWidth(ovLine)
		bg := visible[r]
		bgW := visibleWidth(bg)
		if bgW <= ovW {
			visible[r] = ovLine
			continue
		}
		tail := sliceANSIFrom(bg, ovW)
		visible[r] = ovLine + resetAll + tail
	}
}

// sliceANSIFrom returns the substring of s starting at visible column startCol,
// preserving any ANSI SGR state active at startCol.
func sliceANSIFrom(s string, startCol int) string {
	if startCol <= 0 || s == "" {
		return s
	}
	col := 0
	var activeSGR strings.Builder
	i := 0
	for i < len(s) && col < startCol {
		if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '[' {
			j := i + 2
			for j < len(s) && !(s[j] >= 0x40 && s[j] <= 0x7e) {
				j++
			}
			if j < len(s) {
				j++
			}
			seq := s[i:j]
			if seq == "\x1b[0m" || seq == "\x1b[m" {
				activeSGR.Reset()
			} else if strings.HasSuffix(seq, "m") {
				activeSGR.WriteString(seq)
			}
			i = j
			continue
		}
		// Decode next UTF-8 rune
		var r rune
		var size int
		for k, ru := range s[i:] {
			r = ru
			size = len(string(ru))
			_ = k
			break
		}
		if size == 0 {
			break
		}
		col += runeWidth(r)
		i += size
	}
	if i >= len(s) {
		return ""
	}
	return activeSGR.String() + s[i:]
}

func isSteerQueuedSystemNode(n fe.Node) bool {
	v, ok := n.(fe.Lines)
	if !ok {
		return false
	}
	for _, l := range v.Lines {
		if strings.Contains(stripANSI(l), "steer queued — arrives after next tool call:") {
			return true
		}
	}
	return false
}

func isClarifyTranscriptSystemNode(n fe.Node) bool {
	v, ok := n.(fe.Lines)
	if !ok {
		return false
	}
	for _, l := range v.Lines {
		plain := strings.TrimSpace(stripANSI(l))
		if plain == "HERMES:CLARIFY_SETTLED" || plain == "HERMES:CLARIFY_CANCELLED" {
			return true
		}
	}
	return false
}

// renderHermesClarifySettled renders upstream ui-tui/src/app/useMainApp.ts:912-918
// and clarifyTranscript.ts:16-29: collapsed `Clarify("N question(s)")` trail,
// turn divider `───`, and `❯ question → answer` user bubble.
func renderHermesClarifySettled(bodyLines []string, width int, p palette) []string {
	const mutedGold = "#B8860B"
	qCount := 1
	answerLines := bodyLines
	if len(bodyLines) >= 2 {
		if n, err := strconv.Atoi(strings.TrimSpace(bodyLines[0])); err == nil && n > 0 {
			qCount = n
			answerLines = bodyLines[1:]
		}
	}
	qLabel := fmt.Sprintf("%d question", qCount)
	if qCount != 1 {
		qLabel = fmt.Sprintf("%d questions", qCount)
	}
	var out []string
	header := fmt.Sprintf(" \x1b[2m%s└─ %s▾ %sTool calls (1)%s",
		fgSeq(mutedGold), fgSeq(p.accent), fgSeq(mutedGold), resetAll)
	row := fmt.Sprintf(" \x1b[2m%s  └─ %s%s%s",
		fgSeq(mutedGold), resetAll, fg(p.accent, "● "), fg(p.text, fmt.Sprintf(`Clarify("%s")`, qLabel)))
	out = append(out, truncateANSI(header, width), truncateANSI(row, width), "")
	out = append(out, " "+fg(p.border, "───"), "")
	userText := strings.TrimSpace(strings.Join(answerLines, "\n"))
	if userText != "" {
		out = append(out, renderMarkdownNode(fe.MarkdownText{Role: fe.RoleUser, Text: userText}, width, p)...)
	}
	return out
}

// renderHermesClarifyCancelled renders upstream ui-tui/src/app/useMainApp.ts:852-858
// (`formatAbandonedClarify`): preserves leading 2-space indent on child lines so
// ` ·  ask (1 questions)` is followed by `      · <q> (no answer)` and `      (cancelled)`.
func renderHermesClarifyCancelled(rawLines []string, width int, p palette) []string {
	bodyW := width - 5
	if bodyW < 16 {
		bodyW = 16
	}
	var out []string
	seenMarker := false
	firstContent := true
	for _, raw := range rawLines {
		plain := strings.TrimRight(stripANSI(raw), " \t")
		trimmed := strings.TrimSpace(plain)
		if !seenMarker {
			if trimmed == "HERMES:CLARIFY_CANCELLED" {
				seenMarker = true
			}
			continue
		}
		if trimmed == "" {
			continue
		}
		if firstContent {
			out = append(out, truncateANSI(" "+fg(p.muted, "·")+"  "+fg(p.muted, trimmed), width))
			firstContent = false
		} else {
			// Strip only the host's base 1-space indent if any, preserving the 2-space sub-indent.
			sub := strings.TrimPrefix(plain, " ")
			out = append(out, truncateANSI("    "+fg(p.muted, sub), width))
		}
	}
	if len(out) > 0 {
		out = append(out, "")
	}
	return out
}
