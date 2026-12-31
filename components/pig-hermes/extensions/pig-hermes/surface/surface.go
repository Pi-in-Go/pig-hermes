// Package surface implements Hermes's CLI flags, CLI subcommands, interactive slash commands,
// TUI skins/branding, status bar, and compact tool renderers for pig-hermes.
package surface

import (
	"context"
	"encoding/base64"
	"fmt"
	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/events"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/memory"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/todo"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/usage"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/agents"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/sessions"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const statusMessageType = "hermes-surface"

type state struct {
	mu                   sync.RWMutex
	paths                paths.ProfilePaths
	cfg                  *config.Config
	memStore             *memory.Store
	skin                 string
	toolset              string
	maxTurns             int
	turns                int
	indicatorStyle       string
	indicatorStep        int
	cwd                  string
	contextPct           int
	hasContextPct        bool
	busy                 bool
	busyStarted          time.Time
	spinnerStop          chan struct{}
	spinnerDone          chan struct{}
	bannerPinned         bool
	runtimeConfigApplied bool
	showReasoning        bool
	reasoningFull        bool
	reasoningLevel       string
	serviceTier          string
	statusbarHidden      bool
	statusbarPosition    string
	showTimestamps       bool
	focusMode            bool
	batteryEnabled       bool
	busyInputMode        string
	toolProgressMode     string
	activeWorktreePath   string
	activeWorktreeBranch string
	browserCDPURL        string
	petEnabled           bool
	petSlug              string
	sessionTitle         string
	systemPromptChars    int
	pendingImages        []pendingImageAttachment
	compressions         int
	goal                 *goalState
	bgTaskCounter        int
	bgTasks              []*bgTaskState
	promptQueue          []string
	heartbeat            *heartbeatState
	loop                 *loopState
}

func newState(p paths.ProfilePaths, cfg *config.Config, memStore *memory.Store) *state {
	if cfg == nil {
		cfg = config.Default()
	}
	if p.Home == "" && !paths.IsDropInDiscoveryDisabled() {
		p = paths.ResolveProfilePaths("")
	}
	if memStore == nil {
		memStore = memory.NewStore(p.MemoriesDir, cfg.MemoryLimit, cfg.UserLimit)
	}
	skin := cfg.Skin
	if _, ok := GetSkinForHome(p.Home, skin); !ok {
		skin = "default"
	}
	toolset := cfg.Toolset
	if strings.TrimSpace(toolset) == "" {
		toolset = "hermes-cli"
	}
	indicatorStyle := IndicatorKaomoji
	if cfg.Raw != nil {
		if rawStyle := strings.TrimSpace(cfg.Raw["display.indicator_style"]); rawStyle != "" {
			if norm, ok := NormalizeIndicatorStyle(rawStyle); ok {
				indicatorStyle = norm
			}
		}
	}
	showReasoning := true
	reasoningFull := false
	serviceTier := ""
	if cfg.Raw != nil {
		if strings.EqualFold(strings.TrimSpace(cfg.Raw["display.platforms.cli.show_reasoning"]), "false") {
			showReasoning = false
		}
		if strings.EqualFold(strings.TrimSpace(cfg.Raw["display.reasoning_full"]), "true") {
			reasoningFull = true
		}
		if rawTier := strings.ToLower(strings.TrimSpace(cfg.Raw["agent.service_tier"])); rawTier != "" {
			if spec, ok := fastTiers[rawTier]; ok {
				serviceTier = spec.serviceTier
			}
		}
	}
	return &state{
		paths:          p,
		cfg:            cfg,
		memStore:       memStore,
		skin:           skin,
		toolset:        toolset,
		indicatorStyle: indicatorStyle,
		showReasoning:  showReasoning,
		reasoningFull:  reasoningFull,
		serviceTier:    serviceTier,
	}
}

func (s *state) currentSkin() Skin {
	s.mu.RLock()
	name := s.skin
	home := s.paths.Home
	s.mu.RUnlock()
	sk, ok := GetSkinForHome(home, name)
	if !ok {
		sk, _ = GetSkin("default")
	}
	return sk
}

func (s *state) memPercent() int {
	_, used, limit, err := s.memStore.ReadLive(memory.TargetMemory)
	if err != nil {
		return 0
	}
	return calcPercent(used, limit)
}

func (s *state) updateStatusBar(ctx sdk.Context) {
	s.mu.RLock()
	profile := s.paths.ProfileName
	skin := s.skin
	s.mu.RUnlock()
	ctx.SetStatus("hermes", FormatStatusText(profile, skin, s.memPercent(), s.cfg.IsYolo()))
}

func (s *state) show(ctx sdk.Context, text string) {
	no := false
	if err := ctx.SendMessage(statusMessageType, text, true, sdk.SendMessageOptions{TriggerTurn: &no}); err != nil {
		ctx.Notify(text, "info")
	}
}

// Register wires Hermes CLI flags, CLI subcommands, interactive slash commands,
// TUI skin/status bar lifecycle hooks, and compact tree-style tool renderers.
func Register(ext *sdk.Extension, p paths.ProfilePaths, cfg *config.Config, memStore *memory.Store) {
	st := newState(p, cfg, memStore)

	// 1. CLI flags
	ext.Flag("profile", sdk.FlagOptions{
		Description: "Hermes profile name (isolates ~/.hermes/profiles/<name>)",
		Type:        sdk.FlagString,
		Default:     st.paths.ProfileName,
	})
	ext.Flag("toolsets", sdk.FlagOptions{
		Description: "Comma-separated Hermes toolsets to enable (default: hermes-cli)",
		Type:        sdk.FlagString,
		Default:     st.toolset,
	})
	ext.Flag("skin", sdk.FlagOptions{
		Description: "Hermes TUI display skin (default, ares, mono, slate, daylight, warm-lightmode, poseidon, sisyphus, charizard)",
		Type:        sdk.FlagString,
		Default:     st.skin,
	})
	ext.Flag("yolo", sdk.FlagOptions{
		Description: "Bypass dangerous command approvals for this session",
		Type:        sdk.FlagBoolean,
		Default:     st.cfg.IsYolo(),
	})
	ext.Flag("max-turns", sdk.FlagOptions{
		Description: "Maximum agent turns for this session (integer)",
		Type:        sdk.FlagString,
		Default:     "",
	})

	// 2. CLI subcommands & -p/--profile flag preprocessor
	registerCLI()

	// 3. Interactive slash commands (avoiding collisions with PiG built-ins)
	registerSlashCommands(ext, st)

	// 4. Lifecycle hooks & Hermes compact tool renderers
	ext.OnSessionStart(func(ctx sdk.Context, _ map[string]any) (any, error) {
		st.applySessionFlags(ctx)
		ApplyRuntimeConfig(ctx, st)
		_ = SyncBundledSkills(st.paths.SkillsDir)
		st.updateContextMetrics(ctx)
		if ctx.HasUI() {
			if agentDir := resolveAgentDir(); agentDir != "" {
				_ = EnsureThemeFiles(agentDir)
			}
			_ = ctx.RegisterSprite(HermesSpriteDefinition())
			_ = ctx.SetLogin(HermesLoginDefinition())
			_, _ = ctx.SetTheme(HermesThemeName(st.currentSkin().Name))
			st.installInputRuleWidget(ctx)
			st.installFooterRenderer(ctx)
			st.installSlashAutocompleteProvider(ctx)
			st.syncTodoDockWidget(ctx)
			st.syncQueueDockWidget(ctx)
			st.syncFrontendChrome(ctx, true)
		}
		st.updateStatusBar(ctx)
		return nil, nil
	})
	ext.OnEvent("input", func(ctx sdk.Context, ev map[string]any) (any, error) {
		text, _ := ev["text"].(string)
		text = strings.TrimSpace(text)
		if text == "" || strings.HasPrefix(text, "/") || strings.HasPrefix(text, "!") {
			return nil, nil
		}
		st.mu.Lock()
		needTitle := strings.TrimSpace(st.sessionTitle) == ""
		if needTitle {
			// Upstream agent/title_generator.py:56,368-379 (MAX_DERIVED_TITLE_CHARS = 48):
			// first non-empty line, whitespace-collapsed, word-boundary truncated with "…".
			const maxDerivedTitleChars = 48
			firstLine := ""
			for _, ln := range strings.Split(text, "\n") {
				if t := strings.TrimSpace(ln); t != "" {
					firstLine = t
					break
				}
			}
			title := strings.Join(strings.Fields(firstLine), " ")
			if r := []rune(title); len(r) > maxDerivedTitleChars {
				cut := string(r[:maxDerivedTitleChars])
				if sp := strings.LastIndexByte(cut, ' '); sp > maxDerivedTitleChars/2 {
					cut = cut[:sp]
				}
				title = strings.TrimRight(cut, " ,.;:—-") + "…"
			}
			st.sessionTitle = title
		}
		title := st.sessionTitle
		imgs := st.pendingImages
		st.pendingImages = nil
		st.mu.Unlock()
		if needTitle && title != "" {
			_ = ctx.SetSessionName(title)
			st.syncChromeStateWidget(ctx)
		}
		if len(imgs) > 0 {
			existing, _ := ev["images"].([]any)
			merged := make([]any, 0, len(existing)+len(imgs))
			merged = append(merged, existing...)
			for _, img := range imgs {
				merged = append(merged, map[string]any{
					"type":     "image",
					"data":     img.DataBase64,
					"mimeType": img.MimeType,
				})
			}
			return map[string]any{
				"action": "transform",
				"text":   text,
				"images": merged,
			}, nil
		}
		return nil, nil
	})
	// Upstream gateway/session_local_inventory.py:148,219 & ui-tui/src/components/branding.tsx:449-461:
	// `system_prompt` is only surfaced in SessionPanel once the first turn completes (not while
	// mid-turn or at startup before a turn finishes), so capture the prompt length in before_agent_start
	// and publish it on agent_end.
	var pendingSysPromptChars int
	ext.OnEvent(sdk.EventBeforeAgentStart, func(ctx sdk.Context, _ map[string]any) (any, error) {
		if sp, err := ctx.GetSystemPrompt(); err == nil && len(sp) > 0 {
			st.mu.Lock()
			pendingSysPromptChars = len(sp)
			st.mu.Unlock()
		}
		return nil, nil
	})
	ext.OnEvent("agent_start", func(ctx sdk.Context, _ map[string]any) (any, error) {
		st.mu.Lock()
		st.turns = 0
		st.mu.Unlock()
		st.updateContextMetrics(ctx)
		st.startBusySpinner(ctx)
		st.installFooterRenderer(ctx)
		return nil, nil
	})
	ext.OnEvent("turn_start", func(ctx sdk.Context, _ map[string]any) (any, error) {
		if ctx.HasUI() && !st.isBusy() {
			st.startBusySpinner(ctx)
		}
		return nil, nil
	})
	ext.OnEvent("turn_end", func(ctx sdk.Context, _ map[string]any) (any, error) {
		st.mu.Lock()
		st.turns++
		turns := st.turns
		maxTurns := st.maxTurns
		st.mu.Unlock()
		st.updateContextMetrics(ctx)
		st.updateStatusBar(ctx)
		st.installFooterRenderer(ctx)
		if maxTurns > 0 && turns >= maxTurns {
			ctx.Notify(fmt.Sprintf("Hermes max-turns limit reached (%d/%d); aborting.", turns, maxTurns), "warning")
			ctx.Abort()
		}
		return nil, nil
	})
	ext.OnEvent("agent_end", func(ctx sdk.Context, _ map[string]any) (any, error) {
		st.stopBusySpinner(ctx)
		st.mu.Lock()
		sysChanged := pendingSysPromptChars > 0 && st.systemPromptChars != pendingSysPromptChars
		if sysChanged {
			st.systemPromptChars = pendingSysPromptChars
		}
		st.mu.Unlock()
		if sysChanged {
			st.syncWelcomeDataWidget(ctx)
		}
		st.updateContextMetrics(ctx)
		st.installFooterRenderer(ctx)
		st.drainNextQueuedPrompt(ctx)
		return nil, nil
	})
	ext.OnSessionShutdown(func(ctx sdk.Context, _ map[string]any) (any, error) {
		st.stopBusySpinner(ctx)
		st.mu.Lock()
		st.stopHeartbeatLocked()
		st.stopLoopLocked()
		st.mu.Unlock()
		return nil, nil
	})
	ext.OnEvent(events.ChannelTodoUpdated, func(ctx sdk.Context, _ map[string]any) (any, error) {
		st.syncTodoDockWidget(ctx)
		return nil, nil
	})
	// Register a plain-text MessageRenderer for `hermes-surface` so PiG's stock
	// CustomMessageComponent does not run Markdown rendering (stripping `**`/`\``)
	// or pre-wrap lines before the Hermes frontend formats them.
	ext.MessageRenderer(statusMessageType, func(_ sdk.Context, message map[string]any, _ sdk.MessageRenderOptions, _ int) ([]string, error) {
		content, _ := message["content"].(string)
		out := []string{"[" + statusMessageType + "]"}
		if content != "" {
			out = append(out, strings.Split(content, "\n")...)
		}
		return out, nil
	})
	ext.ToolRenderer(st.toolRendererResolver)
}

func (s *state) applySessionFlags(ctx sdk.Context) {
	if raw, err := ctx.GetFlag("skin"); err == nil {
		if name, ok := raw.(string); ok && strings.TrimSpace(name) != "" {
			if sk, valid := GetSkin(name); valid {
				s.mu.Lock()
				s.skin = sk.Name
				s.mu.Unlock()
			}
		}
	}
	if raw, err := ctx.GetFlag("toolsets"); err == nil {
		if ts, ok := raw.(string); ok && strings.TrimSpace(ts) != "" {
			trimmed := strings.TrimSpace(ts)
			if resolved := ResolveToolsetTools(trimmed); len(resolved) > 0 {
				s.mu.Lock()
				s.toolset = trimmed
				s.mu.Unlock()
				// Only restrict active tools when the user explicitly passed a non-default toolset,
				// or preserve any sibling extension tools (e.g. omh_*, mcp__*) registered in derived Piglets.
				if trimmed != "hermes-cli" {
					ctx.SetActiveTools(mergeSiblingExtensionTools(ctx, resolved))
				}
			}
		}
	}
	if raw, err := ctx.GetFlag("yolo"); err == nil {
		if b, ok := raw.(bool); ok && b {
			s.cfg.SetYolo(true)
		}
	}
	if raw, err := ctx.GetFlag("max-turns"); err == nil {
		switch v := raw.(type) {
		case string:
			if n, convErr := strconv.Atoi(strings.TrimSpace(v)); convErr == nil && n > 0 {
				s.mu.Lock()
				s.maxTurns = n
				s.mu.Unlock()
			}
		case float64:
			if int(v) > 0 {
				s.mu.Lock()
				s.maxTurns = int(v)
				s.mu.Unlock()
			}
		case int:
			if v > 0 {
				s.mu.Lock()
				s.maxTurns = v
				s.mu.Unlock()
			}
		}
	}
}

func truncateLine(s string, width int) string {
	if width <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= width {
		return s
	}
	if width <= 1 {
		return string(runes[:width])
	}
	return string(runes[:width-1]) + "…"
}

// ── Slash Commands ───────────────────────────────────────────────────────────

func registerSlashCommands(ext *sdk.Extension, st *state) {
	ext.RegisterCommand("memory", sdk.CommandOptions{
		Description: "Show, add, clear, or review pending memory changes (MEMORY.md & USER.md)",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "show", Description: "Show MEMORY.md and USER.md gauges"},
				{Value: "add ", Description: "Add an entry to memory or user profile"},
				{Value: "clear memory", Description: "Clear all MEMORY.md entries"},
				{Value: "clear user", Description: "Clear all USER.md entries"},
				{Value: "pending", Description: "List pending memory changes awaiting review"},
				{Value: "approve ", Description: "Apply a pending memory change by id"},
				{Value: "reject ", Description: "Discard a pending memory change by id"},
				{Value: "approval on", Description: "Queue memory changes for review"},
				{Value: "approval off", Description: "Apply memory changes immediately"},
			}), nil
		},
		Handler: st.cmdMemory,
	})

	ext.RegisterCommand("skills", sdk.CommandOptions{
		Description: "List, search, or inspect discovered Hermes skills",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "list", Description: "List discovered skills"},
				{Value: "search ", Description: "Search skills by keyword"},
				{Value: "inspect ", Description: "View full SKILL.md"},
			}), nil
		},
		Handler: st.cmdSkills,
	})

	ext.RegisterCommand("profile", sdk.CommandOptions{
		Description: "Show active Hermes profile and list available profiles",
		Handler:     st.cmdProfile,
	})

	ext.RegisterCommand("skin", sdk.CommandOptions{
		Description: "Show or switch among Hermes's 9 built-in skins",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			items := make([]sdk.AutocompleteItem, 0, len(builtinSkinOrder))
			for _, name := range builtinSkinOrder {
				sk, _ := GetSkin(name)
				items = append(items, sdk.AutocompleteItem{Value: name, Description: sk.Description})
			}
			return filterCompletions(prefix, items), nil
		},
		Handler: st.cmdSkin,
	})

	ext.RegisterCommand("indicator", sdk.CommandOptions{
		Description: "View or switch Hermes busy indicator style (kaomoji, emoji, unicode, ascii)",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "status", Description: "Show active busy indicator style"},
				{Value: "kaomoji", Description: "Kaomoji faces + Hermes verbs (default)"},
				{Value: "emoji", Description: "Hermes emoji frames"},
				{Value: "unicode", Description: "Braille spinner frames"},
				{Value: "ascii", Description: "Classic ASCII spinner frames"},
			}), nil
		},
		Handler: st.cmdIndicator,
	})

	ext.RegisterCommand("banner", sdk.CommandOptions{
		Description: "Display or pin the 2-column Hermes summary banner (/banner [pin|off])",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "pin", Description: "Pin the 2-column Hermes summary banner as a widget"},
				{Value: "off", Description: "Hide the pinned Hermes summary banner"},
			}), nil
		},
		Handler: st.cmdBanner,
	})

	ext.RegisterCommand("toolsets", sdk.CommandOptions{
		Description: "List active Hermes toolset and enabled tools",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			all := BuiltinToolsets()
			items := make([]sdk.AutocompleteItem, 0, len(all))
			for _, ts := range all {
				items = append(items, sdk.AutocompleteItem{Value: ts.Name, Description: ts.Description})
			}
			return filterCompletions(prefix, items), nil
		},
		Handler: st.cmdToolsets,
	})

	ext.RegisterCommand("tools", sdk.CommandOptions{
		Description: "List registered Hermes tools and counts",
		Handler:     st.cmdTools,
	})

	ext.RegisterCommand("cron", sdk.CommandOptions{
		Description: "List, pause, resume, or remove scheduled Hermes cron jobs",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "list", Description: "List scheduled jobs"},
				{Value: "pause ", Description: "Pause a job by ID"},
				{Value: "resume ", Description: "Resume a job by ID"},
				{Value: "remove ", Description: "Remove a job by ID"},
			}), nil
		},
		Handler: st.cmdCron,
	})

	ext.RegisterCommand("usage", sdk.CommandOptions{
		Description: "Show session and child token, cost, and turn ledger",
		Handler:     st.cmdUsage,
	})

	ext.RegisterCommand("status", sdk.CommandOptions{
		Description: "Show Hermes session status (profile, skin, memory %, toolset, turns)",
		Handler:     st.cmdStatus,
	})

	ext.RegisterCommand("personality", sdk.CommandOptions{
		Description: "Set a predefined personality (usage: /personality [name])",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			items := []sdk.AutocompleteItem{
				{Value: "none", Description: "Clear active personality overlay"},
			}
			for _, name := range builtinPersonalityOrder {
				items = append(items, sdk.AutocompleteItem{
					Value:       name,
					Description: describePersonality(BuiltinPersonalities[name], 50),
				})
			}
			items = append(items,
				sdk.AutocompleteItem{Value: "show", Description: "Show current SOUL.md"},
				sdk.AutocompleteItem{Value: "set ", Description: "Set SOUL.md identity text"},
				sdk.AutocompleteItem{Value: "clear", Description: "Remove SOUL.md"},
			)
			return filterCompletions(prefix, items), nil
		},
		Handler: st.cmdPersonalityV2,
	})

	ext.RegisterCommand("yolo", sdk.CommandOptions{
		Description: "Toggle approval bypass mode for the current session",
		Handler:     st.cmdYolo,
	})

	ext.RegisterCommand("compress", sdk.CommandOptions{
		Description: "Compress conversation context (add 'here [N]' to keep recent N turns; --preview shows what would happen)",
		Handler:     st.cmdCompress,
	})
	ext.RegisterCommand("compact", sdk.CommandOptions{
		Description: "Compress conversation context (alias for /compress)",
		Handler:     st.cmdCompress,
	})

	ext.RegisterCommand("todos", sdk.CommandOptions{
		Description: "Display current session todo checklist",
		Handler:     st.cmdTodos,
	})
	ext.RegisterCommand("agents", sdk.CommandOptions{
		Description: "Open live Agents overlay (subagents, background processes, cron; steer & tail)",
		Handler:     st.cmdAgents,
	})
	ext.RegisterCommand("tasks", sdk.CommandOptions{
		Description: "Show active agents and running tasks (alias for /agents)",
		Handler:     st.cmdAgents,
	})

	ext.RegisterCommand("context", sdk.CommandOptions{
		Description: "Show context file manifest, memory fill %, and active context usage",
		Handler:     st.cmdContext,
	})

	ext.RegisterCommand("ctx", sdk.CommandOptions{
		Description: "Alias for /context",
		Handler:     st.cmdContext,
	})

	ext.RegisterCommand("resume", sdk.CommandOptions{
		Description: "Resume a previously-named session (usage: /resume [name])",
		Handler:     st.cmdSessions,
	})
	ext.RegisterCommand("sessions", sdk.CommandOptions{
		Description: "List or search recent PiG and upstream Hermes sessions",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "list", Description: "List recent sessions"},
			}), nil
		},
		Handler: st.cmdSessions,
	})

	ext.RegisterCommand("save", sdk.CommandOptions{
		Description: "Export the current session to Markdown or JSON (/save <md|json> [path])",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "md ", Description: "Export session as Markdown"},
				{Value: "json ", Description: "Export session as JSON"},
			}), nil
		},
		Handler: st.cmdSave,
	})

	ext.RegisterCommand("retry", sdk.CommandOptions{
		Description: "Re-send the last user message in the current session",
		Handler:     st.cmdRetry,
	})

	ext.RegisterCommand("undo", sdk.CommandOptions{
		Description: "Rewind the last user turn (or N turns) in the session tree",
		Handler:     st.cmdUndo,
	})

	ext.RegisterCommand("clear", sdk.CommandOptions{
		Description: "Start a fresh session (Hermes alias for /new)",
		Handler:     st.cmdClear,
	})
	ext.RegisterCommand("reset", sdk.CommandOptions{
		Description: "Start a new session (fresh session ID + history) (alias for /new)",
		Handler:     st.cmdClear,
	})

	ext.RegisterCommand("title", sdk.CommandOptions{
		Description: "Show or set the current session title (/title [name])",
		Handler:     st.cmdTitle,
	})

	ext.RegisterCommand("setup", sdk.CommandOptions{
		Description: "Inspect ~/.hermes setup status or set provider, model, and skin in-place",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "--provider ", Description: "Set default provider in config.yaml (e.g. anthropic, openai, openrouter)"},
				{Value: "--model ", Description: "Set default model in config.yaml and active session"},
				{Value: "--skin ", Description: "Set Hermes skin in config.yaml and active session"},
			}), nil
		},
		Handler: st.cmdSetup,
	})

	ext.RegisterCommand("model", sdk.CommandOptions{
		Description: "Switch model (session-scoped; --global to persist) (usage: /model [model|reset] [--provider name] [--reasoning level] [--global|--session] [--refresh])",
		Handler:     st.cmdModel,
	})

	ext.RegisterCommand("rewind", sdk.CommandOptions{
		Description: "Rewind to an earlier prompt to edit & resend it, or fork from there (usage: /rewind [N | fork N])",
		Handler:     st.cmdRewind,
	})
	ext.RegisterCommand("branch", sdk.CommandOptions{
		Description: "Branch the current session (usage: /branch [--here] [name])",
		Handler:     st.cmdBranch,
	})
	ext.RegisterCommand("fork", sdk.CommandOptions{
		Description: "Branch the current session (alias for /branch)",
		Handler:     st.cmdBranch,
	})
	ext.RegisterCommand("voice", sdk.CommandOptions{
		Description: "Toggle voice mode (usage: /voice [on|off|tts|status])",
		Handler:     st.cmdVoice,
	})
	ext.RegisterCommand("platforms", sdk.CommandOptions{
		Description: "Show gateway/messaging platform status",
		Handler:     st.cmdPlatforms,
	})
	ext.RegisterCommand("gateway", sdk.CommandOptions{
		Description: "Show gateway/messaging platform status (alias for /platforms)",
		Handler:     st.cmdPlatforms,
	})
	ext.RegisterCommand("insights", sdk.CommandOptions{
		Description: "Show usage insights and analytics (usage: /insights [days])",
		Handler:     st.cmdInsights,
	})
	ext.RegisterCommand("copy", sdk.CommandOptions{
		Description: "Copy the last assistant response to clipboard (usage: /copy [number])",
		Handler:     st.cmdCopy,
	})
	ext.RegisterCommand("rollback", sdk.CommandOptions{
		Description: "List or restore filesystem checkpoints (usage: /rollback [number] [--all])",
		Handler:     st.cmdRollback,
	})
	ext.RegisterCommand("journey", sdk.CommandOptions{
		Description: "Open the learning journey timeline (usage: /journey [list|delete <id>|edit <id>])",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "list", Description: "List learned skill and memory node ids"},
				{Value: "delete ", Description: "Delete a learned skill (archived) or memory by node id"},
				{Value: "edit ", Description: "Inspect or edit a learned skill or memory node"},
				{Value: "--json", Description: "Print the raw journey graph payload as JSON"},
			}), nil
		},
		Handler: st.cmdJourney,
	})
	ext.RegisterCommand("learning", sdk.CommandOptions{
		Description: "Open the learning journey timeline (alias for /journey)",
		Handler:     st.cmdJourney,
	})
	ext.RegisterCommand("memory-graph", sdk.CommandOptions{
		Description: "Open the learning journey timeline (alias for /journey)",
		Handler:     st.cmdJourney,
	})
	ext.RegisterCommand("export", sdk.CommandOptions{
		Description: "Export a profile (config, skills, theme) to a shareable archive (usage: /export [profile] [-o output.tar.gz])",
		Handler:     st.cmdExport,
	})
	ext.RegisterCommand("import", sdk.CommandOptions{
		Description: "Import a shared profile archive as a new profile (usage: /import <archive.tar.gz> [--name <name>])",
		Handler:     st.cmdImport,
	})
	ext.RegisterCommand("diff", sdk.CommandOptions{
		Description: "Show git changes in the working directory (usage: /diff [staged|all|session] [--stat] [path...])",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "staged", Description: "Show staged git changes"},
				{Value: "all", Description: "Show all changes vs HEAD"},
				{Value: "session", Description: "Show cumulative session checkpoint diff"},
				{Value: "--stat", Description: "Show diffstat summary only"},
			}), nil
		},
		Handler: st.cmdDiff,
	})
	ext.RegisterCommand("reasoning", sdk.CommandOptions{
		Description: "Manage reasoning effort and display (usage: /reasoning [level|show|hide|full|clamp] [--global])",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "none", Description: "Disable reasoning"},
				{Value: "minimal", Description: "Minimal reasoning effort"},
				{Value: "low", Description: "Low reasoning effort"},
				{Value: "medium", Description: "Medium reasoning effort"},
				{Value: "high", Description: "High reasoning effort"},
				{Value: "xhigh", Description: "Extra-high reasoning effort"},
				{Value: "max", Description: "Maximum reasoning effort"},
				{Value: "ultra", Description: "Ultra reasoning effort"},
				{Value: "show", Description: "Show reasoning output"},
				{Value: "hide", Description: "Hide reasoning output"},
				{Value: "full", Description: "Show full unclamped reasoning"},
				{Value: "clamp", Description: "Clamp reasoning display"},
			}), nil
		},
		Handler: st.cmdReasoning,
	})
	ext.RegisterCommand("fast", sdk.CommandOptions{
		Description: "Fast mode — OpenAI Priority Processing / Anthropic Fast Mode (usage: /fast [normal|fast|auto|cold|ultrafast|status] [--global])",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "normal", Description: "Standard processing tier"},
				{Value: "fast", Description: "Priority / Fast processing tier"},
				{Value: "auto", Description: "Bounded fast window per user turn"},
				{Value: "cold", Description: "Fast mode on first turn only"},
				{Value: "ultrafast", Description: "Ultrafast tier (supported models)"},
				{Value: "status", Description: "Show current fast mode status"},
			}), nil
		},
		Handler: st.cmdFast,
	})
	ext.RegisterCommand("queue", sdk.CommandOptions{
		Description: "Queue a prompt for the next turn, or list/edit/rm/move/clear queued prompts",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "list", Description: "List queued prompts"},
				{Value: "edit ", Description: "Edit queued prompt N"},
				{Value: "rm ", Description: "Remove queued prompt N"},
				{Value: "move ", Description: "Move queued prompt A to B"},
				{Value: "clear", Description: "Clear all queued prompts"},
				{Value: "add ", Description: "Force-enqueue prompt"},
			}), nil
		},
		Handler: st.cmdQueue,
	})
	ext.RegisterCommand("q", sdk.CommandOptions{
		Description: "Queue a prompt for the next turn (alias for /queue)",
		Handler:     st.cmdQueue,
	})
	ext.RegisterCommand("steer", sdk.CommandOptions{
		Description: "Inject a message after the next tool call without interrupting (usage: /steer <prompt>)",
		Handler:     st.cmdSteer,
	})
	ext.RegisterCommand("s", sdk.CommandOptions{
		Description: "Inject a message after the next tool call (alias for /steer)",
		Handler:     st.cmdSteer,
	})
	ext.RegisterCommand("btw", sdk.CommandOptions{
		Description: "Ask a side question about the current conversation without interrupting it (usage: /btw <question>)",
		Handler:     st.cmdBtw,
	})
	ext.RegisterCommand("heartbeat", sdk.CommandOptions{
		Description: "Set a recurring prompt that re-enters this session when idle",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "every ", Description: "Set recurring interval and prompt"},
				{Value: "status", Description: "Show heartbeat status"},
				{Value: "pause", Description: "Pause heartbeat"},
				{Value: "resume", Description: "Resume heartbeat"},
				{Value: "clear", Description: "Clear heartbeat"},
			}), nil
		},
		Handler: st.cmdHeartbeat,
	})
	ext.RegisterCommand("hb", sdk.CommandOptions{
		Description: "Set a recurring prompt that re-enters this session when idle (alias for /heartbeat)",
		Handler:     st.cmdHeartbeat,
	})
	ext.RegisterCommand("loop", sdk.CommandOptions{
		Description: "Re-run a prompt on a recurring interval in this session",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "status", Description: "Show active loop status"},
				{Value: "pause", Description: "Pause loop"},
				{Value: "resume", Description: "Resume loop"},
				{Value: "stop", Description: "Stop loop"},
			}), nil
		},
		Handler: st.cmdLoop,
	})
	ext.RegisterCommand("proactive", sdk.CommandOptions{
		Description: "Re-run a prompt on a recurring interval in this session (alias for /loop)",
		Handler:     st.cmdLoop,
	})
	ext.RegisterCommand("statusbar", sdk.CommandOptions{
		Description: "Toggle the context/model status bar",
		Handler:     st.cmdStatusbar,
	})
	ext.RegisterCommand("sb", sdk.CommandOptions{
		Description: "Toggle the context/model status bar (alias for /statusbar)",
		Handler:     st.cmdStatusbar,
	})
	ext.RegisterCommand("goal", sdk.CommandOptions{
		Description: "Set a standing goal Hermes works on across turns until achieved",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "show", Description: "Show current goal"},
				{Value: "status", Description: "Show goal status"},
				{Value: "draft ", Description: "Draft a paused goal"},
				{Value: "gate add ", Description: "Add a verification shell gate"},
				{Value: "pause", Description: "Pause the active goal"},
				{Value: "resume", Description: "Resume the paused goal"},
				{Value: "clear", Description: "Clear the active goal"},
				{Value: "wait ", Description: "Wait on a PID before judging"},
				{Value: "unwait", Description: "Clear wait barrier"},
			}), nil
		},
		Handler: st.cmdGoal,
	})
	ext.RegisterCommand("subgoal", sdk.CommandOptions{
		Description: "Add or manage extra criteria on the active goal",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "remove ", Description: "Remove subgoal by 1-based index"},
				{Value: "clear", Description: "Clear all subgoals"},
			}), nil
		},
		Handler: st.cmdSubgoal,
	})
	ext.RegisterCommand("worktree", sdk.CommandOptions{
		Description: "Show, list, create, or prune isolated git worktrees",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "new ", Description: "Create a new isolated git worktree"},
				{Value: "list", Description: "List active git worktrees"},
				{Value: "prune", Description: "Prune stale worktrees"},
				{Value: "prune --dry-run", Description: "Preview worktree prune"},
			}), nil
		},
		Handler: st.cmdWorktree,
	})
	ext.RegisterCommand("snapshot", sdk.CommandOptions{
		Description: "Create or restore state snapshots of Hermes config/state",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "list", Description: "List saved state snapshots"},
				{Value: "create ", Description: "Create a new state snapshot"},
				{Value: "restore ", Description: "Restore a snapshot by ID or #"},
				{Value: "prune ", Description: "Keep only the N newest snapshots"},
			}), nil
		},
		Handler: st.cmdSnapshot,
	})
	ext.RegisterCommand("snap", sdk.CommandOptions{
		Description: "Create or restore state snapshots of Hermes config/state (alias for /snapshot)",
		Handler:     st.cmdSnapshot,
	})
	ext.RegisterCommand("bg", sdk.CommandOptions{
		Description: "Run a prompt in a separate background session",
		Handler:     st.cmdBg,
	})
	ext.RegisterCommand("moa", sdk.CommandOptions{
		Description: "Run one prompt through the default Mixture of Agents preset, then restore your model",
		Handler:     st.cmdMoa,
	})
	ext.RegisterCommand("refine", sdk.CommandOptions{
		Description: "Review this conversation now and save lessons to memory/skills",
		Handler:     st.cmdRefine,
	})
	ext.RegisterCommand("review", sdk.CommandOptions{
		Description: "Spawn an independent subagent to review the work just discussed (PR, code, docs)",
		Handler:     st.cmdReview,
	})
	ext.RegisterCommand("plan", sdk.CommandOptions{
		Description: "Write a markdown implementation plan to .hermes/plans/ without executing anything",
		Handler:     st.cmdPlan,
	})
	ext.RegisterCommand("bundles", sdk.CommandOptions{
		Description: "List skill bundles (aliases /<name> for multiple skills)",
		Handler:     st.cmdBundles,
	})
	ext.RegisterCommand("browser", sdk.CommandOptions{
		Description: "Connect browser tools to your live Chromium-family browser via CDP",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "connect ", Description: "Connect to Chromium CDP URL"},
				{Value: "disconnect", Description: "Disconnect browser CDP"},
				{Value: "status", Description: "Show browser CDP connection status"},
			}), nil
		},
		Handler: st.cmdBrowser,
	})
	ext.RegisterCommand("timestamps", sdk.CommandOptions{
		Description: "Toggle [HH:MM] timestamps on messages and /history",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "on", Description: "Enable timestamps"},
				{Value: "off", Description: "Disable timestamps"},
				{Value: "status", Description: "Show timestamp status"},
			}), nil
		},
		Handler: st.cmdTimestamps,
	})
	ext.RegisterCommand("ts", sdk.CommandOptions{
		Description: "Toggle [HH:MM] timestamps on messages and /history (alias for /timestamps)",
		Handler:     st.cmdTimestamps,
	})
	ext.RegisterCommand("busy", sdk.CommandOptions{
		Description: "Control how messages behave while Hermes is working",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "queue", Description: "Queue messages for next turn"},
				{Value: "steer", Description: "Steer after next tool call"},
				{Value: "interrupt", Description: "Interrupt active turn"},
				{Value: "status", Description: "Show busy mode"},
			}), nil
		},
		Handler: st.cmdBusy,
	})
	ext.RegisterCommand("codex-runtime", sdk.CommandOptions{
		Description: "Toggle codex app-server runtime for OpenAI/Codex models",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "auto", Description: "Default Hermes runtime"},
				{Value: "codex_app_server", Description: "Codex app-server runtime"},
				{Value: "on", Description: "Enable codex_app_server"},
				{Value: "off", Description: "Revert to auto"},
			}), nil
		},
		Handler: st.cmdCodexRuntime,
	})
	ext.RegisterCommand("codex_runtime", sdk.CommandOptions{
		Description: "Toggle codex app-server runtime for OpenAI/Codex models (alias for /codex-runtime)",
		Handler:     st.cmdCodexRuntime,
	})
	ext.RegisterCommand("pet", sdk.CommandOptions{
		Description: "Toggle or adopt a petdex mascot (/pet, /pet list, /pet <slug>)",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			items := []sdk.AutocompleteItem{
				{Value: "toggle", Description: "Toggle pet visibility"},
				{Value: "on", Description: "Show the active pet"},
				{Value: "off", Description: "Put pet away"},
				{Value: "status", Description: "Show current pet status"},
				{Value: "list", Description: "Show petdex gallery"},
				{Value: "scale ", Description: "Set pet display scale"},
			}
			for _, p := range builtinPets {
				items = append(items, sdk.AutocompleteItem{Value: p.Slug, Description: p.Description})
			}
			return filterCompletions(prefix, items), nil
		},
		Handler: st.cmdPet,
	})
	ext.RegisterCommand("hatch", sdk.CommandOptions{
		Description: "Generate a new petdex pet from a description",
		Handler:     st.cmdHatch,
	})
	ext.RegisterCommand("generate-pet", sdk.CommandOptions{
		Description: "Generate a new petdex pet from a description (alias for /hatch)",
		Handler:     st.cmdHatch,
	})
	ext.RegisterCommand("battery", sdk.CommandOptions{
		Description: "Toggle a color-coded battery indicator in the status bar",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "on", Description: "Show battery indicator"},
				{Value: "off", Description: "Hide battery indicator"},
				{Value: "status", Description: "Show battery status"},
			}), nil
		},
		Handler: st.cmdBattery,
	})
	ext.RegisterCommand("focus", sdk.CommandOptions{
		Description: "Toggle focus view — show only your prompt and the final response",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "on", Description: "Enable focus view"},
				{Value: "off", Description: "Disable focus view"},
				{Value: "status", Description: "Show focus view status"},
			}), nil
		},
		Handler: st.cmdFocus,
	})
	ext.RegisterCommand("footer", sdk.CommandOptions{
		Description: "Toggle gateway runtime-metadata footer on final replies",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "on", Description: "Enable runtime footer"},
				{Value: "off", Description: "Disable runtime footer"},
				{Value: "status", Description: "Show runtime footer status"},
			}), nil
		},
		Handler: st.cmdFooter,
	})
	ext.RegisterCommand("verbose", sdk.CommandOptions{
		Description: "Cycle tool progress display: off -> new -> all -> verbose",
		Handler:     st.cmdVerbose,
	})
	ext.RegisterCommand("approvals", sdk.CommandOptions{
		Description: "Show or set the persistent dangerous-command approval mode",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "manual", Description: "Prompt for dangerous commands"},
				{Value: "smart", Description: "Smart approval policy"},
				{Value: "off", Description: "Disable dangerous-command prompts"},
			}), nil
		},
		Handler: st.cmdApprovals,
	})
	ext.RegisterCommand("autoprune", sdk.CommandOptions{
		Description: "Turn automatic pruning of old sessions on or off",
		GetArgumentCompletions: func(prefix string) ([]sdk.AutocompleteItem, error) {
			return filterCompletions(prefix, []sdk.AutocompleteItem{
				{Value: "on", Description: "Enable automatic pruning"},
				{Value: "off", Description: "Disable automatic pruning"},
				{Value: "later", Description: "Defer auto-prune prompt"},
				{Value: "status", Description: "Show auto-prune status"},
			}), nil
		},
		Handler: st.cmdAutoprune,
	})
	ext.RegisterCommand("whoami", sdk.CommandOptions{
		Description: "Show your slash command access (admin / user)",
		Handler:     st.cmdWhoami,
	})
	ext.RegisterCommand("config", sdk.CommandOptions{
		Description: "Show current configuration",
		Handler:     st.cmdConfig,
	})
	ext.RegisterCommand("stop", sdk.CommandOptions{
		Description: "Kill all running background processes",
		Handler:     st.cmdStop,
	})
	ext.RegisterCommand("redraw", sdk.CommandOptions{
		Description: "Force a full UI repaint (recovers from terminal drift)",
		Handler:     st.cmdRedraw,
	})
	ext.RegisterCommand("reload", sdk.CommandOptions{
		Description: "Reload .env variables into the running session",
		Handler:     st.cmdReload,
	})
	ext.RegisterCommand("debug", sdk.CommandOptions{
		Description: "Debug report privacy notice and local diagnostic bundle (/debug [upload|local])",
		Handler:     st.cmdDebug,
	})
	ext.RegisterCommand("history", sdk.CommandOptions{
		Description: "Show conversation history",
		Handler:     st.cmdHistory,
	})
	ext.RegisterCommand("version", sdk.CommandOptions{
		Description: "Show Hermes Agent version",
		Handler:     st.cmdVersion,
	})
	ext.RegisterCommand("v", sdk.CommandOptions{
		Description: "Show Hermes Agent version (alias for /version)",
		Handler:     st.cmdVersion,
	})
	ext.RegisterCommand("egress", sdk.CommandOptions{
		Description: "Show Docker egress proxy status",
		Handler:     st.cmdEgress,
	})
	ext.RegisterCommand("reload-skills", sdk.CommandOptions{
		Description: "Re-scan ~/.hermes/skills/ for newly installed or removed skills",
		Handler:     st.cmdReloadSkills,
	})
	ext.RegisterCommand("reload_skills", sdk.CommandOptions{
		Description: "Re-scan ~/.hermes/skills/ for newly installed or removed skills (alias for /reload-skills)",
		Handler:     st.cmdReloadSkills,
	})
	ext.RegisterCommand("image", sdk.CommandOptions{
		Description: "Attach an image file to your next message",
		Handler:     st.cmdImage,
	})
	// Upstream Hermes commands from hermes_cli/commands.py and ui-tui/src/app/slash/commands/
	// that pig-hermes does not provide: register them with a single honest notice so typing
	// them does not fall through to the model as a user prompt.
	for _, name := range unsupportedUpstreamCommands {
		cmdName := name
		ext.RegisterCommand(cmdName, sdk.CommandOptions{
			Description: fmt.Sprintf("Not provided in pig-hermes (upstream /%s)", cmdName),
			Handler: func(ctx sdk.Context, _ string) error {
				st.show(ctx, fmt.Sprintf("/%s is not provided by pig-hermes.", cmdName))
				return nil
			},
		})
	}
	ext.RegisterCommand("init", sdk.CommandOptions{
		Description: "Generate or update AGENTS.md project instructions from a repo scan",
		Handler:     st.cmdInit,
	})
	ext.RegisterCommand("learn", sdk.CommandOptions{
		Description: "Learn a reusable skill from anything you describe (dirs, URLs, this chat, notes)",
		Handler:     st.cmdLearn,
	})
	ext.RegisterCommand("help", sdk.CommandOptions{
		Description: "Show available Hermes slash commands and shortcuts",
		Handler:     st.cmdHelp,
	})
}

