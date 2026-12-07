package surface_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/clihook"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/cli"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/memory"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/surface"
)

func setupParitySurface(t *testing.T, onCall func(method string, args map[string]any) (any, string)) (*fakeHost, paths.ProfilePaths) {
	t.Helper()
	home := t.TempDir()
	p := paths.ProfilePaths{
		ProfileName: "default",
		Home:        home,
		RootHome:    home,
		ConfigFile:  filepath.Join(home, "config.yaml"),
		EnvFile:     filepath.Join(home, ".env"),
		MemoriesDir: filepath.Join(home, "memories"),
		SkillsDir:   filepath.Join(home, "skills"),
		SoulFile:    filepath.Join(home, "SOUL.md"),
	}
	cfg := config.Default()
	mem := memory.NewStore(p.MemoriesDir, cfg.MemoryLimit, cfg.UserLimit)
	ext := sdk.New("pig-hermes-parity-test")
	surface.Register(ext, p, cfg, mem)
	h := startFakeHost(t, ext, onCall)
	return h, p
}

func lastShownText(h *fakeHost) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := len(h.calls) - 1; i >= 0; i-- {
		if h.calls[i].Method == "sendMessage" {
			if msg, ok := h.calls[i].Args["message"].(map[string]any); ok {
				if content, ok := msg["content"].(string); ok {
					return content
				}
			}
		}
	}
	return ""
}

func TestSlashParity_ReasoningAndFast(t *testing.T) {
	var thinkingLevels []string
	var serviceTiers []string
	h, p := setupParitySurface(t, func(method string, args map[string]any) (any, string) {
		switch method {
		case "setThinkingLevel":
			if lvl, ok := args["level"].(string); ok {
				thinkingLevels = append(thinkingLevels, lvl)
			}
			return map[string]any{}, ""
		case "getThinkingLevel":
			return map[string]any{"level": "medium"}, ""
		case "setServiceTier":
			tier, _ := args["serviceTier"].(string)
			serviceTiers = append(serviceTiers, tier)
			return map[string]any{}, ""
		}
		return map[string]any{}, ""
	})

	// /reasoning bare shows status
	h.runCommand("reasoning", "")
	if got := lastShownText(h); !strings.Contains(got, "Reasoning effort:") || !strings.Contains(got, "Reasoning display:") {
		t.Fatalf("unexpected /reasoning status: %q", got)
	}

	// /reasoning high --global sets thinking level and persists config.yaml
	h.runCommand("reasoning", "high --global")
	if len(thinkingLevels) == 0 || thinkingLevels[len(thinkingLevels)-1] != "high" {
		t.Fatalf("expected thinking level 'high', got %v", thinkingLevels)
	}
	rawCfg, err := os.ReadFile(p.ConfigFile)
	if err != nil || !strings.Contains(string(rawCfg), "reasoning_effort: high") {
		t.Fatalf("expected agent.reasoning_effort persisted, got %q (err=%v)", string(rawCfg), err)
	}

	// /reasoning ultra clamps to host max while displaying ultra
	h.runCommand("reasoning", "ultra")
	if thinkingLevels[len(thinkingLevels)-1] != "max" {
		t.Fatalf("expected ultra -> host 'max', got %v", thinkingLevels)
	}

	// /reasoning hide / full
	h.runCommand("reasoning", "hide")
	if got := lastShownText(h); !strings.Contains(got, "hidden") {
		t.Fatalf("expected hidden confirmation, got %q", got)
	}
	h.runCommand("reasoning", "full")
	if got := lastShownText(h); !strings.Contains(got, "full") || !strings.Contains(got, "/reasoning show") {
		t.Fatalf("expected full + hidden note, got %q", got)
	}

	// /fast fast --global persists agent.service_tier and forwards priority via Context.SetServiceTier
	h.runCommand("fast", "fast --global")
	rawCfg, _ = os.ReadFile(p.ConfigFile)
	if !strings.Contains(string(rawCfg), "service_tier: fast") {
		t.Fatalf("expected agent.service_tier: fast in config.yaml, got %q", string(rawCfg))
	}
	if len(serviceTiers) != 1 || serviceTiers[0] != "priority" {
		t.Fatalf("expected setServiceTier('priority'), got %v", serviceTiers)
	}
	h.runCommand("fast", "status")
	if got := lastShownText(h); !strings.Contains(got, ": fast") {
		t.Fatalf("expected fast status, got %q", got)
	}
	// upstream has no `toggle` argument: it is rejected and the tier is left alone
	h.runCommand("fast", "toggle")
	if got := lastShownText(h); !strings.Contains(got, "Unknown argument: toggle") {
		t.Fatalf("expected /fast toggle to be rejected, got %q", got)
	}
	if len(serviceTiers) != 1 {
		t.Fatalf("a rejected argument must not reach the host, got %v", serviceTiers)
	}
	h.runCommand("fast", "normal")
	if len(serviceTiers) != 2 || serviceTiers[1] != "" {
		t.Fatalf("expected /fast normal to clear serviceTier, got %v", serviceTiers)
	}
	h.runCommand("fast", "status")
	if got := lastShownText(h); !strings.Contains(got, ": normal") {
		t.Fatalf("expected normal status, got %q", got)
	}
}

