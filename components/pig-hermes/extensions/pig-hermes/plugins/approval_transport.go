package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/safety"
)

// ApprovalRequest is the redacted payload passed to plugin approval transports and
// pre_approval_request / post_approval_response hooks (matching upstream approval_prompt.py).
type ApprovalRequest struct {
	RequestID      string   `json:"request_id"`
	Digest         string   `json:"request_digest"`
	Command        string   `json:"command"`
	Description    string   `json:"description"`
	PatternKey     string   `json:"pattern_key"`
	PatternKeys    []string `json:"pattern_keys"`
	SessionKey     string   `json:"session_key"`
	Surface        string   `json:"surface"`
	AllowSession   bool     `json:"allow_session"`
	AllowPermanent bool     `json:"allow_permanent"`
}

// ApprovalTransportFunc presents an ApprovalRequest and returns one of
// "once", "session", "always", "deny", "timeout", "cancelled".
type ApprovalTransportFunc func(ctx context.Context, req ApprovalRequest) (choice string, err error)

type approvalHookEntry struct {
	worker   *Worker
	hookName string
	refID    string
}

var (
	approvalMu             sync.RWMutex
	approvalTransports     = make(map[string]ApprovalTransportFunc)
	approvalHooks          []approvalHookEntry
	pluginSessionAllowlist = make(map[string]map[string]bool) // sessionID -> plugin_rule:<key> -> true
	pluginPermAllowlist    = make(map[string]bool)            // plugin_rule:<key> -> true
)

// RegisterApprovalTransport registers a named plugin approval transport.
func RegisterApprovalTransport(name string, fn ApprovalTransportFunc) {
	name = strings.TrimSpace(name)
	if name == "" || fn == nil {
		return
	}
	approvalMu.Lock()
	approvalTransports[name] = fn
	approvalMu.Unlock()
}

func registerApprovalObserverHook(w *Worker, hookName, refID string) {
	if w == nil || refID == "" {
		return
	}
	approvalMu.Lock()
	approvalHooks = append(approvalHooks, approvalHookEntry{worker: w, hookName: hookName, refID: refID})
	approvalMu.Unlock()
}

// BuildApprovalRequest creates a redacted ApprovalRequest with deterministic SHA-256 digest.
func BuildApprovalRequest(command, description, patternKey string, patternKeys []string, sessionKey, surface string, allowSession, allowPerm bool) ApprovalRequest {
	redCmd := safety.RedactText(command, safety.RedactOptions{Force: true})
	redDesc := safety.RedactText(description, safety.RedactOptions{Force: true})
	sum := sha256.Sum256([]byte(redCmd + "\x00" + redDesc + "\x00" + patternKey + "\x00" + sessionKey))
	digest := hex.EncodeToString(sum[:16])
	if len(patternKeys) == 0 && patternKey != "" {
		patternKeys = []string{patternKey}
	}
	return ApprovalRequest{
		RequestID:      fmt.Sprintf("apr_%s_%d", digest[:8], time.Now().UnixNano()),
		Digest:         digest,
		Command:        redCmd,
		Description:    redDesc,
		PatternKey:     patternKey,
		PatternKeys:    patternKeys,
		SessionKey:     sessionKey,
		Surface:        surface,
		AllowSession:   allowSession,
		AllowPermanent: allowPerm,
	}
}

// FireApprovalHook dispatches pre_approval_request or post_approval_response to all registered plugin hooks.
func FireApprovalHook(ctx context.Context, hookName string, req ApprovalRequest, choice string) {
	approvalMu.RLock()
	entries := append([]approvalHookEntry(nil), approvalHooks...)
	approvalMu.RUnlock()
	if len(entries) == 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	payload := map[string]any{
		"command":        req.Command,
		"description":    req.Description,
		"pattern_key":    req.PatternKey,
		"pattern_keys":   req.PatternKeys,
		"session_key":    req.SessionKey,
		"surface":        req.Surface,
		"request_id":     req.RequestID,
		"request_digest": req.Digest,
	}
	if choice != "" {
		payload["choice"] = choice
	}
	for _, h := range entries {
		if h.hookName != hookName {
			continue
		}
		callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_, _ = h.worker.Call(callCtx, "call_hook", map[string]any{
			"ref_id":  h.refID,
			"payload": payload,
		})
		cancel()
	}
}

