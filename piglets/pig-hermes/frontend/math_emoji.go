package frontend

import (
	"regexp"
	"sort"
	"strings"
)

// Sentinel control characters used to mark \boxed / \fbox regions in
// texToUnicode output, matching upstream ui-tui/src/lib/mathUnicode.ts.
const (
	mathBoxOpen  = "\u0001"
	mathBoxClose = "\u0002"
)

var mathSymbols = map[string]string{
	// Greek lowercase
	`\alpha`:      "α",
	`\beta`:       "β",
	`\gamma`:      "γ",
	`\delta`:      "δ",
	`\epsilon`:    "ε",
	`\varepsilon`: "ε",
	`\zeta`:       "ζ",
	`\eta`:        "η",
	`\theta`:      "θ",
	`\vartheta`:   "ϑ",
	`\iota`:       "ι",
	`\kappa`:      "κ",
	`\lambda`:     "λ",
	`\mu`:         "μ",
	`\nu`:         "ν",
	`\xi`:         "ξ",
	`\pi`:         "π",
	`\varpi`:      "ϖ",
	`\rho`:        "ρ",
	`\varrho`:     "ϱ",
	`\sigma`:      "σ",
	`\varsigma`:   "ς",
	`\tau`:        "τ",
	`\upsilon`:    "υ",
	`\phi`:        "φ",
	`\varphi`:     "φ",
	`\chi`:        "χ",
	`\psi`:        "ψ",
	`\omega`:      "ω",

	// Greek uppercase
	`\Gamma`:   "Γ",
	`\Delta`:   "Δ",
	`\Theta`:   "Θ",
	`\Lambda`:  "Λ",
	`\Xi`:      "Ξ",
	`\Pi`:      "Π",
	`\Sigma`:   "Σ",
	`\Upsilon`: "Υ",
	`\Phi`:     "Φ",
	`\Psi`:     "Ψ",
	`\Omega`:   "Ω",

	// Big operators
	`\sum`:       "∑",
	`\prod`:      "∏",
	`\coprod`:    "∐",
	`\int`:       "∫",
	`\iint`:      "∬",
	`\iiint`:     "∭",
	`\oint`:      "∮",
	`\bigcup`:    "⋃",
	`\bigcap`:    "⋂",
	`\bigvee`:    "⋁",
	`\bigwedge`:  "⋀",
	`\bigoplus`:  "⨁",
	`\bigotimes`: "⨂",

	// Calculus
	`\partial`: "∂",
	`\nabla`:   "∇",
	`\sqrt`:    "√",

	// Sets
	`\emptyset`:   "∅",
	`\varnothing`: "∅",
	`\infty`:      "∞",
	`\in`:         "∈",
	`\notin`:      "∉",
	`\ni`:         "∋",
	`\subset`:     "⊂",
	`\supset`:     "⊃",
	`\subseteq`:   "⊆",
	`\supseteq`:   "⊇",
	`\subsetneq`:  "⊊",
	`\supsetneq`:  "⊋",
	`\cup`:        "∪",
	`\cap`:        "∩",
	`\setminus`:   "∖",
	`\complement`: "∁",

	// Logic
	`\forall`:    "∀",
	`\exists`:    "∃",
	`\nexists`:   "∄",
	`\land`:      "∧",
	`\lor`:       "∨",
	`\lnot`:      "¬",
	`\neg`:       "¬",
	`\therefore`: "∴",
	`\because`:   "∵",

	// Relations
	`\le`:       "≤",
	`\leq`:      "≤",
	`\ge`:       "≥",
	`\geq`:      "≥",
	`\ne`:       "≠",
	`\neq`:      "≠",
	`\ll`:       "≪",
	`\gg`:       "≫",
	`\approx`:   "≈",
	`\equiv`:    "≡",
	`\cong`:     "≅",
	`\sim`:      "∼",
	`\simeq`:    "≃",
	`\propto`:   "∝",
	`\perp`:     "⊥",
	`\parallel`: "∥",
	`\models`:   "⊨",
	`\vdash`:    "⊢",
	`\mid`:      "∣",
	`\nmid`:     "∤",
	`\divides`:  "∣",

	// Standalone glyphs
	`\blacksquare`: "■",
	`\square`:      "□",
	`\Box`:         "□",
	`\qed`:         "∎",
	`\bigstar`:     "★",

	// Modular arithmetic
	`\bmod`: "mod",
	`\mod`:  "mod",

	// Brackets / fences
	`\langle`: "⟨",
	`\rangle`: "⟩",
	`\lceil`:  "⌈",
	`\rceil`:  "⌉",
	`\lfloor`: "⌊",
	`\rfloor`: "⌋",
	`\|`:      "‖",

	// Arrows
	`\to`:             "→",
	`\rightarrow`:     "→",
	`\leftarrow`:      "←",
	`\leftrightarrow`: "↔",
	`\Rightarrow`:     "⇒",
	`\Leftarrow`:      "⇐",
	`\Leftrightarrow`: "⇔",
	`\implies`:        "⟹",
	`\impliedby`:      "⟸",
	`\iff`:            "⟺",
	`\mapsto`:         "↦",
	`\hookrightarrow`: "↪",
	`\hookleftarrow`:  "↩",
	`\uparrow`:        "↑",
	`\downarrow`:      "↓",
	`\updownarrow`:    "↕",

	// Binary operators
	`\cdot`:     "⋅",
	`\cdots`:    "⋯",
	`\ldots`:    "…",
	`\dots`:     "…",
	`\dotsb`:    "…",
	`\dotsc`:    "…",
	`\vdots`:    "⋮",
	`\ddots`:    "⋱",
	`\times`:    "×",
	`\div`:      "÷",
	`\pm`:       "±",
	`\mp`:       "∓",
	`\circ`:     "∘",
	`\bullet`:   "•",
	`\star`:     "⋆",
	`\ast`:      "∗",
	`\oplus`:    "⊕",
	`\ominus`:   "⊖",
	`\otimes`:   "⊗",
	`\odot`:     "⊙",
	`\diamond`:  "⋄",
	`\angle`:    "∠",
	`\triangle`: "△",

	// Spacing
	`\,`:     " ",
	`\;`:     " ",
	`\:`:     " ",
	`\!`:     "",
	`\ `:     " ",
	`\quad`:  "  ",
	`\qquad`: "    ",

	// Functions
	`\sin`:    "sin",
	`\cos`:    "cos",
	`\tan`:    "tan",
	`\cot`:    "cot",
	`\sec`:    "sec",
	`\csc`:    "csc",
	`\arcsin`: "arcsin",
	`\arccos`: "arccos",
	`\arctan`: "arctan",
	`\sinh`:   "sinh",
	`\cosh`:   "cosh",
	`\tanh`:   "tanh",
	`\log`:    "log",
	`\ln`:     "ln",
	`\exp`:    "exp",
	`\det`:    "det",
	`\dim`:    "dim",
	`\ker`:    "ker",
	`\lim`:    "lim",
	`\liminf`: "liminf",
	`\limsup`: "limsup",
	`\sup`:    "sup",
	`\inf`:    "inf",
	`\max`:    "max",
	`\min`:    "min",
	`\arg`:    "arg",
	`\gcd`:    "gcd",

	// Escaped literals
	`\&`: "&",
	`\%`: "%",
	`\$`: "$",
	`\#`: "#",
	`\_`: "_",
	`\{`: "{",
	`\}`: "}",
}

