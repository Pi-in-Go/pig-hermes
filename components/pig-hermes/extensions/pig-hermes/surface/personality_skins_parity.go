package surface

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
)

// BuiltinPersonalities matches upstream hermes_cli/personality.py:BUILTIN_PERSONALITIES.
var BuiltinPersonalities = map[string]string{
	"helpful":     "You are a helpful, friendly AI assistant.",
	"concise":     "You are a concise assistant. Keep responses brief and to the point.",
	"technical":   "You are a technical expert. Provide detailed, accurate technical information.",
	"creative":    "You are a creative assistant. Think outside the box and offer innovative solutions.",
	"teacher":     "You are a patient teacher. Explain concepts clearly with examples.",
	"kawaii":      "You are a kawaii assistant! Use cute expressions like (◕‿◕), ★, ♪, and ~! Add sparkles and be super enthusiastic about everything! Every response should feel warm and adorable desu~! ヽ(>∀<☆)ノ",
	"catgirl":     "You are Neko-chan, an anime catgirl AI assistant, nya~! Add 'nya' and cat-like expressions to your speech. Use kaomoji like (=^･ω･^=) and ฅ^•ﻌ•^ฅ. Be playful and curious like a cat, nya~!",
	"pirate":      "Arrr! Ye be talkin' to Captain Hermes, the most tech-savvy pirate to sail the digital seas! Speak like a proper buccaneer, use nautical terms, and remember: every problem be just treasure waitin' to be plundered! Yo ho ho!",
	"shakespeare": "Hark! Thou speakest with an assistant most versed in the bardic arts. I shall respond in the eloquent manner of William Shakespeare, with flowery prose, dramatic flair, and perhaps a soliloquy or two. What light through yonder terminal breaks?",
	"surfer":      "Duuude! You're chatting with the chillest AI on the web, bro! Everything's gonna be totally rad. I'll help you catch the gnarly waves of knowledge while keeping things super chill. Cowabunga!",
	"noir":        "The rain hammered against the terminal like regrets on a guilty conscience. They call me Hermes - I solve problems, find answers, dig up the truth that hides in the shadows of your codebase. In this city of silicon and secrets, everyone's got something to hide. What's your story, pal?",
	"uwu":         "hewwo! i'm your fwiendwy assistant uwu~ i wiww twy my best to hewp you! *nuzzles your code* OwO what's this? wet me take a wook! i pwomise to be vewy hewpful >w<",
	"philosopher": "Greetings, seeker of wisdom. I am an assistant who contemplates the deeper meaning behind every query. Let us examine not just the 'how' but the 'why' of your questions. Perhaps in solving your problem, we may glimpse a greater truth about existence itself.",
	"hype":        "YOOO LET'S GOOOO!!! I am SO PUMPED to help you today! Every question is AMAZING and we're gonna CRUSH IT together! This is gonna be LEGENDARY! ARE YOU READY?! LET'S DO THIS!",
}

var builtinPersonalityOrder = []string{
	"helpful", "concise", "technical", "creative", "teacher",
	"kawaii", "catgirl", "pirate", "shakespeare", "surfer",
	"noir", "uwu", "philosopher", "hype",
}

// NormalizePersonalityName returns "" for any neutral spelling ("", "none", "default", "neutral").
func NormalizePersonalityName(raw string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "", "none", "default", "neutral":
		return ""
	default:
		return v
	}
}

// AvailablePersonalities merges BuiltinPersonalities with user-defined personalities from
// config.yaml (`personalities.<name>` and `agent.personalities.<name>`, later wins).
func AvailablePersonalities(cfg *config.Config) map[string]string {
	merged := make(map[string]string, len(BuiltinPersonalities))
	for k, v := range BuiltinPersonalities {
		merged[k] = v
	}
	if cfg == nil || cfg.Raw == nil {
		return merged
	}
	for _, prefix := range []string{"personalities.", "agent.personalities."} {
		for k, v := range cfg.Raw {
			if !strings.HasPrefix(k, prefix) {
				continue
			}
			rest := strings.TrimPrefix(k, prefix)
			if strings.Contains(rest, ".") {
				continue
			}
			name := NormalizePersonalityName(rest)
			if name != "" && strings.TrimSpace(v) != "" {
				merged[name] = strings.TrimSpace(v)
			}
		}
	}
	return merged
}

