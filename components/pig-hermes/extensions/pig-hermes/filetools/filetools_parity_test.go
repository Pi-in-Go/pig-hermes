package filetools

import (
	"encoding/binary"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/internal/testctx"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
)

func TestFileToolsParityReadAndWriteGuards(t *testing.T) {
	dir := t.TempDir()
	st := newState(config.Default())

	// 1. UTF-16 LE BOM decoding
	u16Path := filepath.Join(dir, "utf16.txt")
	encoded := utf16.Encode([]rune("hello utf16\nline two\n"))
	buf := []byte{0xFF, 0xFE}
	for _, u := range encoded {
		var b [2]byte
		binary.LittleEndian.PutUint16(b[:], u)
		buf = append(buf, b[:]...)
	}
	_ = os.WriteFile(u16Path, buf, 0o644)
	resAny, _ := st.executeReadFile(testctx.New(t, ""), map[string]any{"path": u16Path})
	res := resAny.(sdk.ToolResult)
	if res.IsError || !strings.Contains(res.Content, "1|hello utf16") {
		t.Fatalf("UTF-16 LE read failed: %+v", res)
	}

	// 2. Merge conflict marker counting
	confPath := filepath.Join(dir, "conflict.txt")
	_ = os.WriteFile(confPath, []byte("<<<<<<< HEAD\nfoo\n=======\nbar\n>>>>>>> branch\n"), 0o644)
	resAny, _ = st.executeReadFile(testctx.New(t, ""), map[string]any{"path": confPath})
	res = resAny.(sdk.ToolResult)
	if d, ok := res.Details.(map[string]any); !ok || d["conflict_markers"] != 1 {
		t.Fatalf("expected conflict_markers=1, got %+v", res.Details)
	}

	// 3. Missing file suggestions
	_ = os.WriteFile(filepath.Join(dir, "config_sample.txt"), []byte("ok\n"), 0o644)
	resAny, _ = st.executeReadFile(testctx.New(t, ""), map[string]any{"path": filepath.Join(dir, "config_sampl.txt")})
	res = resAny.(sdk.ToolResult)
	if !res.IsError || !strings.Contains(res.Content, "config_sample.txt") {
		t.Fatalf("expected similar-filename suggestion, got: %s", res.Content)
	}

	// 4. Project .env read block & blocked device path
	envPath := filepath.Join(dir, ".env")
	_ = os.WriteFile(envPath, []byte("SECRET=123\n"), 0o600)
	resAny, _ = st.executeReadFile(testctx.New(t, ""), map[string]any{"path": envPath})
	res = resAny.(sdk.ToolResult)
	if !res.IsError || !strings.Contains(res.Content, "read denied") {
		t.Fatalf("expected .env read block, got: %+v", res)
	}
	resAny, _ = st.executeReadFile(testctx.New(t, ""), map[string]any{"path": "/dev/zero"})
	res = resAny.(sdk.ToolResult)
	if !res.IsError || !strings.Contains(res.Content, "read denied") {
		t.Fatalf("expected /dev/zero read block, got: %+v", res)
	}

	// 5. Image redirect mentions vision_analyze
	imgPath := filepath.Join(dir, "photo.jpg")
	_ = os.WriteFile(imgPath, []byte("\xff\xd8\xff\xe0"), 0o644)
	resAny, _ = st.executeReadFile(testctx.New(t, ""), map[string]any{"path": imgPath})
	res = resAny.(sdk.ToolResult)
	if !res.IsError || !strings.Contains(res.Content, "vision_analyze") {
		t.Fatalf("expected vision_analyze redirect, got: %+v", res)
	}

	// 6. Write guards: binary document refusal, read_file line-numbered content refusal, invalid JSON fail-closed, protected instruction file
	resAny, _ = st.executeWriteFile(testctx.New(t, ""), map[string]any{"path": filepath.Join(dir, "doc.docx"), "content": "text"})
	if !resAny.(sdk.ToolResult).IsError {
		t.Fatalf("expected binary document write refusal")
	}
	resAny, _ = st.executeWriteFile(testctx.New(t, ""), map[string]any{"path": filepath.Join(dir, "bad.txt"), "content": "  1|foo\n  2|bar\n  3|baz\n"})
	if !resAny.(sdk.ToolResult).IsError {
		t.Fatalf("expected read_file line-numbered content refusal")
	}
	resAny, _ = st.executeWriteFile(testctx.New(t, ""), map[string]any{"path": filepath.Join(dir, "bad.json"), "content": "{invalid json"})
	if !resAny.(sdk.ToolResult).IsError {
		t.Fatalf("expected invalid JSON fail-closed refusal")
	}
	resAny, _ = st.executeWriteFile(testctx.New(t, ""), map[string]any{"path": filepath.Join(dir, "AGENTS.md"), "content": "# hi"})
	if !resAny.(sdk.ToolResult).IsError || !strings.Contains(resAny.(sdk.ToolResult).Content, "protected_instruction_write") {
		t.Fatalf("expected protected instruction file refusal, got: %+v", resAny)
	}

	// 7. Post-write SHA-256 verification returned in details
	goodJSON := filepath.Join(dir, "good.json")
	resAny, _ = st.executeWriteFile(testctx.New(t, ""), map[string]any{"path": goodJSON, "content": `{"ok":true}`})
	res = resAny.(sdk.ToolResult)
	if res.IsError {
		t.Fatalf("valid JSON write failed: %+v", res)
	}
	if d, ok := res.Details.(map[string]any); !ok || d["sha256"] == "" {
		t.Fatalf("expected sha256 in write_file details, got: %+v", res.Details)
	}
}