func TestSlashParity_CompressForms(t *testing.T) {
	req := surface.ParseCompressArgs("--preview here 3")
	if !req.Preview || !req.Partial || req.KeepLast != 3 {
		t.Fatalf("unexpected ParseCompressArgs: %+v", req)
	}
	req2 := surface.ParseCompressArgs("up to here 5 --dry-run")
	if !req2.Preview || !req2.Partial || req2.KeepLast != 5 {
		t.Fatalf("unexpected ParseCompressArgs(up to here): %+v", req2)
	}
	req3 := surface.ParseCompressArgs("--aggressive")
	if !req3.Aggressive {
		t.Fatalf("expected Aggressive=true, got %+v", req3)
	}

	var compactCalls int
	entries := []json.RawMessage{
		json.RawMessage(`{"id":"e1","role":"user","content":"first"}`),
		json.RawMessage(`{"id":"e2","role":"assistant","content":"resp1"}`),
		json.RawMessage(`{"id":"e3","role":"user","content":"second"}`),
		json.RawMessage(`{"id":"e4","role":"assistant","content":"resp2"}`),
		json.RawMessage(`{"id":"e5","role":"user","content":"third"}`),
		json.RawMessage(`{"id":"e6","role":"assistant","content":"resp3"}`),
	}
	h, _ := setupParitySurface(t, func(method string, args map[string]any) (any, string) {
		switch method {
		case "watchSessionLog":
			if complete, _ := args["complete"].(bool); complete {
				return map[string]any{"entries": []json.RawMessage{}, "entryCount": len(entries), "hasMore": false, "leafId": "e6"}, ""
			}
			return map[string]any{"entries": entries, "entryCount": len(entries), "hasMore": false, "leafId": "e6"}, ""
		case "compact":
			compactCalls++
			return map[string]any{}, ""
		}
		return map[string]any{}, ""
	})

	// --preview does NOT call compact
	h.runCommand("compress", "here 1 --preview")
	if compactCalls != 0 {
		t.Fatalf("expected 0 compact calls on --preview, got %d", compactCalls)
	}
	if got := lastShownText(h); !strings.Contains(got, "Preview — no changes made.") || !strings.Contains(got, "Would compress 4 of 6") {
		t.Fatalf("unexpected preview output: %q", got)
	}

	// --aggressive refused without calling compact
	h.runCommand("compact", "--aggressive")
	if compactCalls != 0 {
		t.Fatalf("expected 0 compact calls on --aggressive, got %d", compactCalls)
	}
	if got := lastShownText(h); !strings.Contains(got, "--aggressive is not supported") {
		t.Fatalf("unexpected --aggressive output: %q", got)
	}
}

