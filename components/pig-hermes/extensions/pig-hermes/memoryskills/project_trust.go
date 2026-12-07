package memoryskills

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
)

// IsProjectTrustedExplicit reports whether cwd has an explicit stored trust
// decision. PiG's ctx.IsProjectTrusted() returns true when no stored decision
// exists and the repo has no .pig/.pi resources (coding/cli/cli_runtime_build.go:205-211,
// coding/cli/project_trust.go:44-50), which would treat a freshly cloned repo
// containing .hermes/skills or AGENTS.md as trusted.
//
// Therefore:
//  1. Return false if ctx.IsProjectTrusted() returns false or errors.
//  2. Require an explicit true decision for cwd or its nearest ancestor in
//     <agentDir>/trust.json (matching PiG's ProjectTrustStore.GetEntry in
//     internal/codingagent/trust_manager.go:307-330), OR
//     defaultProjectTrust: "always" in <agentDir>/settings.json.
func IsProjectTrustedExplicit(ctx sdk.Context, cwd string) bool {
	trusted, err := ctx.IsProjectTrusted()
	if err != nil || !trusted {
		return false
	}
	return hasExplicitStoredTrust(paths.DefaultAgentDir(), cwd)
}

// IsProjectTrustedForSkills reports whether project-local skills under cwd may
// be loaded: either PiG has an explicit stored trust decision, or the user's
// ~/.hermes/config.yaml lists cwd (or its git root) in skills.trusted_project_dirs
// (matching upstream agent/skill_utils.py:567-601).
func IsProjectTrustedForSkills(ctx sdk.Context, cwd string, cfg *config.Config) bool {
	if IsProjectTrustedExplicit(ctx, cwd) {
		return true
	}
	trusted, err := ctx.IsProjectTrusted()
	if err == nil && !trusted {
		return false
	}
	if dec, found := lookupTrustDecision(paths.DefaultAgentDir(), cwd); found && !dec {
		return false
	}
	return isInTrustedProjectDirs(cwd, cfg)
}
func hasExplicitStoredTrust(agentDir, cwd string) bool {
	if dec, found := lookupTrustDecision(agentDir, cwd); found {
		return dec
	}
	return isDefaultProjectTrustAlways(agentDir)
}

// lookupTrustDecision reads <agentDir>/trust.json and walks cwd upward to root,
// returning the nearest ancestor's boolean decision (matching PiG's
// ProjectTrustStore.GetEntry in internal/codingagent/trust_manager.go:307-330).
func lookupTrustDecision(agentDir, cwd string) (bool, bool) {
	if strings.TrimSpace(agentDir) == "" || strings.TrimSpace(cwd) == "" {
		return false, false
	}
	raw, err := os.ReadFile(filepath.Join(agentDir, "trust.json"))
	if err != nil || len(raw) == 0 {
		return false, false
	}
	var data map[string]*bool
	if err := json.Unmarshal(raw, &data); err != nil || len(data) == 0 {
		return false, false
	}
	// Index both cleaned and symlink-resolved spellings of stored keys.
	byNorm := make(map[string]bool, len(data)*2)
	for k, v := range data {
		if v == nil {
			continue
		}
		ck := filepath.Clean(k)
		byNorm[ck] = *v
		if rk, err := filepath.EvalSymlinks(ck); err == nil {
			byNorm[filepath.Clean(rk)] = *v
		}
	}
	absCwd, err := filepath.Abs(cwd)
	if err != nil {
		absCwd = filepath.Clean(cwd)
	}
	if resolved, err := filepath.EvalSymlinks(absCwd); err == nil {
		absCwd = filepath.Clean(resolved)
	}
	for cur := absCwd; ; cur = filepath.Dir(cur) {
		if dec, ok := byNorm[cur]; ok {
			return dec, true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false, false
		}
	}
}

func isDefaultProjectTrustAlways(agentDir string) bool {
	if strings.TrimSpace(agentDir) == "" {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(agentDir, "settings.json"))
	if err != nil || len(raw) == 0 {
		return false
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return false
	}
	v, _ := doc["defaultProjectTrust"].(string)
	return strings.EqualFold(strings.TrimSpace(v), "always")
}

func isInTrustedProjectDirs(cwd string, cfg *config.Config) bool {
	if strings.TrimSpace(cwd) == "" || cfg == nil || cfg.Raw == nil {
		return false
	}
	raw := strings.TrimSpace(cfg.Raw["skills.trusted_project_dirs"])
	if raw == "" {
		return false
	}
	canon := func(p string) string {
		exp := expandTildePath(strings.TrimSpace(p))
		abs, err := filepath.Abs(exp)
		if err != nil {
			abs = filepath.Clean(exp)
		}
		if res, err := filepath.EvalSymlinks(abs); err == nil {
			return filepath.Clean(res)
		}
		return filepath.Clean(abs)
	}
	targets := []string{canon(cwd)}
	if root := findGitRoot(cwd); root != "" {
		targets = append(targets, canon(root))
	}
	for _, entry := range splitListValue(raw) {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		ce := canon(entry)
		for _, t := range targets {
			if t == ce {
				return true
			}
		}
	}
	return false
}

// untrustedProjectNotice returns a single startup notice naming any project
// context files or project skills found in cwd that were ignored because cwd
// is not explicitly trusted, or "" when nothing was ignored.
// Note: `/trust` is stripped in piglets/pig-hermes/piglet.yaml:45, so the
// notice directs the user to <agentDir>/trust.json or skills.trusted_project_dirs.
func untrustedProjectNotice(ctx sdk.Context, cwd string, p paths.ProfilePaths, cfg *config.Config) string {
	if strings.TrimSpace(cwd) == "" {
		return ""
	}
	var ignored []string
	if !IsProjectTrustedExplicit(ctx, cwd) {
		for _, cf := range DiscoverProjectContextFiles(cwd) {
			if cf.Label != "" {
				ignored = append(ignored, cf.Label)
			}
		}
	}
	if !IsProjectTrustedForSkills(ctx, cwd, cfg) {
		for _, sk := range DiscoverSkillsWithTrust(cwd, p, cfg, true) {
			if sk.Source == "project" {
				ignored = append(ignored, "skill:"+sk.Name)
			}
		}
	}
	if len(ignored) == 0 {
		return ""
	}
	trustFile := filepath.Join(paths.DefaultAgentDir(), "trust.json")
	return fmt.Sprintf(
		"Untrusted project: ignored %s. To trust this project, add %q: true to %s (or add it to skills.trusted_project_dirs in ~/.hermes/config.yaml for skills).",
		strings.Join(ignored, ", "),
		cwd,
		trustFile,
	)
}