// PresentWithTransport checks security.approval.transport in cfg.
// Returns (choice, handled, err). When handled=false, caller should fall through to built-in UI.
// Fails closed when a transport is configured and unavailable/fails without transport_fallback: builtin.
func PresentWithTransport(ctx context.Context, cfg *config.Config, req ApprovalRequest) (choice string, handled bool, err error) {
	if cfg == nil || cfg.Raw == nil {
		return "", false, nil
	}
	name := strings.TrimSpace(cfg.Raw["security.approval.transport"])
	if name == "" || strings.EqualFold(name, "builtin") {
		return "", false, nil
	}
	fallbackBuiltin := strings.EqualFold(strings.TrimSpace(cfg.Raw["security.approval.transport_fallback"]), "builtin")

	approvalMu.RLock()
	fn := approvalTransports[name]
	approvalMu.RUnlock()
	if fn == nil {
		if fallbackBuiltin {
			return "", false, nil
		}
		return "deny", true, fmt.Errorf("BLOCKED: selected approval transport %q is unavailable", name)
	}

	req.Surface = "transport:" + name
	FireApprovalHook(ctx, "pre_approval_request", req, "")
	ch, callErr := fn(ctx, req)
	outcome := ch
	if callErr != nil {
		outcome = "transport_error"
	}
	FireApprovalHook(ctx, "post_approval_response", req, outcome)

	if callErr != nil {
		if fallbackBuiltin {
			return "", false, nil
		}
		return "deny", true, fmt.Errorf("BLOCKED: approval transport %q failed: %v", name, callErr)
	}
	return ch, true, nil
}

// RequestPluginToolApproval implements upstream tools/approval.py:request_tool_approval
// with plugin_rule:<rule_key> session/permanent allowlist persistence and fail-closed headless guard.
func RequestPluginToolApproval(sctx sdk.Context, cfg *config.Config, toolName, reason, ruleKey string) (allowed bool, denyReason string) {
	desc := strings.TrimSpace(reason)
	if desc == "" {
		desc = fmt.Sprintf("Plugin requires approval for %s", toolName)
	}
	if strings.TrimSpace(ruleKey) == "" {
		sum := sha256.Sum256([]byte(desc))
		ruleKey = fmt.Sprintf("%s:%s", toolName, hex.EncodeToString(sum[:6]))
	}
	patternKey := "plugin_rule:" + ruleKey
	sessionID := ""
	if id, err := sctx.GetSessionID(); err == nil {
		sessionID = strings.TrimSpace(id)
	}
	if sessionID == "" {
		sessionID = "default"
	}

	// Check session / permanent allowlist for this plugin rule.
	approvalMu.RLock()
	if pluginPermAllowlist[patternKey] || (pluginSessionAllowlist[sessionID] != nil && pluginSessionAllowlist[sessionID][patternKey]) {
		approvalMu.RUnlock()
		return true, ""
	}
	approvalMu.RUnlock()

	req := BuildApprovalRequest(
		fmt.Sprintf("<%s> (plugin approval rule)", toolName),
		desc,
		patternKey,
		[]string{patternKey},
		sessionID,
		"cli",
		true,
		true,
	)

	// Try configured plugin approval transport first.
	if ch, handled, err := PresentWithTransport(contextFromSDK(sctx), cfg, req); handled {
		if err != nil {
			return false, err.Error()
		}
		if ch == "once" || ch == "session" || ch == "always" {
			persistPluginRule(sessionID, patternKey, ch)
			return true, ""
		}
		return false, "denied by approval transport: " + desc
	}

	if !sctx.HasUI() {
		return false, fmt.Sprintf("BLOCKED: Tool %q requires approval (%s) but no interactive user is present to approve it.", toolName, desc)
	}

	FireApprovalHook(contextFromSDK(sctx), "pre_approval_request", req, "")
	picked, ok, selErr := sctx.Select(
		"Plugin approval required: "+req.Description,
		[]string{"Allow once", "Allow for session", "Always allow", "Deny"},
	)
	choice := "deny"
	if selErr == nil && ok {
		switch fmt.Sprint(picked) {
		case "Allow once":
			choice = "once"
		case "Allow for session":
			choice = "session"
		case "Always allow":
			choice = "always"
		}
	}
	FireApprovalHook(contextFromSDK(sctx), "post_approval_response", req, choice)

	if choice == "once" || choice == "session" || choice == "always" {
		persistPluginRule(sessionID, patternKey, choice)
		return true, ""
	}
	return false, "denied by user: " + desc
}

func persistPluginRule(sessionID, patternKey, choice string) {
	approvalMu.Lock()
	defer approvalMu.Unlock()
	switch choice {
	case "session":
		if pluginSessionAllowlist[sessionID] == nil {
			pluginSessionAllowlist[sessionID] = make(map[string]bool)
		}
		pluginSessionAllowlist[sessionID][patternKey] = true
	case "always":
		pluginPermAllowlist[patternKey] = true
	}
}

