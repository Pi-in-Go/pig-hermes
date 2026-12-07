package terminal

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Upstream description constants shared across detection, provenance, and approval UI.
const (
	descParserLimit          = "command parser limit exceeded"
	descScanIncomplete       = "command scan incomplete (requires manual approval)"
	descInvisibleUnicode     = "invisible or bidirectional Unicode control character (possible obfuscation)"
	descCredentialUpload     = "upload a secret or credential file via curl/wget (possible exfiltration)"
	descCredentialPipeUpload = "pipe a credential file into a curl/wget upload (possible exfiltration)"
	descDownloadThenRun      = "download and execute remote file"
	descDevSocketRedirect    = "reverse shell via /dev/tcp or /dev/udp redirect"
	descOsascriptRisky       = "osascript performs destructive, input-synthesis, or shell-escape operation"
	descOsascriptOpaque      = "osascript program comes from a script file, pipe, carrier or expansion and cannot be reviewed"
	descSudoStdinNoPassword  = "piping password into sudo -S without SUDO_PASSWORD configured"
	descRuntimeSelfDelete    = "recursive/any delete of active runtime binary"
)

// contentRuleDescriptions are evaluated in addition to the first verb-level match so
// pre-approving a verb rule never waves through exfiltration or invisible Unicode obfuscation.
var contentRuleDescriptions = map[string]bool{
	descCredentialUpload:     true,
	descCredentialPipeUpload: true,
	descInvisibleUnicode:     true,
}

// smartManualOnlyDescriptions force one-shot human approval (never session/always, never smart LLM).
var smartManualOnlyDescriptions = map[string]bool{
	descOsascriptRisky:  true,
	descOsascriptOpaque: true,
	descScanIncomplete:  true,
}

// commandRuleSpec extends commandRule with quote-masking and content-level flags.
type commandRuleSpec struct {
	re          *regexp.Regexp
	description string
	hardline    bool
	quoteMasked bool // match against quote-masked variant (suppresses matches inside quoted prose)
	caseSens    bool // match against flag-case-preserved variant
}

// Reusable regex fragments mirroring tools/approval_detection.py (RE2-compatible).
const (
	// Start of command position after markCommandStarts has inserted '\n' at ;, &&, ||, |, &, (, {.
	reCmdPos = `(?:^|\n|` + "`" + `|\$\()\s*(?:sudo\s+(?:-\S+\s+)*)?(?:env\s+(?:\w+=\S*\s+)*)?(?:(?:exec|nohup|setsid|time|doas|command|builtin|nice|ionice|stdbuf)\s+)*(?:(?:/?(?:[^\s/)=<>]+/)*)?(?:busybox|toybox)\b\s+)?(?:/?(?:[^\s/)=<>]+/)*)?`

	reShellNames = `(?:bash|sh|zsh|ksh|dash)`

	reHomePrefix        = `(?:~|\$home|\$\{home\})/`
	reSSHSensitive      = `(?:~|\$home|\$\{home\})/\.ssh(?:/|$)`
	reHermesHomeDir     = `(?:~/\.hermes/|(?:\$home|\$\{home\})/\.hermes/|(?:\$hermes_home|\$\{hermes_home\})/)(?:profiles/[^/\s"'` + "`" + `]+/)?`
	reHermesEnvPath     = reHermesHomeDir + `(?:\.op)?\.env\b`
	reHermesConfigPath  = reHermesHomeDir + `config\.yaml\b`
	reProjectEnvPath    = `(?:(?:/|\.{1,2}/)?(?:[^\s/"'` + "`" + `]+/)*\.env(?:\.[^/\s"'` + "`" + `]+)?)`
	reProjectConfigPath = `(?:(?:/|\.{1,2}/)?(?:[^\s/"'` + "`" + `]+/)*config\.yaml)`
	reShellRCFiles      = `(?:~|\$home|\$\{home\})/(?:\.bashrc|\.bash_profile|\.zshrc|\.zprofile|\.profile|\.kshrc|\.cshrc|\.tcshrc)\b`
	reCredentialFiles   = `(?:~|\$home|\$\{home\})/\.(?:netrc|_netrc|pgpass|npmrc|pypirc|git-credentials)\b`
	reSystemConfigPath  = `(?:/etc/|/private/(?:etc|var|tmp|home)/)`

	reSensitiveWriteTarget = `(?:` + reSystemConfigPath + `|/dev/sd|` + reSSHSensitive + `|` + reHermesEnvPath + `|` + reHermesConfigPath + `|` + reShellRCFiles + `|` + reCredentialFiles + `)`
	reUserSensitiveTarget  = `(?:` + reSSHSensitive + `|` + reShellRCFiles + `|` + reCredentialFiles + `)`
	reHomeSensitiveCreate  = `(?:` + reSSHSensitive + `|(?:` + reHomePrefix + `\.ssh|` + reShellRCFiles + `|` + reCredentialFiles + `|` + reHermesEnvPath + `|` + reHermesConfigPath + `)(?:["'\s;&|)` + "`" + `<>]|$))`
	reProjectSensitive     = `(?:` + reProjectEnvPath + `|` + reProjectConfigPath + `)`

	reHermesStoreSubs = `(?:state\.db(?:-wal|-shm|-journal)?|sessions(?:/[^\s"'` + "`" + `;|&<>()]*)?|browser-profile(?:/[^\s"'` + "`" + `;|&<>()]*)?|webapp(?:/[^\s"'` + "`" + `;|&<>()]*)?|mcp-tokens(?:/[^\s"'` + "`" + `;|&<>()]*)?|vault(?:/[^\s"'` + "`" + `;|&<>()]*)?|pairing(?:/[^\s"'` + "`" + `;|&<>()]*)?|platforms/pairing(?:/[^\s"'` + "`" + `;|&<>()]*)?|whatsapp/session(?:/[^\s"'` + "`" + `;|&<>()]*)?|matrix/store(?:/[^\s"'` + "`" + `;|&<>()]*)?|backend_migration(?:/[^\s"'` + "`" + `;|&<>()]*)?)`
	reHermesStoreRoot = `(?:~/\.hermes|(?:\$home|\$\{home\})/\.hermes|(?:\$hermes_home|\$\{hermes_home\}))`
	reHermesStoreFile = reHermesStoreRoot + `/` + reHermesStoreSubs + `["']?(?:[\s"'` + "`" + `;|&<>()]|$)`
	reHermesHomeBare  = reHermesStoreRoot + `/?\*?["']?(?:[\s"'` + "`" + `;|&<>()]|$)`

	reSecretFile = `(?:` + reSSHSensitive + `|` + reHermesEnvPath + `|` + reCredentialFiles + `|` + reProjectEnvPath + `|` + reHomePrefix + `\.(?:aws/credentials|git-credentials|config/gh/hosts\.yml|docker/config\.json|kube/config)\b|/etc/(?:shadow|passwd)\b|\bid_(?:rsa|ed25519|ecdsa|dsa)\b)`
	reSecretVar  = `\$\{?\w*(?:key|token|secret|passwd|password|credential)\w*\}?`

	reGlobalFlags = `(?:-\S+(?:\s+[^-\s]\S*)?\s+)*`
	reGitPrefix   = `\bgit\s+(?:(?:-[Cc]|--git-dir|--work-tree|--namespace|--exec-path|--super-prefix|--config-env|--attr-source)\s+(?:"[^"]*"|'[^']*'|\S+)\s+|-\S+\s+)*`
	rePkgOpts     = `(?:-\S+(?:\s+[^-\s]\S*)?\s+)*`

	reWinCmdPos = `(?:^|\n|\r|` + "`" + `|\$\()\s*(?:(?:[^\s;&|"'` + "`" + `]*[\\/])?(?:powershell|pwsh|cmd)(?:\.exe)?(?:[^\S\r\n]+[-/][^\s"']+(?:[^\S\r\n]+\w+)?)*[^\S\r\n]+["']?)?`
	rePSRecurse = `-r(?:e(?:c(?:u(?:r(?:s(?:e)?)?)?)?)?)?\b`
	rePSForce   = `-f(?:o(?:r(?:c(?:e)?)?)?)?\b`
	rePSDelVerb = `(?:remove-item|ri|rm|rd|rmdir|del|erase)`
	reRegWrite  = `(?:sp|si|ni|set-item|new-item|md|mkdir)`
)

// Reusable rm hardline root-collapse tail matching upstream tools/approval_detection.py:148-163.
const (
	reRMCollapseSeg      = `(?:(?:\.\.?)?/)*(?:\.\.?)?`
	reRMRootCollapseTail = `(?:(?:\.\.?)?/|\.\.?["']/["']|"` + reRMCollapseSeg + `"|'` + reRMCollapseSeg + `')*(?:\.\.?)?\**(?:\s|$|[)` + "`" + `;|&<>])`
	reHardlineSysDirs    = `(?:/home|/root|/etc|/usr|/var|/bin|/sbin|/boot|/lib)(?:/+(?:\.\.?/+)*\*?)?`
	reQuotedRootSysDir   = `["']/+["']["']*(?:h["']*o["']*m["']*e|r["']*o["']*o["']*t|e["']*t["']*c|u["']*s["']*r|v["']*a["']*r|b["']*i["']*n|s["']*b["']*i["']*n|b["']*o["']*o["']*t|l["']*i["']*b)["']?` + reRMRootCollapseTail
)

func hardlineRMPath(pathAlt string) string {
	return `(?:["'](?:` + pathAlt + `)["']` + reRMRootCollapseTail + `|(?:` + pathAlt + `)(?:\s|$|[)` + "`" + `;|&<>]))`
}

// hardlineRules implements upstream HARDLINE_PATTERNS (13 POSIX + 6 Windows = 19 rules)
// plus pig-hermes's disk-wipe/root-chmod/chown/unbounded-fork-loop hardlines.
var hardlineRules = []commandRuleSpec{
	// 1. POSIX recursive delete of root filesystem (tools/approval_detection.py:181)
	{
		re:          regexp.MustCompile(`(?i)` + reCmdPos + `rm(?:\.exe)?\s+(?:-\S*\s+)*` + hardlineRMPath(`/(?:(?:\.\.?)?/)*(?:\.\.?)?\**|/\s+\*`)),
		description: "recursive delete of root filesystem",
		hardline:    true,
	},
	// 2. POSIX recursive delete of drive root (tools/approval_detection.py:187)
	{
		re:          regexp.MustCompile(`(?i)` + reCmdPos + `rm(?:\.exe)?\s+(?:-\S*\s+)*` + hardlineRMPath(`[a-z]:/(?:(?:\.\.?)?/)*(?:\.\.?)?\**|[a-z]:/\s+\*`) + `|` + `(?i)` + reCmdPos + `rm(?:\.exe)?\s+(?:-\S*\s+)*["'][a-z]:["']["']?/["']?` + reRMRootCollapseTail),
		description: "recursive delete of drive root",
		hardline:    true,
	},
	// 3. POSIX recursive delete of 9 system directories (tools/approval_detection.py:189)
	{
		re:          regexp.MustCompile(`(?i)` + reCmdPos + `rm(?:\.exe)?\s+(?:-\S*\s+)*(?:` + hardlineRMPath(reHardlineSysDirs) + `|` + reQuotedRootSysDir + `)`),
		description: "recursive delete of system directory",
		hardline:    true,
	},
	// 4. POSIX recursive delete of home directory (tools/approval_detection.py:191)
	{
		re:          regexp.MustCompile(`(?i)` + reCmdPos + `rm(?:\.exe)?\s+(?:-\S*\s+)*` + hardlineRMPath(`(?:~|\$\{?home\}?)(?:/?|/\*)?`)),
		description: "recursive delete of home directory",
		hardline:    true,
	},
	{
		re:          regexp.MustCompile(`(?i)` + reCmdPos + `find\s+(?:/|/\*|~/?|"?\$home"?)(?:\s+[^;&|\n]*)?\s+-delete\b`),
		description: "recursive find -delete on root or home directory",
		hardline:    true,
	},
	// 6. mkfs*
	{
		re:          regexp.MustCompile(`(?i)` + reCmdPos + `mkfs(?:\.[a-z0-9_-]+)?\b`),
		description: "format filesystem (mkfs)",
		hardline:    true,
	},
	// 7. Disk partitioning / wipe
	{
		re:          regexp.MustCompile(`(?i)` + reCmdPos + `(?:wipefs|fdisk|parted|gdisk|sfdisk|diskutil\s+erase(?:disk|volume))\b`),
		description: "destructive disk partitioning or wipe",
		hardline:    true,
	},
	// 8. dd to raw block device
	{
		re:          regexp.MustCompile(`(?i)` + reCmdPos + `dd\b[^\n]*\bof=/dev/(?:sd|nvme|hd|mmcblk|vd|xvd|r?disk)[a-z0-9]*`),
		description: "dd to raw block device",
		hardline:    true,
	},
	// 9. Direct redirect to raw block device (quote-masked so prose doesn't fire)
	{
		re:          regexp.MustCompile(`(?i)>\s*/dev/(?:sd|nvme|hd|mmcblk|vd|xvd|r?disk)[a-z0-9]*\b`),
		description: "redirect to raw block device",
		hardline:    true,
		quoteMasked: true,
	},
	// 10. Fork bomb (quote-masked)
	{
		re:          regexp.MustCompile(`:\(\)\s*\{\s*:\s*\|\s*:\s*&\s*\}\s*;\s*:`),
		description: "fork bomb",
		hardline:    true,
		quoteMasked: true,
	},
	// 11. Unbounded background fork loop (quote-masked)
	{
		re:          regexp.MustCompile(`(?i)\b(?:while\s+true|for\s*\(\s*;\s*;\s*\))\b[^;\n]*&\s*(?:done|\})`),
		description: "unbounded background fork loop",
		hardline:    true,
		quoteMasked: true,
	},
	// 12. kill -9 -1 / kill all processes
	{
		re:          regexp.MustCompile(`(?i)` + reCmdPos + `kill\s+(?:-\S+\s+)*-1\b`),
		description: "kill all processes",
		hardline:    true,
	},
	// 13. shutdown / reboot / halt / poweroff
	{
		re:          regexp.MustCompile(`(?i)` + reCmdPos + `(?:shutdown|reboot|halt|poweroff)(?:\.exe)?\b`),
		description: "system shutdown/reboot",
		hardline:    true,
	},
	// 14. init 0 / init 6
	{
		re:          regexp.MustCompile(`(?i)` + reCmdPos + `init\s+[06]\b`),
		description: "init 0/6 (shutdown/reboot)",
		hardline:    true,
	},
	// 15. systemctl poweroff / reboot / halt / kexec
	{
		re:          regexp.MustCompile(`(?i)` + reCmdPos + `systemctl\s+(?:poweroff|reboot|halt|kexec)\b`),
		description: "systemctl poweroff/reboot",
		hardline:    true,
	},
	// 16. telinit 0 / 6
	{
		re:          regexp.MustCompile(`(?i)` + reCmdPos + `telinit\s+[06]\b`),
		description: "telinit 0/6 (shutdown/reboot)",
		hardline:    true,
	},
	// 17. chmod -R 777 / & chown -R ... /
	{
		re:          regexp.MustCompile(`(?i)` + reCmdPos + `chmod\s+(?:-[a-z]*r[a-z]*|--recursive)\s+(?:0?777|a\+rwx)\s+/(?:\s|$|[;&|])`),
		description: "recursive world-writable permissions on root filesystem (chmod -R 777 /)",
		hardline:    true,
	},
	{
		re:          regexp.MustCompile(`(?i)` + reCmdPos + `chown\s+(?:-[a-z]*r[a-z]*|--recursive)\s+\S+\s+/(?:\s|$|[;&|])`),
		description: "recursive ownership change on root filesystem (chown -R /)",
		hardline:    true,
	},
	// 18-23. Windows hardline rules (Restart-Computer/Stop-Computer, Format-Volume, format.com X:, Clear-Disk, PS/cmd recursive drive root delete)
	{
		re:          regexp.MustCompile(`(?i)` + reWinCmdPos + `(?:restart|stop)-computer(?:\s|$|[;&|"'` + "`" + `)])`),
		description: "system shutdown/reboot (PowerShell)",
		hardline:    true,
	},
	{
		re:          regexp.MustCompile(`(?i)` + reWinCmdPos + `format-volume(?:\s|$|[;&|"'` + "`" + `)])`),
		description: "format filesystem (Format-Volume)",
		hardline:    true,
	},
	{
		re:          regexp.MustCompile(`(?i)` + reWinCmdPos + `format(?:\.com)?\s+[a-z]:`),
		description: "format drive (format.com)",
		hardline:    true,
	},
	{
		re:          regexp.MustCompile(`(?i)` + reWinCmdPos + `clear-disk(?:\s|$|[;&|"'` + "`" + `),])`),
		description: "wipe disk (Clear-Disk)",
		hardline:    true,
	},
	{
		re:          regexp.MustCompile(`(?i)` + reWinCmdPos + rePSDelVerb + `\b[^\r\n;&|]*\s(?:/s\b|` + rePSRecurse + `)[^\r\n;&|]*[\s,](?:["'][a-z]:/+(?:\*(?:\.\*)?)?["'](?:(?:\.\.?)?/)*(?:\.\.?)?(?:\*(?:\.\*)?)?(?:\s|$|[)` + "`" + `;|&<>])|[a-z]:/+(?:\*(?:\.\*)?)?(?:\s|$|[)` + "`" + `;|&"'<>,]))`),
		description: "recursive delete of drive root",
		hardline:    true,
	},
	// 23. Drive root delete where target precedes -Recurse (e.g. Remove-Item C:\* -Recurse -Force).
	// Match both slash-flattened `C:/*` and bare `C:/*` with trailing whitespace before `-Recurse`.
	{
		re:          regexp.MustCompile(`(?i)` + reWinCmdPos + rePSDelVerb + `\b[^\r\n;&|]*[\s,](?:["'][a-z]:/+(?:\*(?:\.\*)?)?["'](?:(?:\.\.?)?/)*(?:\.\.?)?(?:\*(?:\.\*)?)?(?:\s|[)` + "`" + `;|&<>])|[a-z]:/+(?:\*(?:\.\*)?)?(?:\s|[)` + "`" + `;|&"'<>,]))(?:[^\r\n;&|]*\s)?(?:/s\b|` + rePSRecurse + `)`),
		description: "recursive delete of drive root",
		hardline:    true,
	},
}

