package frontend

import (
	"encoding/base64"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

// screenPoint is a 0-based (row, col) coordinate in the terminal viewport.
type screenPoint struct {
	row int
	col int
}

// transcriptSelection holds alt-screen transcript click-drag / multi-click
// text selection state, porting upstream hermes-ink/src/ink/selection.ts.
type transcriptSelection struct {
	anchor     *screenPoint
	focus      *screenPoint
	isDragging bool
	anchorKind string // "", "word", "line"
	anchorLo   screenPoint
	anchorHi   screenPoint

	lastClickAt  time.Time
	lastClickRow int
	lastClickCol int
	clickCount   int
	lastPressAlt bool
}

func (ts *transcriptSelection) hasSelection() bool {
	return ts.anchor != nil && ts.focus != nil
}

func (ts *transcriptSelection) clear() {
	ts.anchor = nil
	ts.focus = nil
	ts.isDragging = false
	ts.anchorKind = ""
	ts.lastPressAlt = false
}

func (ts *transcriptSelection) start(row, col int, alt bool) {
	ts.anchor = &screenPoint{row: row, col: col}
	ts.focus = nil
	ts.isDragging = true
	ts.anchorKind = ""
	ts.lastPressAlt = alt
}

func (ts *transcriptSelection) update(row, col int) {
	if !ts.isDragging {
		return
	}
	// Sub-pixel anchor-cell tremor guard (selection.ts:106).
	if ts.focus == nil && ts.anchor != nil && ts.anchor.row == row && ts.anchor.col == col {
		return
	}
	ts.focus = &screenPoint{row: row, col: col}
}

func (ts *transcriptSelection) finish() {
	ts.isDragging = false
}

func (ts *transcriptSelection) bounds() (start, end screenPoint, ok bool) {
	if ts.anchor == nil || ts.focus == nil {
		return screenPoint{}, screenPoint{}, false
	}
	a, b := *ts.anchor, *ts.focus
	if a.row > b.row || (a.row == b.row && a.col > b.col) {
		a, b = b, a
	}
	return a, b, true
}

// isWordChar matches upstream selection.ts WORD_CHAR: /[\p{L}\p{N}_/.\-+~\\]/u.
func isWordChar(r rune) bool {
	if unicode.IsLetter(r) || unicode.IsDigit(r) {
		return true
	}
	switch r {
	case '_', '/', '.', '-', '+', '~', '\\':
		return true
	}
	return false
}

func charClass(r rune) int {
	if unicode.IsSpace(r) {
		return 0
	}
	if isWordChar(r) {
		return 1
	}
	return 2
}

// wordBoundsAt returns inclusive cell-column bounds of the word at col on rowText.
func wordBoundsAt(plainLine string, col int) (lo, hi int) {
	runes := []rune(plainLine)
	if len(runes) == 0 {
		return 0, 0
	}
	// Map cell column -> rune index.
	cellToRune := make([]int, 0, len(runes)*2)
	runeStartCol := make([]int, len(runes))
	runeEndCol := make([]int, len(runes))
	c := 0
	for i, r := range runes {
		w := runeWidth(r)
		if w < 1 {
			w = 1
		}
		runeStartCol[i] = c
		runeEndCol[i] = c + w - 1
		for range w {
			cellToRune = append(cellToRune, i)
		}
		c += w
	}
	if col < 0 {
		col = 0
	}
	if col >= len(cellToRune) {
		col = len(cellToRune) - 1
	}
	ri := cellToRune[col]
	cls := charClass(runes[ri])
	l, r := ri, ri
	for l > 0 && charClass(runes[l-1]) == cls {
		l--
	}
	for r+1 < len(runes) && charClass(runes[r+1]) == cls {
		r++
	}
	return runeStartCol[l], runeEndCol[r]
}

// selectWordAt performs double-click word selection at (row, col).
func (ts *transcriptSelection) selectWordAt(row, col int, plainLine string) {
	lo, hi := wordBoundsAt(plainLine, col)
	ts.anchor = &screenPoint{row: row, col: lo}
	ts.focus = &screenPoint{row: row, col: hi}
	ts.anchorKind = "word"
	ts.anchorLo = screenPoint{row: row, col: lo}
	ts.anchorHi = screenPoint{row: row, col: hi}
	ts.isDragging = true
}

// selectLineAt performs triple-click line selection at row.
func (ts *transcriptSelection) selectLineAt(row, width int) {
	if width < 1 {
		width = 1
	}
	ts.anchor = &screenPoint{row: row, col: 0}
	ts.focus = &screenPoint{row: row, col: width - 1}
	ts.anchorKind = "line"
	ts.anchorLo = screenPoint{row: row, col: 0}
	ts.anchorHi = screenPoint{row: row, col: width - 1}
	ts.isDragging = true
}

// extractSelectedTranscriptText extracts selected cells from rendered plain rows,
// rejoining soft-wrapped rows (softWrap[row] == true), skipping gutter columns
// (noSelectLeft[row]), and trimming trailing spaces and empty edge rows.
// Ports upstream hermes-ink/src/ink/selection.ts:getSelectedText.
func extractSelectedTranscriptText(
	sel *transcriptSelection,
	plainRows []string,
	softWrap []bool,
	noSelectLeft []int,
) string {
	start, end, ok := sel.bounds()
	if !ok || len(plainRows) == 0 {
		return ""
	}
	if start.row < 0 {
		start.row = 0
	}
	if end.row >= len(plainRows) {
		end.row = len(plainRows) - 1
	}
	if start.row > end.row {
		return ""
	}
	var lines []string
	for row := start.row; row <= end.row; row++ {
		plain := plainRows[row]
		rowStart := 0
		if row == start.row {
			rowStart = start.col
		}
		if row < len(noSelectLeft) && rowStart < noSelectLeft[row] {
			rowStart = noSelectLeft[row]
		}
		rowEnd := visibleWidth(plain) - 1
		if row == end.row && end.col < rowEnd {
			rowEnd = end.col
		}
		frag := ""
		if rowStart <= rowEnd {
			frag = sliceCellsPlain(plain, rowStart, rowEnd)
		}
		isSW := row < len(softWrap) && softWrap[row]
		if isSW && len(lines) > 0 {
			lines[len(lines)-1] += frag
		} else {
			lines = append(lines, strings.TrimRight(frag, " "))
		}
	}
	// Trim trailing spaces on final joined lines and trim empty edge rows.
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	lo := 0
	for lo < len(lines) && strings.TrimSpace(lines[lo]) == "" {
		lo++
	}
	hi := len(lines)
	for hi > lo && strings.TrimSpace(lines[hi-1]) == "" {
		hi--
	}
	return strings.Join(lines[lo:hi], "\n")
}

// sliceCellsPlain extracts runes whose cell positions overlap [startCol, endCol] inclusive.
func sliceCellsPlain(plain string, startCol, endCol int) string {
	if startCol > endCol {
		return ""
	}
	var b strings.Builder
	col := 0
	for _, r := range plain {
		w := runeWidth(r)
		if w < 1 {
			w = 1
		}
		if col+w-1 >= startCol && col <= endCol {
			b.WriteRune(r)
		}
		col += w
		if col > endCol {
			break
		}
	}
	return b.String()
}

// highlightSelectionOnRow applies selection background highlight to cells [startCol, endCol]
// on a rendered plain row (preserving text while applying theme.selectedBg).
func highlightSelectionOnRow(renderedLine string, startCol, endCol int, selBgHex string) string {
	if startCol > endCol {
		return renderedLine
	}
	plain := stripANSI(renderedLine)
	bg := bgSeq(selBgHex)
	if bg == "" {
		bg = "\x1b[7m"
	}
	var b strings.Builder
	col := 0
	inSel := false
	for _, r := range plain {
		w := runeWidth(r)
		if w < 1 {
			w = 1
		}
		wantSel := col+w-1 >= startCol && col <= endCol
		if wantSel && !inSel {
			b.WriteString(bg)
			inSel = true
		} else if !wantSel && inSel {
			b.WriteString("\x1b[49;27m")
			inSel = false
		}
		b.WriteRune(r)
		col += w
	}
	if inSel {
		b.WriteString("\x1b[49;27m")
	}
	return b.String()
}

// inputSelection tracks composer text selection (rune offsets) + redo stack +
// paste chips, porting upstream textInput.tsx + domain/pasteExpand.ts.
type inputSelection struct {
	anchor int // -1 when no selection
	focus  int

	lastClickAt     time.Time
	lastClickOffset int
	dragging        bool

	// Redo stack (undo is delegated to env.Undo; we snapshot popped text for Ctrl+Y / Cmd+Shift+Z).
	redoStack []editorSnapshot
	lastText  string
	lastCur   int

	// Collapsed paste chips (`[[ ... ]]` -> full pasted payload).
	pasteChips []composerPasteChip
	expanded   *pasteSpan
}

type editorSnapshot struct {
	text   string
	cursor int
}

type composerPasteChip struct {
	label string
	text  string
}

type pasteSpan struct {
	start int
	end   int
}

func (is *inputSelection) hasRange() bool {
	return is.anchor >= 0 && is.anchor != is.focus
}

func (is *inputSelection) selRange(textLen int) (lo, hi int, ok bool) {
	if is.anchor < 0 || is.anchor == is.focus {
		return 0, 0, false
	}
	a, b := is.anchor, is.focus
	if a > b {
		a, b = b, a
	}
	if a < 0 {
		a = 0
	}
	if b > textLen {
		b = textLen
	}
	if a >= b {
		return 0, 0, false
	}
	return a, b, true
}

func (is *inputSelection) clear() {
	is.anchor = -1
	is.focus = 0
	is.dragging = false
}

// edgePreview ports upstream ui-tui/src/lib/text.ts:edgePreview.
func edgePreview(s string, head, tail int) string {
	one := strings.Join(strings.Fields(s), " ")
	one = strings.ReplaceAll(one, "]]", "] ]")
	runes := []rune(one)
	if len(runes) == 0 {
		return ""
	}
	if len(runes) <= head+tail+4 {
		return one
	}
	h := strings.TrimRight(string(runes[:head]), " \t")
	t := strings.TrimLeft(string(runes[len(runes)-tail:]), " \t")
	return h + ".. " + t
}

// pasteTokenLabel ports upstream ui-tui/src/lib/text.ts:pasteTokenLabel.
func pasteTokenLabel(text string, lineCount int) string {
	preview := edgePreview(text, 16, 28)
	chip := fmt.Sprintf("+%s lines", fmtCompactCount(lineCount))
	if lineCount == 1 {
		chip = "+1 line"
	}
	if preview == "" {
		return fmt.Sprintf("[[ %s ]]", chip)
	}
	if idx := strings.Index(preview, ".. "); idx >= 0 {
		head := strings.TrimRight(preview[:idx], " \t")
		tail := strings.TrimLeft(preview[idx+3:], " \t")
		return fmt.Sprintf("[[ %s.. %s .. %s ]]", head, chip, tail)
	}
	return fmt.Sprintf("[[ %s %s ]]", preview, chip)
}

// shiftPasteSpan ports upstream ui-tui/src/domain/pasteExpand.ts:shiftSpan.
func shiftPasteSpan(prev, next string, span pasteSpan) (pasteSpan, bool) {
	if prev == next {
		return span, true
	}
	pr, nr := []rune(prev), []rune(next)
	maxLen := min(len(pr), len(nr))
	head := 0
	for head < maxLen && pr[head] == nr[head] {
		head++
	}
	tail := 0
	for tail < maxLen-head && pr[len(pr)-1-tail] == nr[len(nr)-1-tail] {
		tail++
	}
	oldEnd := len(pr) - tail
	newEnd := len(nr) - tail
	delta := newEnd - oldEnd
	start, end := span.start, span.end
	switch {
	case oldEnd <= start:
		start += delta
		end += delta
	case head > end:
		// after span: unchanged
	case head >= start && oldEnd <= end:
		end += delta
	case head <= start && oldEnd >= end:
		return pasteSpan{}, false
	case head < start:
		start = head
		end += delta
	default:
		end = newEnd
	}
	if end <= start {
		return pasteSpan{}, false
	}
	return pasteSpan{start: start, end: end}, true
}

// expandPasteChips expands any active `[[ ... ]]` paste chips in text back into
// their full pasted payloads before submission.
func (is *inputSelection) expandPasteChips(text string) string {
	if len(is.pasteChips) == 0 {
		return text
	}
	out := text
	for _, chip := range is.pasteChips {
		if idx := strings.Index(out, chip.label); idx >= 0 {
			out = out[:idx] + chip.text + out[idx+len(chip.label):]
		}
	}
	return out
}

// sgrMouseEvent is a parsed SGR mouse sequence (`\x1b[<btn;col;rowM` or `m`).
type sgrMouseEvent struct {
	button  int // 0=left, 1=middle, 2=right, 64=wheelUp, 65=wheelDown
	motion  bool
	release bool
	shift   bool
	alt     bool
	ctrl    bool
	row     int // 0-based
	col     int // 0-based
}

func parseSGRMouse(data string) (sgrMouseEvent, bool) {
	if !strings.HasPrefix(data, "\x1b[<") || len(data) < 6 {
		return sgrMouseEvent{}, false
	}
	last := data[len(data)-1]
	if last != 'M' && last != 'm' {
		return sgrMouseEvent{}, false
	}
	parts := strings.Split(data[3:len(data)-1], ";")
	if len(parts) != 3 {
		return sgrMouseEvent{}, false
	}
	cb, err1 := strconv.Atoi(parts[0])
	cx, err2 := strconv.Atoi(parts[1])
	cy, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || cx < 1 || cy < 1 {
		return sgrMouseEvent{}, false
	}
	ev := sgrMouseEvent{
		release: last == 'm',
		shift:   cb&4 != 0,
		alt:     cb&8 != 0,
		ctrl:    cb&16 != 0,
		motion:  cb&32 != 0,
		col:     cx - 1,
		row:     cy - 1,
	}
	if cb&64 != 0 {
		ev.button = 64 + (cb & 3)
	} else {
		ev.button = cb & 3
	}
	return ev, true
}

// extractHyperlinkAt inspects an ANSI-styled line for an OSC-8 hyperlink or
// plain-text http(s) URL covering the given 0-based visual column.
func extractHyperlinkAt(ansiLine string, targetCol int) string {
	// 1. Check OSC-8 spans (`\x1b]8;params;url\x1b\\ ... \x1b]8;;\x1b\\` or BEL).
	col := 0
	curURL := ""
	for i := 0; i < len(ansiLine); {
		if ansiLine[i] == '\x1b' && i+1 < len(ansiLine) {
			if ansiLine[i+1] == ']' {
				// OSC sequence
				end := i + 2
				termLen := 1
				for end < len(ansiLine) {
					if ansiLine[end] == '\x07' {
						termLen = 1
						break
					}
					if ansiLine[end] == '\x1b' && end+1 < len(ansiLine) && ansiLine[end+1] == '\\' {
						termLen = 2
						break
					}
					end++
				}
				if end < len(ansiLine) {
					body := ansiLine[i+2 : end]
					if strings.HasPrefix(body, "8;") {
						rest := body[2:]
						if semi := strings.IndexByte(rest, ';'); semi >= 0 {
							curURL = rest[semi+1:]
						}
					}
					i = end + termLen
					continue
				}
			} else if ansiLine[i+1] == '[' {
				j := i + 2
				for j < len(ansiLine) && (ansiLine[j] < 0x40 || ansiLine[j] > 0x7e) {
					j++
				}
				if j < len(ansiLine) {
					i = j + 1
					continue
				}
			}
		}
		r, sz := utf8.DecodeRuneInString(ansiLine[i:])
		w := runeWidth(r)
		if w < 1 {
			w = 1
		}
		if curURL != "" && targetCol >= col && targetCol < col+w {
			return curURL
		}
		col += w
		i += sz
	}

	// 2. Fallback: plain-text http(s):// URL under targetCol.
	plain := stripANSI(ansiLine)
	for _, prefix := range []string{"https://", "http://"} {
		search := 0
		for search < len(plain) {
			idx := strings.Index(plain[search:], prefix)
			if idx < 0 {
				break
			}
			start := search + idx
			end := start
			for end < len(plain) && plain[end] != ' ' && plain[end] != '\t' && plain[end] != '<' && plain[end] != '>' {
				end++
			}
			raw := reMdTrailingURLPunct.ReplaceAllString(plain[start:end], "")
			startCol := visibleWidth(plain[:start])
			endCol := startCol + visibleWidth(raw)
			if targetCol >= startCol && targetCol < endCol {
				return raw
			}
			search = end
		}
	}
	return ""
}

// writeClipboardOSC52 writes text to the terminal clipboard via OSC 52,
// wrapping in DCS passthrough for tmux/screen (matching upstream ui-tui/src/lib/osc52.ts).
func writeClipboardOSC52(out io.Writer, getenv func(string) string, text string) {
	if out == nil || text == "" {
		return
	}
	// Honor explicit disable env vars.
	for _, k := range []string{"HERMES_TUI_CLIPBOARD_OSC52", "HERMES_TUI_COPY_OSC52"} {
		if envBoolOff(getenvOrOS(getenv, k)) {
			return
		}
	}
	b64 := base64.StdEncoding.EncodeToString([]byte(text))
	osc := "\x1b]52;c;" + b64 + "\x07"
	if getenvOrOS(getenv, "TMUX") != "" {
		// tmux DCS passthrough doubles ESC bytes.
		osc = "\x1bPtmux;\x1b" + osc + "\x1b\\"
	} else if strings.HasPrefix(getenvOrOS(getenv, "TERM"), "screen") {
		osc = "\x1bP" + osc + "\x1b\\"
	}
	_, _ = io.WriteString(out, osc)
}

// writeClipboardSystem copies text using OSC 52 plus native OS clipboard tool if available.
func writeClipboardSystem(out io.Writer, getenv func(string) string, text string) {
	if text == "" {
		return
	}
	writeClipboardOSC52(out, getenv, text)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("pbcopy")
	case "linux":
		if _, err := exec.LookPath("wl-copy"); err == nil {
			cmd = exec.Command("wl-copy")
		} else if _, err := exec.LookPath("xclip"); err == nil {
			cmd = exec.Command("xclip", "-selection", "clipboard")
		}
	}
	if cmd != nil {
		cmd.Stdin = strings.NewReader(text)
		_ = cmd.Run()
	}
}

