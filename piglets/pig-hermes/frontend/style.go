package frontend

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

// palette holds resolved truecolor hex tokens for Hermes TUI rendering.
type palette struct {
	dark            bool
	background      string // optional canvas background (empty = terminal default background)
	codeBg          string // tinted fenced code block surface (#1F1C26 dark / #EFE9DC light)
	primary         string // double-border FloatBox / accent gold (#FFD700)
	border          string // muted border / rule (#CD7F32)
	label           string // command names / labels (#DAA520)
	text            string // primary text (#FFF8DC)
	muted           string // descriptions / secondary text (#9E9E9E)
	dim             string // dim hints (#8A7A4A)
	accent          string // prompt glyph / active highlight (#FFBF00)
	shell           string // shell mode `$` (#4DABF7)
	ok              string // success (#4CAF50)
	warn            string // warning (#FFA726)
	err             string // error (#EF5350)
	selectedBg      string // active completion/selector row chip (#333355)
	surfaceBg       string // subtle user message tint (#1E1E2E)
	syntaxKeyword   string // syntax keyword tint
	syntaxString    string // syntax string literal tint
	syntaxNumber    string // syntax numeric literal tint
	syntaxComment   string // syntax comment tint
	diffAddedBg     string // diff added background (#16301E dark / #DCFFDC light)
	diffAddedWord   string // diff added foreground (#A7F3D0 dark / #248A3D light)
	diffRemovedBg   string // diff removed background (#381A1E dark / #FFDCDC light)
	diffRemovedWord string // diff removed foreground (#FCA5A5 dark / #CF222E light)
}

func defaultPalette() palette {
	return palette{
		dark:            true,
		background:      "",
		codeBg:          "#1F1C26",
		primary:         "#FFD700",
		border:          "#CD7F32",
		label:           "#DAA520",
		text:            "#FFF8DC",
		muted:           "#A8A8B3",
		dim:             "#8A7A4A",
		accent:          "#FFBF00",
		shell:           "#4DABF7",
		ok:              "#4CAF50",
		warn:            "#FFA726",
		err:             "#EF5350",
		selectedBg:      "#333355",
		surfaceBg:       "#232336",
		syntaxKeyword:   "#7DD3FC",
		syntaxString:    "#A7F3D0",
		syntaxNumber:    "#FDE047",
		syntaxComment:   "#7B788A",
		diffAddedBg:     "#16301E",
		diffAddedWord:   "#A7F3D0",
		diffRemovedBg:   "#381A1E",
		diffRemovedWord: "#FCA5A5",
	}
}

