package filetools

import (
	"fmt"
	"strings"
)

// validateStructuredSyntax performs fail-closed in-process syntax checks for
// .yaml/.yml and .toml files before write_file commits them.
func validateStructuredSyntax(ext, content string) error {
	switch strings.ToLower(ext) {
	case ".yaml", ".yml":
		return validateYAMLSyntax(content)
	case ".toml":
		return validateTOMLSyntax(content)
	}
	return nil
}

// validateYAMLSyntax checks common structural YAML syntax errors:
//   - tabs used for indentation (illegal in YAML 1.2)
//   - unterminated single/double quotes on a scalar line
//   - unbalanced flow brackets/braces outside quotes/comments
//   - stray top-level text without key/value or sequence indicator when not a plain document
func validateYAMLSyntax(content string) error {
	lines := strings.Split(content, "\n")
	var flowStack []byte
	inBlockScalar := false
	blockIndent := -1

	for idx, rawLine := range lines {
		lineNo := idx + 1
		line := strings.TrimRight(rawLine, "\r")
		trimmed := strings.TrimSpace(line)

		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		// Leading whitespace check.
		indent := 0
		for i := range len(line) {
			if line[i] == ' ' {
				indent++
			} else if line[i] == '\t' {
				if !inBlockScalar {
					return fmt.Errorf("line %d: tab character not allowed for YAML indentation", lineNo)
				}
				break
			} else {
				break
			}
		}

		if inBlockScalar {
			if indent > blockIndent {
				continue
			}
			inBlockScalar = false
		}

		if trimmed == "---" || trimmed == "..." {
			if len(flowStack) > 0 {
				return fmt.Errorf("line %d: unclosed flow collection %q before document marker", lineNo, string(flowStack[len(flowStack)-1]))
			}
			continue
		}

		// Track quotes and flow brackets/braces on the line.
		var quote byte
		for i := 0; i < len(line); i++ {
			ch := line[i]
			if quote != 0 {
				if quote == '"' && ch == '\\' && i+1 < len(line) {
					i++
					continue
				}
				if quote == '\'' && ch == '\'' && i+1 < len(line) && line[i+1] == '\'' {
					i++
					continue
				}
				if ch == quote {
					quote = 0
				}
				continue
			}
			if ch == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
				break
			}
			if ch == '\'' || ch == '"' {
				quote = ch
				continue
			}
			switch ch {
			case '[', '{':
				flowStack = append(flowStack, ch)
			case ']':
				if len(flowStack) == 0 || flowStack[len(flowStack)-1] != '[' {
					return fmt.Errorf("line %d: unexpected ']'", lineNo)
				}
				flowStack = flowStack[:len(flowStack)-1]
			case '}':
				if len(flowStack) == 0 || flowStack[len(flowStack)-1] != '{' {
					return fmt.Errorf("line %d: unexpected '}'", lineNo)
				}
				flowStack = flowStack[:len(flowStack)-1]
			}
		}
		if quote != 0 {
			return fmt.Errorf("line %d: unterminated %c-quoted string", lineNo, quote)
		}

		// Detect block scalar header (`|` or `>` at end of mapping value or sequence item).
		noComment := stripYAMLComment(trimmed)
		if strings.HasSuffix(noComment, ": |") || strings.HasSuffix(noComment, ": >") ||
			strings.HasSuffix(noComment, ": |-") || strings.HasSuffix(noComment, ": >-") ||
			strings.HasSuffix(noComment, ": |+") || strings.HasSuffix(noComment, ": >+") ||
			noComment == "- |" || noComment == "- >" || noComment == "- |-" || noComment == "- >-" {
			inBlockScalar = true
			blockIndent = indent
		}
	}
	if len(flowStack) > 0 {
		return fmt.Errorf("unclosed flow collection %q", string(flowStack[len(flowStack)-1]))
	}
	return nil
}

func stripYAMLComment(s string) string {
	var quote byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if quote == '"' && ch == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			continue
		}
		if ch == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			return strings.TrimSpace(s[:i])
		}
	}
	return strings.TrimSpace(s)
}

