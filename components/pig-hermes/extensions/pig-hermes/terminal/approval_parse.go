package terminal

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ANSI-C quoting ($'...') expansion matching upstream tools/approval_ansi_c.py.
// Rewrites shell-recognized $'...' spans outside quotes (and inside $(...) / backticks
// nested in double quotes) into plain single-quoted strings with escapes decoded.
func expandAnsiCQuotes(command string) string {
	if !strings.ContainsRune(command, '$') {
		return command
	}
	type ctxFrame struct {
		kind  byte // 'u', '"', '(', '`'
		depth int
	}
	stack := []ctxFrame{{kind: 'u'}}
	var out strings.Builder
	out.Grow(len(command))

	i := 0
	n := len(command)
	for i < n {
		ch := command[i]
		top := &stack[len(stack)-1]
		if ch == '\\' && i+1 < n && command[i+1] == '\n' {
			i += 2
			continue
		}
		if ch == '\\' {
			if i+1 < n {
				out.WriteString(command[i : i+2])
				i += 2
			} else {
				out.WriteByte(ch)
				i++
			}
			continue
		}
		after := i + 1
		if ch == '$' {
			for after+1 < n && command[after] == '\\' && command[after+1] == '\n' {
				after += 2
			}
		}
		var following byte
		if after < n {
			following = command[after]
		}
		if ch == '$' && following == '$' {
			out.WriteString("$$")
			i = after + 1
			continue
		}
		if top.kind == '"' {
			if ch == '"' {
				stack = stack[:len(stack)-1]
				out.WriteByte(ch)
				i++
				continue
			}
			if ch == '$' && following == '(' {
				stack = append(stack, ctxFrame{kind: '('})
				out.WriteString("$(")
				i = after + 1
				continue
			}
			if ch == '`' {
				stack = append(stack, ctxFrame{kind: '`'})
				out.WriteByte('`')
				i++
				continue
			}
			out.WriteByte(ch)
			i++
			continue
		}
		if ch == '$' && following == '\'' {
			if end, ok := scanAnsiCSpanEnd(command, after); ok {
				body := command[after+1 : end-1]
				out.WriteString(singleQuoteDecodedAnsiC(body))
				i = end
				continue
			}
		}
		if ch == '$' && following == '"' {
			// Locale-translated string $"..." behaves like double quotes; drop leading $.
			i = after
			continue
		}
		if ch == '\'' {
			end := strings.IndexByte(command[i+1:], '\'')
			if end < 0 {
				out.WriteString(command[i:])
				break
			}
			out.WriteString(command[i : i+1+end+1])
			i = i + 1 + end + 1
			continue
		}
		if ch == '#' && isShellCommentStart(command, i) {
			end := strings.IndexByte(command[i:], '\n')
			if end < 0 {
				out.WriteString(command[i:])
				break
			}
			out.WriteString(command[i : i+end])
			i += end
			continue
		}
		switch {
		case ch == '"':
			stack = append(stack, ctxFrame{kind: '"'})
		case top.kind == '`' && ch == '`':
			stack = stack[:len(stack)-1]
		case top.kind == '(' && ch == '(':
			top.depth++
		case top.kind == '(' && ch == ')':
			if top.depth > 0 {
				top.depth--
			} else {
				stack = stack[:len(stack)-1]
			}
		}
		out.WriteByte(ch)
		i++
	}
	return out.String()
}

// scanAnsiCSpanEnd returns the offset just past the closing '\” of $'...' where
// quotePos is the index of the opening '\”.
func scanAnsiCSpanEnd(text string, quotePos int) (int, bool) {
	i := quotePos + 1
	n := len(text)
	for i < n {
		if text[i] == '\\' {
			i += 2
			continue
		}
		if text[i] == '\'' {
			return i + 1, true
		}
		i++
	}
	return 0, false
}

func singleQuoteDecodedAnsiC(body string) string {
	var decoded strings.Builder
	decoded.Grow(len(body))
	i := 0
	n := len(body)
	for i < n {
		if body[i] != '\\' || i+1 >= n {
			decoded.WriteByte(body[i])
			i++
			continue
		}
		i++ // skip '\'
		ch := body[i]
		switch ch {
		case 'a':
			decoded.WriteByte('\a')
			i++
		case 'b':
			decoded.WriteByte('\b')
			i++
		case 'e', 'E':
			decoded.WriteByte(0x1b)
			i++
		case 'f':
			decoded.WriteByte('\f')
			i++
		case 'n':
			decoded.WriteByte('\n')
			i++
		case 'r':
			decoded.WriteByte('\r')
			i++
		case 't':
			decoded.WriteByte('\t')
			i++
		case 'v':
			decoded.WriteByte('\v')
			i++
		case '\\', '\'', '"', '?':
			decoded.WriteByte(ch)
			i++
		case 'x':
			i++
			start := i
			for i < n && i-start < 2 && isHexDigit(body[i]) {
				i++
			}
			if i > start {
				v, _ := strconv.ParseUint(body[start:i], 16, 8)
				decoded.WriteByte(byte(v))
			} else {
				decoded.WriteString(`\x`)
			}
		case 'u', 'U':
			maxLen := 4
			if ch == 'U' {
				maxLen = 8
			}
			i++
			start := i
			for i < n && i-start < maxLen && isHexDigit(body[i]) {
				i++
			}
			if i > start {
				v, err := strconv.ParseUint(body[start:i], 16, 32)
				if err == nil && v <= 0x10FFFF {
					decoded.WriteRune(rune(v))
				}
			} else {
				decoded.WriteByte('\\')
				decoded.WriteByte(ch)
			}
		case 'c':
			if i+1 < n {
				c := body[i+1]
				decoded.WriteByte(c & 0x1f)
				i += 2
			} else {
				decoded.WriteString(`\c`)
				i++
			}
		case '0', '1', '2', '3', '4', '5', '6', '7':
			start := i
			for i < n && i-start < 3 && body[i] >= '0' && body[i] <= '7' {
				i++
			}
			v, _ := strconv.ParseUint(body[start:i], 8, 16)
			decoded.WriteByte(byte(v & 0xff))
		default:
			decoded.WriteByte('\\')
			decoded.WriteByte(ch)
			i++
		}
	}
	lit := decoded.String()
	// Bash ends an ANSI-C string at a decoded NUL byte.
	if nul := strings.IndexByte(lit, 0); nul >= 0 {
		lit = lit[:nul]
	}
	return "'" + strings.ReplaceAll(lit, "'", `'"'"'`) + "'"
}

