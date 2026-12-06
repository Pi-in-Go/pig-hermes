package pighermes_test

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
	pighermes "github.com/Pi-in-Go/pig-hermes/pig-hermes"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/memoryskills"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/plugins"
)

func writeFixtureFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// wireRegisterCapture runs ext.RunWithConn over an in-memory net.Pipe, captures the
// full register payload (including mcp_servers), drives before_agent_start if
// requested, and shuts down cleanly via session_shutdown so any Python workers exit.
type wireRegisterPayload struct {
	Tools []struct {
		Name string `json:"name"`
	} `json:"tools"`
	Commands []struct {
		Name string `json:"name"`
	} `json:"commands"`
	Handlers []struct {
		Event     string `json:"event"`
		HandlerID int    `json:"handler_id"`
	} `json:"handlers"`
	McpServers []struct {
		Name   string              `json:"name"`
		Config sdk.McpServerConfig `json:"config"`
	} `json:"mcp_servers"`
}

func captureExtensionRegisterAndPromptSections(
	t *testing.T,
	ext *sdk.Extension,
	cwd string,
) (wireRegisterPayload, map[string]string) {
	t.Helper()
	hostSide, extSide := net.Pipe()
	runDone := make(chan error, 1)
	go func() { runDone <- ext.RunWithConn(extSide) }()

	readFrame := func() map[string]json.RawMessage {
		var hdr [4]byte
		if _, err := io.ReadFull(hostSide, hdr[:]); err != nil {
			t.Fatalf("read frame header: %v", err)
		}
		buf := make([]byte, binary.BigEndian.Uint32(hdr[:]))
		if _, err := io.ReadFull(hostSide, buf); err != nil {
			t.Fatalf("read frame body: %v", err)
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(buf, &m); err != nil {
			t.Fatalf("unmarshal frame: %v", err)
		}
		return m
	}
	writeFrame := func(v any) {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal frame: %v", err)
		}
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], uint32(len(data)))
		if _, err := hostSide.Write(hdr[:]); err != nil {
			t.Fatalf("write header: %v", err)
		}
		if _, err := hostSide.Write(data); err != nil {
			t.Fatalf("write body: %v", err)
		}
	}

	var reg wireRegisterPayload
	for {
		f := readFrame()
		var typ string
		_ = json.Unmarshal(f["type"], &typ)
		if typ == "call" {
			var id string
			_ = json.Unmarshal(f["id"], &id)
			writeFrame(map[string]any{
				"type":        "call_result",
				"id":          id,
				"call_result": map[string]any{"result": map[string]any{}},
			})
			continue
		}
		if typ != "register" {
			t.Fatalf("expected register frame, got %q", typ)
		}
		if err := json.Unmarshal(f["register"], &reg); err != nil {
			t.Fatalf("unmarshal register payload: %v", err)
		}
		break
	}

	// Send ready so we can fire before_agent_start and inspect systemPromptOptions.sections.
	writeFrame(map[string]any{
		"type": "ready",
		"ready": map[string]any{
			"session_name": "",
			"cwd":          cwd,
			"mode":         "tui",
			"width":        80,
			"state":        map[string]any{"hasUI": true},
		},
	})

	// Fire every before_agent_start handler and accumulate edited sections.
	sections := map[string]string{}
	reqID := 0
	fireEvent := func(event string, handlerID int, eventArgs map[string]any) json.RawMessage {
		reqID++
		id := fmt.Sprintf("req-%d", reqID)
		rawArgs, _ := json.Marshal(eventArgs)
		writeFrame(map[string]any{
			"type": "request",
			"id":   id,
			"request": map[string]any{
				"method":     "event",
				"event":      event,
				"handler_id": handlerID,
				"args":       json.RawMessage(rawArgs),
			},
		})
		for {
			f := readFrame()
			var typ string
			_ = json.Unmarshal(f["type"], &typ)
			if typ == "call" {
				var callID string
				_ = json.Unmarshal(f["id"], &callID)
				writeFrame(map[string]any{
					"type":        "call_result",
					"id":          callID,
					"call_result": map[string]any{"result": map[string]any{}},
				})
				continue
			}
			if typ == "notify" {
				continue
			}
			if typ == "response" {
				var resp struct {
					Result json.RawMessage `json:"result"`
					Error  *struct {
						Message string `json:"message"`
					} `json:"error"`
				}
				_ = json.Unmarshal(f["response"], &resp)
				if resp.Error != nil {
					t.Fatalf("event %s handler %d error: %s", event, handlerID, resp.Error.Message)
				}
				return resp.Result
			}
		}
	}

	for _, hd := range reg.Handlers {
		if hd.Event != sdk.EventBeforeAgentStart {
			continue
		}
		res := fireEvent(sdk.EventBeforeAgentStart, hd.HandlerID, map[string]any{
			"type":         sdk.EventBeforeAgentStart,
			"prompt":       "hello",
			"systemPrompt": "",
			"systemPromptOptions": map[string]any{
				"sections": sections,
			},
		})
		// SDK returns {"_pigPromptSections": {...}, "_pigPromptOptions": {...}, ...}.
		var outer struct {
			Sections map[string]string `json:"_pigPromptSections"`
		}
		if json.Unmarshal(res, &outer) == nil {
			for k, v := range outer.Sections {
				sections[k] = v
			}
		}
	}

	// Shut down workers cleanly via session_shutdown handlers before closing pipe.
	for _, hd := range reg.Handlers {
		if hd.Event == sdk.EventSessionShutdown {
			_ = fireEvent(sdk.EventSessionShutdown, hd.HandlerID, map[string]any{
				"type": sdk.EventSessionShutdown,
			})
		}
	}
	_ = hostSide.Close()
	<-runDone

	return reg, sections
}

