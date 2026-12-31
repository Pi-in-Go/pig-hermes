package pighermes_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	pighermes "github.com/Pi-in-Go/pig-hermes/pig-hermes"
)

func TestApprovalsToolsPolicyHookEnforcesAllowAskDeny(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HERMES_HOME", tmpHome)
	t.Setenv("HERMES_PROFILE", "")
	cfg := "approvals:\n  tools:\n    terminal: deny\n    web_search: ask\n    send_message: allow\n    send_*: ask\n    send_message(to=bad@*): deny\n"
	if err := os.WriteFile(filepath.Join(tmpHome, "config.yaml"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	h := StartHost(t, pighermes.Extension(), HostOptions{
		Mode:  "print",
		HasUI: sdk.Bool(false),
		Cwd:   t.TempDir(),
	})

	deny := h.Fire(sdk.EventToolCall, map[string]any{
		"toolName": "terminal",
		"input":    map[string]any{"command": "echo hi"},
	})
	if !strings.Contains(string(deny), `"block":true`) || !strings.Contains(string(deny), "denied by approvals.tools rule") {
		t.Fatalf("terminal deny rule did not block: %s", string(deny))
	}

	allow := h.Fire(sdk.EventToolCall, map[string]any{
		"toolName": "read_file",
		"input":    map[string]any{"path": "README.md"},
	})
	if strings.Contains(string(allow), `"block":true`) {
		t.Fatalf("unmatched tool should not be blocked: %s", string(allow))
	}

	ask := h.Fire(sdk.EventToolCall, map[string]any{
		"toolName": "web_search",
		"input":    map[string]any{"query": "golang"},
	})
	if !strings.Contains(string(ask), `"block":true`) || !strings.Contains(string(ask), "no user is available") {
		t.Fatalf("ask rule without UI should fail closed: %s", string(ask))
	}

	targeted := h.Fire(sdk.EventToolCall, map[string]any{
		"toolName": "send_message",
		"input":    map[string]any{"to": "ok@example.com, Bob <bad@example.com>"},
	})
	if !strings.Contains(string(targeted), `"block":true`) || !strings.Contains(string(targeted), "denied by approvals.tools rule") {
		t.Fatalf("targeted deny rule did not block recipient list: %s", string(targeted))
	}
}

func TestMemoryReviewToolAndSlashReviewFlow(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HERMES_HOME", tmpHome)
	t.Setenv("HERMES_PROFILE", "")
	if err := os.WriteFile(filepath.Join(tmpHome, "config.yaml"), []byte("memory:\n  review_changes: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := StartHost(t, pighermes.Extension(), HostOptions{
		Mode:  "print",
		HasUI: sdk.Bool(false),
		Cwd:   t.TempDir(),
	})
	raw, errMsg := h.Tool("memory", map[string]any{
		"target":  "memory",
		"action":  "add",
		"content": "Reviewed durable fact",
	})
	if errMsg != "" {
		t.Fatalf("memory tool failed: %s", errMsg)
	}
	text, isErr := toolText(t, raw)
	if isErr {
		t.Fatalf("memory tool error: %s", text)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("decode memory payload: %v (%s)", err, text)
	}
	if payload["pending_review"] != true {
		t.Fatalf("expected pending_review payload, got %s", text)
	}
	pendingID, _ := payload["pending_id"].(string)
	if pendingID == "" {
		t.Fatalf("missing pending_id in %s", text)
	}
	if _, err := os.Stat(filepath.Join(tmpHome, "memories", "PENDING.json")); err != nil {
		t.Fatalf("expected PENDING.json: %v", err)
	}
	if errMsg := h.Command("memory", "pending"); errMsg != "" {
		t.Fatalf("/memory pending failed: %s", errMsg)
	}
	if errMsg := h.Command("memory", "approve "+pendingID); errMsg != "" {
		t.Fatalf("/memory approve failed: %s", errMsg)
	}
	memRaw, err := os.ReadFile(filepath.Join(tmpHome, "memories", "MEMORY.md"))
	if err != nil || !strings.Contains(string(memRaw), "Reviewed durable fact") {
		t.Fatalf("approved memory not written: err=%v content=%q", err, string(memRaw))
	}
}
