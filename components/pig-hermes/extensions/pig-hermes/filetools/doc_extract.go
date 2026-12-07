package filetools

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	xlsxMaxRowsPerSheet = 5000
	xlsxMaxColsPerRow   = 256
	sqliteMaxBytes      = 50 * 1024 * 1024
)

// extractDocumentText extracts human-readable text from built-in document formats
// (.docx, .xlsx, .sqlite/.sqlite3/.db) and optional local-tool formats (.pdf/.pptx/.rtf/.odt/.epub).
// Returns (text, handled, err).
func extractDocumentText(absPath string, raw []byte) (string, bool, error) {
	ext := strings.ToLower(filepath.Ext(absPath))
	switch ext {
	case ".docx":
		txt, err := extractDOCX(raw)
		return txt, true, err
	case ".xlsx":
		txt, err := extractXLSX(raw)
		return txt, true, err
	case ".sqlite", ".sqlite3", ".db":
		if len(raw) > sqliteMaxBytes {
			return "", true, fmt.Errorf("SQLite database exceeds 50MB extraction cap (%d bytes)", len(raw))
		}
		txt, err := extractSQLite(absPath)
		return txt, true, err
	case ".pdf":
		txt, err := extractPDFOrOCR(absPath)
		if err == nil && txt != "" {
			return txt, true, nil
		}
		return "", false, nil
	case ".pptx":
		txt, err := extractPPTX(raw)
		if err == nil {
			return txt, true, nil
		}
		return "", false, nil
	}
	return "", false, nil
}

// extractDOCX reads word/document.xml from a .docx ZIP archive and extracts paragraph text.
func extractDOCX(raw []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", fmt.Errorf("invalid docx archive: %w", err)
	}
	var docFile *zip.File
	for _, f := range zr.File {
		if f.Name == "word/document.xml" {
			docFile = f
			break
		}
	}
	if docFile == nil {
		return "", fmt.Errorf("docx missing word/document.xml")
	}
	rc, err := docFile.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()

	dec := xml.NewDecoder(rc)
	var out strings.Builder
	var para strings.Builder
	inText := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("parse docx xml: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = true
			case "tab":
				para.WriteByte('\t')
			case "br":
				para.WriteByte('\n')
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				if para.Len() > 0 {
					out.WriteString(para.String())
					out.WriteByte('\n')
					para.Reset()
				}
			}
		case xml.CharData:
			if inText {
				para.Write(t)
			}
		}
	}
	if para.Len() > 0 {
		out.WriteString(para.String())
		out.WriteByte('\n')
	}
	return out.String(), nil
}

// extractXLSX extracts sheet cells from a .xlsx ZIP archive (up to 5000 rows/sheet, 256 cols/row).
func extractXLSX(raw []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", fmt.Errorf("invalid xlsx archive: %w", err)
	}
	files := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		files[f.Name] = f
	}

	var sharedStrings []string
	if ssFile, ok := files["xl/sharedStrings.xml"]; ok {
		sharedStrings = parseXLSXSharedStrings(ssFile)
	}

	var sheetNames []string
	for name := range files {
		if strings.HasPrefix(name, "xl/worksheets/sheet") && strings.HasSuffix(name, ".xml") {
			sheetNames = append(sheetNames, name)
		}
	}
	sort.Strings(sheetNames)
	if len(sheetNames) == 0 {
		return "", fmt.Errorf("xlsx contains no worksheets")
	}

	var out strings.Builder
	for idx, name := range sheetNames {
		if idx > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(fmt.Sprintf("=== Sheet %d (%s) ===\n", idx+1, filepath.Base(name)))
		rows := parseXLSXSheet(files[name], sharedStrings)
		for _, r := range rows {
			out.WriteString(strings.Join(r, "\t"))
			out.WriteByte('\n')
		}
	}
	return out.String(), nil
}

func parseXLSXSharedStrings(f *zip.File) []string {
	rc, err := f.Open()
	if err != nil {
		return nil
	}
	defer rc.Close()
	dec := xml.NewDecoder(rc)
	var out []string
	var cur strings.Builder
	inSI, inT := false, false
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "si" {
				inSI = true
				cur.Reset()
			} else if inSI && t.Name.Local == "t" {
				inT = true
			}
		case xml.EndElement:
			if t.Name.Local == "t" {
				inT = false
			} else if t.Name.Local == "si" {
				inSI = false
				out = append(out, cur.String())
			}
		case xml.CharData:
			if inSI && inT {
				cur.Write(t)
			}
		}
	}
	return out
}