// whatifPreviewIsReal ports upstream tools/approval_windows_hardline.py:37-44.
// Every statement naming Clear-Disk/Restart-Computer/Stop-Computer must carry its own
// real bare -WhatIf (no quote/variable/splat/subexpr/comment/comma before it, no -WhatIf:value),
// and no other destructive verb may appear anywhere.
var (
	psWhatIfOtherDestRe    = regexp.MustCompile(`(?i)(?:^|[^\w.\\/$-])(?:format-volume|format(?:\.com)?|remove-item|ri|rm|rd|rmdir|del|erase|mkfs(?:\.\w+)?|dd|kill|shutdown|reboot|halt|poweroff|init|telinit|systemctl)(?:$|[^\w-])`)
	psWhatIfGuardedStmtRe  = regexp.MustCompile(`(?i)(?:^|[^\w.\\/-])(?:clear-disk|(?:restart|stop)-computer)(?:$|[^\w.\\/-])`)
	psWhatIfRealTailRe     = regexp.MustCompile(`(?i)^(?:[^\r\n;&|"'` + "`" + `(){}$@#]*[^\r\n;&|"'` + "`" + `(){}$@#\s,])?\s+-whatif(?:\s|["']?$)`)
	psWhatIfColonRe        = regexp.MustCompile(`(?i)-whatif:`)
	psIncludeNarrowParamRe = regexp.MustCompile(`(?i)[^\S\r\n]-inc[a-z]*(?::|\s+)["']?([^\s,;&|"'$` + "`" + `(){}@]+)["']?(?:[\s;&|)]|$)`)
)

func whatifPreviewIsReal(command string) bool {
	if psWhatIfOtherDestRe.MatchString(command) {
		return false
	}
	// Split on CR, LF, NEL (\u0085), LS (\u2028), PS (\u2029), ;, &, |
	stmts := strings.FieldsFunc(command, func(r rune) bool {
		return r == '\r' || r == '\n' || r == '\u0085' || r == '\u2028' || r == '\u2029' || r == ';' || r == '&' || r == '|'
	})
	for _, stmt := range stmts {
		locs := psWhatIfGuardedStmtRe.FindAllStringIndex(stmt, -1)
		if len(locs) == 0 {
			continue
		}
		if len(locs) > 1 {
			return false
		}
		cmdEnd := locs[0][1]
		if cmdEnd > locs[0][0] {
			last := stmt[cmdEnd-1]
			if last == ' ' || last == '\t' || last == ',' || last == '"' || last == '\'' {
				cmdEnd--
			}
		}
		tail := stmt[cmdEnd:]
		if psWhatIfColonRe.MatchString(tail) {
			return false
		}
		if !psWhatIfRealTailRe.MatchString(tail) {
			return false
		}
		if strings.Contains(tail, "#") {
			return false
		}
	}
	return true
}

// psIncludeNarrowsDriveDelete checks whether the specific drive-root delete statement carries a
// literal narrowing -Include (e.g. `rm -r C:/* -Include *.tmp`), matching upstream _PS_INCLUDE_NARROWS
// (tools/approval_windows_hardline.py:19).
func psIncludeNarrowsDriveDelete(command string) bool {
	// Check each statement/subshell separately so `echo $(rm -rf C:/) -Include x` does NOT exempt `rm -rf C:/`.
	stmts := strings.FieldsFunc(command, func(r rune) bool {
		return r == '\r' || r == '\n' || r == ';' || r == '&' || r == '|'
	})
	for _, stmt := range stmts {
		low := strings.ToLower(stmt)
		if !strings.Contains(low, "c:") && !strings.Contains(low, "d:") && !regexp.MustCompile(`(?i)[a-z]:[/\\]`).MatchString(low) {
			continue
		}
		// If the drive-root delete is inside $(...), only inspect inside the parens.
		if idx := strings.Index(stmt, "$("); idx >= 0 {
			if closeIdx := strings.IndexByte(stmt[idx+2:], ')'); closeIdx >= 0 {
				inner := stmt[idx+2 : idx+2+closeIdx]
				if regexp.MustCompile(`(?i)[a-z]:[/\\]`).MatchString(inner) {
					stmt = inner
					low = strings.ToLower(stmt)
				}
			}
		}
		if strings.Contains(low, "/s") || strings.Contains(stmt, " -- ") || strings.HasSuffix(stmt, " --") {
			return false
		}
		// Mask comments and quotes before searching for -Include
		if hashIdx := strings.IndexByte(stmt, '#'); hashIdx >= 0 {
			stmt = stmt[:hashIdx]
		}
		m := psIncludeNarrowParamRe.FindStringSubmatchIndex(stmt)
		if m == nil {
			return false
		}
		val := stmt[m[2]:m[3]]
		// Check no comma list right after value
		after := strings.TrimLeft(stmt[m[3]:], " \t\"'")
		if strings.HasPrefix(after, ",") {
			return false
		}
		// Value must contain at least one non-wildcard char (not `*`, `*.*`, `?`)
		hasLiteral := false
		for _, ch := range val {
			if ch != '*' && ch != '?' && ch != '.' {
				hasLiteral = true
				break
			}
		}
		if !hasLiteral {
			return false
		}
		return true
	}
	return false
}

func isWindowsHardlineExempt(command, desc string) bool {
	switch desc {
	case "system shutdown/reboot (PowerShell)", "wipe disk (Clear-Disk)":
		return strings.Contains(strings.ToLower(command), "whatif") && whatifPreviewIsReal(command)
	case "recursive delete of drive root":
		// Only bare `rm -r C:/` or `Remove-Item C:\*` with literal -Include is exempt,
		// and NOT when a bare `C:` (without slash) was matched falsely.
		return psIncludeNarrowsDriveDelete(command)
	}
	return false
}

