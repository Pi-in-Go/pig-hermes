package surface

import (
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

// hermesSlashOrder matches upstream Hermes Agent's COMMAND_REGISTRY order
// hermesSlashOrder matches upstream Hermes Agent's bare `/` completion order
// (`tui_gateway/command_discovery.py:_rank_slash_completions`):
//  1. `GATEWAY_KNOWN_COMMANDS` (`not cli_only`) in `COMMAND_REGISTRY` order first
//     (`/new`, `/reset`, `/save`, `/retry`, `/undo`, `/title`, `/compress`, `/compact`, ...)
//  2. `cli_only` commands (`/clear`, `/sessions`, `/skin`, `/indicator`, `/tools`, ...) after.
//
// hermesUpstreamBrowseOrder matches upstream Hermes Agent's bare `/` completion
// order (`tui_gateway/command_discovery.py:_rank_slash_completions`):
//  1. `GATEWAY_KNOWN_COMMANDS` (`not cli_only`) in `COMMAND_REGISTRY` order
//  2. `cli_only` commands up to `/focus` (the 30-item cap on non-gateway commands
//     in upstream `_rank_slash_completions`).
//
// Commands outside this upstream browse set (PiG built-ins, pig-hermes extras,
// and plugin/skill commands) remain runnable and searchable when typing `/<query>`,
// matching upstream's `browsing=text == "/"` rule.
var hermesSlashOrder = []string{
	// GATEWAY_KNOWN_COMMANDS (not cli_only) in COMMAND_REGISTRY order:
	"new",
	"reset",
	"save",
	"retry",
	"undo",
	"title",
	"branch",
	"fork",
	"compress",
	"compact",
	"rollback",
	"stop",
	"bg",
	"btw",
	"agents",
	"tasks",
	"queue",
	"q",
	"steer",
	"s",
	"goal",
	"heartbeat",
	"hb",
	"refine",
	"review",
	"loop",
	"proactive",
	"plan",
	"moa",
	"subgoal",
	"status",
	"egress",
	"context",
	"ctx",
	"resume",
	"sessions",
	"model",
	"codex-runtime",
	"codex_runtime",
	"personality",
	"verbose",
	"footer",
	"yolo",
	"approvals",
	"reasoning",
	"fast",
	"voice",
	"busy",
	"autoprune",
	"whoami",
	"profile",
	"diff",
	"help",
	"usage",
	"login",
	"topup",
	"insights",
	"update",
	"version",
	"v",
	"debug",
	"skills",
	"memory",
	"bundles",
	"learn",
	"init",
	"suggestions",
	"suggest",
	"blueprint",
	"bp",
	"curator",
	"kanban",
	"reload-mcp",
	"reload_mcp",
	"reload-skills",
	"reload_skills",
	// Upstream cli_only commands through /focus:
	"clear",
	"redraw",
	"history",
	"prompt",
	"compose",
	"rewind",
	"handoff",
	"worktree",
	"snapshot",
	"snap",
	"journey",
	"learning",
	"memory-graph",
	"export",
	"import",
	"config",
	"statusbar",
	"sb",
	"battery",
	"timestamps",
	"ts",
	"focus",
}
var hermesSlashRank = func() map[string]int {
	m := make(map[string]int, len(hermesSlashOrder))
	for i, name := range hermesSlashOrder {
		m[name] = i
	}
	return m
}()

// hermesSlashDescriptions reproduces upstream hermes_cli/commands.py
// _build_description (description + "(usage: /name args_hint)" or
// "(alias for /canonical)") for every command present in pig-hermes.
var hermesSlashDescriptions = map[string]string{
	"new":           "Start a new session (fresh session ID + history) (usage: /new [name])",
	"reset":         "Start a new session (fresh session ID + history) (alias for /new)",
	"clear":         "Clear screen and start a new session",
	"save":          "Export the current conversation (bare /save shows usage) (usage: /save <json|md|html> [filename] [redact])",
	"retry":         "Retry the last message (resend to agent)",
	"undo":          "Back up N user turns and re-prompt (default 1) (usage: /undo [N])",
	"rewind":        "Rewind to an earlier prompt to edit & resend it, or fork from there (Esc Esc) (usage: /rewind [N | fork N])",
	"title":         "Set a title for the current session (usage: /title [name])",
	"branch":        "Branch the current session (new thread on Discord/Telegram/Slack/Matrix; --here stays here) (usage: /branch [--here] [name])",
	"fork":          "Branch the current session (new thread on Discord/Telegram/Slack/Matrix; --here stays here) (alias for /branch)",
	"compress":      "Compress conversation context (add 'here [N]' to keep recent N turns; --preview shows what would happen) (usage: /compress [here [N] | focus topic | --preview|--dry-run])",
	"compact":       "Compress conversation context (add 'here [N]' to keep recent N turns; --preview shows what would happen) (alias for /compress)",
	"rollback":      "List or restore filesystem checkpoints (restores keep your hand-edits; --all overrides) (usage: /rollback [number] [--all])",
	"btw":           "Ask a side question about the current conversation without interrupting it (usage: /btw <question>)",
	"agents":        "Show active agents and running tasks",
	"tasks":         "Show active agents and running tasks (alias for /agents)",
	"queue":         "Queue a prompt for the next turn, or list/edit/rm/move/clear queued prompts (usage: /queue [<prompt>|list|edit N <prompt>|rm N|move A B|clear])",
	"q":             "Queue a prompt for the next turn, or list/edit/rm/move/clear queued prompts (alias for /queue)",
	"steer":         "Inject a message after the next tool call without interrupting (usage: /steer <prompt>)",
	"s":             "Inject a message after the next tool call without interrupting (alias for /steer)",
	"heartbeat":     "Set a recurring prompt that re-enters this session when idle (usage: /heartbeat [every <interval> <prompt> | status | pause | resume | clear])",
	"hb":            "Set a recurring prompt that re-enters this session when idle (alias for /heartbeat)",
	"loop":          "Re-run a prompt on a recurring interval in this session (usage: /loop [interval] <prompt> [--times N] [--until <condition>] | status | pause | resume | stop)",
	"proactive":     "Re-run a prompt on a recurring interval in this session (alias for /loop)",
	"status":        "Show session, model, token, and context info",
	"context":       "Show detailed context window view with usage gauge, category breakdown, compression stats, and throughput (usage: /context [all])",
	"ctx":           "Show detailed context window view with usage gauge, category breakdown, compression stats, and throughput (alias for /context)",
	"profile":       "Show active profile name and home directory",
	"resume":        "Resume a previously-named session (usage: /resume [name])",
	"sessions":      "Browse and resume previous sessions",
	"model":         "Switch model (session-scoped; --global to persist) (usage: /model [model|reset] [--provider name] [--reasoning level] [--global|--session] [--refresh])",
	"personality":   "Set a predefined personality (usage: /personality [name])",
	"statusbar":     "Toggle the context/model status bar",
	"sb":            "Toggle the context/model status bar (alias for /statusbar)",
	"diff":          "Show git changes in the working directory (usage: /diff [staged|all|session] [--stat] [path...])",
	"reasoning":     "Manage reasoning effort and display (usage: /reasoning [level|show|hide|full|clamp] [--global])",
	"fast":          "Fast mode — OpenAI Priority Processing / Anthropic Fast Mode (normal/fast/auto/cold/ultrafast) (usage: /fast [normal|fast|auto|cold|ultrafast|status] [--global])",
	"voice":         "Toggle voice mode (usage: /voice [on|off|tts|status])",
	"yolo":          "Toggle YOLO mode (skip all dangerous command approvals)",
	"skin":          "Show or change the display skin/theme (usage: /skin [name])",
	"indicator":     "Pick the TUI busy-indicator style (usage: /indicator [kaomoji|emoji|unicode|ascii])",
	"banner":        "Display or pin the Hermes summary banner (usage: /banner [pin|off])",
	"tools":         "Manage tools: /tools [list|disable|enable] [name...] (usage: /tools [list|disable|enable] [name...])",
	"toolsets":      "List available toolsets",
	"skills":        "Search, install, inspect, or manage skills",
	"memory":        "Review pending memory writes / toggle the approval gate (usage: /memory [pending|approve|reject|approval] [id|on|off])",
	"cron":          "Manage scheduled tasks (usage: /cron [subcommand])",
	"plugins":       "List installed plugins and their status (usage: /plugins [update|auto-update [on|off]])",
	"todos":         "Display current session todo checklist",
	"setup":         "Inspect ~/.hermes setup status or set provider, model, and skin in-place (usage: /setup [--provider|--model|--skin])",
	"dropin":        "Show or toggle native Hermes discovery (usage: /dropin [status|on|off] [--project])",
	"help":          "Show available commands (/help skills lists skill commands, /help <text> filters) (usage: /help [skills|<filter>])",
	"usage":         "Show token usage and rate limits; `reset` redeems a banked Codex limit reset (usage: /usage [reset [--force]])",
	"login":         "Sign in with a provider account",
	"copy":          "Copy the last assistant response to clipboard (usage: /copy [number])",
	"quit":          "Exit the CLI (use --delete to also remove session history) (usage: /quit [--delete])",
	"goal":          "Set a standing goal Hermes works on across turns until achieved (usage: /goal [text | -- <text> | draft <text> | show | gate add <cmd> | pause | resume | continue [N] | clear | status | wait <pid> | unwait])",
	"subgoal":       "Add or manage extra criteria on the active goal (usage: /subgoal [text | remove N | clear])",
	"worktree":      "Show, list, create, or prune isolated git worktrees (usage: /worktree [new [name]|list|prune [--dry-run]])",
	"snapshot":      "Create or restore state snapshots of Hermes config/state (usage: /snapshot [create|restore <id>|prune])",
	"snap":          "Create or restore state snapshots of Hermes config/state (alias for /snapshot)",
	"bg":            "Run a prompt in a separate background session (usage: /bg <prompt>)",
	"moa":           "Run one prompt through the default Mixture of Agents preset, then restore your model (usage: /moa <prompt>)",
	"refine":        "Review this conversation now and save lessons to memory/skills (usage: /refine [focus instructions])",
	"review":        "Spawn an independent subagent to review the work just discussed (PR, code, docs) (usage: /review [review instructions])",
	"plan":          "Write a markdown implementation plan to .hermes/plans/ without executing anything (usage: /plan [task])",
	"bundles":       "List skill bundles (aliases /<name> for multiple skills)",
	"browser":       "Connect browser tools to your live Chromium-family browser via CDP (usage: /browser [connect|disconnect|status])",
	"timestamps":    "Toggle [HH:MM] timestamps on messages and /history (usage: /timestamps [on|off|status])",
	"ts":            "Toggle [HH:MM] timestamps on messages and /history (alias for /timestamps)",
	"busy":          "Control how messages behave while Hermes is working (usage: /busy [queue|steer|interrupt|status])",
	"codex-runtime": "Toggle codex app-server runtime for OpenAI/Codex models (usage: /codex-runtime [auto|codex_app_server])",
	"codex_runtime": "Toggle codex app-server runtime for OpenAI/Codex models (alias for /codex-runtime)",
	"pet":           "Toggle or adopt a petdex mascot (/pet, /pet list, /pet <slug>) (usage: /pet [toggle|list|scale <n>|<slug>])",
	"hatch":         "Generate a new petdex pet from a description (usage: /hatch [description])",
	"generate-pet":  "Generate a new petdex pet from a description (alias for /hatch)",
	"battery":       "Toggle a color-coded battery indicator in the status bar (usage: /battery [on|off|status])",
	"focus":         "Toggle focus view — show only your prompt and the final response (usage: /focus [on|off|status])",
	"footer":        "Toggle gateway runtime-metadata footer on final replies (usage: /footer [on|off|status])",
	"verbose":       "Cycle tool progress display: off -> new -> all -> verbose",
	"approvals":     "Show or set the persistent dangerous-command approval mode, or list/test per-tool rules (usage: /approvals [manual|smart|off|list|test <tool> [key=value ...]])",
	"autoprune":     "Turn automatic pruning of old sessions on or off (usage: /autoprune [on|off|later|status])",
	"whoami":        "Show your slash command access (admin / user)",
	"config":        "Show current configuration",
	"stop":          "Kill all running background processes",
	"redraw":        "Force a full UI repaint (recovers from terminal drift)",
	"history":       "Show conversation history",
	"version":       "Show Hermes Agent version",
	"v":             "Show Hermes Agent version (alias for /version)",
	"egress":        "Show Docker egress proxy status (usage: /egress [status])",
	"reload":        "Reload .env variables into the running session",
	"reload-skills": "Re-scan ~/.hermes/skills/ for newly installed or removed skills",
	"reload_skills": "Re-scan ~/.hermes/skills/ for newly installed or removed skills (alias for /reload-skills)",
	"init":          "Generate or update AGENTS.md project instructions from a repo scan (usage: /init [notes])",
	"learn":         "Learn a reusable skill from anything you describe (dirs, URLs, this chat, notes) (usage: /learn <what to learn from>)",
	"journey":       "Open the learning journey timeline (usage: /journey [list|delete <id>|edit <id>])",
	"learning":      "Open the learning journey timeline (alias for /journey)",
	"memory-graph":  "Open the learning journey timeline (alias for /journey)",
	"export":        "Export a profile (config, skills, theme) to a shareable archive (usage: /export [profile] [-o output.tar.gz])",
	"import":        "Import a shared profile archive as a new profile (usage: /import <archive.tar.gz> [--name <name>])",
}

// installSlashAutocompleteProvider wraps PiG's base autocomplete provider so
// leading `/` queries present commands in Hermes's upstream order with exact
// upstream descriptions/usage suffixes and upstream tui_gateway/slash_fuzzy.py
// scoring. Non-slash completions (`@` file mentions, command arguments) pass
// through unchanged.
func (s *state) installSlashAutocompleteProvider(ctx sdk.Context) {
	if !ctx.HasUI() {
		return
	}
	_ = ctx.AddAutocompleteProvider(func(_ sdk.Context, base *sdk.AutocompleteProvider) (*sdk.AutocompleteProvider, error) {
		return WrapHermesAutocompleteProvider(base), nil
	})
}

// WrapHermesAutocompleteProvider wraps base with Hermes slash-command ordering,
// `[t]` tag stripping, and upstream slash_fuzzy.py scoring while passing
// non-slash queries through.
func WrapHermesAutocompleteProvider(base *sdk.AutocompleteProvider) *sdk.AutocompleteProvider {
	if base == nil {
		return nil
	}
	wrapped := &sdk.AutocompleteProvider{
		TriggerCharacters:           base.TriggerCharacters,
		ShouldTriggerFileCompletion: base.ShouldTriggerFileCompletion,
		ApplyCompletion:             base.ApplyCompletion,
	}

	var (
		mu          sync.Mutex
		cachedSlash []sdk.AutocompleteItem
	)

	getAllSlash := func(ctx sdk.Context, force bool) ([]sdk.AutocompleteItem, error) {
		if base.GetSuggestions == nil {
			return nil, nil
		}
		sugg, err := base.GetSuggestions(ctx, []string{"/"}, 0, 1, force)
		if err != nil || sugg == nil {
			return nil, err
		}
		mu.Lock()
		cachedSlash = sugg.Items
		mu.Unlock()
		return sugg.Items, nil
	}

	wrapped.GetSuggestions = func(ctx sdk.Context, lines []string, cursorLine, cursorCol int, force bool) (*sdk.AutocompleteSuggestions, error) {
		if base.GetSuggestions == nil {
			return nil, nil
		}
		// Bare `@` mention directives matching upstream tui_gateway/methods_complete.py:_AT_DIRECTIVE_HINTS.
		if atPrefix, fullAt, isBareAt := parseBareAtToken(lines, cursorLine, cursorCol); isBareAt && atPrefix == "" {
			items := buildHermesAtDirectiveItems()
			return &sdk.AutocompleteSuggestions{
				Items:  items,
				Prefix: fullAt,
			}, nil
		}

		slashPrefix, fullPrefix, isSlashName := parseLeadingSlashToken(lines, cursorLine, cursorCol)
		if !isSlashName {
			return base.GetSuggestions(ctx, lines, cursorLine, cursorCol, force)
		}

		var rawItems []sdk.AutocompleteItem
		if slashPrefix == "" {
			sugg, err := base.GetSuggestions(ctx, lines, cursorLine, cursorCol, force)
			if err != nil || sugg == nil {
				return sugg, err
			}
			mu.Lock()
			cachedSlash = sugg.Items
			mu.Unlock()
			rawItems = sugg.Items
		} else {
			mu.Lock()
			rawItems = cachedSlash
			mu.Unlock()
			if len(rawItems) == 0 {
				var err error
				rawItems, err = getAllSlash(ctx, force)
				if err != nil {
					return nil, err
				}
			}
		}

		if len(rawItems) == 0 {
			return base.GetSuggestions(ctx, lines, cursorLine, cursorCol, force)
		}

		ranked := rankHermesSlashItems(rawItems, strings.ToLower(slashPrefix))
		if len(ranked) == 0 {
			return nil, nil
		}
		return &sdk.AutocompleteSuggestions{
			Items:  ranked,
			Prefix: fullPrefix,
		}, nil
	}

	return wrapped
}

// parseLeadingSlashToken reports whether the cursor is completing a leading
// `/command` name (with no whitespace after `/`).
func parseLeadingSlashToken(lines []string, cursorLine, cursorCol int) (slashPrefix, fullPrefix string, ok bool) {
	if cursorLine != 0 || len(lines) == 0 {
		return "", "", false
	}
	line := lines[0]
	if cursorCol < 0 {
		cursorCol = 0
	}
	if cursorCol > len(line) {
		cursorCol = len(line)
	}
	before := line[:cursorCol]
	if !strings.HasPrefix(before, "/") {
		return "", "", false
	}
	if strings.ContainsAny(before, " \t") {
		return "", "", false
	}
	return before[1:], before, true
}

// parseBareAtToken detects a `@` token at the cursor with no trailing query
// (bare `@`), matching upstream tui_gateway/methods_complete.py where bare `@`
// shows built-in directives (@diff, @staged, @file:, @folder:, @url:, @git:)
// and agent profiles (@default, @hermes), while `@<fileprefix>` falls through
// to file mention completion.
func parseBareAtToken(lines []string, cursorLine, cursorCol int) (atPrefix, fullToken string, ok bool) {
	if cursorLine < 0 || cursorLine >= len(lines) {
		return "", "", false
	}
	line := lines[cursorLine]
	if cursorCol < 0 {
		cursorCol = 0
	}
	if cursorCol > len(line) {
		cursorCol = len(line)
	}
	before := line[:cursorCol]
	if !strings.HasSuffix(before, "@") {
		return "", "", false
	}
	if len(before) >= 2 {
		prev := before[len(before)-2]
		if prev != ' ' && prev != '\t' {
			return "", "", false
		}
	}
	return "", "@", true
}

func buildHermesAtDirectiveItems() []sdk.AutocompleteItem {
	return []sdk.AutocompleteItem{
		{Value: "@diff", Label: "@diff", Description: "git diff"},
		{Value: "@staged", Label: "@staged", Description: "staged diff"},
		{Value: "@file:", Label: "@file:", Description: "attach file"},
		{Value: "@folder:", Label: "@folder:", Description: "attach folder"},
		{Value: "@url:", Label: "@url:", Description: "fetch url"},
		{Value: "@git:", Label: "@git:", Description: "git log"},
		{Value: "@default", Label: "@default", Description: "agent profile"},
		{Value: "@hermes", Label: "@hermes", Description: "agent profile (primary)"},
	}
}

func cleanSlashDescription(name, desc string) string {
	if override, ok := hermesSlashDescriptions[name]; ok {
		return override
	}
	d := strings.TrimSpace(desc)
	for _, tag := range []string{"[t] ", "[e] ", "[u] ", "[p] ", "[s] "} {
		d = strings.TrimPrefix(d, tag)
	}
	return strings.TrimSpace(d)
}

var slashTokenSplitRe = regexp.MustCompile(`[^a-z0-9]+`)

// tokenizeSlashSearchText ports upstream tui_gateway/slash_fuzzy.py:tokenize_search_text.
func tokenizeSlashSearchText(value string) []string {
	norm := strings.ToLower(value)
	out := []string{norm}
	for _, tok := range slashTokenSplitRe.Split(norm, -1) {
		if tok != "" {
			out = append(out, tok)
		}
	}
	return out
}

// scoreSlashFields ports upstream tui_gateway/slash_fuzzy.py:_score_fields:
// exact (+0), prefix (+1), substring (+2), or +Inf on miss.
func scoreSlashFields(fields []string, query string, offset float64) float64 {
	for _, f := range fields {
		if f == query || "/"+f == query {
			return offset + 0
		}
	}
	for _, f := range fields {
		if strings.HasPrefix(f, query) || strings.HasPrefix("/"+f, query) {
			return offset + 1
		}
	}
	for _, f := range fields {
		if strings.Contains(f, query) {
			return offset + 2
		}
	}
	return math.Inf(1)
}

// scoreHermesSlashItem ports upstream tui_gateway/slash_fuzzy.py:score_slash_completion_item.
// Tiers: full-name exact (0), token exact (0.5), name prefix (1), name substring (2),
// description exact (3), description prefix (4), description substring (5), miss (+Inf).
func scoreHermesSlashItem(name, desc, query string) float64 {
	q := strings.ToLower(strings.TrimLeft(strings.TrimSpace(query), "/"))
	if q == "" {
		return 0
	}
	normName := strings.ToLower(strings.TrimSpace(name))
	if normName == q || "/"+normName == q {
		return 0
	}
	sName := scoreSlashFields(tokenizeSlashSearchText(name), q, 0)
	if sName == 0 {
		sName = 0.5
	}
	sDesc := scoreSlashFields(tokenizeSlashSearchText(desc), q, 3)
	if sName < sDesc {
		return sName
	}
	return sDesc
}

type scoredSlashItem struct {
	item  sdk.AutocompleteItem
	score float64
	rank  int // hermesSlashRank (browsing) or hermesRegistryRank (searching)
	label string
}

// hermesRegistryOrder matches upstream hermes_cli/commands.py COMMAND_REGISTRY order
// (used by SlashCommandCompleter + fuzzy_rank_slash_items stable sort when searching).
var hermesRegistryRank = func() map[string]int {
	order := []string{
		"new", "reset", "clear", "redraw", "history", "save", "retry", "prompt", "compose",
		"undo", "rewind", "title", "handoff", "branch", "fork", "worktree", "compress", "compact",
		"rollback", "snapshot", "snap", "export", "import", "stop", "bg", "btw", "agents", "tasks",
		"journey", "learning", "memory-graph", "queue", "q", "steer", "s", "goal", "heartbeat", "hb",
		"refine", "review", "loop", "proactive", "plan", "moa", "subgoal", "status", "egress",
		"context", "ctx", "whoami", "profile", "resume", "sessions",
		"config", "model", "codex-runtime", "codex_runtime", "personality", "statusbar", "sb",
		"battery", "timestamps", "ts", "diff", "verbose", "focus", "footer", "yolo", "approvals",
		"reasoning", "fast", "skin", "indicator", "voice", "wake", "busy", "autoprune",
		"tools", "toolsets", "skills", "memory", "bundles", "pet", "hatch", "generate-pet",
		"learn", "init", "cron", "suggestions", "suggest", "blueprint", "bp", "curator", "kanban",
		"reload", "reload-mcp", "reload_mcp", "reload-skills", "reload_skills", "browser", "plugins",
		"help", "palette", "usage", "subscription", "upgrade", "login", "topup", "insights",
		"platforms", "gateway", "copy", "paste", "image", "update", "version", "v", "debug",
		"quit", "exit",
	}
	m := make(map[string]int, len(order))
	for i, name := range order {
		m[name] = i
	}
	return m
}()

func rankHermesSlashItems(raw []sdk.AutocompleteItem, query string) []sdk.AutocompleteItem {
	browsing := strings.TrimSpace(query) == ""
	seen := make(map[string]bool, len(raw))
	scored := make([]scoredSlashItem, 0, len(raw))

	for _, it := range raw {
		name := strings.TrimPrefix(strings.TrimSpace(it.Value), "/")
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true

		rank, inUpstreamBrowse := hermesSlashRank[name]
		if browsing && !inUpstreamBrowse {
			// Bare `/` browsing lists only upstream's canonical slash commands
			// (ending at /focus); pig-hermes extras, PiG built-ins, and skill/plugin
			// commands remain runnable and appear when typing `/<query>`.
			continue
		}
		if !browsing {
			if rr, ok := hermesRegistryRank[name]; ok {
				rank = rr
			} else {
				if scoreHermesSlashItem(name, "", query) >= 3 {
					continue
				}
				rank = 10000
			}
		} else if !inUpstreamBrowse {
			rank = 10000
		}

		desc := cleanSlashDescription(name, it.Description)
		score := scoreHermesSlashItem(name, desc, query)
		if math.IsInf(score, 1) {
			continue
		}

		item := it
		item.Value = name
		item.Label = name
		item.Description = desc
		scored = append(scored, scoredSlashItem{
			item:  item,
			score: score,
			rank:  rank,
			label: strings.ToLower(name),
		})
	}

	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score < scored[j].score
		}
		if scored[i].rank != scored[j].rank {
			return scored[i].rank < scored[j].rank
		}
		return scored[i].label < scored[j].label
	})

	out := make([]sdk.AutocompleteItem, len(scored))
	for i, s := range scored {
		out[i] = s.item
	}
	return out
}