var mathBB = map[byte]string{
	'A': "𝔸", 'B': "𝔹", 'C': "ℂ", 'D': "𝔻", 'E': "𝔼", 'F': "𝔽", 'G': "𝔾",
	'H': "ℍ", 'I': "𝕀", 'J': "𝕁", 'K': "𝕂", 'L': "𝕃", 'M': "𝕄", 'N': "ℕ",
	'O': "𝕆", 'P': "ℙ", 'Q': "ℚ", 'R': "ℝ", 'S': "𝕊", 'T': "𝕋", 'U': "𝕌",
	'V': "𝕍", 'W': "𝕎", 'X': "𝕏", 'Y': "𝕐", 'Z': "ℤ",
}

var mathCAL = map[byte]string{
	'A': "𝒜", 'B': "ℬ", 'C': "𝒞", 'D': "𝒟", 'E': "ℰ", 'F': "ℱ", 'G': "𝒢",
	'H': "ℋ", 'I': "ℐ", 'J': "𝒥", 'K': "𝒦", 'L': "ℒ", 'M': "ℳ", 'N': "𝒩",
	'O': "𝒪", 'P': "𝒫", 'Q': "𝒬", 'R': "ℛ", 'S': "𝒮", 'T': "𝒯", 'U': "𝒰",
	'V': "𝒱", 'W': "𝒲", 'X': "𝒳", 'Y': "𝒴", 'Z': "𝒵",
}