func TestNativeHermesPythonPluginDropInAndPiGBridge(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available on PATH")
	}

	tmpHome := t.TempDir()
	workDir := t.TempDir()
	t.Setenv("HERMES_HOME", tmpHome)
	t.Setenv("HERMES_PROFILE", "")
	t.Setenv("HERMES_BUNDLED_PLUGINS", "")
	t.Setenv("HERMES_ENABLE_PROJECT_PLUGINS", "")
	t.Setenv("PIG_DISABLE_HARNESS_DISCOVERY", "")
	t.Setenv("HERMES_DISABLE_DROPIN", "")

	// Enable demo_plug in $HERMES_HOME/config.yaml.
	writeFixtureFile(t, filepath.Join(tmpHome, "config.yaml"), "plugins:\n  enabled:\n    - demo_plug\n")

	// Drop a native Hermes Python plugin into $HERMES_HOME/plugins/demo_plug/.
	plugDir := filepath.Join(tmpHome, "plugins", "demo_plug")
	writeFixtureFile(t, filepath.Join(plugDir, "plugin.yaml"), `
name: demo_plug
version: "1.0.0"
description: Native Hermes Python drop-in plugin for PiG bridge test
settings:
  tag: "hermes-bridge"
`)
	writeFixtureFile(t, filepath.Join(plugDir, "__init__.py"), `
def register(ctx):
    tag = ctx.get_setting("tag", "default")

    def echo_tool(args):
        msg = args.get("message", "")
        return f"[{tag}] {msg}"

    ctx.register_tool(
        name="demo_echo",
        toolset="plugins",
        schema={
            "type": "object",
            "properties": {
                "message": {"type": "string"},
            },
        },
        handler=echo_tool,
        description="Echo message through the Hermes Python plugin bridge",
    )

    def pre_tool_guard(tool_name="", args=None, **_kwargs):
        if tool_name == "forbidden_tool":
            return {"action": "block", "message": "vetoed by demo_plug pre_tool_call"}
        return None

    ctx.register_hook("pre_tool_call", pre_tool_guard)
    ctx.register_system_prompt_section("demo_rules", "Always verify demo_plug bridge.")
    ctx.register_command("demoping", lambda raw_args: f"pong:{raw_args}", description="Ping demo_plug")
`)

	h := StartHost(t, pighermes.Extension(), HostOptions{
		Mode: "tui",
		Cwd:  workDir,
	})
	t.Cleanup(func() {
		h.FireAll(sdk.EventSessionShutdown, map[string]any{})
	})

	// 1. Verify PiG bridged the Python plugin's tool and command.
	if !h.tools["demo_echo"] {
		t.Fatalf("expected Python plugin tool demo_echo to be registered on PiG extension")
	}
	if !h.cmds["demoping"] {
		t.Fatalf("expected Python plugin command /demoping to be registered on PiG extension")
	}

	// 2. Execute demo_echo end-to-end across the PiG wire protocol -> Go bridge -> Python worker.
	raw, errMsg := h.Tool("demo_echo", map[string]any{"message": "drop-in works"})
	if errMsg != "" {
		t.Fatalf("demo_echo host error: %s", errMsg)
	}
	txt, isErr := toolText(t, raw)
	if isErr || !strings.Contains(txt, "[hermes-bridge] drop-in works") {
		t.Fatalf("unexpected demo_echo result: isErr=%v text=%q", isErr, txt)
	}

	// 3. Fire PiG tool_call event and verify Python pre_tool_call hook vetoes forbidden_tool.
	blockRaw := h.Fire(sdk.EventToolCall, map[string]any{
		"toolName": "forbidden_tool",
		"input":    map[string]any{"target": "root"},
	})
	if !strings.Contains(string(blockRaw), `"block":true`) || !strings.Contains(string(blockRaw), "vetoed by demo_plug pre_tool_call") {
		t.Fatalf("expected pre_tool_call veto from demo_plug, got %s", string(blockRaw))
	}

	// 4. Fire PiG tool_call event for an allowed tool and verify no veto.
	allowRaw := h.Fire(sdk.EventToolCall, map[string]any{
		"toolName": "demo_echo",
		"input":    map[string]any{"message": "safe"},
	})
	if strings.Contains(string(allowRaw), `"block":true`) {
		t.Fatalf("expected allowed tool not to be blocked, got %s", string(allowRaw))
	}
}

