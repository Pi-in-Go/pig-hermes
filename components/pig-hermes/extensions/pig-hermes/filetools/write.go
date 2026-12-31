package filetools

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/checkpoints"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/safety"
)

var sensitivePathPrefixes = []string{
	"/etc/",
	"/boot/",
	"/usr/lib/systemd/",
	"/private/etc/",
	"/private/var/db/",
	"/private/var/root/",
}

var sensitiveExactPaths = map[string]bool{
	"/var/run/docker.sock": true,
	"/run/docker.sock":     true,
}

var sensitiveBaseNames = map[string]bool{
	".env":             true,
	"id_rsa":           true,
	"id_ed25519":       true,
	"id_ecdsa":         true,
	"id_dsa":           true,
	".netrc":           true,
	".pgpass":          true,
	".npmrc":           true,
	".pypirc":          true,
	".git-credentials": true,
}

func (s *state) writeFileToolDef() sdk.ToolDefinition {
	return sdk.ToolDefinition{
		Name:        "write_file",
		Label:       "Write File",
		Description: "Write or overwrite a file atomically, creating parent directories as needed. Guards sensitive system and secret paths.",
		Parameters: sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Path to the file to write.",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "Full text content to write to the file.",
				},
				"cross_profile": map[string]any{
					"type":        "boolean",
					"description": "Set to true to explicitly bypass the sandbox/container mirror soft guard.",
				},
			},
			"required": []string{"path", "content"},
		},
		Execute: s.executeWriteFile,
	}
}

var readFileLineNumPrefixRe = regexp.MustCompile(`(?m)^\s*\d+\|`)

func (s *state) executeWriteFile(ctx sdk.Context, params map[string]any) (any, error) {
	rawPath, ok := paramString(params, "path")
	if !ok || strings.TrimSpace(rawPath) == "" {
		return errResult("write_file: missing required field 'path'"), nil
	}
	content, ok := paramString(params, "content")
	if !ok {
		return errResult("write_file: missing required field 'content'"), nil
	}

	if msg := safety.GetNTNamespaceError(rawPath, "Write"); msg != "" {
		return errResult("write_file: " + msg), nil
	}
	absPath, err := resolvePath(safeCwd(ctx), rawPath)
	if err != nil {
		return errResult(fmt.Sprintf("write_file: %v", err)), nil
	}

	// Refuse overwriting binary documents (.docx, .xlsx, .pdf, .sqlite, ...).
	if safety.IsBinaryDocumentPath(absPath) {
		return errResult(fmt.Sprintf("write_file: refusing to overwrite binary document %q with text content", rawPath)), nil
	}

	// Refuse writing content that looks like read_file line-numbered output.
	if looksLikeReadFileOutput(content) {
		return errResult("write_file: content appears to contain read_file line-number prefixes (e.g. '  1| ...'); strip line numbers before writing"), nil
	}

	// Fail-closed syntax check for .json, .yaml/.yml, and .toml files before writing.
	ext := strings.ToLower(filepath.Ext(absPath))
	if ext == ".json" {
		var js any
		if err := json.Unmarshal([]byte(content), &js); err != nil {
			return errResult(fmt.Sprintf("write_file: refusing to write invalid JSON to %q: %v", rawPath, err)), nil
		}
	} else if err := validateStructuredSyntax(ext, content); err != nil {
		return errResult(fmt.Sprintf("write_file: refusing to write invalid %s to %q: %v", strings.ToUpper(strings.TrimPrefix(ext, ".")), rawPath, err)), nil
	}

	// Sandbox/container mirror soft guard (bypassed with cross_profile=true).
	crossProfile := paramBool(params, "cross_profile", false)
	if !crossProfile {
		if warn := safety.GetSandboxMirrorWarning(absPath); warn != "" {
			return errResult("write_file: " + warn), nil
		}
		if s.cfg != nil && s.cfg.Raw != nil {
			if mirrorPrefix := strings.TrimSpace(s.cfg.Raw["terminal.container_mirror_home"]); mirrorPrefix != "" {
				if warn := safety.GetContainerMirrorWarning(absPath, mirrorPrefix); warn != "" {
					return errResult("write_file: " + warn), nil
				}
			}
		}
	}

	if err := s.checkStaleness(absPath); err != nil {
		return errResult(fmt.Sprintf("write_file: %v", err)), nil
	}

	// Compute rewrite hint when overwriting an existing >=20KB file with >=80% identical lines,
	// retain existing file text for post-write lint filtering, and compute a proposed diff
	// preview for approval prompts.
	rewriteHint := ""
	preview := generateUnifiedDiff(absPath, "", content)
	var preContentPtr *string
	if existing, err := os.ReadFile(absPath); err == nil {
		prev := string(existing)
		preContentPtr = &prev
		preview = generateUnifiedDiff(absPath, prev, content)
		if len(existing) >= 20*1024 && lineOverlapRatio(prev, content) >= 0.80 {
			rewriteHint = "Note: >=80% of this >=20KB file was unchanged; prefer `patch` for targeted edits."
		}
	}
	if err := s.checkWriteGuardWithPreview(ctx, rawPath, absPath, preview); err != nil {
		return errResult(fmt.Sprintf("write_file: %v", err)), nil
	}

	if mgr := checkpoints.Default(); mgr != nil && s.cfg != nil && s.checkpointsEnabled() {
		if cwd := safeCwd(ctx); cwd != "" {
			_, _ = mgr.EnsureTurnSnapshot(cwd, "before write_file "+filepath.Base(absPath))
		}
	}
	expectedSum := sha256.Sum256([]byte(content))
	if err := atomicWriteFile(absPath, []byte(content)); err != nil {
		return errResult(fmt.Sprintf("write_file: %v", err)), nil
	}

	// Post-write SHA-256 verification confirming written bytes persisted intact.
	if persisted, err := os.ReadFile(absPath); err == nil {
		actualSum := sha256.Sum256(persisted)
		if actualSum != expectedSum {
			return errResult(fmt.Sprintf("write_file: post-write SHA-256 verification failed for %q", absPath)), nil
		}
	}

	if info, err := os.Stat(absPath); err == nil {
		s.recordRead(absPath, info, true)
	}

	lineCount := countLines(content)
	byteCount := len(content)
	msg := fmt.Sprintf("Wrote %d bytes (%d lines) to %s", byteCount, lineCount, absPath)
	if rewriteHint != "" {
		msg += "\n" + rewriteHint
	}
	details := map[string]any{
		"path":   absPath,
		"bytes":  byteCount,
		"lines":  lineCount,
		"sha256": hex.EncodeToString(expectedSum[:]),
	}
	if lintWarn := runPostWriteLintDelta(absPath, preContentPtr, content); lintWarn != "" {
		msg += "\n" + lintWarn
		details["lint_warning"] = lintWarn
	}
	return okResult(msg, details), nil
}