var mathFRAK = map[byte]string{
	'A': "𝔄", 'B': "𝔅", 'C': "ℭ", 'D': "𝔇", 'E': "𝔈", 'F': "𝔉", 'G': "𝔊",
	'H': "ℌ", 'I': "ℑ", 'J': "𝔍", 'K': "𝔎", 'L': "𝔏", 'M': "𝔐", 'N': "𝔑",
	'O': "𝔒", 'P': "𝔓", 'Q': "𝔔", 'R': "ℜ", 'S': "𝔖", 'T': "𝔗", 'U': "𝔘",
	'V': "𝔙", 'W': "𝔚", 'X': "𝔛", 'Y': "𝔜", 'Z': "ℨ",
}

var mathSuperscript = map[rune]string{
	'0': "⁰", '1': "¹", '2': "²", '3': "³", '4': "⁴", '5': "⁵", '6': "⁶", '7': "⁷", '8': "⁸", '9': "⁹",
	'+': "⁺", '-': "⁻", '=': "⁼", '(': "⁽", ')': "⁾",
	'a': "ᵃ", 'b': "ᵇ", 'c': "ᶜ", 'd': "ᵈ", 'e': "ᵉ", 'f': "ᶠ", 'g': "ᵍ", 'h': "ʰ", 'i': "ⁱ", 'j': "ʲ",
	'k': "ᵏ", 'l': "ˡ", 'm': "ᵐ", 'n': "ⁿ", 'o': "ᵒ", 'p': "ᵖ", 'r': "ʳ", 's': "ˢ", 't': "ᵗ", 'u': "ᵘ",
	'v': "ᵛ", 'w': "ʷ", 'x': "ˣ", 'y': "ʸ", 'z': "ᶻ",
}

var mathSubscript = map[rune]string{
	'0': "₀", '1': "₁", '2': "₂", '3': "₃", '4': "₄", '5': "₅", '6': "₆", '7': "₇", '8': "₈", '9': "₉",
	'+': "₊", '-': "₋", '=': "₌", '(': "₍", ')': "₎",
	'a': "ₐ", 'e': "ₑ", 'h': "ₕ", 'i': "ᵢ", 'j': "ⱼ", 'k': "ₖ", 'l': "ₗ", 'm': "ₘ", 'n': "ₙ", 'o': "ₒ",
	'p': "ₚ", 'r': "ᵣ", 's': "ₛ", 't': "ₜ", 'u': "ᵤ", 'v': "ᵥ", 'x': "ₓ",
}

var (
	mathLetterCmds []string
	mathPunctCmds  []string

	reMathBB          = regexp.MustCompile(`\\mathbb\s*\{([A-Za-z])\}`)
	reMathCAL         = regexp.MustCompile(`\\mathcal\s*\{([A-Za-z])\}`)
	reMathFRAK        = regexp.MustCompile(`\\mathfrak\s*\{([A-Za-z])\}`)
	reMathStripFont   = regexp.MustCompile(`\\(?:mathbf|mathit|mathrm|text|operatorname)\s*\{([^{}]+)\}`)
	reMathOverline    = regexp.MustCompile(`\\overline\s*\{([^{}]+)\}`)
	reMathHat         = regexp.MustCompile(`\\hat\s*\{([^{}]+)\}`)
	reMathBar         = regexp.MustCompile(`\\bar\s*\{([^{}]+)\}`)
	reMathTilde       = regexp.MustCompile(`\\tilde\s*\{([^{}]+)\}`)
	reMathVec         = regexp.MustCompile(`\\vec\s*\{([^{}]+)\}`)
	reMathDot         = regexp.MustCompile(`\\dot\s*\{([^{}]+)\}`)
	reMathDDot        = regexp.MustCompile(`\\ddot\s*\{([^{}]+)\}`)
	reMathXRightArrow = regexp.MustCompile(`\\xrightarrow\s*\{([^{}]*)\}`)
	reMathXLeftArrow  = regexp.MustCompile(`\\xleftarrow\s*\{([^{}]*)\}`)
	reMathPmod        = regexp.MustCompile(`\s*\\pmod\s*\{([^{}]*)\}`)
	reMathPod         = regexp.MustCompile(`\s*\\pod\s*\{([^{}]*)\}`)
	reMathTag         = regexp.MustCompile(`\s*\\tag\s*\{([^{}]*)\}`)
	reMathSupBraced   = regexp.MustCompile(`\^\s*\{([^{}]+)\}`)
	reMathSupBare     = regexp.MustCompile(`\^([A-Za-z0-9+\-=])`)
	reMathSubBraced   = regexp.MustCompile(`_\s*\{([^{}]+)\}`)
	reMathSubBare     = regexp.MustCompile(`_([A-Za-z0-9+\-=])`)
	reMathWrapFracOps = regexp.MustCompile(`[+\-/*]|\s`)
	reMathOuterParens = regexp.MustCompile(`^\(.*\)$`)
)