func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

// isShellCommentStart reports whether '#' at index begins a shell comment.
func isShellCommentStart(command string, index int) bool {
	if index >= len(command) || command[index] != '#' {
		return false
	}
	if index == 0 {
		return true
	}
	prev := command[index-1]
	if !(prev == ' ' || prev == '\t' || prev == '\n' || prev == '\r' ||
		prev == ';' || prev == '&' || prev == '|' || prev == '(' || prev == ')' || prev == '<' || prev == '>') {
		return false
	}
	j := index - 2
	for j >= 0 && command[j] == '\\' {
		j--
	}
	return (index-2-j)%2 == 0
}

// maskQuotedNewlines replaces raw \n and \r inside single/double quotes with a space
// so multi-line quoted prose cannot forge command boundaries, while preserving newlines
// inside executable $(...) / backtick substitutions nested inside double quotes.
// Matches upstream tools/approval_quoted_newlines.py.
func maskQuotedNewlines(command string) string {
	if !strings.ContainsAny(command, "\n\r") {
		return command
	}
	return maskQuotedNewlinesSpan(command, 0, len(command))
}

func maskQuotedNewlinesSpan(command string, start, end int) string {
	var out strings.Builder
	out.Grow(end - start)
	var quote byte
	i := start
	for i < end {
		ch := command[i]
		if ch == '\\' && quote != '\'' {
			if i+1 < end {
				out.WriteString(command[i : i+2])
				i += 2
				continue
			}
			out.WriteByte(ch)
			i++
			continue
		}
		if quote == 0 && ch == '#' && isShellCommentStart(command, i) {
			nl := strings.IndexByte(command[i:end], '\n')
			if nl < 0 {
				out.WriteString(command[i:end])
				break
			}
			out.WriteString(command[i : i+nl])
			i += nl
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
				out.WriteByte(ch)
				i++
				continue
			}
			if quote == '"' {
				if ch == '$' && i+1 < end && command[i+1] == '(' {
					if closeIdx, ok := scanDollarParenEnd(command, i, end); ok {
						out.WriteString("$(")
						out.WriteString(maskQuotedNewlinesSpan(command, i+2, closeIdx-1))
						out.WriteByte(')')
						i = closeIdx
						continue
					}
				}
				if ch == '`' {
					if closeIdx, ok := scanBacktickEnd(command, i, end); ok {
						out.WriteByte('`')
						out.WriteString(maskQuotedNewlinesSpan(command, i+1, closeIdx-1))
						out.WriteByte('`')
						i = closeIdx
						continue
					}
				}
			}
			if ch == '\n' || ch == '\r' {
				out.WriteByte(' ')
				i++
				continue
			}
			out.WriteByte(ch)
			i++
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
		}
		out.WriteByte(ch)
		i++
	}
	return out.String()
}

// scanDollarParenEnd finds the index just past the matching ')' for "$(" starting at start.
func scanDollarParenEnd(s string, start, limit int) (int, bool) {
	depth := 1
	var quote byte
	i := start + 2
	for i < limit {
		ch := s[i]
		if ch == '\\' && quote != '\'' {
			i += 2
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			i++
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			i++
			continue
		}
		if ch == '(' {
			depth++
		} else if ch == ')' {
			depth--
			if depth == 0 {
				return i + 1, true
			}
		}
		i++
	}
	return 0, false
}

// scanBacktickEnd finds the index just past the matching '`' starting at start.
func scanBacktickEnd(s string, start, limit int) (int, bool) {
	i := start + 1
	for i < limit {
		ch := s[i]
		if ch == '\\' {
			i += 2
			continue
		}
		if ch == '`' {
			return i + 1, true
		}
		i++
	}
	return 0, false
}

// maxSubstitutionDepth matches upstream _MAX_SUBSTITUTION_DEPTH = 32.
const maxSubstitutionDepth = 32

// maxEvalNesting matches upstream _MAX_EVAL_NESTING = 8.
const maxEvalNesting = 8

// substitutionDepthExceeded checks if $(...) nesting exceeds maxSubstitutionDepth.
func substitutionDepthExceeded(command string) bool {
	depth := 0
	var quote byte
	i := 0
	n := len(command)
	for i < n {
		ch := command[i]
		if ch == '\\' && quote != '\'' {
			i += 2
			continue
		}
		if quote == '\'' {
			if ch == '\'' {
				quote = 0
			}
			i++
			continue
		}
		if quote == '"' && ch == '"' {
			quote = 0
			i++
			continue
		}
		if quote == 0 && (ch == '\'' || ch == '"') {
			quote = ch
			i++
			continue
		}
		if ch == '$' && i+1 < n && command[i+1] == '(' {
			depth++
			if depth > maxSubstitutionDepth {
				return true
			}
			i += 2
			continue
		}
		if ch == ')' && depth > 0 {
			depth--
		}
		i++
	}
	return false
}

