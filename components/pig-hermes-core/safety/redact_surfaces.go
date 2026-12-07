package safety

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// RedactionUnavailableSentinel is returned when fail-closed egress redaction encounters an error.
const RedactionUnavailableSentinel = "[redaction-unavailable]"

// RedactionUnverifiedSentinel is returned when structured fail-closed redaction cannot verify settlement.
const RedactionUnverifiedSentinel = "[redaction-unverified]"

// RedactWalkMaxDepth bounds recursive structured redaction nesting (upstream REDACT_WALK_MAX_DEPTH = 320).
const RedactWalkMaxDepth = 320

// --- 1. Control/CSI/zero-width-split prefix token redaction (agent/redact_control_split.py) ---

var (
	controlSplitCSIRe = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x9b[0-?]*[ -/]*[@-~]|\x1b[ -/]+[@-~]|\x1b[NO].|\x1b[78=>M]`)
)

func isControlSplitNoiseRune(r rune) bool {
	return (r >= 0x00 && r <= 0x1F) || r == 0x7F ||
		(r >= 0x200B && r <= 0x200F) ||
		(r >= 0x2028 && r <= 0x202F) ||
		r == 0x2060 || r == 0xFEFF
}

func isTokenBodyByte(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') ||
		b == '_' || b == '-' || b == '.' || b == '+' || b == '/'
}

// MaskControlSplitTokens masks vendor-prefixed tokens split by control chars, zero-width
// Unicode characters, or ANSI CSI escape sequences. Matches agent/redact_control_split.py.
func MaskControlSplitTokens(text string, maskFn func(string) string) string {
	if text == "" {
		return text
	}
	// Quick check: must contain at least one control/ESC/zero-width rune.
	hasNoise := false
	for _, r := range text {
		if r == 0x1B || r == 0x9B || isControlSplitNoiseRune(r) {
			hasNoise = true
			break
		}
	}
	if !hasNoise {
		return text
	}

	// Build 1:1 shadow copy mapping each shadow byte index -> original byte index.
	var shadow strings.Builder
	shadow.Grow(len(text))
	origIdx := make([]int, 0, len(text))
	noisePos := make([]bool, len(text))

	i := 0
	for i < len(text) {
		if text[i] == 0x1B || text[i] == 0x9B {
			if loc := controlSplitCSIRe.FindStringIndex(text[i:]); loc != nil && loc[0] == 0 {
				for k := i; k < i+loc[1]; k++ {
					noisePos[k] = true
				}
				i += loc[1]
				continue
			}
		}
		r := rune(text[i])
		size := 1
		if r >= 0x80 {
			for _, rr := range text[i:] {
				r = rr
				size = len(string(rr))
				break
			}
		}
		if isControlSplitNoiseRune(r) {
			for k := i; k < i+size; k++ {
				noisePos[k] = true
			}
			i += size
			continue
		}
		for k := 0; k < size; k++ {
			shadow.WriteByte(text[i+k])
			origIdx = append(origIdx, i+k)
		}
		i += size
	}

	shadowStr := shadow.String()
	if !hasKnownPrefix(shadowStr) {
		return text
	}
	matches := vendorPrefixRe.FindAllStringIndex(shadowStr, -1)
	if len(matches) == 0 {
		return text
	}

	type span struct{ start, end int }
	var spans []span
	for _, m := range matches {
		if m[0] >= len(origIdx) || m[1]-1 >= len(origIdx) {
			continue
		}
		oStart := origIdx[m[0]]
		oEnd := origIdx[m[1]-1] + 1
		// Only mask spans that actually contained stripped noise (non-split tokens are handled by normal pass).
		containsNoise := false
		for k := oStart; k < oEnd; k++ {
			if noisePos[k] {
				containsNoise = true
				break
			}
		}
		if !containsNoise {
			continue
		}
		// Verify all non-noise bytes in [oStart, oEnd) are valid token-body chars (or trailing '=').
		valid := true
		for k := oStart; k < oEnd; k++ {
			if noisePos[k] {
				continue
			}
			if !isTokenBodyByte(text[k]) && text[k] != '=' {
				valid = false
				break
			}
		}
		if valid {
			spans = append(spans, span{start: oStart, end: oEnd})
		}
	}
	if len(spans) == 0 {
		return text
	}
	// Merge overlapping spans.
	sort.Slice(spans, func(a, b int) bool { return spans[a].start < spans[b].start })
	merged := []span{spans[0]}
	for _, sp := range spans[1:] {
		last := &merged[len(merged)-1]
		if sp.start <= last.end {
			if sp.end > last.end {
				last.end = sp.end
			}
		} else {
			merged = append(merged, sp)
		}
	}
	var out strings.Builder
	pos := 0
	for _, sp := range merged {
		out.WriteString(text[pos:sp.start])
		// Reconstruct clean token from non-noise bytes for maskFn.
		var clean strings.Builder
		for k := sp.start; k < sp.end; k++ {
			if !noisePos[k] {
				clean.WriteByte(text[k])
			}
		}
		out.WriteString(maskFn(clean.String()))
		pos = sp.end
	}
	out.WriteString(text[pos:])
	return out.String()
}

// --- 2. Python dict repr secret fields + pytest/exception diagnostic line pass ---

var pythonReprSecretKeys = map[string]bool{
	"access_token": true, "refresh_token": true, "id_token": true, "auth_token": true,
	"token": true, "api_key": true, "apikey": true, "client_secret": true,
	"secret": true, "password": true, "passwd": true, "private_key": true,
	"credential": true, "credentials": true, "authorization": true, "bearer": true,
	"secret_value": true, "raw_secret": true, "secret_input": true, "key_material": true,
}

var pythonReprEnvSuffixes = []string{
	"_API_KEY", "_TOKEN", "_SECRET", "_PASSWORD", "_PASSWD", "_CREDENTIAL", "_CREDENTIALS",
}

var pythonReprCredSuffixes = []string{
	"apikey", "api_key", "token", "secret", "password", "passwd", "credential", "credentials",
}

var (
	pythonReprSingleFieldRe = regexp.MustCompile(`'([A-Za-z_][A-Za-z0-9_]*)'(\s*:\s*)([bB]?)'((?:\\.|[^'\\])+)'`)
	pythonReprDoubleFieldRe = regexp.MustCompile(`'([A-Za-z_][A-Za-z0-9_]*)'(\s*:\s*)([bB]?)"((?:\\.|[^"\\])+)"`)
	pytestDiagnosticLineRe  = regexp.MustCompile(`^([ \t]*E[ \t]{2,})(.*)$`)
	pythonExceptionLineRe   = regexp.MustCompile(`^((?:[A-Za-z_]\w*\.)*[A-Za-z_]\w*(?:Error|Exception|Warning):[ \t]*)(.*)$`)
)