func init() {
	for k := range mathSymbols {
		last := k[len(k)-1]
		if (last >= 'a' && last <= 'z') || (last >= 'A' && last <= 'Z') {
			mathLetterCmds = append(mathLetterCmds, k)
		} else {
			mathPunctCmds = append(mathPunctCmds, k)
		}
	}
	sort.Slice(mathLetterCmds, func(i, j int) bool {
		if len(mathLetterCmds[i]) != len(mathLetterCmds[j]) {
			return len(mathLetterCmds[i]) > len(mathLetterCmds[j])
		}
		return mathLetterCmds[i] < mathLetterCmds[j]
	})
	sort.Slice(mathPunctCmds, func(i, j int) bool {
		if len(mathPunctCmds[i]) != len(mathPunctCmds[j]) {
			return len(mathPunctCmds[i]) > len(mathPunctCmds[j])
		}
		return mathPunctCmds[i] < mathPunctCmds[j]
	})
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func readBraced(s string, start int) (content string, end int, ok bool) {
	if start >= len(s) || s[start] != '{' {
		return "", 0, false
	}
	depth := 1
	i := start + 1
	for i < len(s) && depth > 0 {
		c := s[i]
		if c == '\\' && i+1 < len(s) {
			i += 2
			continue
		}
		if c == '{' {
			depth++
		} else if c == '}' {
			depth--
		}
		if depth > 0 {
			i++
		}
	}
	if depth != 0 {
		return "", 0, false
	}
	return s[start+1 : i], i + 1, true
}

func replaceBracedCommand(input, command string, render func(string) string) string {
	cmdLen := len(command)
	var out strings.Builder
	i := 0
	for i < len(input) {
		rel := strings.Index(input[i:], command)
		if rel < 0 {
			out.WriteString(input[i:])
			return out.String()
		}
		idx := i + rel
		if idx+cmdLen < len(input) && isASCIIAlpha(input[idx+cmdLen]) {
			out.WriteString(input[i : idx+cmdLen])
			i = idx + cmdLen
			continue
		}
		out.WriteString(input[i:idx])
		p := idx + cmdLen
		for p < len(input) && (input[p] == ' ' || input[p] == '\t') {
			p++
		}
		content, end, ok := readBraced(input, p)
		if !ok {
			if p < len(input) {
				out.WriteString(input[idx : p+1])
				i = p + 1
			} else {
				out.WriteString(input[idx:])
				return out.String()
			}
			continue
		}
		out.WriteString(render(replaceBracedCommand(content, command, render)))
		i = end
	}
	return out.String()
}

func wrapForFrac(expr string) string {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return trimmed
	}
	if reMathOuterParens.MatchString(trimmed) {
		return trimmed
	}
	if reMathWrapFracOps.MatchString(trimmed) {
		return "(" + trimmed + ")"
	}
	return trimmed
}

