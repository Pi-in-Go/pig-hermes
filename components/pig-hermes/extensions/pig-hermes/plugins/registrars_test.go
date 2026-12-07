package plugins

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/clihook"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/cli"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/safety"
)

func TestSevenPluginRegistrarsEndToEnd(t *testing.T) {
	py, err := findPython3()
	if err != nil {
		t.Skipf("python3 not available: %v", err)
	}
	ResetPluginRegistriesForTest()
	defer ResetPluginRegistriesForTest()

	tmp := t.TempDir()
	plugDir := filepath.Join(tmp, "plugins", "demo-reg")
	if err := os.MkdirAll(plugDir, 0o755); err != nil {
		t.Fatal(err)
	}
	manifestYAML := "name: demo-reg\nversion: 0.1.0\ndescription: tests all 7 registrars\n"
	if err := os.WriteFile(filepath.Join(plugDir, "plugin.yaml"), []byte(manifestYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	initPy := `
def register(ctx):
    ctx.register_approval_transport("demo-transport", lambda req: "once")
    ctx.register_skill("demo-skill", path="/tmp/demo-skill/SKILL.md", description="demo plugin skill")
    ctx.register_rpc("demo.ping", lambda params: {"pong": params.get("val", "")})
    ctx.register_redaction_patterns([r"demosecret_[A-Za-z0-9]{10,}"])
    ctx.register_session_env(["DEMO_PLUG_VAR"], lambda c: {"DEMO_PLUG_VAR": "hello-env", "IGNORED_VAR": "no"})
    ctx.register_idle_task("demo-idle", lambda: "ran-idle", interval_hours=1.0, min_idle_hours=0.0)
    ctx.register_cli_command("demo-plug-cli", help="demo cli", handler_fn=lambda args: "cli-out:" + ",".join(args))
`
	if err := os.WriteFile(filepath.Join(plugDir, "__init__.py"), []byte(initPy), 0o644); err != nil {
		t.Fatal(err)
	}

	p := paths.ProfilePaths{
		Home:        tmp,
		ProfileName: "default",
		ConfigFile:  filepath.Join(tmp, "config.yaml"),
	}
	cfg := config.Default()
	cfg.Raw["security.approval.transport"] = "demo-transport"

	ext := sdk.New("test-ext")
	mgr := NewManager(p, cfg, tmp)
	defer mgr.Shutdown()

	info := PluginInfo{
		Manifest: Manifest{
			Name: "demo-reg",
			Dir:  plugDir,
		},
		Gate: GateResult{Action: "load"},
	}
	mgr.loadPythonPlugin(ext, py, info, filepath.Join(plugDir, "__init__.py"))

	// 1. register_approval_transport
	req := BuildApprovalRequest("echo hi", "test", "k", nil, "s1", "cli", true, true)
	ch, handled, err := PresentWithTransport(context.Background(), cfg, req)
	if err != nil || !handled || ch != "once" {
		t.Fatalf("approval transport = (%q, %v, %v), want (once, true, nil)", ch, handled, err)
	}

	// 2. register_skill
	skills := RegisteredPluginSkills()
	if len(skills) != 1 || skills[0].Name != "demo-skill" {
		t.Fatalf("registered skills = %+v", skills)
	}

	// 3. register_rpc
	rpcRes, err := CallPluginRPC(context.Background(), "demo.ping", map[string]any{"val": "ok"})
	if err != nil {
		t.Fatalf("CallPluginRPC: %v", err)
	}
	b, _ := json.Marshal(rpcRes)
	if !strings.Contains(string(b), `"pong":"ok"`) {
		t.Fatalf("rpc result = %s", string(b))
	}

	// 4. register_redaction_patterns
	red := safety.RedactText("leak demosecret_1234567890abcd here", safety.RedactOptions{Force: true})
	if strings.Contains(red, "demosecret_1234567890abcd") {
		t.Fatalf("expected plugin redaction pattern to redact secret, got %q", red)
	}

	// 5. register_session_env
	envMap := ResolvePluginSessionEnv(context.Background(), "s1", tmp)
	if envMap["DEMO_PLUG_VAR"] != "hello-env" || envMap["IGNORED_VAR"] != "" {
		t.Fatalf("session env = %+v", envMap)
	}

	// 6. register_idle_task
	ran := RunDueIdleTasks(context.Background(), time.Now().Add(time.Minute))
	if len(ran) != 1 || ran[0] != "demo-idle" {
		t.Fatalf("idle tasks ran = %+v", ran)
	}

	// 7. register_cli_command
	var outBuf strings.Builder
	res := cli.Dispatch(clihook.Env{Stdout: &outBuf, Args: []string{"demo-plug-cli", "a", "b"}})
	if !res.Handled || res.Exit != 0 || !strings.Contains(outBuf.String(), "cli-out:a,b") {
		t.Fatalf("cli dispatch = (%+v, %q)", res, outBuf.String())
	}
}
