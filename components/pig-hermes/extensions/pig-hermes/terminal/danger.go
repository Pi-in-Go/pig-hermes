package terminal

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type commandRule struct {
	re          *regexp.Regexp
	description string
	hardline    bool
}

// dangerousCommandRules mirrors Hermes's hardline + dangerous-command detection tables
// in tools/approval_detection.py. Commands are normalized before matching so flag splits
// (`rm -r -f`, `rm --recursive --force`), extra whitespace, and line continuations cannot bypass rules.
var dangerousCommandRules = []commandRule{
	// Hardline (unconditional blocks)
	{
		re:          regexp.MustCompile(`(?i)(?:^|[;&|\n]\s*)(?:sudo\s+)?rm\s+(?:-(?:[a-z]*r[a-z]*f|[a-z]*f[a-z]*r)[a-z]*\b|(?:(?:-[a-z]*r[a-z]*|--recursive)\s+(?:-[a-z]*f[a-z]*|--force)|(?:-[a-z]*f[a-z]*|--force)\s+(?:-[a-z]*r[a-z]*|--recursive))\b)(?:\s+--no-preserve-root|\s+--)?\s+(?:/(?:\*|\s|$|[;&|])|~/?(?:\*|\s|$|[;&|])|"?\$HOME"?/?(?:\*|\s|$|[;&|])|"?\$\{HOME\}"?/?(?:\*|\s|$|[;&|]))`),
		description: "recursive forced deletion of root or home directory",
		hardline:    true,
	},
	{
		re:          regexp.MustCompile(`(?i)(?:^|[;&|\n]\s*)(?:sudo\s+)?find\s+(?:/|/\*|~/?|"?\$HOME"?)(?:\s+[^;&|\n]*)?\s+-delete\b`),
		description: "recursive find -delete on root or home directory",
		hardline:    true,
	},
	{
		re:          regexp.MustCompile(`(?i)(?:^|[;&|\n]\s*)(?:sudo\s+)?mkfs(?:\.[a-z0-9_-]+)?\b`),
		description: "format filesystem with mkfs",
		hardline:    true,
	},
	{
		re:          regexp.MustCompile(`(?i)(?:^|[;&|\n]\s*)(?:sudo\s+)?(?:wipefs|fdisk|parted|gdisk|sfdisk|diskutil\s+erase(?:Disk|Volume))\b`),
		description: "destructive disk partitioning or wipe",
		hardline:    true,
	},
	{
		re:          regexp.MustCompile(`(?i)(?:^|[;&|\n]\s*)(?:sudo\s+)?dd\b[^\n;|&]*\bof=/dev/(?:sd|nvme|hd|vd|xvd|mmcblk|r?disk)`),
		description: "raw block device overwrite with dd",
		hardline:    true,
	},
	{
		re:          regexp.MustCompile(`(?i)>\s*/dev/(?:sd|nvme|hd|vd|xvd|mmcblk|r?disk)`),
		description: "direct write to raw block device",
		hardline:    true,
	},
	{
		re:          regexp.MustCompile(`:\(\)\s*\{\s*:\s*\|\s*:\s*&\s*\}\s*;\s*:`),
		description: "fork bomb",
		hardline:    true,
	},
	{
		re:          regexp.MustCompile(`(?i)\b(?:while\s+true|for\s*\(\s*;\s*;\s*\))\b[^;\n]*&\s*(?:done|\})`),
		description: "unbounded background fork loop",
		hardline:    true,
	},
	{
		re:          regexp.MustCompile(`(?i)(?:^|[;&|\n]\s*)(?:sudo\s+)?(?:shutdown|reboot|poweroff|halt|init\s+[06])\b`),
		description: "host shutdown or reboot",
		hardline:    true,
	},
	{
		re:          regexp.MustCompile(`(?i)(?:^|[;&|\n]\s*)(?:sudo\s+)?chmod\s+(?:-[a-z]*R[a-z]*|--recursive)\s+(?:0?777|a\+rwx)\s+/(?:\s|$|[;&|])`),
		description: "recursive world-writable permissions on root filesystem (chmod -R 777 /)",
		hardline:    true,
	},
	{
		re:          regexp.MustCompile(`(?i)(?:^|[;&|\n]\s*)(?:sudo\s+)?chown\s+(?:-[a-z]*R[a-z]*|--recursive)\s+\S+\s+/(?:\s|$|[;&|])`),
		description: "recursive ownership change on root filesystem (chown -R /)",
		hardline:    true,
	},

	// Dangerous (require confirmation when !Yolo)
	{
		re:          regexp.MustCompile(`(?i)\brm\s+(?:-[a-z]*r[a-z]*f|-[a-z]*f[a-z]*r|(?:-[a-z]*r[a-z]*|--recursive)\s+(?:-[a-z]*f[a-z]*|--force)|(?:-[a-z]*f[a-z]*|--force)\s+(?:-[a-z]*r[a-z]*|--recursive))\b`),
		description: "recursive forced delete (rm -rf)",
	},
	{
		re:          regexp.MustCompile(`(?i)\bfind\b[^\n;|&]*\s-delete\b`),
		description: "bulk deletion via find -delete",
	},
	{
		re:          regexp.MustCompile(`(?i)\bchmod\s+(?:-[a-z]*R[a-z]*|--recursive)\s+(?:0?777|a\+rwx)\b`),
		description: "recursive world-writable permissions (chmod -R 777)",
	},
	{
		re:          regexp.MustCompile(`(?i)\b(?:curl|wget)\b[^|]*\|\s*(?:sudo\s+)?(?:sh|bash|zsh|dash|ksh|python3?|perl|ruby|node)\b`),
		description: "download and pipe directly to shell/interpreter",
	},
	{
		re:          regexp.MustCompile(`(?i)\b(?:sh|bash|zsh)\s+-c\s+["']?\$\((?:curl|wget)\b`),
		description: "remote script execution via subshell download",
	},
	{
		re:          regexp.MustCompile(`(?i)\bgit\s+push\b.*(?:--force(?:-with-lease)?|-f)\b`),
		description: "git force push",
	},
	{
		re:          regexp.MustCompile(`(?i)\bgit\s+reset\s+--hard\b`),
		description: "git reset --hard (discards uncommitted work)",
	},
	{
		re:          regexp.MustCompile(`(?i)\bgit\s+clean\s+-[a-z]*f`),
		description: "git clean -f (deletes untracked files)",
	},
	{
		re:          regexp.MustCompile(`(?i)\b(?:drop\s+(?:database|table|schema)|truncate\s+table)\b`),
		description: "destructive SQL statement",
	},
	{
		re:          regexp.MustCompile(`(?i)(?:>|>>|\btee\b)\s*(?:/etc/|/private/etc/|~/.ssh/|~/\.bashrc|~/\.zshrc|~/\.profile|\$HOME/\.ssh/)`),
		description: "overwrite sensitive system or shell config file",
	},
	{
		re:          regexp.MustCompile(`(?i)\b(?:killall|pkill)\s+-9\b|\bkill\s+-9\s+-1\b`),
		description: "forced mass process termination",
	},
	{
		re:          regexp.MustCompile(`(?i)\b(?:iptables\s+-F|ufw\s+disable|pfctl\s+-d)\b`),
		description: "disable or flush host firewall",
	},
	{
		re:          regexp.MustCompile(`(?i)\b(?:docker|podman)\s+(?:system\s+prune|rm\s+-f|rmi\s+-f)\b`),
		description: "destructive container/image removal",
	},
	{
		re:          regexp.MustCompile(`(?i)\bkubectl\s+delete\b`),
		description: "Kubernetes resource deletion",
	},
	{
		re:          regexp.MustCompile(`(?i)\b(?:systemctl|launchctl)\s+(?:stop|disable|unload)\b`),
		description: "stop or disable system service",
	},
	{
		re:          regexp.MustCompile(`(?i)\b(?:crontab\s+-r|shred\b|srm\b)`),
		description: "destructive crontab wipe or secure file shred",
	},
	{
		re:          regexp.MustCompile(`(?i)\bsudo\b`),
		description: "privileged command execution via sudo",
	},
}