// readClipboardSystem reads clipboard text on macOS/Linux for paste hotkeys and right-click paste.
func readClipboardSystem() string {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("pbpaste")
	case "linux":
		if _, err := exec.LookPath("wl-paste"); err == nil {
			cmd = exec.Command("wl-paste", "--no-newline")
		} else if _, err := exec.LookPath("xclip"); err == nil {
			cmd = exec.Command("xclip", "-selection", "clipboard", "-o")
		}
	}
	if cmd == nil {
		return ""
	}
	b, err := cmd.Output()
	if err != nil {
		return ""
	}
	return string(b)
}

// runeOffsetToUTF16 converts a rune index in s to a UTF-16 code unit offset (for fe.Edit).
func runeOffsetToUTF16(s string, runeOff int) int {
	if runeOff <= 0 {
		return 0
	}
	u16 := 0
	count := 0
	for _, r := range s {
		if count >= runeOff {
			break
		}
		if r > 0xffff {
			u16 += 2
		} else {
			u16++
		}
		count++
	}
	return u16
}

// utf16Len returns the UTF-16 code-unit length of s.
func utf16Len(s string) int {
	u16 := 0
	for _, r := range s {
		if r > 0xffff {
			u16 += 2
		} else {
			u16++
		}
	}
	return u16
}

