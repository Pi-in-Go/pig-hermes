package safety

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Constants matching upstream agent/file_safety.py and hermes_cli/home_data_layout.py.
var (
	HomeCredentialFiles = []string{".netrc", "_netrc", ".pgpass", ".npmrc", ".pypirc", ".git-credentials"}
	HomeCredentialDirs  = []string{".ssh", ".aws", ".gnupg", ".kube", ".docker", ".azure", ".config/gh", ".config/gcloud"}
	ShellRCFiles        = []string{".bashrc", ".bash_profile", ".zshrc", ".zprofile", ".profile", ".kshrc", ".cshrc", ".tcshrc"}

	// CredentialNameGlobs are case-folded basename patterns identifying credential
	// material wherever it resides. Matches upstream agent/file_safety.py:CREDENTIAL_NAME_GLOBS.
	CredentialNameGlobs = append([]string{
		".env*", ".envrc", "*.pem", "*.key", "*.p12", "*.pfx",
		"id_rsa*", "id_dsa*", "id_ecdsa*", "id_ed25519*", "*_history",
	}, HomeCredentialFiles...)

	BlockedProjectEnvBasenames = map[string]bool{
		".env":            true,
		".env.local":      true,
		".env.production": true,
		".env.staging":    true,
		".env.prod":       true,
		".env.secret":     true,
		".env.secrets":    true,
	}

	BlockedDevicePaths = map[string]bool{
		"/dev/zero":       true,
		"/dev/random":     true,
		"/dev/urandom":    true,
		"/dev/full":       true,
		"/dev/stdin":      true,
		"/dev/stdout":     true,
		"/dev/stderr":     true,
		"/dev/tty":        true,
		"/dev/console":    true,
		"/dev/kmsg":       true,
		"/dev/mem":        true,
		"/dev/kmem":       true,
		"/proc/self/fd/0": true,
		"/proc/self/fd/1": true,
		"/proc/self/fd/2": true,
	}

	HermesReadDeniedFiles = []string{
		".env", ".op.env", "auth.json", "auth.lock",
		".anthropic_oauth.json", "webhook_subscriptions.json",
		"google_token.json", "google_client_secret.json", "google_oauth_pending.json",
		"bws_cache.json", "bws_cache.enc.json", "op_cache.json", "photon-sidecar.json",
		"cache/bws_cache.json", "cache/bws_cache.enc.json", "cache/op_cache.json", "runtime/photon-sidecar.json",
		"auth/google_oauth.json",
	}

	HermesWriteDeniedFiles = []string{
		".env", ".op.env", ".anthropic_oauth.json",
		"auth/google_oauth.json",
		"google_token.json", "google_client_secret.json", "google_oauth_pending.json",
		"bws_cache.json", "bws_cache.enc.json", "op_cache.json", "photon-sidecar.json",
		"cache/bws_cache.json", "cache/bws_cache.enc.json", "cache/op_cache.json", "runtime/photon-sidecar.json",
	}

	HermesCredentialDirs = []string{
		"mcp-tokens", "vault", "pairing", "platforms/pairing",
		"whatsapp/session", "platforms/whatsapp/session",
		"matrix/store", "platforms/matrix/store",
		"backend_migration",
	}

	ProtectedInstructionBasenames = map[string]bool{
		"AGENTS.md":                       true,
		"CLAUDE.md":                       true,
		"SOUL.md":                         true,
		".cursorrules":                    true,
		"COPILOT.md":                      true,
		".github/copilot-instructions.md": true,
	}

	BinaryDocumentExtensions = map[string]bool{
		".docx":    true,
		".xlsx":    true,
		".xls":     true,
		".pptx":    true,
		".pdf":     true,
		".sqlite":  true,
		".sqlite3": true,
		".db":      true,
	}
)

// DenyKey normalizes a path for deny-list comparisons: case-folded on darwin/windows,
// exact on Linux. Matches upstream agent/file_safety.py:deny_key.
func DenyKey(p string) string {
	clean := filepath.Clean(p)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.ToLower(clean)
	}
	return clean
}

// DenyPathUnder reports whether resolved equals base or lies beneath it under DenyKey semantics.
func DenyPathUnder(resolved, base string) bool {
	target := DenyKey(resolved)
	root := strings.TrimRight(DenyKey(base), string(os.PathSeparator))
	if target == root {
		return true
	}
	return strings.HasPrefix(target, root+string(os.PathSeparator))
}

