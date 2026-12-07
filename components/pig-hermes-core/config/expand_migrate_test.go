package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExpandEnvRefsAndMigrateFile(t *testing.T) {
	t.Setenv("TEST_HERMES_MODEL", "claude-sonnet-4-6")
	t.Setenv("TEST_MCP_TOKEN", "tok_secret_12345")

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	envPath := filepath.Join(dir, ".env")
	yamlBody := strings.Join([]string{
		"_config_version: 20",
		"model:",
		"  default: ${TEST_HERMES_MODEL}",
		"  base_url: https://api.example.com/${env:TEST_MCP_TOKEN}",
		"agent:",
		"  verify_on_stop: auto",
		"delegation:",
		"  max_iterations: 50",
		"  max_concurrent_children: 3",
		"",
	}, "\n")
	if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(cfgPath, envPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Model != "claude-sonnet-4-6" {
		t.Fatalf("Model = %q, want expanded claude-sonnet-4-6", cfg.Model)
	}
	if cfg.BaseURL != "https://api.example.com/tok_secret_12345" {
		t.Fatalf("BaseURL = %q, want expanded env: ref", cfg.BaseURL)
	}
	// Non-env secret refs stay verbatim.
	if got := ExpandEnvRefs("${bitwarden:MY_ITEM}", nil); got != "${bitwarden:MY_ITEM}" {
		t.Fatalf("non-env ref mutated to %q", got)
	}

	mig, err := MigrateFile(cfgPath)
	if err != nil {
		t.Fatalf("MigrateFile failed: %v", err)
	}
	if mig.BelowFloor || mig.ToVersion != CurrentConfigVersion {
		t.Fatalf("unexpected migration result: %+v", mig)
	}
	if len(mig.Applied) < 3 {
		t.Fatalf("expected >=3 migrations applied, got %v", mig.Applied)
	}

	// Below-floor config is left untouched.
	oldPath := filepath.Join(dir, "old.yaml")
	_ = os.WriteFile(oldPath, []byte("_config_version: 8\n"), 0o644)
	oldRes, err := MigrateFile(oldPath)
	if err != nil || !oldRes.BelowFloor {
		t.Fatalf("expected BelowFloor=true for v8 config, got %+v err=%v", oldRes, err)
	}
}