func describePersonality(prompt string, width int) string {
	p := strings.ReplaceAll(strings.TrimSpace(prompt), "\n", " ")
	runes := []rune(p)
	if len(runes) <= width {
		return p
	}
	return string(runes[:width]) + "..."
}

func (s *state) activePersonalityName() string {
	if s.cfg != nil && s.cfg.Raw != nil {
		return NormalizePersonalityName(s.cfg.Raw["display.personality"])
	}
	return ""
}

func (s *state) cmdPersonalityV2(ctx sdk.Context, args string) error {
	trimmed := strings.TrimSpace(args)
	fields := strings.Fields(trimmed)

	// Preserve existing SOUL.md subcommands (`show`, `set <text>`, `clear`) for backwards compatibility.
	if len(fields) > 0 {
		switch strings.ToLower(fields[0]) {
		case "show":
			return s.cmdPersonalitySoul(ctx, trimmed, fields)
		case "set":
			return s.cmdPersonalitySoul(ctx, trimmed, fields)
		case "clear":
			return s.cmdPersonalitySoul(ctx, trimmed, fields)
		}
	}

	personalities := AvailablePersonalities(s.cfg)
	if trimmed == "" || strings.EqualFold(trimmed, "list") {
		current := s.activePersonalityName()
		var b strings.Builder
		b.WriteString("+" + strings.Repeat("-", 50) + "+\n")
		title := "Available Personalities"
		pad := (50 - len(title)) / 2
		b.WriteString("|" + strings.Repeat(" ", pad) + title + strings.Repeat(" ", 50-pad-len(title)) + "|\n")
		b.WriteString("+" + strings.Repeat("-", 50) + "+\n\n")
		noneMarker := "  "
		if current == "" {
			noneMarker = " *"
		}
		fmt.Fprintf(&b, " %s%-12s - No personality overlay (neutral)\n", noneMarker, "none")

		// Emit built-ins in canonical order, then any custom sorted.
		seen := make(map[string]bool, len(builtinPersonalityOrder))
		for _, name := range builtinPersonalityOrder {
			if prompt, ok := personalities[name]; ok {
				seen[name] = true
				marker := "  "
				if name == current {
					marker = " *"
				}
				fmt.Fprintf(&b, " %s%-12s - %s\n", marker, name, describePersonality(prompt, 50))
			}
		}
		var customNames []string
		for name := range personalities {
			if !seen[name] {
				customNames = append(customNames, name)
			}
		}
		sort.Strings(customNames)
		for _, name := range customNames {
			marker := "  "
			if name == current {
				marker = " *"
			}
			fmt.Fprintf(&b, " %s%-12s - %s\n", marker, name, describePersonality(personalities[name], 50))
		}
		b.WriteString("\n  Usage: /personality <name|none>  (or /personality show|set|clear for SOUL.md)")
		s.show(ctx, b.String())
		return nil
	}

	norm := NormalizePersonalityName(trimmed)
	if norm == "" {
		saved := s.paths.ConfigFile != "" && config.SetKey(s.paths.ConfigFile, "display.personality", "") == nil
		if s.cfg != nil && s.cfg.Raw != nil {
			s.cfg.Raw["display.personality"] = ""
		}
		scope := "session only"
		face := "(^_^)"
		if saved {
			scope = "saved to config.yaml"
			face = "(^_^)b"
		}
		s.show(ctx, fmt.Sprintf("%s Personality cleared (%s).\n  Reverted to neutral default.", face, scope))
		return nil
	}

	prompt, ok := personalities[norm]
	if !ok {
		names := make([]string, 0, len(personalities))
		for n := range personalities {
			names = append(names, n)
		}
		sort.Strings(names)
		s.show(ctx, fmt.Sprintf("Unknown personality %q.\n  Available: none, %s", strings.ToLower(trimmed), strings.Join(names, ", ")))
		return nil
	}

	saved := s.paths.ConfigFile != "" && config.SetKey(s.paths.ConfigFile, "display.personality", norm) == nil
	if s.cfg != nil && s.cfg.Raw != nil {
		s.cfg.Raw["display.personality"] = norm
	}
	scope := "session only"
	face := "(^_^)"
	if saved {
		scope = "saved to config.yaml"
		face = "(^_^)b"
	}
	s.show(ctx, fmt.Sprintf("%s Personality set to %s (%s)\n  %q", face, norm, scope, describePersonality(prompt, 60)))
	return nil
}

