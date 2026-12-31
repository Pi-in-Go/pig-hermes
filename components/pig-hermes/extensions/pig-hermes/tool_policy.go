package pighermes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/plugins"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/toolpolicy"
)

// registerToolPolicyHook enforces Hermes Agent's approvals.tools allow/ask/deny
// policy on every tool call (final arguments). The strictest matching rule wins;
// malformed rules fail closed.
func registerToolPolicyHook(ext *sdk.Extension, cfg *config.Config) {
	ext.OnEvent(sdk.EventToolCall, func(ctx sdk.Context, data map[string]any) (any, error) {
		if cfg == nil || len(cfg.ApprovalTools) == 0 {
			return nil, nil
		}
		toolName, _ := data["toolName"].(string)
		toolName = strings.TrimSpace(toolName)
		if toolName == "" {
			return nil, nil
		}
		rules, err := toolpolicy.ParseRules(cfg.ApprovalTools)
		if err != nil {
			return toolPolicyBlock(fmt.Sprintf(
				"BLOCKED: '%s' was not run because the per-tool approval policy (approvals.tools in config.yaml) could not be evaluated; call blocked. Do NOT retry; ask the user to check the policy.",
				toolName)), nil
		}
		args := toolPolicyArgs(data["input"])
		verb, deciding, _ := toolpolicy.Evaluate(rules, toolName, args)
		ruleNames := toolPolicyRuleNames(deciding)
		switch verb {
		case "", "allow":
			return nil, nil
		case "deny":
			return toolPolicyBlock(fmt.Sprintf(
				"BLOCKED: tool %q is denied by approvals.tools rule %s; it cannot run even under --yolo or approvals.mode: off.",
				toolName, ruleNames)), nil
		case "ask":
			return toolPolicyAsk(ctx, cfg, toolName, args, ruleNames), nil
		default:
			return toolPolicyBlock(fmt.Sprintf("BLOCKED: unknown approvals.tools verb %q for tool %q", verb, toolName)), nil
		}
	})
}

func toolPolicyArgs(raw any) map[string]any {
	switch v := raw.(type) {
	case map[string]any:
		return v
	case nil:
		return map[string]any{}
	default:
		rawJSON, err := json.Marshal(v)
		if err != nil {
			return map[string]any{}
		}
		var out map[string]any
		if json.Unmarshal(rawJSON, &out) == nil {
			return out
		}
		return map[string]any{}
	}
}

func toolPolicyBlock(reason string) map[string]any {
	return map[string]any{"block": true, "reason": reason}
}

func toolPolicyRuleNames(rules []toolpolicy.Rule) string {
	names := make([]string, 0, len(rules))
	for _, r := range rules {
		names = append(names, fmt.Sprintf("%q", r.Key))
	}
	return strings.Join(names, ", ")
}

func toolPolicyAsk(ctx sdk.Context, cfg *config.Config, toolName string, args map[string]any, ruleNames string) map[string]any {
	argJSON, _ := json.Marshal(args)
	sessionID := ""
	if id, err := ctx.GetSessionID(); err == nil {
		sessionID = id
	}
	sum := sha256.Sum256([]byte(toolName + "\x00" + string(argJSON)))
	patternKey := "tool_policy:" + toolName + ":" + hex.EncodeToString(sum[:8])
	description := fmt.Sprintf("approvals.tools rule %s asks before this call; approving covers only these exact arguments", ruleNames)
	req := plugins.BuildApprovalRequest(
		fmt.Sprintf("%s %s", toolName, string(argJSON)),
		description,
		patternKey,
		nil,
		sessionID,
		"cli",
		false,
		false,
	)
	if choice, handled, err := plugins.PresentWithTransport(context.Background(), cfg, req); handled {
		if err != nil {
			return toolPolicyBlock(fmt.Sprintf("BLOCKED: tool %q approval failed: %v", toolName, err))
		}
		switch choice {
		case "once", "session", "always":
			return nil
		default:
			return toolPolicyBlock(fmt.Sprintf("BLOCKED: tool %q denied by approval transport", toolName))
		}
	}
	if !ctx.HasUI() {
		return toolPolicyBlock(fmt.Sprintf(
			"BLOCKED: tool %q matches the approvals.tools ask rule %s and no user is available to approve it.",
			toolName, ruleNames))
	}
	picked, ok, err := ctx.Select(
		fmt.Sprintf("Approve tool call %q (%s)", toolName, ruleNames),
		[]string{"Allow once", "Deny"},
	)
	if err != nil || !ok {
		return toolPolicyBlock(fmt.Sprintf("BLOCKED: tool %q denied by user", toolName))
	}
	choice, _ := picked.(string)
	if choice == "Allow once" {
		return nil
	}
	return toolPolicyBlock(fmt.Sprintf("BLOCKED: tool %q denied by user", toolName))
}