// composerOffsetFromPos maps a 0-based (localRow, localCol) inside the composer
// text area to a rune offset in ed.Text.
func composerOffsetFromPos(text string, contentW, localRow, localCol int) int {
	if contentW < 4 {
		contentW = 4
	}
	if localRow < 0 {
		return 0
	}
	if localCol < 0 {
		localCol = 0
	}
	lines := strings.Split(text, "\n")
	runePos := 0
	visualRow := 0
	for _, line := range lines {
		runes := []rune(line)
		type chunk struct{ start, end int }
		var chunks []chunk
		if len(runes) == 0 {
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
			chunks = append(chunks, chunk{start, len(runes)})
		}
		for _, ch := range chunks {
			if visualRow == localRow {
				w := 0
				for idx := ch.start; idx < ch.end; idx++ {
					rw := runeWidth(runes[idx])
					if w+rw > localCol {
						return runePos + idx
					}
					w += rw
				}
				return runePos + ch.end
			}
			visualRow++
		}
		runePos += len(runes) + 1
	}
	return len([]rune(text))
}

// toggleHitbox maps a viewport row to a clickable tool-trail or accordion section.
type toggleHitbox struct {
	viewportRow int
	sectionKey  string // e.g. "thinking:<nodeID>", "tools:<nodeID>", "subagent:<nodeID>"
}

// applyEditorEditHelper builds a fe.Edit replacing rune range [fromRune, toRune) with repl.
func buildEditorEdit(ed fe.Editor, fromRune, toRune int, repl string, cursorRune int) fe.Edit {
	return fe.Edit{
		Len:    utf16Len(ed.Text),
		From:   runeOffsetToUTF16(ed.Text, fromRune),
		To:     runeOffsetToUTF16(ed.Text, toRune),
		Text:   repl,
		Cursor: runeOffsetToUTF16(string([]rune(ed.Text)[:fromRune])+repl+string([]rune(ed.Text)[toRune:]), cursorRune),
	}
}