var (
	lineContinuationRe = regexp.MustCompile(`\\\r?\n`)
	horizontalSpaceRe  = regexp.MustCompile(`[ \t]+`)
)

// normalizeCommandForDangerCheck collapses backslash line continuations and repeated
// horizontal whitespace (preserving newlines so command boundaries remain accurate).
func normalizeCommandForDangerCheck(command string) string {
	s := strings.TrimSpace(command)
	if s == "" {
		return ""
	}
	s = lineContinuationRe.ReplaceAllString(s, " ")
	s = horizontalSpaceRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// checkDangerousCommand classifies a shell command using upstream's full hardline +
// dangerous detection pipeline (approval_rules.go + approval_parse.go).
// Returns (reason, hardline). Empty reason means the command is not flagged.
func checkDangerousCommand(command string) (string, bool) {
	if strings.TrimSpace(command) == "" {
		return "", false
	}
	primary, _, hardline := detectAllFindings(command)
	return primary, hardline
}

var (
	reinterpretedArgRe   = regexp.MustCompile(`(?:^|[ \t])(?:-[^-\s]*[ce]|--(?:command|eval))(?:[= \t]|$)`)
	subscriptAssignRe    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\[.*\]\+?=$`)
	subscriptBuiltinsMap = map[string]string{
		"test": "-v", "[": "-v", "[[": "", "printf": "-v",
		"unset": "", "read": "", "declare": "", "typeset": "", "local": "", "let": "",
	}
)

func isShellControlChar(ch byte) bool {
	switch ch {
	case '\n', '\r', ';', '&', '|', '<', '>', '`', '$', '(', ')':
		return true
	}
	return false
}