// maskQuotedProse replaces single- and double-quoted string interiors with spaces
// so positionless rules (fork bomb, `> /dev/sd*`, dynamic glob flags) do not fire on prose.
func maskQuotedProse(command string) string {
	var out strings.Builder
	out.Grow(len(command))
	var quote byte
	i := 0
	n := len(command)
	for i < n {
		ch := command[i]
		if ch == '\\' && quote != '\'' {
			if i+1 < n {
				if quote == 0 {
					out.WriteString(command[i : i+2])
				} else {
					out.WriteString("  ")
				}
				i += 2
				continue
			}
			out.WriteByte(ch)
			i++
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
				out.WriteByte(ch)
			} else if ch == '\n' {
				out.WriteByte('\n')
			} else {
				out.WriteByte(' ')
			}
			i++
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
		}
		out.WriteByte(ch)
		i++
	}
	return out.String()
}

// markCommandStarts inserts a newline at quote-aware command boundaries (;, &&, ||, |, &, (, {)
// so _CMDPOS-anchored rules match commands inside compound expressions and subshells.
func markCommandStarts(command string) string {
	var out strings.Builder
	out.Grow(len(command) + 16)
	var quote byte
	i := 0
	n := len(command)
	for i < n {
		ch := command[i]
		if ch == '\\' && quote != '\'' {
			if i+1 < n {
				out.WriteString(command[i : i+2])
				i += 2
				continue
			}
			out.WriteByte(ch)
			i++
			continue
		}
		if quote == 0 && ch == '#' && isShellCommentStart(command, i) {
			nl := strings.IndexByte(command[i:], '\n')
			if nl < 0 {
				out.WriteString(command[i:])
				break
			}
			out.WriteString(command[i : i+nl])
			i += nl
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
				out.WriteByte(ch)
				i++
				continue
			}
			// Inside double quotes, $(...) and `...` execute subcommands: mark their inner separators too.
			if quote == '"' && ch == '$' && i+1 < n && command[i+1] == '(' {
				if end, ok := scanDollarParenEnd(command, i+2, n); ok {
					out.WriteString("$(")
					out.WriteString(markCommandStarts(command[i+2 : end]))
					out.WriteByte(')')
					i = end + 1
					continue
				}
			}
			if quote == '"' && ch == '`' {
				if end, ok := scanBacktickEnd(command, i+1, n); ok {
					out.WriteByte('`')
					out.WriteString(markCommandStarts(command[i+1 : end]))
					out.WriteByte('`')
					i = end + 1
					continue
				}
			}
			out.WriteByte(ch)
			i++
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			out.WriteByte(ch)
			i++
			continue
		}
		// Command separators: ;, &&, ||, |, &, ( (subshell), { (brace group)
		if ch == ';' {
			out.WriteString(";\n")
			i++
			continue
		}
		if ch == '&' {
			if i+1 < n && command[i+1] == '&' {
				out.WriteString("&&\n")
				i += 2
				continue
			}
			// Keep redirections like 2>&1, >&, <& intact
			prev := byte(0)
			if i > 0 {
				prev = command[i-1]
			}
			next := byte(0)
			if i+1 < n {
				next = command[i+1]
			}
			if prev != '>' && prev != '<' && next != '>' {
				out.WriteString("&\n")
				i++
				continue
			}
		}
		if ch == '|' {
			if i+1 < n && command[i+1] == '|' {
				out.WriteString("||\n")
				i += 2
				continue
			}
			prev := byte(0)
			if i > 0 {
				prev = command[i-1]
			}
			if prev != '>' {
				out.WriteString("|\n")
				i++
				continue
			}
		}
		if ch == '(' {
			prev := byte(0)
			if i > 0 {
				prev = command[i-1]
			}
			if prev != '$' && prev != '<' && prev != '>' {
				out.WriteString("(\n")
				i++
				continue
			}
		}
		if ch == '{' {
			prev := byte(0)
			if i > 0 {
				prev = command[i-1]
			}
			next := byte(0)
			if i+1 < n {
				next = command[i+1]
			}
			if prev != '$' && (next == ' ' || next == '\t' || next == '\n') {
				out.WriteString("{\n")
				i++
				continue
			}
		}
		out.WriteByte(ch)
		i++
	}
	return out.String()
}

var (
	ansiEscapeStripRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	ifsCollapseRe     = regexp.MustCompile(`\$\{IFS\b[^}]*\}|\$IFS\b`)
	backslashEscRe    = regexp.MustCompile(`\\([^\n])`)
	emptyQuotesRe     = regexp.MustCompile(`''|""`)
	fullwidthOffset   = rune(0xFEE0)
)