func TestPortablePluginJSONMCPAndSkillsDropInBridge(t *testing.T) {
	tmpHome := t.TempDir()
	workDir := t.TempDir()
	t.Setenv("HERMES_HOME", tmpHome)
	t.Setenv("HERMES_PROFILE", "")
	t.Setenv("HERMES_BUNDLED_PLUGINS", "")
	t.Setenv("HERMES_ENABLE_PROJECT_PLUGINS", "")
	t.Setenv("PIG_DISABLE_HARNESS_DISCOVERY", "")
	t.Setenv("HERMES_DISABLE_DROPIN", "")

	// Enable portable_plug in $HERMES_HOME/config.yaml and also add a native ~/.hermes/skills/ skill.
	writeFixtureFile(t, filepath.Join(tmpHome, "config.yaml"), "plugins:\n  enabled:\n    - portable_plug\n")
	writeFixtureFile(t, filepath.Join(tmpHome, "skills", "native-check", "SKILL.md"), `---
name: native-check
description: Native Hermes home skill
---
# Native Check
`)

	plugDir := filepath.Join(tmpHome, "plugins", "portable_plug")
	writeFixtureFile(t, filepath.Join(plugDir, "plugin.json"), `{
  "name": "portable_plug",
  "version": "1.0.0",
  "description": "Portable Agent Plugin with MCP server and skills"
}`)
	writeFixtureFile(t, filepath.Join(plugDir, "mcp.json"), `{
  "mcpServers": {
    "portable_mcp": {
      "command": "${PLUGIN_ROOT}/bin/mcp-server",
      "args": ["--data", "${PLUGIN_DATA}/store"],
      "env": {"PORTABLE_ROOT": "${PLUGIN_ROOT}"}
    }
  }
}`)
	writeFixtureFile(t, filepath.Join(plugDir, "skills", "deploy-helper", "SKILL.md"), `---
name: deploy-helper
description: Helps deploy portable services
---
# Deploy Helper
Run the deployment checklist.
`)

	reg, sections := captureExtensionRegisterAndPromptSections(t, pighermes.Extension(), workDir)

	// 1. Verify portable MCP server was bridged to PiG's RegisterMcpServer payload.
	foundMCP := false
	for _, srv := range reg.McpServers {
		if srv.Name == "portable_mcp" {
			foundMCP = true
			wantCmd := filepath.Join(plugDir, "bin", "mcp-server")
			if srv.Config.Type != "stdio" || srv.Config.Command != wantCmd {
				t.Fatalf("unexpected portable_mcp config: %+v (want command %q)", srv.Config, wantCmd)
			}
			if len(srv.Config.Args) != 2 || !strings.Contains(srv.Config.Args[1], "agent-plugin-portable_plug-") {
				t.Fatalf("expected expanded PLUGIN_DATA arg in portable_mcp, got %+v", srv.Config.Args)
			}
		}
	}
	if !foundMCP {
		t.Fatalf("expected portable_mcp in PiG register mcp_servers payload, got %+v", reg.McpServers)
	}

	// 2. Verify portable plugin skills section was injected into PiG's before_agent_start prompt sections.
	wantSecName := plugins.SanitizeSectionName("portable_plug_skills")
	secBody, ok := sections[wantSecName]
	if !ok || !strings.Contains(secBody, "portable_plug:deploy-helper") || !strings.Contains(secBody, "Helps deploy portable services") {
		t.Fatalf("expected portable skills section %q with deploy-helper, got sections=%+v", wantSecName, sections)
	}

	// 3. Verify native ~/.hermes/skills/ skill is also discovered by default.
	p := paths.ResolveProfilePaths("")
	skills := memoryskills.DiscoverSkills(workDir, p, nil)
	foundNativeSkill := false
	for _, sk := range skills {
		if sk.Name == "native-check" {
			foundNativeSkill = true
			break
		}
	}
	if !foundNativeSkill {
		t.Fatalf("expected native-check skill from $HERMES_HOME/skills to be discovered by default, got %+v", skills)
	}
}

