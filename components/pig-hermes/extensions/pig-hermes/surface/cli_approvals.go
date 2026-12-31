package surface

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Pi-in-Go/PiG/extensions/sdk/clihook"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/toolpolicy"
)

func runApprovalsSubcommand(env clihook.Env, args []string) int {
	out := envOut(env)
	errOut := envErr(env)
	p := paths.ResolveProfilePaths("")
	cfg, err := config.Load(p.ConfigFile, p.EnvFile)
	if err != nil {
		fmt.Fprintf(errOut, "error: load config: %v\n", err)
		return 1
	}
	action := "list"
	var rest []string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action = strings.ToLower(strings.TrimSpace(args[0]))
		rest = args[1:]
	} else {
		rest = args
	}
	asJSON := false
	filtered := rest[:0]
	for _, arg := range rest {
		if arg == "--json" {
			asJSON = true
			continue
		}
		filtered = append(filtered, arg)
	}
	rest = filtered

	rules, parseErr := toolpolicy.ParseRules(cfg.ApprovalTools)
	switch action {
	case "list", "ls", "status":
		if parseErr != nil {
			if asJSON {
				writeCLIApprovalsJSON(env, map[string]any{"ok": false, "error": parseErr.Error()})
				return 1
			}
			fmt.Fprintf(errOut, "error: %v\n", parseErr)
			return 1
		}
		if asJSON {
			list := make([]map[string]any, 0, len(rules))
			for _, r := range rules {
				list = append(list, map[string]any{"rule": r.Key, "tool": r.Tool, "verb": r.Verb, "arg": r.Arg, "value": r.Value})
			}
			writeCLIApprovalsJSON(env, map[string]any{"ok": true, "rules": list, "count": len(list)})
			return 0
		}
		if len(rules) == 0 {
			fmt.Fprintln(out, "No approvals.tools rules configured (default: allow, other guards still apply).")
			return 0
		}
		fmt.Fprintln(out, "approvals.tools rules:")
		for _, r := range rules {
			fmt.Fprintf(out, "  %-36s %s\n", r.Key, r.Verb)
		}
		return 0

	case "test", "check":
		if len(rest) < 1 {
			fmt.Fprintln(errOut, "usage: hermes approvals test <tool> [json-args | key=value ...]")
			return 2
		}
		toolName := rest[0]
		argMap := map[string]any{}
		if len(rest) > 1 {
			joined := strings.TrimSpace(strings.Join(rest[1:], " "))
			if strings.HasPrefix(joined, "{") {
				if err := json.Unmarshal([]byte(joined), &argMap); err != nil {
					fmt.Fprintf(errOut, "error: invalid JSON arguments: %v\n", err)
					return 2
				}
			} else {
				for _, kv := range rest[1:] {
					k, v, ok := strings.Cut(kv, "=")
					if !ok || strings.TrimSpace(k) == "" {
						fmt.Fprintf(errOut, "error: argument %q must be key=value or a JSON object\n", kv)
						return 2
					}
					argMap[strings.TrimSpace(k)] = v
				}
			}
		}
		if parseErr != nil {
			payload := map[string]any{
				"tool":           toolName,
				"invocation":     toolName + " " + strings.TrimSpace(strings.Join(rest[1:], " ")),
				"verdict":        "deny",
				"deciding_rules": []string{},
				"matched":        []any{},
				"detail":         "approvals.tools unusable: " + parseErr.Error(),
			}
			if asJSON {
				writeCLIApprovalsJSON(env, payload)
				return 0
			}
			fmt.Fprintf(out, "Tool: %s\nVerdict: deny\nDetail: %s\n", toolName, payload["detail"])
			return 0
		}
		payload := toolpolicy.Explain(rules, toolName, argMap)
		if asJSON {
			writeCLIApprovalsJSON(env, payload)
			return 0
		}
		fmt.Fprintf(out, "Tool: %s\nVerdict: %s\n", toolName, payload["verdict"])
		if reqs, ok := payload["matched"].([]map[string]any); ok && len(reqs) > 0 {
			var parts []string
			for _, m := range reqs {
				parts = append(parts, fmt.Sprintf("%s=%s", m["rule"], m["verb"]))
			}
			fmt.Fprintf(out, "Matched rules: %s\n", strings.Join(parts, ", "))
		}
		if detail, _ := payload["detail"].(string); detail != "" {
			fmt.Fprintf(out, "Detail: %s\n", detail)
		}
		return 0

	default:
		fmt.Fprintln(errOut, "usage: hermes approvals [list|test <tool> [json-args]]")
		return 2
	}
}

func writeCLIApprovalsJSON(env clihook.Env, payload any) {
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		fmt.Fprintf(envErr(env), "error: marshal json: %v\n", err)
		return
	}
	fmt.Fprintln(envOut(env), string(raw))
}
