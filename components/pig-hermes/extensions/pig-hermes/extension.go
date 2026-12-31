// Package pighermes implements the fused PiG extension for pig-hermes,
// an unofficial Go homage to Nous Research's Hermes Agent.
package pighermes

import (
	"fmt"
	"os"
	"strings"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/checkpoints"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/memory"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/agents"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/filetools"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/media"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/memoryskills"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/plugins"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/sessions"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/surface"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/terminal"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/webmcp"
)

// Extension is the PiG factory entry point for pig-hermes.
func Extension() *sdk.Extension {
	ext := sdk.New("pig-hermes")
	var p paths.ProfilePaths
	var cfg *config.Config
	if paths.IsDropInDiscoveryDisabled() {
		cfg = config.Default()
	} else {
		p = paths.ResolveProfilePaths("")
		cfg, _ = config.Load(p.ConfigFile, p.EnvFile)
	}
	if p.Home != "" {
		checkpoints.SetDefault(checkpoints.NewManager(p.Home))
	}
	memStore := memory.NewStore(p.MemoriesDir, cfg.MemoryLimit, cfg.UserLimit)
	registerToolPolicyHook(ext, cfg)

	filetools.Register(ext, cfg)
	terminal.Register(ext, cfg)
	memoryskills.Register(ext, p, cfg, memStore)
	sessions.Register(ext, p, cfg)
	agents.Register(ext, p, cfg)
	webmcp.Register(ext, p, cfg)
	media.Register(ext, p, cfg)
	plugins.Register(ext, p, cfg)
	surface.Register(ext, p, cfg, memStore)
	registerDropInCommand(ext)
	return ext
}

const dropInMessageType = "pig-hermes-dropin"

func registerDropInCommand(ext *sdk.Extension) {
	ext.RegisterCommand("dropin", sdk.CommandOptions{
		Description: "Show or toggle native Hermes harness discovery (/dropin [status|on|off] [--project])",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			items := []sdk.AutocompleteItem{
				{Value: "status", Description: "Show effective native Hermes drop-in discovery status"},
				{Value: "on", Description: "Enable native Hermes discovery in global settings.json"},
				{Value: "off", Description: "Disable native Hermes discovery in global settings.json"},
				{Value: "on --project", Description: "Enable native Hermes discovery in <cwd>/.pig/settings.json"},
				{Value: "off --project", Description: "Disable native Hermes discovery in <cwd>/.pig/settings.json"},
			}
			p := strings.ToLower(strings.TrimSpace(prefix))
			if p == "" {
				return items, nil
			}
			var out []sdk.AutocompleteItem
			for _, item := range items {
				if strings.HasPrefix(strings.ToLower(item.Value), p) {
					out = append(out, item)
				}
			}
			return out, nil
		},
		Handler: handleDropInCommand,
	})
}

func showDropInMessage(ctx sdk.Context, text string) {
	no := false
	if err := ctx.SendMessage(dropInMessageType, text, true, sdk.SendMessageOptions{TriggerTurn: &no}); err != nil {
		ctx.Notify(text, "info")
	}
}

func dropInCwd(ctx sdk.Context) string {
	if cwd := strings.TrimSpace(ctx.Cwd()); cwd != "" {
		return cwd
	}
	cwd, _ := os.Getwd()
	return cwd
}

func handleDropInCommand(ctx sdk.Context, args string) error {
	fields := strings.Fields(args)
	action := "status"
	projectScope := false
	var extra []string

	for _, f := range fields {
		switch strings.ToLower(f) {
		case "--project", "-p":
			projectScope = true
		default:
			extra = append(extra, f)
		}
	}
	if len(extra) > 1 {
		showDropInMessage(ctx, "Usage: /dropin [status|on|off] [--project]")
		return nil
	}
	if len(extra) == 1 {
		action = strings.ToLower(extra[0])
	}

	cwd := dropInCwd(ctx)
	agentDir := paths.DefaultAgentDir()

	switch action {
	case "status", "":
		st := paths.DropInDiscoveryStatusFor(cwd, agentDir)
		profile := paths.ResolveProfilePaths("")
		stateLabel := "enabled"
		if st.Disabled {
			stateLabel = "disabled"
		}
		sourceDesc := st.Source
		if st.SourcePath != "" {
			sourceDesc = fmt.Sprintf("%s (%s)", st.Source, st.SourcePath)
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Hermes drop-in discovery: %s\n", stateLabel)
		fmt.Fprintf(&b, "Source: %s\n", sourceDesc)
		fmt.Fprintf(&b, "Hermes profile: %s (%s)\n", profile.ProfileName, profile.Home)
		fmt.Fprintf(&b, "Global settings: %s", paths.GlobalSettingsPath(agentDir))
		if projPath := paths.ProjectSettingsPath(cwd); projPath != "" {
			fmt.Fprintf(&b, "\nProject settings: %s", projPath)
		}
		showDropInMessage(ctx, b.String())
		return nil

	case "on", "off":
		enabled := action == "on"
		target := paths.GlobalSettingsPath(agentDir)
		scopeLabel := "global"
		if projectScope {
			target = paths.ProjectSettingsPath(cwd)
			scopeLabel = "project"
			if target == "" {
				showDropInMessage(ctx, "dropin: unable to determine project working directory for --project")
				return nil
			}
		}
		if err := paths.SetHarnessDiscoverySetting(target, enabled); err != nil {
			showDropInMessage(ctx, fmt.Sprintf("dropin: failed to update %s: %v", target, err))
			return nil
		}
		st := paths.DropInDiscoveryStatusFor(cwd, agentDir)
		var b strings.Builder
		fmt.Fprintf(&b, "Set harnessDiscovery=%t in %s settings (%s).\n", enabled, scopeLabel, target)
		if st.Source == "env" {
			fmt.Fprintf(&b, "Note: currently overridden by environment variable %s.\n", st.SourcePath)
		} else if !projectScope && st.Source == "project" {
			fmt.Fprintf(&b, "Note: currently overridden by project settings (%s).\n", st.SourcePath)
		}
		fmt.Fprintf(&b, "Run /reload or restart PiG for changes to take effect.")
		showDropInMessage(ctx, b.String())
		return nil

	default:
		showDropInMessage(ctx, "Usage: /dropin [status|on|off] [--project]")
		return nil
	}
}
