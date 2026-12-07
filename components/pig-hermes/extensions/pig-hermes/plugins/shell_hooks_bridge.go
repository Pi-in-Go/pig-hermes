package plugins

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/safety"
)

var (
	shellHookProcessAccept bool
	shellHookMu            sync.RWMutex
)

// AcceptShellHooksForProcess mirrors upstream `--accept-hooks` / `HERMES_ACCEPT_HOOKS`.
func AcceptShellHooksForProcess(v bool) {
	shellHookMu.Lock()
	shellHookProcessAccept = v
	shellHookMu.Unlock()
}

func isShellHookAutoAccepted(cfg *config.Config) bool {
	shellHookMu.RLock()
	proc := shellHookProcessAccept
	shellHookMu.RUnlock()
	if proc {
		return true
	}
	for _, env := range []string{"HERMES_ACCEPT_HOOKS"} {
		v := strings.ToLower(strings.TrimSpace(os.Getenv(env)))
		if v == "1" || v == "true" || v == "yes" || v == "on" {
			return true
		}
	}
	if cfg != nil && cfg.Raw != nil {
		v := strings.ToLower(strings.TrimSpace(cfg.Raw["hooks_auto_accept"]))
		if v == "1" || v == "true" || v == "yes" || v == "on" {
			return true
		}
	}
	return false
}

func isShellHookAllowlisted(hermesHome string, spec safety.ShellHookSpec, cfg *config.Config) bool {
	if isShellHookAutoAccepted(cfg) {
		return true
	}
	al, readable := safety.LoadShellHookAllowlist(hermesHome)
	if !readable {
		return false
	}
	for _, entry := range al.Approvals {
		if entry.Event == spec.Event && entry.Command == spec.Command {
			return true
		}
	}
	return false
}

