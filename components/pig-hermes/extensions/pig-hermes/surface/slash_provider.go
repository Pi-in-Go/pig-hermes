package surface

import (
	"math"
	"regexp"
	"sort"
	"strings"
	"sync"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// hermesSlashOrder matches upstream Hermes Agent's COMMAND_REGISTRY order
// hermesSlashOrder matches upstream Hermes Agent's bare `/` completion order
// (`tui_gateway/command_discovery.py:_rank_slash_completions`):
//  1. `GATEWAY_KNOWN_COMMANDS` (`not cli_only`) in `COMMAND_REGISTRY` order first
//     (`/new`, `/reset`, `/save`, `/retry`, `/undo`, `/title`, `/compress`, `/compact`, ...)
//  2. `cli_only` commands (`/clear`, `/sessions`, `/skin`, `/indicator`, `/tools`, ...) after.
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
	"btw",
	"queue",
	"q",
	"steer",
	"s",
	"heartbeat",
	"hb",
	"loop",
	"proactive",
	"status",
	"context",
	"ctx",
	"profile",
	"resume",
	"model",
	"personality",
	"diff",
	"reasoning",
	"fast",
	"yolo",
	"memory",
	"help",
	"usage",
	"login",
	// cli_only & pig-hermes commands in COMMAND_REGISTRY order:
	"clear",
	"rewind",
	"sessions",
	"statusbar",
	"sb",
	"thinking",
	"skin",
	"indicator",
	"banner",
	"tools",
	"toolsets",
	"skills",
	"cron",
	"plugins",
	"todos",
	"setup",
	"dropin",
	"copy",
	"export",
	"tree",
	"name",
	"session",
	"settings",
	"logout",
	"quit",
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
	"new":         "Start a new session (fresh session ID + history) (usage: /new [name])",
	"reset":       "Start a new session (fresh session ID + history) (alias for /new)",
	"clear":       "Clear screen and start a new session",
	"save":        "Export the current conversation (bare /save shows usage) (usage: /save <json|md|html> [filename] [redact])",
	"retry":       "Retry the last message (resend to agent)",
	"undo":        "Back up N user turns and re-prompt (default 1) (usage: /undo [N])",
	"rewind":      "Rewind to an earlier prompt to edit & resend it, or fork from there (Esc Esc) (usage: /rewind [N | fork N])",
	"title":       "Set a title for the current session (usage: /title [name])",
	"branch":      "Branch the current session (usage: /branch [--here] [name])",
	"fork":        "Branch the current session (alias for /branch)",
	"compress":    "Compress conversation context (add 'here [N]' to keep recent N turns; --preview shows what would happen) (usage: /compress [here [N] | focus topic | --preview|--dry-run])",
	"compact":     "Compress conversation context (add 'here [N]' to keep recent N turns; --preview shows what would happen) (alias for /compress)",
	"rollback":    "List or restore filesystem checkpoints (restores keep your hand-edits; --all overrides) (usage: /rollback [number] [--all])",
	"btw":         "Ask a side question about the current conversation without interrupting it (usage: /btw <question>)",
	"queue":       "Queue a prompt for the next turn, or list/edit/rm/move/clear queued prompts (usage: /queue [<prompt>|list|edit N <prompt>|rm N|move A B|clear])",
	"q":           "Queue a prompt for the next turn, or list/edit/rm/move/clear queued prompts (alias for /queue)",
	"steer":       "Inject a message after the next tool call without interrupting (usage: /steer <prompt>)",
	"s":           "Inject a message after the next tool call without interrupting (alias for /steer)",
	"heartbeat":   "Set a recurring prompt that re-enters this session when idle (usage: /heartbeat [every <interval> <prompt> | status | pause | resume | clear])",
	"hb":          "Set a recurring prompt that re-enters this session when idle (alias for /heartbeat)",
	"loop":        "Re-run a prompt on a recurring interval in this session (usage: /loop [interval] <prompt> [--times N] [--until <condition>] | status | pause | resume | stop)",
	"proactive":   "Re-run a prompt on a recurring interval in this session (alias for /loop)",
	"status":      "Show session, model, token, and context info",
	"context":     "Show detailed context window view with usage gauge, category breakdown, compression stats, and throughput (usage: /context [all])",
	"ctx":         "Show detailed context window view with usage gauge, category breakdown, compression stats, and throughput (alias for /context)",
	"profile":     "Show active profile name and home directory",
	"resume":      "Resume a previously-named session (usage: /resume [name])",
	"sessions":    "Browse and resume previous sessions",
	"model":       "Switch model (session-scoped; --global to persist) (usage: /model [model|reset] [--provider name] [--reasoning level] [--global|--session] [--refresh])",
	"personality": "Set a predefined personality (usage: /personality [name])",
	"statusbar":   "Toggle the context/model status bar",
	"sb":          "Toggle the context/model status bar (alias for /statusbar)",
	"diff":        "Show git changes in the working directory (usage: /diff [staged|all|session] [--stat] [path...])",
	"reasoning":   "Manage reasoning effort and display (usage: /reasoning [level|show|hide|full|clamp] [--global])",
	"fast":        "Fast mode — OpenAI Priority Processing / Anthropic Fast Mode (usage: /fast [normal|fast|auto|cold|ultrafast|status] [--global])",
	"yolo":        "Toggle YOLO mode (skip all dangerous command approvals)",
	"skin":        "Show or change the display skin/theme (usage: /skin [name])",
	"indicator":   "Pick the TUI busy-indicator style (usage: /indicator [kaomoji|emoji|unicode|ascii])",
	"banner":      "Display or pin the Hermes summary banner (usage: /banner [pin|off])",
	"tools":       "Manage tools: /tools [list|disable|enable] [name...] (usage: /tools [list|disable|enable] [name...])",
	"toolsets":    "List available toolsets",
	"skills":      "Search, install, inspect, or manage skills",
	"memory":      "Review pending memory writes / toggle the approval gate (usage: /memory [pending|approve|reject|approval] [id|on|off])",
	"cron":        "Manage scheduled tasks (usage: /cron [subcommand])",
	"plugins":     "List installed plugins and their status (usage: /plugins [update|auto-update [on|off]])",
	"todos":       "Display current session todo checklist",
	"setup":       "Inspect ~/.hermes setup status or set provider, model, and skin in-place (usage: /setup [--provider|--model|--skin])",
	"dropin":      "Show or toggle native Hermes discovery (usage: /dropin [status|on|off] [--project])",
	"help":        "Show available commands (/help skills lists skill commands, /help <text> filters) (usage: /help [skills|<filter>])",
	"usage":       "Show token usage and rate limits; `reset` redeems a banked Codex limit reset (usage: /usage [reset [--force]])",
	"login":       "Sign in with a provider account",
	"copy":        "Copy the last assistant response to clipboard (usage: /copy [number])",
	"quit":        "Exit the CLI (use --delete to also remove session history) (usage: /quit [--delete])",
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
// Tiers: name exact (0), name prefix (1), name substring (2),
// description exact (3), description prefix (4), description substring (5), miss (+Inf).
func scoreHermesSlashItem(name, desc, query string) float64 {
	q := strings.ToLower(strings.TrimLeft(strings.TrimSpace(query), "/"))
	if q == "" {
		return 0
	}
	sName := scoreSlashFields(tokenizeSlashSearchText(name), q, 0)
	sDesc := scoreSlashFields(tokenizeSlashSearchText(desc), q, 3)
	if sName < sDesc {
		return sName
	}
	return sDesc
}

type scoredSlashItem struct {
	item  sdk.AutocompleteItem
	score float64
	rank  int // hermesSlashRank or 10000
	label string
}

func rankHermesSlashItems(raw []sdk.AutocompleteItem, query string) []sdk.AutocompleteItem {
	seen := make(map[string]bool, len(raw))
	scored := make([]scoredSlashItem, 0, len(raw))

	for _, it := range raw {
		name := strings.TrimPrefix(strings.TrimSpace(it.Value), "/")
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true

		desc := cleanSlashDescription(name, it.Description)
		score := scoreHermesSlashItem(name, desc, query)
		if math.IsInf(score, 1) {
			continue
		}

		rank := 10000
		if r, ok := hermesSlashRank[name]; ok {
			rank = r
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