// foldFullwidthASCII folds fullwidth ASCII variants (U+FF01..U+FF5E -> U+0021..U+007E)
// and fullwidth space (U+3000 -> ' ') as a pure-stdlib NFKC approximation for shell obfuscation.
func foldFullwidthASCII(s string) string {
	needsFold := false
	for _, r := range s {
		if (r >= 0xFF01 && r <= 0xFF5E) || r == 0x3000 {
			needsFold = true
			break
		}
	}
	if !needsFold {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= 0xFF01 && r <= 0xFF5E:
			b.WriteRune(r - fullwidthOffset)
		case r == 0x3000:
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// rewriteResolvedHomes folds the resolved $HERMES_HOME and $HOME prefixes to ~/.hermes and ~.
// Matches upstream tools/approval_home_fold.py.
func rewriteResolvedHomes(command string) string {
	// Fold HERMES_HOME first because it typically nests under $HOME.
	hermesHomes := collectHomeSpellings(os.Getenv("HERMES_HOME"))
	if len(hermesHomes) == 0 {
		if uhome, err := os.UserHomeDir(); err == nil && uhome != "" {
			hermesHomes = collectHomeSpellings(filepath.Join(uhome, ".hermes"))
		}
	}
	for _, h := range hermesHomes {
		command = foldHomePrefix(command, h, "~/.hermes")
	}
	userHomes := collectHomeSpellings(os.Getenv("HOME"))
	if uhome, err := os.UserHomeDir(); err == nil && uhome != "" {
		userHomes = appendUnique(userHomes, collectHomeSpellings(uhome)...)
	}
	for _, h := range userHomes {
		command = foldHomePrefix(command, h, "~")
	}
	return command
}

func collectHomeSpellings(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "/" || raw == `\` {
		return nil
	}
	out := []string{strings.TrimRight(raw, `/\`)}
	if resolved, err := filepath.EvalSymlinks(raw); err == nil && resolved != "" {
		r := strings.TrimRight(resolved, `/\`)
		if r != "" && r != "/" {
			out = appendUnique(out, r)
		}
	}
	// MSYS / Git Bash drive spellings: C:\Users\me -> /c/Users/me and /C/Users/me
	for _, p := range append([]string(nil), out...) {
		if len(p) >= 3 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' && (p[2] == '/' || p[2] == '\\') {
			rest := strings.ReplaceAll(p[3:], `\`, `/`)
			out = appendUnique(out, "/"+strings.ToLower(p[:1])+"/"+rest, "/"+strings.ToUpper(p[:1])+"/"+rest)
			out = appendUnique(out, strings.ReplaceAll(p, `\`, `/`))
		}
	}
	return out
}

func appendUnique(dst []string, items ...string) []string {
	for _, item := range items {
		if item == "" {
			continue
		}
		found := false
		for _, existing := range dst {
			if existing == item {
				found = true
				break
			}
		}
		if !found {
			dst = append(dst, item)
		}
	}
	return dst
}

func foldHomePrefix(command, home, replacement string) string {
	if home == "" || !strings.Contains(command, home) {
		// Also try backslash-escaped space spelling if home has spaces.
		if strings.Contains(home, " ") {
			escaped := strings.ReplaceAll(home, " ", `\ `)
			if strings.Contains(command, escaped) {
				command = foldHomePrefixLiteral(command, escaped, replacement)
			}
		}
		return command
	}
	return foldHomePrefixLiteral(command, home, replacement)
}

func foldHomePrefixLiteral(command, home, replacement string) string {
	var b strings.Builder
	b.Grow(len(command))
	n := len(command)
	hlen := len(home)
	i := 0
	for i < n {
		if i+hlen <= n && command[i:i+hlen] == home {
			// Check left boundary: start of string or delimiter (not part of longer path segment)
			leftOK := i == 0 || strings.ContainsRune(" \t\n\r'\"`;|&<>()=:", rune(command[i-1]))
			// Check right boundary: end of string, slash, or shell delimiter
			rightOK := i+hlen == n || strings.ContainsRune("/\\ \t\n\r'\"`;|&<>()*", rune(command[i+hlen]))
			if leftOK && rightOK {
				b.WriteString(replacement)
				i += hlen
				continue
			}
		}
		b.WriteByte(command[i])
		i++
	}
	return b.String()
}

// lowerPreservingFlags lowercases non-flag tokens while preserving the exact case of
// dash-prefixed tokens (so -D vs -d, -S vs -s, -F vs -f remain distinguishable).
// Matches upstream _lower_preserving_flags.
func lowerPreservingFlags(command string) string {
	var b strings.Builder
	b.Grow(len(command))
	i := 0
	n := len(command)
	for i < n {
		// Copy whitespace verbatim.
		if command[i] == ' ' || command[i] == '\t' || command[i] == '\n' || command[i] == '\r' {
			b.WriteByte(command[i])
			i++
			continue
		}
		start := i
		for i < n && command[i] != ' ' && command[i] != '\t' && command[i] != '\n' && command[i] != '\r' {
			i++
		}
		tok := command[start:i]
		if strings.HasPrefix(tok, "-") {
			b.WriteString(tok)
		} else {
			b.WriteString(strings.ToLower(tok))
		}
	}
	return b.String()
}

// normalizeForDetection implements upstream _normalize_command_for_detection:
// 1. ANSI-C $'...' expansion
// 2. Strip ANSI escapes and NUL bytes; fold fullwidth ASCII (NFKC)
// 3. Collapse backslash-newline continuations
// 4. Fold resolved $HERMES_HOME and $HOME prefixes
// 5. Strip backslash escapes (r\m -> rm) and empty quote pairs (r”m -> rm)
// 6. Collapse $IFS / ${IFS...} to space
func normalizeForDetection(command string) string {
	s := expandAnsiCQuotes(command)
	s = ansiEscapeStripRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\x00", "")
	s = foldFullwidthASCII(s)
	s = lineContinuationRe.ReplaceAllString(s, "")
	s = rewriteResolvedHomes(s)
	s = backslashEscRe.ReplaceAllString(s, "$1")
	s = emptyQuotesRe.ReplaceAllString(s, "")
	s = ifsCollapseRe.ReplaceAllString(s, " ")
	return s
}

// dequoteWrapperPrefixes peels leading command wrappers (sudo, doas, env, exec, nohup,
// setsid, time, command, builtin, nice, ionice, stdbuf, timeout, xargs, busybox, toybox)
// from each command line so the wrapped verb lands at command position.
// Matches upstream tools/approval_wrappers.py.
var wrapperWords = map[string]bool{
	"sudo": true, "doas": true, "env": true, "exec": true, "nohup": true,
	"setsid": true, "time": true, "command": true, "builtin": true,
	"nice": true, "ionice": true, "stdbuf": true, "timeout": true, "xargs": true,
	"busybox": true, "toybox": true,
}