func TestSlashParity_ModelFlagsAndGuards(t *testing.T) {
	req := surface.ParseModelSwitchArgs("claude-sonnet-4 --provider anthropic --reasoning high --global")
	if req.Error != "" || req.Target != "claude-sonnet-4" || req.ExplicitProvider != "anthropic" || req.ReasoningEffort != "high" || !req.IsGlobal {
		t.Fatalf("unexpected ParseModelSwitchArgs: %+v", req)
	}
	if bad := surface.ParseModelSwitchArgs("gpt-5 --global --session"); bad.Error == "" {
		t.Fatalf("expected error combining --global and --session")
	}
	if !surface.IsNousHermesNonAgentic("NousResearch/Hermes-3-Llama-3.1-70B") {
		t.Fatalf("expected Nous Hermes 3 to be flagged non-agentic")
	}
	if surface.IsNousHermesNonAgentic("hermes-brain:qwen3-14b") {
		t.Fatalf("did not expect local Modelfile to be flagged non-agentic")
	}

	var switchedModel string
	var thinkingSet string
	h, p := setupParitySurface(t, func(method string, args map[string]any) (any, string) {
		switch method {
		case "getModelRegistryState":
			return map[string]any{
				"models": []map[string]any{
					{"provider": "anthropic", "id": "claude-sonnet-4"},
					{"provider": "openai", "id": "gpt-5.6-sol"},
				},
				"providers": map[string]any{
					"anthropic": map[string]any{"name": "anthropic", "configured": true},
					"openai":    map[string]any{"name": "openai", "configured": true},
				},
			}, ""
		case "setModel":
			if m, ok := args["model"].(map[string]any); ok {
				switchedModel = m["provider"].(string) + "/" + m["id"].(string)
			}
			return map[string]any{"success": true}, ""
		case "setThinkingLevel":
			thinkingSet, _ = args["level"].(string)
			return map[string]any{}, ""
		}
		return map[string]any{}, ""
	})

	h.runCommand("model", "sonnet --provider anthropic --reasoning high --global")
	if switchedModel != "anthropic/claude-sonnet-4" {
		t.Fatalf("expected anthropic/claude-sonnet-4, got %q", switchedModel)
	}
	if thinkingSet != "high" {
		t.Fatalf("expected thinking level 'high', got %q", thinkingSet)
	}
	rawCfg, _ := os.ReadFile(p.ConfigFile)
	if !strings.Contains(string(rawCfg), "default: claude-sonnet-4") || !strings.Contains(string(rawCfg), "provider: anthropic") {
		t.Fatalf("expected model persisted to config.yaml, got %q", string(rawCfg))
	}
}

func TestSlashParity_BranchRewindQueueSteerBtw(t *testing.T) {
	var forkedID, navigatedID, editorPrefill string
	var userMsgs []string
	entries := []json.RawMessage{
		json.RawMessage(`{"id":"e1","parentId":"","role":"user","content":"first question"}`),
		json.RawMessage(`{"id":"e2","parentId":"e1","role":"assistant","content":"first answer"}`),
		json.RawMessage(`{"id":"e3","parentId":"e2","role":"user","content":"second question"}`),
		json.RawMessage(`{"id":"e4","parentId":"e3","role":"assistant","content":"second answer"}`),
	}
	h, _ := setupParitySurface(t, func(method string, args map[string]any) (any, string) {
		switch method {
		case "watchSessionLog":
			if complete, _ := args["complete"].(bool); complete {
				return map[string]any{"entries": []json.RawMessage{}, "entryCount": len(entries), "hasMore": false, "leafId": "e4"}, ""
			}
			return map[string]any{"entries": entries, "entryCount": len(entries), "hasMore": false, "leafId": "e4"}, ""
		case "getLeafID":
			return map[string]any{"leafId": "e4"}, ""
		case "getSessionID":
			return map[string]any{"sessionId": "sess-1"}, ""
		case "fork":
			forkedID, _ = args["entryId"].(string)
			return map[string]any{"cancelled": false}, ""
		case "navigateTree":
			navigatedID, _ = args["targetId"].(string)
			return map[string]any{"cancelled": false}, ""
		case "ui.setEditorText":
			editorPrefill, _ = args["text"].(string)
			return map[string]any{}, ""
		case "sendUserMessage":
			if c, ok := args["content"].(string); ok {
				userMsgs = append(userMsgs, c)
			}
			return map[string]any{}, ""
		case "complete":
			return map[string]any{"text": "Quick side answer."}, ""
		}
		return map[string]any{}, ""
	})

	// /branch
	h.runCommand("branch", "--here explore-v2")
	if forkedID != "e4" {
		t.Fatalf("expected fork at leaf e4, got %q", forkedID)
	}
	if got := lastShownText(h); !strings.Contains(got, "Branched session") || !strings.Contains(got, "explore-v2") {
		t.Fatalf("unexpected /branch output: %q", got)
	}

	// /rewind 2
	h.runCommand("rewind", "2")
	if navigatedID != "e2" {
		t.Fatalf("expected navigateTree to e2, got %q", navigatedID)
	}
	if editorPrefill != "second question" {
		t.Fatalf("expected editor prefilled with 'second question', got %q", editorPrefill)
	}

	// /btw
	h.runCommand("btw", "what was the first question?")
	if got := lastShownText(h); !strings.Contains(got, "Quick side answer.") {
		t.Fatalf("unexpected /btw output: %q", got)
	}

	// /queue + /steer
	h.runCommand("queue", "list")
	if got := lastShownText(h); !strings.Contains(got, "Queue is empty") {
		t.Fatalf("unexpected /queue list output: %q", got)
	}
	h.runCommand("steer", "focus on tests")
	if len(userMsgs) == 0 || userMsgs[len(userMsgs)-1] != "focus on tests" {
		t.Fatalf("expected steer fallback to enqueue/send user message, got %v", userMsgs)
	}
}