func replaceFracs(input string) string {
	const cmd = `\frac`
	var out strings.Builder
	i := 0
	for i < len(input) {
		rel := strings.Index(input[i:], cmd)
		if rel < 0 {
			out.WriteString(input[i:])
			return out.String()
		}
		idx := i + rel
		if idx+len(cmd) < len(input) && isASCIIAlpha(input[idx+len(cmd)]) {
			out.WriteString(input[i : idx+len(cmd)])
			i = idx + len(cmd)
			continue
		}
		out.WriteString(input[i:idx])
		p := idx + len(cmd)
		for p < len(input) && (input[p] == ' ' || input[p] == '\t') {
			p++
		}
		num, numEnd, ok := readBraced(input, p)
		if !ok {
			if p < len(input) {
				out.WriteString(input[idx : p+1])
				i = p + 1
			} else {
				out.WriteString(input[idx:])
				return out.String()
			}
			continue
		}
		p = numEnd
		for p < len(input) && (input[p] == ' ' || input[p] == '\t') {
			p++
		}
		den, denEnd, ok := readBraced(input, p)
		if !ok {
			if p < len(input) {
				out.WriteString(input[idx : p+1])
				i = p + 1
			} else {
				out.WriteString(input[idx:])
				return out.String()
			}
			continue
		}
		out.WriteString(wrapForFrac(replaceFracs(num)))
		out.WriteByte('/')
		out.WriteString(wrapForFrac(replaceFracs(den)))
		i = denEnd
	}
	return out.String()
}

