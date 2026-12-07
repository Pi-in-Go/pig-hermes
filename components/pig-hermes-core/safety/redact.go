// Package safety implements Hermes Agent's secret redaction engine and file safety guards.
// Mirrors upstream agent/redact.py, agent/redact_*.py, and agent/file_safety.py.
package safety

import (
	"encoding/base64"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"
)

// Redaction policy master toggle latched at package init from HERMES_REDACT_SECRETS (default ON).
var (
	redactEnabledDefault = initRedactEnabled()
	mu                   sync.RWMutex
	pluginPrefixPatterns = map[string][]*regexp.Regexp{}
	vaultExactValues     []string
	secretSourceValues   []string
)

const (
	maxVaultValuesPerProfile = 64
	minExternalSecretLen     = 8
)

func initRedactEnabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("HERMES_REDACT_SECRETS")))
	if v == "" {
		return true
	}
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

// RedactEnabled reports whether secret redaction is enabled (default true).
func RedactEnabled(override *bool) bool {
	if override != nil {
		return *override
	}
	return redactEnabledDefault
}

// MaskSecret masks a secret for display: strips control/C1/zero-width bytes;
// if len < floor returns placeholder ("***"), otherwise head + "..." + tail.
// Matches upstream agent/redact.py:mask_secret (default head=4, tail=4, floor=12).
func MaskSecret(value string, head, tail, floor int, placeholder string) string {
	cleaned := stripDisplayControls(value)
	if cleaned == "" {
		return ""
	}
	if len(cleaned) < floor {
		return placeholder
	}
	return cleaned[:head] + "..." + cleaned[len(cleaned)-tail:]
}

// MaskLogToken masks a token for logs/tool output (head=6, tail=4, floor=18).
func MaskLogToken(token string) string {
	if token == "" {
		return "***"
	}
	return MaskSecret(token, 6, 4, 18, "***")
}

// MaskNonReusable produces a non-reusable file-read credential sentinel
// (`«redacted:<prefix>…»` / `«redacted-secret»`) so agents never write truncated
// masks back into config files. Matches upstream _mask_token_nonreusable.
func MaskNonReusable(token string) string {
	cleaned := stripDisplayControls(token)
	if len(cleaned) < 10 {
		return "«redacted-secret»"
	}
	// Keep up to 4-char vendor prefix when present.
	prefix := cleaned[:4]
	return "«redacted:" + prefix + "…»"
}

func stripDisplayControls(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) ||
			(r >= 0x200B && r <= 0x200F) || (r >= 0x202A && r <= 0x202E) ||
			(r >= 0x2060 && r <= 0x2064) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// RegisterRedactionPatterns additively registers plugin credential-token regexes.
// Rejects patterns with top-level alternation, nested unbounded repeats, or <2 literal prefix chars.
// Matches upstream register_redaction_patterns().
func RegisterRedactionPatterns(source string, patterns []string) int {
	if source == "" {
		source = "plugin"
	}
	var accepted []*regexp.Regexp
	for _, pat := range patterns {
		if !validatePluginPattern(pat) {
			continue
		}
		re, err := regexp.Compile(pat)
		if err != nil {
			continue
		}
		accepted = append(accepted, re)
	}
	if len(accepted) == 0 {
		return 0
	}
	mu.Lock()
	pluginPrefixPatterns[source] = append(pluginPrefixPatterns[source], accepted...)
	mu.Unlock()
	return len(accepted)
}

func validatePluginPattern(pat string) bool {
	if len(extractLiteralPrefix(pat)) < 2 {
		return false
	}
	// Reject top-level alternation (outside parentheses/brackets).
	depth := 0
	inClass := false
	escaped := false
	for i := range len(pat) {
		ch := pat[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' {
			escaped = true
			continue
		}
		if inClass {
			if ch == ']' {
				inClass = false
			}
			continue
		}
		switch ch {
		case '[':
			inClass = true
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case '|':
			if depth == 0 {
				return false
			}
		}
	}
	// Reject obvious nested unbounded repeats like (a+)+ or (.*)*
	if nestedUnboundedRe.MatchString(pat) {
		return false
	}
	return true
}