func isPythonReprSecretKey(key string) bool {
	low := strings.ToLower(key)
	if pythonReprSecretKeys[low] {
		return true
	}
	for _, suf := range pythonReprEnvSuffixes {
		if strings.HasSuffix(key, suf) {
			return true
		}
	}
	for _, suf := range pythonReprCredSuffixes {
		if strings.HasSuffix(low, suf) && len(low) > len(suf) {
			return true
		}
	}
	return false
}

// RedactPythonReprFields redacts secret values in Python dict repr strings like {'API_KEY': 'secret'}.
func RedactPythonReprFields(text string, maskFn func(string) string) string {
	if !strings.Contains(text, "'") || !strings.Contains(text, ":") {
		return text
	}
	text = pythonReprSingleFieldRe.ReplaceAllStringFunc(text, func(m string) string {
		sm := pythonReprSingleFieldRe.FindStringSubmatch(m)
		if len(sm) < 5 || !isPythonReprSecretKey(sm[1]) {
			return m
		}
		if strings.Contains(sm[4], "***") || strings.Contains(sm[4], "«redacted") {
			return m
		}
		return "'" + sm[1] + "'" + sm[2] + sm[3] + "'" + maskFn(sm[4]) + "'"
	})
	text = pythonReprDoubleFieldRe.ReplaceAllStringFunc(text, func(m string) string {
		sm := pythonReprDoubleFieldRe.FindStringSubmatch(m)
		if len(sm) < 5 || !isPythonReprSecretKey(sm[1]) {
			return m
		}
		if strings.Contains(sm[4], "***") || strings.Contains(sm[4], "«redacted") {
			return m
		}
		return "'" + sm[1] + "'" + sm[2] + sm[3] + `"` + maskFn(sm[4]) + `"`
	})
	return text
}

