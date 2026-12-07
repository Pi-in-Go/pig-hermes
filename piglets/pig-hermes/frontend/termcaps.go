package frontend

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
)

// ColorLevel matches chalk/supports-color levels used by upstream hermes-ink:
//   - 0: no color
//   - 1: basic 16 colors
//   - 2: 256 colors (8-bit)
//   - 3: truecolor (24-bit RGB)
type ColorLevel int

const (
	ColorLevelNone ColorLevel = 0
	ColorLevel16   ColorLevel = 1
	ColorLevel256  ColorLevel = 2
	ColorLevelTrue ColorLevel = 3
)

// MouseTrackingMode mirrors upstream ui-tui/packages/hermes-ink/src/ink/termio/dec.ts.
type MouseTrackingMode string

const (
	MouseModeOff     MouseTrackingMode = "off"
	MouseModeWheel   MouseTrackingMode = "wheel"
	MouseModeButtons MouseTrackingMode = "buttons"
	MouseModeAll     MouseTrackingMode = "all"
)

// DEC private mode sequences matching upstream termio/dec.ts.
const (
	decBSU             = "\x1b[?2026h"
	decESU             = "\x1b[?2026l"
	decEnableFocus     = "\x1b[?1004h"
	decDisableFocus    = "\x1b[?1004l"
	decMouseNormalOn   = "\x1b[?1000h"
	decMouseButtonOn   = "\x1b[?1002h"
	decMouseAnyOn      = "\x1b[?1003h"
	decMouseSGROn      = "\x1b[?1006h"
	decDisableMouseAll = "\x1b[?1006l\x1b[?1003l\x1b[?1002l\x1b[?1000l"
)

// enableMouseTrackingFor returns the DECSET sequence for a mouse tracking preset.
// Matches upstream ui-tui/packages/hermes-ink/src/ink/termio/dec.ts:enableMouseTrackingFor.
func enableMouseTrackingFor(mode MouseTrackingMode) string {
	switch mode {
	case MouseModeAll:
		return decMouseNormalOn + decMouseButtonOn + decMouseAnyOn + decMouseSGROn
	case MouseModeButtons:
		return decMouseNormalOn + decMouseButtonOn + decMouseSGROn
	case MouseModeWheel:
		return decMouseNormalOn + decMouseSGROn
	case MouseModeOff:
		return ""
	default:
		return ""
	}
}

// switchMouseTrackingSequence always emits DISABLE_MOUSE_TRACKING first before
// enabling the new preset, matching upstream's runtime preset switching rule.
func switchMouseTrackingSequence(mode MouseTrackingMode) string {
	return decDisableMouseAll + enableMouseTrackingFor(mode)
}

func envBoolOn(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func envBoolOff(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "0", "false", "no", "off":
		return true
	default:
		return false
	}
}

func getenvOrOS(getenv func(string) string, key string) string {
	if getenv != nil {
		return getenv(key)
	}
	return os.Getenv(key)
}

func envHasKey(getenv func(string) string, key string) bool {
	if getenv != nil {
		return getenv(key) != ""
	}
	_, ok := os.LookupEnv(key)
	return ok
}

// isSynchronizedOutputSupported ports upstream
// ui-tui/packages/hermes-ink/src/ink/terminal.ts:isSynchronizedOutputSupported.
func isSynchronizedOutputSupported(getenv func(string) string) bool {
	if getenvOrOS(getenv, "TMUX") != "" {
		return false
	}
	if getenvOrOS(getenv, "ZELLIJ") != "" {
		return false
	}
	termProgram := getenvOrOS(getenv, "TERM_PROGRAM")
	term := getenvOrOS(getenv, "TERM")

	switch termProgram {
	case "iTerm.app", "WezTerm", "WarpTerminal", "ghostty", "contour", "vscode", "alacritty":
		return true
	}
	if strings.Contains(term, "kitty") || getenvOrOS(getenv, "KITTY_WINDOW_ID") != "" {
		return true
	}
	if term == "xterm-ghostty" {
		return true
	}
	if strings.HasPrefix(term, "foot") {
		return true
	}
	if strings.Contains(term, "alacritty") {
		return true
	}
	if getenvOrOS(getenv, "ZED_TERM") != "" {
		return true
	}
	if getenvOrOS(getenv, "WT_SESSION") != "" {
		return true
	}
	if vte := getenvOrOS(getenv, "VTE_VERSION"); vte != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(vte)); err == nil && n >= 6800 {
			return true
		}
	}
	return false
}