func TestSlashParity_PersonalityCustomSkinsHeartbeatLoopDiff(t *testing.T) {
	h, p := setupParitySurface(t, func(method string, args map[string]any) (any, string) {
		return map[string]any{}, ""
	})

	// /personality bare lists built-ins; /personality pirate sets & persists
	h.runCommand("personality", "")
	if got := lastShownText(h); !strings.Contains(got, "Available Personalities") || !strings.Contains(got, "pirate") {
		t.Fatalf("unexpected /personality list: %q", got)
	}
	h.runCommand("personality", "pirate")
	if got := lastShownText(h); !strings.Contains(got, "Personality set to pirate") {
		t.Fatalf("unexpected /personality pirate output: %q", got)
	}
	rawCfg, _ := os.ReadFile(p.ConfigFile)
	if !strings.Contains(string(rawCfg), "personality: pirate") {
		t.Fatalf("expected display.personality persisted, got %q", string(rawCfg))
	}

	// Custom YAML skin under ~/.hermes/skins/
	skinsDir := filepath.Join(p.Home, "skins")
	if err := os.MkdirAll(skinsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	yamlSkin := "name: neon-custom\ndescription: Custom neon test skin\ncolors:\n  banner_title: \"#00FFAA\"\n  banner_accent: \"#FF00AA\"\n"
	if err := os.WriteFile(filepath.Join(skinsDir, "neon-custom.yaml"), []byte(yamlSkin), 0o644); err != nil {
		t.Fatal(err)
	}
	h.runCommand("skin", "list")
	if got := lastShownText(h); !strings.Contains(got, "neon-custom") {
		t.Fatalf("expected custom skin listed, got %q", got)
	}
	h.runCommand("skin", "neon-custom")
	if got := lastShownText(h); !strings.Contains(got, "Switched skin to neon-custom") {
		t.Fatalf("expected switch to custom skin, got %q", got)
	}

	// /heartbeat & /loop parsing + lifecycle
	h.runCommand("heartbeat", "every 10s too fast")
	if got := lastShownText(h); !strings.Contains(got, "at least 60s") {
		t.Fatalf("expected min interval rejection, got %q", got)
	}
	h.runCommand("heartbeat", "every 5m check build")
	if got := lastShownText(h); !strings.Contains(got, "Heartbeat set (every 5m)") {
		t.Fatalf("unexpected /heartbeat set output: %q", got)
	}
	h.runCommand("heartbeat", "clear")

	spec, err := surface.ParseLoopArgs("every 2m check ci --times 3 --until green")
	if err != nil || spec.IntervalSeconds != 120 || spec.Times != 3 || spec.Until != "green" || spec.Prompt != "check ci" {
		t.Fatalf("unexpected ParseLoopArgs: %+v err=%v", spec, err)
	}
	h.runCommand("loop", "2m check ci --times 2")
	if got := lastShownText(h); !strings.Contains(got, "Started /loop (every 2m)") {
		t.Fatalf("unexpected /loop start output: %q", got)
	}
	h.runCommand("loop", "stop")

	// /diff in a real git repo
	repo := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, string(out))
		}
	}
	run("init")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test")
	_ = os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644)
	run("add", "a.txt")
	run("commit", "-m", "init")
	_ = os.WriteFile(filepath.Join(repo, "a.txt"), []byte("two\n"), 0o644)
	t.Setenv("TERMINAL_CWD", repo)
	// /diff uses ctx.Cwd() first; verify it runs cleanly without crashing even in non-git temp dir.
	h.runCommand("diff", "--stat")
	if got := lastShownText(h); got == "" {
		t.Fatalf("expected non-empty /diff response")
	}
}