var wrapperValuedOpts = map[string]map[string]bool{
	"sudo":    {"-u": true, "-g": true, "-h": true, "-p": true, "-U": true, "-D": true, "-R": true, "-T": true, "-a": true, "-c": true, "-r": true, "-t": true, "-C": true, "--user": true, "--group": true, "--host": true, "--prompt": true, "--chdir": true, "--close-from": true},
	"doas":    {"-u": true, "-C": true},
	"env":     {"-u": true, "-C": true, "-a": true, "-S": true, "--unset": true, "--chdir": true, "--argv0": true, "--split-string": true},
	"exec":    {"-a": true},
	"nice":    {"-n": true, "--adjustment": true},
	"ionice":  {"-c": true, "-n": true, "-p": true, "--class": true, "--classdata": true, "--pid": true},
	"stdbuf":  {"-i": true, "-o": true, "-e": true, "--input": true, "--output": true, "--error": true},
	"time":    {"-f": true, "-o": true, "--format": true, "--output": true},
	"timeout": {"-s": true, "-k": true, "--signal": true, "--kill-after": true},
	"xargs":   {"-a": true, "-d": true, "-E": true, "-I": true, "-L": true, "-n": true, "-P": true, "-s": true},
}

var wrapperQueryOpts = map[string]map[string]bool{
	"command": {"-v": true, "-V": true},
	"ionice":  {"-p": true, "--pid": true},
	"sudo":    {"-l": true, "--list": true, "-v": true, "--validate": true, "-K": true},
}

var (
	envAssignWordRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	timeoutDurRe    = regexp.MustCompile(`^\+?(?:(?i:inf(?:inity)?)|0[xX][0-9a-fA-F]+|(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?)[smhd]?$`)
	braceAltWordRe  = regexp.MustCompile(`^\{([A-Za-z0-9_./:%@+=^-]+(?:,[A-Za-z0-9_./:%@+=^-]+)+)\}$`)
	paramReplaceRe  = regexp.MustCompile(`\$\{[^}/\s]+/[^}/]*/([^}]*)\}`)
	paramDefaultRe  = regexp.MustCompile(`\$\{[^}:}\s]+:-([^}]*)\}`)
)

// stripWrapperPrefixes peels wrapper commands from each line of a marked command string.
func stripWrapperPrefixes(marked string) string {
	lines := strings.Split(marked, "\n")
	changed := false
	for idx, line := range lines {
		peeled := peelLineWrappers(line)
		if peeled != line {
			lines[idx] = peeled
			changed = true
		}
	}
	if !changed {
		return marked
	}
	return strings.Join(lines, "\n")
}

func peelLineWrappers(line string) string {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return line
	}
	words := splitShellWordsSimple(trimmed)
	if len(words) < 2 {
		return line
	}
	i := 0
	for i < len(words) {
		w := deobfuscateShellWord(words[i])
		if envAssignWordRe.MatchString(w) {
			i++
			continue
		}
		base := strings.ToLower(filepath.Base(w))
		if !wrapperWords[base] {
			break
		}
		i++
		// Consume wrapper options.
		valued := wrapperValuedOpts[base]
		query := wrapperQueryOpts[base]
		isQuery := false
		for i < len(words) {
			opt := words[i]
			if opt == "--" {
				i++
				break
			}
			if !strings.HasPrefix(opt, "-") || opt == "-" {
				break
			}
			optName := opt
			if eq := strings.IndexByte(opt, '='); eq >= 0 {
				optName = opt[:eq]
			}
			if query != nil && query[optName] {
				isQuery = true
				break
			}
			if valued != nil && valued[opt] && !strings.Contains(opt, "=") {
				i += 2
				continue
			}
			i++
		}
		if isQuery {
			return line
		}
		// timeout consumes one positional duration word.
		if base == "timeout" && i < len(words) && timeoutDurRe.MatchString(words[i]) {
			i++
		}
		// env consumes VAR=VAL assignments after options.
		if base == "env" {
			for i < len(words) && envAssignWordRe.MatchString(words[i]) {
				i++
			}
		}
	}
	if i == 0 || i >= len(words) {
		return line
	}
	return strings.Join(words[i:], " ")
}

// extractCarriedPayloads extracts payloads from sh/bash/zsh/dash/ksh -c "...",
// eval "...", su -c "...", env -S "...", and powershell -Command "...".
func extractCarriedPayloads(command string) []string {
	var payloads []string
	marked := markCommandStarts(maskQuotedNewlines(command))
	for _, line := range strings.Split(marked, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		words := splitShellWordsSimple(line)
		if len(words) < 2 {
			continue
		}
		// Skip leading VAR=VAL and wrappers.
		i := 0
		for i < len(words) {
			w := deobfuscateShellWord(words[i])
			if envAssignWordRe.MatchString(w) {
				i++
				continue
			}
			base := strings.ToLower(filepath.Base(w))
			if base == "env" {
				// Check for env -S / --split-string
				for j := i + 1; j < len(words); j++ {
					if words[j] == "-S" || words[j] == "--split-string" {
						if j+1 < len(words) {
							payloads = append(payloads, unquoteShellWord(words[j+1]))
						}
						break
					}
					if strings.HasPrefix(words[j], "--split-string=") {
						payloads = append(payloads, unquoteShellWord(strings.TrimPrefix(words[j], "--split-string=")))
						break
					}
				}
			}
			if wrapperWords[base] {
				i++
				continue
			}
			break
		}
		if i >= len(words) {
			continue
		}
		cmd := strings.ToLower(filepath.Base(deobfuscateShellWord(words[i])))
		cmd = strings.TrimSuffix(cmd, ".exe")
		args := words[i+1:]
		switch cmd {
		case "sh", "bash", "zsh", "ksh", "dash":
			if found, payload := bashExecPayload(args); found && payload != "" {
				payloads = append(payloads, payload)
			}
		case "sort", "rg", "ag", "man":
			if _, payload, ok := readToolExecFlag(cmd, args); ok && payload != "" {
				payloads = append(payloads, payload)
			}
		case "eval":
			if len(args) > 0 {
				var joined []string
				for _, a := range args {
					joined = append(joined, unquoteShellWord(a))
				}
				payloads = append(payloads, strings.Join(joined, " "))
			}
		case "su", "runuser":
			for j := 0; j < len(args); j++ {
				if args[j] == "-c" || args[j] == "--command" || args[j] == "--session-command" {
					if j+1 < len(args) {
						payloads = append(payloads, unquoteShellWord(args[j+1]))
					}
					break
				}
				if strings.HasPrefix(args[j], "--command=") {
					payloads = append(payloads, unquoteShellWord(strings.TrimPrefix(args[j], "--command=")))
					break
				}
			}
		case "powershell", "pwsh":
			for j := 0; j < len(args); j++ {
				low := strings.ToLower(args[j])
				if low == "-c" || low == "-command" {
					if j+1 < len(args) {
						var rest []string
						for _, a := range args[j+1:] {
							rest = append(rest, unquoteShellWord(a))
						}
						payloads = append(payloads, strings.Join(rest, " "))
					}
					break
				}
			}
		}
	}
	return payloads
}