// RequestElicitationConsent implements upstream approval_prompt.py:request_elicitation_consent
// with optional remember_key persistence and fail-closed headless guard.
// Returns "accept", "decline", or "cancel".
func RequestElicitationConsent(sctx sdk.Context, cfg *config.Config, message, description, rememberKey string) string {
	sessionID := safePluginSessionID(sctx)
	if rememberKey != "" {
		approvalMu.RLock()
		ok := pluginPermAllowlist[rememberKey] || (pluginSessionAllowlist[sessionID] != nil && pluginSessionAllowlist[sessionID][rememberKey])
		approvalMu.RUnlock()
		if ok {
			return "accept"
		}
	}
	scoped := rememberKey != ""
	req := BuildApprovalRequest(message, description, "mcp_elicitation", []string{"mcp_elicitation"}, sessionID, "mcp-elicitation", scoped, scoped)
	if !sctx.HasUI() {
		return "decline"
	}
	FireApprovalHook(contextFromSDK(sctx), "pre_approval_request", req, "")
	opts := []string{"Allow once", "Deny"}
	if scoped {
		opts = []string{"Allow once", "Allow for session", "Always allow", "Deny"}
	}
	picked, ok, selErr := sctx.Select("Confirm action: "+req.Description, opts)
	choice := "deny"
	if selErr == nil && ok {
		switch fmt.Sprint(picked) {
		case "Allow once":
			choice = "once"
		case "Allow for session":
			choice = "session"
		case "Always allow":
			choice = "always"
		}
	} else if selErr == nil && !ok {
		choice = "cancelled"
	}
	FireApprovalHook(contextFromSDK(sctx), "post_approval_response", req, choice)
	if choice == "once" || choice == "session" || choice == "always" {
		if rememberKey != "" {
			persistPluginRule(sessionID, rememberKey, choice)
		}
		return "accept"
	}
	if choice == "cancelled" || choice == "timeout" {
		return "cancel"
	}
	return "decline"
}

// RegisterExecuteCodeApprovalGuard checks whether execute_code requires one-shot approval
// (when approvals.execute_code_guard is set or in ask contexts without yolo/off).
func CheckExecuteCodeGuard(sctx sdk.Context, cfg *config.Config, code string) (allowed bool, denyReason string) {
	if cfg != nil && (cfg.IsYolo() || cfg.EffectiveApprovalMode() == "off") {
		return true, ""
	}
	guardMode := ""
	if cfg != nil && cfg.Raw != nil {
		guardMode = strings.ToLower(strings.TrimSpace(cfg.Raw["approvals.execute_code_guard"]))
	}
	if guardMode != "ask" && guardMode != "true" && guardMode != "manual" {
		return true, ""
	}
	desc := "execute_code script execution. The script can spawn subprocesses or mutate files without passing through terminal command approval; approval is one-shot for this run."
	sessionID := ""
	if id, err := sctx.GetSessionID(); err == nil {
		sessionID = strings.TrimSpace(id)
	}
	req := BuildApprovalRequest(code, desc, "execute_code", []string{"execute_code"}, sessionID, "cli", false, false)
	if ch, handled, err := PresentWithTransport(contextFromSDK(sctx), cfg, req); handled {
		if err != nil {
			return false, err.Error()
		}
		if ch == "once" || ch == "session" || ch == "always" {
			return true, ""
		}
		return false, "BLOCKED: execute_code script execution denied by approval transport"
	}
	if !sctx.HasUI() {
		return false, "BLOCKED: execute_code requires approval but no interactive UI is available"
	}
	FireApprovalHook(contextFromSDK(sctx), "pre_approval_request", req, "")
	picked, ok, selErr := sctx.Select("Approve execute_code script? (one-shot)", []string{"Allow once", "Deny"})
	choice := "deny"
	if selErr == nil && ok && fmt.Sprint(picked) == "Allow once" {
		choice = "once"
	}
	FireApprovalHook(contextFromSDK(sctx), "post_approval_response", req, choice)
	if choice == "once" {
		return true, ""
	}
	return false, "BLOCKED: execute_code script execution denied by user"
}

var _ = json.Marshal

func safePluginSessionID(ctx sdk.Context) (sid string) {
	defer func() {
		if recover() != nil {
			sid = "default"
		}
	}()
	if id, err := ctx.GetSessionID(); err == nil && strings.TrimSpace(id) != "" {
		return strings.TrimSpace(id)
	}
	return "default"
}