// terminalColorPolicy holds resolved color rendering rules for the session,
// porting upstream colorize.ts, forceTruecolor.ts, and Text.tsx dim fallback.
type terminalColorPolicy struct {
	level             ColorLevel
	richAppleEightBit bool
	useAnsiDim        bool
	dimFallbackHex    string // non-empty on Apple_Terminal when HERMES_TUI_DIM is unset
}

const legacyAppleDimColor = "#6B7280"

// resolveTerminalColorPolicy computes upstream's color level, Apple_Terminal
// rich 8-bit downgrade, tmux 256 clamp, vscode truecolor boost, and SGR 2 dim
// fallback from environment variables.
func resolveTerminalColorPolicy(getenv func(string) string) terminalColorPolicy {
	if getenvOrOS(getenv, "NO_COLOR") != "" {
		return terminalColorPolicy{level: ColorLevelNone}
	}

	termProgram := strings.TrimSpace(getenvOrOS(getenv, "TERM_PROGRAM"))
	colorTerm := strings.ToLower(strings.TrimSpace(getenvOrOS(getenv, "COLORTERM")))
	term := strings.ToLower(strings.TrimSpace(getenvOrOS(getenv, "TERM")))
	truecolorOverride := envBoolOn(getenvOrOS(getenv, "HERMES_TUI_TRUECOLOR"))
	forceColorVal := strings.TrimSpace(getenvOrOS(getenv, "FORCE_COLOR"))
	hasForceColor := envHasKey(getenv, "FORCE_COLOR")

	// Base color level detection (matches supports-color + forceTruecolor.ts).
	level := ColorLevelTrue
	if forceColorVal == "0" {
		return terminalColorPolicy{level: ColorLevelNone}
	}
	if truecolorOverride {
		level = ColorLevelTrue
	} else if forceColorVal == "3" {
		level = ColorLevelTrue
	} else if forceColorVal == "2" {
		level = ColorLevel256
	} else if forceColorVal == "1" {
		level = ColorLevel16
	} else if colorTerm == "truecolor" || colorTerm == "24bit" {
		if termProgram == "Apple_Terminal" {
			// forceTruecolor.ts: Apple_Terminal downgrades advertised truecolor to 256 unless forced.
			level = ColorLevel256
		} else {
			level = ColorLevelTrue
		}
	} else if termProgram == "Apple_Terminal" {
		level = ColorLevel256
	} else if strings.Contains(term, "256color") {
		level = ColorLevel256
	}

	// colorize.ts: boostChalkLevelForXtermJs (before tmux clamp).
	if termProgram == "vscode" && level == ColorLevel256 {
		level = ColorLevelTrue
	}

	// colorize.ts: clampChalkLevelForTmux.
	if getenvOrOS(getenv, "TMUX") != "" && level > ColorLevel256 {
		level = ColorLevel256
	}

	// colorize.ts: shouldUseRichEightBitDowngradeForLegacyAppleTerminal.
	advertisesTruecolor := colorTerm == "truecolor" || colorTerm == "24bit"
	richApple := termProgram == "Apple_Terminal" &&
		!truecolorOverride &&
		!advertisesTruecolor &&
		!hasForceColor &&
		level == ColorLevel256

	// Text.tsx: shouldUseAnsiDim + dimColorFallback.
	dimOverride := strings.TrimSpace(getenvOrOS(getenv, "HERMES_TUI_DIM"))
	useDim := true
	dimFallback := ""
	switch {
	case envBoolOn(dimOverride):
		useDim = true
	case envBoolOff(dimOverride):
		useDim = false
	case termProgram == "Apple_Terminal":
		useDim = false
		dimFallback = legacyAppleDimColor
	case getenvOrOS(getenv, "VTE_VERSION") != "":
		useDim = false
	}

	return terminalColorPolicy{
		level:             level,
		richAppleEightBit: richApple,
		useAnsiDim:        useDim,
		dimFallbackHex:    dimFallback,
	}
}