func evaluatesQuotedSubscript(command string) bool {
	joined := lineContinuationRe.ReplaceAllString(command, "")
	words := splitShellWordsSimple(strings.TrimSpace(joined))
	if len(words) == 0 {
		return false
	}
	dequoted := make([]string, len(words))
	for i, w := range words {
		dequoted[i] = stripWordQuotesAndEscapes(w)
	}
	for len(dequoted) > 0 {
		w := dequoted[0]
		if subscriptAssignRe.MatchString(w) {
			return true
		}
		switch w {
		case "builtin", "command", "time", "!":
			dequoted = dequoted[1:]
			for w != "!" && len(dequoted) > 0 && strings.HasPrefix(dequoted[0], "-") {
				dequoted = dequoted[1:]
			}
		default:
			if envAssignWordRe.MatchString(w) {
				dequoted = dequoted[1:]
			} else {
				goto checkBuiltin
			}
		}
	}
checkBuiltin:
	if len(dequoted) == 0 {
		return false
	}
	req, ok := subscriptBuiltinsMap[dequoted[0]]
	if !ok {
		return false
	}
	if req == "" {
		return true
	}
	for _, arg := range dequoted[1:] {
		if strings.HasPrefix(arg, req) || matchAllowlistGlob(arg, req) {
			return true
		}
	}
	return false
}