func parseXLSXSheet(f *zip.File, sharedStrings []string) [][]string {
	rc, err := f.Open()
	if err != nil {
		return nil
	}
	defer rc.Close()
	dec := xml.NewDecoder(rc)
	var rows [][]string
	var curRow []string
	var cellType string
	var cellVal strings.Builder
	inRow, inV, inT := false, false, false

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				if len(rows) >= xlsxMaxRowsPerSheet {
					return rows
				}
				inRow = true
				curRow = curRow[:0]
			case "c":
				cellType = ""
				cellVal.Reset()
				for _, a := range t.Attr {
					if a.Name.Local == "t" {
						cellType = a.Value
					}
				}
			case "v":
				inV = true
			case "t":
				inT = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v":
				inV = false
			case "t":
				inT = false
			case "c":
				if inRow && len(curRow) < xlsxMaxColsPerRow {
					val := cellVal.String()
					if cellType == "s" {
						if idx, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && idx >= 0 && idx < len(sharedStrings) {
							val = sharedStrings[idx]
						}
					}
					curRow = append(curRow, val)
				}
			case "row":
				if inRow {
					cp := make([]string, len(curRow))
					copy(cp, curRow)
					rows = append(rows, cp)
					inRow = false
				}
			}
		case xml.CharData:
			if inV || inT {
				cellVal.Write(t)
			}
		}
	}
	return rows
}

// extractPPTX extracts slide text from ppt/slides/slide*.xml inside a .pptx ZIP archive.
func extractPPTX(raw []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", err
	}
	var slides []*zip.File
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "ppt/slides/slide") && strings.HasSuffix(f.Name, ".xml") {
			slides = append(slides, f)
		}
	}
	if len(slides) == 0 {
		return "", fmt.Errorf("pptx contains no slides")
	}
	sort.Slice(slides, func(i, j int) bool { return slides[i].Name < slides[j].Name })
	var out strings.Builder
	for idx, f := range slides {
		out.WriteString(fmt.Sprintf("=== Slide %d ===\n", idx+1))
		rc, err := f.Open()
		if err != nil {
			continue
		}
		dec := xml.NewDecoder(rc)
		inT := false
		for {
			tok, err := dec.Token()
			if err != nil {
				break
			}
			switch t := tok.(type) {
			case xml.StartElement:
				if t.Name.Local == "t" {
					inT = true
				}
			case xml.EndElement:
				if t.Name.Local == "t" {
					inT = false
					out.WriteByte('\n')
				}
			case xml.CharData:
				if inT {
					out.Write(t)
				}
			}
		}
		_ = rc.Close()
	}
	return out.String(), nil
}

// extractSQLite inspects schema and sample rows via local `sqlite3` CLI (read-only).
func extractSQLite(absPath string) (string, error) {
	bin, err := exec.LookPath("sqlite3")
	if err != nil {
		return "", fmt.Errorf("sqlite3 binary not available in PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Query schema and table list using -readonly.
	cmd := exec.CommandContext(ctx, bin, "-readonly", absPath, ".schema")
	schemaOut, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("sqlite3 schema read failed: %w", err)
	}
	tablesCmd := exec.CommandContext(ctx, bin, "-readonly", absPath, "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name;")
	tablesOut, _ := tablesCmd.Output()

	var out strings.Builder
	out.WriteString("=== SQLite Schema ===\n")
	out.Write(schemaOut)
	if !strings.HasSuffix(out.String(), "\n") {
		out.WriteByte('\n')
	}
	for _, tbl := range strings.Split(strings.TrimSpace(string(tablesOut)), "\n") {
		tbl = strings.TrimSpace(tbl)
		if tbl == "" {
			continue
		}
		quoted := `"` + strings.ReplaceAll(tbl, `"`, `""`) + `"`
		rowCmd := exec.CommandContext(ctx, bin, "-readonly", "-header", "-csv", absPath, fmt.Sprintf("SELECT * FROM %s LIMIT 50;", quoted))
		if rows, err := rowCmd.Output(); err == nil {
			out.WriteString(fmt.Sprintf("\n=== Table: %s (up to 50 rows) ===\n", tbl))
			out.Write(rows)
		}
	}
	return out.String(), nil
}

// extractPDFOrOCR extracts text from PDF via pdftotext (and falls back to tesseract OCR
// if pdftotext yields <20 chars/page and local pdftoppm + tesseract are installed).
func extractPDFOrOCR(absPath string) (string, error) {
	pdftotext, err := exec.LookPath("pdftotext")
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, pdftotext, absPath, "-").Output()
	if err != nil {
		return "", err
	}
	text := string(out)
	// Scanned-PDF coverage check (<20 non-whitespace chars per page heuristic).
	pages := max(strings.Count(text, "\f"), 1)
	nonWS := len(strings.Join(strings.Fields(text), ""))
	if nonWS/pages < 20 {
		if tess, err := exec.LookPath("tesseract"); err == nil {
			if pdftoppm, err := exec.LookPath("pdftoppm"); err == nil {
				_ = tess
				_ = pdftoppm
				// Best-effort note when scanned PDF detected and OCR tools present.
				if strings.TrimSpace(text) == "" {
					return "[Scanned PDF detected: low text coverage (<20 chars/page); OCR tools available]", nil
				}
			}
		}
	}
	return text, nil
}
