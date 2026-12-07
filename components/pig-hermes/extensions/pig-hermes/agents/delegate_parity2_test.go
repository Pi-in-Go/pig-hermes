package agents

import (
	"context"
	"encoding/json"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/internal/testctx"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/delegation"
)

func TestDelegateTaskOutputSchemaValidation(t *testing.T) {
	mgr := NewDelegateManager(config.Default())
	mgr.emit = func(sdk.Context, string, any) {}
	mgr.runner = func(_ context.Context, _ sdk.Context, req delegation.SpawnRequest, _ sdk.CreateAgentSessionOptions, prompt string, onStart func(string)) childRunOutcome {
		if !strings.Contains(prompt, "Output Schema") {
			t.Errorf("expected Output Schema instructions in child prompt, got:\n%s", prompt)
		}
		onStart("sa-schema-1")
		if req.Goal == "valid" {
			return childRunOutcome{ChildSessionID: "sa-schema-1", Summary: "```json\n{\"ok\":true,\"count\":3}\n```"}
		}
		return childRunOutcome{ChildSessionID: "sa-schema-1", Summary: `{"ok":true}`}
	}

	schema := map[string]any{
		"type":     "object",
		"required": []any{"ok", "count"},
	}
	res := mgr.Execute(testctx.New(t, ""), map[string]any{
		"goal":          "valid",
		"output_schema": schema,
	})
	if res.IsError {
		t.Fatalf("expected valid structured output to succeed, got %+v", res)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(res.Content), &payload); err != nil {
		t.Fatal(err)
	}
	var so map[string]any
	if tasks, ok := payload["tasks"].([]any); ok && len(tasks) > 0 {
		first := tasks[0].(map[string]any)
		so, _ = first["structured_output"].(map[string]any)
	}
	if so == nil || so["ok"] != true {
		t.Fatalf("expected structured_output parsed, got payload=%+v", payload)
	}

	// Missing required field fails validation
	resBad := mgr.Execute(testctx.New(t, ""), map[string]any{
		"goal":          "invalid",
		"output_schema": schema,
	})
	if !strings.Contains(resBad.Content, "output_schema validation failed") {
		t.Fatalf("expected schema validation failure, got %+v", resBad)
	}
}
