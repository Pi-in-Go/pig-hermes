package memoryskills

import (
	"fmt"
	"path/filepath"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
)

// projectTrustState returns PiG's three-state project trust decision via
// ctx.ProjectTrustState() (D668). Any host error (including an older host that
// does not implement projectTrustState) fails closed as undecided.
func projectTrustState(ctx sdk.Context) sdk.ProjectTrustState {
	state, err := ctx.ProjectTrustState()
	if err != nil {
		return sdk.ProjectTrustStateUndecided
	}
	switch state {
	case sdk.ProjectTrustStateTrusted, sdk.ProjectTrustStateRefused, sdk.ProjectTrustStateUndecided:
		return state
	default:
		return sdk.ProjectTrustStateUndecided
	}
}

// IsProjectTrustedExplicit reports whether PiG has explicitly trusted the
// current project (ctx.ProjectTrustState() == "trusted"). Refused, undecided,
// and host errors all return false.
func IsProjectTrustedExplicit(ctx sdk.Context, _ string) bool {
	return projectTrustState(ctx) == sdk.ProjectTrustStateTrusted
}

// IsProjectTrustedForSkills reports whether project-local skills under cwd may
// be loaded: either PiG trusts the project ("trusted"), or (when not refused)
// the user's ~/.hermes/config.yaml lists cwd (or its git root) in
// skills.trusted_project_dirs (matching upstream agent/skill_utils.py:567-601).
func IsProjectTrustedForSkills(ctx sdk.Context, cwd string, cfg *config.Config) bool {
	switch projectTrustState(ctx) {
	case sdk.ProjectTrustStateTrusted:
		return true
	case sdk.ProjectTrustStateRefused:
		return false
	default:
		return isInTrustedProjectDirs(cwd, cfg)
	}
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
// context files or project skills found in cwd that were ignored because the
// project is not trusted (for refused projects or non-interactive/no-UI runs),
// or "" when nothing was ignored.
func untrustedProjectNotice(ctx sdk.Context, cwd string, p paths.ProfilePaths, cfg *config.Config) string {
	if strings.TrimSpace(cwd) == "" {
		return ""
	}
	state := projectTrustState(ctx)
	if state == sdk.ProjectTrustStateTrusted {
		return ""
	}
	// When a UI is attached and the state is undecided, PiG has already handled
	// or does not require an interactive trust prompt for this session.
	if state == sdk.ProjectTrustStateUndecided && ctx.HasUI() {
		return ""
	}
	var ignored []string
	for _, cf := range DiscoverProjectContextFiles(cwd) {
		if cf.Label != "" {
			ignored = append(ignored, cf.Label)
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
	return fmt.Sprintf(
		"Project not trusted: ignored %s. Run /trust in an interactive session to trust this project (or add %q to skills.trusted_project_dirs in ~/.hermes/config.yaml for skills).",
		strings.Join(ignored, ", "),
		cwd,
	)
}
