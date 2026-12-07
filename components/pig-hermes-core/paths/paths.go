// Package paths resolves Hermes home and profile directories.
// Matches hermes-agent/hermes_constants.py:72-215.
package paths

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

var (
	validProfileRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	profileOverrideMu sync.RWMutex
	profileOverride   string
)

// SetProfileOverride sets an explicit in-process Hermes profile name (e.g. from -p/--profile)
// without mutating process-global environment variables. Pass "" to clear.
func SetProfileOverride(name string) {
	profileOverrideMu.Lock()
	defer profileOverrideMu.Unlock()
	profileOverride = strings.TrimSpace(name)
}

// ProfileOverride returns the current in-process profile override, or "".
func ProfileOverride() string {
	profileOverrideMu.RLock()
	defer profileOverrideMu.RUnlock()
	return profileOverride
}

// DropInDiscoveryStatus describes the effective native Hermes harness discovery
// state and where that decision came from.
type DropInDiscoveryStatus struct {
	Disabled   bool   // true when native Hermes drop-in discovery is disabled
	Source     string // "env", "project", "global", or "default"
	SourcePath string // env var name (for "env") or settings.json path (for "project"/"global")
}

// DefaultAgentDir returns the global PiG coding agent directory:
// $PIG_CODING_AGENT_DIR when set, otherwise ~/.pig/agent.
func DefaultAgentDir() string {
	if v := strings.TrimSpace(os.Getenv("PIG_CODING_AGENT_DIR")); v != "" {
		return filepath.Clean(v)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".", ".pig", "agent")
	}
	return filepath.Join(home, ".pig", "agent")
}

// GlobalSettingsPath returns <agentDir>/settings.json using DefaultAgentDir()
// when agentDir is empty.
func GlobalSettingsPath(agentDir string) string {
	if strings.TrimSpace(agentDir) == "" {
		agentDir = DefaultAgentDir()
	}
	return filepath.Join(filepath.Clean(agentDir), "settings.json")
}

// ProjectSettingsPath returns <cwd>/.pig/settings.json, or "" if cwd is empty.
func ProjectSettingsPath(cwd string) string {
	if strings.TrimSpace(cwd) == "" {
		return ""
	}
	return filepath.Join(filepath.Clean(cwd), ".pig", "settings.json")
}

// DropInDiscoveryStatusFor evaluates native Hermes harness discovery status for
// the given cwd and agentDir.
// Precedence:
//  1. Env vars (PIG_DISABLE_HARNESS_DISCOVERY, HERMES_DISABLE_DROPIN):
//     truthy (1/true/yes) -> disabled; falsy (0/false/no) -> enabled.
//  2. Project <cwd>/.pig/settings.json "harnessDiscovery" bool.
//  3. Global <agentDir>/settings.json "harnessDiscovery" bool.
//  4. Default -> enabled.
func DropInDiscoveryStatusFor(cwd, agentDir string) DropInDiscoveryStatus {
	for _, key := range []string{"PIG_DISABLE_HARNESS_DISCOVERY", "HERMES_DISABLE_DROPIN"} {
		switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
		case "1", "true", "yes":
			return DropInDiscoveryStatus{Disabled: true, Source: "env", SourcePath: key}
		case "0", "false", "no":
			return DropInDiscoveryStatus{Disabled: false, Source: "env", SourcePath: key}
		}
	}
	if projPath := ProjectSettingsPath(cwd); projPath != "" {
		if enabled, ok := readHarnessDiscoverySetting(projPath); ok {
			return DropInDiscoveryStatus{Disabled: !enabled, Source: "project", SourcePath: projPath}
		}
	}
	globalPath := GlobalSettingsPath(agentDir)
	if enabled, ok := readHarnessDiscoverySetting(globalPath); ok {
		return DropInDiscoveryStatus{Disabled: !enabled, Source: "global", SourcePath: globalPath}
	}
	return DropInDiscoveryStatus{Disabled: false, Source: "default"}
}

// IsDropInDiscoveryDisabledFor reports whether native Hermes harness discovery
// is disabled for the given cwd and agentDir.
func IsDropInDiscoveryDisabledFor(cwd, agentDir string) bool {
	return DropInDiscoveryStatusFor(cwd, agentDir).Disabled
}

// IsDropInDiscoveryDisabled reports whether native Hermes harness discovery
// (~/.hermes/, <cwd>/.hermes/, config.yaml, skills, plugins) is disabled via
// env vars, <cwd>/.pig/settings.json, or <agentDir>/settings.json.
func IsDropInDiscoveryDisabled() bool {
	cwd, _ := os.Getwd()
	return IsDropInDiscoveryDisabledFor(cwd, "")
}

func readHarnessDiscoverySetting(settingsPath string) (bool, bool) {
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		return false, false
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return false, false
	}
	val, ok := doc["harnessDiscovery"].(bool)
	if !ok {
		return false, false
	}
	return val, true
}