var nestedUnboundedRe = regexp.MustCompile(`\([^)]*[*+][^)]*\)[*+]`)

func extractLiteralPrefix(pat string) string {
	for i := range len(pat) {
		switch pat[i] {
		case '[', '(', '\\', '.', '?', '*', '+', '|', '{', '^', '$':
			return pat[:i]
		}
	}
	return pat
}

// RegisterVaultValue registers an exact browser-vault secret for unconditional redaction (LRU-bounded to 64).
func RegisterVaultValue(val string) {
	if len(val) < 4 {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	for _, existing := range vaultExactValues {
		if existing == val {
			return
		}
	}
	vaultExactValues = append(vaultExactValues, val)
	if len(vaultExactValues) > maxVaultValuesPerProfile {
		vaultExactValues = vaultExactValues[len(vaultExactValues)-maxVaultValuesPerProfile:]
	}
}

// ClearVaultValues clears registered vault secret values.
func ClearVaultValues() {
	mu.Lock()
	vaultExactValues = nil
	mu.Unlock()
}

// PublishSecretSourceValues registers external secret-source values (Bitwarden/1Password/etc.)
// for unconditional redaction (min 8 chars).
func PublishSecretSourceValues(values []string) {
	mu.Lock()
	defer mu.Unlock()
	for _, v := range values {
		v = strings.TrimSpace(v)
		if len(v) < minExternalSecretLen {
			continue
		}
		found := false
		for _, ex := range secretSourceValues {
			if ex == v {
				found = true
				break
			}
		}
		if !found {
			secretSourceValues = append(secretSourceValues, v)
		}
	}
}

// 63 vendor-prefixed API key & token patterns from upstream agent/redact.py:_PREFIX_PATTERNS.
var vendorPrefixPatterns = []string{
	`sk-[A-Za-z0-9_-](?:\.?[A-Za-z0-9_-]){9,}`,
	`ctx7sk-[A-Za-z0-9_-]{10,}`,
	`ghp_[A-Za-z0-9]{10,}`,
	`github_pat_[A-Za-z0-9_]{10,}`,
	`gho_[A-Za-z0-9]{10,}`,
	`ghu_[A-Za-z0-9]{10,}`,
	`ghs_[A-Za-z0-9]{10,}`,
	`ghr_[A-Za-z0-9]{10,}`,
	`xapp-\d+-[A-Za-z0-9-]{10,}`,
	`xox[baprs]-[A-Za-z0-9-]{10,}`,
	`AIza[A-Za-z0-9_-]{30,}`,
	`GOCSPX-[A-Za-z0-9_-]{8,}`,
	`ya29\.(?:[a-z]\.)?[A-Za-z0-9_-]{20,}`,
	`AQ\.[A-Za-z0-9_-]{40,}`,
	`1//0[A-Za-z0-9_-]{20,}`,
	`pplx-[A-Za-z0-9]{10,}`,
	`fal_[A-Za-z0-9_-]{10,}`,
	`fc-[A-Za-z0-9]{10,}`,
	`bb_live_[A-Za-z0-9_-]{10,}`,
	`gAAAA[A-Za-z0-9_=-]{20,}`,
	`AKIA[A-Z0-9]{16}`,
	`sk_live_[A-Za-z0-9]{10,}`,
	`sk_test_[A-Za-z0-9]{10,}`,
	`rk_live_[A-Za-z0-9]{10,}`,
	`SG\.[A-Za-z0-9_-]{10,}(?:\.[A-Za-z0-9_-]{10,})?`,
	`hf_[A-Za-z0-9]{10,}`,
	`r8_[A-Za-z0-9]{10,}`,
	`npm_[A-Za-z0-9]{10,}`,
	`pypi-[A-Za-z0-9_-]{10,}`,
	`dop_v1_[A-Za-z0-9]{10,}`,
	`doo_v1_[A-Za-z0-9]{10,}`,
	`am_(?:org_)?[A-Za-z0-9]{20,}`,
	`sk_[A-Za-z0-9_]{10,}`,
	`tvly-(?:(?:dev|prod)-)?[A-Za-z0-9]{10,}`,
	`exa_[A-Za-z0-9]{10,}`,
	`gsk_[A-Za-z0-9]{10,}`,
	`syt_[A-Za-z0-9]{10,}`,
	`retaindb_[A-Za-z0-9]{10,}`,
	`hsk-[A-Za-z0-9]{10,}`,
	`mem0_[A-Za-z0-9]{10,}`,
	`brv_[A-Za-z0-9]{10,}`,
	`xai-[A-Za-z0-9]{30,}`,
	`ntn_[A-Za-z0-9]{10,}`,
	`fw-[A-Za-z0-9]{30,}`,
	`fw_[A-Za-z0-9]{30,}`,
	`fpk_[A-Za-z0-9]{30,}`,
	`glpat-[A-Za-z0-9_\-]{10,}`,
	`gloas-[A-Za-z0-9_\-]{10,}`,
	`gldt-[A-Za-z0-9_\-]{10,}`,
	`glrt-[A-Za-z0-9_.\-]{10,}`,
	`glrtr-[A-Za-z0-9_.\-]{10,}`,
	`glcbt-[A-Za-z0-9_\-]{10,}`,
	`glptt-[A-Za-z0-9_\-]{10,}`,
	`glft-[A-Za-z0-9_\-]{10,}`,
	`glimt-[A-Za-z0-9_\-]{10,}`,
	`glagent-[A-Za-z0-9_\-]{10,}`,
	`glsoat-[A-Za-z0-9_\-]{10,}`,
	`glffct-[A-Za-z0-9_\-]{10,}`,
	`glwt-[A-Za-z0-9_\-]{10,}`,
	`GR1348941[A-Za-z0-9_\-]{10,}`,
	`glsa_[A-Za-z0-9]{10,}(?:_[A-Fa-f0-9]{8})?`,
	`glc_eyJ[A-Za-z0-9+/]{29,}={0,3}`,
	`pk-lf-[A-Za-z0-9\-]{8,}`,
}

var (
	vendorPrefixRe     = regexp.MustCompile(`(?:` + strings.Join(vendorPrefixPatterns, "|") + `)`)
	vendorSubstrings   = buildPrefixSubstrings(vendorPrefixPatterns)
	zhipuKeyRe         = regexp.MustCompile(`\b[0-9a-f]{32}\.[A-Za-z0-9]{16,}\b`)
	discordBotRe       = regexp.MustCompile(`\b([MNO][A-Za-z0-9_-]{23,27}\.[A-Za-z0-9_-]{6}\.[A-Za-z0-9_-]{27,}|mfa\.[A-Za-z0-9_-]{84})\b`)
	telegramBotRe      = regexp.MustCompile(`(?:\b|[^\w])(bot)?(\d{8,}):([-A-Za-z0-9_]{30,})`)
	pemPrivateKeyRe    = regexp.MustCompile(`-----BEGIN[A-Z ]*PRIVATE KEY-----[\s\S]*?-----END[A-Z ]*PRIVATE KEY-----`)
	pgpPrivateKeyRe    = regexp.MustCompile(`-----BEGIN PGP PRIVATE KEY BLOCK-----[\s\S]*?-----END PGP PRIVATE KEY BLOCK-----`)
	b64PemRe           = regexp.MustCompile(`LS0tLS1CRUdJTi[A-Za-z0-9+/=]{60,}`)
	puttyPrivLinesRe   = regexp.MustCompile(`(?m)(Private-Lines:[ \t]*[0-9]+[ \t]*\r?\n)(?:[ \t]*[A-Za-z0-9+/=]{16,}[ \t]*\r?\n?)+`)
	ageSecretKeyRe     = regexp.MustCompile(`AGE-SECRET-KEY-1[0-9A-Z]{20,}`)
	jwtTokenRe         = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}(?:\.[A-Za-z0-9_=-]{4,}){0,2}\b`)
	dbConnstrRe        = regexp.MustCompile(`(?i)((?:postgres(?:ql)?|mysql|mongodb(?:\+srv)?|rediss?|amqps?)://[^:\s]*:)([^@\s]+)(@)`)
	urlBareTokenRe     = regexp.MustCompile(`(?i)((?:https?|wss?|git|ssh|ftp|ftps|sftp)://)([^\s:@/"]{8,})(@[^\s]+)`)
	webhookURLRe       = regexp.MustCompile(`(?i)(https?://hooks\.slack(?:-gov)?\.com\.?(?::\d+)?/(?:services|workflows|triggers)/[A-Z0-9]+/[A-Z0-9]+/(?:\d+/)?)([A-Za-z0-9]{8,})|(https?://(?:canary\.|ptb\.|www\.)?discord(?:app)?\.com\.?(?::\d+)?/api/(?:v\d+/)?webhooks/\d+/)([\w-]{8,})|(https?://[A-Za-z0-9.-]*\.?(?:webhook\.office\.com/webhookb2|outlook\.office\.com/webhook)/)([\w@/%+=-]{8,})`)
	webappLinkCredRe   = regexp.MustCompile(`(hermes-session=|/webapp/launch#[^\s#]*?ticket=)([A-Za-z0-9_-]{20,})`)
	authHeaderRe       = regexp.MustCompile(`(?i)((?:Proxy-)?Authorization\s*:\s*(?:Bearer|Basic|Token|ApiKey|Digest|AWS4-HMAC-SHA256)\s+)([^\s"'\r\n]+)`)
	secretHeaderRe     = regexp.MustCompile(`(?i)((?:X-Api-Key|X-Auth-Token|X-Access-Token|Api-Key|X-Secret-Key|Cookie|Set-Cookie)\s*:\s*)([^\r\n"']+)`)
	envAssignSecretRe  = regexp.MustCompile(`(?i)\b([A-Z0-9_]{0,50}(?:API_?KEY|TOKEN|SECRET|PASSWORD|PASSWD|CREDENTIAL|AUTH_TOKEN|ACCESS_KEY|PRIVATE_KEY)[A-Z0-9_]{0,50})(\s*=\s*)(['"]?)([^\s'"]+)(['"]?)`)
	jsonSecretFieldRe  = regexp.MustCompile(`(?i)("(?:api_?key|access_token|refresh_token|id_token|client_secret|password|passwd|secret|private_key|auth_token|session_token|token|bearer|credential)"\s*:\s*")([^"\\]{6,})(")`)
	cliSecretFlagRe    = regexp.MustCompile(`(?i)(--?(?:password|passwd|passphrase|token|api[-_]?key|apikey|client[-_]?secret|access[-_]?key|auth[-_]?token|session[-_]?token|secret|bearer|credential)s?)(\s*=|\s+)("[^"\n]{1,512}"|'[^'\n]{1,512}'|\S+)`)
	connstrKeyRe       = regexp.MustCompile(`(?i)((?:^|[;,?&'"\s])(?:AccountKey|SharedAccessKey|Password|Pwd)=)([^;\s'"&]+)`)
	e164PhoneRe        = regexp.MustCompile(`(?:^|[^0-9A-Za-z_.])(\+[1-9]\d{6,14})(?:$|[^A-Za-z0-9])`)
	strictQueryParamRe = regexp.MustCompile(`(?i)([?#&;])(access_token|refresh_token|id_token|token|api_key|apikey|client_secret|password|auth|jwt|session|secret|key|code|signature|x-amz-signature|x-goog-signature|sig|usertoken)=([^#&;\s"'<>]+)`)
	urlUserinfoRe      = regexp.MustCompile(`(?i)(https?|wss?|ftp)://([^/\s:@]+):([^/\s@]+)@`)
)

func buildPrefixSubstrings(pats []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range pats {
		lit := extractLiteralPrefix(p)
		if lit != "" && !seen[lit] {
			seen[lit] = true
			out = append(out, lit)
		}
	}
	return out
}

func hasKnownPrefix(text string) bool {
	for _, sub := range vendorSubstrings {
		if strings.Contains(text, sub) {
			return true
		}
	}
	return false
}

// RedactOptions controls surface-specific redaction behavior.
type RedactOptions struct {
	Force        bool // bypass redact_secrets=false toggle
	NonReusable  bool // use non-reusable file-read sentinels («redacted:...»)
	RedactPhones bool // mask E.164 phone numbers
	StrictURLs   bool // mask sensitive URL query params & userinfo (CDP/logs)
	CodeFile     bool // skip noisy generic env assignments in source code
	SecretFile   bool // enable credential-store line parsers (.netrc/.pgpass/.npmrc)
	Toggle       *bool
}

// RedactText redacts sensitive credentials from text according to opts.
// Vault and external secret-source exact values are always redacted unconditionally.
func RedactText(text string, opts RedactOptions) string {
	if text == "" {
		return ""
	}
	// Unconditional exact-value registries (vault & external secret sources).
	text = redactExactRegistries(text)

	if !opts.Force && !RedactEnabled(opts.Toggle) {
		return text
	}

	maskFn := MaskLogToken
	if opts.NonReusable {
		maskFn = MaskNonReusable
	}

	// 1. Private key blocks (PEM, PGP, base64-PEM, PuTTY .ppk, age)
	text = pemPrivateKeyRe.ReplaceAllString(text, "[REDACTED PRIVATE KEY]")
	text = pgpPrivateKeyRe.ReplaceAllString(text, "[REDACTED PRIVATE KEY]")
	text = ageSecretKeyRe.ReplaceAllString(text, "[REDACTED PRIVATE KEY]")
	text = puttyPrivLinesRe.ReplaceAllString(text, "${1}[REDACTED PRIVATE KEY]\n")
	if strings.Contains(text, "LS0tLS1CRUdJTi") {
		text = b64PemRe.ReplaceAllStringFunc(text, func(m string) string {
			if isBase64PEMKey(m) {
				return "[REDACTED PRIVATE KEY]"
			}
			return m
		})
	}

	// 2. Vendor-prefixed tokens (pre-screened) + plugin-registered patterns
	if hasKnownPrefix(text) {
		text = vendorPrefixRe.ReplaceAllStringFunc(text, maskFn)
	}
	mu.RLock()
	for _, list := range pluginPrefixPatterns {
		for _, re := range list {
			text = re.ReplaceAllStringFunc(text, maskFn)
		}
	}
	mu.RUnlock()
	// 2b. Control/CSI/zero-width-split prefix tokens (agent/redact_control_split.py).
	text = MaskControlSplitTokens(text, maskFn)

	// 3. Zhipu, Discord, Telegram, JWT
	text = zhipuKeyRe.ReplaceAllStringFunc(text, maskFn)
	text = discordBotRe.ReplaceAllStringFunc(text, maskFn)
	text = telegramBotRe.ReplaceAllStringFunc(text, func(m string) string {
		sm := telegramBotRe.FindStringSubmatch(m)
		if len(sm) < 4 {
			return m
		}
		prefix := m[:strings.Index(m, sm[2])]
		return prefix + sm[2] + ":***"
	})
	if strings.Contains(text, "eyJ") {
		text = jwtTokenRe.ReplaceAllStringFunc(text, maskFn)
	}

	// 4. URLs, DB DSNs, webhooks, webapp sign-in links
	text = dbConnstrRe.ReplaceAllString(text, "${1}***${3}")
	text = urlBareTokenRe.ReplaceAllString(text, "${1}***${3}")
	text = webhookURLRe.ReplaceAllStringFunc(text, func(m string) string {
		if idx := strings.LastIndex(m, "/"); idx > 0 {
			return m[:idx+1] + "***"
		}
		return "***"
	})
	text = webappLinkCredRe.ReplaceAllString(text, "${1}***")
	if opts.StrictURLs {
		text = strictQueryParamRe.ReplaceAllString(text, "${1}${2}=***")
		text = urlUserinfoRe.ReplaceAllString(text, "${1}://${2}:***@")
	}

	// 5. HTTP Authorization & secret headers
	text = authHeaderRe.ReplaceAllStringFunc(text, func(m string) string {
		sm := authHeaderRe.FindStringSubmatch(m)
		if len(sm) < 3 {
			return m
		}
		return sm[1] + maskFn(sm[2])
	})
	text = secretHeaderRe.ReplaceAllStringFunc(text, func(m string) string {
		sm := secretHeaderRe.FindStringSubmatch(m)
		if len(sm) < 3 {
			return m
		}
		return sm[1] + maskFn(strings.TrimSpace(sm[2]))
	})

	// 6. CLI flags, connection-string keys, JSON fields, env assignments
	text = cliSecretFlagRe.ReplaceAllStringFunc(text, func(m string) string {
		sm := cliSecretFlagRe.FindStringSubmatch(m)
		if len(sm) < 4 {
			return m
		}
		val := strings.Trim(sm[3], `"'`)
		if val == "" || strings.HasPrefix(val, "$") || strings.HasPrefix(val, "<") || strings.HasPrefix(val, "{") || isAllDigits(val) {
			return m
		}
		return sm[1] + sm[2] + maskFn(val)
	})
	text = connstrKeyRe.ReplaceAllStringFunc(text, func(m string) string {
		sm := connstrKeyRe.FindStringSubmatch(m)
		if len(sm) < 3 {
			return m
		}
		if opts.CodeFile && kvFormatSlotRe.MatchString(sm[2]) {
			return m
		}
		return sm[1] + maskFn(sm[2])
	})
	// 6b. Keyword/value connection strings (ADO.NET/ODBC/JDBC & libpq).
	text = RedactKVConnectionStrings(text, opts.CodeFile, maskFn)
	text = jsonSecretFieldRe.ReplaceAllStringFunc(text, func(m string) string {
		sm := jsonSecretFieldRe.FindStringSubmatch(m)
		if len(sm) < 4 {
			return m
		}
		if strings.HasPrefix(sm[2], "$") || strings.Contains(sm[2], "***") || strings.Contains(sm[2], "«redacted") {
			return m
		}
		return sm[1] + maskFn(sm[2]) + sm[3]
	})
	if !opts.CodeFile {
		text = envAssignSecretRe.ReplaceAllStringFunc(text, func(m string) string {
			sm := envAssignSecretRe.FindStringSubmatch(m)
			if len(sm) < 6 {
				return m
			}
			val := sm[4]
			if strings.HasPrefix(val, "$") || strings.Contains(val, "***") || strings.Contains(val, "«redacted") {
				return m
			}
			return sm[1] + sm[2] + sm[3] + maskFn(val) + sm[5]
		})
	}
	// 6c. Python dict repr secret fields (when not in source-preserving mode).
	if !opts.CodeFile {
		text = RedactPythonReprFields(text, maskFn)
	}
	// 6d. Force-boundary Basic auth pairs & scheme-less network path userinfo.
	if opts.Force {
		text = redactForceBoundaryPatterns(text, maskFn)
	}

	// 7. Credential store lines (.netrc / .pgpass / .npmrc)
	if opts.SecretFile {
		text = redactCredentialStoreLines(text, maskFn)
	}

	// 8. E.164 phone numbers (opt-out via security.redact_phone_numbers)
	if opts.RedactPhones {
		text = e164PhoneRe.ReplaceAllStringFunc(text, func(m string) string {
			sm := e164PhoneRe.FindStringSubmatch(m)
			if len(sm) < 2 {
				return m
			}
			phone := sm[1]
			masked := maskPhone(phone)
			return strings.Replace(m, phone, masked, 1)
		})
	}

	return text
}

// RedactTerminalOutput redacts terminal command output, enabling SecretFile mode when
// the command dumps env vars or reads credential files (.env, shell rc, .netrc, etc.).
func RedactTerminalOutput(command, output string, toggle *bool) string {
	low := strings.ToLower(command)
	secretFile := strings.Contains(low, ".env") || strings.Contains(low, ".netrc") ||
		strings.Contains(low, ".pgpass") || strings.Contains(low, ".npmrc") ||
		strings.Contains(low, "config.yaml") || strings.Contains(low, "printenv") ||
		strings.TrimSpace(low) == "env" || strings.HasPrefix(strings.TrimSpace(low), "env ")
	codeFile := !secretFile
	redacted := RedactText(output, RedactOptions{
		CodeFile:   codeFile,
		SecretFile: secretFile,
		Toggle:     toggle,
	})
	if codeFile && RedactEnabled(toggle) {
		redacted = RedactPythonDiagnosticReprLines(redacted, MaskLogToken)
	}
	return redacted
}

// RedactCodeOutput redacts execute_code stdout/stderr (CodeFile=true + env dump lines).
func RedactCodeOutput(output string, toggle *bool) string {
	return RedactText(output, RedactOptions{
		CodeFile: false,
		Toggle:   toggle,
	})
}

// RedactCDPURL redacts credentials and sensitive query params from CDP/browser URLs.
func RedactCDPURL(rawURL string) string {
	return RedactText(rawURL, RedactOptions{
		Force:      true,
		StrictURLs: true,
	})
}

// RedactFileRead redacts credentials from file read output using non-reusable sentinels.
func RedactFileRead(content string, secretFile bool, toggle *bool) string {
	return RedactText(content, RedactOptions{
		NonReusable: true,
		SecretFile:  secretFile,
		CodeFile:    !secretFile,
		Toggle:      toggle,
	})
}

func redactExactRegistries(text string) string {
	mu.RLock()
	vault := append([]string(nil), vaultExactValues...)
	ext := append([]string(nil), secretSourceValues...)
	mu.RUnlock()

	if len(vault) > 0 {
		sort.Slice(vault, func(i, j int) bool { return len(vault[i]) > len(vault[j]) })
		for _, v := range vault {
			if strings.Contains(text, v) {
				text = strings.ReplaceAll(text, v, "«redacted-vault-secret»")
			}
		}
	}
	if len(ext) > 0 {
		sort.Slice(ext, func(i, j int) bool { return len(ext[i]) > len(ext[j]) })
		for _, v := range ext {
			if strings.Contains(text, v) {
				text = strings.ReplaceAll(text, v, "«redacted:secret-source»")
			}
		}
	}
	return text
}

var (
	netrcPassRe  = regexp.MustCompile(`(?i)(\bpassword\s+)(\S+)`)
	pgpassLineRe = regexp.MustCompile(`^([^:#\s]+:[^:\s]+:[^:\s]+:[^:\s]+:)(\S+)$`)
	npmrcTokenRe = regexp.MustCompile(`(//[^\s:]+/:_authToken=)(\S+)`)
)

func redactCredentialStoreLines(text string, maskFn func(string) string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		line = netrcPassRe.ReplaceAllStringFunc(line, func(m string) string {
			sm := netrcPassRe.FindStringSubmatch(m)
			if len(sm) < 3 {
				return m
			}
			return sm[1] + maskFn(sm[2])
		})
		line = npmrcTokenRe.ReplaceAllStringFunc(line, func(m string) string {
			sm := npmrcTokenRe.FindStringSubmatch(m)
			if len(sm) < 3 {
				return m
			}
			return sm[1] + maskFn(sm[2])
		})
		if sm := pgpassLineRe.FindStringSubmatch(line); len(sm) == 3 {
			line = sm[1] + maskFn(sm[2])
		}
		lines[i] = line
	}
	return strings.Join(lines, "\n")
}

func isBase64PEMKey(blob string) bool {
	pad := (4 - len(blob)%4) % 4
	decoded, err := base64.StdEncoding.DecodeString(blob + strings.Repeat("=", pad))
	if err != nil {
		return false
	}
	head := string(decoded)
	if len(head) > 64 {
		head = head[:64]
	}
	return strings.HasPrefix(head, "-----BEGIN") && strings.Contains(head, "PRIVATE KEY")
}

func maskPhone(phone string) string {
	if len(phone) <= 6 {
		return "+****"
	}
	keep := 2
	if len(phone) >= 12 {
		keep = 4
	}
	return phone[:keep+1] + "****" + phone[len(phone)-keep:]
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}