func looksLikeReadFileOutput(content string) bool {
	lines := strings.Split(content, "\n")
	if len(lines) < 3 {
		return false
	}
	matches := 0
	checked := 0
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		checked++
		if readFileLineNumPrefixRe.MatchString(l) {
			matches++
		}
		if checked >= 10 {
			break
		}
	}
	return checked >= 3 && matches == checked
}

func lineOverlapRatio(a, b string) float64 {
	aLines := strings.Split(a, "\n")
	if len(aLines) == 0 {
		return 0
	}
	bSet := make(map[string]int, len(aLines))
	for _, l := range strings.Split(b, "\n") {
		bSet[l]++
	}
	matched := 0
	for _, l := range aLines {
		if bSet[l] > 0 {
			matched++
			bSet[l]--
		}
	}
	return float64(matched) / float64(len(aLines))
}

// checkWriteGuard enforces hard-denied system/credential paths, HERMES_WRITE_SAFE_ROOT,
// and approval-gated classes (ssh_config_write, shell_rc_write, protected_instruction_write).
func (s *state) checkWriteGuard(ctx sdk.Context, rawPath, absPath string) error {
	return s.checkWriteGuardWithPreview(ctx, rawPath, absPath, "")
}

func (s *state) checkWriteGuardWithPreview(ctx sdk.Context, rawPath, absPath, preview string) error {
	resolved := filepath.Clean(absPath)
	if real, err := filepath.EvalSymlinks(absPath); err == nil {
		resolved = filepath.Clean(real)
	} else if parentReal, err := filepath.EvalSymlinks(filepath.Dir(absPath)); err == nil {
		resolved = filepath.Join(parentReal, filepath.Base(absPath))
	}
	norm := filepath.ToSlash(resolved)

	if isActiveHermesConfigPath(norm) {
		return fmt.Errorf("refusing to write active Hermes config file %q (protected against self-modification)", absPath)
	}
	if sensitiveExactPaths[norm] {
		return fmt.Errorf("refusing to write sensitive system path %q", absPath)
	}
	for _, prefix := range sensitivePathPrefixes {
		if strings.HasPrefix(norm, prefix) {
			return fmt.Errorf("refusing to write sensitive system path %q", absPath)
		}
	}

	// Check safe write roots (HERMES_WRITE_SAFE_ROOT) unconditionally.
	if msg := safety.CheckSafeWriteRoots(resolved); msg != "" {
		return fmt.Errorf("%s", msg)
	}

	// Secret/key path guard and approval classes (bypassable via Yolo, approvals.mode=off, or explicit config flag).
	if s.cfg != nil && (s.cfg.IsYolo() || s.cfg.EffectiveApprovalMode() == "off" || strings.EqualFold(s.cfg.Raw["file_tools.allow_sensitive_writes"], "true")) {
		return nil
	}

	// Hard-denied credential files/dirs from safety.GetWriteBlockError.
	if msg := safety.GetWriteBlockError(rawPath, resolved); msg != "" {
		return fmt.Errorf("%s", msg)
	}

	// Approval-required write classes: ssh_config_write, shell_rc_write, protected_instruction_write.
	reason := ""
	if cls := safety.WriteApprovalClass(resolved); cls != "" {
		switch cls {
		case "ssh_config_write":
			reason = "SSH config file (ssh_config_write)"
		case "shell_rc_write":
			reason = "shell startup/rc file (shell_rc_write)"
		case "protected_instruction_write":
			reason = "protected agent instruction file (protected_instruction_write)"
		}
	}
	if reason == "" {
		reason = sensitiveSecretReason(norm)
	}
	if reason == "" {
		return nil
	}

	if safeHasUI(ctx) {
		prompt := fmt.Sprintf("Write to %s (%s)?", absPath, reason)
		if trimmed := strings.TrimSpace(preview); trimmed != "" {
			const maxPreviewChars = 4000
			if len(trimmed) > maxPreviewChars {
				trimmed = trimmed[:maxPreviewChars] + "\n… (diff truncated)"
			}
			prompt += "\n\nProposed change:\n" + trimmed
		}
		confirmed, err := ctx.Confirm(
			"Confirm sensitive file write",
			prompt,
		)
		if err != nil {
			return fmt.Errorf("sensitive path guard (%s): confirmation failed: %v", reason, err)
		}
		if ok, _ := confirmed.(bool); ok {
			return nil
		}
		return fmt.Errorf("write to sensitive path %q (%s) denied by user", absPath, reason)
	}

	return fmt.Errorf("refusing to write sensitive path %q (%s); enable yolo mode to override", absPath, reason)
}
func sensitiveSecretReason(slashPath string) string {
	lower := strings.ToLower(slashPath)
	base := filepath.Base(lower)

	if sensitiveBaseNames[base] {
		return "secret/credential file " + base
	}
	if strings.HasPrefix(base, ".env.") && !strings.HasSuffix(base, ".example") && !strings.HasSuffix(base, ".sample") && !strings.HasSuffix(base, ".template") {
		return "environment secret file " + base
	}
	ext := filepath.Ext(base)
	if ext == ".pem" || ext == ".key" || ext == ".p12" || ext == ".pfx" {
		return "private key/certificate file " + base
	}
	if strings.Contains(lower, "/.ssh/") || strings.HasSuffix(lower, "/.ssh") {
		return "SSH configuration/key path"
	}
	if strings.HasSuffix(lower, "/.aws/credentials") || strings.HasSuffix(lower, "/.kube/config") {
		return "cloud/cluster credential file"
	}
	return ""
}