// RedactPythonDiagnosticReprLines runs Python repr redaction only on pytest diagnostic
// lines (`E       ...`) and Python exception lines (`ValueError: ...`).
func RedactPythonDiagnosticReprLines(text string, maskFn func(string) string) string {
	if !strings.Contains(text, "'") || !strings.Contains(text, ":") {
		return text
	}
	lines := strings.Split(text, "\n")
	changed := false
	for i, line := range lines {
		if m := pytestDiagnosticLineRe.FindStringSubmatch(line); len(m) == 3 {
			red := RedactPythonReprFields(m[2], maskFn)
			if red != m[2] {
				lines[i] = m[1] + red
				changed = true
			}
			continue
		}
		if m := pythonExceptionLineRe.FindStringSubmatch(line); len(m) == 3 {
			red := RedactPythonReprFields(m[2], maskFn)
			if red != m[2] {
				lines[i] = m[1] + red
				changed = true
			}
		}
	}
	if !changed {
		return text
	}
	return strings.Join(lines, "\n")
}

// --- 3. Keyword/value connection-string password masking (agent/redact_connstr.py) ---

var (
	kvConnstrGateRe      = regexp.MustCompile(`(?i)(?:password|pwd)\s*=`)
	kvConnstrCompanionRe = regexp.MustCompile(`(?i)(?:^|[\s;"'])(?:host|server|data\s+source|address|addr|network\s+address|user\s*id|uid|user(?:name)?|database|dbname|hostaddr|initial\s+catalog|port)[ \t]*=`)
	kvSemicolonFieldRe   = regexp.MustCompile(`(?i);[ \t]*(?:host|server|data\s+source|address|addr|network\s+address|user\s*id|uid|user(?:name)?|database|dbname|hostaddr|initial\s+catalog|port|password|pwd|driver|encrypt|pooling|integrated\s+security|trusted_connection|trustservercertificate|sslmode|ssl\s+mode|timeout|connect(?:ion)?\s+timeout|application\s+name|search\s+path)[ \t]*=`)
	kvConnstrPwRe        = regexp.MustCompile(`(?i)(^|[\s;"'])((?:password|pwd)[ \t]*=[ \t]*)`)
	kvFormatSlotRe       = regexp.MustCompile(`^\{\s*(?:[A-Za-z0-9_][^;{}@$&#!]*)?\}$`)
)

func closesWrapper(line string, j int) bool {
	if j+1 >= len(line) {
		return true
	}
	return strings.IndexByte(" \t\r\n,;)]}>/.+&|", line[j+1]) >= 0
}

func kvValueEnd(line string, i int, semicolon bool) int {
	n := len(line)
	if i >= n {
		return i
	}
	c := line[i]
	if semicolon {
		if c == '{' {
			j := i + 1
			for j < n {
				if line[j] == '}' {
					if j+1 < n && line[j+1] == '}' {
						j += 2
						continue
					}
					return j + 1
				}
				j++
			}
			return n
		}
		if c == '"' || c == '\'' {
			j := i + 1
			for j < n {
				if line[j] == c {
					if j+1 < n && line[j+1] == c {
						j += 2
						continue
					}
					return j + 1
				}
				j++
			}
			return n
		}
		j := i
		for j < n && line[j] != ';' && line[j] != '\r' && line[j] != '\n' &&
			!((line[j] == '"' || line[j] == '\'') && closesWrapper(line, j)) {
			j++
		}
		for j > i && (line[j-1] == ' ' || line[j-1] == '\t') {
			j--
		}
		return j
	}
	// libpq conninfo: quoted or unquoted, backslash escapes any char.
	if c == '"' || c == '\'' {
		j := i + 1
		for j < n {
			if line[j] == '\\' {
				j += 2
				continue
			}
			if line[j] == c {
				return j + 1
			}
			j++
		}
		return n
	}
	j := i
	for j < n {
		if line[j] == '\\' {
			j += 2
			continue
		}
		if line[j] == ' ' || line[j] == '\t' || line[j] == '\r' || line[j] == '\n' ||
			((line[j] == '"' || line[j] == '\'') && closesWrapper(line, j)) {
			break
		}
		j++
	}
	if j > n {
		return n
	}
	return j
}

