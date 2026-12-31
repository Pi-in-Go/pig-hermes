package filetools

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/internal/testctx"
)

func TestWriteFileYAMLAndTOMLSyntaxCheck(t *testing.T) {
	dir := t.TempDir()
	st := newState(config.Default())

	// Invalid YAML (tab indent) refused
	res, err := st.executeWriteFile(testctx.New(t, ""), map[string]any{
		"path":    filepath.Join(dir, "bad.yaml"),
		"content": "root:\n\tchild: 1\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if tr, ok := res.(sdk.ToolResult); !ok || !tr.IsError {
		t.Fatalf("expected invalid YAML refused, got %+v", res)
	}

	// Valid YAML succeeds
	res, err = st.executeWriteFile(testctx.New(t, ""), map[string]any{
		"path":    filepath.Join(dir, "good.yaml"),
		"content": "root:\n  child: 1\n  items: [a, b]\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if tr, ok := res.(sdk.ToolResult); !ok || tr.IsError {
		t.Fatalf("expected valid YAML accepted, got %+v", res)
	}

	// Invalid TOML (missing =) refused
	res, err = st.executeWriteFile(testctx.New(t, ""), map[string]any{
		"path":    filepath.Join(dir, "bad.toml"),
		"content": "[section]\nnot_a_key_value_line\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if tr, ok := res.(sdk.ToolResult); !ok || !tr.IsError {
		t.Fatalf("expected invalid TOML refused, got %+v", res)
	}

	// Valid TOML succeeds
	res, err = st.executeWriteFile(testctx.New(t, ""), map[string]any{
		"path":    filepath.Join(dir, "good.toml"),
		"content": "[section]\nname = \"hermes\"\ncount = 3\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if tr, ok := res.(sdk.ToolResult); !ok || tr.IsError {
		t.Fatalf("expected valid TOML accepted, got %+v", res)
	}
}

func TestWriteFileSandboxMirrorSoftGuardAndBypass(t *testing.T) {
	dir := t.TempDir()
	mirrorFile := filepath.Join(dir, "sandboxes", "docker", "task1", "home", ".hermes", "notes.txt")
	st := newState(config.Default())

	// Without cross_profile=true -> soft guard error
	res, err := st.executeWriteFile(testctx.New(t, ""), map[string]any{
		"path":    mirrorFile,
		"content": "hello",
	})
	if err != nil {
		t.Fatal(err)
	}
	tr, ok := res.(sdk.ToolResult)
	if !ok || !tr.IsError || !strings.Contains(tr.Content, "cross_profile=true") {
		t.Fatalf("expected sandbox mirror warning, got %+v", res)
	}

	// With cross_profile=true -> succeeds
	res, err = st.executeWriteFile(testctx.New(t, ""), map[string]any{
		"path":          mirrorFile,
		"content":       "hello",
		"cross_profile": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if tr, ok := res.(sdk.ToolResult); !ok || tr.IsError {
		t.Fatalf("expected cross_profile=true bypass to succeed, got %+v", res)
	}
}

func TestPostWriteLintDeltaAndMultiLangSuppression(t *testing.T) {
	dir := t.TempDir()

	// 1. Pre-existing Python syntax error + no new errors introduced -> reports concise pre-existing notice.
	pyPath := filepath.Join(dir, "broken.py")
	preBroken := "def ok(:\n    pass\n"
	postSameErr := "def ok(:\n    return 1\n"
	if err := os.WriteFile(pyPath, []byte(postSameErr), 0o644); err != nil {
		t.Fatal(err)
	}
	deltaMsg := runPostWriteLintDelta(pyPath, &preBroken, postSameErr)
	if !strings.Contains(deltaMsg, "Lint warning (python)") || !strings.Contains(deltaMsg, "Pre-existing lint errors") {
		t.Fatalf("expected pre-existing lint notice, got %q", deltaMsg)
	}

	// 2. JSON edit introducing a new error on top of a clean pre-write reports the error.
	jsonPath := filepath.Join(dir, "cfg.json")
	preCleanJSON := `{"a": 1}`
	postBrokenJSON := `{"a": `
	jsonWarn := runPostWriteLintDelta(jsonPath, &preCleanJSON, postBrokenJSON)
	if !strings.Contains(jsonWarn, "Lint warning (json)") {
		t.Fatalf("expected json lint warning, got %q", jsonWarn)
	}

	// 3. Ancestor tsconfig.json suppresses single-file tsc check.
	if err := os.WriteFile(filepath.Join(dir, "tsconfig.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	nestedTS := filepath.Join(dir, "src", "app.ts")
	if !hasAncestorTSConfig(nestedTS) {
		t.Fatalf("expected hasAncestorTSConfig(%q) = true", nestedTS)
	}
	if _, warn := checkSyntaxLint(nestedTS, "export const x = 1;\n", nestedTS); warn != "" {
		t.Fatalf("expected tsc suppressed with ancestor tsconfig.json, got %q", warn)
	}

	// 4. Unusable linter outputs (upstream _LINTER_UNUSABLE_PATTERNS) are suppressed cleanly.
	if !looksLikeLinterUnusable("go", "go: cannot find main module, but found .git/config") {
		t.Fatalf("expected go missing-module output to be treated as unusable linter")
	}
	if !looksLikeLinterUnusable("npx", "This is not the tsc command you are looking for") {
		t.Fatalf("expected npx missing-tsc output to be treated as unusable linter")
	}
	if !looksLikeLinterUnusable("rustfmt", "error: not a workspace") {
		t.Fatalf("expected rustfmt non-workspace output to be treated as unusable linter")
	}
}