// richEightBitColorNumber ports upstream colorize.ts:richEightBitColorNumber
// (HSL grayscale ramp when saturation < 0.15, else 6x6x6 cube with 95/40 thresholds).
func richEightBitColorNumber(red, green, blue uint8) int {
	rn := float64(red) / 255.0
	gn := float64(green) / 255.0
	bn := float64(blue) / 255.0
	maxC := math.Max(rn, math.Max(gn, bn))
	minC := math.Min(rn, math.Min(gn, bn))
	lightness := (maxC + minC) / 2.0
	var saturation float64
	if maxC != minC {
		if lightness > 0.5 {
			saturation = (maxC - minC) / (2.0 - maxC - minC)
		} else {
			saturation = (maxC - minC) / (maxC + minC)
		}
	}
	if saturation < 0.15 {
		gray := int(math.Round(lightness * 25.0))
		if gray == 0 {
			return 16
		}
		if gray == 25 {
			return 231
		}
		return 231 + gray
	}
	cubeIdx := func(v uint8) int {
		if v < 95 {
			return int(math.Round(float64(v) / 95.0))
		}
		return int(math.Round(1.0 + float64(v-95)/40.0))
	}
	return 16 + 36*cubeIdx(red) + 6*cubeIdx(green) + cubeIdx(blue)
}

// rgbToANSI256 converts an RGB triple to an xterm 256-color index.
func rgbToANSI256(r, g, b uint8, richApple bool) int {
	if richApple {
		return richEightBitColorNumber(r, g, b)
	}
	if r == g && g == b {
		if r < 8 {
			return 16
		}
		if r > 248 {
			return 231
		}
		return int(math.Round(float64(r-8)/247.0*24.0)) + 232
	}
	return 16 + 36*int(math.Round(float64(r)/255.0*5.0)) +
		6*int(math.Round(float64(g)/255.0*5.0)) +
		int(math.Round(float64(b)/255.0*5.0))
}

// downgradeLineColors converts 24-bit SGR RGB sequences (38;2;r;g;b / 48;2;r;g;b)
// into 256-color SGR sequences (38;5;n / 48;5;n) when the terminal policy clamps
// color output to 256 colors (e.g., tmux or legacy Apple_Terminal).
func downgradeLineColors(line string, policy terminalColorPolicy) string {
	if policy.level >= ColorLevelTrue || !strings.Contains(line, "\x1b[") {
		return line
	}
	if policy.level == ColorLevelNone {
		return stripANSI(line)
	}
	var out strings.Builder
	out.Grow(len(line))
	for i := 0; i < len(line); {
		if line[i] == '\x1b' && i+1 < len(line) && line[i+1] == '[' {
			j := i + 2
			for j < len(line) && (line[j] < 0x40 || line[j] > 0x7e) {
				j++
			}
			if j < len(line) && line[j] == 'm' {
				params := line[i+2 : j]
				out.WriteString("\x1b[")
				out.WriteString(downgradeSGRParams(params, policy))
				out.WriteByte('m')
				i = j + 1
				continue
			}
		}
		out.WriteByte(line[i])
		i++
	}
	return out.String()
}

func downgradeSGRParams(params string, policy terminalColorPolicy) string {
	if params == "" {
		return ""
	}
	parts := strings.Split(params, ";")
	var out []string
	for i := 0; i < len(parts); i++ {
		p := parts[i]
		if (p == "38" || p == "48") && i+4 < len(parts) && parts[i+1] == "2" {
			r, err1 := strconv.Atoi(parts[i+2])
			g, err2 := strconv.Atoi(parts[i+3])
			b, err3 := strconv.Atoi(parts[i+4])
			if err1 == nil && err2 == nil && err3 == nil &&
				r >= 0 && r <= 255 && g >= 0 && g <= 255 && b >= 0 && b <= 255 {
				idx := rgbToANSI256(uint8(r), uint8(g), uint8(b), policy.richAppleEightBit)
				out = append(out, p, "5", strconv.Itoa(idx))
				i += 4
				continue
			}
		}
		if p == "2" && !policy.useAnsiDim {
			if policy.dimFallbackHex != "" {
				if r, g, b, ok := parseHex(policy.dimFallbackHex); ok {
					idx := rgbToANSI256(r, g, b, policy.richAppleEightBit)
					out = append(out, "38", "5", strconv.Itoa(idx))
					continue
				}
			}
			continue
		}
		out = append(out, p)
	}
	return strings.Join(out, ";")
}

// sanitizeControlChars strips C0/C1 control characters (matching upstream
// sanitizeTerminalText in markdown.tsx and Link.tsx).
func sanitizeControlChars(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if (r >= 0x00 && r <= 0x1f) || (r >= 0x7f && r <= 0x9f) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// osc8Hyperlink wraps label in an OSC 8 hyperlink sequence with sanitized URL.
func osc8Hyperlink(url, label string) string {
	cleanURL := sanitizeControlChars(url)
	if cleanURL == "" {
		return label
	}
	return fmt.Sprintf("\x1b]8;;%s\x1b\\%s\x1b]8;;\x1b\\", cleanURL, label)
}