// RedactKVConnectionStrings masks Password=/pwd= values in ADO.NET/ODBC/JDBC and libpq
// connection strings gated by companion connection keys. Matches agent/redact_connstr.py.
func RedactKVConnectionStrings(text string, codeFile bool, maskFn func(string) string) string {
	if !kvConnstrGateRe.MatchString(text) {
		return text
	}
	lines := strings.Split(text, "\n")
	changed := false
	for li, line := range lines {
		if !kvConnstrGateRe.MatchString(line) || !kvConnstrCompanionRe.MatchString(line) {
			continue
		}
		semicolon := kvSemicolonFieldRe.MatchString(line)
		var out strings.Builder
		pos := 0
		scanned := 0
		for _, m := range kvConnstrPwRe.FindAllStringSubmatchIndex(line, -1) {
			keyStart := m[4]
			vstart := m[5]
			if keyStart < scanned {
				continue
			}
			vend := kvValueEnd(line, vstart, semicolon)
			value := line[vstart:vend]
			if value == "" {
				continue
			}
			eq := strings.LastIndexByte(line[keyStart:vstart], '=')
			if eq >= 0 && !semicolon && vstart > keyStart+eq+1 && (line[vstart-1] == ' ' || line[vstart-1] == '\t') {
				if eq == 0 || (line[keyStart+eq-1] != ' ' && line[keyStart+eq-1] != '\t') {
					continue
				}
			}
			scanned = vend
			bare := strings.Trim(value, `"'`)
			if codeFile && (strings.HasPrefix(bare, "{") || strings.HasPrefix(bare, "${")) && strings.HasSuffix(bare, "}") {
				if !semicolon || strings.HasPrefix(bare, "${") || kvFormatSlotRe.MatchString(bare) {
					continue
				}
			}
			out.WriteString(line[pos:vstart])
			if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
				out.WriteByte(value[0])
				out.WriteString(maskFn(bare))
				out.WriteByte(value[0])
			} else if semicolon && len(value) >= 2 && value[0] == '{' && value[len(value)-1] == '}' {
				out.WriteString("{" + maskFn(value[1:len(value)-1]) + "}")
			} else {
				out.WriteString(maskFn(value))
			}
			pos = vend
			changed = true
		}
		if pos > 0 {
			out.WriteString(line[pos:])
			lines[li] = out.String()
		}
	}
	if !changed {
		return text
	}
	return strings.Join(lines, "\n")
}

// --- 4. Force-boundary Basic auth pair & scheme-less network path userinfo ---

var (
	networkPathUserinfoRe = regexp.MustCompile(`(^|[\s"'=(` + "`" + `,\[]|)(//)([^/\s?#@:"]+):([^/\s?#@"]{8,})@`)
	basicPairAssignRe     = regexp.MustCompile(`(^|[^A-Za-z0-9_.\-])([A-Za-z][A-Za-z0-9_.\-]{0,63})=(["']?)([A-Za-z0-9._~\-]{2,}):([^\s'"/:@]+)(["']?)`)
	basicPairNameRe       = regexp.MustCompile(`(?i)auth|basic|cred|login|proxy|userpass|userinfo`)
	versionTagRe          = regexp.MustCompile(`^[vV]?\d+(\.\d+)+`)
	wordTagRe             = regexp.MustCompile(`^[a-z]+(?:[.\-][a-z]+)*$`)
	hashAlgoNames         = map[string]bool{
		"md5": true, "sha1": true, "sha224": true, "sha256": true, "sha384": true, "sha512": true,
		"sha3-224": true, "sha3-256": true, "sha3-384": true, "sha3-512": true,
		"blake2b": true, "blake2s": true, "ripemd160": true, "crc32": true, "crc32c": true,
	}
)