func stripWordBoundaryCommands(s string, cmds []string, eatTrailingSpace bool, eatOptionalDot bool) string {
	var out strings.Builder
	out.Grow(len(s))
	i := 0
	for i < len(s) {
		if s[i] == '\\' {
			matched := false
			for _, cmd := range cmds {
				if strings.HasPrefix(s[i:], cmd) {
					after := i + len(cmd)
					if after < len(s) && isASCIIAlpha(s[after]) {
						continue
					}
					i = after
					if eatOptionalDot && i < len(s) && s[i] == '.' {
						i++
					}
					if eatTrailingSpace {
						for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
							i++
						}
					}
					matched = true
					break
				}
			}
			if matched {
				continue
			}
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String()
}

func replaceMathSymbols(s string) string {
	// Punctuation commands first (no word-boundary lookahead).
	var out strings.Builder
	out.Grow(len(s))
	i := 0
	for i < len(s) {
		if s[i] == '\\' {
			matched := false
			for _, cmd := range mathPunctCmds {
				if strings.HasPrefix(s[i:], cmd) {
					out.WriteString(mathSymbols[cmd])
					i += len(cmd)
					matched = true
					break
				}
			}
			if matched {
				continue
			}
		}
		out.WriteByte(s[i])
		i++
	}
	s = out.String()

	// Letter-ending commands next (must not be followed by ASCII letter).
	out.Reset()
	out.Grow(len(s))
	i = 0
	for i < len(s) {
		if s[i] == '\\' {
			matched := false
			for _, cmd := range mathLetterCmds {
				if strings.HasPrefix(s[i:], cmd) {
					after := i + len(cmd)
					if after < len(s) && isASCIIAlpha(s[after]) {
						continue
					}
					out.WriteString(mathSymbols[cmd])
					i = after
					matched = true
					break
				}
			}
			if matched {
				continue
			}
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String()
}

func convertMathScript(input string, table map[rune]string, sigil byte) string {
	var out strings.Builder
	allMapped := true
	for _, r := range input {
		m, ok := table[r]
		if !ok {
			allMapped = false
			break
		}
		out.WriteString(m)
	}
	if allMapped {
		return out.String()
	}
	trimmed := strings.TrimSpace(input)
	if len([]rune(trimmed)) == 1 {
		return string(sigil) + trimmed
	}
	return string(sigil) + "(" + trimmed + ")"
}

// texToUnicode ports upstream ui-tui/src/lib/mathUnicode.ts:texToUnicode.
func texToUnicode(input string) string {
	s := input

	s = reMathBB.ReplaceAllStringFunc(s, func(raw string) string {
		m := reMathBB.FindStringSubmatch(raw)
		if len(m) == 2 {
			if repl, ok := mathBB[m[1][0]]; ok {
				return repl
			}
		}
		return raw
	})
	s = reMathCAL.ReplaceAllStringFunc(s, func(raw string) string {
		m := reMathCAL.FindStringSubmatch(raw)
		if len(m) == 2 {
			if repl, ok := mathCAL[m[1][0]]; ok {
				return repl
			}
		}
		return raw
	})
	s = reMathFRAK.ReplaceAllStringFunc(s, func(raw string) string {
		m := reMathFRAK.FindStringSubmatch(raw)
		if len(m) == 2 {
			if repl, ok := mathFRAK[m[1][0]]; ok {
				return repl
			}
		}
		return raw
	})
	s = reMathStripFont.ReplaceAllString(s, "$1")

	s = reMathOverline.ReplaceAllString(s, "${1}\u0305")
	s = reMathHat.ReplaceAllString(s, "${1}\u0302")
	s = reMathBar.ReplaceAllString(s, "${1}\u0304")
	s = reMathTilde.ReplaceAllString(s, "${1}\u0303")
	s = reMathVec.ReplaceAllString(s, "${1}\u20D7")
	s = reMathDot.ReplaceAllString(s, "${1}\u0307")
	s = reMathDDot.ReplaceAllString(s, "${1}\u0308")

	s = replaceFracs(s)

	s = replaceBracedCommand(s, `\boxed`, func(body string) string {
		return mathBoxOpen + strings.TrimSpace(body) + mathBoxClose
	})
	s = replaceBracedCommand(s, `\fbox`, func(body string) string {
		return mathBoxOpen + strings.TrimSpace(body) + mathBoxClose
	})

	s = reMathXRightArrow.ReplaceAllStringFunc(s, func(raw string) string {
		m := reMathXRightArrow.FindStringSubmatch(raw)
		return "─" + strings.TrimSpace(m[1]) + "→"
	})
	s = reMathXLeftArrow.ReplaceAllStringFunc(s, func(raw string) string {
		m := reMathXLeftArrow.FindStringSubmatch(raw)
		return "←" + strings.TrimSpace(m[1]) + "─"
	})
	s = strings.ReplaceAll(s, `\Longrightarrow`, "⟹")
	s = strings.ReplaceAll(s, `\Longleftarrow`, "⟸")
	s = strings.ReplaceAll(s, `\Longleftrightarrow`, "⟺")

	s = reMathPmod.ReplaceAllStringFunc(s, func(raw string) string {
		m := reMathPmod.FindStringSubmatch(raw)
		return " (mod " + strings.TrimSpace(m[1]) + ")"
	})
	s = reMathPod.ReplaceAllStringFunc(s, func(raw string) string {
		m := reMathPod.FindStringSubmatch(raw)
		return " (" + strings.TrimSpace(m[1]) + ")"
	})
	s = reMathTag.ReplaceAllStringFunc(s, func(raw string) string {
		m := reMathTag.FindStringSubmatch(raw)
		return " (" + strings.TrimSpace(m[1]) + ")"
	})

	s = stripWordBoundaryCommands(s, []string{
		`\Biggl`, `\Biggr`, `\Biggm`, `\Bigg`,
		`\biggl`, `\biggr`, `\biggm`, `\bigg`,
		`\Bigl`, `\Bigr`, `\Bigm`, `\Big`,
		`\bigl`, `\bigr`, `\bigm`, `\big`,
	}, false, false)

	s = stripWordBoundaryCommands(s, []string{
		`\scriptscriptstyle`, `\displaystyle`, `\scriptstyle`, `\textstyle`, `\nolimits`, `\limits`,
	}, true, false)

	s = stripWordBoundaryCommands(s, []string{`\left`, `\right`}, false, true)

	s = replaceMathSymbols(s)

	s = reMathSupBraced.ReplaceAllStringFunc(s, func(raw string) string {
		m := reMathSupBraced.FindStringSubmatch(raw)
		return convertMathScript(m[1], mathSuperscript, '^')
	})
	s = reMathSupBare.ReplaceAllStringFunc(s, func(raw string) string {
		m := reMathSupBare.FindStringSubmatch(raw)
		if repl, ok := mathSuperscript[rune(m[1][0])]; ok {
			return repl
		}
		return raw
	})
	s = reMathSubBraced.ReplaceAllStringFunc(s, func(raw string) string {
		m := reMathSubBraced.FindStringSubmatch(raw)
		return convertMathScript(m[1], mathSubscript, '_')
	})
	s = reMathSubBare.ReplaceAllStringFunc(s, func(raw string) string {
		m := reMathSubBare.FindStringSubmatch(raw)
		if repl, ok := mathSubscript[rune(m[1][0])]; ok {
			return repl
		}
		return raw
	})

	return s
}

// renderMathBoxed renders texToUnicode output, highlighting \boxed{} sentinels
// with inverse+bold and one-cell padding (matching upstream markdown.tsx:renderMath).
func renderMathBoxed(text string, accentHex string) string {
	if !strings.Contains(text, mathBoxOpen) {
		return fg(accentHex, text)
	}
	var b strings.Builder
	i := 0
	for i < len(text) {
		start := strings.Index(text[i:], mathBoxOpen)
		if start < 0 {
			b.WriteString(fg(accentHex, text[i:]))
			break
		}
		start += i
		if start > i {
			b.WriteString(fg(accentHex, text[i:start]))
		}
		endRel := strings.Index(text[start+1:], mathBoxClose)
		if endRel < 0 {
			b.WriteString(fg(accentHex, text[start:]))
			break
		}
		end := start + 1 + endRel
		b.WriteString(fgSeq(accentHex) + "\x1b[1;7m " + text[start+1:end] + " \x1b[22;27;39m")
		i = end + 1
	}
	return b.String()
}

// textDefaultEmoji matches upstream ui-tui/src/lib/emoji.ts:TEXT_DEFAULT_EMOJI (113 codepoints).
var textDefaultEmoji = map[rune]struct{}{
	0x00a9: {}, 0x00ae: {}, 0x203c: {}, 0x2049: {}, 0x2122: {}, 0x2139: {},
	0x2194: {}, 0x2195: {}, 0x2196: {}, 0x2197: {}, 0x2198: {}, 0x2199: {}, 0x21a9: {}, 0x21aa: {},
	0x2328: {}, 0x23cf: {}, 0x23ed: {}, 0x23ee: {}, 0x23ef: {}, 0x23f1: {}, 0x23f2: {}, 0x23f8: {}, 0x23f9: {}, 0x23fa: {},
	0x24c2: {}, 0x25aa: {}, 0x25ab: {}, 0x25b6: {}, 0x25c0: {}, 0x25fb: {}, 0x25fc: {},
	0x2600: {}, 0x2601: {}, 0x2602: {}, 0x2603: {}, 0x2604: {}, 0x260e: {}, 0x2611: {}, 0x2618: {}, 0x261d: {},
	0x2620: {}, 0x2622: {}, 0x2623: {}, 0x2626: {}, 0x262a: {}, 0x262e: {}, 0x262f: {},
	0x2638: {}, 0x2639: {}, 0x263a: {}, 0x2640: {}, 0x2642: {}, 0x265f: {}, 0x2660: {}, 0x2663: {}, 0x2665: {}, 0x2666: {},
	0x2668: {}, 0x267b: {}, 0x267e: {}, 0x2692: {}, 0x2694: {}, 0x2695: {}, 0x2696: {}, 0x2697: {}, 0x2699: {}, 0x269b: {}, 0x269c: {},
	0x26a0: {}, 0x26a7: {}, 0x26b0: {}, 0x26b1: {}, 0x26c8: {}, 0x26cf: {}, 0x26d1: {}, 0x26d3: {}, 0x26d4: {},
	0x26e9: {}, 0x26f0: {}, 0x26f1: {}, 0x26f4: {}, 0x26f7: {}, 0x26f8: {}, 0x26f9: {},
	0x2702: {}, 0x2708: {}, 0x2709: {}, 0x270c: {}, 0x270d: {}, 0x270f: {}, 0x2712: {}, 0x2714: {}, 0x2716: {},
	0x271d: {}, 0x2721: {}, 0x2733: {}, 0x2734: {}, 0x2744: {}, 0x2747: {}, 0x2763: {}, 0x2764: {}, 0x27a1: {},
	0x2934: {}, 0x2935: {}, 0x2b05: {}, 0x2b06: {}, 0x2b07: {}, 0x3030: {}, 0x303d: {}, 0x3297: {}, 0x3299: {},
}

// ensureEmojiPresentation ports upstream ui-tui/src/lib/emoji.ts:ensureEmojiPresentation.
func ensureEmojiPresentation(text string) string {
	if text == "" {
		return text
	}
	runes := []rune(text)
	var b strings.Builder
	changed := false
	for i, r := range runes {
		if _, ok := textDefaultEmoji[r]; ok {
			var next rune
			if i+1 < len(runes) {
				next = runes[i+1]
			}
			if next != 0xfe0f && next != 0xfe0e {
				if !changed {
					b.Grow(len(text) + 16)
					for j := range i {
						b.WriteRune(runes[j])
					}
					changed = true
				}
				b.WriteRune(r)
				b.WriteRune(0xfe0f)
				continue
			}
		}
		if changed {
			b.WriteRune(r)
		}
	}
	if !changed {
		return text
	}
	return b.String()
}