// deobfuscateShellWord collapses quoting, escaping, brace alternation ({rm,-rf,/}),
// and simple literal substitutions ($(echo rm), ${x:-rm}) in a command word.
func deobfuscateShellWord(word string) string {
	if m := braceAltWordRe.FindStringSubmatch(word); len(m) == 2 {
		return strings.ReplaceAll(m[1], ",", " ")
	}
	s := word
	for range 2 {
		prev := s
		s = replaceSimpleSubstitutions(s)
		s = paramReplaceRe.ReplaceAllString(s, "$1")
		s = paramDefaultRe.ReplaceAllString(s, "$1")
		s = stripWordQuotesAndEscapes(s)
		if s == prev {
			break
		}
	}
	return s
}

var (
	simpleEchoSubstRe   = regexp.MustCompile(`\$\(\s*echo\s+(?:-[nEe]+\s+)*(['"]?)([A-Za-z0-9_./:@%+=,-]+)['"]?\s*\)`)
	simplePrintfSubstRe = regexp.MustCompile(`\$\(\s*printf\s+(?:['"]?%s['"]?\s+)?(['"]?)([A-Za-z0-9_./:@%+=,-]+)['"]?\s*\)`)
)

func replaceSimpleSubstitutions(word string) string {
	if !strings.Contains(word, "$(") {
		return word
	}
	word = simpleEchoSubstRe.ReplaceAllString(word, "$2")
	word = simplePrintfSubstRe.ReplaceAllString(word, "$2")
	return word
}

func stripWordQuotesAndEscapes(word string) string {
	var b strings.Builder
	b.Grow(len(word))
	var quote byte
	for i := 0; i < len(word); i++ {
		ch := word[i]
		if ch == '\\' && quote != '\'' && i+1 < len(word) {
			i++
			b.WriteByte(word[i])
			continue
		}
		if quote == 0 && (ch == '\'' || ch == '"') {
			quote = ch
			continue
		}
		if quote != 0 && ch == quote {
			quote = 0
			continue
		}
		b.WriteByte(ch)
	}
	return b.String()
}

func unquoteShellWord(word string) string {
	if len(word) >= 2 && word[0] == '\'' && word[len(word)-1] == '\'' {
		return word[1 : len(word)-1]
	}
	if len(word) >= 2 && word[0] == '"' && word[len(word)-1] == '"' {
		// Double-quoted shell string unescapes \\, \", \$, \`, and \<newline>.
		inner := word[1 : len(word)-1]
		var b strings.Builder
		b.Grow(len(inner))
		for i := 0; i < len(inner); i++ {
			if inner[i] == '\\' && i+1 < len(inner) {
				next := inner[i+1]
				if next == '\\' || next == '"' || next == '$' || next == '`' {
					b.WriteByte(next)
					i++
					continue
				}
			}
			b.WriteByte(inner[i])
		}
		return b.String()
	}
	return stripWordQuotesAndEscapes(word)
}

// splitShellWordsSimple splits a single shell command segment into words preserving quotes.
func splitShellWordsSimple(s string) []string {
	var words []string
	i := 0
	n := len(s)
	for i < n {
		for i < n && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}
		start := i
		var quote byte
		for i < n {
			ch := s[i]
			if ch == '\\' && quote != '\'' {
				i += 2
				continue
			}
			if quote != 0 {
				if ch == quote {
					quote = 0
				}
				i++
				continue
			}
			if ch == '\'' || ch == '"' {
				quote = ch
				i++
				continue
			}
			if ch == ' ' || ch == '\t' {
				break
			}
			i++
		}
		if i > n {
			i = n
		}
		words = append(words, s[start:i])
	}
	return words
}

// dropInertHeredocBodies strips the body of heredocs fed to non-shell commands
// (e.g. `cat <<'EOF'\nrm -rf /\nEOF`) so inert data does not false-positive.
// Shells (`bash <<EOF`, `sh <<EOF`) and `cat <<EOF | sh` keep their bodies.
// Matches upstream approval_fetch_exec.py:heredoc_scan_sources.
var (
	heredocOpRe       = regexp.MustCompile(`<<(-?)[ \t]*(['"]?)([^\s'"<>;&|()]+)['"]?`)
	shellHeredocCmdRe = regexp.MustCompile(`(?i)\b(?:bash|sh|zsh|ksh|dash)\b`)
)