func paletteFromTheme(t *fe.Theme) palette {
	p := defaultPalette()
	if t == nil {
		return p
	}
	p.dark = t.Dark
	if !t.Dark {
		p.background = ""
		p.codeBg = "#EFE9DC"
		p.primary = "#C8961E"
		p.border = "#B8860B"
		p.label = "#A97E10"
		p.text = "#3B2F14"
		p.muted = "#6F6F6F"
		p.dim = "#9A8A5A"
		p.accent = "#D89B04"
		p.shell = "#1E6FC0"
		p.ok = "#2E7D32"
		p.warn = "#D97706"
		p.err = "#C62828"
		p.selectedBg = "#E0D1BF"
		p.surfaceBg = "#F5F0E6"
		p.syntaxKeyword = "#1D4ED8"
		p.syntaxString = "#15803D"
		p.syntaxNumber = "#B45309"
		p.syntaxComment = "#7A7468"
		p.diffAddedBg = "#DCFFDC"
		p.diffAddedWord = "#248A3D"
		p.diffRemovedBg = "#FFDCDC"
		p.diffRemovedWord = "#CF222E"
	}
	pick := func(dst *string, keys ...string) {
		for _, k := range keys {
			if v, ok := t.Colors[k]; ok && isHexColor(v) {
				*dst = v
				return
			}
		}
	}
	// Keep p.background empty so empty viewport rows inherit the terminal's default
	// background instead of painting an opaque full-screen fill (matching hermes --tui).
	pick(&p.codeBg, "cardBg", "toolPendingBg", "userMessageBg")
	pick(&p.primary, "borderAccent", "accent")
	pick(&p.accent, "accent", "borderAccent")
	pick(&p.border, "border", "borderMuted")
	pick(&p.label, "customMessageLabel", "mdHeading", "accent")
	pick(&p.text, "text", "userMessageText")
	pick(&p.muted, "muted", "toolOutput")
	pick(&p.dim, "dim", "borderMuted", "muted")
	pick(&p.ok, "success")
	pick(&p.warn, "warning")
	pick(&p.err, "error")
	pick(&p.selectedBg, "selectedBg")
	pick(&p.surfaceBg, "userMessageBg", "cardBg")
	pick(&p.syntaxKeyword, "syntaxKeyword", "mdLink")
	pick(&p.syntaxString, "syntaxString", "success")
	pick(&p.syntaxNumber, "syntaxNumber", "warning")
	pick(&p.syntaxComment, "syntaxComment", "dim", "muted")
	pick(&p.diffAddedBg, "diffAddedBg", "toolSuccessBg")
	pick(&p.diffAddedWord, "diffAddedWord", "success")
	pick(&p.diffRemovedBg, "diffRemovedBg", "toolErrorBg")
	pick(&p.diffRemovedWord, "diffRemovedWord", "error")
	return p
}

func isHexColor(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func parseHex(hex string) (uint8, uint8, uint8, bool) {
	if !isHexColor(hex) {
		return 0, 0, 0, false
	}
	r, err1 := strconv.ParseUint(hex[1:3], 16, 8)
	g, err2 := strconv.ParseUint(hex[3:5], 16, 8)
	b, err3 := strconv.ParseUint(hex[5:7], 16, 8)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, false
	}
	return uint8(r), uint8(g), uint8(b), true
}

func noColorEnabled() bool {
	return os.Getenv("NO_COLOR") != ""
}