// hasCompoundShellOperators reports whether command is too compound for command_allowlist.
// Matches upstream tools/approval_floors.py:_has_allowlist_shell_operator:
//   - rejects unquoted ; & | < > \n \r ` $(
//   - rejects double-quoted $ or `
//   - rejects unterminated quotes
//   - expands ANSI-C $'...' first so quote tracking matches bash
//   - rejects quoted/escaped control chars when paired with -c/-e/--command/--eval,
//     subscript-evaluating builtins (test -v, [[, printf -v, declare, ...), or unquoted ${/$[/{.
func hasCompoundShellOperators(command string) bool {
	cmd := expandAnsiCQuotes(command)
	var quote byte
	hasReinterpretable := false
	paramExpansion := false
	testVMode := evaluatesQuotedSubscript(cmd)

	n := len(cmd)
	for i := 0; i < n; {
		ch := cmd[i]
		if ch == '\\' && quote != '\'' {
			if i+1 < n && isShellControlChar(cmd[i+1]) {
				hasReinterpretable = true
			}
			i += 2
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			} else if quote == '"' && (ch == '`' || ch == '$') {
				return true
			} else if isShellControlChar(ch) {
				hasReinterpretable = true
			}
			i++
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			i++
			continue
		}
		if ch == '$' {
			if i+1 < n && cmd[i+1] == '(' {
				return true
			}
			if i+1 < n && (cmd[i+1] == '{' || cmd[i+1] == '[') {
				paramExpansion = true
			}
			i++
			continue
		}
		if ch == '{' {
			paramExpansion = true
			i++
			continue
		}
		if isShellControlChar(ch) && ch != '(' && ch != ')' {
			return true
		}
		i++
	}
	if quote != 0 {
		return true
	}
	if (testVMode || paramExpansion) && hasReinterpretable {
		return true
	}
	return hasReinterpretable && reinterpretedArgRe.MatchString(cmd)
}

// normalizeApprovalPattern returns a stable key for session/permanent allowlist storage.
func normalizeApprovalPattern(command string) string {
	return strings.TrimSpace(command)
}

// escapeAllowlistGlob escapes glob metacharacters so modal approvals with
// *, ?, or [ are persisted as literal matches rather than wildcards.
func escapeAllowlistGlob(pattern string) string {
	if !strings.ContainsAny(pattern, "*?[") {
		return pattern
	}
	var b strings.Builder
	b.Grow(len(pattern) + 4)
	for i := range len(pattern) {
		switch pattern[i] {
		case '\\', '*', '?', '[':
			b.WriteByte('\\')
		}
		b.WriteByte(pattern[i])
	}
	return b.String()
}

