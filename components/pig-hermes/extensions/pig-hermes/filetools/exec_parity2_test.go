package filetools

import (
	"archive/zip"
	"bytes"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/internal/testctx"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
)

func buildTestZIP(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestReadFileDOCXAndXLSXAndSQLiteExtraction(t *testing.T) {
	dir := t.TempDir()
	st := newState(config.Default())

	// 1. .docx extraction
	docxBytes := buildTestZIP(t, map[string]string{
		"word/document.xml": `<w:document><w:body><w:p><w:r><w:t>Hello Hermes DOCX</w:t></w:r></w:p></w:body></w:document>`,
	})
	docxPath := filepath.Join(dir, "sample.docx")
	if err := os.WriteFile(docxPath, docxBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := st.executeReadFile(testctx.New(t, ""), map[string]any{"path": docxPath})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.(sdk.ToolResult)
	if tr.IsError || !strings.Contains(tr.Content, "Hello Hermes DOCX") {
		t.Fatalf("expected docx text extracted, got %+v", tr)
	}

	// 2. .xlsx extraction
	xlsxBytes := buildTestZIP(t, map[string]string{
		"xl/sharedStrings.xml":     `<sst><si><t>Name</t></si><si><t>Score</t></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c t="s"><v>0</v></c><c t="s"><v>1</v></c></row><row><c><v>42</v></c></row></sheetData></worksheet>`,
	})
	xlsxPath := filepath.Join(dir, "sheet.xlsx")
	if err := os.WriteFile(xlsxPath, xlsxBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = st.executeReadFile(testctx.New(t, ""), map[string]any{"path": xlsxPath})
	if err != nil {
		t.Fatal(err)
	}
	tr = res.(sdk.ToolResult)
	if tr.IsError || !strings.Contains(tr.Content, "Name\tScore") || !strings.Contains(tr.Content, "42") {
		t.Fatalf("expected xlsx sheet extracted, got %+v", tr)
	}

	// 3. .sqlite extraction (when sqlite3 CLI is present)
	if sqliteBin, err := exec.LookPath("sqlite3"); err == nil {
		dbPath := filepath.Join(dir, "test.sqlite")
		if out, err := exec.Command(sqliteBin, dbPath, "CREATE TABLE items (id INT, name TEXT); INSERT INTO items VALUES (1, 'hermes');").CombinedOutput(); err != nil {
			t.Fatalf("sqlite3 setup failed: %v %s", err, out)
		}
		res, err = st.executeReadFile(testctx.New(t, ""), map[string]any{"path": dbPath})
		if err != nil {
			t.Fatal(err)
		}
		tr = res.(sdk.ToolResult)
		if tr.IsError || !strings.Contains(tr.Content, "CREATE TABLE items") || !strings.Contains(tr.Content, "hermes") {
			t.Fatalf("expected sqlite schema & rows extracted, got %+v", tr)
		}
	}
}

func TestPatchEscapeDriftAutocorrectAndPostWriteLint(t *testing.T) {
	dir := t.TempDir()
	st := newState(config.Default())

	// Escape drift autocorrect: file has literal `"hello"`, model sends `\"hello\"`.
	p := filepath.Join(dir, "sample.py")
	if err := os.WriteFile(p, []byte("msg = \"hello\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := st.executePatch(testctx.New(t, ""), map[string]any{
		"mode":       "replace",
		"path":       p,
		"old_string": `msg = \"hello\"`,
		"new_string": `msg = \"world\"`,
	})
	if err != nil {
		t.Fatal(err)
	}
	tr := res.(sdk.ToolResult)
	if tr.IsError || !strings.Contains(tr.Content, "escape_drift_autocorrect") {
		t.Fatalf("expected escape_drift_autocorrect match, got %+v", tr)
	}
	after, _ := os.ReadFile(p)
	if !strings.Contains(string(after), `msg = "world"`) {
		t.Fatalf("expected unescaped replacement, got %q", string(after))
	}

	// Post-write lint catches broken Python syntax on write_file.
	badPy := filepath.Join(dir, "broken.py")
	res, err = st.executeWriteFile(testctx.New(t, ""), map[string]any{
		"path":    badPy,
		"content": "def broken(:\n    pass\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	tr = res.(sdk.ToolResult)
	if tr.IsError {
		t.Fatalf("write_file should succeed with lint warning, got error: %+v", tr)
	}
	if _, err := exec.LookPath("python3"); err == nil {
		if !strings.Contains(tr.Content, "Lint warning (python)") {
			t.Fatalf("expected post-write python lint warning, got %q", tr.Content)
		}
	}
}
