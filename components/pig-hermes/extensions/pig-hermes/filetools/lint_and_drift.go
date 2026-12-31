package filetools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// autocorrectEscapeDrift attempts to repair LLM escape-drift in patch old_string / new_string
// (e.g. doubled backslashes `\\n`, `\\t`, spurious `\"` / `\'` escapes) when exact/fuzzy match
// fails. Matches upstream tools/escape_drift_autocorrect.py.
func autocorrectEscapeDrift(content, oldStr, newStr string) (fixedOld, fixedNew string, corrected bool) {
	if oldStr == "" || strings.Contains(content, oldStr) {
		return oldStr, newStr, false
	}
	// Candidate 1: unescape doubled backslashes + spurious quote escapes.
	candOld := unescapeDriftString(oldStr)
	if candOld != oldStr && strings.Contains(content, candOld) {
		return candOld, unescapeDriftString(newStr), true
	}
	// Candidate 2: only unescape spurious quote escapes (\" -> ", \' -> ').
	candOld2 := strings.ReplaceAll(strings.ReplaceAll(oldStr, `\"`, `"`), `\'`, `'`)
	if candOld2 != oldStr && strings.Contains(content, candOld2) {
		candNew2 := strings.ReplaceAll(strings.ReplaceAll(newStr, `\"`, `"`), `\'`, `'`)
		return candOld2, candNew2, true
	}
	return oldStr, newStr, false
}