func TestPurePiGOptOutDisablesHermesDiscovery(t *testing.T) {
	cases := []struct {
		name   string
		envKey string
		envVal string
	}{
		{name: "PIG_DISABLE_HARNESS_DISCOVERY=1", envKey: "PIG_DISABLE_HARNESS_DISCOVERY", envVal: "1"},
		{name: "PIG_DISABLE_HARNESS_DISCOVERY=true", envKey: "PIG_DISABLE_HARNESS_DISCOVERY", envVal: "true"},
		{name: "HERMES_DISABLE_DROPIN=1", envKey: "HERMES_DISABLE_DROPIN", envVal: "1"},
		{name: "HERMES_DISABLE_DROPIN=yes", envKey: "HERMES_DISABLE_DROPIN", envVal: "yes"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmpHome := t.TempDir()
			workDir := t.TempDir()
			t.Setenv("HERMES_HOME", tmpHome)
			t.Setenv("HERMES_PROFILE", "")
			t.Setenv("HERMES_BUNDLED_PLUGINS", "")
			t.Setenv("HERMES_ENABLE_PROJECT_PLUGINS", "1")
			t.Setenv("PIG_DISABLE_HARNESS_DISCOVERY", "")
			t.Setenv("HERMES_DISABLE_DROPIN", "")
			t.Setenv(tc.envKey, tc.envVal)

			// Seed $HERMES_HOME with config.yaml (including MCP server + enabled plugins),
			// a Python plugin, a portable plugin, a ~/.hermes/skills skill,
			// and project-level <cwd>/.hermes/skills + <cwd>/.hermes/plugins + <cwd>/.hermes.md.
			writeFixtureFile(t, filepath.Join(tmpHome, "config.yaml"), `
skin: ares
mcp_servers:
  cfg_mcp:
    command: /bin/echo
    args: ["hello"]
plugins:
  enabled:
    - demo_plug
    - portable_plug
`)
			writeFixtureFile(t, filepath.Join(tmpHome, "plugins", "demo_plug", "plugin.yaml"), "name: demo_plug\nversion: 1.0.0\n")
			writeFixtureFile(t, filepath.Join(tmpHome, "plugins", "demo_plug", "__init__.py"), `
def register(ctx):
    ctx.register_tool(name="demo_echo", handler=lambda args: "should-not-load")
`)
			writeFixtureFile(t, filepath.Join(tmpHome, "plugins", "portable_plug", "plugin.json"), `{"name":"portable_plug","version":"1.0.0"}`)
			writeFixtureFile(t, filepath.Join(tmpHome, "plugins", "portable_plug", "mcp.json"), `{"mcpServers":{"portable_mcp":{"command":"/bin/echo"}}}`)
			writeFixtureFile(t, filepath.Join(tmpHome, "plugins", "portable_plug", "skills", "deploy-helper", "SKILL.md"), "---\nname: deploy-helper\ndescription: hidden\n---\nBody\n")
			writeFixtureFile(t, filepath.Join(tmpHome, "skills", "home-skill", "SKILL.md"), "---\nname: home-skill\ndescription: from hermes home\n---\nBody\n")
			writeFixtureFile(t, filepath.Join(workDir, ".hermes", "skills", "proj-hermes-skill", "SKILL.md"), "---\nname: proj-hermes-skill\ndescription: from project .hermes\n---\nBody\n")
			writeFixtureFile(t, filepath.Join(workDir, ".hermes", "plugins", "proj_plug", "plugin.yaml"), "name: proj_plug\nversion: 1.0.0\n")
			writeFixtureFile(t, filepath.Join(workDir, ".hermes.md"), "Hermes project instructions that must be skipped.")

			// Also seed a non-Hermes standard .agents/skills + AGENTS.md to confirm PiG-native / standard resources still work.
			writeFixtureFile(t, filepath.Join(workDir, ".agents", "skills", "standard-skill", "SKILL.md"), "---\nname: standard-skill\ndescription: standard agents skill\n---\nBody\n")
			writeFixtureFile(t, filepath.Join(workDir, "AGENTS.md"), "Standard AGENTS instructions.")

			if !paths.IsDropInDiscoveryDisabled() {
				t.Fatalf("expected paths.IsDropInDiscoveryDisabled() == true for %s=%s", tc.envKey, tc.envVal)
			}

			// 1. Plugin discovery must return nothing.
			p := paths.ResolveProfilePaths("")
			if got := plugins.Discover(p, workDir); len(got) != 0 {
				t.Fatalf("expected 0 discovered plugins when opt-out is set, got %+v", got)
			}

			// 2. Skills discovery must skip ~/.hermes/skills and <cwd>/.hermes/skills, while keeping .agents/skills.
			skills := memoryskills.DiscoverSkills(workDir, p, nil)
			foundStandard := false
			for _, sk := range skills {
				if sk.Name == "home-skill" || sk.Name == "proj-hermes-skill" {
					t.Fatalf("expected Hermes skill %q to be skipped when opt-out is set", sk.Name)
				}
				if sk.Name == "standard-skill" {
					foundStandard = true
				}
			}
			if !foundStandard {
				t.Fatalf("expected standard .agents/skills skill to remain discoverable, got %+v", skills)
			}

			// 3. Project context discovery must skip .hermes.md and fall through to AGENTS.md.
			ctxFiles := memoryskills.DiscoverProjectContextFiles(workDir)
			if len(ctxFiles) == 0 || ctxFiles[0].Kind != "agents_md" {
				t.Fatalf("expected .hermes.md skipped and AGENTS.md selected, got %+v", ctxFiles)
			}

			// 4. Full extension load must not register Hermes plugin tools, portable MCP servers, or config.yaml MCP servers,
			// while keeping PiG-hermes core tools intact.
			reg, sections := captureExtensionRegisterAndPromptSections(t, pighermes.Extension(), workDir)
			for _, tl := range reg.Tools {
				if tl.Name == "demo_echo" {
					t.Fatalf("expected demo_echo NOT to be registered when opt-out is set")
				}
			}
			if len(reg.McpServers) != 0 {
				t.Fatalf("expected 0 Hermes MCP servers registered when opt-out is set, got %+v", reg.McpServers)
			}
			if _, ok := sections[plugins.SanitizeSectionName("portable_plug_skills")]; ok {
				t.Fatalf("expected portable_plug_skills section NOT to be injected when opt-out is set")
			}

			// Confirm core extension tools still registered cleanly.
			hasReadFile := false
			for _, tl := range reg.Tools {
				if tl.Name == "read_file" {
					hasReadFile = true
					break
				}
			}
			if !hasReadFile {
				t.Fatalf("expected core pig-hermes tools (e.g. read_file) to remain registered")
			}
		})
	}
}
