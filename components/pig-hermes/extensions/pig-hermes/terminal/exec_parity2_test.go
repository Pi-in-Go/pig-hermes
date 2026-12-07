package terminal

import (
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/internal/testctx"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
)

func TestTerminalEnvSnapshotAndBackgroundPtyNotifyHeartbeat(t *testing.T) {
	st := newState(config.Default())
	dir := t.TempDir()
	st.setCwd(dir)

	// 1. Env snapshot persists exported variable across foreground terminal calls.
	res1, err := st.executeTerminal(testctx.New(t, ""), map[string]any{
		"command": "export HERMES_SNAP_TEST_VAR=hello_snap",
	})
	if err != nil {
		t.Fatal(err)
	}
	if tr := res1.(sdk.ToolResult); tr.IsError {
		t.Fatalf("export call failed: %+v", tr)
	}
	res2, err := st.executeTerminal(testctx.New(t, ""), map[string]any{
		"command": "printf '%s' \"$HERMES_SNAP_TEST_VAR\"",
	})
	if err != nil {
		t.Fatal(err)
	}
	if tr := res2.(sdk.ToolResult); tr.IsError || !strings.Contains(tr.Content, "hello_snap") {
		t.Fatalf("expected env snapshot to persist HERMES_SNAP_TEST_VAR, got %+v", tr)
	}

	// 2. Background process with pty, notify watch_patterns, heartbeat (clamped >= 60s), persist_on_release.
	res3, err := st.executeTerminal(testctx.New(t, ""), map[string]any{
		"command":            "echo pty_ready",
		"background":         true,
		"pty":                true,
		"notify":             []any{"pty_ready"},
		"heartbeat":          15,
		"persist_on_release": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	tr3 := res3.(sdk.ToolResult)
	if tr3.IsError {
		t.Fatalf("background pty start failed: %+v", tr3)
	}
	details := tr3.Details.(map[string]any)
	if details["pty"] != true {
		t.Fatalf("expected pty=true in details, got %+v", details)
	}
	if details["heartbeat"] != 60 {
		t.Fatalf("expected heartbeat clamped to 60, got %+v", details["heartbeat"])
	}
	if details["persist_on_release"] != true {
		t.Fatalf("expected persist_on_release=true, got %+v", details)
	}
	st.registry.shutdownAll()
}