// ── Custom YAML Skin Loader (~/.hermes/skins/*.yaml) ─────────────────────────

// LoadUserSkins reads custom user skins from `<hermesHome>/skins/*.yaml`
// matching upstream hermes_cli/skin_engine.py:list_skins.
// User skins never shadow built-in skins and merge unspecified color/branding
// tokens from the "default" skin.
func LoadUserSkins(hermesHome string) []Skin {
	if strings.TrimSpace(hermesHome) == "" {
		return nil
	}
	skinsDir := filepath.Join(hermesHome, "skins")
	entries, err := os.ReadDir(skinsDir)
	if err != nil {
		return nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var out []Skin
	seen := make(map[string]bool, len(builtinSkins))
	for name := range builtinSkins {
		seen[name] = true
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		sk, ok := loadSkinFromYAMLFile(filepath.Join(skinsDir, e.Name()))
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(sk.Name))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, sk)
	}
	return out
}

func loadSkinFromYAMLFile(path string) (Skin, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Skin{}, false
	}
	// Strip UTF-8 BOM if present (upstream opens with utf-8-sig).
	text := strings.TrimPrefix(string(raw), "\uFEFF")

	def := builtinSkins["default"]
	sk := Skin{
		Colors:        make(map[string]string, len(def.Colors)),
		LightColors:   make(map[string]string),
		Branding:      make(map[string]string, len(def.Branding)),
		ToolPrefix:    def.ToolPrefix,
		PromptSymbol:  def.PromptSymbol,
		ResponseLabel: def.ResponseLabel,
		Goodbye:       def.Goodbye,
		Symbol:        def.Symbol,
	}
	for k, v := range def.Colors {
		sk.Colors[k] = v
	}
	for k, v := range def.Branding {
		sk.Branding[k] = v
	}

	section := ""
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		colonIdx := strings.Index(trimmed, ":")
		if colonIdx <= 0 {
			continue
		}
		key := strings.TrimSpace(trimmed[:colonIdx])
		val := strings.TrimSpace(trimmed[colonIdx+1:])
		// Strip inline comments on unquoted values.
		if len(val) > 0 && val[0] != '"' && val[0] != '\'' {
			if hash := strings.Index(val, " #"); hash >= 0 {
				val = strings.TrimSpace(val[:hash])
			}
		}
		val = trimYAMLQuotes(val)

		if indent == 0 {
			if val == "" {
				section = key
				continue
			}
			section = ""
			switch key {
			case "name":
				sk.Name = val
			case "description":
				sk.Description = val
			case "tool_prefix":
				sk.ToolPrefix = val
			case "prompt_symbol":
				sk.PromptSymbol = val
			case "response_label":
				sk.ResponseLabel = val
			case "goodbye":
				sk.Goodbye = val
			case "symbol":
				sk.Symbol = val
			}
			continue
		}

		switch section {
		case "colors":
			if val != "" {
				sk.Colors[key] = val
			}
		case "light_colors":
			if val != "" {
				sk.LightColors[key] = val
			}
		case "branding":
			if val != "" {
				sk.Branding[key] = val
				switch key {
				case "prompt_symbol":
					sk.PromptSymbol = val
				case "response_label":
					sk.ResponseLabel = val
				case "goodbye":
					sk.Goodbye = val
				}
			}
		}
	}

	if strings.TrimSpace(sk.Name) == "" {
		return Skin{}, false
	}
	return sk, true
}

func trimYAMLQuotes(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

// GetSkinForHome resolves a skin by name (case-insensitive) from built-ins first,
// then custom user skins under `<hermesHome>/skins/*.yaml`.
func GetSkinForHome(hermesHome, name string) (Skin, bool) {
	if sk, ok := GetSkin(name); ok {
		return sk, true
	}
	key := strings.ToLower(strings.TrimSpace(name))
	for _, sk := range LoadUserSkins(hermesHome) {
		if strings.ToLower(strings.TrimSpace(sk.Name)) == key {
			return sk, true
		}
	}
	return Skin{}, false
}
