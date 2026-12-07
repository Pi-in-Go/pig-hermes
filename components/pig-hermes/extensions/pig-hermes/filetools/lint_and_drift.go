package filetools

import (
	"context"
	"encoding/json"
	"fmt"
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
// In-process for .json/.yaml/.yml/.toml; optional local linter for .py (py_compile) / .go (gofmt).
// Returns a concise diagnostic string (or "" when clean).
// Matches upstream tools/file_operations_lint.py.
func runPostWriteLint(absPath, content string) string {
	ext := strings.ToLower(filepath.Ext(absPath))
	switch ext {
	case ".json":
		var js any
		if err := json.Unmarshal([]byte(content), &js); err != nil {
			return fmt.Sprintf("Lint warning (json): %v", err)
		}
		return ""
	case ".yaml", ".yml", ".toml":
		if err := validateStructuredSyntax(ext, content); err != nil {
			return fmt.Sprintf("Lint warning (%s): %v", strings.TrimPrefix(ext, "."), err)
		}
		return ""
	case ".py":
		py, err := exec.LookPath("python3")
		if err != nil {
			return ""
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, py, "-m", "py_compile", absPath)
		if out, err := cmd.CombinedOutput(); err != nil {
			msg := strings.TrimSpace(string(out))
			if msg == "" {
				msg = err.Error()
			}
			return fmt.Sprintf("Lint warning (python): %s", msg)
		}
		return ""
	case ".go":
		gofmt, err := exec.LookPath("gofmt")
		if err != nil {
			return ""
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, gofmt, "-e", absPath)
		if out, err := cmd.CombinedOutput(); err != nil {
			msg := strings.TrimSpace(string(out))
			if msg != "" {
				return fmt.Sprintf("Lint warning (go): %s", msg)
			}
		}
		return ""
	}
	return ""
}