func isBasicPairPassword(pw string) bool {
	if len(pw) < 8 || versionTagRe.MatchString(pw) || wordTagRe.MatchString(pw) {
		return false
	}
	for _, r := range pw {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}

func redactForceBoundaryPatterns(text string, maskFn func(string) string) string {
	// Scheme-less network path userinfo: //user:pass@host (password >= 8 chars).
	if strings.Contains(text, "//") && strings.Contains(text, "@") {
		text = networkPathUserinfoRe.ReplaceAllStringFunc(text, func(m string) string {
			sm := networkPathUserinfoRe.FindStringSubmatch(m)
			if len(sm) < 5 {
				return m
			}
			return sm[1] + sm[2] + sm[3] + ":***@"
		})
	}
	// Basic auth pair assignments: NAME=user:pass (force-only).
	if strings.Contains(text, "=") && strings.Contains(text, ":") {
		text = basicPairAssignRe.ReplaceAllStringFunc(text, func(m string) string {
			sm := basicPairAssignRe.FindStringSubmatch(m)
			if len(sm) < 7 {
				return m
			}
			prefix, name, openQ, user, pass, closeQ := sm[1], sm[2], sm[3], sm[4], sm[5], sm[6]
			if openQ != closeQ {
				return m
			}
			if strings.HasPrefix(pass, "//") {
				return m
			}
			if hashAlgoNames[strings.ToLower(user)] {
				return m
			}
			if !basicPairNameRe.MatchString(name) {
				return m
			}
			if !isBasicPairPassword(pass) {
				return m
			}
			return prefix + name + "=" + openQ + user + ":" + maskFn(pass) + closeQ
		})
	}
	return text
}

// --- 5. Fail-closed remote egress & derived-text redaction surfaces ---

var bearerResidueRe = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9_])(Bearer\s+)(?:\[[^\]]+\]|[A-Za-z0-9._~+/-]{20,}=*)`)

// RedactForEgress scrubs text leaving the process for remote readers (chat platforms, A2A, telemetry).
// Runs Force=true + bearer residue sweep; fails closed to RedactionUnavailableSentinel on panic.
func RedactForEgress(text string, urls bool, keepPhoneNumbers bool) (out string) {
	defer func() {
		if r := recover(); r != nil {
			out = RedactionUnavailableSentinel
		}
	}()
	out = RedactText(text, RedactOptions{
		Force:        true,
		StrictURLs:   urls,
		RedactPhones: !keepPhoneNumbers,
	})
	if strings.Contains(strings.ToLower(out), "bearer") {
		out = bearerResidueRe.ReplaceAllString(out, "${1}Bearer [redacted]")
	}
	return out
}

// RedactForChatEgress scrubs outbound chat/assistant replies honoring phone redaction policy.
func RedactForChatEgress(text string, redactPhones bool) string {
	return RedactForEgress(text, false, !redactPhones)
}

// RedactDerivedText scrubs derived text (summaries, search metadata) with Force=true and StrictURLs=true.
func RedactDerivedText(text string) string {
	return RedactText(text, RedactOptions{
		Force:      true,
		StrictURLs: true,
	})
}

// --- 6. Log formatting & log-injection defense (RedactingFormatter) ---

var (
	logUnsafeCharsRe = regexp.MustCompile(`[\x00-\x1f\x7f\x85\x{2028}\x{2029}]`)
	excUnsafeCharsRe = regexp.MustCompile(`[\x00-\x09\x0b-\x1f\x7f\x85\x{2028}\x{2029}]`)
	logLineStampRe   = regexp.MustCompile(`(\d{4}-\d{2}-\d{2})[T ](\d{2}:\d{2}:\d{2})`)
)

// FormatLogRecord redacts secrets and prevents log-line injection / timestamp forgery.
// Mirrors upstream agent/redact.py:RedactingFormatter.format.
func FormatLogRecord(loggerName, message, traceback string) string {
	safeMsg := logUnsafeCharsRe.ReplaceAllString(RedactText(message, RedactOptions{}), " ")
	formatted := safeMsg
	if traceback != "" {
		formatted += "\n" + traceback
	}
	formatted = RedactText(formatted, RedactOptions{StrictURLs: true})
	if loggerName == "aiohttp.access" {
		formatted = strictQueryParamRe.ReplaceAllString(formatted, "${1}${2}=***")
	}
	formatted = excUnsafeCharsRe.ReplaceAllString(formatted, " ")
	lines := strings.Split(formatted, "\n")
	for i := 1; i < len(lines); i++ {
		lines[i] = logLineStampRe.ReplaceAllString(lines[i], "${1}_${2}")
	}
	return strings.Join(lines, "\n")
}

// --- 7. Structure-aware fail-closed JSON/dict redaction (agent/redact_structured.py) ---

// RedactStructured recursively redacts string leaves and map keys while preserving JSON
// structure. Runs up to 4 fixed-point passes per leaf, verifies settlement, falls back
// to hard-masking ('***'), and ultimately returns RedactionUnverifiedSentinel.
func RedactStructured(payload any) any {
	walked := walkStructured(payload, "", false, 0)
	if isStructuredSettled(walked) {
		return walked
	}
	masked := walkStructured(payload, "", true, 0)
	if isStructuredSettled(masked) {
		return masked
	}
	switch payload.(type) {
	case map[string]any:
		return map[string]any{"_redaction": RedactionUnverifiedSentinel}
	case []any:
		return []any{RedactionUnverifiedSentinel}
	default:
		return RedactionUnverifiedSentinel
	}
}

func walkStructured(val any, key string, hard bool, depth int) any {
	if depth >= RedactWalkMaxDepth {
		return "[redacted: nesting limit]"
	}
	switch v := val.(type) {
	case nil, bool, int, int64, float64:
		return v
	case string:
		if hard {
			return "***"
		}
		return redactStructuredLeaf(v, key)
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			safeKey := redactStructuredLeaf(k, "")
			out[safeKey] = walkStructured(item, safeKey, hard, depth+1)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = walkStructured(item, "", hard, depth+1)
		}
		return out
	default:
		if hard {
			return "***"
		}
		return redactStructuredLeaf(fmt.Sprint(v), key)
	}
}

func redactStructuredLeaf(val, key string) string {
	valJSON, err := json.Marshal(val)
	if err != nil {
		return "***"
	}
	prefix := ""
	if key != "" {
		keyJSON, err := json.Marshal(key)
		if err != nil {
			return "***"
		}
		prefix = string(keyJSON) + ": "
	}
	cur := prefix + string(valJSON)
	for range 4 {
		next := RedactText(cur, RedactOptions{Force: true})
		if next == cur {
			break
		}
		cur = next
	}
	if !strings.HasPrefix(cur, prefix) {
		return "***"
	}
	tail := cur[len(prefix):]
	var lifted string
	if err := json.Unmarshal([]byte(tail), &lifted); err != nil {
		return "***"
	}
	return lifted
}

func isStructuredSettled(payload any) bool {
	raw, err := json.Marshal(payload)
	if err != nil {
		return false
	}
	s := string(raw)
	return RedactText(s, RedactOptions{Force: true}) == s
}

// --- 8. Browser-exec typed text display masker (agent/redact_browser_input.py) ---

var (
	browserTypingCallRe     = regexp.MustCompile(`\b(?:fill_input|type_text|insertText|browser_type|fill)\s*\(`)
	browserValueAssignSglRe = regexp.MustCompile(`\.value\s*=\s*'((?:\\.|[^'\\])*)'`)
	browserValueAssignDblRe = regexp.MustCompile(`\.value\s*=\s*"((?:\\.|[^"\\])*)"`)
	browserValueAssignBtkRe = regexp.MustCompile("\\.value\\s*=\\s*`((?:\\\\.|[^`\\\\])*)`")
	browserPyAssignSglRe    = regexp.MustCompile(`(?m)^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=\s*'((?:\\.|[^'\\])*)'`)
	browserPyAssignDblRe    = regexp.MustCompile(`(?m)^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=\s*"((?:\\.|[^"\\])*)"`)
)

