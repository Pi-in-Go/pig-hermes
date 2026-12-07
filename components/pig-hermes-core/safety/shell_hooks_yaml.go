package safety

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

// ParseHooksYAMLFromConfigFile extracts the `hooks:` mapping from a Hermes config.yaml
// file without external YAML dependencies, supporting both list-of-strings and
// list-of-maps (`command`, `matcher`, `timeout`, `fail_closed`) under each event key.
func ParseHooksYAMLFromConfigFile(configPath string) map[string]any {
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return nil
	}
	return ParseHooksYAML(string(raw))
}

// ParseHooksYAML parses the `hooks:` top-level section from a Hermes config.yaml string.
func ParseHooksYAML(content string) map[string]any {
	out := make(map[string]any)
	inHooks := false
	hooksIndent := -1
	currentEvent := ""
	eventIndent := -1
	var currentList []any
	var currentMap map[string]any
	itemIndent := -1

	flushMap := func() {
		if currentMap != nil {
			currentList = append(currentList, currentMap)
			currentMap = nil
		}
	}
	flushEvent := func() {
		flushMap()
		if currentEvent != "" {
			out[currentEvent] = currentList
			currentEvent = ""
			currentList = nil
		}
	}

	unquote := func(s string) string {
		s = strings.TrimSpace(s)
		if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
			return s[1 : len(s)-1]
		}
		return s
	}

	parseScalar := func(s string) any {
		s = strings.TrimSpace(s)
		if s == "true" || s == "True" {
			return true
		}
		if s == "false" || s == "False" {
			return false
		}
		if n, err := strconv.Atoi(s); err == nil {
			return n
		}
		return unquote(s)
	}

	sc := bufio.NewScanner(strings.NewReader(content))
	for sc.Scan() {
		rawLine := sc.Text()
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(rawLine) - len(strings.TrimLeft(rawLine, " "))

		if !inHooks {
			if indent == 0 && (trimmed == "hooks:" || strings.HasPrefix(trimmed, "hooks: ")) {
				inHooks = true
				hooksIndent = indent
			}
			continue
		}
		if indent <= hooksIndent {
			flushEvent()
			inHooks = false
			continue
		}

		// List item under currentEvent.
		if currentEvent != "" && strings.HasPrefix(trimmed, "- ") {
			flushMap()
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "- "))
			itemIndent = indent
			if k, v, ok := strings.Cut(rest, ":"); ok && !strings.HasPrefix(rest, "\"") && !strings.HasPrefix(rest, "'") && !strings.HasPrefix(rest, "/") {
				currentMap = map[string]any{
					strings.TrimSpace(k): parseScalar(v),
				}
			} else {
				currentList = append(currentList, unquote(rest))
			}
			continue
		}

		// Continuation key: value inside a map list item.
		if currentMap != nil && indent > itemIndent {
			if k, v, ok := strings.Cut(trimmed, ":"); ok {
				currentMap[strings.TrimSpace(k)] = parseScalar(v)
				continue
			}
		}

		// New event key directly under hooks:.
		if eventIndent == -1 || indent <= eventIndent {
			flushEvent()
			if k, _, ok := strings.Cut(trimmed, ":"); ok {
				currentEvent = strings.TrimSpace(k)
				eventIndent = indent
				currentList = nil
				itemIndent = -1
			}
		}
	}
	flushEvent()
	if len(out) == 0 {
		return nil
	}
	return out
}
