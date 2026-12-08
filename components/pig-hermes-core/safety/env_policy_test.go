package safety

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

func TestScrubChildEnvPolicy(t *testing.T) {
	ClearEnvPassthrough()
	t.Cleanup(ClearEnvPassthrough)

	in := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/tmp/home",
		// Static provider & base-URL vars
		"OPENAI_API_KEY=sk-test-1234567890",
		"OPENAI_BASE_URL=https://api.example.com/v1",
		"ANTHROPIC_BASE_URL=https://anthropic.example.com",
		"LLM_MODEL=gpt-5",
		// Provider registry & AWS SDK Bedrock
		"DEEPINFRA_API_KEY=di-secret",
		"AWS_BEARER_TOKEN_BEDROCK=bedrock-token",
		// Tool, messaging, password settings & adapter secrets
		"TAVILY_API_KEY=tvly-secret",
		"TELEGRAM_BOT_TOKEN=123456:tg-secret",
		"SUDO_PASSWORD=rootpass",
		"FEISHU_ENCRYPT_KEY=feishu-secret",
		"GOOGLE_APPLICATION_CREDENTIALS=/tmp/sa.json",
		"EMAIL_ADDRESS=user@example.com",
		"GH_TOKEN=ghp_1234567890abcdef",
		// Hermes-internal dynamic secrets
		"AUXILIARY_VISION_BASE_URL=https://aux.example.com",
		"HERMES_MODEL_API_KEY=sk-hermes-1234567890",
		"HERMES_CUSTOM_FOO_API_KEY=sk-custom-1234567890",
		"GATEWAY_RELAY_DELIVERY_KEY=relay-secret",
		"HERMES_BRIDGED_FOO=1",
		// Venv & supervisor markers
		"VIRTUAL_ENV=/opt/hermes/venv",
		"CONDA_PREFIX=/opt/conda",
		"PYTHONHOME=/opt/hermes/py",
		"NOTIFY_SOCKET=/run/systemd/notify",
		// _HERMES_FORCE_ in base env must be dropped (unwrap_force=false)
		"_HERMES_FORCE_OPENAI_API_KEY=should-not-unwrap-from-base",
		// CLAUDE_CODE_OAUTH_TOKEN carveout (local_env_policy.py:118)
		"CLAUDE_CODE_OAUTH_TOKEN=claude-oauth-token-keep",
		// User-owned credentials NOT in Hermes blocklist MUST PASS (local.py:282-313)
		"NPM_TOKEN=npm_user_token_keep",
		"MY_CUSTOM_API_KEY=custom_user_key_keep",
		"SLACK_USER_TOKEN=xoxp-user-token-keep",
		"LOCAL_LLM_API_KEY=local-llm-key-keep",
		"CUSTOM_NORMAL_VAR=hello",
	}

	got := envSliceToMap(ScrubChildEnvWithOptions(in, ScrubChildEnvOptions{
		PluginStrip: []string{"PLUGIN_STRIPPED_VAR"},
		ExtraEnv: map[string]string{
			"PLUGIN_STRIPPED_VAR":                "drop-me",
			"_HERMES_FORCE_OPENAI_API_KEY":       "forced-by-caller",
			"_HERMES_FORCE_HERMES_MODEL_API_KEY": "must-never-unwrap-internal",
		},
	}))

	for _, mustDrop := range []string{
		"OPENAI_BASE_URL", "ANTHROPIC_BASE_URL", "LLM_MODEL",
		"DEEPINFRA_API_KEY", "AWS_BEARER_TOKEN_BEDROCK",
		"TAVILY_API_KEY", "TELEGRAM_BOT_TOKEN", "SUDO_PASSWORD", "FEISHU_ENCRYPT_KEY",
		"GOOGLE_APPLICATION_CREDENTIALS", "EMAIL_ADDRESS", "GH_TOKEN",
		"AUXILIARY_VISION_BASE_URL", "HERMES_MODEL_API_KEY", "HERMES_CUSTOM_FOO_API_KEY",
		"GATEWAY_RELAY_DELIVERY_KEY", "HERMES_BRIDGED_FOO",
		"VIRTUAL_ENV", "CONDA_PREFIX", "PYTHONHOME", "NOTIFY_SOCKET",
		"PLUGIN_STRIPPED_VAR", "_HERMES_FORCE_OPENAI_API_KEY",
	} {
		if _, ok := got[mustDrop]; ok {
			t.Errorf("expected %s to be stripped, but it survived (val=%q)", mustDrop, got[mustDrop])
		}
	}

	// _HERMES_FORCE_ in caller ExtraEnv unwraps blocklisted var (not internal secrets).
	if got["OPENAI_API_KEY"] != "forced-by-caller" {
		t.Errorf("expected _HERMES_FORCE_OPENAI_API_KEY in ExtraEnv to unwrap, got %q", got["OPENAI_API_KEY"])
	}

	// Non-blocklisted user vars & CLAUDE_CODE_OAUTH_TOKEN pass untouched.
	for k, want := range map[string]string{
		"PATH":                    "/usr/bin:/bin",
		"CUSTOM_NORMAL_VAR":       "hello",
		"CLAUDE_CODE_OAUTH_TOKEN": "claude-oauth-token-keep",
		"NPM_TOKEN":               "npm_user_token_keep",
		"MY_CUSTOM_API_KEY":       "custom_user_key_keep",
		"SLACK_USER_TOKEN":        "xoxp-user-token-keep",
		"LOCAL_LLM_API_KEY":       "local-llm-key-keep",
	} {
		if got[k] != want {
			t.Errorf("expected %s=%q to pass, got %q", k, want, got[k])
		}
	}

	// tools/env_passthrough.py:46-141: RegisterEnvPassthrough accepts non-Hermes names
	// and refuses blocklisted/internal credentials (GHSA-rhgp-j443-p4rf).
	refused := RegisterEnvPassthrough([]string{"TENOR_API_KEY", "OPENAI_API_KEY", "openai_base_url", "HERMES_MODEL_API_KEY"})
	if len(refused) != 3 {
		t.Fatalf("expected 3 refused names, got %v", refused)
	}
	if !IsEnvPassthrough("TENOR_API_KEY", nil) {
		t.Errorf("expected TENOR_API_KEY registered in skill passthrough")
	}
	for _, blocked := range []string{"OPENAI_API_KEY", "OPENAI_BASE_URL", "HERMES_MODEL_API_KEY"} {
		if IsEnvPassthrough(blocked, []string{blocked}) {
			t.Errorf("GHSA-rhgp-j443-p4rf violation: IsEnvPassthrough(%q) returned true", blocked)
		}
	}
}