// matchAllowlistGlob matches text against pattern supporting *, ?, [...], and
// backslash escapes (\*, \?, \[, \\).
func matchAllowlistGlob(pattern, text string) bool {
	pi, ti := 0, 0
	starPi, starTi := -1, -1
	for ti < len(text) {
		if pi < len(pattern) {
			switch pattern[pi] {
			case '\\':
				if pi+1 < len(pattern) && pattern[pi+1] == text[ti] {
					pi += 2
					ti++
					continue
				}
			case '*':
				starPi = pi
				starTi = ti
				pi++
				continue
			case '?':
				pi++
				ti++
				continue
			case '[':
				if end, matched := matchCharClass(pattern[pi:], text[ti]); end > 0 {
					if matched {
						pi += end
						ti++
						continue
					}
				} else if pattern[pi] == text[ti] {
					pi++
					ti++
					continue
				}
			default:
				if pattern[pi] == text[ti] {
					pi++
					ti++
					continue
				}
			}
		}
		if starPi >= 0 {
			pi = starPi + 1
			starTi++
			ti = starTi
			continue
		}
		return false
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}

// matchCharClass matches a bracket expression at the start of pat against ch.
// Returns (consumedLen, matched); consumedLen == 0 if no closing ']'.
func matchCharClass(pat string, ch byte) (int, bool) {
	if len(pat) < 2 || pat[0] != '[' {
		return 0, false
	}
	i := 1
	neg := false
	if i < len(pat) && (pat[i] == '!' || pat[i] == '^') {
		neg = true
		i++
	}
	matched := false
	first := true
	for i < len(pat) {
		if pat[i] == ']' && !first {
			if neg {
				return i + 1, !matched
			}
			return i + 1, matched
		}
		first = false
		lo := pat[i]
		if lo == '\\' && i+1 < len(pat) {
			i++
			lo = pat[i]
		}
		if i+2 < len(pat) && pat[i+1] == '-' && pat[i+2] != ']' {
			hi := pat[i+2]
			i += 3
			if ch >= lo && ch <= hi {
				matched = true
			}
			continue
		}
		if ch == lo {
			matched = true
		}
		i++
	}
	return 0, false
}

// matchesAllowlistEntry reports whether command matches a single disk command_allowlist entry.
// Compound commands are never eligible to match the allowlist.
// Exact normalized equality always matches; globs (*, ?, [...]) are supported for hand-authored
// entries while escaped metacharacters (\*, \?, \[) match literally.
func matchesAllowlistEntry(command, pattern string) bool {
	cmd := strings.TrimSpace(command)
	pat := strings.TrimSpace(pattern)
	if cmd == "" || pat == "" || hasCompoundShellOperators(cmd) {
		return false
	}
	if cmd == pat {
		return true
	}
	if strings.ContainsAny(pat, "*?[") {
		return matchAllowlistGlob(pat, cmd)
	}
	return false
}

// loadCommandAllowlist reads command_allowlist entries live from configFile.
func loadCommandAllowlist(configFile string) []string {
	if strings.TrimSpace(configFile) == "" {
		return nil
	}
	raw, err := os.ReadFile(configFile)
	if err != nil {
		return nil
	}
	return parseCommandAllowlistYAML(string(raw))
}

func parseCommandAllowlistYAML(content string) []string {
	var out []string
	inList := false
	listIndent := -1
	sc := bufio.NewScanner(strings.NewReader(content))
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if inList {
			if indent >= listIndent && strings.HasPrefix(trimmed, "- ") {
				item := unquoteAllowlistItem(strings.TrimSpace(strings.TrimPrefix(trimmed, "- ")))
				if item != "" {
					out = append(out, item)
				}
				continue
			}
			if indent <= listIndent && !strings.HasPrefix(trimmed, "- ") {
				inList = false
			}
		}
		if indent == 0 && strings.HasPrefix(trimmed, "command_allowlist:") {
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "command_allowlist:"))
			if rest == "" {
				inList = true
				listIndent = indent
				continue
			}
			if strings.HasPrefix(rest, "[") && strings.HasSuffix(rest, "]") {
				inner := strings.TrimSpace(rest[1 : len(rest)-1])
				if inner != "" {
					for _, part := range strings.Split(inner, ",") {
						if item := unquoteAllowlistItem(strings.TrimSpace(part)); item != "" {
							out = append(out, item)
						}
					}
				}
			} else if item := unquoteAllowlistItem(rest); item != "" {
				// Legacy scalar-string YAML recovery (upstream _read_permanent_allowlist).
				out = append(out, item)
			}
		}
	}
	return out
}

func unquoteAllowlistItem(s string) string {
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		inner := s[1 : len(s)-1]
		var b strings.Builder
		b.Grow(len(inner))
		for i := 0; i < len(inner); i++ {
			if inner[i] == '\\' && i+1 < len(inner) {
				switch inner[i+1] {
				case '\\':
					b.WriteByte('\\')
					i++
					continue
				case '"':
					b.WriteByte('"')
					i++
					continue
				case 'n':
					b.WriteByte('\n')
					i++
					continue
				case 'r':
					b.WriteByte('\r')
					i++
					continue
				case 't':
					b.WriteByte('\t')
					i++
					continue
				}
			}
			b.WriteByte(inner[i])
		}
		return b.String()
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'")
	}
	return s
}