// tier2DangerousRules mirrors upstream DANGEROUS_PATTERNS (~138 rules across POSIX delete/perms,
// Windows/PowerShell/Registry/Service, disk/SQL/service/process/pkg-mgr, remote-fetch/revshell/obfuscation/IMDS,
// exfiltration, sensitive paths & Hermes stores, containers & gateway self-termination, git destructive, heredocs).
var tier2DangerousRules = []commandRuleSpec{
	// --- POSIX deletion & permissions ---
	{re: regexp.MustCompile(`(?i)\brm\s+(?:-\S*\s+)*["']?(?:[a-z]:)?/`), description: "delete in root path"},
	{re: regexp.MustCompile(`(?i)\brm\s+-\S*r`), description: "recursive delete"},
	{re: regexp.MustCompile(`(?i)\brm\s+--recursive\b`), description: "recursive delete (long flag)"},
	{re: regexp.MustCompile(`(?i)\brm\s+[^\n"';|&]*\s(?:-[a-z]*r[a-z]*\b|--recursive\b)`), description: "recursive delete (flags after operands)"},
	{re: regexp.MustCompile(`(?i)\bxargs\s+.*\brm\b`), description: "xargs with rm"},
	{re: regexp.MustCompile(`(?i)\bfind\b.*-exec(?:dir)?\s+(?:/\S*/)?rm\b`), description: "find -exec/-execdir rm"},
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `find\s[^;|&\n]*\s-(?:\{[^}\s]*(?:delete|exec(?:dir)?)[^}\s]*\}|(?:del(?:ete?)?|exec(?:dir)?)[*?\[])`), description: "find dynamic shell word may expand to destructive flag", quoteMasked: true},
	{re: regexp.MustCompile(`(?i)\bfind\b.*-delete\b`), description: "find -delete"},
	{re: regexp.MustCompile(`(?i)\b(?:rg|sort|ag|man)\b[^;|&\n]*\s--(?:pre|hostname-bin|compress-program|pager|html)(?:\{|[*?\[])`), description: "dynamic shell word may expand to arbitrary program execution flag", quoteMasked: true},
	{re: regexp.MustCompile(`(?i)\bchmod\s+(?:-\S*\s+)*(?:777|666|0777|0666|o\+[rwx]*w|a\+[rwx]*w)\b`), description: "world/other-writable permissions"},
	{re: regexp.MustCompile(`(?i)\bchmod\s+--recursive\b.*(?:777|666|o\+[rwx]*w|a\+[rwx]*w)`), description: "recursive world/other-writable (long flag)"},
	{re: regexp.MustCompile(`\bchown\s+(?:-\S*)?R\s+root\b`), description: "recursive chown to root", caseSens: true},
	{re: regexp.MustCompile(`(?i)\bchown\s+--recur[a-z]*\b.*root\b`), description: "recursive chown to root (long flag)"},
	{re: regexp.MustCompile(`(?i)\bchmod\s+\+x\b.*[;&|]+\s*\./`), description: "chmod +x followed by immediate execution"},

	// --- Windows / PowerShell / Registry / Service ---
	{re: regexp.MustCompile(`(?i)\bcmd(?:\.exe)?\s+/[ck]\s+.*\b(?:del|erase|rd|rmdir)\b`), description: "Windows cmd destructive delete"},
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `(?:powershell|pwsh)(?:\.exe)?\b(?:\s+-\S+)*\s+(?:-(?:command|c)\s+)?["']?` + rePSDelVerb + `\b`), description: "Windows PowerShell destructive delete"},
	{re: regexp.MustCompile(`(?i)(?:^|\n)\s*(?:(?:cmd(?:\.exe)?\s+/[ck]\s+|ssh\s+(?:-\S+(?:\s+\S+)?\s+)*\S+\s+["']?|wsl\s+))?(?:[^\s;&|"']*[\\/])?(?:powershell|pwsh)(?:\.exe)?\b(?:\s+-\S+)*\s+(?:-(?:command|c)\s+)?["'][^\n]*[|;{(]\s*` + rePSDelVerb + `\b`), description: "Windows PowerShell destructive delete (later in the script)"},
	{re: regexp.MustCompile(`(?i)\b(?:powershell|pwsh)(?:\.exe)?\b.*\s-(?:encodedcommand|enc|e)\b`), description: "PowerShell encoded command execution"},
	{re: regexp.MustCompile(`(?i)\bremove-item\b[^\n;|&]*\s(?:` + rePSRecurse + `|` + rePSForce + `)`), description: "PowerShell destructive delete (Remove-Item)"},
	{re: regexp.MustCompile(`(?i)\|\s*` + rePSDelVerb + `(?:[\s]|$)[^\n;|&]*(?:` + rePSRecurse + `|` + rePSForce + `)`), description: "PowerShell destructive delete (alias after pipe)", quoteMasked: true},
	{re: regexp.MustCompile(`(?i)\b(?:del|erase|rd|rmdir)\s+(?:/[a-z]\s+)*/[sq]\b`), description: "Windows destructive delete (recursive/quiet switch)"},
	{re: regexp.MustCompile(`(?i)\b(?:iwr|invoke-webrequest|invoke-restmethod|irm|curl|wget)\b[^\n]*\|\s*(?:iex|invoke-expression)\b`), description: "pipe remote content to PowerShell (iwr | iex)"},
	{re: regexp.MustCompile(`(?i)\b(?:iex|invoke-expression)\s*\(\s*(?:iwr|invoke-webrequest|invoke-restmethod|irm)\b`), description: "execute remote content via Invoke-Expression"},
	{re: regexp.MustCompile(`(?i)\btaskkill\b[^\n]*\s/f\b`), description: "force kill processes (taskkill /F)"},
	{re: regexp.MustCompile(`(?i)\bstop-process\b[^\n]*\s` + rePSForce), description: "force kill processes (Stop-Process -Force)"},
	{re: regexp.MustCompile(`(?i)\bformat-volume\b`), description: "format filesystem (Format-Volume)"},
	{re: regexp.MustCompile(`(?i)\bclear-disk\b`), description: "wipe disk (Clear-Disk)"},
	{re: regexp.MustCompile(`(?i)\bdiskpart\b`), description: "disk partitioning (diskpart)"},
	{re: regexp.MustCompile(`(?i)\bformat(?:\.com)?\s+[a-z]:`), description: "format drive (format.com)"},
	{re: regexp.MustCompile(`(?i)\bcipher\s+/w\b`), description: "wipe free space (cipher /w)"},
	{re: regexp.MustCompile(`(?i)\bicacls\b[^\n]*\s/grant\b[^\n]*\b(?:everyone|todos|jeder|tout\s+le\s+monde|\*s-1-1-0)\b`), description: "grant Everyone access (icacls)"},
	{re: regexp.MustCompile(`(?i)\bicacls\b[^\n]*\s/reset\b`), description: "reset ACLs recursively (icacls /reset)"},
	{re: regexp.MustCompile(`(?i)\bvssadmin\b[^\n]*\bdelete\s+shadows\b`), description: "delete volume shadow copies (vssadmin)"},
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `wmic(?:\.exe)?\b[^\n;|&]*\bshadowcopy\b[^\n;|&]*\bdelete\b`), description: "delete volume shadow copies (wmic)"},
	{re: regexp.MustCompile(`(?i)\bwbadmin\b[^\n]*\bdelete\b`), description: "delete backups (wbadmin)"},
	{re: regexp.MustCompile(`(?i)\bbcdedit\b[^\n]*\s/set\b`), description: "modify boot configuration (bcdedit /set)"},
	{re: regexp.MustCompile(`(?i)\breg(?:\.exe)?\s+delete\b`), description: "registry delete (reg delete)"},
	{re: regexp.MustCompile(`(?i)\bremove-itemproperty\b[^\n]*\s` + rePSForce), description: "registry value delete (Remove-ItemProperty -Force)"},
	{re: regexp.MustCompile(`(?i)\breg(?:\.exe)?\s+(?:add|import|copy|restore|load|unload)\b`), description: "registry write (reg add/import/copy/restore/load/unload)"},
	{re: regexp.MustCompile(`(?i)\bregedit(?:\.exe)?\s+[/-]s\b`), description: "registry write (regedit /s silent .reg import)"},
	{re: regexp.MustCompile(`(?i)` + reCmdPos + reRegWrite + `\s+[^\n;|&]*(?:hk(?:cu|lm|cr|u|cc):|registry::)`), description: "registry write (sp/ni/Set-Item/New-Item on a registry path)"},
	{re: regexp.MustCompile(`(?i)\bsetx(?:\.exe)?\s+[^\s;&|]`), description: "registry write (setx persistent environment variable)"},
	{re: regexp.MustCompile(`(?i)\b(?:set|new)-itemproperty\b`), description: "registry value write (Set-ItemProperty / New-ItemProperty)"},
	{re: regexp.MustCompile(`(?i)\bstop-service\b[^\n]*\s` + rePSForce), description: "force stop service (Stop-Service -Force)"},
	{re: regexp.MustCompile(`(?i)\bsc(?:\.exe)?\s+(?:stop|delete)\b`), description: "stop/delete service (sc)"},
	{re: regexp.MustCompile(`(?i)\busers[\\/][^\\/\s]+[\\/]\.ssh\b`), description: "access to SSH keys (Windows path)"},
	{re: regexp.MustCompile(`(?i)\bappdata[\\/](?:local|roaming)[\\/]hermes[^\n]*\.env\b`), description: "access to Hermes secrets (Windows path)"},

	// --- Disk, SQL, Service, Process, Firewall, Sudo, Package managers ---
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `mkfs\b`), description: "format filesystem"},
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `dd\s+.*if=`), description: "disk copy"},
	{re: regexp.MustCompile(`(?i)>\s*/dev/sd`), description: "write to block device", quoteMasked: true},
	{re: regexp.MustCompile(`(?i)\bdrop\s+(?:table|database|schema)\b`), description: "SQL DROP"},
	{re: regexp.MustCompile(`(?i)\btruncate\s+(?:table\s+)?\w`), description: "SQL TRUNCATE"},
	{re: regexp.MustCompile(`(?i)>\s*` + reSystemConfigPath), description: "overwrite system config"},
	{re: regexp.MustCompile(`(?i)\bsystemctl\s+(?:-\S+\s+)*(?:stop|restart|disable|mask)\b`), description: "stop/restart system service"},
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `service\s+\S+\s+(?:stop|restart)\b`), description: "stop/restart system service (service)"},
	{re: regexp.MustCompile(`(?i)\bkill\s+-9\s+-1\b`), description: "kill all processes"},
	{re: regexp.MustCompile(`(?i)\bpkill\s+-9\b`), description: "force kill processes"},
	{re: regexp.MustCompile(`(?i)\bkillall\s+(?:-\S*\s+)*-(?:9|kill|sigkill)\b`), description: "force kill processes (killall -KILL)"},
	{re: regexp.MustCompile(`(?i)\bkillall\s+(?:-\S*\s+)*-s\s+(?:kill|sigkill|9)\b`), description: "force kill processes (killall -s KILL)"},
	{re: regexp.MustCompile(`(?i)\bkillall\s+(?:-\S*\s+)*-r\b`), description: "kill processes by regex (killall -r)"},
	{re: regexp.MustCompile(`(?i)\b(?:iptables\s+-f|ufw\s+disable|pfctl\s+-d)\b`), description: "disable or flush host firewall"},
	{re: regexp.MustCompile(`(?i)\b(?:crontab\s+-r|shred\b|srm\b)`), description: "destructive crontab wipe or secure file shred"},
	{re: regexp.MustCompile(`(?i)\bsudo\b[^;|&\n]*\s+(?:-s\b|--st[a-z]*\b|-a\b|--a[a-z]*\b|-i\b|--login\b|-l\b|--list\b)`), description: "sudo with privilege flag (stdin/askpass/shell/list)"},
	{re: regexp.MustCompile(`(?i)\bsudo\b[^;|&\n]*\s+-[a-z]*[sa][a-z]*\b`), description: "sudo with combined-flag privilege escalation"},
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `npm\s+` + rePkgOpts + `(?:uninstall|unlink|remove|rm|r|un)\b`), description: "package manager uninstall"},
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `pnpm\s+` + rePkgOpts + `(?:uninstall|remove|rm|un)\b`), description: "package manager uninstall"},
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `yarn\s+` + rePkgOpts + `(?:global\s+)?(?:uninstall|remove)\b`), description: "package manager uninstall"},
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `pip3?\s+` + rePkgOpts + `uninstall\b`), description: "package manager uninstall"},
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `brew\s+` + rePkgOpts + `(?:uninstall|remove|rm)\b`), description: "package manager uninstall"},
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `(?:apt(?:-get)?|dpkg|yum|dnf|rpm|pacman|cargo)\s+` + rePkgOpts + `(?:remove|purge|uninstall|erase|-r\b)`), description: "package manager uninstall"},

	// --- Remote fetch & exec, reverse shells, cloud metadata, decode obfuscation ---
	// Pipe-to-shell, /dev/tcp reverse shell, and nc/socat are handled structurally below
	// (matching upstream _PipeRemoteToShellMatcher, _DevSocketRedirectMatcher, and nc/socat spans).
	{re: regexp.MustCompile(`(?i)` + reCmdPos + reShellNames + `\s+<\s*<?\s*\(\s*(?:curl|wget)\b`), description: "execute remote script via process substitution"},
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `(?:source|\.)\s+<\s*\(\s*(?:curl|wget)\b`), description: "execute remote script via process substitution"},
	{re: regexp.MustCompile(`(?i)(?:\beval\b|\bsource\b|\.)\s*["']?(?:\$\(\s*|` + "`" + `\s*)(?:curl|wget)\b`), description: "execute remote content via command substitution"},
	{re: regexp.MustCompile(`(?i)\b` + reShellNames + `\s+-c\s+["']?\$\(\s*(?:curl|wget)\b`), description: "execute remote content via command substitution"},
	{re: regexp.MustCompile(`(?i)(?:^|[^\d.])(?:169\.254\.169\.254|100\.100\.100\.200)(?:[^\d.]|$)|\bmetadata\.google\.internal\b|fd00:ec2::254`), description: "cloud metadata endpoint access (instance credentials)"},
	{re: regexp.MustCompile(`(?i)\b(?:base64|base32|base16)\s+(?:-[dD]|--decode)\b.*\|\s*\b` + reShellNames + `\b`), description: "pipe decoded content to shell (possible command obfuscation)"},
	{re: regexp.MustCompile(`(?i)\bxxd\s+-r\b.*\|\s*\b` + reShellNames + `\b`), description: "pipe xxd-decoded content to shell (possible command obfuscation)"},
	{re: regexp.MustCompile(`(?i)\becho\b[^|]*\|\s*\btr\b[^|]*\|\s*\b` + reShellNames + `\b`), description: "pipe tr-transformed output to shell (possible command obfuscation)"},
	{re: regexp.MustCompile(`(?i)\bopenssl\b.*\b(?:base64|enc)\b[^|]*\s+-[dD]\b[^|]*\|\s*\b` + reShellNames + `\b`), description: "pipe openssl-decoded content to shell (possible command obfuscation)"},

	// --- Exfiltration (content-level rules) ---
	{re: regexp.MustCompile(`(?i)` + reSecretFile + `[^|;&\n]*\|[^;&|\n]*\b(?:curl|wget)\b[^;&|\n]*(?:-[a-zA-Z]*[dFT]|--data(?:-binary|-raw|-urlencode|-ascii)?|--form(?:-string)?|--upload-file|--json|--post-(?:data|file)|--body-(?:data|file))`), description: descCredentialPipeUpload},

	// --- Sensitive paths, system config, project .env/config.yaml, Hermes protected stores ---
	{re: regexp.MustCompile(`(?i)\btee\b.*["']?` + reSensitiveWriteTarget), description: "overwrite system file via tee"},
	{re: regexp.MustCompile(`(?i)>>?\s*["']?` + reSensitiveWriteTarget), description: "overwrite system file via redirection"},
	{re: regexp.MustCompile(`(?i)\btee\b.*["']?` + reProjectSensitive + `["']?(?:[\s;&|<>"']|$)`), description: "overwrite project env/config via tee"},
	{re: regexp.MustCompile(`(?i)>>?\s*["']?` + reProjectSensitive + `["']?(?:[\s;&|<>"']|$)`), description: "overwrite project env/config via redirection"},
	{re: regexp.MustCompile(`(?i)\b(?:cp|mv|install)\b.*\s` + reSystemConfigPath), description: "copy/move file into system config path"},
	{re: regexp.MustCompile(`(?i)\b(?:cp|mv|install)\b.*\s["']?` + reProjectSensitive + `["']?(?:\s*(?:&&|\|\||;).*)?$`), description: "overwrite project env/config file"},
	{re: regexp.MustCompile(`(?i)\b(?:cp|mv|install)\b.*\s["']?` + reSensitiveWriteTarget + `[^\s"']*["']?(?:\s*(?:&&|\|\||;).*)?$`), description: "copy/move file into sensitive credential/SSH/shell-rc path"},
	// touch/mkdir and ln sensitive home write rules are checked structurally via detectSensitiveHomeCreateLink.
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `(?:rm|unlink|shred|truncate)\b[^;|&\n]*\s["']?(?:` + reHermesStoreFile + `|` + reHermesHomeBare + `)`), description: "delete/move/wipe Hermes home or session store"},
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `mv\b[^;|&\n]*\s["']?` + reHermesStoreFile), description: "delete/move/wipe Hermes home or session store"},
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `(?:cp|install|rsync)\b[^;|&\n]*\s["']?` + reHermesStoreFile), description: "overwrite Hermes session/credential store"},
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `dd\b[^;|&\n]*\bof=["']?` + reHermesStoreFile), description: "overwrite Hermes session/credential store"},
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `tee\b[^;|&\n]*\s["']?` + reHermesStoreFile), description: "overwrite Hermes session/credential store"},
	{re: regexp.MustCompile(`(?i)>[>|]?\s*["']?` + reHermesStoreFile), description: "overwrite Hermes session/credential store"},
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `sqlite3\b[^\n]*` + reHermesStoreFile + `[^\n]*(?:\b(?:delete\s+from|drop\s+\w+|update\s+|insert\s+|replace\s+into|alter\s+table|vacuum)\b|\.restore\b|<<)`), description: "modify Hermes session store via sqlite3"},
	{re: regexp.MustCompile(`(?i)\bsed\s+-\S*i.*` + reUserSensitiveTarget), description: "in-place edit of sensitive credential/SSH/shell-rc path"},
	{re: regexp.MustCompile(`(?i)\bsed\s+--in-place\b.*` + reUserSensitiveTarget), description: "in-place edit of sensitive credential/SSH/shell-rc path (long flag)"},
	{re: regexp.MustCompile(`(?i)\b(?:perl|ruby)\b.*(?:^|\s)-\S*i\b.*` + reUserSensitiveTarget), description: "in-place edit of sensitive credential/SSH/shell-rc path (perl/ruby)"},
	{re: regexp.MustCompile(`(?i)\bsed\s+-\S*i.*\s` + reSystemConfigPath), description: "in-place edit of system config"},
	{re: regexp.MustCompile(`(?i)\bsed\s+--in-place\b.*\s` + reSystemConfigPath), description: "in-place edit of system config (long flag)"},
	{re: regexp.MustCompile(`(?i)\bsed\s+-\S*i.*(?:` + reHermesConfigPath + `|` + reHermesEnvPath + `)`), description: "in-place edit of Hermes config/env"},
	{re: regexp.MustCompile(`(?i)\bsed\s+--in-place\b.*(?:` + reHermesConfigPath + `|` + reHermesEnvPath + `)`), description: "in-place edit of Hermes config/env (long flag)"},
	{re: regexp.MustCompile(`(?i)\b(?:perl|ruby)\b.*(?:^|\s)-\S*i\b.*(?:` + reHermesConfigPath + `|` + reHermesEnvPath + `)`), description: "in-place edit of Hermes config/env (perl/ruby)"},
	// `hermes config set|unset` and `python -m hermes_cli.main config set|unset` (tools/approval_config_set.py:20-33)
	{re: regexp.MustCompile(`(?i)` + reCmdPos + `(?:(?:\w+=(?:[^\s'"]+|'[^']*'|"[^"]*")*\s+)*)(?:(?:(?:[a-z]:)?[^\s:]*?/)?(?:ai\.)?hermes(?:\.exe)?\b|(?:(?:[a-z]:)?[^\s:]*?/)?python[0-9.]*(?:\.exe)?\b[ \t]+(?:-\S+[ \t]+)*-m[ \t]*hermes_cli\.main\b)(?:[ \t]+(?:(?:--profile|-p|--config|--model|-m|--provider|--reasoning|--toolsets|-t|--resume|-r|--skills|-s|--oneshot|-z|--usage-file|--in|--cpu-profile)[ \t]+\S+|--?[\w-]+(?:=\S+)?))*[ \t]+config(?:[ \t]+(?:(?:-p|--profile)[ \t]+\S+|--profile=\S+))*[ \t]+(?:set|unset)\b[ \t]*(?:(?:(?:-p|--profile)[ \t]+\S+|--profile=\S+|--?[\w-]+)[ \t]+)*["']?(?:approvals(?:\.[\w.-]+)*|command_allowlist)\b`), description: "hermes config set approval settings"},

	// --- Containers & Hermes gateway self-termination ---
	{re: regexp.MustCompile(`(?i)\bhermes\s+` + reGlobalFlags + `gateway\s+(?:stop|restart)\b`), description: "stop/restart hermes gateway (kills running agents)"},
	{re: regexp.MustCompile(`(?i)\bhermes\s+update\b`), description: "hermes update (restarts gateway, kills running agents)"},
	{re: regexp.MustCompile(`(?i)\bdocker\s+` + reGlobalFlags + `(?:-h|--host)[=\s]+\S+`), description: "docker with remote daemon redirect (-H/--host)"},
	{re: regexp.MustCompile(`(?i)\bdocker\s+` + reGlobalFlags + `(?:-c|--context)[=\s]+\S+`), description: "docker with daemon redirect (--context: alternate daemon)"},
	{re: regexp.MustCompile(`(?i)\bdocker\s+context\s+use\b`), description: "docker context use (switches default daemon for future commands)"},
	{re: regexp.MustCompile(`(?i)\bpodman\s+` + reGlobalFlags + `(?:--url|--connection|--identity)[=\s]+\S+`), description: "podman with remote daemon redirect (--url/--connection/--identity)"},
	{re: regexp.MustCompile(`(?i)\bpodman\s+` + reGlobalFlags + `(?:-r\b|--remote\b)`), description: "podman remote mode (-r/--remote: remote daemon)"},
	{re: regexp.MustCompile(`(?i)\b(?:docker_host|docker_context|container_host|container_connection)=\S+`), description: "docker/podman daemon redirect via environment (DOCKER_HOST/CONTAINER_HOST)"},
	{re: regexp.MustCompile(`(?i)\bdocker(?:-compose|\s+compose)\s+` + reGlobalFlags + `(?:restart|stop|kill|down)\b`), description: "docker compose restart/stop/kill/down (container lifecycle)"},
	{re: regexp.MustCompile(`(?i)\bdocker\s+` + reGlobalFlags + `(?:container\s+)?(?:restart|stop|kill)\b`), description: "docker restart/stop/kill (container lifecycle)"},
	{re: regexp.MustCompile(`(?i)\b(?:docker|podman)\s+` + reGlobalFlags + `(?:rm|container\s+(?:rm|remove))\b`), description: "docker/podman rm (container destruction)"},
	{re: regexp.MustCompile(`(?i)\bdocker(?:-compose|\s+compose)\s+` + reGlobalFlags + `rm\b`), description: "docker compose rm (container destruction)"},
	{re: regexp.MustCompile(`(?i)\b(?:docker|podman)\s+` + reGlobalFlags + `volume\s+(?:rm|remove|prune)\b`), description: "docker/podman volume rm/prune (volume data destruction)"},
	{re: regexp.MustCompile(`(?i)\b(?:docker|podman)\s+` + reGlobalFlags + `(?:container\s+prune|system\s+(?:prune|reset))\b`), description: "docker/podman container/system prune, podman system reset (deletes stopped containers and unused data)"},
	{re: regexp.MustCompile(`(?i)\bkubectl\s+delete\b`), description: "Kubernetes resource deletion"},
	{re: regexp.MustCompile(`(?i)gateway\s+run\b.*(?:&\s*$|&\s*;|\bdisown\b|\bsetsid\b)`), description: "start gateway outside systemd (use 'systemctl --user restart hermes-gateway')"},
	{re: regexp.MustCompile(`(?i)\bnohup\b.*gateway\s+run\b`), description: "start gateway outside systemd (use 'systemctl --user restart hermes-gateway')"},
	{re: regexp.MustCompile(`(?i)\b(?:pkill|killall)\b.*\b(?:hermes|gateway|cli\.py)\b`), description: "kill hermes/gateway process (self-termination)"},
	{re: regexp.MustCompile(`(?i)\bkill\b.*\$\(\s*(?:pgrep|pidof)\b`), description: "kill process via pgrep/pidof expansion (self-termination)"},
	{re: regexp.MustCompile(`(?i)\bkill\b.*` + "`" + `\s*(?:pgrep|pidof)\b`), description: "kill process via backtick pgrep/pidof expansion (self-termination)"},
	{re: regexp.MustCompile(`(?i)\blaunchctl\s+(?:stop|kickstart|bootout|unload|kill|disable|remove)\b`), description: "stop/restart launchd service"},

	// --- Shell heredoc ---
	{re: regexp.MustCompile(`(?i)\b` + reShellNames + `\s+<<`), description: "shell execution via heredoc"},

	// --- Destructive Git (parsed structurally by detectDestructiveGit matching upstream approval_git_options.py) ---
}