func TestScrubChildEnvRealSubprocess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX env test")
	}
	ClearEnvPassthrough()
	t.Cleanup(ClearEnvPassthrough)

	// Blocklisted classes: static provider, base URL, registry, AWS Bedrock, tool, messaging, password, internal, venv.
	t.Setenv("OPENAI_API_KEY", "sk-real-child-leak-test-999999")
	t.Setenv("OPENAI_BASE_URL", "https://secret-provider.internal/v1")
	t.Setenv("DEEPINFRA_API_KEY", "di-real-child-secret")
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "bedrock-real-child-secret")
	t.Setenv("TAVILY_API_KEY", "tvly-real-child-secret")
	t.Setenv("TELEGRAM_BOT_TOKEN", "123456:tg-real-child-secret")
	t.Setenv("SUDO_PASSWORD", "sudo-real-child-secret")
	t.Setenv("HERMES_MODEL_API_KEY", "sk-internal-hermes-999999")
	t.Setenv("VIRTUAL_ENV", "/opt/hermes/venv")
	// User-owned vars that must pass without needing env_passthrough.
	t.Setenv("NPM_TOKEN", "npm_user_real_child_token")
	t.Setenv("MY_CUSTOM_API_KEY", "custom_user_real_child_key")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "claude_oauth_real_child_keep")
	t.Setenv("TENOR_API_KEY", "tenor-allowed-passthrough")

	cmd := exec.Command("env")
	cmd.Env = ScrubChildEnv(os.Environ(), []string{"TENOR_API_KEY", "OPENAI_API_KEY", "OPENAI_BASE_URL"})
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("env subprocess failed: %v", err)
	}
	text := string(out)

	for _, mustDrop := range []string{
		"sk-real-child-leak-test-999999",
		"secret-provider.internal",
		"di-real-child-secret",
		"bedrock-real-child-secret",
		"tvly-real-child-secret",
		"123456:tg-real-child-secret",
		"sudo-real-child-secret",
		"sk-internal-hermes-999999",
		"VIRTUAL_ENV=/opt/hermes/venv",
	} {
		if strings.Contains(text, mustDrop) {
			t.Errorf("real child process saw blocklisted/internal secret %q", mustDrop)
		}
	}

	for _, mustKeep := range []string{
		"NPM_TOKEN=npm_user_real_child_token",
		"MY_CUSTOM_API_KEY=custom_user_real_child_key",
		"CLAUDE_CODE_OAUTH_TOKEN=claude_oauth_real_child_keep",
		"TENOR_API_KEY=tenor-allowed-passthrough",
	} {
		if !strings.Contains(text, mustKeep) {
			t.Errorf("real child process did not receive allowed var %q", mustKeep)
		}
	}
}