func unescapeDriftString(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			switch s[i+1] {
			case '\\':
				b.WriteByte('\\')
				i++
				continue
			case '"':
				b.WriteByte('"')
				i++
				continue
			case '\'':
				b.WriteByte('\'')
				i++
				continue
			case 'n':
				b.WriteByte('\n')
				i++
				continue
			case 't':
				b.WriteByte('\t')
				i++
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// runPostWriteLint performs fast post-write/patch syntax & lint checks on the written file.
// In-process for .json/.yaml/.yml/.toml; optional local linters for .py/.go/.js/.ts/.rs.
// Matches upstream tools/builtin/files/lint.py (`Linter.check` + `Linter.delta`).
func runPostWriteLint(absPath, content string) string {
	return runPostWriteLintDelta(absPath, nil, content)
}

// runPostWriteLintDelta checks postContent and, when preContent != nil, filters out
// identical pre-existing lint error lines so edits introducing no new errors report a
// concise pre-existing notice instead of flooding repeated diagnostics.
func runPostWriteLintDelta(absPath string, preContent *string, postContent string) string {
	lang, postErr := checkSyntaxLint(absPath, postContent, absPath)
	if postErr == "" {
		return ""
	}
	if preContent == nil {
		return fmt.Sprintf("Lint warning (%s): %s", lang, postErr)
	}
	_, preErr := checkSyntaxLintWithContent(absPath, *preContent)
	if preErr == "" {
		return fmt.Sprintf("Lint warning (%s): %s", lang, postErr)
	}
	preLines := make(map[string]bool)
	for _, ln := range strings.Split(preErr, "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			preLines[t] = true
		}
	}
	var newLines []string
	for _, ln := range strings.Split(postErr, "\n") {
		t := strings.TrimSpace(ln)
		if t != "" && !preLines[t] {
			newLines = append(newLines, ln)
		}
	}
	if len(newLines) == 0 {
		return fmt.Sprintf("Lint warning (%s): Pre-existing lint errors — this edit didn't introduce new ones but the file is still broken.", lang)
	}
	return fmt.Sprintf("Lint warning (%s): New lint errors introduced by this edit (pre-existing errors filtered out):\n%s", lang, strings.Join(newLines, "\n"))
}

func checkSyntaxLintWithContent(displayPath, content string) (string, string) {
	ext := strings.ToLower(filepath.Ext(displayPath))
	switch ext {
	case ".json", ".yaml", ".yml", ".toml":
		return checkSyntaxLint(displayPath, content, displayPath)
	case ".py", ".go", ".js", ".ts", ".rs":
		f, err := os.CreateTemp("", "hermes-prelint-*"+ext)
		if err != nil {
			return "", ""
		}
		tmpPath := f.Name()
		_, _ = f.WriteString(content)
		_ = f.Close()
		defer func() { _ = os.Remove(tmpPath) }()
		lang, out := checkSyntaxLint(displayPath, content, tmpPath)
		if out != "" && displayPath != "" {
			out = strings.ReplaceAll(out, tmpPath, displayPath)
			out = strings.ReplaceAll(out, filepath.Base(tmpPath), filepath.Base(displayPath))
		}
		return lang, out
	default:
		return "", ""
	}
}

func checkSyntaxLint(displayPath, content, filePath string) (string, string) {
	ext := strings.ToLower(filepath.Ext(displayPath))
	switch ext {
	case ".json":
		var js any
		if err := json.Unmarshal([]byte(content), &js); err != nil {
			return "json", err.Error()
		}
		return "json", ""
	case ".yaml", ".yml", ".toml":
		if err := validateStructuredSyntax(ext, content); err != nil {
			return strings.TrimPrefix(ext, "."), err.Error()
		}
		return strings.TrimPrefix(ext, "."), ""
	case ".py":
		py, err := exec.LookPath("python3")
		if err != nil {
			return "python", ""
		}
		if out, err := runLinterCommand(py, "-m", "py_compile", filePath); err != nil {
			return "python", nonEmptyLintOut(out, err)
		}
		return "python", ""
	case ".js":
		nodeBin, err := exec.LookPath("node")
		if err != nil {
			return "js", ""
		}
		if out, err := runLinterCommand(nodeBin, "--check", filePath); err != nil {
			if msg := nonEmptyLintOut(out, err); msg != "" {
				return "js", msg
			}
		}
		return "js", ""
	case ".ts":
		if hasAncestorTSConfig(displayPath) {
			return "ts", ""
		}
		npxBin, err := exec.LookPath("npx")
		if err != nil {
			return "ts", ""
		}
		if out, err := runLinterCommand(npxBin, "--no-install", "tsc", "--noEmit", filePath); err != nil {
			msg := strings.TrimSpace(out)
			if msg != "" && !looksLikeLinterUnusable("npx", msg) {
				return "ts", msg
			}
		}
		return "ts", ""
	case ".go":
		if gofmt, err := exec.LookPath("gofmt"); err == nil {
			if out, err := runLinterCommand(gofmt, "-e", filePath); err != nil {
				if msg := strings.TrimSpace(out); msg != "" {
					return "go", msg
				}
			}
		}
		if goBin, err := exec.LookPath("go"); err == nil && filePath == displayPath {
			if out, err := runLinterCommand(goBin, "vet", filePath); err != nil {
				msg := strings.TrimSpace(out)
				if msg != "" && !looksLikeLinterUnusable("go", msg) {
					return "go", msg
				}
			}
		}
		return "go", ""
	case ".rs":
		if rustfmt, err := exec.LookPath("rustfmt"); err == nil {
			if out, err := runLinterCommand(rustfmt, "--check", filePath); err != nil {
				msg := strings.TrimSpace(out)
				if msg != "" && !looksLikeLinterUnusable("rustfmt", msg) {
					return "rs", msg
				}
			}
		}
		return "rs", ""
	}
	return "", ""
}

func runLinterCommand(bin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func nonEmptyLintOut(out string, err error) string {
	msg := strings.TrimSpace(out)
	if msg == "" && err != nil {
		msg = err.Error()
	}
	return msg
}

func hasAncestorTSConfig(absPath string) bool {
	if strings.TrimSpace(absPath) == "" {
		return false
	}
	dir := filepath.Dir(absPath)
	for {
		if _, err := os.Stat(filepath.Join(dir, "tsconfig.json")); err == nil {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

func looksLikeLinterUnusable(baseCmd, output string) bool {
	lower := strings.ToLower(output)
	var patterns []string
	switch baseCmd {
	case "npx":
		patterns = []string{
			"this is not the tsc command you are looking for",
			"could not determine executable to run",
			"not found in npm registry",
		}
	case "rustfmt":
		patterns = []string{
			"no input filename given",
			"error: not a workspace",
		}
	case "go":
		patterns = []string{
			"cannot find package",
			"go: cannot find main module",
		}
	}
	for _, p := range patterns {
		if strings.Contains(lower, p) {
			return true
		}
	}
	return false
}