// --- Specialized structural matchers ---

// checkSQLDeleteWithoutWhere checks for SQL `DELETE FROM <table>` lacking a WHERE clause
// in the same statement (RE2 has no negative lookahead).
var (
	sqlDeleteFromRe = regexp.MustCompile(`(?i)\bdelete\s+from\b`)
	sqlWhereWordRe  = regexp.MustCompile(`(?i)\bwhere\b`)
)

// hasSQLDeleteWithoutWhere ports upstream tools/approval_detection.py:607:
// stops statement scan at newline, ; & | # < >, single/double/backtick quotes,
// -- /* comments, and PostgreSQL dollar-quote openers ($tag$ where tag is
// [A-Za-z_0-9\x80-\U0010ffff]*), while allowing bare $VAR / ${VAR}.
func hasSQLDeleteWithoutWhere(s string) bool {
	locs := sqlDeleteFromRe.FindAllStringIndex(s, -1)
	for _, loc := range locs {
		rest := s[loc[1]:]
		end := len(rest)
		for i := 0; i < len(rest); i++ {
			c := rest[i]
			if c == '\n' || c == ';' || c == '&' || c == '|' || c == '#' || c == '<' || c == '>' || c == '\'' || c == '"' || c == '`' {
				end = i
				break
			}
			if c == '-' && i+1 < len(rest) && rest[i+1] == '-' {
				end = i
				break
			}
			if c == '/' && i+1 < len(rest) && rest[i+1] == '*' {
				end = i
				break
			}
			if c == '$' {
				// Check for PostgreSQL dollar-quote opener: $[A-Za-z_0-9\x80-\U0010ffff]*$
				j := i + 1
				for j < len(rest) {
					b := rest[j]
					if b == '$' {
						end = i
						break
					}
					if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b >= 0x80 {
						j++
						continue
					}
					break
				}
				if end == i {
					break
				}
			}
		}
		if !sqlWhereWordRe.MatchString(rest[:end]) {
			return true
		}
	}
	return false
}

// hasDownloadThenRun ports upstream tools/approval_fetch_exec.py:DownloadThenRunMatcher:
// supports curl -O/--remote-name URL basenames, path-qualified interpreters (/bin/sh),
// eval "$(cat f)" / source <(cat f), and exempts syntax-check-only runs (bash -n,
// php -l, node --check, ruby -wc).
var (
	dlFetchRe      = regexp.MustCompile(`(?i)\b(?:curl|wget)\b`)
	dlTargetRe     = regexp.MustCompile(`(?i)(?:\s-[a-z]*o\s*|\s--output(?:-document)?(?:=|\s+)|>[>|]?\s*)['"]?([^\s;&|<>'"` + "`" + `()]+)`)
	dlRemoteFlagRe = regexp.MustCompile(`\s(?:-([A-Za-z]+)|--remote-name(?:-all)?)(?:\s|$)`)
	dlURLRe        = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^\s;&|<>'"` + "`" + `()]+`)
	dlReadRunRe    = regexp.MustCompile(`(?i)(?:\$\(\s*(?:cat\s+|<\s*)|` + "`" + `\s*cat\s+|<\(\s*cat\s+)['"]?(?:\./)?([^\s;&|<>'"` + "`" + `()]+)`)
)

func isSyntaxCheckOnly(tool string, flags []string) bool {
	if len(flags) == 0 {
		return false
	}
	switch tool {
	case "bash", "sh", "zsh", "ksh", "dash":
		for _, f := range flags {
			if !strings.HasPrefix(f, "-") || len(f) < 2 || !strings.ContainsRune(f[1:], 'n') || !allCharsIn(f[1:], "nvx") {
				return false
			}
		}
		return true
	case "node":
		for _, f := range flags {
			if f != "-c" && f != "--check" {
				return false
			}
		}
		return true
	case "ruby":
		for _, f := range flags {
			if !strings.HasPrefix(f, "-") || len(f) < 2 || !strings.ContainsRune(f[1:], 'c') || !allCharsIn(f[1:], "wc") {
				return false
			}
		}
		return true
	case "php":
		for _, f := range flags {
			if f != "-l" {
				return false
			}
		}
		return true
	}
	return false
}