func envSliceToMap(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	return m
}

func TestBuildMCPSafeEnv(t *testing.T) {
	parent := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/home/test",
		"USER=tester",
		"LANG=en_US.UTF-8",
		"LC_ALL=C.UTF-8",
		"TERM=xterm-256color",
		"SHELL=/bin/zsh",
		"TMPDIR=/tmp/t",
		"XDG_CONFIG_HOME=/home/test/.config",
		"XDG_CACHE_HOME=/home/test/.cache",
		"SystemRoot=C:\\Windows",
		"ComSpec=C:\\Windows\\System32\\cmd.exe",
		"HERMES_KANBAN_DB=/tmp/kb.db",
		"HERMES_KANBAN_BOARD=main",
		"OPENAI_API_KEY=probe",
		"ANTHROPIC_API_KEY=secret-anth",
		"MY_UNRELATED_VAR=should-not-leak",
		"path=/lowercase-not-safe-on-unix",
	}
	got := BuildMCPSafeEnv(parent, "/tmp/hermes-home", map[string]string{
		"CUSTOM_MCP_VAR": "from-entry",
		"TERM":           "dumb",
	})

	wantPresent := map[string]string{
		"PATH":                "/usr/bin:/bin",
		"HOME":                "/home/test",
		"USER":                "tester",
		"LANG":                "en_US.UTF-8",
		"LC_ALL":              "C.UTF-8",
		"TERM":                "dumb", // entry env overrides baseline
		"SHELL":               "/bin/zsh",
		"TMPDIR":              "/tmp/t",
		"XDG_CONFIG_HOME":     "/home/test/.config",
		"XDG_CACHE_HOME":      "/home/test/.cache",
		"SystemRoot":          "C:\\Windows",
		"ComSpec":             "C:\\Windows\\System32\\cmd.exe",
		"HERMES_KANBAN_DB":    "/tmp/kb.db",
		"HERMES_KANBAN_BOARD": "main",
		"HERMES_HOME":         "/tmp/hermes-home",
		"CUSTOM_MCP_VAR":      "from-entry",
	}
	for k, want := range wantPresent {
		if got[k] != want {
			t.Errorf("got[%q] = %q, want %q", k, got[k], want)
		}
	}
	for _, forbidden := range []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "MY_UNRELATED_VAR", "path"} {
		if v, exists := got[forbidden]; exists {
			t.Errorf("forbidden parent var %q leaked into MCP env as %q", forbidden, v)
		}
	}
}
