package surface

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MichaelKinsy/PiG/extensions/sdk/clihook"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/cli"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/safety"
)

func TestHooksCLISubcommands(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HERMES_HOME", tmp)

	scriptPath := filepath.Join(tmp, "hook_check.sh")
	script := "#!/bin/sh\necho '{\"action\":\"block\",\"message\":\"blocked-by-test-hook\"}'\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	cfgYAML := "hooks:\n  pre_tool_call:\n    - command: " + scriptPath + "\n      matcher: terminal\n      timeout: 10\n"
	if err := os.WriteFile(filepath.Join(tmp, "config.yaml"), []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. hooks list (unapproved)
	var out strings.Builder
	res := cli.Dispatch(clihook.Env{Stdout: &out, Args: []string{"hooks", "list"}})
	if !res.Handled || res.Exit != 0 || !strings.Contains(out.String(), "not allowlisted") {
		t.Fatalf("hooks list failed: %+v\n%s", res, out.String())
	}

	// 2. hooks test pre_tool_call --for-tool terminal
	out.Reset()
	res = cli.Dispatch(clihook.Env{Stdout: &out, Args: []string{"hooks", "test", "pre_tool_call", "--for-tool", "terminal"}})
	if !res.Handled || res.Exit != 0 || !strings.Contains(out.String(), "blocked-by-test-hook") {
		t.Fatalf("hooks test failed: %+v\n%s", res, out.String())
	}

	// 3. Approve + hooks doctor
	if err := safety.ApproveShellHook(tmp, "pre_tool_call", scriptPath); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	res = cli.Dispatch(clihook.Env{Stdout: &out, Args: []string{"hooks", "doctor"}})
	if !res.Handled || res.Exit != 0 || !strings.Contains(out.String(), "All shell hooks look healthy.") {
		t.Fatalf("hooks doctor failed: %+v\n%s", res, out.String())
	}

	// 4. hooks revoke
	out.Reset()
	res = cli.Dispatch(clihook.Env{Stdout: &out, Args: []string{"hooks", "revoke", scriptPath}})
	if !res.Handled || res.Exit != 0 || !strings.Contains(out.String(), "Removed 1 allowlist") {
		t.Fatalf("hooks revoke failed: %+v\n%s", res, out.String())
	}
}
