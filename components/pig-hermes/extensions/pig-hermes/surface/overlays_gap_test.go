package surface

import (
	"strings"
	"testing"
)

func TestAgentsOverlayComponentPlainAndNativeAndKeys(t *testing.T) {
	rows := []agentsOverlayRow{
		{kind: "subagent", id: "heartbeat", status: "active", label: "hb-1", detail: "line1\nline2"},
		{kind: "process", id: "bg_1", status: "running", label: "task-1", detail: "running task"},
	}

	plain := &agentsOverlayComponent{title: "Hermes Agents (2)", rows: rows, nativeOverlay: false}
	plainLines := plain.Render(80)
	joinedPlain := strings.Join(plainLines, "\n")
	if strings.Contains(joinedPlain, "__HERMES_OVERLAY") {
		t.Fatalf("plain agents overlay must not emit __HERMES_OVERLAY__ marker: %s", joinedPlain)
	}
	if !strings.Contains(joinedPlain, "hb-1") || !strings.Contains(joinedPlain, "task-1") {
		t.Fatalf("expected rows in plain render, got: %s", joinedPlain)
	}

	native := &agentsOverlayComponent{title: "Hermes Agents (2)", rows: rows, nativeOverlay: true}
	nativeLines := native.Render(80)
	if len(nativeLines) == 0 || !strings.HasPrefix(nativeLines[0], hermesOverlayPrefix) {
		t.Fatalf("expected native overlay b64 payload, got %v", nativeLines)
	}

	// Navigation & actions: G -> bottom, g -> top, d -> detail/tail, Esc -> back, x -> stop, p -> pause, e -> steer.
	_, _ = plain.HandleInput("G")
	if plain.selected != 1 {
		t.Fatalf("expected G to move to last row (1), got %d", plain.selected)
	}
	_, _ = plain.HandleInput("g")
	if plain.selected != 0 {
		t.Fatalf("expected g to move to first row (0), got %d", plain.selected)
	}
	_, _ = plain.HandleInput("d")
	if len(plain.tailLines) != 2 {
		t.Fatalf("expected d to open detail tail lines, got %v", plain.tailLines)
	}
	_, _ = plain.HandleInput("\x1b")
	if len(plain.tailLines) != 0 {
		t.Fatalf("expected Esc to close detail tail")
	}

	resStop, err := plain.HandleInput("x")
	if err != nil || !resStop.Done {
		t.Fatalf("expected x to finish with stop action, got %+v err=%v", resStop, err)
	}
	if m, _ := resStop.Value.(map[string]any); m["action"] != "stop" || m["id"] != "heartbeat" {
		t.Fatalf("unexpected stop payload: %+v", resStop.Value)
	}

	resPause, err := plain.HandleInput("p")
	if err != nil || !resPause.Done {
		t.Fatalf("expected p to finish with pause action, got %+v err=%v", resPause, err)
	}
	if m, _ := resPause.Value.(map[string]any); m["action"] != "pause" || m["id"] != "heartbeat" {
		t.Fatalf("unexpected pause payload: %+v", resPause.Value)
	}

	_, _ = plain.HandleInput("e")
	if !plain.steerMode {
		t.Fatalf("expected e to enter steer mode")
	}
	_, _ = plain.HandleInput("go faster")
	resSteer, err := plain.HandleInput("\r")
	if err != nil || !resSteer.Done {
		t.Fatalf("expected Enter in steer mode to finish, got %+v err=%v", resSteer, err)
	}
	if m, _ := resSteer.Value.(map[string]any); m["action"] != "steer" || m["text"] != "go faster" {
		t.Fatalf("unexpected steer payload: %+v", resSteer.Value)
	}
}

func TestModelPickerComponentCtrlDNotice(t *testing.T) {
	rows, initIdx := buildUpstreamModelPickerProviders([]map[string]any{
		{"provider": "anthropic", "id": "claude-sonnet-4-5"},
	}, "anthropic", "claude-sonnet-4-5")
	comp := &modelPickerComponent{
		stage:       "provider",
		providers:   rows,
		providerIdx: initIdx,
	}
	res, err := comp.HandleInput("\x04")
	if err != nil || res.Done {
		t.Fatalf("expected Ctrl+D to stay open with notice, got res=%+v err=%v", res, err)
	}
	if !strings.Contains(comp.notice, "/logout") {
		t.Fatalf("expected disconnect guidance notice, got %q", comp.notice)
	}
}