func stripInertHeredocBodies(command string) string {
	if !strings.Contains(command, "<<") || !strings.Contains(command, "\n") {
		return command
	}
	lines := strings.Split(command, "\n")
	var out []string
	i := 0
	for i < len(lines) {
		line := lines[i]
		out = append(out, line)
		// Only strip when line has a heredoc operator (not <<< here-string) and is NOT piped to a shell.
		if strings.Contains(line, "<<") && !strings.Contains(line, "<<<") && !shellHeredocCmdRe.MatchString(line) {
			if m := heredocOpRe.FindStringSubmatch(line); len(m) == 4 {
				stripTabs := m[1] == "-"
				delim := m[3]
				// Find matching closing delimiter line.
				endIdx := -1
				for j := i + 1; j < len(lines); j++ {
					cand := lines[j]
					if stripTabs {
						cand = strings.TrimLeft(cand, "\t")
					}
					if cand == delim {
						endIdx = j
						break
					}
				}
				if endIdx > i {
					out = append(out, lines[endIdx])
					i = endIdx + 1
					continue
				}
			}
		}
		i++
	}
	return strings.Join(out, "\n")
}

// maskGrepPatternOperands blanks quoted pattern arguments of grep/egrep/rg commands
// so `grep 'rm -rf' file.txt` does not false-positive.
// Matches upstream tools/approval_grep_spans.py.
func maskGrepPatternOperands(command string) string {
	lower := strings.ToLower(command)
	if !strings.Contains(lower, "grep") && !strings.Contains(lower, "rg ") && !strings.Contains(lower, "rg\t") {
		return command
	}
	lines := strings.Split(command, "\n")
	changed := false
	for li, line := range lines {
		words := splitShellWordsSimple(strings.TrimSpace(line))
		if len(words) < 2 {
			continue
		}
		base := strings.ToLower(filepath.Base(deobfuscateShellWord(words[0])))
		if base != "grep" && base != "egrep" && base != "fgrep" && base != "rg" {
			continue
		}
		// Find pattern operand(s): -e PAT / --regexp=PAT or first non-flag positional.
		explicit := false
		lineChanged := false
		for wi := 1; wi < len(words); wi++ {
			w := words[wi]
			if w == "-e" || w == "--regexp" {
				explicit = true
				if wi+1 < len(words) && isQuotedWord(words[wi+1]) {
					words[wi+1] = `""`
					lineChanged = true
				}
				wi++
				continue
			}
			if strings.HasPrefix(w, "--regexp=") {
				explicit = true
				val := strings.TrimPrefix(w, "--regexp=")
				if isQuotedWord(val) {
					words[wi] = `--regexp=""`
					lineChanged = true
				}
				continue
			}
			if !strings.HasPrefix(w, "-") && !explicit {
				if isQuotedWord(w) {
					words[wi] = `""`
					lineChanged = true
				}
				break
			}
		}
		if lineChanged {
			lines[li] = strings.Join(words, " ")
			changed = true
		}
	}
	if !changed {
		return command
	}
	return strings.Join(lines, "\n")
}

// hasMalformedGrepSegment reports whether any top-level grep/egrep command segment has
// unclosed quotes, mirroring upstream tools/approval_grep_spans.py:27-29.
func hasMalformedGrepSegment(command string) bool {
	low := strings.ToLower(command)
	if !strings.Contains(low, "grep") {
		return false
	}
	marked := markCommandStarts(command)
	for _, seg := range strings.Split(marked, "\n") {
		segTrim := strings.TrimSpace(seg)
		if segTrim == "" {
			continue
		}
		words := splitShellWordsSimple(segTrim)
		if len(words) == 0 {
			continue
		}
		i := 0
		for i < len(words) {
			w := strings.ToLower(filepath.Base(deobfuscateShellWord(words[i])))
			if wrapperWords[w] || envAssignWordRe.MatchString(words[i]) {
				i++
				continue
			}
			break
		}
		if i >= len(words) {
			continue
		}
		base := strings.ToLower(filepath.Base(deobfuscateShellWord(words[i])))
		if (base == "grep" || base == "egrep") && hasUnclosedQuote(segTrim) {
			return true
		}
	}
	return false
}

func isQuotedWord(w string) bool {
	return len(w) >= 2 && ((w[0] == '\'' && w[len(w)-1] == '\'') || (w[0] == '"' && w[len(w)-1] == '"'))
}

// isVerificationArtifactCleanup exempts `rm -f <tmpdir>/hermes-(verify|ad-hoc)-*`
// matching upstream _is_verification_artifact_cleanup.
var verifyArtifactNameRe = regexp.MustCompile(`^hermes-(?:verify|ad-hoc)-[A-Za-z0-9_.-]+$`)

func isVerificationArtifactCleanup(command string) bool {
	words := splitShellWordsSimple(strings.TrimSpace(command))
	if len(words) != 3 || words[0] != "rm" || words[1] != "-f" {
		return false
	}
	operand := unquoteShellWord(words[2])
	tmpDir := os.TempDir()
	if resolved, err := filepath.EvalSymlinks(tmpDir); err == nil {
		tmpDir = resolved
	}
	base := filepath.Base(operand)
	if !verifyArtifactNameRe.MatchString(base) {
		return false
	}
	cleanDir := filepath.Dir(operand)
	if resolved, err := filepath.EvalSymlinks(cleanDir); err == nil {
		cleanDir = resolved
	}
	return cleanDir == tmpDir
}

