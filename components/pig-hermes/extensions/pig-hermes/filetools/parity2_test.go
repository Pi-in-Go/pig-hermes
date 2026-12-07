package filetools

import (
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/internal/testctx"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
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