func filterCompletions(prefix string, items []sdk.AutocompleteItem) []sdk.AutocompleteItem {
	p := strings.ToLower(strings.TrimSpace(prefix))
	if p == "" {
		return items
	}
	var out []sdk.AutocompleteItem
	for _, it := range items {
		val := strings.ToLower(strings.TrimSpace(it.Value))
		if val == p {
			continue
		}
		if strings.HasPrefix(val, p) {
			out = append(out, it)
		}
	}
	return out
}

func (s *state) cmdMemory(ctx sdk.Context, args string) error {
	trimmed := strings.TrimSpace(args)
	fields := strings.Fields(trimmed)
	sub := "show"
	if len(fields) > 0 {
		sub = strings.ToLower(fields[0])
	}

	switch sub {
	case "show", "status", "":
		memEntries, memChars, memLimit, _ := s.memStore.ReadLive(memory.TargetMemory)
		userEntries, userChars, userLimit, _ := s.memStore.ReadLive(memory.TargetUser)
		lines := []string{
			"Hermes Memory",
			fmt.Sprintf("  MEMORY.md: %d/%d chars (%d%%, %d entries)", memChars, memLimit, calcPercent(memChars, memLimit), len(memEntries)),
		}
		for i, e := range memEntries {
			lines = append(lines, fmt.Sprintf("    %d. %s", i+1, e))
		}
		lines = append(lines, fmt.Sprintf("  USER.md:   %d/%d chars (%d%%, %d entries)", userChars, userLimit, calcPercent(userChars, userLimit), len(userEntries)))
		for i, e := range userEntries {
			lines = append(lines, fmt.Sprintf("    %d. %s", i+1, e))
		}
		// Upstream ui-tui/src/app/createSlashHandler.ts:159-163 opens the pager
		// overlay for multi-line slash command output (>2 non-empty lines).
		if openHermesPagerOverlay(ctx, "Memory", lines, 0, 0) {
			return nil
		}
		s.show(ctx, strings.Join(lines, "\n"))
		return nil
	case "add":
		rest := strings.TrimSpace(strings.TrimPrefix(trimmed, fields[0]))
		if rest == "" {
			s.show(ctx, "usage: /memory add [memory|user] <entry text>")
			return nil
		}
		target := memory.TargetMemory
		restFields := strings.Fields(rest)
		if len(restFields) >= 2 && (strings.EqualFold(restFields[0], "memory") || strings.EqualFold(restFields[0], "user")) {
			if strings.EqualFold(restFields[0], "user") {
				target = memory.TargetUser
			}
			rest = strings.TrimSpace(strings.TrimPrefix(rest, restFields[0]))
		}
		res, err := s.memStore.Apply(context.Background(), target, []memory.Operation{
			{Action: "add", Content: rest},
		})
		if err != nil {
			s.show(ctx, fmt.Sprintf("memory add failed: %v", err))
			return nil
		}
		s.updateStatusBar(ctx)
		s.show(ctx, fmt.Sprintf("Added to %s (%d/%d chars, %d%%)", target, res.CharsUsed, res.CharsLimit, res.Percent))
		return nil

	case "clear":
		target := memory.TargetMemory
		if len(fields) >= 2 && strings.EqualFold(fields[1], "user") {
			target = memory.TargetUser
		}
		entries, _, _, err := s.memStore.ReadLive(target)
		if err != nil {
			s.show(ctx, fmt.Sprintf("memory clear failed: %v", err))
			return nil
		}
		if len(entries) == 0 {
			s.show(ctx, fmt.Sprintf("%s is already empty.", target))
			return nil
		}
		ops := make([]memory.Operation, 0, len(entries))
		for _, e := range entries {
			ops = append(ops, memory.Operation{Action: "remove", OldText: e})
		}
		res, err := s.memStore.Apply(context.Background(), target, ops)
		if err != nil {
			s.show(ctx, fmt.Sprintf("memory clear failed: %v", err))
			return nil
		}
		s.updateStatusBar(ctx)
		s.show(ctx, fmt.Sprintf("Cleared %s (%d/%d chars, %d%%)", target, res.CharsUsed, res.CharsLimit, res.Percent))
		return nil

	case "pending", "queue":
		pendingStore := s.memStore.PendingStore()
		if pendingStore == nil {
			s.show(ctx, "Memory review queue is unavailable.")
			return nil
		}
		changes, err := pendingStore.List()
		if err != nil {
			s.show(ctx, fmt.Sprintf("memory pending failed: %v", err))
			return nil
		}
		if len(changes) == 0 {
			s.show(ctx, "No pending memory changes.")
			return nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Pending memory changes (%d):\n", len(changes))
		for _, c := range changes {
			fmt.Fprintf(&b, "  %s  %s  [%s]\n", c.ID, c.Summary, c.CreatedAt)
		}
		b.WriteString("Use /memory approve <id> or /memory reject <id>.")
		s.show(ctx, b.String())
		return nil

	case "approve":
		if len(fields) < 2 {
			s.show(ctx, "usage: /memory approve <id>")
			return nil
		}
		pendingStore := s.memStore.PendingStore()
		rec, ok, err := pendingStore.Get(fields[1])
		if err != nil {
			s.show(ctx, fmt.Sprintf("memory approve failed: %v", err))
			return nil
		}
		if !ok {
			s.show(ctx, fmt.Sprintf("No pending memory change with id %q.", fields[1]))
			return nil
		}
		res, err := s.memStore.Apply(context.Background(), rec.Target, rec.Operations)
		if err != nil {
			s.show(ctx, fmt.Sprintf("memory approve failed: %v", err))
			return nil
		}
		_ = pendingStore.Remove(rec.ID)
		s.updateStatusBar(ctx)
		s.show(ctx, fmt.Sprintf("Approved %s: applied %d operation(s) to %s (%d/%d chars, %d%%)", rec.ID, len(rec.Operations), rec.Target, res.CharsUsed, res.CharsLimit, res.Percent))
		return nil

	case "reject":
		if len(fields) < 2 {
			s.show(ctx, "usage: /memory reject <id>")
			return nil
		}
		pendingStore := s.memStore.PendingStore()
		if _, ok, err := pendingStore.Get(fields[1]); err != nil {
			s.show(ctx, fmt.Sprintf("memory reject failed: %v", err))
			return nil
		} else if !ok {
			s.show(ctx, fmt.Sprintf("No pending memory change with id %q.", fields[1]))
			return nil
		}
		if err := pendingStore.Remove(fields[1]); err != nil {
			s.show(ctx, fmt.Sprintf("memory reject failed: %v", err))
			return nil
		}
		s.show(ctx, fmt.Sprintf("Rejected pending memory change %s.", fields[1]))
		return nil

	case "approval", "gate":
		cur := s.cfg != nil && s.cfg.MemoryReviewChanges
		if len(fields) < 2 || strings.EqualFold(fields[1], "status") {
			state := "off (changes apply immediately)"
			if cur {
				state = "on (memory changes queue for review)"
			}
			s.show(ctx, "Memory review approval gate: "+state)
			return nil
		}
		switch strings.ToLower(fields[1]) {
		case "on", "true", "yes":
			if s.cfg != nil {
				s.cfg.MemoryReviewChanges = true
			}
			_ = s.persistConfigKey("memory.review_changes", "true")
			s.show(ctx, "Memory review approval gate set to: on")
		case "off", "false", "no":
			if s.cfg != nil {
				s.cfg.MemoryReviewChanges = false
			}
			_ = s.persistConfigKey("memory.review_changes", "false")
			s.show(ctx, "Memory review approval gate set to: off")
		default:
			s.show(ctx, "usage: /memory approval [on|off|status]")
		}
		return nil

	default:
		s.show(ctx, "usage: /memory [show | add [memory|user] <text> | clear [memory|user] | pending | approve <id> | reject <id> | approval [on|off|status]]")
		return nil
	}
}

func (s *state) cmdSkills(ctx sdk.Context, args string) error {
	fields := strings.Fields(strings.TrimSpace(args))
	sub := "list"
	if len(fields) > 0 {
		sub = strings.ToLower(fields[0])
	}
	skills := discoverSkills(s.paths.SkillsDir)

	switch sub {
	case "list", "ls", "":
		// Interactive 3-stage Skills Hub overlay when invoked bare (`/skills`) with UI.
		// Upstream opens the hub even when no skills are installed and renders its
		// empty state there.
		if len(fields) == 0 && safeHasUI(ctx) {
			if picked, ok := openSkillsHubOverlay(ctx, skills, s.paths.SkillsDir); ok {
				if p, _ := picked["path"].(string); p != "" {
					if raw, rerr := os.ReadFile(p); rerr == nil {
						s.show(ctx, string(raw))
					}
				}
				return nil
			}
		}
		if len(skills) == 0 {
			s.show(ctx, fmt.Sprintf("No skills found in %s/skills", paths.DisplayHermesHome(s.paths.Home)))
			return nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Hermes Skills (%d)\n", len(skills))
		for _, sk := range skills {
			if sk.Description != "" {
				fmt.Fprintf(&b, "  - %s: %s\n", sk.Name, sk.Description)
			} else {
				fmt.Fprintf(&b, "  - %s\n", sk.Name)
			}
		}
		s.show(ctx, strings.TrimRight(b.String(), "\n"))
		return nil
	case "search":
		if len(fields) < 2 {
			s.show(ctx, "usage: /skills search <query>")
			return nil
		}
		q := strings.ToLower(strings.Join(fields[1:], " "))
		var matches []discoveredSkill
		for _, sk := range skills {
			if strings.Contains(strings.ToLower(sk.Name), q) || strings.Contains(strings.ToLower(sk.Description), q) {
				matches = append(matches, sk)
			}
		}
		if len(matches) == 0 {
			s.show(ctx, fmt.Sprintf("No skills matching %q", q))
			return nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Matching Skills (%d)\n", len(matches))
		for _, sk := range matches {
			fmt.Fprintf(&b, "  - %s: %s\n", sk.Name, sk.Description)
		}
		s.show(ctx, strings.TrimRight(b.String(), "\n"))
		return nil

	case "inspect", "view":
		if len(fields) < 2 {
			s.show(ctx, "usage: /skills inspect <name>")
			return nil
		}
		target := fields[1]
		for _, sk := range skills {
			if strings.EqualFold(sk.Name, target) {
				raw, err := os.ReadFile(sk.Path)
				if err != nil {
					s.show(ctx, fmt.Sprintf("failed to read skill %q: %v", target, err))
					return nil
				}
				s.show(ctx, string(raw))
				return nil
			}
		}
		s.show(ctx, fmt.Sprintf("Skill %q not found.", target))
		return nil

	default:
		s.show(ctx, "usage: /skills [list | search <query> | inspect <name>]")
		return nil
	}
}

func (s *state) cmdProfile(ctx sdk.Context, _ string) error {
	// Upstream gateway/slash_commands.py:310-332: show active profile and home.
	var b strings.Builder
	fmt.Fprintf(&b, "👤 **Profile:** `%s`\n", s.paths.ProfileName)
	fmt.Fprintf(&b, "📂 **Home:** `%s`", paths.DisplayHermesHome(s.paths.Home))
	s.show(ctx, b.String())
	return nil
}

func (s *state) cmdSkin(ctx sdk.Context, args string) error {
	target := strings.TrimSpace(args)
	if target == "" {
		cur := s.currentSkin()
		name := cur.Name
		if name == "" {
			name = "default"
		}
		s.show(ctx, fmt.Sprintf("skin: %s", name))
		return nil
	}
	if strings.EqualFold(target, "list") {
		cur := s.currentSkin()
		userSkins := LoadUserSkins(s.paths.Home)
		var b strings.Builder
		fmt.Fprintf(&b, "Active Skin: %s (%s)\n", cur.Name, cur.Description)
		fmt.Fprintf(&b, "Built-in Skins (%d):\n", len(builtinSkinOrder))
		for _, name := range builtinSkinOrder {
			sk, _ := GetSkin(name)
			marker := " "
			if strings.EqualFold(name, cur.Name) {
				marker = "*"
			}
			fmt.Fprintf(&b, "  %s %-15s %s [%s / %s]\n",
				marker, sk.Name, sk.Description, sk.Color("banner_title", ""), sk.Color("banner_accent", ""))
		}
		if len(userSkins) > 0 {
			fmt.Fprintf(&b, "Custom Skins (%d in %s/skins):\n", len(userSkins), paths.DisplayHermesHome(s.paths.Home))
			for _, sk := range userSkins {
				marker := " "
				if strings.EqualFold(sk.Name, cur.Name) {
					marker = "*"
				}
				fmt.Fprintf(&b, "  %s %-15s (custom) %s [%s / %s]\n",
					marker, sk.Name, sk.Description, sk.Color("banner_title", ""), sk.Color("banner_accent", ""))
			}
		}
		s.show(ctx, strings.TrimRight(b.String(), "\n"))
		return nil
	}

	sk, ok := GetSkinForHome(s.paths.Home, target)
	if !ok {
		names := BuiltinSkinNames()
		for _, us := range LoadUserSkins(s.paths.Home) {
			names = append(names, us.Name)
		}
		s.show(ctx, fmt.Sprintf("Unknown skin %q. Available: %s", target, strings.Join(names, ", ")))
		return nil
	}
	s.mu.Lock()
	s.skin = sk.Name
	s.mu.Unlock()

	if agentDir := resolveAgentDir(); agentDir != "" {
		_ = EnsureThemeFiles(agentDir)
		_ = EnsureSkinThemeFile(agentDir, sk)
	}
	_, _ = ctx.SetTheme("hermes-" + strings.ToLower(sk.Name))
	_ = config.SetKey(s.paths.ConfigFile, "display.skin", sk.Name)
	s.updateStatusBar(ctx)
	s.installInputRuleWidget(ctx)
	s.installFooterRenderer(ctx)
	s.refreshBannerIfPinned(ctx)
	s.show(ctx, fmt.Sprintf("skin → %s", sk.Name))
	return nil
}

func (s *state) cmdHelp(ctx sdk.Context, _ string) error {
	// Upstream ui-tui/src/app/slash/commands/core.ts:129-156 ignores any arg
	// passed to /help and renders the full categorized command + hotkey panel.
	var b strings.Builder
	b.WriteString("HERMES:HELP_PANEL\n")
	type helpSection struct {
		title string
		rows  [][2]string
		text  string
	}
	skillsCount := 0
	for _, sk := range discoverSkills(s.paths.SkillsDir) {
		if sk.Path != "" && skillRequiresUnavailableToolset(sk.Path) {
			continue
		}
		skillsCount++
	}
	// Upstream tui_gateway/command_discovery.py:141-155 + hermes_cli/commands.py:
	// full categorized command catalog + skill count footer + TUI + Hotkeys.
	sections := []helpSection{
		{
			title: "Session",
			rows: [][2]string{
				{"/new", "Start a new session (fresh session ID + history) (usage: /new [name])"},
				{"/clear", "Clear screen and start a new session"},
				{"/redraw", "Force a full UI repaint (recovers from terminal drift)"},
				{"/history", "Show conversation history"},
				{"/save", "Export the current conversation (bare /save shows usage) (usage: /save <json|md|html> [filename] [redact])"},
				{"/retry", "Retry the last message (resend to agent)"},
				{"/prompt", "Compose your next prompt in $EDITOR (markdown), then send it (usage: /prompt [initial text])"},
				{"/undo", "Back up N user turns and re-prompt (default 1) (usage: /undo [N])"},
				{"/rewind", "Rewind to an earlier prompt to edit & resend it, or fork from there (Esc Esc) (usage: /rewind [N | fork N])"},
				{"/title", "Set a title for the current session (usage: /title [name])"},
				{"/handoff", "Hand off this session to a messaging platform (Telegram, Discord, etc.) (usage: /handoff <platform>)"},
				{"/branch", "Branch the current session (new thread on Discord/Telegram/Slack/Matrix; --here stays here) (usage: /branch [--here] [name])"},
				{"/worktree", "Show, list, create, or prune isolated git worktrees (usage: /worktree [new [name]|list|prune [--dry-run]])"},
				{"/compress", "Compress conversation context (add 'here [N]' to keep recent N turns; --preview shows what would happen) (usage: /compress [here [N] | focus topic | --preview|--dry-run])"},
				{"/rollback", "List or restore filesystem checkpoints (restores keep your hand-edits; --all overrides) (usage: /rollback [number] [--all])"},
				{"/snapshot", "Create or restore state snapshots of Hermes config/state (usage: /snapshot [create|restore <id>|prune])"},
				{"/stop", "Kill all running background processes"},
				{"/bg", "Run a prompt in a separate background session (usage: /bg <prompt>)"},
				{"/btw", "Ask a side question about the current conversation without interrupting it (usage: /btw <question>)"},
				{"/agents", "Show active agents and running tasks"},
				{"/journey", "Open the learning journey timeline (usage: /journey [list|delete <id>|edit <id>])"},
				{"/queue", "Queue a prompt for the next turn, or list/edit/rm/move/clear queued prompts (usage: /queue [<prompt>|list|edit N <prompt>|rm N|move A B|clear])"},
				{"/steer", "Inject a message after the next tool call without interrupting (usage: /steer <prompt>)"},
				{"/goal", "Set a standing goal Hermes works on across turns until achieved (usage: /goal [text | -- <text> | draft <text> | show | gate add <cmd> | pause | resume | continue [N] | clear | status | wait <pid> | unwait])"},
				{"/heartbeat", "Set a recurring prompt that re-enters this session when idle (usage: /heartbeat [every <interval> <prompt> | status | pause | resume | clear])"},
				{"/refine", "Review this conversation now and save lessons to memory/skills (usage: /refine [focus instructions])"},
				{"/review", "Spawn an independent subagent to review the work just discussed (PR, code, docs) (usage: /review [review instructions])"},
				{"/loop", "Re-run a prompt on a recurring interval in this session (usage: /loop [interval] <prompt> [--times N] [--until <condition>] | status | pause | resume | stop)"},
				{"/plan", "Write a markdown implementation plan to .hermes/plans/ without executing anything (usage: /plan [task])"},
				{"/moa", "Run one prompt through the default Mixture of Agents preset, then restore your model (usage: /moa <prompt>)"},
				{"/subgoal", "Add or manage extra criteria on the active goal (usage: /subgoal [text | remove N | clear])"},
				{"/status", "Show session, model, token, and context info"},
				{"/egress", "Show Docker egress proxy status (usage: /egress [status])"},
				{"/context", "Show detailed context window view with usage gauge, category breakdown, compression stats, and throughput (usage: /context [all])"},
				{"/resume", "Resume a previously-named session (usage: /resume [name])"},
				{"/sessions", "Browse and resume previous sessions"},
			},
		},
		{
			title: "Configuration",
			rows: [][2]string{
				{"/export", "Export a profile (config, skills, theme) to a shareable archive (usage: /export [profile] [-o output.tar.gz])"},
				{"/import", "Import a shared profile archive as a new profile (usage: /import <archive.tar.gz> [--name <name>])"},
				{"/config", "Show current configuration"},
				{"/model", "Switch model (session-scoped; --global to persist) (usage: /model [model|reset] [--provider name] [--reasoning level] [--global|--session] [--refresh])"},
				{"/codex-runtime", "Toggle codex app-server runtime for OpenAI/Codex models (usage: /codex-runtime [auto|codex_app_server])"},
				{"/personality", "Set a predefined personality (usage: /personality [name])"},
				{"/statusbar", "Toggle the context/model status bar"},
				{"/battery", "Toggle a color-coded battery indicator in the status bar (usage: /battery [on|off|status])"},
				{"/timestamps", "Toggle [HH:MM] timestamps on messages and /history (usage: /timestamps [on|off|status])"},
				{"/verbose", "Cycle tool progress display: off -> new -> all -> verbose"},
				{"/focus", "Toggle focus view — show only your prompt and the final response (usage: /focus [on|off|status])"},
				{"/footer", "Toggle gateway runtime-metadata footer on final replies (usage: /footer [on|off|status])"},
				{"/yolo", "Toggle YOLO mode (skip all dangerous command approvals)"},
				{"/approvals", "Show or set the persistent dangerous-command approval mode (usage: /approvals [manual|smart|off])"},
				{"/reasoning", "Manage reasoning effort and display (usage: /reasoning [level|show|hide|full|clamp] [--global])"},
				{"/fast", "Fast mode — OpenAI Priority Processing / Anthropic Fast Mode (normal/fast/auto/cold/ultrafast) (usage: /fast [normal|fast|auto|cold|ultrafast|status] [--global])"},
				{"/skin", "Show or change the display skin/theme (usage: /skin [name])"},
				{"/indicator", "Pick the TUI busy-indicator style (usage: /indicator [ascii|emoji|kaomoji|unicode])"},
				{"/voice", "Toggle voice mode (usage: /voice [on|off|tts|status])"},
				{"/wake", "Toggle the 'Hey Hermes' wake word listener (usage: /wake [on|off|status])"},
				{"/busy", "Control how messages behave while Hermes is working (usage: /busy [queue|steer|interrupt|status])"},
				{"/autoprune", "Turn automatic pruning of old sessions on or off (usage: /autoprune [on|off|later|status])"},
			},
		},
		{
			title: "Info",
			rows: [][2]string{
				{"/whoami", "Show your slash command access (admin / user)"},
				{"/profile", "Show active profile name and home directory"},
				{"/diff", "Show git changes in the working directory (usage: /diff [staged|all|session] [--stat] [path...])"},
				{"/help", "Show available commands (/help skills lists skill commands, /help <text> filters) (usage: /help [skills|<filter>])"},
				{"/palette", "Open the fuzzy command palette (also Ctrl+P)"},
				{"/usage", "Show token usage and rate limits; `reset` redeems a banked Codex limit reset (usage: /usage [reset [--force]])"},
				{"/subscription", "View your Nous plan and change it in the browser"},
				{"/login", "Sign in with a Nous account (keeps your connectors)"},
				{"/topup", "Show your Nous balance and manage billing on the portal"},
				{"/insights", "Show usage insights and analytics (usage: /insights [days])"},
				{"/platforms", "Show gateway/messaging platform status"},
				{"/copy", "Copy the last assistant response to clipboard (usage: /copy [number])"},
				{"/paste", "Attach clipboard image from your clipboard"},
				{"/image", "Attach a local image file for your next prompt (usage: /image <path>)"},
				{"/update", "Update Hermes Agent to the latest version"},
				{"/version", "Show Hermes Agent version"},
				{"/debug", "Debug report (versions, config keys, error counts; no log text): shows the privacy notice; /debug upload shares links (usage: /debug [upload|nous upload|local])"},
			},
		},
		{
			title: "Tools & Skills",
			rows: [][2]string{
				{"/tools", "Manage tools: /tools [list|disable|enable] [name...] (usage: /tools [list|disable|enable] [name...])"},
				{"/toolsets", "List available toolsets"},
				{"/skills", "Search, install, inspect, or manage skills"},
				{"/memory", "Review pending memory writes / toggle the approval gate (usage: /memory [pending|approve|reject|approval] [id|on|off])"},
				{"/bundles", "List skill bundles (aliases /<name> for multiple skills)"},
				{"/pet", "Toggle or adopt a petdex mascot (/pet, /pet list, /pet <slug>) (usage: /pet [toggle|list|scale <n>|<slug>])"},
				{"/hatch", "Generate a new petdex pet from a description (usage: /hatch [description])"},
				{"/learn", "Learn a reusable skill from anything you describe (dirs, URLs, this chat, notes) (usage: /learn <what to learn from>)"},
				{"/init", "Generate or update AGENTS.md project instructions from a repo scan (usage: /init [notes])"},
				{"/cron", "Manage scheduled tasks (usage: /cron [subcommand])"},
				{"/suggestions", "Review suggested automations (accept/dismiss) (usage: /suggestions [accept|dismiss N | catalog])"},
				{"/blueprint", "Set up an automation from a blueprint template (usage: /blueprint [name] [slot=value ...])"},
				{"/curator", "Background skill maintenance (status, run, pin, archive, list-archived) (usage: /curator [subcommand])"},
				{"/kanban", "Multi-profile collaboration board (tasks, links, comments) (usage: /kanban [subcommand])"},
				{"/reload", "Reload .env variables into the running session"},
				{"/reload-mcp", "Reload MCP servers from config"},
				{"/reload-skills", "Re-scan ~/.hermes/skills/ for newly installed or removed skills"},
				{"/browser", "Connect browser tools to your live Chromium-family browser via CDP (usage: /browser [connect|disconnect|status])"},
				{"/plugins", "List installed plugins and their status (usage: /plugins [update|auto-update [on|off]])"},
			},
		},
		{
			title: "Exit",
			rows: [][2]string{
				{"/quit", "Exit the CLI (use --delete to also remove session history) (usage: /quit [--delete])"},
			},
		},
		{
			title: "TUI",
			rows: [][2]string{
				{"/density", "Toggle compact display mode"},
				{"/logs", "Show recent gateway log lines"},
				{"/mouse", "Set mouse tracking preset [on|off|toggle|wheel|buttons|all]"},
			},
		},
		{
			text: fmt.Sprintf("%d skill commands available — /skills to browse", skillsCount),
		},
		{
			title: "TUI",
			rows: [][2]string{
				{"/connectors", "manage connector accounts (rename, add another, reconnect, remove)"},
				{"/details [hidden|collapsed|expanded|cycle]", "set global agent detail visibility mode"},
				{"/details <section> [hidden|collapsed|expanded|reset]", "override one section (thinking/tools/subagents/activity)"},
				{"/fortune [random|daily]", "show a random or daily local fortune"},
				{"/grid-test [cols]x[rows]", "open the interactive widget-grid demo"},
				{"/dialog-test [zone]", "open a sample dialog overlay with a faked backdrop"},
			},
		},
		{
			title: "Hotkeys",
			rows: [][2]string{
				{"Cmd+C", "copy selection"},
				{"Ctrl+C", "clear draft / interrupt / exit"},
				{"Cmd+D", "exit"},
				{"Cmd+G / Alt+G", "open $EDITOR (Alt+G fallback for VSCode/Cursor)"},
				{"Cmd+L", "redraw / repaint"},
				{"Cmd+V / /paste", "paste text; /paste attaches clipboard image"},
				{"Esc Esc", "discard draft (recall with ↑)"},
				{"Esc Esc", "empty composer, idle: Esc then Esc browses earlier prompts to edit (/rewind)"},
				{"Tab", "apply completion"},
				{"↑/↓", "completions / queue edit / history"},
				{"Ctrl+X", "open live session switcher (deletes queued message while editing)"},
				{"Ctrl+T", "expand live agents (keeps your draft)"},
				{"Ctrl+P", "expand / collapse a pasted-text chip (sent pastes when the composer has none)"},
				{"Ctrl+R / F7", "collapse / restore live agent preview"},
				{"Ctrl+O", "open model picker (keeps your draft; applies to next turn mid-stream)"},
				{"Cmd+A/E", "home / end of line"},
				{"Cmd+Z / Cmd+Y", "undo / redo input edits"},
				{"Cmd+W", "delete word"},
				{"Cmd+U/K", "kill to line start / end (repeat across lines)"},
				{"Cmd+←/→", "jump word"},
				{"Home/End", "start / end of line"},
				{"Shift+Enter / Alt+Enter", "insert newline"},
				{`\+Enter`, "multi-line continuation (fallback)"},
				{"!<cmd>", "run a shell command (e.g. !ls, !git status)"},
				{"{!<cmd>}", `interpolate shell output inline (e.g. "branch is {!git branch --show-current}")`},
			},
		},
	}
	for _, sec := range sections {
		if sec.text != "" {
			b.WriteString("TEXT:" + sec.text + "\n")
			continue
		}
		if len(sec.rows) == 0 {
			continue
		}
		b.WriteString("TITLE:" + sec.title + "\n")
		for _, row := range sec.rows {
			b.WriteString("ROW:" + row[0] + "§§" + row[1] + "\n")
		}
	}
	s.show(ctx, strings.TrimRight(b.String(), "\n"))
	return nil
}

func (s *state) cmdToolsets(ctx sdk.Context, args string) error {
	target := strings.TrimSpace(args)
	if target != "" && !strings.EqualFold(target, "list") {
		resolved := ResolveToolsetTools(target)
		if len(resolved) == 0 {
			s.show(ctx, fmt.Sprintf("Unknown toolset %q.", target))
			return nil
		}
		s.mu.Lock()
		s.toolset = target
		s.mu.Unlock()
		ctx.SetActiveTools(mergeSiblingExtensionTools(ctx, resolved))
		s.show(ctx, fmt.Sprintf("Active toolset set to %s (%d tools): %s", target, len(resolved), strings.Join(resolved, ", ")))
		return nil
	}

	s.mu.RLock()
	active := s.toolset
	s.mu.RUnlock()
	enabledTools := make(map[string]bool)
	for _, t := range ResolveToolsetTools(active) {
		enabledTools[t] = true
	}

	// Upstream locales/en.yaml:3470-3474 + createSlashHandler.ts:159-163:
	// bordered `(+---+) (^_^)b Available Toolsets` header + toolset rows in pager overlay.
	lines := []string{
		"+----------------------------------------------------------+",
		"|                (^_^)b Available Toolsets                 |",
		"+----------------------------------------------------------+",
	}
	for _, ts := range BuiltinToolsets() {
		tsTools := ResolveToolsetTools(ts.Name)
		isActive := strings.EqualFold(ts.Name, active)
		if !isActive && len(tsTools) > 0 {
			allEnabled := true
			for _, tn := range tsTools {
				if !enabledTools[tn] {
					allEnabled = false
					break
				}
			}
			isActive = allEnabled
		}
		mark := "   "
		if isActive {
			mark = "(*)"
		}
		lines = append(lines, fmt.Sprintf("  %s %-18s [%2d tools] - %s", mark, ts.Name, len(tsTools), ts.Description))
	}
	lines = append(lines,
		"",
		"(*) = currently enabled",
		"Tip: Use 'all' or '*' to enable all toolsets",
		"Example: python cli.py --toolsets web,terminal",
	)
	if openHermesPagerOverlay(ctx, "Toolsets", lines, 0, 0) {
		return nil
	}
	s.show(ctx, strings.Join(lines, "\n"))
	return nil
}

// mergeSiblingExtensionTools keeps non-Hermes tools registered by sibling extensions
// (such as oh-my-hermes's omh_* tools or MCP mcp__* tools) active when a Hermes toolset is selected.
func mergeSiblingExtensionTools(ctx sdk.Context, hermesTools []string) []string {
	allHermes := make(map[string]bool)
	for _, name := range ResolveToolsetTools("hermes-cli") {
		allHermes[name] = true
	}
	seen := make(map[string]bool, len(hermesTools))
	out := make([]string, 0, len(hermesTools))
	for _, name := range hermesTools {
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	if all, err := ctx.GetAllTools(); err == nil {
		for _, t := range all {
			if t.Name != "" && !allHermes[t.Name] && !seen[t.Name] {
				seen[t.Name] = true
				out = append(out, t.Name)
			}
		}
	}
	return out
}

func (s *state) cmdTools(ctx sdk.Context, args string) error {
	return RunToolsCommand(ctx, s, args)
}

func (s *state) cmdCron(ctx sdk.Context, args string) error {
	fields := strings.Fields(strings.TrimSpace(args))
	sub := "list"
	if len(fields) > 0 {
		sub = strings.ToLower(fields[0])
	}

	store := agents.NewCronStore(s.paths.CronJobsFile)
	switch sub {
	case "list", "ls", "":
		jobs, err := store.List(true)
		if err != nil {
			s.show(ctx, fmt.Sprintf("failed to load cron jobs: %v", err))
			return nil
		}
		if safeHasUI(ctx) && len(jobs) == 0 {
			lines := []string{
				"+--------------------------------------------------------------------+",
				"|                       (^_^) Scheduled Tasks                        |",
				"+--------------------------------------------------------------------+",
				"  Commands:",
				"    /cron list",
				`    /cron add "every 2h" "Check server status" [--skill blogwatcher]`,
				`    /cron edit <job_id> --schedule "every 4h" --prompt "New task"`,
				"    /cron edit <job_id> --skill blogwatcher --skill maps",
				"    /cron edit <job_id> --remove-skill blogwatcher",
				"    /cron edit <job_id> --clear-skills",
				"    /cron pause <job_id>",
				"    /cron resume <job_id>",
				"    /cron run <job_id>",
				"    /cron remove <job_id>",
				"  No scheduled jobs. Use '/cron add' to create one.",
				"",
				"",
			}
			if openHermesPagerOverlay(ctx, "Cron", lines, 26, 0) {
				return nil
			}
		}
		s.show(ctx, formatCronJobs(jobs))
		return nil

	case "pause":
		if len(fields) < 2 {
			s.show(ctx, "usage: /cron pause <id>")
			return nil
		}
		id := fields[1]
		job, err := store.Pause(id)
		if err != nil {
			s.show(ctx, fmt.Sprintf("failed to pause cron job: %v", err))
			return nil
		}
		s.show(ctx, fmt.Sprintf("Paused cron job %s", job.ID))
		return nil

	case "resume":
		if len(fields) < 2 {
			s.show(ctx, "usage: /cron resume <id>")
			return nil
		}
		id := fields[1]
		job, err := store.Resume(id)
		if err != nil {
			s.show(ctx, fmt.Sprintf("failed to resume cron job: %v", err))
			return nil
		}
		s.show(ctx, fmt.Sprintf("Resumed cron job %s", job.ID))
		return nil

	case "remove", "rm", "delete":
		if len(fields) < 2 {
			s.show(ctx, "usage: /cron remove <id>")
			return nil
		}
		id := fields[1]
		job, err := store.Remove(id)
		if err != nil {
			s.show(ctx, fmt.Sprintf("failed to remove cron job: %v", err))
			return nil
		}
		s.show(ctx, fmt.Sprintf("Removed cron job %s", job.ID))
		return nil

	default:
		s.show(ctx, "usage: /cron [list | pause <id> | resume <id> | remove <id>]")
		return nil
	}
}

func (s *state) cmdUsage(ctx sdk.Context, _ string) error {
	ledger := usage.Default()
	inTok, outTok, cost, turns, toolCalls := ledger.Totals()
	records := ledger.Snapshot()
	sort.Slice(records, func(i, j int) bool { return records[i].SessionID < records[j].SessionID })

	// Upstream ui-tui/src/app/slash/commands/session.ts:908-916:
	// before any API call, emit `no API calls yet`.
	if len(records) == 0 && turns == 0 && inTok == 0 && outTok == 0 {
		s.show(ctx, "no API calls yet")
		return nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Hermes Usage Ledger\n")
	fmt.Fprintf(&b, "  Totals: %d in / %d out tokens · $%.4f · %d turns · %d tool calls\n",
		inTok, outTok, cost, turns, toolCalls)
	for _, r := range records {
		role := "session"
		if r.ParentID != "" {
			role = "child of " + r.ParentID
		}
		fmt.Fprintf(&b, "  - %s (%s, %s): %d in / %d out · $%.4f · %d turns\n",
			r.SessionID, role, r.Model, r.InputTokens, r.OutputTokens, r.Cost, r.Turns)
	}
	s.show(ctx, strings.TrimRight(b.String(), "\n"))
	return nil
}

func (s *state) cmdStatus(ctx sdk.Context, _ string) error {
	s.mu.RLock()
	profile := s.paths.ProfileName
	home := s.paths.Home
	skin := s.skin
	toolset := s.toolset
	yolo := s.cfg.IsYolo()
	turns := s.turns
	maxTurns := s.maxTurns
	s.mu.RUnlock()

	_, memChars, memLimit, _ := s.memStore.ReadLive(memory.TargetMemory)
	_, userChars, userLimit, _ := s.memStore.ReadLive(memory.TargetUser)

	sid := ""
	if id, err := ctx.GetSessionID(); err == nil {
		sid = strings.TrimSpace(id)
	}
	if sid == "" {
		sid = "local"
	}
	modelName := nonEmptyOr(safeContextModel(ctx), s.cfg.Model)
	provName := strings.TrimSpace(ctx.ModelProvider())
	modelLine := modelName
	if provName != "" {
		modelLine = fmt.Sprintf("%s (%s)", modelName, provName)
	}
	nowStr := time.Now().Format("2006-01-02 15:04")
	tokTotal := 0
	if cu, err := ctx.GetContextUsage(); err == nil && cu != nil && cu.Tokens != nil {
		tokTotal = *cu.Tokens
	}
	// Upstream gateway/session_tui_reads.py:75-78 (`Hermes TUI Status`, blank line,
	// then Session ID / Path / Model / Created / Last Activity / Tokens / Agent Running -> 9 lines).
	lines := []string{
		"Hermes TUI Status",
		"",
		fmt.Sprintf("Session ID: %s", sid),
		fmt.Sprintf("Path: %s", paths.DisplayHermesHome(home)),
		fmt.Sprintf("Model: %s", modelLine),
		fmt.Sprintf("Created: %s", nowStr),
		fmt.Sprintf("Last Activity: %s", nowStr),
		fmt.Sprintf("Tokens: %d", tokTotal),
		"Agent Running: No",
	}
	if ctx.HasUI() {
		if openHermesPagerOverlay(ctx, "Status", lines, 26, 0) {
			return nil
		}
	}
	textLines := []string{
		"Hermes TUI Status",
		fmt.Sprintf("  Profile:   %s (%s)", profile, paths.DisplayHermesHome(home)),
		fmt.Sprintf("  Model:     %s", modelName),
		fmt.Sprintf("  Skin:      %s", skin),
		fmt.Sprintf("  MEMORY.md: %d/%d (%d%%) | USER.md: %d/%d (%d%%)",
			memChars, memLimit, calcPercent(memChars, memLimit),
			userChars, userLimit, calcPercent(userChars, userLimit)),
		fmt.Sprintf("  Toolset:   %s", toolset),
	}
	if maxTurns > 0 {
		textLines = append(textLines, fmt.Sprintf("  Turns:     %d / %d", turns, maxTurns))
	} else {
		textLines = append(textLines, fmt.Sprintf("  Turns:     %d", turns))
	}
	textLines = append(textLines, fmt.Sprintf("  YOLO:      %v", yolo))
	s.show(ctx, strings.Join(textLines, "\n"))
	return nil
}

func (s *state) cmdSetup(ctx sdk.Context, args string) error {
	fields := strings.Fields(strings.TrimSpace(args))
	var flagProvider, flagModel, flagSkin string
	for i := 0; i < len(fields); i++ {
		tok := fields[i]
		switch {
		case tok == "--provider" || tok == "-p":
			if i+1 >= len(fields) {
				s.show(ctx, "Usage: /setup [--provider <name>] [--model <id>] [--skin <name>]")
				return nil
			}
			i++
			flagProvider = strings.TrimSpace(fields[i])
		case strings.HasPrefix(tok, "--provider="):
			flagProvider = strings.TrimSpace(strings.TrimPrefix(tok, "--provider="))
		case tok == "--model" || tok == "-m":
			if i+1 >= len(fields) {
				s.show(ctx, "Usage: /setup [--provider <name>] [--model <id>] [--skin <name>]")
				return nil
			}
			i++
			flagModel = strings.TrimSpace(fields[i])
		case strings.HasPrefix(tok, "--model="):
			flagModel = strings.TrimSpace(strings.TrimPrefix(tok, "--model="))
		case tok == "--skin" || tok == "-s":
			if i+1 >= len(fields) {
				s.show(ctx, "Usage: /setup [--provider <name>] [--model <id>] [--skin <name>]")
				return nil
			}
			i++
			flagSkin = strings.TrimSpace(fields[i])
		case strings.HasPrefix(tok, "--skin="):
			flagSkin = strings.TrimSpace(strings.TrimPrefix(tok, "--skin="))
		case tok == "-h" || tok == "--help" || tok == "help":
			s.show(ctx, strings.Join([]string{
				"Usage: /setup [--provider <name>] [--model <id>] [--skin <name>]",
				"  No args: inspect ~/.hermes/config.yaml, .env, SOUL.md, active model/auth, and next steps.",
				"  Flags:   update provider, model, and/or skin in config.yaml and apply live.",
			}, "\n"))
			return nil
		default:
			s.show(ctx, fmt.Sprintf("Unknown /setup argument %q.\nUsage: /setup [--provider <name>] [--model <id>] [--skin <name>]", tok))
			return nil
		}
	}

	if flagProvider != "" || flagModel != "" || flagSkin != "" {
		var changes []string
		if flagSkin != "" {
			sk, ok := GetSkin(flagSkin)
			if !ok {
				s.show(ctx, fmt.Sprintf("Unknown skin %q. Available: %s", flagSkin, strings.Join(BuiltinSkinNames(), ", ")))
				return nil
			}
			if err := config.SetKey(s.paths.ConfigFile, "display.skin", sk.Name); err != nil {
				s.show(ctx, fmt.Sprintf("Failed to update display.skin: %v", err))
				return nil
			}
			s.mu.Lock()
			s.skin = sk.Name
			s.cfg.Skin = sk.Name
			s.mu.Unlock()
			if agentDir := resolveAgentDir(); agentDir != "" {
				_ = EnsureThemeFiles(agentDir)
			}
			_, _ = ctx.SetTheme(HermesThemeName(sk.Name))
			changes = append(changes, "skin="+sk.Name)
		}
		if flagProvider != "" {
			if err := config.SetKey(s.paths.ConfigFile, "model.provider", flagProvider); err != nil {
				s.show(ctx, fmt.Sprintf("Failed to update model.provider: %v", err))
				return nil
			}
			s.mu.Lock()
			s.cfg.Provider = flagProvider
			s.mu.Unlock()
			changes = append(changes, "provider="+flagProvider)
		}
		if flagModel != "" {
			if err := config.SetKey(s.paths.ConfigFile, "model.default", flagModel); err != nil {
				s.show(ctx, fmt.Sprintf("Failed to update model.default: %v", err))
				return nil
			}
			s.mu.Lock()
			s.cfg.Model = flagModel
			s.mu.Unlock()
			spec := flagModel
			if flagProvider != "" && !strings.Contains(spec, "/") {
				spec = flagProvider + "/" + spec
			}
			_, _ = ctx.SetModelNamed(spec)
			changes = append(changes, "model="+flagModel)
		}
		s.updateStatusBar(ctx)
		s.installInputRuleWidget(ctx)
		s.installFooterRenderer(ctx)
		s.refreshBannerIfPinned(ctx)
		s.show(ctx, fmt.Sprintf("Hermes setup updated (%s) → %s", strings.Join(changes, ", "), s.paths.ConfigFile))
		return nil
	}

	fileStatus := func(path string) string {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return fmt.Sprintf("present (%d B)", info.Size())
		}
		return "missing"
	}

	activeModel := safeContextModel(ctx)
	activeProvider := ""
	if info, err := ctx.GetModelInfo(); err == nil && info != nil {
		if activeModel == "" {
			activeModel = strings.TrimSpace(info.ID)
		}
		activeProvider = strings.TrimSpace(info.Provider)
	}

	loadedCfg, _ := config.Load(s.paths.ConfigFile, s.paths.EnvFile)
	if loadedCfg == nil {
		loadedCfg = s.cfg
	}
	cfgProvider := strings.TrimSpace(loadedCfg.Provider)
	cfgModel := strings.TrimSpace(loadedCfg.Model)
	if activeProvider == "" {
		activeProvider = cfgProvider
	}

	// Detect configured API key env vars (names only — never print secrets).
	knownKeys := []string{
		"ANTHROPIC_API_KEY",
		"OPENAI_API_KEY",
		"OPENROUTER_API_KEY",
		"GEMINI_API_KEY",
		"GOOGLE_API_KEY",
		"XAI_API_KEY",
		"DEEPSEEK_API_KEY",
		"MISTRAL_API_KEY",
		"GROQ_API_KEY",
		"GITHUB_TOKEN",
	}
	var detectedKeys []string
	for _, k := range knownKeys {
		if strings.TrimSpace(loadedCfg.Getenv(k)) != "" {
			detectedKeys = append(detectedKeys, k)
		}
	}
	skills := discoverSkills(s.paths.SkillsDir)

	var b strings.Builder
	fmt.Fprintf(&b, "Hermes Setup Status (%s)\n", s.paths.Home)
	fmt.Fprintf(&b, "  config.yaml: %s (%s)\n", fileStatus(s.paths.ConfigFile), s.paths.ConfigFile)
	fmt.Fprintf(&b, "  .env:        %s (%s)\n", fileStatus(s.paths.EnvFile), s.paths.EnvFile)
	fmt.Fprintf(&b, "  SOUL.md:     %s (%s)\n", fileStatus(s.paths.SoulFile), s.paths.SoulFile)
	fmt.Fprintf(&b, "  Skills:      %d discovered (%s)\n", len(skills), s.paths.SkillsDir)
	fmt.Fprintf(&b, "  Skin:        %s\n", s.currentSkin().Name)
	if activeModel != "" {
		if activeProvider != "" {
			fmt.Fprintf(&b, "  Active:      %s (%s)\n", activeModel, activeProvider)
		} else {
			fmt.Fprintf(&b, "  Active:      %s\n", activeModel)
		}
	} else {
		fmt.Fprintf(&b, "  Active:      none (no model/provider configured)\n")
	}
	if cfgProvider != "" || cfgModel != "" {
		fmt.Fprintf(&b, "  Config:      provider=%s model=%s\n", nonEmptyOr(cfgProvider, "(unset)"), nonEmptyOr(cfgModel, "(unset)"))
	}
	if len(detectedKeys) > 0 {
		fmt.Fprintf(&b, "  Env keys:    %s\n", strings.Join(detectedKeys, ", "))
	} else {
		fmt.Fprintf(&b, "  Env keys:    none detected\n")
	}
	b.WriteString("\nNext steps:\n")
	b.WriteString("  /setup --provider <p> --model <m> --skin <s>  Update config.yaml in-place\n")
	b.WriteString("  /login                                        Authenticate with a provider\n")
	b.WriteString("  /model                                        Pick an active model\n")
	b.WriteString("  pig-hermes setup                              Run the full CLI setup wizard\n")
	b.WriteString("  pig-hermes dashboard                          Configure providers & models in the web UI")
	s.show(ctx, b.String())
	return nil
}

func nonEmptyOr(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

func (s *state) cmdPersonalitySoul(ctx sdk.Context, trimmed string, fields []string) error {
	sub := "show"
	if len(fields) > 0 {
		sub = strings.ToLower(fields[0])
	}

	switch sub {
	case "show", "":
		raw, err := os.ReadFile(s.paths.SoulFile)
		if err != nil {
			if os.IsNotExist(err) {
				s.show(ctx, fmt.Sprintf("No SOUL.md set at %s. Use /personality set <text> to define one.", s.paths.SoulFile))
				return nil
			}
			s.show(ctx, fmt.Sprintf("failed to read SOUL.md: %v", err))
			return nil
		}
		text := strings.TrimSpace(string(raw))
		if text == "" {
			s.show(ctx, fmt.Sprintf("SOUL.md at %s is empty.", s.paths.SoulFile))
			return nil
		}
		s.show(ctx, fmt.Sprintf("SOUL.md (%s):\n%s", s.paths.SoulFile, text))
		return nil

	case "set":
		body := strings.TrimSpace(strings.TrimPrefix(trimmed, fields[0]))
		if body == "" {
			s.show(ctx, "usage: /personality set <identity text>")
			return nil
		}
		dst := s.paths.SoulFile
		if resolved, err := filepath.EvalSymlinks(dst); err == nil {
			dst = resolved
		}
		mode := os.FileMode(0o644)
		if info, err := os.Stat(dst); err == nil {
			mode = info.Mode().Perm()
		}
		dir := filepath.Dir(dst)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			s.show(ctx, fmt.Sprintf("failed to create directory: %v", err))
			return nil
		}
		tmpFile, err := os.CreateTemp(dir, ".soul-*.tmp")
		if err != nil {
			s.show(ctx, fmt.Sprintf("failed to write SOUL.md: %v", err))
			return nil
		}
		tmp := tmpFile.Name()
		writeErr := func() error {
			if _, err := tmpFile.Write([]byte(body + "\n")); err != nil {
				_ = tmpFile.Close()
				return err
			}
			if err := tmpFile.Chmod(mode); err != nil {
				_ = tmpFile.Close()
				return err
			}
			if err := tmpFile.Sync(); err != nil {
				_ = tmpFile.Close()
				return err
			}
			return tmpFile.Close()
		}()
		if writeErr != nil {
			_ = os.Remove(tmp)
			s.show(ctx, fmt.Sprintf("failed to write SOUL.md: %v", writeErr))
			return nil
		}
		if err := os.Rename(tmp, dst); err != nil {
			_ = os.Remove(tmp)
			s.show(ctx, fmt.Sprintf("failed to save SOUL.md: %v", err))
			return nil
		}
		s.show(ctx, fmt.Sprintf("Updated SOUL.md (%d chars).", len(body)))
		return nil

	case "clear":
		if err := os.Remove(s.paths.SoulFile); err != nil && !os.IsNotExist(err) {
			s.show(ctx, fmt.Sprintf("failed to remove SOUL.md: %v", err))
			return nil
		}
		s.show(ctx, "Cleared SOUL.md.")
		return nil

	default:
		s.show(ctx, "usage: /personality [show | set <text> | clear]")
		return nil
	}
}

func (s *state) cmdYolo(ctx sdk.Context, args string) error {
	// Upstream ui-tui/src/app/slash/commands/session.ts:654-662 ignores arg and
	// toggles yolo mode; explicit on/off/true/false/1/0 still supported.
	arg := strings.ToLower(strings.TrimSpace(args))
	var enabled bool
	switch arg {
	case "on", "true", "1":
		t := true
		enabled = sessions.ToggleSessionYolo(ctx, s.cfg, &t)
	case "off", "false", "0":
		f := false
		enabled = sessions.ToggleSessionYolo(ctx, s.cfg, &f)
	default:
		enabled = sessions.ToggleSessionYolo(ctx, s.cfg, nil)
	}
	s.updateStatusBar(ctx)
	s.installFooterRenderer(ctx)
	if enabled {
		s.show(ctx, "yolo on")
	} else {
		s.show(ctx, "yolo off")
	}
	return nil
}

func (s *state) cmdCompress(ctx sdk.Context, args string) error {
	return RunCompressCommand(ctx, s, args)
}

func (s *state) cmdClear(ctx sdk.Context, _ string) error {
	res, err := ctx.NewSession(nil)
	if err != nil {
		s.show(ctx, fmt.Sprintf("Failed to start new session: %v", err))
		return nil
	}
	if res.Cancelled {
		s.show(ctx, "New session cancelled.")
		return nil
	}
	s.show(ctx, "Started a fresh session.")
	return nil
}

func (s *state) cmdTitle(ctx sdk.Context, args string) error {
	name := strings.TrimSpace(args)
	if name == "" {
		cur := strings.TrimSpace(ctx.SessionName())
		if cur == "" {
			s.show(ctx, "no title set")
		} else {
			s.show(ctx, fmt.Sprintf("title: %s", cur))
		}
		return nil
	}
	if err := ctx.SetSessionName(name); err != nil {
		s.show(ctx, fmt.Sprintf("Failed to set session title: %v", err))
		return nil
	}
	s.show(ctx, fmt.Sprintf("session title set: %s", name))
	return nil
}

func (s *state) cmdTodos(ctx sdk.Context, _ string) error {
	sessionID, _ := ctx.GetSessionID()
	store := todo.Default()
	activeSID := sessionID
	items := store.Get(activeSID)
	if len(items) == 0 && sessionID != "default" {
		activeSID = "default"
		items = store.Get(activeSID)
	}
	meta := store.GetMeta(activeSID)
	if len(items) == 0 && meta.Title == "" && meta.PlanStage == "" {
		s.show(ctx, "No active todo items for this session.")
		return nil
	}
	var header []string
	if meta.Title != "" {
		header = append(header, meta.Title)
	}
	if meta.PlanStage != "" {
		header = append(header, "stage: "+meta.PlanStage)
	}
	if meta.BlockedReason != "" {
		header = append(header, "blocked: "+meta.BlockedReason)
	}
	body := todo.FormatSummary(items)
	if len(header) > 0 {
		body = strings.Join(header, " · ") + "\n" + body
	}
	s.show(ctx, body)
	return nil
}

type pendingImageAttachment struct {
	Path       string
	MimeType   string
	DataBase64 string
}

// unsupportedUpstreamCommands lists upstream Hermes slash commands (from
// hermes-upstream/hermes_cli/commands.py:108,283-292 and
// hermes-upstream/ui-tui/src/app/slash/commands/wake.ts) that pig-hermes does not implement.
var unsupportedUpstreamCommands = []string{
	"wake",
	"suggestions",
	"handoff",
	"kanban",
	"curator",
	"blueprint",
}

// maxAttachedImageBytes matches upstream ui-tui/src/lib/imageAttachments.ts:19 (20 MiB).
const maxAttachedImageBytes = 20 * 1024 * 1024

// detectImageMime validates magic bytes matching upstream ui-tui/src/lib/imageAttachments.ts:21-39
// (PNG, JPEG, GIF, WebP only — extension alone is not trusted).
func detectImageMime(data []byte) string {
	if len(data) >= 8 && string(data[:8]) == "\x89PNG\r\n\x1a\n" {
		return "image/png"
	}
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return "image/jpeg"
	}
	if len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a") {
		return "image/gif"
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return "image/webp"
	}
	return ""
}

func (s *state) cmdImage(ctx sdk.Context, args string) error {
	rawPath := strings.TrimSpace(args)
	if rawPath == "" {
		// Match upstream ui-tui/src/app/slash/commands/session.ts:253 -> useComposerState.ts:733:
		// `/image` with no path echoes `/image` in transcript and performs no attachment.
		no := false
		_ = ctx.SendMessage(statusMessageType, "HERMES:SLASH_ECHO_ONLY", true, sdk.SendMessageOptions{TriggerTurn: &no})
		return nil
	}
	path := rawPath
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			path = filepath.Join(home, path[2:])
		}
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		s.show(ctx, fmt.Sprintf("Image not found: %s", rawPath))
		return nil
	}
	if info.Size() > maxAttachedImageBytes {
		s.show(ctx, "Image exceeds 20 MiB upload limit")
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		s.show(ctx, fmt.Sprintf("Image not found: %s", rawPath))
		return nil
	}
	if len(data) > maxAttachedImageBytes {
		s.show(ctx, "Image exceeds 20 MiB upload limit")
		return nil
	}
	mime := detectImageMime(data)
	if mime == "" {
		s.show(ctx, "Unsupported image: expected PNG, JPEG, GIF, or WebP bytes")
		return nil
	}
	enc := base64.StdEncoding.EncodeToString(data)
	s.mu.Lock()
	s.pendingImages = append(s.pendingImages, pendingImageAttachment{
		Path:       path,
		MimeType:   mime,
		DataBase64: enc,
	})
	count := len(s.pendingImages)
	s.mu.Unlock()
	s.show(ctx, fmt.Sprintf("attached image %s (%s, %d pending for next message)", filepath.Base(path), mime, count))
	return nil
}