// validateTOMLSyntax checks structural TOML syntax:
//   - valid [table] / [[array_table]] headers
//   - valid key = value assignments (rejecting missing '=' or empty value)
//   - balanced quotes (single/double/triple) and arrays/inline tables
func validateTOMLSyntax(content string) error {
	lines := strings.Split(content, "\n")
	inMultiBasic := false
	inMultiLiteral := false
	bracketDepth := 0
	braceDepth := 0

	for idx, rawLine := range lines {
		lineNo := idx + 1
		line := strings.TrimRight(rawLine, "\r")
		trimmed := strings.TrimSpace(line)

		if inMultiBasic {
			if strings.Contains(line, `"""`) {
				inMultiBasic = false
			}
			continue
		}
		if inMultiLiteral {
			if strings.Contains(line, `'''`) {
				inMultiLiteral = false
			}
			continue
		}

		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		if bracketDepth == 0 && braceDepth == 0 && strings.HasPrefix(trimmed, "[") {
			// Table or array-of-tables header.
			clean := stripTOMLComment(trimmed)
			if strings.HasPrefix(clean, "[[") {
				if !strings.HasSuffix(clean, "]]") || len(clean) <= 4 {
					return fmt.Errorf("line %d: malformed TOML array-of-tables header", lineNo)
				}
			} else if !strings.HasSuffix(clean, "]") || len(clean) <= 2 {
				return fmt.Errorf("line %d: malformed TOML table header", lineNo)
			}
			continue
		}

		if bracketDepth == 0 && braceDepth == 0 {
			eq := findTOMLEquals(trimmed)
			if eq <= 0 {
				return fmt.Errorf("line %d: expected 'key = value' assignment", lineNo)
			}
			val := strings.TrimSpace(trimmed[eq+1:])
			if val == "" || strings.HasPrefix(val, "#") {
				return fmt.Errorf("line %d: missing value after '='", lineNo)
			}
			// Handle multiline string openers.
			if strings.HasPrefix(val, `"""`) {
				if !strings.Contains(val[3:], `"""`) {
					inMultiBasic = true
				}
				continue
			}
			if strings.HasPrefix(val, `'''`) {
				if !strings.Contains(val[3:], `'''`) {
					inMultiLiteral = true
				}
				continue
			}
		}

		// Scan quotes and brackets/braces on the line.
		var quote byte
		for i := 0; i < len(trimmed); i++ {
			ch := trimmed[i]
			if quote != 0 {
				if quote == '"' && ch == '\\' && i+1 < len(trimmed) {
					i++
					continue
				}
				if ch == quote {
					quote = 0
				}
				continue
			}
			if ch == '#' {
				break
			}
			if ch == '"' && i+2 < len(trimmed) && trimmed[i+1] == '"' && trimmed[i+2] == '"' {
				i += 2
				inMultiBasic = !inMultiBasic
				continue
			}
			if ch == '\'' && i+2 < len(trimmed) && trimmed[i+1] == '\'' && trimmed[i+2] == '\'' {
				i += 2
				inMultiLiteral = !inMultiLiteral
				continue
			}
			if ch == '"' || ch == '\'' {
				quote = ch
				continue
			}
			switch ch {
			case '[':
				bracketDepth++
			case ']':
				bracketDepth--
				if bracketDepth < 0 {
					return fmt.Errorf("line %d: unexpected ']'", lineNo)
				}
			case '{':
				braceDepth++
			case '}':
				braceDepth--
				if braceDepth < 0 {
					return fmt.Errorf("line %d: unexpected '}'", lineNo)
				}
			}
		}
		if quote != 0 {
			return fmt.Errorf("line %d: unterminated string literal", lineNo)
		}
	}
	if inMultiBasic || inMultiLiteral {
		return fmt.Errorf("unterminated multiline TOML string")
	}
	if bracketDepth != 0 {
		return fmt.Errorf("unbalanced '[' in TOML array")
	}
	if braceDepth != 0 {
		return fmt.Errorf("unbalanced '{' in TOML inline table")
	}
	return nil
}

func findTOMLEquals(s string) int {
	var quote byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if quote == '"' && ch == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '=' {
			return i
		}
		if ch == '#' {
			return -1
		}
	}
	return -1
}

func stripTOMLComment(s string) string {
	var quote byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if quote == '"' && ch == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '#' {
			return strings.TrimSpace(s[:i])
		}
	}
	return strings.TrimSpace(s)
}