// SetHarnessDiscoverySetting writes "harnessDiscovery": enabled to settingsPath
// while preserving all existing JSON keys, writing atomically with mode 0600.
func SetHarnessDiscoverySetting(settingsPath string, enabled bool) error {
	settingsPath = strings.TrimSpace(settingsPath)
	if settingsPath == "" {
		return fmt.Errorf("settings path is empty")
	}
	dir := filepath.Dir(settingsPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create settings dir %s: %w", dir, err)
	}

	doc := map[string]any{}
	if raw, err := os.ReadFile(settingsPath); err == nil {
		if trimmed := strings.TrimSpace(string(raw)); trimmed != "" {
			if err := json.Unmarshal(raw, &doc); err != nil {
				return fmt.Errorf("parse %s: %w", settingsPath, err)
			}
			if doc == nil {
				doc = map[string]any{}
			}
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read %s: %w", settingsPath, err)
	}

	doc["harnessDiscovery"] = enabled
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal %s: %w", settingsPath, err)
	}
	encoded = append(encoded, '\n')

	tmp, err := os.CreateTemp(dir, ".settings-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if _, err := tmp.Write(encoded); err != nil {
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
	if err := os.Rename(tmpName, settingsPath); err != nil {
		return fmt.Errorf("replace %s: %w", settingsPath, err)
	}
	cleanup = false
	return nil
}

// ProfilePaths holds all standard Hermes directories for the active profile.
type ProfilePaths struct {
	RootHome      string // Base ~/.hermes (or HERMES_HOME if explicit)
	ProfileName   string // Active profile name ("default" when unprofiled)
	Home          string // Active profile root (RootHome or RootHome/profiles/<name>)
	ConfigFile    string // <Home>/config.yaml
	EnvFile       string // <Home>/.env
	MemoriesDir   string // <Home>/memories
	SkillsDir     string // <Home>/skills
	CronDir       string // <Home>/cron
	CronJobsFile  string // <Home>/cron/jobs.json
	ProfilesDir   string // <RootHome>/profiles
	ActiveProfile string // <RootHome>/active_profile
	SoulFile      string // <Home>/SOUL.md
	CacheDir      string // <Home>/cache
}

// ValidateProfileName returns true if name is safe as a profile directory name.
func ValidateProfileName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	return validProfileRe.MatchString(name)
}

// RootHermesHome resolves the base Hermes home directory from HERMES_HOME or $HOME/.hermes.
func RootHermesHome() string {
	if v := strings.TrimSpace(os.Getenv("HERMES_HOME")); v != "" {
		return filepath.Clean(v)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".", ".hermes")
	}
	return filepath.Join(home, ".hermes")
}

// ResolveProfilePaths resolves the active Hermes profile paths.
// Precedence: explicit profile arg > HERMES_PROFILE env > <RootHome>/active_profile > "default".
// If HERMES_HOME is explicitly set and no profile override is passed, Home == RootHome.
func ResolveProfilePaths(explicitProfile string) ProfilePaths {
	root := RootHermesHome()
	explicitHome := strings.TrimSpace(os.Getenv("HERMES_HOME")) != ""
	profile := strings.TrimSpace(explicitProfile)
	if profile == "" {
		profile = ProfileOverride()
	}
	if profile == "" {
		profile = strings.TrimSpace(os.Getenv("HERMES_PROFILE"))
	}
	activeFile := filepath.Join(root, "active_profile")
	if profile == "" && !explicitHome {
		if raw, err := os.ReadFile(activeFile); err == nil {
			p := strings.TrimSpace(string(raw))
			if ValidateProfileName(p) {
				profile = p
			}
		}
	}
	home := root
	if profile == "" || profile == "default" {
		profile = "default"
	} else if ValidateProfileName(profile) {
		home = filepath.Join(root, "profiles", profile)
	} else {
		profile = "default"
	}
	return ProfilePaths{
		RootHome:      root,
		ProfileName:   profile,
		Home:          home,
		ConfigFile:    filepath.Join(home, "config.yaml"),
		EnvFile:       filepath.Join(home, ".env"),
		MemoriesDir:   filepath.Join(home, "memories"),
		SkillsDir:     filepath.Join(home, "skills"),
		CronDir:       filepath.Join(home, "cron"),
		CronJobsFile:  filepath.Join(home, "cron", "jobs.json"),
		ProfilesDir:   filepath.Join(root, "profiles"),
		ActiveProfile: activeFile,
		SoulFile:      filepath.Join(home, "SOUL.md"),
		CacheDir:      filepath.Join(home, "cache"),
	}
}

// DisplayHermesHome returns a user-facing `~/` abbreviated display string for
// home (matching upstream hermes_constants.py:711-722 display_hermes_home).
func DisplayHermesHome(home string) string {
	if strings.TrimSpace(home) == "" {
		home = RootHermesHome()
	}
	userHome, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(userHome) == "" {
		return home
	}
	cleanHome := filepath.Clean(home)
	cleanUser := filepath.Clean(userHome)
	if rel, err := filepath.Rel(cleanUser, cleanHome); err == nil && rel != "" && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		if rel == "." {
			return "~"
		}
		return "~/" + filepath.ToSlash(rel)
	}
	// Handle macOS /private/tmp vs /tmp symlink mismatch when resolving relative to HOME.
	if rHome, e1 := filepath.EvalSymlinks(cleanHome); e1 == nil {
		if rUser, e2 := filepath.EvalSymlinks(cleanUser); e2 == nil {
			if rel, err := filepath.Rel(rUser, rHome); err == nil && rel != "" && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				if rel == "." {
					return "~"
				}
				return "~/" + filepath.ToSlash(rel)
			}
		}
	}
	return home
}
