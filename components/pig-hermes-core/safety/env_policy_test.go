package safety

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

func TestScrubChildEnvPolicy(t *testing.T) {
	in := []string{
		"PATH=/usr/bin:/bin",
		"HOME=/tmp/home",
		"OPENAI_API_KEY=sk-test-1234567890",
		"OPENAI_BASE_URL=https://api.example.com/v1",
		"ANTHROPIC_BASE_URL=https://anthropic.example.com",
		"LLM_MODEL=gpt-5",
		"GOOGLE_APPLICATION_CREDENTIALS=/tmp/sa.json",
		"EMAIL_ADDRESS=user@example.com",
		"GH_TOKEN=ghp_1234567890abcdef",
		"AUXILIARY_VISION_BASE_URL=https://aux.example.com",
		"HERMES_MODEL_API_KEY=sk-hermes-1234567890",
		"HERMES_CUSTOM_FOO_API_KEY=sk-custom-1234567890",
		"GATEWAY_RELAY_DELIVERY_KEY=relay-secret",
		"VIRTUAL_ENV=/opt/hermes/venv",
		"PYTHONHOME=/opt/hermes/py",
		"NOTIFY_SOCKET=/run/systemd/notify",
		"CLAUDE_CODE_OAUTH_TOKEN=claude-oauth-token-keep",
		"TENOR_API_KEY=tenor-third-party-key",
		"CUSTOM_NORMAL_VAR=hello",
	}

	// Default (empty passthrough): all blocklisted + internal + venv + credential-shaped stripped.
	got := envSliceToMap(ScrubChildEnv(in, nil))
	for _, mustDrop := range []string{
		"OPENAI_API_KEY", "OPENAI_BASE_URL", "ANTHROPIC_BASE_URL", "LLM_MODEL",
		"GOOGLE_APPLICATION_CREDENTIALS", "EMAIL_ADDRESS", "GH_TOKEN",
		"AUXILIARY_VISION_BASE_URL", "HERMES_MODEL_API_KEY", "HERMES_CUSTOM_FOO_API_KEY",
		"GATEWAY_RELAY_DELIVERY_KEY", "VIRTUAL_ENV", "PYTHONHOME", "NOTIFY_SOCKET",
		"TENOR_API_KEY",
	} {
		if _, ok := got[mustDrop]; ok {
			t.Errorf("expected %s to be stripped by default, but it survived", mustDrop)
		}
	}
	if got["PATH"] != "/usr/bin:/bin" || got["CUSTOM_NORMAL_VAR"] != "hello" || got["CLAUDE_CODE_OAUTH_TOKEN"] != "claude-oauth-token-keep" {
		t.Errorf("safe/carveout vars missing: %+v", got)
	}

	// GHSA-rhgp-j443-p4rf: env_passthrough allows third-party TENOR_API_KEY,
	// but MUST refuse blocklisted/internal credentials (OPENAI_API_KEY, OPENAI_BASE_URL, HERMES_MODEL_API_KEY).
	gotPass := envSliceToMap(ScrubChildEnv(in, []string{"TENOR_API_KEY", "OPENAI_API_KEY", "openai_base_url", "HERMES_MODEL_API_KEY"}))
	if gotPass["TENOR_API_KEY"] != "tenor-third-party-key" {
		t.Errorf("expected third-party TENOR_API_KEY to pass through when listed in env_passthrough")
	}
	for _, mustStayBlocked := range []string{"OPENAI_API_KEY", "OPENAI_BASE_URL", "HERMES_MODEL_API_KEY"} {
		if _, ok := gotPass[mustStayBlocked]; ok {
			t.Errorf("GHSA-rhgp-j443-p4rf violation: %s bypassed blocklist via env_passthrough", mustStayBlocked)
		}
	}
}

func TestScrubChildEnvRealSubprocess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX env test")
	}
	t.Setenv("OPENAI_API_KEY", "sk-real-child-leak-test-999999")
	t.Setenv("OPENAI_BASE_URL", "https://secret-provider.internal/v1")
	t.Setenv("LLM_MODEL", "secret-model-id")
	t.Setenv("HERMES_MODEL_API_KEY", "sk-internal-hermes-999999")
	t.Setenv("TENOR_API_KEY", "tenor-allowed-via-passthrough")

	// 1. Default scrub: none of the secrets appear in child `env`.
	cmd := exec.Command("env")
	cmd.Env = ScrubChildEnv(os.Environ(), nil)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("env subprocess failed: %v", err)
	}
	text := string(out)
	for _, needle := range []string{
		"sk-real-child-leak-test-999999",
		"secret-provider.internal",
		"secret-model-id",
		"sk-internal-hermes-999999",
		"tenor-allowed-via-passthrough",
	} {
		if strings.Contains(text, needle) {
			t.Errorf("real child process saw secret %q in env output", needle)
		}
	}

	// 2. With env_passthrough: third-party TENOR_API_KEY passes, provider keys stay blocked.
	cmd2 := exec.Command("env")
	cmd2.Env = ScrubChildEnv(os.Environ(), []string{"TENOR_API_KEY", "OPENAI_API_KEY", "OPENAI_BASE_URL"})
	out2, err := cmd2.CombinedOutput()
	if err != nil {
		t.Fatalf("env subprocess 2 failed: %v", err)
	}
	text2 := string(out2)
	if !strings.Contains(text2, "TENOR_API_KEY=tenor-allowed-via-passthrough") {
		t.Errorf("expected TENOR_API_KEY in child env with env_passthrough")
	}
	if strings.Contains(text2, "sk-real-child-leak-test-999999") || strings.Contains(text2, "secret-provider.internal") {
		t.Errorf("blocklisted provider env leaked via env_passthrough")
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