func quoteAllowlistItem(s string) string {
	escaped := strings.ReplaceAll(s, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	escaped = strings.ReplaceAll(escaped, "\n", `\n`)
	escaped = strings.ReplaceAll(escaped, "\r", `\r`)
	escaped = strings.ReplaceAll(escaped, "\t", `\t`)
	return `"` + escaped + `"`
}

// appendCommandAllowlist additively merges pattern into command_allowlist in configFile.
// It re-reads the current disk file first so any hand-edited entries and other YAML
// keys are preserved verbatim.
func appendCommandAllowlist(configFile, pattern string) error {
	pattern = normalizeApprovalPattern(pattern)
	if strings.TrimSpace(configFile) == "" || pattern == "" {
		return nil
	}
	if hasCompoundShellOperators(pattern) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(configFile), 0o755); err != nil {
		return err
	}

	perm := os.FileMode(0o600)
	var raw string
	if info, err := os.Stat(configFile); err == nil && !info.IsDir() {
		perm = info.Mode().Perm()
	}
	if data, err := os.ReadFile(configFile); err == nil {
		raw = string(data)
	} else if !os.IsNotExist(err) {
		return err
	}

	existing := parseCommandAllowlistYAML(raw)
	for _, item := range existing {
		if item == pattern {
			return nil
		}
	}

	var lines []string
	if raw != "" {
		lines = strings.Split(strings.TrimRight(raw, "\n"), "\n")
	}

	// Find existing top-level command_allowlist block.
	blockStart := -1
	blockEnd := -1
	itemIndent := -1
	inlineFlow := false
	for i, l := range lines {
		trimmed := strings.TrimSpace(l)
		indent := len(l) - len(strings.TrimLeft(l, " "))
		if indent == 0 && strings.HasPrefix(trimmed, "command_allowlist:") {
			blockStart = i
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "command_allowlist:"))
			if rest != "" {
				inlineFlow = true
				blockEnd = i + 1
			} else {
				blockEnd = i + 1
				for blockEnd < len(lines) {
					nl := lines[blockEnd]
					nt := strings.TrimSpace(nl)
					if nt == "" || strings.HasPrefix(nt, "#") {
						blockEnd++
						continue
					}
					nIndent := len(nl) - len(strings.TrimLeft(nl, " "))
					if nIndent >= indent && strings.HasPrefix(nt, "- ") {
						if itemIndent < 0 {
							itemIndent = nIndent
						}
						blockEnd++
						continue
					}
					break
				}
			}
			break
		}
	}

	var outLines []string
	if blockStart == -1 {
		outLines = append(outLines, lines...)
		outLines = append(outLines, "command_allowlist:", "  - "+quoteAllowlistItem(pattern))
	} else if inlineFlow {
		outLines = append(outLines, lines[:blockStart]...)
		outLines = append(outLines, "command_allowlist:")
		for _, item := range existing {
			outLines = append(outLines, "  - "+quoteAllowlistItem(item))
		}
		outLines = append(outLines, "  - "+quoteAllowlistItem(pattern))
		outLines = append(outLines, lines[blockEnd:]...)
	} else {
		// Insert right after the last list item in the block (before trailing blank lines if any).
		insertAt := blockEnd
		for insertAt > blockStart+1 && strings.TrimSpace(lines[insertAt-1]) == "" {
			insertAt--
		}
		if itemIndent < 0 {
			itemIndent = 2
		}
		prefix := strings.Repeat(" ", itemIndent) + "- "
		outLines = append(outLines, lines[:insertAt]...)
		outLines = append(outLines, prefix+quoteAllowlistItem(pattern))
		outLines = append(outLines, lines[insertAt:]...)
	}

	out := strings.Join(outLines, "\n") + "\n"
	tmp, err := os.CreateTemp(filepath.Dir(configFile), "config-allowlist-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := tmp.WriteString(out); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, configFile)
}

// matchingAllowlistEntry returns the matching command_allowlist entry (or ""), and its scope.
func matchingAllowlistEntry(command string, sessionApproved map[string]bool, configFile string) (rule string, scope string) {
	normCmd := normalizeApprovalPattern(command)
	if normCmd == "" || hasCompoundShellOperators(normCmd) {
		return "", ""
	}
	if sessionApproved[normCmd] {
		return normCmd, "session"
	}
	for _, pat := range loadCommandAllowlist(configFile) {
		if matchesAllowlistEntry(normCmd, pat) {
			return pat, "allowlist"
		}
	}
	return "", ""
}

// isCommandAllowlisted checks sessionApproved (exact normalized match) first,
// then live disk command_allowlist. Compound commands always return false.
func isCommandAllowlisted(command string, sessionApproved map[string]bool, configFile string) bool {
	_, scope := matchingAllowlistEntry(command, sessionApproved, configFile)
	return scope != ""
}