// atomicWriteFile creates parent directories and atomically writes data via temp file + rename.
// If absPath is a symlink, it resolves the symlink target and atomically writes to the real target
// so the symlink itself is preserved.
func atomicWriteFile(absPath string, data []byte) error {
	targetPath := absPath
	if linfo, err := os.Lstat(absPath); err == nil && linfo.Mode()&os.ModeSymlink != 0 {
		resolved, err := filepath.EvalSymlinks(absPath)
		if err != nil {
			return fmt.Errorf("resolve symlink target %q: %w", absPath, err)
		}
		targetPath = resolved
	}
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create parent directory: %w", err)
	}

	perm := os.FileMode(0o644)
	if info, err := os.Stat(targetPath); err == nil {
		if info.IsDir() {
			return fmt.Errorf("%q is a directory", targetPath)
		}
		perm = info.Mode().Perm()
	}

	tmp, err := os.CreateTemp(dir, ".pig-hermes-tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}

	if err := os.Rename(tmpName, targetPath); err != nil {
		return fmt.Errorf("atomic rename: %w", err)
	}
	cleanup = false
	return nil
}

func countLines(s string) int {
	if s == "" {
		return 0
	}
	trimmed := strings.TrimSuffix(s, "\n")
	return strings.Count(trimmed, "\n") + 1
}