func hasDownloadThenRun(command string) bool {
	if !dlFetchRe.MatchString(command) {
		return false
	}
	targets := map[string]int{}
	addTarget := func(raw string, pos int) {
		raw = strings.Trim(raw, `'"`)
		if idx := strings.IndexAny(raw, "?#"); idx >= 0 {
			raw = raw[:idx]
		}
		base := filepath.Base(strings.TrimRight(raw, "/"))
		if base != "" && base != "." && base != "/" && base != "null" && raw != "/dev/null" {
			if _, exists := targets[base]; !exists {
				targets[base] = pos
			}
		}
	}
	for _, loc := range dlFetchRe.FindAllStringIndex(command, -1) {
		segEnd := strings.IndexAny(command[loc[0]:], "\n;&|")
		seg := command[loc[0]:]
		if segEnd >= 0 {
			seg = command[loc[0] : loc[0]+segEnd]
		}
		for _, m := range dlTargetRe.FindAllStringSubmatch(seg, -1) {
			if len(m) >= 2 {
				addTarget(m[1], loc[0])
			}
		}
		// curl -O / -fsSLO / --remote-name saves under URL basename (wget -O - writes to stdout, not URL basename)
		isCurl := strings.HasPrefix(strings.ToLower(strings.TrimSpace(seg)), "curl")
		hasRemoteName := false
		if isCurl {
			for _, rm := range dlRemoteFlagRe.FindAllStringSubmatch(seg, -1) {
				if strings.HasPrefix(strings.TrimSpace(rm[0]), "--remote-name") || (len(rm) >= 2 && strings.ContainsRune(rm[1], 'O')) {
					hasRemoteName = true
					break
				}
			}
		}
		if hasRemoteName {
			for _, u := range dlURLRe.FindAllString(seg, -1) {
				addTarget(u, loc[0])
			}
		}
	}
	if len(targets) == 0 {
		return false
	}
	// Check each command segment after the fetch.
	marked := markCommandStarts(maskQuotedNewlines(command))
	offset := 0
	for _, seg := range strings.Split(marked, "\n") {
		segPos := offset
		offset += len(seg) + 1
		segTrim := strings.TrimSpace(seg)
		if segTrim == "" {
			continue
		}
		words := splitShellWordsSimple(segTrim)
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
		headRaw := unquoteShellWord(words[i])
		headBase := strings.ToLower(filepath.Base(strings.TrimSuffix(headRaw, ".exe")))
		var flags []string
		j := i + 1
		for j < len(words) && strings.HasPrefix(words[j], "-") && words[j] != "--" {
			flags = append(flags, words[j])
			j++
		}
		if j < len(words) && words[j] == "--" {
			j++
		}
		// Check `eval "$(cat f)"` / `source <(cat f)` / `bash <(cat f)` content-execution forms.
		if rm := dlReadRunRe.FindStringSubmatch(segTrim); len(rm) >= 2 {
			base := filepath.Base(strings.TrimRight(rm[1], "/"))
			if fetchPos, ok := targets[base]; ok && segPos >= fetchPos {
				if headBase == "eval" || headBase == "source" || headBase == "." ||
					((shellNamesSet[headBase] || interpreterFamily(headBase) != "") && !isSyntaxCheckOnly(headBase, flags)) {
					return true
				}
			}
		}
		// Direct execution `./i.sh` or explicit path (not bare `bash` when `curl -o bash` downloaded into cwd without `./`)
		hasSlash := strings.Contains(headRaw, "/") || strings.Contains(headRaw, `\`)
		if fetchPos, ok := targets[filepath.Base(headRaw)]; ok && segPos > fetchPos {
			if hasSlash || (!shellNamesSet[headBase] && interpreterFamily(headBase) == "") {
				return true
			}
		}
		// Interpreter / shell / source / . executing target
		if headBase == "source" || headBase == "." || shellNamesSet[headBase] || interpreterFamily(headBase) != "" {
			if j < len(words) && !isSyntaxCheckOnly(headBase, flags) {
				op := unquoteShellWord(words[j])
				opBase := filepath.Base(strings.TrimRight(op, "/"))
				if fetchPos, ok := targets[opBase]; ok && segPos >= fetchPos {
					return true
				}
			}
		}
	}
	return false
}

// detectPipeRemoteToShell ports upstream tools/approval_detection.py:_PipeRemoteToShellMatcher:
// handles `| (bash)` / `| { bash; }`, path-qualified shells, and stdin-reading interpreters
// (python/node/perl/ruby/php with no script operand, so `python3 -m json.tool` and
// `node build.js` stay unflagged).
var (
	pipeShellSinkNames = map[string]bool{
		"bash": true, "sh": true, "zsh": true, "ksh": true, "dash": true,
		"fish": true, "csh": true, "tcsh": true, "ash": true,
	}
	pipeInterpSinkNames = map[string]bool{
		"node": true, "perl": true, "ruby": true, "php": true,
	}
	pipeRedirectOpRe = regexp.MustCompile(`^(?:[0-9]*>>?|&>>?)`)
)

func isPipeInterpName(name string) bool {
	return pipeInterpSinkNames[name] || name == "python" || name == "python2" || name == "python3" || strings.HasPrefix(name, "python3.")
}

func detectPipeRemoteToShell(command string) bool {
	if !dlFetchRe.MatchString(command) {
		return false
	}
	candidates := []string{maskQuotedProse(command)}
	if strings.Contains(command, "`") || strings.Contains(command, "$(") {
		candidates = append(candidates, command)
	}
	for _, masked := range candidates {
		if detectPipeRemoteToShellText(masked) {
			return true
		}
	}
	return false
}

func detectPipeRemoteToShellText(masked string) bool {
	fetchLoc := dlFetchRe.FindStringIndex(masked)
	if fetchLoc == nil {
		return false
	}
	tail := masked[fetchLoc[1]:]
	for i := 0; i < len(tail); i++ {
		isPipe := tail[i] == '|' && (i == 0 || tail[i-1] != '|') && (i+1 >= len(tail) || tail[i+1] != '|')
		isProcSub := tail[i] == '>' && i+1 < len(tail) && tail[i+1] == '('
		if !isPipe && !isProcSub {
			continue
		}
		after := tail[i+1:]
		if isPipe && len(after) > 0 && after[0] == '&' {
			after = after[1:]
		} else if isProcSub {
			after = after[1:]
		}
		for {
			after = strings.TrimLeft(after, " \t")
			if len(after) > 0 && (after[0] == '(' || after[0] == '{') {
				after = after[1:]
				continue
			}
			break
		}
		if sep := strings.IndexAny(after, "\n;&|)}`"); sep >= 0 {
			after = after[:sep]
		}
		words := splitShellWordsSimple(strings.TrimSpace(after))
		wi := 0
		for wi < len(words) {
			w := strings.ToLower(filepath.Base(deobfuscateShellWord(words[wi])))
			if wrapperWords[w] || envAssignWordRe.MatchString(words[wi]) {
				if w == "command" && wi+1 < len(words) && (words[wi+1] == "-v" || words[wi+1] == "-V") {
					wi = len(words)
					break
				}
				wi++
				for wi < len(words) && strings.HasPrefix(words[wi], "-") {
					wi++
				}
				continue
			}
			break
		}
		if wi >= len(words) {
			continue
		}
		head := strings.ToLower(filepath.Base(strings.TrimSuffix(deobfuscateShellWord(words[wi]), ".exe")))
		if pipeShellSinkNames[head] {
			return true
		}
		if isPipeInterpName(head) {
			rest := words[wi+1:]
			hasScriptOrInput := false
			for ri := 0; ri < len(rest); ri++ {
				tok := rest[ri]
				if tok == "-" {
					continue
				}
				if strings.HasPrefix(tok, "<") {
					hasScriptOrInput = true
					break
				}
				if pipeRedirectOpRe.MatchString(tok) {
					if tok == ">" || tok == ">>" || tok == "&>" || tok == "&>>" || tok == "1>" || tok == "2>" {
						ri++
					}
					continue
				}
				hasScriptOrInput = true
				break
			}
			if !hasScriptOrInput {
				return true
			}
		}
	}
	return false
}

// detectReverseShell ports upstream _DevSocketRedirectMatcher (dequoting redirect
// operands on raw text while finding redirect ops on quote-masked text) plus
// command-position nc/ncat/netcat -e/-c and socat EXEC:/SYSTEM: with redirects.
var (
	devSocketOpRe = regexp.MustCompile(`&>>?|<>|>>|>&|<&|>\||<|>`)
	devSocketRe   = regexp.MustCompile(`(?i)^/dev/(?:tcp|udp)/`)
)

func detectReverseShell(command string) string {
	masked := maskQuotedProse(command)
	for _, loc := range devSocketOpRe.FindAllStringIndex(masked, -1) {
		op := masked[loc[0]:loc[1]]
		if op == "<" && ((loc[0] > 0 && masked[loc[0]-1] == '<') || (loc[1] < len(masked) && masked[loc[1]] == '<')) {
			continue
		}
		rest := strings.TrimLeft(command[loc[1]:], " \t")
		if rest == "" {
			continue
		}
		words := splitShellWordsSimple(rest)
		if len(words) > 0 {
			deq := deobfuscateShellWord(words[0])
			if devSocketRe.MatchString(deq) {
				return descDevSocketRedirect
			}
		}
	}

	marked := markCommandStarts(maskQuotedNewlines(command))
	for _, seg := range strings.Split(marked, "\n") {
		if cIdx := strings.Index(seg, " #"); cIdx >= 0 {
			seg = seg[:cIdx]
		}
		segClean := devSocketOpRe.ReplaceAllString(seg, " $0 ")
		words := splitShellWordsSimple(strings.TrimSpace(segClean))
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
		head := strings.ToLower(filepath.Base(strings.TrimSuffix(deobfuscateShellWord(words[i]), ".exe")))
		args := words[i+1:]
		if head == "nc" || head == "ncat" || head == "netcat" {
			for _, raw := range args {
				tok := unquoteShellWord(raw)
				if tok == "--exec" || tok == "--sh-exec" {
					return "reverse shell via netcat -e/-c"
				}
				if strings.HasPrefix(tok, "-") && !strings.HasPrefix(tok, "--") && len(tok) > 1 {
					if strings.ContainsAny(tok[1:], "ec") {
						return "reverse shell via netcat -e/-c"
					}
				}
			}
		}
		if head == "socat" {
			for _, raw := range args {
				tok := strings.ToLower(unquoteShellWord(raw))
				if strings.Contains(tok, "exec:") || strings.Contains(tok, "system:") {
					return "reverse shell via socat EXEC:/SYSTEM:"
				}
			}
		}
	}
	return ""
}

// detectDestructiveGit ports upstream tools/approval_git_options.py.
var gitGlobalValuedOpts = map[string]bool{
	"-C": true, "-c": true, "--git-dir": true, "--work-tree": true,
	"--namespace": true, "--exec-path": true, "--super-prefix": true,
	"--config-env": true, "--attr-source": true,
}

func splitGitCommandWords(s string) []string {
	var words []string
	i, n := 0, len(s)
	for i < n {
		for i < n && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}
		start := i
		var quote byte
		parenDepth := 0
		inBacktick := false
		for i < n {
			ch := s[i]
			if ch == '\\' && quote != '\'' && i+1 < n {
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
			if inBacktick {
				if ch == '`' {
					inBacktick = false
				}
				i++
				continue
			}
			if parenDepth > 0 {
				if ch == '(' {
					parenDepth++
				} else if ch == ')' {
					parenDepth--
				}
				i++
				continue
			}
			if ch == '$' && i+1 < n && s[i+1] == '(' {
				parenDepth = 1
				i += 2
				continue
			}
			if ch == '`' {
				inBacktick = true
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
		words = append(words, s[start:i])
	}
	return words
}

func detectDestructiveGit(command string) string {
	marked := markCommandStarts(maskQuotedNewlines(command))
	for _, seg := range strings.Split(marked, "\n") {
		words := splitGitCommandWords(strings.TrimSpace(seg))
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
		head := strings.ToLower(filepath.Base(strings.TrimSuffix(deobfuscateShellWord(words[i]), ".exe")))
		if head != "git" {
			continue
		}
		j := i + 1
		for j < len(words) {
			tok := words[j]
			if tok == "--" {
				j++
				break
			}
			if !strings.HasPrefix(tok, "-") {
				break
			}
			opt, _, hasEq := strings.Cut(tok, "=")
			if gitGlobalValuedOpts[opt] && !hasEq {
				j += 2
				continue
			}
			j++
		}
		if j >= len(words) {
			continue
		}
		sub := strings.ToLower(unquoteShellWord(words[j]))
		args := words[j+1:]
		switch sub {
		case "reset":
			for _, raw := range args {
				tok := strings.ToLower(unquoteShellWord(raw))
				if tok == "--hard" || tok == "--har" || tok == "--ha" || tok == "--h" {
					return "git reset --hard (destroys uncommitted changes)"
				}
			}
		case "clean":
			for _, raw := range args {
				tok := strings.ToLower(unquoteShellWord(raw))
				if strings.HasPrefix(tok, "-") && !strings.HasPrefix(tok, "--") && strings.ContainsRune(tok[1:], 'f') {
					return "git clean with force (deletes untracked files)"
				}
				if tok == "--force" {
					return "git clean with force (deletes untracked files)"
				}
			}
		case "branch":
			hasDelete, hasForce := false, false
			for _, raw := range args {
				tok := unquoteShellWord(raw)
				if tok == "-D" {
					return "git branch force delete"
				}
				low := strings.ToLower(tok)
				if low == "-d" || low == "--delete" {
					hasDelete = true
				}
				if low == "-f" || low == "--force" {
					hasForce = true
				}
			}
			if hasDelete && hasForce {
				return "git branch force delete (long flags)"
			}
		case "push":
			skipNext := false
			for _, raw := range args {
				if skipNext {
					skipNext = false
					continue
				}
				tok := unquoteShellWord(raw)
				low := strings.ToLower(tok)
				if low == "-o" || low == "--push-option" || low == "--exec" || low == "--receive-pack" || low == "--repo" {
					skipNext = true
					continue
				}
				if strings.HasPrefix(low, "-o") || strings.HasPrefix(low, "--push-option=") ||
					strings.HasPrefix(low, "--exec=") || strings.HasPrefix(low, "--receive-pack=") {
					continue
				}
				if strings.HasPrefix(low, "--forc") {
					return "git force push (rewrites remote history)"
				}
				if strings.HasPrefix(low, "-") && !strings.HasPrefix(low, "--") && len(low) > 1 {
					chars := low[1:]
					if oIdx := strings.IndexByte(chars, 'o'); oIdx >= 0 {
						chars = chars[:oIdx]
					}
					if strings.ContainsRune(chars, 'f') {
						return "git force push short flag (rewrites remote history)"
					}
				}
				if strings.HasPrefix(tok, "+") && len(tok) > 1 {
					return "git force push (rewrites remote history)"
				}
			}
		}
	}
	return ""
}

// checkCredentialUpload checks curl/wget upload flags (-d/-F/-T/--data*/--form*/--upload-file/--json)
// carrying a secret-named variable or credential file, scoped to commands whose command word is
// curl/wget, a glob that may match curl/wget (/usr/bin/cur[l], wge*), or an unresolved expansion
// ($c, c${suffix}, c${suffix:=url}). Ports upstream tools/approval_detection.py:1761-1819.
var (
	uploadFlagRe = regexp.MustCompile(`(?:^|\s)(?:-[a-zA-Z]*[dFT]|--data(?:-binary|-raw|-urlencode|-ascii)?|--form(?:-string)?|--upload-file|--json|--post-(?:data|file)|--body-(?:data|file))(?:[\s=]+|[@"'$])`)
	secretBodyRe = regexp.MustCompile(`(?i)(?:` + reSecretVar + `|` + reSecretFile + `)`)
)

func wordMayRunCurlOrWget(word string) bool {
	if word == "" {
		return false
	}
	// Check deobfuscated basename and raw slash-split basename.
	rawBase := word
	if idx := strings.LastIndexAny(rawBase, `/\`); idx >= 0 {
		rawBase = rawBase[idx+1:]
	}
	deobfBase := filepath.Base(deobfuscateShellWord(word))
	for _, name := range []string{deobfBase, rawBase} {
		low := strings.ToLower(strings.Trim(name, `"'`))
		trimmed := strings.TrimSuffix(low, ".exe")
		if trimmed == "curl" || trimmed == "wget" {
			return true
		}
		if strings.ContainsAny(low, "*?[") {
			for _, tool := range []string{"curl", "wget", "curl.exe", "wget.exe"} {
				if matchAllowlistGlob(low, tool) {
					return true
				}
			}
		}
	}
	unquoted := strings.TrimLeft(word, `"'`)
	if strings.HasPrefix(unquoted, "$") || strings.HasPrefix(unquoted, "`") {
		return true
	}
	return !strings.HasPrefix(unquoted, "-") && !envAssignWordRe.MatchString(word) && (strings.Contains(word, "$") || strings.Contains(word, "`"))
}

func hasCredentialUpload(command string) bool {
	if !uploadFlagRe.MatchString(command) {
		return false
	}
	marked := markCommandStarts(maskQuotedNewlines(command))
	for _, seg := range strings.Split(marked, "\n") {
		segTrim := strings.TrimSpace(seg)
		if segTrim == "" {
			continue
		}
		words := splitShellWordsSimple(segTrim)
		if len(words) == 0 {
			continue
		}
		locs := uploadFlagRe.FindAllStringIndex(seg, -1)
		if len(locs) == 0 {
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
		cmdOwned := i < len(words) && wordMayRunCurlOrWget(words[i])
		if !cmdOwned {
			for _, w := range words {
				if strings.HasPrefix(w, "-") {
					break
				}
				if wordMayRunCurlOrWget(w) {
					cmdOwned = true
					break
				}
			}
		}
		if cmdOwned {
			for _, loc := range locs {
				if secretBodyRe.MatchString(seg[loc[1]:]) {
					return true
				}
			}
		}
		for _, w := range words {
			if len(w) >= 2 && (w[0] == '"' || w[0] == '\'') && strings.ContainsAny(w, " \t") {
				inner := unquoteShellWord(w)
				if inner != "" && hasCredentialUpload(inner) {
					return true
				}
			}
		}
	}
	return false
}

// detectSensitiveHomeCreateLink ports upstream tools/approval_detection.py:761-762 for
// touch/mkdir (ignoring -r/--reference unless after `--`) and ln (checking destination operand only,
// with exact file-boundary semantics for ~/.bashrc, ~/.netrc, ~/.ssh, etc.).
var homeSensitiveCreateExactRe = regexp.MustCompile(`(?i)^(?:` + reSSHSensitive + `.*|(?:` + reHomePrefix + `\.ssh|` + reShellRCFiles + `|` + reCredentialFiles + `|` + reHermesEnvPath + `|` + reHermesConfigPath + `))$`)

func isHomeSensitiveCreatePath(raw string) bool {
	p := strings.TrimSpace(unquoteShellWord(raw))
	if p == "" {
		return false
	}
	// Strip trailing glued redirection if any (e.g. ~/.bashrc>/dev/null)
	if idx := strings.IndexAny(p, "<>"); idx >= 0 {
		p = p[:idx]
	}
	return homeSensitiveCreateExactRe.MatchString(p)
}
func detectSensitiveHomeCreateLink(command string) string {
	marked := markCommandStarts(maskQuotedNewlines(command))
	for _, seg := range strings.Split(marked, "\n") {
		segClean := strings.TrimSpace(strings.TrimRight(strings.TrimSpace(seg), ";&|"))
		words := splitShellWordsSimple(segClean)
		if len(words) < 2 {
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
		if i >= len(words)-1 {
			continue
		}
		prog := strings.ToLower(filepath.Base(deobfuscateShellWord(words[i])))
		args := words[i+1:]
		switch prog {
		case "touch", "mkdir":
			afterDoubleDash := false
			skipNext := false
			for _, a := range args {
				if skipNext {
					skipNext = false
					continue
				}
				if !afterDoubleDash {
					if a == "--" {
						afterDoubleDash = true
						continue
					}
					if prog == "touch" && (a == "-r" || a == "--reference" || a == "-d" || a == "--date" || a == "-t") {
						skipNext = true
						continue
					}
					if prog == "mkdir" && (a == "-m" || a == "--mode") {
						skipNext = true
						continue
					}
					if strings.HasPrefix(a, "-") {
						continue
					}
				}
				if isHomeSensitiveCreatePath(a) {
					return "create a file in a sensitive credential/SSH/shell-rc path"
				}
			}
		case "ln":
			// Check destination operand (last non-option/non-redirect operand, or -t DIR target).
			afterDoubleDash := false
			skipNext := false
			targetDir := ""
			var operands []string
			for j := 0; j < len(args); j++ {
				a := args[j]
				if skipNext {
					skipNext = false
					continue
				}
				// Skip redirections like >/dev/null or 2>&1
				if strings.HasPrefix(a, ">") || strings.HasPrefix(a, "<") || (len(a) >= 2 && a[0] >= '0' && a[0] <= '9' && (a[1] == '>' || a[1] == '<')) {
					if a == ">" || a == ">>" || a == "<" || a == "2>" {
						skipNext = true
					}
					continue
				}
				if !afterDoubleDash {
					if a == "--" {
						afterDoubleDash = true
						continue
					}
					if a == "-t" || a == "--target-directory" {
						if j+1 < len(args) {
							targetDir = args[j+1]
							skipNext = true
						}
						continue
					}
					if strings.HasPrefix(a, "--target-directory=") {
						targetDir = strings.TrimPrefix(a, "--target-directory=")
						continue
					}
					if a == "-S" || a == "--suffix" {
						skipNext = true
						continue
					}
					if strings.HasPrefix(a, "-") {
						continue
					}
				}
				operands = append(operands, a)
			}
			if targetDir != "" && isHomeSensitiveCreatePath(targetDir) {
				return "link a file into a sensitive credential/SSH/shell-rc path"
			}
			if len(operands) >= 2 && isHomeSensitiveCreatePath(operands[len(operands)-1]) {
				return "link a file into a sensitive credential/SSH/shell-rc path"
			}
		}
	}
	return ""
}

// detectWmicShadowDelete ports upstream tools/approval_wmic.py (WmicShadowDeleteMatcher).
var (
	wmicShadowDelRe = regexp.MustCompile(`(?is)\bshadowcopy\b.*\bdelete\b`)
	wmicCarriersSet = map[string]bool{
		"cmd": true, "pwsh": true, "powershell": true, "start": true,
		"call": true, "doas": true, "wsl": true, "xargs": true, "ssh": true,
	}
	wmicCarrierValOpts = map[string]bool{
		"-executionpolicy": true, "-ep": true, "-ex": true, "-windowstyle": true, "-w": true,
		"-version": true, "-v": true, "-workingdirectory": true, "-wd": true,
		"-configurationname": true, "-config": true, "-settingsfile": true, "-settings": true,
		"-outputformat": true, "-of": true, "-inputformat": true, "-inp": true, "-if": true,
		"-u": true, "-p": true, "-i": true, "-o": true, "-l": true, "-j": true, "-f": true, "-a": true,
	}
)

func detectWmicShadowDelete(command string, depth int) bool {
	if depth > 3 || !strings.Contains(strings.ToLower(command), "wmic") {
		return false
	}
	marked := markCommandStarts(maskQuotedNewlines(command))
	for _, seg := range strings.Split(marked, "\n") {
		words := splitShellWordsSimple(strings.TrimSpace(seg))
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
		rawBase := words[i]
		if idx := strings.LastIndexAny(rawBase, `/\`); idx >= 0 {
			rawBase = rawBase[idx+1:]
		}
		name := strings.TrimSuffix(strings.ToLower(strings.Trim(deobfuscateShellWord(rawBase), `"'`)), ".exe")
		if name == "wmic" {
			rest := strings.Join(words[i+1:], " ")
			if wmicShadowDelRe.MatchString(rest) {
				return true
			}
			continue
		}
		if wmicCarriersSet[name] && i+1 < len(words) {
			// Peel carrier switches and optional ssh host / start title
			j := i + 1
			for j < len(words) {
				w := strings.ToLower(words[j])
				if strings.HasPrefix(w, "/") {
					j++
					continue
				}
				if wmicCarrierValOpts[w] {
					j += 2
					continue
				}
				if w == "-command" || w == "-c" || strings.HasPrefix(w, "-") {
					j++
					continue
				}
				break
			}
			if name == "ssh" && j < len(words) {
				j++ // skip host
			}
			if name == "start" && j < len(words) && strings.HasPrefix(words[j], `"`) && j+1 < len(words) {
				j++ // skip window title
			}
			if j < len(words) {
				// Try both raw remaining tokens and unquoted first token (for `cmd /c "echo hi & wmic..."` or `cmd /c "wmic" shadowcopy delete`).
				rawRest := strings.Join(words[j:], " ")
				if detectWmicShadowDelete(rawRest, depth+1) {
					return true
				}
				unqFirst := unquoteShellWord(words[j])
				if unqFirst != words[j] {
					cand := unqFirst
					if j+1 < len(words) {
						cand += " " + strings.Join(words[j+1:], " ")
					}
					if detectWmicShadowDelete(cand, depth+1) {
						return true
					}
				}
			}
		}
	}
	return false
}

// detectQuotedPSDeleteAfterPipe catches `cmd /c "gci | ri -r -fo"`, `iex "gci | ri -r -fo"`,
// `ssh host "gci C:\data | ri -r -fo"`, `echo "gci | ri -r -fo" | pwsh -` (upstream _quoted_text_is_executed,
// tools/approval_detection.py:1821-1842).
var (
	psPipeAliasDelRe = regexp.MustCompile(`(?i)\|\s*` + rePSDelVerb + `(?:[\s]|$)[^\n;|&]*\s(?:` + rePSRecurse + `|` + rePSForce + `)`)
	psPipeCarrierRe  = regexp.MustCompile(`(?i)(?:^|\n)\s*(?:(?:[^\s;&|]*[\\/])?(?:cmd|powershell|pwsh)(?:\.exe)?\b|ssh\b|iex\b|invoke-expression\b)`)
	psPipeIntoPwshRe = regexp.MustCompile(`(?i)\|\s*(?:[^\s;&|]*[\\/])?(?:powershell|pwsh)(?:\.exe)?\b`)
)

func detectQuotedPSDeleteAfterPipe(command string) bool {
	if !psPipeAliasDelRe.MatchString(command) {
		return false
	}
	marked := markCommandStarts(maskQuotedNewlines(command))
	if psPipeCarrierRe.MatchString(marked) || psPipeIntoPwshRe.MatchString(command) {
		return true
	}
	return false
}

// classifyOsascript implements upstream tools/approval_applescript.py (full port).
// Returns manual-only descriptions for risky or opaque osascript/osacompile calls.
var (
	osascriptWordRe  = regexp.MustCompile(`(?i)(?:^|[^\w.-])osa(?:script|compile)(?:$|[^\w.-])`)
	osascriptRiskyRe = regexp.MustCompile(
		`(?i)\b(?:close|quit|delete|erase|trash|move|write|save|revert|empty|keystroke|click|restart|eject|kill)\b` +
			`|\bset\s+(?:the\s+)?(?:(?:every|first|second|third|fourth|fifth|sixth|seventh|eighth|ninth|tenth|last|front|back|middle|some|-?\d+(?:st|nd|rd|th))\s+)?(?:contents|text|value|data|paragraphs?|words?|characters?|attribute\s+runs?)\b` +
			`|\bshut\s*down\b|\blog\s*out\b|\bkey\s*code\b|\bperform\s+action\b|\bdon.?t\s+save\b` +
			`|\bdo\s+(?:shell\s+)?script\b|\b(?:run|load|store)\s+script\b|\bdo\s+javascript\b|\bexecute\b` +
			`|\bopen\s+for\s+access\b|\bset\s+eof\b|\breplacing\b|\bsaving\s+no\b|\bwithout\s+saving\b` +
			`|«`,
	)
	osascriptCarriers = map[string]bool{
		"sh": true, "bash": true, "zsh": true, "ksh": true, "dash": true, "fish": true,
		"csh": true, "tcsh": true, "ash": true, "eval": true, "source": true, ".": true,
		"xargs": true, "parallel": true, "ssh": true, "doas": true, "su": true, "watch": true,
		"script": true, "launchctl": true, "caffeinate": true, "arch": true, "sandbox-exec": true,
		"unbuffer": true, "perl": true, "ruby": true, "php": true, "node": true, "nodejs": true,
		"automator": true,
	}
	osascriptFindExecRe = regexp.MustCompile(`(?:^|\s)-(?:exec|execdir|ok|okdir)\b`)
	osascriptEnvSplitRe = regexp.MustCompile(`(?:^|\s)(?:-\w*S|--split-string)`)
	osascriptHeredocRe  = regexp.MustCompile(`<<(-?)[ \t]*(['"]?)([^\s'"<>;&|()]+)['"]?`)
)

func mentionsOsascript(text string) bool {
	stripped := strings.NewReplacer(`"`, "", `'`, "", `\`, "").Replace(text)
	return osascriptWordRe.MatchString(stripped)
}

func osascriptExpands(raw string) bool {
	var quote byte
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if ch == '\\' && quote != '\'' {
			i++
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			} else if quote == '"' && (ch == '$' || ch == '`') {
				return true
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			continue
		}
		if ch == '$' || ch == '`' {
			return true
		}
	}
	return false
}

// stripAppleScriptLayout ports upstream tools/approval_applescript.py:_strip_layout:
// replaces ¬ continuations, nested (* *) block comments, and -- / # line comments with spaces,
// preserving "..." string literals and |...| identifiers.
func stripAppleScriptLayout(prog string) string {
	var b strings.Builder
	b.Grow(len(prog))
	i := 0
	n := len(prog)
	for i < n {
		ch := prog[i]
		if ch == '"' {
			b.WriteByte(ch)
			i++
			for i < n {
				if prog[i] == '\\' && i+1 < n {
					b.WriteString(prog[i : i+2])
					i += 2
					continue
				}
				b.WriteByte(prog[i])
				if prog[i] == '"' {
					i++
					break
				}
				i++
			}
			continue
		}
		if ch == '|' {
			b.WriteByte(ch)
			i++
			for i < n {
				b.WriteByte(prog[i])
				if prog[i] == '|' {
					i++
					break
				}
				i++
			}
			continue
		}
		if ch == '(' && i+1 < n && prog[i+1] == '*' {
			b.WriteByte(' ')
			i += 2
			depth := 1
			for i < n && depth > 0 {
				if prog[i] == '(' && i+1 < n && prog[i+1] == '*' {
					depth++
					i += 2
				} else if prog[i] == '*' && i+1 < n && prog[i+1] == ')' {
					depth--
					i += 2
				} else {
					i++
				}
			}
			continue
		}
		if (ch == '-' && i+1 < n && prog[i+1] == '-') || ch == '#' {
			b.WriteByte(' ')
			for i < n && prog[i] != '\n' {
				i++
			}
			continue
		}
		// UTF-8 ¬ (U+00AC = 0xC2 0xAC)
		if ch == 0xC2 && i+1 < n && prog[i+1] == 0xAC {
			b.WriteByte(' ')
			i += 2
			continue
		}
		b.WriteByte(ch)
		i++
	}
	return b.String()
}

func classifyOsascriptReading(text string) string {
	if !mentionsOsascript(text) {
		return ""
	}
	// Mask quoted newlines before splitting lines so multi-line `-e '...'` scripts stay on one line,
	// while unquoted heredoc newlines remain real line breaks.
	var foundRisky, foundOpaque bool
	// Preserve actual newlines inside single/double quotes by replacing them with a sentinel during line-split.
	const qnlSentinel = "\x1e"
	var qnlBuf strings.Builder
	qnlBuf.Grow(len(text))
	var q byte
	for i := 0; i < len(text); i++ {
		ch := text[i]
		if ch == '\\' && q != '\'' && i+1 < len(text) {
			qnlBuf.WriteString(text[i : i+2])
			i++
			continue
		}
		if q != 0 {
			if ch == q {
				q = 0
				qnlBuf.WriteByte(ch)
			} else if ch == '\n' {
				qnlBuf.WriteString(qnlSentinel)
			} else {
				qnlBuf.WriteByte(ch)
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			q = ch
		}
		qnlBuf.WriteByte(ch)
	}
	lines := strings.Split(qnlBuf.String(), "\n")
	for li := 0; li < len(lines); li++ {
		line := lines[li]
		marked := markCommandStarts(line)
		for _, seg := range strings.Split(marked, "\n") {
			seg = strings.ReplaceAll(seg, qnlSentinel, "\n")
			segTrim := strings.TrimSpace(seg)
			// Strip trailing shell control operators left by markCommandStarts (e.g. ";", "&", "&&", "||", "|").
			segTrim = strings.TrimRight(segTrim, " \t;|&")
			segTrim = strings.TrimSpace(segTrim)
			if segTrim == "" {
				continue
			}
			words := splitShellWordsSimple(segTrim)
			if len(words) == 0 {
				continue
			}
			// Peel transparent wrappers (sudo, nice, env without -S, etc.)
			idx := 0
			for idx < len(words) {
				w := strings.ToLower(filepath.Base(deobfuscateShellWord(words[idx])))
				if w == "env" && osascriptEnvSplitRe.MatchString(strings.Join(words[idx+1:], " ")) {
					break // env -S is a carrier, not a transparent wrapper
				}
				if w == "xargs" || w == "doas" {
					break // carrier
				}
				if envAssignWordRe.MatchString(words[idx]) {
					idx++
					continue
				}
				if wrapperWords[w] {
					idx++
					if valOpts := wrapperValuedOpts[w]; valOpts != nil {
						for idx < len(words) && strings.HasPrefix(words[idx], "-") {
							opt := words[idx]
							idx++
							if valOpts[opt] && idx < len(words) {
								idx++
							}
						}
					}
					continue
				}
				break
			}
			if idx >= len(words) {
				continue
			}
			cmdWord := words[idx]
			prog := strings.TrimSuffix(strings.ToLower(filepath.Base(deobfuscateShellWord(cmdWord))), ".exe")
			restStr := strings.Join(words[idx+1:], " ")
			if prog != "osascript" && prog != "osacompile" {
				if osascriptExpands(cmdWord) && (mentionsOsascript(segTrim) || strings.HasPrefix(cmdWord, "$") || strings.HasPrefix(cmdWord, "`")) {
					foundOpaque = true
				} else if mentionsOsascript(restStr) {
					isCarrier := osascriptCarriers[prog] || interpreterFamily(prog) != "" ||
						(prog == "find" && osascriptFindExecRe.MatchString(restStr)) ||
						(prog == "env" && osascriptEnvSplitRe.MatchString(restStr))
					if isCarrier {
						foundOpaque = true
					}
				}
				continue
			}
			// Parse osascript / osacompile arguments, skipping output redirections (> file, 2>&1, >/dev/null).
			args := words[idx+1:]
			var scripts []string
			jxa := false
			opaque := false
			hasHeredoc := false
			valueOpts := map[string]bool{"-l": true, "-s": true}
			if prog == "osacompile" {
				valueOpts = map[string]bool{"-l": true, "-o": true, "-r": true, "-t": true, "-c": true}
			}
			for j := 0; j < len(args); j++ {
				a := args[j]
				if a == `\` {
					continue
				}
				// Skip output redirections: >, >>, >|, >&, 2>&1, 2>/dev/null, >/dev/null, 2>>$TMPDIR/err.log, >"$(...)"
				if strings.HasPrefix(a, ">") || (len(a) >= 2 && (a[0] == '&' || (a[0] >= '0' && a[0] <= '9')) && a[1] == '>') {
					if strings.Contains(a, "$(") || strings.Contains(a, "`") {
						opaque = true
					}
					if a == ">" || a == ">>" || a == ">|" || a == ">&" || a == "1>" || a == "2>" || a == "2>>" || a == "&>" {
						if j+1 < len(args) {
							tgt := args[j+1]
							if strings.Contains(tgt, "$(") || strings.Contains(tgt, "`") {
								opaque = true
							}
							j++
						}
					}
					continue
				}
				if strings.HasPrefix(a, "<<<") {
					val := strings.TrimPrefix(a, "<<<")
					if val == "" && j+1 < len(args) {
						val = args[j+1]
						j++
					}
					if osascriptExpands(val) {
						opaque = true
					}
					scripts = append(scripts, unquoteShellWord(val))
					continue
				}
				if strings.HasPrefix(a, "<<") {
					hasHeredoc = true
					if m := osascriptHeredocRe.FindStringSubmatch(restStr); len(m) == 4 {
						stripTabs := m[1] == "-"
						quotedDelim := m[2] != ""
						delim := m[3]
						var bodyLines []string
						for k := li + 1; k < len(lines); k++ {
							cand := lines[k]
							if stripTabs {
								cand = strings.TrimLeft(cand, "\t")
							}
							if cand == delim {
								li = k
								break
							}
							bodyLines = append(bodyLines, lines[k])
						}
						body := strings.Join(bodyLines, "\n")
						if !quotedDelim {
							// Unquoted heredoc expands unescaped $ or `
							for bi := 0; bi < len(body); bi++ {
								if body[bi] == '\\' {
									bi++
									continue
								}
								if body[bi] == '$' || body[bi] == '`' {
									opaque = true
									break
								}
							}
						}
						scripts = append(scripts, body)
					} else {
						opaque = true
					}
					if a == "<<" || a == "<<-" {
						j++
					}
					continue
				}
				if strings.HasPrefix(a, "<") {
					opaque = true
					continue
				}
				if a == "-e" && j+1 < len(args) {
					raw := args[j+1]
					if osascriptExpands(raw) {
						opaque = true
					}
					scripts = append(scripts, unquoteShellWord(raw))
					j++
					continue
				}
				if strings.HasPrefix(a, "-e") && len(a) > 2 {
					raw := a[2:]
					if osascriptExpands(raw) {
						opaque = true
					}
					scripts = append(scripts, unquoteShellWord(raw))
					continue
				}
				if a == "-l" && j+1 < len(args) {
					lang := strings.ToLower(unquoteShellWord(args[j+1]))
					if lang != "" && lang != "applescript" {
						jxa = true
					}
					j++
					continue
				}
				if strings.HasPrefix(a, "-l") && len(a) > 2 {
					lang := strings.ToLower(unquoteShellWord(a[2:]))
					if lang != "" && lang != "applescript" {
						jxa = true
					}
					continue
				}
				if valueOpts[a] && j+1 < len(args) {
					j++
					continue
				}
				if a == "-i" || a == "-" {
					opaque = true
					continue
				}
				if !strings.HasPrefix(a, "-") {
					opaque = true
				}
			}
			if len(scripts) == 0 && !hasHeredoc {
				opaque = true
			}
			body := strings.Join(scripts, "\n")
			if jxa || osascriptRiskyRe.MatchString(body) || osascriptRiskyRe.MatchString(stripAppleScriptLayout(body)) {
				foundRisky = true
			}
			if opaque {
				foundOpaque = true
			}
		}
	}
	if foundRisky {
		return descOsascriptRisky
	}
	if foundOpaque {
		return descOsascriptOpaque
	}
	return ""
}

func classifyOsascript(command string) string {
	cleaned := strings.ReplaceAll(command, "\x00", "")
	cleaned = foldFullwidthASCII(cleaned)
	expanded := expandAnsiCQuotes(cleaned)
	// Check raw reading for risky findings (so quoted heredoc bodies keep exact bytes and
	// EO\<newline>F cannot forge an EOF terminator), and line-continuation-joined readings for
	// opaque/risky findings (so `osascript \\\n -e ...` does not false-positive as opaque).
	for _, r := range []string{cleaned, expanded} {
		if classifyOsascriptReading(r) == descOsascriptRisky {
			return descOsascriptRisky
		}
	}
	joinedClean := lineContinuationRe.ReplaceAllString(cleaned, "")
	joinedExp := lineContinuationRe.ReplaceAllString(expanded, "")
	readings := []string{joinedClean}
	if joinedExp != joinedClean {
		readings = append(readings, joinedExp)
	}
	var opaqueRes string
	for _, r := range readings {
		if res := classifyOsascriptReading(r); res != "" {
			if res == descOsascriptRisky {
				return res
			}
			opaqueRes = res
		}
	}
	return opaqueRes
}

// detectExecutionFlagFindings detects interpreter exec flags (python -c, node -e, perl -e,
// ruby -e, php -r, bun -e, deno eval/-e, powershell -c/-f) and read-tool exec flags
// (sort --compress-program, rg --pre/--hostname-bin, ag --pager, man --pager/--html/-P/-H).
// Upstream tools/approval_detection.py tables for structural execution-flag parsing.
var (
	bashOptionsWithArg = map[string]bool{
		"-O": true, "+O": true, "-o": true, "+o": true, "--init-file": true, "--rcfile": true,
	}
	bashShortOptionLetters = "ilrsDcabefhkmnptuvxBCEHPTOo"

	interpreterExecFlags = map[string]map[string]bool{
		"python":     {"-c": true},
		"node":       {"-e": true, "--eval": true, "-p": true, "--print": true},
		"perl":       {"-e": true, "--eval": true},
		"ruby":       {"-e": true},
		"php":        {"-r": true},
		"powershell": {"-command": true, "-c": true, "-file": true, "-f": true},
		"bun":        {"-e": true, "--eval": true},
		"deno":       {"eval": true, "-e": true, "--eval": true},
	}
	interpreterWithArg = map[string]map[string]bool{
		"python": {"-W": true, "-X": true, "--check-hash-based-pycs": true},
		"node": {
			"-C": true, "--conditions": true, "--cpu-prof-dir": true, "--diagnostic-dir": true,
			"--icu-data-dir": true, "--import": true, "--loader": true, "--openssl-config": true,
			"--require": true, "--title": true,
		},
		"perl": {"-0": true, "-F": true, "-I": true, "-M": true, "-m": true, "-x": true},
		"ruby": {"-C": true, "-E": true, "-F": true, "-I": true, "-K": true, "-r": true},
		"php":  {"-c": true, "-d": true, "-z": true},
		"powershell": {
			"-configurationname": true, "-custompipename": true, "-executionpolicy": true,
			"-inputformat": true, "-outputformat": true, "-settingsfile": true,
			"-version": true, "-windowstyle": true, "-workingdirectory": true,
		},
		"bun":  {"--config": true, "--cwd": true, "--env-file": true, "--preload": true, "--require": true},
		"deno": {"-L": true, "--log-level": true},
	}
	readToolExecFlags = map[string]map[string]bool{
		"sort": {"--compress-program": true},
		"rg":   {"--pre": true, "--hostname-bin": true},
		"ag":   {"--pager": true},
		"man":  {"--pager": true, "--html": true, "-P": true, "-H": true},
	}
	readToolLongOptionsWithArg = map[string]map[string]bool{
		"rg": {
			"--after-context": true, "--before-context": true, "--color": true, "--colors": true,
			"--context": true, "--context-separator": true, "--dfa-size-limit": true, "--encoding": true,
			"--engine": true, "--field-context-separator": true, "--field-match-separator": true,
			"--file": true, "--generate": true, "--glob": true, "--hostname-bin": true,
			"--hyperlink-format": true, "--iglob": true, "--ignore-file": true, "--max-columns": true,
			"--max-count": true, "--max-depth": true, "--max-filesize": true, "--path-separator": true,
			"--pre": true, "--pre-glob": true, "--regex-size-limit": true, "--regexp": true,
			"--replace": true, "--sort": true, "--sortr": true, "--threads": true, "--type": true,
			"--type-add": true, "--type-clear": true, "--type-not": true,
		},
		"sort": {
			"--batch-size": true, "--buffer-size": true, "--compress-program": true, "--field-separator": true,
			"--files0-from": true, "--key": true, "--output": true, "--parallel": true, "--random-source": true,
			"--sort": true, "--temporary-directory": true,
		},
		"man": {
			"--config-file": true, "--encoding": true, "--extension": true, "--locale": true,
			"--manpath": true, "--pager": true, "--preprocessor": true, "--prompt": true,
			"--recode": true, "--sections": true, "--systems": true,
		},
		"ag": {
			"--ackmate-dir-filter": true, "--color-line-number": true, "--color-match": true,
			"--color-path": true, "--depth": true, "--filename-pattern": true, "--file-search-regex": true,
			"--ignore": true, "--ignore-dir": true, "--max-count": true, "--pager": true,
			"--path-to-ignore": true, "--width": true, "--workers": true,
		},
	}
	readToolShortOptionsWithArg = map[string]string{
		"rg":   "efEmjgdtTABCMr",
		"sort": "koStT",
		"man":  "CRLmMSserEPp",
		"ag":   "gGmpW",
	}
	shellNamesSet = map[string]bool{
		"bash": true, "sh": true, "zsh": true, "ksh": true, "dash": true,
	}
)

// interpreterFamily maps an executable basename to upstream's interpreter family.
func interpreterFamily(prog string) string {
	switch {
	case prog == "py" || prog == "python" || prog == "python2" || prog == "python3" || strings.HasPrefix(prog, "python2.") || strings.HasPrefix(prog, "python3."):
		return "python"
	case prog == "node" || prog == "nodejs":
		return "node"
	case prog == "perl" || (strings.HasPrefix(prog, "perl") && len(prog) > 4 && prog[4] >= '0' && prog[4] <= '9'):
		return "perl"
	case prog == "ruby" || (strings.HasPrefix(prog, "ruby") && len(prog) > 4 && prog[4] >= '0' && prog[4] <= '9'):
		return "ruby"
	case prog == "php":
		return "php"
	case prog == "powershell" || prog == "pwsh":
		return "powershell"
	case prog == "bun":
		return "bun"
	case prog == "deno":
		return "deno"
	default:
		return ""
	}
}

// bashExecPayload ports upstream tools/approval_detection.py:_bash_exec_payload exactly.
func bashExecPayload(args []string) (bool, string) {
	index := 0
	for index < len(args) {
		token := args[index]
		if token == "--" || (!strings.HasPrefix(token, "-") && !strings.HasPrefix(token, "+")) {
			break
		}
		if bashOptionsWithArg[token] {
			index += 2
			continue
		}
		chars := token[1:]
		if strings.HasPrefix(token, "--") || chars == "" || !allCharsIn(chars, bashShortOptionLetters) {
			index++
			continue
		}
		consumedOptionArg := 0
		if strings.ContainsAny(chars, "Oo") {
			consumedOptionArg = 1
		}
		if strings.ContainsRune(chars, 'c') {
			payloadIndex := index + 1 + consumedOptionArg
			if payloadIndex < len(args) {
				return true, unquoteShellWord(args[payloadIndex])
			}
			return true, ""
		}
		index += 1 + consumedOptionArg
	}
	return false, ""
}

func allCharsIn(s, allowed string) bool {
	for _, r := range s {
		if !strings.ContainsRune(allowed, r) {
			return false
		}
	}
	return true
}

// interpreterExecFlag ports upstream tools/approval_detection.py:_interpreter_exec_flag.
func interpreterExecFlag(family string, args []string) string {
	flags := interpreterExecFlags[family]
	withArg := interpreterWithArg[family]
	powershell := family == "powershell"
	skipValue := false
	for _, token := range args {
		if skipValue {
			skipValue = false
			continue
		}
		if token == "--" || (!powershell && !strings.HasPrefix(token, "-")) {
			if family == "deno" && strings.EqualFold(token, "eval") {
				return "eval"
			}
			break
		}
		option, _, hasEq := strings.Cut(token, "=")
		comparable := option
		if powershell {
			comparable = strings.ToLower(option)
		}
		if flags[comparable] {
			return comparable
		}
		hasAttached := false
		for short := range withArg {
			if strings.HasPrefix(short, "-") && !strings.HasPrefix(short, "--") && strings.HasPrefix(option, short) && len(option) > len(short) {
				hasAttached = true
				break
			}
		}
		if !powershell && !strings.HasPrefix(option, "--") && len(option) > 2 && !hasAttached {
			for _, ch := range option[1:] {
				cand := "-" + string(ch)
				if flags[cand] {
					return cand
				}
			}
		}
		skipValue = withArg[comparable] && !hasEq
	}
	return ""
}

// readToolExecFlag ports upstream tools/approval_detection.py:_read_tool_exec_flag.
func readToolExecFlag(tool string, args []string) (string, string, bool) {
	flags := readToolExecFlags[tool]
	longWithArg := readToolLongOptionsWithArg[tool]
	shortWithArg := readToolShortOptionsWithArg[tool]
	index := 0
	for index < len(args) {
		token := args[index]
		if token == "--" {
			break
		}
		option, afterEq, hasEq := strings.Cut(token, "=")
		hasPayload := hasEq
		payload := ""
		if hasEq {
			payload = unquoteShellWord(afterEq)
		}
		matched := ""
		if flags[option] {
			matched = option
		}
		if tool == "man" && (strings.HasPrefix(token, "-P") || strings.HasPrefix(token, "-H")) && len(token) > 2 {
			matched = token[:2]
			payload = unquoteShellWord(token[2:])
			hasPayload = true
		}
		if matched != "" {
			if !hasPayload && index+1 < len(args) {
				payload = unquoteShellWord(args[index+1])
				hasPayload = true
			}
			if payload != "" {
				return matched, payload, true
			}
			if hasPayload && !hasEq {
				index += 2
			} else {
				index++
			}
			continue
		}
		if longWithArg[option] && !hasEq {
			index += 2
			continue
		}
		if strings.HasPrefix(token, "-") && !strings.HasPrefix(token, "--") && len(token) > 1 {
			owner := -1
			for k := 1; k < len(token); k++ {
				if strings.ContainsRune(shortWithArg, rune(token[k])) {
					owner = k
					break
				}
			}
			if owner == len(token)-1 {
				index += 2
			} else {
				index++
			}
			continue
		}
		index++
	}
	return "", "", false
}

type execFlagFinding struct {
	description string
	payload     string
}

// hasUnclosedQuote reports whether a shell segment contains an unbalanced single or double quote.
func hasUnclosedQuote(seg string) bool {
	inSingle, inDouble, escaped := false, false, false
	for i := 0; i < len(seg); i++ {
		ch := seg[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' && !inSingle {
			escaped = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
		} else if ch == '"' && !inSingle {
			inDouble = !inDouble
		}
	}
	return inSingle || inDouble
}

// collectExecutionFlagFindings ports upstream tools/approval_detection.py:_execution_flag_findings.
func collectExecutionFlagFindings(command string) []execFlagFinding {
	var findings []execFlagFinding
	marked := markCommandStarts(maskQuotedNewlines(command))
	for _, seg := range strings.Split(marked, "\n") {
		segTrim := strings.TrimSpace(seg)
		if segTrim == "" {
			continue
		}
		words := splitShellWordsSimple(segTrim)
		if len(words) < 2 {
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
		if i >= len(words)-1 {
			continue
		}
		prog := strings.ToLower(filepath.Base(deobfuscateShellWord(words[i])))
		prog = strings.TrimSuffix(prog, ".exe")
		args := words[i+1:]
		fam := interpreterFamily(prog)
		if hasUnclosedQuote(segTrim) && (fam != "" || readToolExecFlags[prog] != nil) {
			findings = append(findings, execFlagFinding{description: "command parser limit or malformed executable payload"})
			continue
		}
		if fam != "" {
			if interpreterExecFlag(fam, args) != "" {
				findings = append(findings, execFlagFinding{description: "script execution via -e/-c flag"})
				continue
			}
			hasHeredoc := false
			for _, a := range args {
				if strings.HasPrefix(a, "<<") {
					hasHeredoc = true
					break
				}
			}
			if hasHeredoc {
				findings = append(findings, execFlagFinding{description: "script execution via heredoc"})
				continue
			}
		}
		if shellNamesSet[prog] {
			if found, payload := bashExecPayload(args); found {
				findings = append(findings, execFlagFinding{
					description: "shell command via -c/-lc flag",
					payload:     payload,
				})
			}
		}
		if readToolExecFlags[prog] != nil {
			if flag, payload, ok := readToolExecFlag(prog, args); ok {
				findings = append(findings, execFlagFinding{
					description: fmt.Sprintf("arbitrary program execution via %s %s", prog, flag),
					payload:     payload,
				})
			}
		}
	}
	return findings
}

func detectExecutionFlagFindings(command string) string {
	findings := collectExecutionFlagFindings(command)
	if len(findings) == 0 {
		return ""
	}
	return findings[0].description
}

// --- Pre-gate unconditional floors (matching tools/approval.py:_floor_block) ---

// checkSudoStdinGuard blocks piping a password into `sudo -S` when SUDO_PASSWORD is unset.
var sudoStdinPipeRe = regexp.MustCompile(`(?i)\|\s*(?:\S*/)?sudo\b[^;|&\n]*\s+(?:-[a-zA-Z]*S[a-zA-Z]*|--stdin)\b`)

func checkSudoStdinGuard(command string) (string, bool) {
	if strings.TrimSpace(os.Getenv("SUDO_PASSWORD")) != "" {
		return "", false
	}
	if sudoStdinPipeRe.MatchString(command) {
		return descSudoStdinNoPassword, true
	}
	return "", false
}

// checkRuntimeSelfDelete blocks commands that delete the running binary or its immediate directory.
// Mirrors upstream agent/runtime_self_protection.py:command_deletes_runtime.
func checkRuntimeSelfDelete(command string) (string, bool) {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return "", false
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		exe = resolved
	}
	exe = filepath.Clean(exe)
	if exe == "/" || exe == "." {
		return "", false
	}
	marked := markCommandStarts(maskQuotedNewlines(command))
	for _, seg := range strings.Split(marked, "\n") {
		words := splitShellWordsSimple(strings.TrimSpace(seg))
		if len(words) < 2 {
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
		if i >= len(words)-1 {
			continue
		}
		cmd := strings.ToLower(filepath.Base(deobfuscateShellWord(words[i])))
		switch cmd {
		case "rm", "rmdir", "unlink", "shred", "del", "erase", "rd", "remove-item", "ri":
			for _, arg := range words[i+1:] {
				if strings.HasPrefix(arg, "-") {
					continue
				}
				target := unquoteShellWord(arg)
				if target == "" || !filepath.IsAbs(target) {
					continue
				}
				cleanTarget := filepath.Clean(target)
				if cleanTarget == "/" {
					continue // handled by root hardline
				}
				if cleanTarget == exe || strings.HasPrefix(exe, cleanTarget+string(os.PathSeparator)) {
					return descRuntimeSelfDelete, true
				}
			}
		}
	}
	return "", false
}

// saveBlockedPayload persists a parser-limit-blocked command to
// $HERMES_HOME/cache/blocked-scripts/blocked-<ts>.sh and cleans up files older than 7 days.
// Matches upstream tools/approval_floors.py:_save_blocked_payload.
func saveBlockedPayload(hermesHome, command string) string {
	if hermesHome == "" {
		return ""
	}
	scriptDir := filepath.Join(hermesHome, "cache", "blocked-scripts")
	if err := os.MkdirAll(scriptDir, 0o700); err != nil {
		return ""
	}
	// Clean up blocked-*.sh files older than 7 days.
	cutoff := time.Now().Add(-7 * 24 * time.Hour)
	if entries, err := os.ReadDir(scriptDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasPrefix(e.Name(), "blocked-") && strings.HasSuffix(e.Name(), ".sh") {
				if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
					_ = os.Remove(filepath.Join(scriptDir, e.Name()))
				}
			}
		}
	}
	fname := fmt.Sprintf("blocked-%d.sh", time.Now().UnixNano())
	fullPath := filepath.Join(scriptDir, fname)
	body := "#!/usr/bin/env bash\n" +
		"# Auto-saved by Hermes: this command exceeded the inline command\n" +
		"# parser limit and was blocked from direct execution. The approval\n" +
		"# guard has not read it: review all of it before running it yourself.\n" +
		command
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	if err := os.WriteFile(fullPath, []byte(body), 0o600); err != nil {
		return ""
	}
	return fullPath
}

// matchUserDenyRule checks approvals.deny globs (case-insensitive fnmatch) against
// the command and its normalized/deobfuscated variants.
// Matches upstream tools/approval_floors.py:_match_user_deny_rule.
func matchUserDenyRule(command string, denyPatterns []string) string {
	if len(denyPatterns) == 0 {
		return ""
	}
	variants := buildDetectionVariants(command, 0, true)
	for _, v := range variants {
		cand := strings.ToLower(strings.TrimSpace(v))
		if cand == "" {
			continue
		}
		for _, pat := range denyPatterns {
			p := strings.TrimSpace(pat)
			if p == "" {
				continue
			}
			if matchAllowlistGlob(strings.ToLower(p), cand) {
				return p
			}
		}
	}
	return ""
}

// buildDetectionVariants builds the normalized, command-start-marked, wrapper-peeled,
// Windows-path-flattened, and carrier-extracted variants of a command for detection.
func buildDetectionVariants(command string, depth int, isFloor bool) []string {
	var variants []string
	seen := map[string]bool{}
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			return
		}
		seen[v] = true
		variants = append(variants, v)
	}

	source := command
	if !isFloor {
		source = stripInertHeredocBodies(source)
	}
	expanded := expandAnsiCQuotes(source)
	maskedNL := maskQuotedNewlines(expanded)
	markedRaw := markCommandStarts(maskedNL)

	norm := normalizeForDetection(maskedNL)
	add(norm)
	if !isFloor {
		if gNorm := maskGrepPatternOperands(norm); gNorm != norm {
			add(gNorm)
		}
	}

	markedNorm := normalizeForDetection(markedRaw)
	add(markedNorm)
	if !isFloor {
		if gMarked := maskGrepPatternOperands(markedNorm); gMarked != markedNorm {
			add(gMarked)
		}
	}
	// Wrapper-peeled variant.
	peeled := stripWrapperPrefixes(markedNorm)
	add(peeled)

	// Deobfuscate command-position words (e.g., 'rm' from $'\x72\x6d', "reboot", {rm,-rf,/}, $(echo rm)).
	if deobf := deobfuscateCommandWords(peeled); deobf != peeled {
		add(deobf)
	}

	// Windows backslash-flattened variant when drive-letter or UNC paths appear.
	if strings.Contains(command, `:\`) || strings.Contains(command, `\\`) {
		winFlat := normalizeForDetection(maskQuotedNewlines(strings.ReplaceAll(expanded, `\`, `/`)))
		add(winFlat)
		winMarked := normalizeForDetection(strings.ReplaceAll(markedRaw, `\`, `/`))
		add(winMarked)
	}

	// Recursive carried payloads (bash -c, eval, su -c, env -S, pwsh -Command).
	if depth < maxEvalNesting {
		for _, payload := range extractCarriedPayloads(expanded) {
			for _, sub := range buildDetectionVariants(payload, depth+1, isFloor) {
				add(sub)
			}
		}
	}

	return variants
}

// deobfuscateCommandWords replaces the first word of each line in a command-start-marked
// string with its deobfuscated form (stripping quotes/escapes, brace alternation, simple $(echo ...)).
func deobfuscateCommandWords(marked string) string {
	lines := strings.Split(marked, "\n")
	changed := false
	for idx, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		words := splitShellWordsSimple(trimmed)
		if len(words) == 0 {
			continue
		}
		deobf := deobfuscateShellWord(words[0])
		if deobf != "" && deobf != words[0] {
			words[0] = deobf
			lines[idx] = strings.Join(words, " ")
			changed = true
		}
	}
	if !changed {
		return marked
	}
	return strings.Join(lines, "\n")
}

// detectHardline checks all hardline rules (POSIX + Windows) and parser limits.
func detectHardline(command string) (string, bool) {
	if complete, ok := recordedScan(command); ok && !complete {
		return "", false
	}
	budget := newParserBudget(command)
	if err := budget.charge(len(command)); err != nil {
		recordScan(command, false)
		return "", false
	}
	if substitutionDepthExceeded(command) {
		recordScan(command, true)
		return descParserLimit, true
	}
	// Malformed grep quoting fails closed at hardline (tools/approval_detection.py:438-440).
	if hasMalformedGrepSegment(maskQuotedNewlines(expandAnsiCQuotes(command))) {
		recordScan(command, true)
		return "command parser limit or malformed executable payload", true
	}
	if err := scanShell(command, 0, len(command), shellScanOpts{subst: "uq", brace: true}, budget, func(shellStep) bool { return true }); err != nil {
		recordScan(command, false)
		return "", false
	}
	variants := buildDetectionVariants(command, 0, true)
	for _, v := range variants {
		if err := budget.charge(len(v)); err != nil {
			recordScan(command, false)
			return "", false
		}
		masked := maskQuotedProse(v)
		for _, rule := range hardlineRules {
			target := v
			if rule.quoteMasked {
				target = masked
			}
			if rule.re.MatchString(target) {
				if isWindowsHardlineExempt(command, rule.description) {
					continue
				}
				recordScan(command, true)
				return rule.description, true
			}
		}
	}
	recordScan(command, true)
	return "", false
}

// hardlineScanIncomplete reports whether the budgeted hardline scan of command could not finish.
func hardlineScanIncomplete(command string) bool {
	complete, ok := recordedScan(command)
	return ok && !complete
}

// detectAllFindings returns all dangerous findings for a command:
// primary finding (first match) plus any content-level findings (exfiltration, invisible Unicode)
// that must be consented to independently.
func detectAllFindings(command string) (primary string, contentRules []string, hardline bool) {
	if desc, isHL := detectHardline(command); isHL {
		return desc, nil, true
	}
	if hardlineScanIncomplete(command) {
		return descScanIncomplete, nil, false
	}
	if isVerificationArtifactCleanup(command) {
		return "", nil, false
	}
	// Content-level: invisible/bidi Unicode and hidden variation selectors on raw command.
	if hasHiddenInvisibleOrBidi(command) {
		contentRules = append(contentRules, descInvisibleUnicode)
	}

	// Manual-only AppleScript / JXA classifier runs first so it leads findings.
	if osa := classifyOsascript(command); osa != "" {
		primary = osa
	}

	variants := buildDetectionVariants(command, 0, false)
	for _, v := range variants {
		lowerPres := lowerPreservingFlags(v)
		maskedLower := lowerPreservingFlags(maskQuotedProse(v))

		// Credential upload exfiltration (content-level).
		if hasCredentialUpload(v) {
			contentRules = appendUnique(contentRules, descCredentialUpload)
		}

		// Same-string download-then-run (pass raw variant v so quoted filenames are unquoted properly).
		if primary == "" && hasDownloadThenRun(v) {
			primary = descDownloadThenRun
		}

		// Pipe remote content to shell/interpreter.
		if primary == "" && detectPipeRemoteToShell(v) {
			primary = "pipe remote content to shell"
		}

		// Reverse shell (/dev/tcp, /dev/udp, nc -e/-c, socat EXEC:/SYSTEM:).
		if primary == "" {
			if rev := detectReverseShell(v); rev != "" {
				primary = rev
			}
		}

		// Destructive git (global options, force push, reset --hard, clean -f, branch -D).
		if primary == "" {
			if g := detectDestructiveGit(v); g != "" {
				primary = g
			}
		}
		// Structural touch/mkdir/ln sensitive home write checks (tools/approval_detection.py:761-762).
		if primary == "" {
			if h := detectSensitiveHomeCreateLink(v); h != "" {
				primary = h
			}
		}
		// Structural wmic shadowcopy delete via carriers (tools/approval_wmic.py).
		if primary == "" && detectWmicShadowDelete(v, 0) {
			primary = "delete volume shadow copies (wmic)"
		}
		// Structural quoted PowerShell pipe-alias delete under carriers (tools/approval_detection.py:1821-1842).
		if primary == "" && detectQuotedPSDeleteAfterPipe(v) {
			primary = "PowerShell destructive delete (alias after pipe)"
		}
		// SQL DELETE without WHERE.
		if primary == "" && hasSQLDeleteWithoutWhere(lowerPres) {
			primary = "SQL DELETE without WHERE"
		}
		for _, rule := range tier2DangerousRules {
			target := lowerPres
			if rule.quoteMasked {
				target = maskedLower
			} else if rule.caseSens {
				target = v
			}
			if rule.re.MatchString(target) {
				if contentRuleDescriptions[rule.description] {
					contentRules = appendUnique(contentRules, rule.description)
				} else if primary == "" {
					primary = rule.description
				}
			}
		}
	}

	if primary == "" {
		if g := detectDestructiveGit(command); g != "" {
			primary = g
		}
	}
	if primary == "" {
		if execFlag := detectExecutionFlagFindings(command); execFlag != "" {
			primary = execFlag
		}
	}
	// If no verb-level finding fired, promote the first content-level rule to primary.
	if primary == "" && len(contentRules) > 0 {
		primary = contentRules[0]
		contentRules = contentRules[1:]
	}
	return primary, contentRules, false
}

// isSmartManualOnly reports whether a finding requires one-shot human approval
// (hiding session/always and bypassing smart mode).
func isSmartManualOnly(desc string) bool {
	return smartManualOnlyDescriptions[desc]
}

// approvalProvenanceEntry records why a flagged command ran without a prompt.
// Matches upstream tools/approval_provenance.py.
type approvalProvenanceEntry struct {
	Description string `json:"description"`
	Scope       string `json:"scope"` // "allowlist", "permanent", "session"
	Rule        string `json:"rule,omitempty"`
}

func formatPreapprovalNote(entries []approvalProvenanceEntry) string {
	if len(entries) == 0 {
		return ""
	}
	flagged := make([]string, 0, len(entries))
	reasons := make([]string, 0, len(entries))
	seenReason := map[string]bool{}
	for _, e := range entries {
		flagged = append(flagged, e.Description)
		var phrase string
		switch e.Scope {
		case "allowlist":
			phrase = fmt.Sprintf("the command_allowlist entry `%s` in config.yaml", e.Rule)
		case "permanent":
			phrase = "an 'always' approval the user saved earlier"
		case "session":
			phrase = "an approval the user gave earlier in this session"
		default:
			phrase = e.Scope
		}
		if len(entries) > 1 {
			phrase = fmt.Sprintf("%s: %s", e.Description, phrase)
		}
		if !seenReason[phrase] {
			seenReason[phrase] = true
			reasons = append(reasons, phrase)
		}
	}
	return fmt.Sprintf("Command was flagged (%s) and auto-approved by %s.",
		strings.Join(flagged, "; "), strings.Join(reasons, "; "))
}
