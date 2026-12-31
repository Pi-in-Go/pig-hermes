// Package toolpolicy implements Hermes Agent's per-tool approval policy
// (approvals.tools in config.yaml): tool/glob rules mapped to allow, ask or
// deny, optionally narrowed to one argument value glob.
package toolpolicy

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Rule is one parsed approvals.tools entry.
type Rule struct {
	Key   string
	Tool  string
	Verb  string
	Arg   string
	Value string
}

var (
	verbStrictness = map[string]int{"allow": 0, "ask": 1, "deny": 2}
	targetedRuleRe = regexp.MustCompile(`^([^()=]+)\(([A-Za-z_]\w*)=(.*)\)$`)
	addrTokenRe    = regexp.MustCompile(`[^\s<>,;:"()\[\]]+`)
	cfwsRe         = regexp.MustCompile(`\s+`)
	addrPunctRe    = regexp.MustCompile(` ?([@.]) ?`)
)

// ParseRules parses flattened approvals.tools entries (key -> allow|ask|deny).
// Rule keys are "tool" or "tool(argument=glob)".
func ParseRules(raw map[string]string) ([]Rule, error) {
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	rules := make([]Rule, 0, len(keys))
	for _, key := range keys {
		value := raw[key]
		verb := strings.ToLower(strings.TrimSpace(value))
		if _, ok := verbStrictness[verb]; !ok {
			return nil, fmt.Errorf("approvals.tools[%q] = %q is not one of allow/ask/deny", key, value)
		}
		text := strings.TrimSpace(key)
		if text == "" {
			return nil, fmt.Errorf("approvals.tools has an empty rule key")
		}
		if !strings.ContainsAny(text, "()") {
			if err := validateGlob(text); err != nil {
				return nil, fmt.Errorf("approvals.tools rule %q is not a valid glob: %v", key, err)
			}
			rules = append(rules, Rule{Key: text, Tool: strings.ToLower(text), Verb: verb})
			continue
		}
		m := targetedRuleRe.FindStringSubmatch(text)
		if m == nil || strings.TrimSpace(m[1]) == "" {
			return nil, fmt.Errorf("approvals.tools rule %q is not 'tool' or 'tool(argument=glob)'", key)
		}
		tool := strings.ToLower(strings.TrimSpace(m[1]))
		valueGlob := strings.ToLower(strings.TrimSpace(m[3]))
		if err := validateGlob(tool); err != nil {
			return nil, fmt.Errorf("approvals.tools rule %q has invalid tool glob: %v", key, err)
		}
		if err := validateGlob(valueGlob); err != nil {
			return nil, fmt.Errorf("approvals.tools rule %q has invalid value glob: %v", key, err)
		}
		rules = append(rules, Rule{
			Key:   text,
			Tool:  tool,
			Verb:  verb,
			Arg:   strings.TrimSpace(m[2]),
			Value: valueGlob,
		})
	}
	return rules, nil
}

// Evaluate returns the strictest matching verb ("allow", "ask", "deny", or ""
// when no rule matches), the rules carrying that verb, and every matching rule.
func Evaluate(rules []Rule, toolName string, args map[string]any) (string, []Rule, []Rule) {
	if len(rules) == 0 {
		return "", nil, nil
	}
	names := toolNameVariants(toolName)
	var matched []Rule
	for _, rule := range rules {
		for _, name := range names {
			if rule.matches(name, args) {
				matched = append(matched, rule)
				break
			}
		}
	}
	if len(matched) == 0 {
		return "", nil, nil
	}
	strictest := 0
	for _, rule := range matched {
		if verbStrictness[rule.Verb] > strictest {
			strictest = verbStrictness[rule.Verb]
		}
	}
	var deciding []Rule
	for _, rule := range matched {
		if verbStrictness[rule.Verb] == strictest {
			deciding = append(deciding, rule)
		}
	}
	if len(deciding) == 0 {
		return "", nil, matched
	}
	return deciding[0].Verb, deciding, matched
}

// Explain returns a dry-run preview payload for `hermes approvals test`.
func Explain(rules []Rule, toolName string, args map[string]any) map[string]any {
	verb, deciding, matched := Evaluate(rules, toolName, args)
	verdict := verb
	detail := ""
	switch verdict {
	case "":
		verdict = "allow"
		detail = "runs without an approvals.tools prompt (other guards still apply)"
	case "allow":
		detail = "runs without an approvals.tools prompt (other guards still apply)"
	case "ask":
		detail = "asks a person every time; a session/always answer covers only these exact arguments"
	case "deny":
		detail = "blocked, even under --yolo or approvals.mode: off"
	}
	decidingKeys := make([]string, 0, len(deciding))
	for _, r := range deciding {
		decidingKeys = append(decidingKeys, r.Key)
	}
	matchedList := make([]map[string]any, 0, len(matched))
	for _, r := range matched {
		matchedList = append(matchedList, map[string]any{"rule": r.Key, "verb": r.Verb})
	}
	return map[string]any{
		"tool":           toolName,
		"verdict":        verdict,
		"deciding_rules": decidingKeys,
		"matched":        matchedList,
		"detail":         detail,
	}
}