// MaskTypedBrowserText masks string literals and variable bindings passed to browser
// typing calls (fill_input, type_text, insertText, browser_type) and JS .value= assignments
// for display. The tool still executes the untouched snippet.
func MaskTypedBrowserText(code string) string {
	if code == "" {
		return code
	}
	varNames := map[string]bool{}
	type span struct {
		start, end int
		repl       string
	}
	var masks []span

	// 1. Mask JS .value = "..." / '...' / `...`
	for _, re := range []*regexp.Regexp{browserValueAssignSglRe, browserValueAssignDblRe, browserValueAssignBtkRe} {
		for _, m := range re.FindAllStringSubmatchIndex(code, -1) {
			if m[3] > m[2] {
				masks = append(masks, span{start: m[2], end: m[3], repl: "***"})
			}
		}
	}

	// 2. Scan typing call argument lists for string literals and identifier references.
	for _, m := range browserTypingCallRe.FindAllStringIndex(code, -1) {
		argStart := m[1]
		argEnd := findBalancedCallEnd(code, argStart)
		args := splitTopLevelCallArgs(code, argStart, argEnd)
		for idx, arg := range args {
			if idx == 0 && len(args) >= 2 && !strings.Contains(arg.text, "text=") && !strings.Contains(arg.text, "value=") {
				continue
			}
			for _, lit := range findStringLiteralSpans(code, arg.start, arg.end) {
				masks = append(masks, span{start: lit.start, end: lit.end, repl: lit.quote + "***" + lit.quote})
			}
			trimmed := strings.TrimSpace(arg.text)
			if eq := strings.IndexByte(trimmed, '='); eq > 0 {
				trimmed = strings.TrimSpace(trimmed[eq+1:])
			}
			if isSimpleIdent(trimmed) {
				varNames[trimmed] = true
			}
		}
	}

	// 3. Mask assignments to variables passed into typing calls.
	if len(varNames) > 0 {
		for _, re := range []*regexp.Regexp{browserPyAssignSglRe, browserPyAssignDblRe} {
			for _, m := range re.FindAllStringSubmatchIndex(code, -1) {
				name := code[m[2]:m[3]]
				if varNames[name] {
					masks = append(masks, span{start: m[4], end: m[5], repl: "***"})
				}
			}
		}
	}

	if len(masks) == 0 {
		return code
	}
	sort.Slice(masks, func(i, j int) bool {
		if masks[i].start != masks[j].start {
			return masks[i].start < masks[j].start
		}
		return masks[i].end > masks[j].end
	})
	var out strings.Builder
	pos := 0
	for _, sp := range masks {
		if sp.start < pos {
			continue
		}
		out.WriteString(code[pos:sp.start])
		out.WriteString(sp.repl)
		pos = sp.end
	}
	out.WriteString(code[pos:])
	return out.String()
}