// hasHiddenInvisibleOrBidi checks for invisible/bidi Unicode controls and hidden
// variation selectors (matching upstream approval_variation_selectors.py + DANGEROUS_PATTERNS).
func hasHiddenInvisibleOrBidi(command string) bool {
	var prev rune
	for i := 0; i < len(command); {
		r, size := utf8.DecodeRuneInString(command[i:])
		// Zero-width, bidi overrides/isolates, tag chars, Mongolian vowel separator, BOM
		switch {
		case r == 0x200B || r == 0x200C || r == 0x200E || r == 0x200F ||
			(r >= 0x202A && r <= 0x202E) ||
			(r >= 0x2060 && r <= 0x2064) ||
			(r >= 0x2066 && r <= 0x2069) ||
			r == 0xFEFF || r == 0x180E ||
			(r >= 0xE0000 && r <= 0xE007F):
			return true
		case r == 0x200D:
			// ZWJ allowed only between emoji characters (or after U+FE0F)
			next, _ := utf8.DecodeRuneInString(command[i+size:])
			if !(isEmojiRune(prev) || prev == 0xFE0F) || !isEmojiRune(next) {
				return true
			}
		case (r >= 0xFE00 && r <= 0xFE0F) || (r >= 0xE0100 && r <= 0xE01EF):
			// Variation selector allowed after emoji presentation bases or keycap sequence
			if !isEmojiPresentationBase(prev) {
				// Allow keycap: [0-9#*] + U+FE0F + U+20E3
				next, _ := utf8.DecodeRuneInString(command[i+size:])
				if !(r == 0xFE0F && next == 0x20E3 && (prev == '#' || prev == '*' || (prev >= '0' && prev <= '9'))) {
					return true
				}
			}
		}
		prev = r
		i += size
	}
	return false
}

func isEmojiRune(r rune) bool {
	return (r >= 0x1F000 && r <= 0x1FAFF) || (r >= 0x2600 && r <= 0x27BF)
}

func isEmojiPresentationBase(r rune) bool {
	if isEmojiRune(r) {
		return true
	}
	switch r {
	case 0x00A9, 0x00AE, 0x203C, 0x2049, 0x2122, 0x2139, 0x21A9, 0x21AA,
		0x231A, 0x231B, 0x2328, 0x23CF, 0x24C2, 0x25AA, 0x25AB, 0x25B6, 0x25C0,
		0x2934, 0x2935, 0x2B1B, 0x2B1C, 0x2B50, 0x2B55, 0x3030, 0x303D, 0x3297, 0x3299:
		return true
	}
	return (r >= 0x2194 && r <= 0x2199) || (r >= 0x23E9 && r <= 0x23F3) ||
		(r >= 0x23F8 && r <= 0x23FA) || (r >= 0x25FB && r <= 0x25FE) ||
		(r >= 0x2B05 && r <= 0x2B07)
}

// sanitizeApprovalDisplayText implements upstream agent/redact_approval_display.py:
// makes hidden Unicode/control/bidi/variation-selector characters visible as escapes,
// collapses 3+ consecutive blank lines and long whitespace padding runs (21+ mid-line
// or 65+ line-leading) so tail commands cannot be pushed off-screen.
func sanitizeApprovalDisplayText(s string) string {
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var b strings.Builder
	b.Grow(len(s))
	runes := []rune(s)
	n := len(runes)
	for i := 0; i < n; {
		r := runes[i]
		if r == '\t' {
			b.WriteString("  ")
			i++
			continue
		}
		if r == '\n' {
			b.WriteByte('\n')
			i++
			continue
		}
		if isHiddenApprovalRune(r) {
			j := i + 1
			for j < n && runes[j] == r {
				j++
			}
			count := j - i
			esc := formatUnicodeEscape(r)
			if count >= 4 {
				fmt.Fprintf(&b, "⟨%s ×%d⟩", esc, count)
			} else {
				for range count {
					b.WriteString(esc)
				}
			}
			i = j
			continue
		}
		b.WriteRune(r)
		i++
	}
	out := b.String()
	// Collapse 3+ consecutive blank or whitespace-only lines.
	out = approvalBlankLinesRe.ReplaceAllStringFunc(out, func(m string) string {
		cnt := strings.Count(m, "\n") - 1
		return fmt.Sprintf("\n⟨+%d blank lines⟩\n", cnt)
	})
	// Collapse long mid-line (21+) or line-leading (65+) whitespace padding runs.
	out = collapseApprovalPadding(out)
	return out
}

var approvalBlankLinesRe = regexp.MustCompile(`\n(?:[ \t\x{00a0}\x{1680}\x{2000}-\x{200a}\x{202f}\x{205f}\x{3000}]*\n){3,}`)

func collapseApprovalPadding(s string) string {
	lines := strings.Split(s, "\n")
	for idx, line := range lines {
		// Leading padding >= 65 spaces
		lead := 0
		for lead < len(line) && (line[lead] == ' ' || line[lead] == '\t') {
			lead++
		}
		if lead >= 65 {
			line = fmt.Sprintf(" ⟨+%d whitespace chars⟩ ", lead) + line[lead:]
		}
		// Mid-line padding >= 21 spaces after non-space
		line = approvalMidPadRe.ReplaceAllStringFunc(line, func(m string) string {
			return fmt.Sprintf(" ⟨+%d whitespace chars⟩ ", len(m))
		})
		lines[idx] = line
	}
	return strings.Join(lines, "\n")
}

var approvalMidPadRe = regexp.MustCompile(`[ \t]{21,}`)

func isHiddenApprovalRune(r rune) bool {
	if r == '\x1b' || r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
		return true
	}
	if r == 0x034F || r == 0x115F || r == 0x1160 || r == 0x17B4 || r == 0x17B5 ||
		(r >= 0x180B && r <= 0x180F) || r == 0x2800 || r == 0x3164 || r == 0xFFA0 ||
		(r >= 0xFE00 && r <= 0xFE0F) || (r >= 0xE0100 && r <= 0xE01EF) {
		return true
	}
	if unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
		return true
	}
	return false
}

func formatUnicodeEscape(r rune) string {
	if r == '\x1b' {
		return "␛"
	}
	if r <= 0xFF {
		return fmt.Sprintf(`\x%02x`, r)
	}
	if r <= 0xFFFF {
		return fmt.Sprintf(`\u%04x`, r)
	}
	return fmt.Sprintf(`\U%08x`, r)
}