// RegisterShellHooks loads `hooks:` from config.yaml, enforces first-use consent
// (allowlist + interactive TTY/TUI prompt), and dispatches configured shell hooks
// on pre_tool_call, post_tool_call, pre_llm_call, pre_verify, and session lifecycle events.
func RegisterShellHooks(ext *sdk.Extension, p paths.ProfilePaths, cfg *config.Config) {
	if ext == nil || strings.TrimSpace(p.ConfigFile) == "" {
		return
	}
	hooksMap := safety.ParseHooksYAMLFromConfigFile(p.ConfigFile)
	parsed := safety.ParseShellHooks(hooksMap)
	if len(parsed.Specs) == 0 {
		return
	}

	// Track per-session approval prompts so we don't re-ask for declined hooks every tool call.
	var askedMu sync.Mutex
	asked := make(map[string]bool)

	ensureConsented := func(sctx sdk.Context, spec safety.ShellHookSpec) bool {
		if isShellHookAllowlisted(p.Home, spec, cfg) {
			return true
		}
		key := spec.Event + "\x00" + spec.Command
		askedMu.Lock()
		already := asked[key]
		asked[key] = true
		askedMu.Unlock()
		if already {
			return false
		}
		if !sctx.HasUI() {
			return false
		}
		msg := fmt.Sprintf("Allow shell hook for [%s]?\n  %s", spec.Event, spec.Command)
		rawOK, err := sctx.Confirm("Shell Hook Consent", msg)
		ok, _ := rawOK.(bool)
		if err != nil || !ok {
			return false
		}
		_ = safety.ApproveShellHook(p.Home, spec.Event, spec.Command)
		return true
	}

	byEvent := make(map[string][]safety.ShellHookSpec)
	for _, sp := range parsed.Specs {
		byEvent[sp.Event] = append(byEvent[sp.Event], sp)
	}

	runSpec := func(sctx sdk.Context, spec safety.ShellHookSpec, toolName string, toolInput map[string]any, extra map[string]any) map[string]any {
		if !ensureConsented(sctx, spec) {
			return nil
		}
		sid := ""
		if id, err := sctx.GetSessionID(); err == nil {
			sid = id
		}
		stdinJSON, err := safety.SerializeShellHookPayload(spec.Event, toolName, toolInput, sid, safeCwd(sctx), p.ProfileName, extra)
		if err != nil {
			return nil
		}
		res := safety.SpawnShellHook(contextFromSDK(sctx), spec, stdinJSON)
		return safety.EvaluateShellHookResult(spec, res)
	}

	// 1. pre_tool_call -> sdk.EventToolCall
	if specs := byEvent["pre_tool_call"]; len(specs) > 0 {
		ext.OnEvent(sdk.EventToolCall, func(sctx sdk.Context, data map[string]any) (any, error) {
			toolName, _ := data["toolName"].(string)
			toolInput, _ := data["input"].(map[string]any)
			for _, sp := range specs {
				if !sp.MatchesTool(toolName) {
					continue
				}
				dir := runSpec(sctx, sp, toolName, toolInput, nil)
				if dir == nil {
					continue
				}
				act, _ := dir["action"].(string)
				switch act {
				case "block":
					msg, _ := dir["message"].(string)
					if strings.TrimSpace(msg) == "" {
						msg = safety.ShellHookDefaultBlockMsg
					}
					return map[string]any{"block": true, "reason": msg}, nil
				case "approve":
					msg, _ := dir["message"].(string)
					ruleKey, _ := dir["rule_key"].(string)
					allowed, denyReason := RequestPluginToolApproval(sctx, cfg, toolName, msg, ruleKey)
					if !allowed {
						return map[string]any{"block": true, "reason": denyReason}, nil
					}
				case "modify":
					if newArgs, ok := dir["args"].(map[string]any); ok {
						return map[string]any{"input": newArgs}, nil
					}
				}
			}
			return nil, nil
		})
	}

	// 2. post_tool_call -> sdk.EventToolResult
	if specs := byEvent["post_tool_call"]; len(specs) > 0 {
		ext.OnEvent(sdk.EventToolResult, func(sctx sdk.Context, data map[string]any) (any, error) {
			toolName, _ := data["toolName"].(string)
			toolInput, _ := data["input"].(map[string]any)
			toolRes := flattenToolResultContent(data["content"])
			extra := map[string]any{
				"result":   toolRes,
				"is_error": data["isError"],
			}
			var contexts []string
			for _, sp := range specs {
				if !sp.MatchesTool(toolName) {
					continue
				}
				dir := runSpec(sctx, sp, toolName, toolInput, extra)
				if dir != nil {
					if c, ok := dir["context"].(string); ok && strings.TrimSpace(c) != "" {
						contexts = append(contexts, c)
					}
				}
			}
			if len(contexts) > 0 {
				return map[string]any{
					"content": []map[string]any{
						{"type": "text", "text": toolRes + "\n\n" + strings.Join(contexts, "\n")},
					},
				}, nil
			}
			return nil, nil
		})
	}

	// 3. pre_llm_call -> sdk.EventBeforeAgentStart
	if specs := byEvent["pre_llm_call"]; len(specs) > 0 {
		ext.OnEvent(sdk.EventBeforeAgentStart, func(sctx sdk.Context, data map[string]any) (any, error) {
			prompt, _ := data["prompt"].(string)
			extra := map[string]any{
				"user_message": prompt,
				"model":        sctx.Model(),
				"platform":     "cli",
			}
			var contexts []string
			for _, sp := range specs {
				dir := runSpec(sctx, sp, "", nil, extra)
				if dir == nil {
					continue
				}
				if c, ok := dir["context"].(string); ok && strings.TrimSpace(c) != "" {
					contexts = append(contexts, c)
				}
			}
			if len(contexts) > 0 {
				if sections := extractPromptSections(data); sections != nil {
					sections.Set("shell_hook_pre_llm_call", strings.Join(contexts, "\n"))
				}
			}
			return nil, nil
		})
	}

	// 4. pre_verify -> sdk.EventAgentEnd
	if specs := byEvent["pre_verify"]; len(specs) > 0 {
		ext.OnEvent(sdk.EventAgentEnd, func(sctx sdk.Context, data map[string]any) (any, error) {
			extra := map[string]any{
				"model":    sctx.Model(),
				"platform": "cli",
				"coding":   true,
			}
			for _, sp := range specs {
				dir := runSpec(sctx, sp, "", nil, extra)
				if dir == nil {
					continue
				}
				if act, _ := dir["action"].(string); act == "continue" {
					if msg, _ := dir["message"].(string); strings.TrimSpace(msg) != "" {
						_ = sctx.SendUserMessage(msg, "followUp")
						break
					}
				}
			}
			return nil, nil
		})
	}

	// 5. Context / lifecycle shell hooks: on_session_start, on_session_end, pre_compact, post_compact.
	if specs := byEvent["on_session_start"]; len(specs) > 0 {
		ext.OnSessionStart(func(sctx sdk.Context, _ map[string]any) (any, error) {
			for _, sp := range specs {
				_ = runSpec(sctx, sp, "", nil, map[string]any{"platform": "cli"})
			}
			return nil, nil
		})
	}
	if specs := byEvent["on_session_end"]; len(specs) > 0 {
		ext.OnSessionShutdown(func(sctx sdk.Context, _ map[string]any) (any, error) {
			for _, sp := range specs {
				_ = runSpec(sctx, sp, "", nil, map[string]any{"platform": "cli"})
			}
			return nil, nil
		})
	}
	if specs := byEvent["pre_compact"]; len(specs) > 0 {
		ext.OnEvent(sdk.EventSessionBeforeCompact, func(sctx sdk.Context, _ map[string]any) (any, error) {
			for _, sp := range specs {
				_ = runSpec(sctx, sp, "", nil, nil)
			}
			return nil, nil
		})
	}
	if specs := byEvent["post_compact"]; len(specs) > 0 {
		ext.OnEvent(sdk.EventSessionCompact, func(sctx sdk.Context, _ map[string]any) (any, error) {
			for _, sp := range specs {
				_ = runSpec(sctx, sp, "", nil, nil)
			}
			return nil, nil
		})
	}
}

// FormatShellHookDirectiveJSON formats a parsed shell-hook directive as JSON for CLI output.
func FormatShellHookDirectiveJSON(dir map[string]any) string {
	if len(dir) == 0 {
		return ""
	}
	b, err := json.Marshal(dir)
	if err != nil {
		return ""
	}
	return string(b)
}