func TestCLIParity_SessionsExportFormatsPruneAndDoctor(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HERMES_HOME", home)
	paths.SetProfileOverride("")

	// Seed a PiG JSONL session file under PIG_HOME/agent/sessions
	pigHome := t.TempDir()
	t.Setenv("PIG_HOME", pigHome)
	sessDir := filepath.Join(pigHome, "agent", "sessions", "work")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sessFile := filepath.Join(sessDir, "2026-01-01_s1.jsonl")
	jsonl := strings.Join([]string{
		`{"type":"session","id":"sess-export-1","timestamp":"2026-01-01T00:00:00Z"}`,
		`{"type":"message","id":"m1","timestamp":"2026-01-01T00:01:00Z","message":{"role":"user","content":"hello world"}}`,
		`{"type":"message","id":"m2","timestamp":"2026-01-01T00:02:00Z","message":{"role":"assistant","content":"hi there"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(sessFile, []byte(jsonl), 0o644); err != nil {
		t.Fatal(err)
	}

	runCLI := func(args ...string) (string, string, int) {
		var outBuf, errBuf bytes.Buffer
		env := clihook.Env{Args: args, Stdout: &outBuf, Stderr: &errBuf, Getenv: os.Getenv}
		res := cli.Dispatch(env)
		if !res.Handled {
			t.Fatalf("command %v not handled", args)
		}
		return outBuf.String(), errBuf.String(), res.Exit
	}

	// browse
	out, _, code := runCLI("sessions", "browse")
	if code != 0 || !strings.Contains(out, "sess-export-1") {
		t.Fatalf("sessions browse failed (code=%d): %s", code, out)
	}

	// export html, qmd, jsonl, trace, and --only user-prompts
	for _, tc := range []struct {
		format string
		want   string
	}{
		{"html", "<!DOCTYPE html>"},
		{"qmd", "format: html"},
		{"jsonl", `"type":"session"`},
		{"trace", `"sessionId":"sess-export-1"`},
	} {
		out, errOut, code := runCLI("sessions", "export", "sess-export-1", "--format", tc.format)
		if code != 0 || !strings.Contains(out, tc.want) {
			t.Fatalf("sessions export --format %s failed (code=%d, err=%s): %s", tc.format, code, errOut, out)
		}
	}

	out, _, code = runCLI("sessions", "export", "sess-export-1", "--format", "md", "--only", "user-prompts")
	if code != 0 || !strings.Contains(out, "hello world") || strings.Contains(out, "hi there") {
		t.Fatalf("expected user-prompts only, got (code=%d): %s", code, out)
	}

	// prune --dry-run (filter by --source pig so mtime-based file age doesn't exclude fresh test file)
	out, _, code = runCLI("sessions", "prune", "--source", "pig", "--dry-run")
	if code != 0 || !strings.Contains(out, "Would prune 1 session") {
		t.Fatalf("expected prune dry-run match, got (code=%d): %s", code, out)
	}

	// doctor extended checks
	_ = os.WriteFile(filepath.Join(home, "config.yaml"), []byte("model:\n  default: grok-2\nsession_reset:\n  idle_minutes: 30\n"), 0o600)
	_ = os.WriteFile(filepath.Join(home, ".env"), []byte("FOO=bar\n"), 0o644)
	out, _, code = runCLI("doctor")
	if code != 0 {
		t.Fatalf("doctor returned %d: %s", code, out)
	}
	for _, want := range []string{"env file permissions too broad", "retired session reset", "retired xAI model", "profiles:", "terminal backend:"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected doctor output to contain %q, got:\n%s", want, out)
		}
	}
}