// IsNTNamespacePath reports whether path uses a Windows NT/device namespace prefix
// (\??\, \\.\, \\?\UNC\, GLOBALROOT) that can bypass normalization or trigger SMB leaks.
func IsNTNamespacePath(raw string) bool {
	s := strings.TrimSpace(raw)
	low := strings.ToLower(s)
	return strings.HasPrefix(low, `\??\`) ||
		strings.HasPrefix(low, `\\.\`) ||
		strings.HasPrefix(low, `\\?\unc\`) ||
		strings.Contains(low, `globalroot`)
}

// GetNTNamespaceError returns a denial message if path uses an NT namespace prefix.
func GetNTNamespaceError(raw, verb string) string {
	if !IsNTNamespacePath(raw) {
		return ""
	}
	if verb == "" {
		verb = "Access"
	}
	return fmt.Sprintf("%s denied: '%s' uses a Windows NT/device namespace prefix (\\??\\, \\\\.\\, \\\\?\\UNC\\, or GLOBALROOT). Use a normal absolute path instead.", verb, raw)
}

// IsBlockedDevicePath reports whether resolved is a blocked infinite/special device or /proc/self/fd path.
func IsBlockedDevicePath(resolved string) bool {
	clean := filepath.Clean(resolved)
	if BlockedDevicePaths[clean] {
		return true
	}
	if strings.HasPrefix(clean, "/dev/fd/") || strings.HasPrefix(clean, "/proc/self/fd/") {
		return true
	}
	return false
}

// ResolveGuardHomes returns the deduplicated set of user homes to protect.
func ResolveGuardHomes() []string {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || p == "/" {
			return
		}
		if r, err := filepath.EvalSymlinks(p); err == nil && r != "" {
			p = r
		}
		p = filepath.Clean(p)
		key := DenyKey(p)
		if !seen[key] {
			seen[key] = true
			out = append(out, p)
		}
	}
	if h, err := os.UserHomeDir(); err == nil {
		add(h)
	}
	add(os.Getenv("HOME"))
	return out
}

// ResolveHermesHomes returns the active HERMES_HOME, the default ~/.hermes root,
// and any sibling profile homes under ~/.hermes/profiles/*.
func ResolveHermesHomes() []string {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || p == "/" {
			return
		}
		if r, err := filepath.EvalSymlinks(p); err == nil && r != "" {
			p = r
		}
		p = filepath.Clean(p)
		key := DenyKey(p)
		if !seen[key] {
			seen[key] = true
			out = append(out, p)
		}
	}
	if envHome := os.Getenv("HERMES_HOME"); envHome != "" {
		add(envHome)
	}
	for _, uh := range ResolveGuardHomes() {
		root := filepath.Join(uh, ".hermes")
		add(root)
		profilesDir := filepath.Join(root, "profiles")
		if entries, err := os.ReadDir(profilesDir); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					add(filepath.Join(profilesDir, e.Name()))
				}
			}
		}
	}
	return out
}

// GetReadBlockError returns a denial message if path is read-blocked:
// NT namespace, blocked device/proc path, project .env basename, or Hermes credential store.
func GetReadBlockError(rawPath, resolved string) string {
	if msg := GetNTNamespaceError(rawPath, "Read"); msg != "" {
		return msg
	}
	if IsBlockedDevicePath(resolved) {
		return fmt.Sprintf("read denied: %q is a blocked device or special stream path", rawPath)
	}
	base := strings.ToLower(filepath.Base(resolved))
	if BlockedProjectEnvBasenames[base] {
		return fmt.Sprintf("read denied: %q is a protected project environment file (%s)", rawPath, base)
	}
	for _, hh := range ResolveHermesHomes() {
		for _, f := range HermesReadDeniedFiles {
			if DenyKey(resolved) == DenyKey(filepath.Join(hh, f)) {
				return fmt.Sprintf("read denied: %q is a protected Hermes credential store", rawPath)
			}
		}
		for _, d := range HermesCredentialDirs {
			if DenyPathUnder(resolved, filepath.Join(hh, d)) {
				return fmt.Sprintf("read denied: %q is inside a protected Hermes credential directory", rawPath)
			}
		}
	}
	return ""
}

// CheckSafeWriteRoots enforces HERMES_WRITE_SAFE_ROOT when set.
// Returns an error string if the env var is set and resolved falls outside all safe roots.
func CheckSafeWriteRoots(resolved string) string {
	raw := strings.TrimSpace(os.Getenv("HERMES_WRITE_SAFE_ROOT"))
	if raw == "" {
		return ""
	}
	resolvedCanon := resolved
	if r, err := filepath.EvalSymlinks(resolved); err == nil && r != "" {
		resolvedCanon = r
	} else if r, err := filepath.EvalSymlinks(filepath.Dir(resolved)); err == nil && r != "" {
		resolvedCanon = filepath.Join(r, filepath.Base(resolved))
	}
	parts := filepath.SplitList(raw)
	for _, root := range parts {
		root = strings.TrimSpace(root)
		if root == "" {
			continue
		}
		if r, err := filepath.EvalSymlinks(root); err == nil && r != "" {
			root = r
		}
		if DenyPathUnder(resolvedCanon, root) || DenyPathUnder(resolved, root) {
			return ""
		}
	}
	return fmt.Sprintf("write denied: %q is outside HERMES_WRITE_SAFE_ROOT", resolved)
}

// GetWriteBlockError returns a hard denial message if path must never be written.
func GetWriteBlockError(rawPath, resolved string) string {
	if msg := GetNTNamespaceError(rawPath, "Write"); msg != "" {
		return msg
	}
	if msg := CheckSafeWriteRoots(resolved); msg != "" {
		return msg
	}
	// Exact system files and prefixes
	for _, sysFile := range []string{"/etc/sudoers", "/etc/passwd", "/etc/shadow"} {
		if DenyKey(resolved) == DenyKey(sysFile) || DenyKey(resolved) == DenyKey("/private"+sysFile) {
			return fmt.Sprintf("write denied: %q is a protected system file", rawPath)
		}
	}
	for _, sysDir := range []string{"/etc/sudoers.d", "/etc/systemd"} {
		if DenyPathUnder(resolved, sysDir) || DenyPathUnder(resolved, "/private"+sysDir) {
			return fmt.Sprintf("write denied: %q is inside a protected system directory", rawPath)
		}
	}
	// Home credential files & directories (except ~/.ssh/config which is approval-gated)
	for _, uh := range ResolveGuardHomes() {
		sshConfig := filepath.Join(uh, ".ssh", "config")
		if DenyKey(resolved) == DenyKey(sshConfig) {
			continue
		}
		for _, f := range HomeCredentialFiles {
			if DenyKey(resolved) == DenyKey(filepath.Join(uh, f)) {
				return fmt.Sprintf("write denied: %q is a protected credential file", rawPath)
			}
		}
		for _, d := range HomeCredentialDirs {
			if DenyPathUnder(resolved, filepath.Join(uh, d)) {
				return fmt.Sprintf("write denied: %q is inside a protected credential directory", rawPath)
			}
		}
	}
	// Hermes credential stores across all profiles
	for _, hh := range ResolveHermesHomes() {
		for _, f := range HermesWriteDeniedFiles {
			if DenyKey(resolved) == DenyKey(filepath.Join(hh, f)) {
				return fmt.Sprintf("write denied: %q is a protected Hermes credential file", rawPath)
			}
		}
		for _, d := range HermesCredentialDirs {
			if DenyPathUnder(resolved, filepath.Join(hh, d)) {
				return fmt.Sprintf("write denied: %q is inside a protected Hermes credential directory", rawPath)
			}
		}
	}
	return ""
}

// WriteApprovalClass classifies a path that requires human approval before writing:
// returns ("ssh_config_write" | "shell_rc_write" | "protected_instruction_write" | "").
func WriteApprovalClass(resolved string) string {
	for _, uh := range ResolveGuardHomes() {
		if DenyKey(resolved) == DenyKey(filepath.Join(uh, ".ssh", "config")) {
			return "ssh_config_write"
		}
		for _, rc := range ShellRCFiles {
			if DenyKey(resolved) == DenyKey(filepath.Join(uh, rc)) {
				return "shell_rc_write"
			}
		}
	}
	base := filepath.Base(resolved)
	if ProtectedInstructionBasenames[base] {
		return "protected_instruction_write"
	}
	return ""
}

// IsBinaryDocumentPath reports whether path has a binary document extension (.docx, .xlsx, .pdf, .sqlite, ...).
func IsBinaryDocumentPath(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return BinaryDocumentExtensions[ext]
}

// MirrorTargetInfo holds resolved sandbox/container mirror classification metadata.
// Matches upstream agent/file_safety.py:classify_sandbox_mirror_target / classify_container_mirror_target.
type MirrorTargetInfo struct {
	TargetPath string
	MirrorRoot string
	InnerPath  string
}

// ClassifySandboxMirrorTarget detects paths under .../sandboxes/<backend>/<task>/home/.hermes/<inner>.
func ClassifySandboxMirrorTarget(rawPath string) *MirrorTargetInfo {
	clean := filepath.Clean(rawPath)
	if real, err := filepath.EvalSymlinks(clean); err == nil {
		clean = filepath.Clean(real)
	}
	slashed := filepath.ToSlash(clean)
	parts := strings.Split(slashed, "/")
	for i := range parts {
		if parts[i] == "sandboxes" && i+5 < len(parts) && parts[i+3] == "home" && parts[i+4] == ".hermes" {
			mirrorRoot := strings.Join(parts[:i+5], "/")
			if mirrorRoot == "" && strings.HasPrefix(slashed, "/") {
				mirrorRoot = "/"
			}
			inner := strings.Join(parts[i+5:], "/")
			return &MirrorTargetInfo{
				TargetPath: clean,
				MirrorRoot: filepath.FromSlash(mirrorRoot),
				InnerPath:  inner,
			}
		}
	}
	return nil
}

// GetSandboxMirrorWarning returns a model-facing soft-guard warning when rawPath lands in a sandbox mirror.
func GetSandboxMirrorWarning(rawPath string) string {
	info := ClassifySandboxMirrorTarget(rawPath)
	if info == nil {
		return ""
	}
	return fmt.Sprintf(
		"Refusing write to %q (%s): this path is inside a per-task mirror created by a non-local terminal backend (docker/daytona/etc.). Writes here land on a copy that the host Hermes process never reads — the authoritative file is likely %q under the real HERMES_HOME. To bypass this guard after explicit user direction, retry the call with cross_profile=true.",
		info.TargetPath, info.MirrorRoot, info.InnerPath,
	)
}

// ClassifyContainerMirrorTarget detects writes landing inside a bind-mounted container home prefix.
func ClassifyContainerMirrorTarget(rawPath, mirrorPrefix string) *MirrorTargetInfo {
	if strings.TrimSpace(mirrorPrefix) == "" {
		return nil
	}
	target := filepath.Clean(rawPath)
	mirror := filepath.Clean(mirrorPrefix)
	if !DenyPathUnder(target, mirror) {
		return nil
	}
	rel, err := filepath.Rel(mirror, target)
	if err != nil {
		return nil
	}
	return &MirrorTargetInfo{
		TargetPath: target,
		MirrorRoot: mirror,
		InnerPath:  filepath.ToSlash(rel),
	}
}

// GetContainerMirrorWarning returns a model-facing soft-guard warning when rawPath lands in a container mirror.
func GetContainerMirrorWarning(rawPath, mirrorPrefix string) string {
	info := ClassifyContainerMirrorTarget(rawPath, mirrorPrefix)
	if info == nil {
		return ""
	}
	return fmt.Sprintf(
		"Refusing write to %q (%s): this path is inside the container's bind-mounted home — a per-task mirror that the host Hermes process never reads. The authoritative file is %q under the real HERMES_HOME. To bypass after explicit user direction, retry with cross_profile=true.",
		info.TargetPath, info.MirrorRoot, info.InnerPath,
	)
}

// IsCredentialName reports whether basename matches CredentialNameGlobs (case-folded).
// Matches upstream agent/file_safety.py:is_credential_name.
func IsCredentialName(name string) bool {
	base := strings.ToLower(strings.TrimSpace(filepath.Base(strings.ReplaceAll(name, `\`, "/"))))
	if base == "" || base == "." || base == "/" {
		return false
	}
	for _, glob := range CredentialNameGlobs {
		if ok, err := filepath.Match(strings.ToLower(glob), base); err == nil && ok {
			return true
		}
	}
	return false
}

// IsBroadRoot reports whether resolved is `/` (or drive root) or a protected guard home directory.
// Matches upstream agent/file_safety.py:is_broad_root.
func IsBroadRoot(resolved string) bool {
	clean := filepath.Clean(strings.TrimSpace(resolved))
	if clean == "" {
		return false
	}
	if realP, err := filepath.EvalSymlinks(clean); err == nil && realP != "" {
		clean = filepath.Clean(realP)
	}
	if filepath.Dir(clean) == clean {
		return true
	}
	key := DenyKey(clean)
	for _, gh := range ResolveGuardHomes() {
		if DenyKey(gh) == key {
			return true
		}
	}
	return false
}

// CredentialLocations returns normalized DenyKey file paths and directory prefixes across
// user home credential stores and all Hermes homes.
// Matches upstream agent/file_safety.py:credential_locations.
func CredentialLocations() (files map[string]bool, dirs []string) {
	files = make(map[string]bool)
	seenDirs := make(map[string]bool)
	addFile := func(p string) {
		if r, err := filepath.EvalSymlinks(p); err == nil && r != "" {
			p = r
		}
		files[DenyKey(p)] = true
	}
	addDir := func(p string) {
		if r, err := filepath.EvalSymlinks(p); err == nil && r != "" {
			p = r
		}
		k := DenyKey(p)
		if !seenDirs[k] {
			seenDirs[k] = true
			dirs = append(dirs, k)
		}
	}
	for _, uh := range ResolveGuardHomes() {
		for _, f := range HomeCredentialFiles {
			addFile(filepath.Join(uh, f))
		}
		for _, d := range HomeCredentialDirs {
			addDir(filepath.Join(uh, d))
		}
	}
	for _, hh := range ResolveHermesHomes() {
		for _, f := range HermesReadDeniedFiles {
			addFile(filepath.Join(hh, f))
		}
		for _, d := range HermesCredentialDirs {
			addDir(filepath.Join(hh, d))
		}
	}
	return files, dirs
}