func fg(hex, s string) string {
	if noColorEnabled() {
		return s
	}
	r, g, b, ok := parseHex(hex)
	if !ok {
		return s
	}
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm%s\x1b[39m", r, g, b, s)
}

func fgBold(hex, s string) string {
	if noColorEnabled() {
		return s
	}
	r, g, b, ok := parseHex(hex)
	if !ok {
		return "\x1b[1m" + s + "\x1b[22m"
	}
	return fmt.Sprintf("\x1b[1;38;2;%d;%d;%dm%s\x1b[22;39m", r, g, b, s)
}

func bgSeq(hex string) string {
	if noColorEnabled() {
		return ""
	}
	r, g, b, ok := parseHex(hex)
	if !ok {
		return ""
	}
	return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", r, g, b)
}

func fgSeq(hex string) string {
	if noColorEnabled() {
		return ""
	}
	r, g, b, ok := parseHex(hex)
	if !ok {
		return ""
	}
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", r, g, b)
}

const resetAll = "\x1b[0m"

// stripANSI removes CSI, OSC, and APC escape sequences from s.
func stripANSI(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '\x1b' && i+1 < len(s) {
			next := s[i+1]
			switch next {
			case '[': // CSI
				i += 2
				for i < len(s) && !(s[i] >= 0x40 && s[i] <= 0x7e) {
					i++
				}
				if i < len(s) {
					i++
				}
				continue
			case ']', '_', 'P': // OSC / APC / DCS
				i += 2
				for i < len(s) {
					if s[i] == '\x07' {
						i++
						break
					}
					if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '\\' {
						i += 2
						break
					}
					i++
				}
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// sanitizePlain expands tabs to 2 spaces and strips C0/C1 control characters
// (including CR, LF, DEL, and ESC) so plain text never corrupts terminal rows.
func sanitizePlain(s string) string {
	if s == "" {
		return ""
	}
	needsWork := false
	for i := range len(s) {
		b := s[i]
		if b < 0x20 || b == 0x7f {
			needsWork = true
			break
		}
		if b == 0xc2 && i+1 < len(s) && s[i+1] >= 0x80 && s[i+1] <= 0x9f {
			needsWork = true
			break
		}
	}
	if !needsWork {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\t':
			b.WriteString("  ")
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			// drop C0/DEL/C1 control characters
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// sanitizeANSI expands tabs to 2 spaces and strips C0/C1 control characters
// while preserving valid ANSI CSI/OSC/APC/DCS escape sequences.
func sanitizeANSI(s string) string {
	if s == "" {
		return ""
	}
	needsWork := false
	for i := range len(s) {
		b := s[i]
		if b < 0x20 || b == 0x7f {
			needsWork = true
			break
		}
		if b == 0xc2 && i+1 < len(s) && s[i+1] >= 0x80 && s[i+1] <= 0x9f {
			needsWork = true
			break
		}
	}
	if !needsWork {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '\x1b' && i+1 < len(s) {
			next := s[i+1]
			if next == '[' {
				start := i
				i += 2
				for i < len(s) && !(s[i] >= 0x40 && s[i] <= 0x7e) {
					i++
				}
				if i < len(s) {
					i++
				}
				b.WriteString(s[start:i])
				continue
			}
			if next == ']' || next == '_' || next == 'P' {
				start := i
				i += 2
				for i < len(s) {
					if s[i] == '\x07' {
						i++
						break
					}
					if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '\\' {
						i += 2
						break
					}
					i++
				}
				b.WriteString(s[start:i])
				continue
			}
		}
		if s[i] == '\t' {
			b.WriteString("  ")
			i++
			continue
		}
		if s[i] < 0x20 || s[i] == 0x7f {
			i++
			continue
		}
		if s[i] == 0xc2 && i+1 < len(s) && s[i+1] >= 0x80 && s[i+1] <= 0x9f {
			i += 2
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// visibleWidth returns the terminal cell width of s using sdk/tui.VisibleWidth
// after expanding tabs to 2 spaces and stripping C0/C1 control characters.
func visibleWidth(s string) int {
	return tui.VisibleWidth(sanitizeANSI(s))
}

// runeWidth returns the terminal cell width of a single rune via sdk/tui.VisibleWidth.
func runeWidth(r rune) int {
	if r == '\t' {
		return 2
	}
	if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
		return 0
	}
	return tui.VisibleWidth(string(r))
}

// truncatePlain sanitizes and clips plain text (no ANSI) to maxW cells with optional ellipsis.
func truncatePlain(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	s = sanitizePlain(s)
	if tui.VisibleWidth(s) <= maxW {
		return s
	}
	if maxW == 1 {
		return "…"
	}
	return tui.SliceByColumn(s, 0, maxW-1, true) + "…"
}

// truncateANSI sanitizes and clips an ANSI-styled string to maxW visible cells and resets SGR.
func truncateANSI(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	s = sanitizeANSI(s)
	if tui.VisibleWidth(s) <= maxW {
		return s
	}
	return tui.TruncateToWidth(s, maxW, "", false)
}

// padRight pads s (which may contain ANSI escapes) with spaces to exactly targetW cells.
func padRight(s string, targetW int) string {
	s = sanitizeANSI(s)
	w := tui.VisibleWidth(s)
	if w > targetW {
		s = truncateANSI(s, targetW)
		w = tui.VisibleWidth(s)
	}
	if w < targetW {
		return s + strings.Repeat(" ", targetW-w)
	}
	return s
}

// paintRowOnBg paints line across the full cols width. When bg is empty, it uses the
// terminal's default background (\x1b[49m / no opaque RGB fill) so the TUI blends
// seamlessly into the user's terminal just like hermes --tui.
func paintRowOnBg(line, bg string, cols int) string {
	if cols <= 0 {
		return ""
	}
	clipped := truncateANSI(line, cols)
	w := tui.VisibleWidth(clipped)
	bgS := bgSeq(bg)
	if bgS == "" {
		if noColorEnabled() {
			if w < cols {
				return clipped + strings.Repeat(" ", cols-w)
			}
			return clipped
		}
		if clipped == "" {
			return "\x1b[49m" + strings.Repeat(" ", cols)
		}
		if w < cols {
			return clipped + "\x1b[49m" + strings.Repeat(" ", cols-w)
		}
		return clipped
	}
	if clipped == "" {
		return bgS + strings.Repeat(" ", cols) + resetAll
	}
	body := strings.ReplaceAll(clipped, resetAll, resetAll+bgS)
	var b strings.Builder
	b.Grow(len(bgS) + len(body) + (cols - w) + 2*len(resetAll) + len(bgS))
	b.WriteString(bgS)
	b.WriteString(body)
	if w < cols {
		b.WriteString(resetAll)
		b.WriteString(bgS)
		b.WriteString(strings.Repeat(" ", cols-w))
	}
	b.WriteString(resetAll)
	return b.String()
}

// renderFloatBox wraps inner lines in Hermes's signature double-bordered FloatBox:
//
//	╔════════════════════╗
//	║  <content line>    ║
//	╚════════════════════╝
//
// Matches ui-tui/src/components/appChrome.tsx FloatBox (borderStyle="double", paddingX=1).
func renderFloatBox(inner []string, totalWidth int, borderHex string) []string {
	if totalWidth < 8 {
		return inner
	}
	// Outer margin: 1 leading space so it sits flush with the `❯ ` prompt, like real hermes --tui.
	boxW := totalWidth - 2
	if boxW < 6 {
		boxW = totalWidth
	}
	innerW := boxW - 4 // "║ " + innerW + " ║"
	if innerW < 1 {
		innerW = 1
	}

	top := " " + fg(borderHex, "╔"+strings.Repeat("═", boxW-2)+"╗")
	bot := " " + fg(borderHex, "╚"+strings.Repeat("═", boxW-2)+"╝")
	side := fg(borderHex, "║")

	out := make([]string, 0, len(inner)+2)
	out = append(out, top)
	for _, line := range inner {
		padded := padRight(line, innerW)
		out = append(out, " "+side+" "+padded+" "+side)
	}
	out = append(out, bot)
	return out
}

// renderRoundedBox wraps inner lines in Hermes's rounded panel border (╭───╮ / │ ... │ / ╰───╯).
func renderRoundedBox(title string, inner []string, totalWidth int, borderHex, titleHex string) []string {
	if totalWidth < 8 {
		return inner
	}
	boxW := totalWidth - 2
	if boxW < 6 {
		boxW = totalWidth
	}
	innerW := boxW - 4
	if innerW < 1 {
		innerW = 1
	}

	var top string
	if title != "" {
		tClip := truncatePlain(" "+title+" ", boxW-6)
		tw := visibleWidth(tClip)
		rem := boxW - 2 - 2 - tw
		if rem < 0 {
			rem = 0
		}
		top = " " + fg(borderHex, "╭──") + fgBold(titleHex, tClip) + fg(borderHex, strings.Repeat("─", rem)+"╮")
	} else {
		top = " " + fg(borderHex, "╭"+strings.Repeat("─", boxW-2)+"╮")
	}
	bot := " " + fg(borderHex, "╰"+strings.Repeat("─", boxW-2)+"╯")
	side := fg(borderHex, "│")

	out := make([]string, 0, len(inner)+2)
	out = append(out, top)
	for _, line := range inner {
		padded := padRight(line, innerW)
		out = append(out, " "+side+" "+padded+" "+side)
	}
	out = append(out, bot)
	return out
}