func (r Rule) matches(toolName string, args map[string]any) bool {
	if !globMatch(r.Tool, strings.ToLower(toolName)) {
		return false
	}
	if r.Arg == "" {
		return true
	}
	var raw any
	if args != nil {
		raw = args[r.Arg]
	}
	if strings.EqualFold(toolName, "send_message") && r.Arg == "action" {
		raw = sendMessageAction(raw)
	}
	for _, text := range argTexts(raw) {
		if globMatch(r.Value, strings.ToLower(text)) {
			return true
		}
	}
	return false
}

func toolNameVariants(name string) []string {
	out := []string{name}
	if strings.HasPrefix(name, "mcp__") {
		out = append(out, strings.Replace(name, "mcp__", "mcp_", 1))
	}
	return out
}

func sendMessageAction(raw any) string {
	s, _ := raw.(string)
	switch s {
	case "list", "react", "unreact":
		return s
	default:
		return "send"
	}
}

func argTexts(raw any) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	var visit func(v any, depth int)
	visit = func(v any, depth int) {
		if depth > 8 {
			return
		}
		switch x := v.(type) {
		case nil:
			add("")
		case string:
			for _, t := range stringTexts(x) {
				add(t)
			}
		case []any:
			for _, item := range x {
				visit(item, depth+1)
			}
		case []string:
			for _, item := range x {
				visit(item, depth+1)
			}
		case map[string]any:
			for _, item := range x {
				visit(item, depth+1)
			}
		default:
			if raw, err := json.Marshal(x); err == nil {
				add(string(raw))
			}
			add(fmt.Sprint(x))
		}
	}
	visit(raw, 0)
	return out
}

func stringTexts(text string) []string {
	out := []string{text}
	stripped := strings.TrimSpace(text)
	if stripped != text {
		out = append(out, stripped)
	}
	if strings.Contains(text, "@") {
		for _, source := range []string{text, withoutCFWS(text)} {
			for _, match := range addrTokenRe.FindAllString(source, -1) {
				if strings.Contains(match, "@") && match != stripped {
					out = append(out, match)
				}
			}
		}
	}
	if strings.ContainsAny(text, ",;") {
		for _, item := range regexp.MustCompile(`[,;]`).Split(text, -1) {
			item = strings.TrimSpace(item)
			if item != "" && item != stripped {
				out = append(out, item)
			}
		}
	}
	return out
}

// withoutCFWS drops RFC 5322 comments and whitespace around @ and . in linear time.
func withoutCFWS(text string) string {
	if strings.Contains(text, "(") {
		var out []byte
		depth := 0
		quoted := false
		escaped := false
		for i := 0; i < len(text); i++ {
			ch := text[i]
			switch {
			case escaped || ch == '\\':
				escaped = !escaped
				if depth == 0 {
					out = append(out, ch)
				}
			case quoted:
				out = append(out, ch)
				if ch == '"' {
					quoted = false
				}
			case ch == '(':
				depth++
				if depth == 1 {
					out = append(out, ' ')
				}
			case ch == ')' && depth > 0:
				depth--
			case depth == 0:
				out = append(out, ch)
				if ch == '"' {
					quoted = true
				}
			}
		}
		text = string(out)
	}
	text = addrPunctRe.ReplaceAllString(cfwsRe.ReplaceAllString(text, " "), "$1")
	return text
}

func validateGlob(pattern string) error {
	_, err := globRegexp(pattern)
	return err
}

func globMatch(pattern, text string) bool {
	re, err := globRegexp(pattern)
	if err != nil {
		return false
	}
	return re.MatchString(text)
}

func globRegexp(pattern string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch c {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		case '[':
			j := i + 1
			if j < len(pattern) && (pattern[j] == '!' || pattern[j] == '^') {
				j++
			}
			if j < len(pattern) && pattern[j] == ']' {
				j++
			}
			for j < len(pattern) && pattern[j] != ']' {
				j++
			}
			if j >= len(pattern) {
				return nil, fmt.Errorf("unterminated character class in %q", pattern)
			}
			class := pattern[i : j+1]
			if strings.HasPrefix(class, "[!") {
				class = "[^" + class[2:]
			}
			b.WriteString(class)
			i = j
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}