type callArgSpan struct {
	start, end int
	text       string
}

func findBalancedCallEnd(code string, start int) int {
	depth := 1
	var quote byte
	for i := start; i < len(code); i++ {
		ch := code[i]
		if quote != 0 {
			if ch == '\\' && i+1 < len(code) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' || ch == '`' {
			quote = ch
			continue
		}
		if ch == '(' {
			depth++
		} else if ch == ')' {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return len(code)
}

func splitTopLevelCallArgs(code string, start, end int) []callArgSpan {
	var args []callArgSpan
	depth := 0
	var quote byte
	segStart := start
	for i := start; i < end; i++ {
		ch := code[i]
		if quote != 0 {
			if ch == '\\' && i+1 < end {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' || ch == '`' {
			quote = ch
			continue
		}
		switch ch {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				args = append(args, callArgSpan{start: segStart, end: i, text: code[segStart:i]})
				segStart = i + 1
			}
		}
	}
	if segStart < end {
		args = append(args, callArgSpan{start: segStart, end: end, text: code[segStart:end]})
	}
	return args
}

type litSpan struct {
	start, end int
	quote      string
}

func findStringLiteralSpans(code string, start, end int) []litSpan {
	var out []litSpan
	for i := start; i < end; i++ {
		ch := code[i]
		if ch != '\'' && ch != '"' && ch != '`' {
			continue
		}
		j := i + 1
		for j < end {
			if code[j] == '\\' && j+1 < end {
				j += 2
				continue
			}
			if code[j] == ch {
				out = append(out, litSpan{start: i, end: j + 1, quote: string(ch)})
				i = j
				break
			}
			j++
		}
	}
	return out
}

func isSimpleIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if i == 0 && !unicode.IsLetter(r) && r != '_' {
			return false
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			return false
		}
	}
	return true
}
