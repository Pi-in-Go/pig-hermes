package frontend

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
)

// ChromeState is the structured payload emitted by surface extension's
// `hermes_chrome_state` widget (`__HERMES_CHROME_STATE__:` + JSON).
type ChromeState struct {
	StatusbarHidden     bool     `json:"statusbar_hidden"`
	StatusbarPosition   string   `json:"statusbar_position"` // "top" | "bottom" | "off"
	ShowTimestamps      bool     `json:"show_timestamps"`
	FocusMode           bool     `json:"focus_mode"`
	BatteryEnabled      bool     `json:"battery_enabled"`
	BatteryPct          int      `json:"battery_pct"`
	BatteryCharging     bool     `json:"battery_charging"`
	BusyMode            string   `json:"busy_mode"`
	VoiceLabel          string   `json:"voice_label"`
	Profile             string   `json:"profile"`
	Yolo                bool     `json:"yolo"`
	Worktree            string   `json:"worktree"`
	Goal                string   `json:"goal"`
	PetSlug             string   `json:"pet_slug"`
	IndicatorStyle      string   `json:"indicator_style"` // "kaomoji" | "emoji" | "ascii" | "unicode"
	ReasoningEffort     string   `json:"reasoning_effort"`
	ReasoningEffortWire string   `json:"reasoning_effort_wire"`
	Fast                bool     `json:"fast"`
	Compressions        int      `json:"compressions"`
	ActiveSubagents     int      `json:"active_subagents"`
	BgTasks             int      `json:"bg_tasks"`
	SessionTitle        string   `json:"session_title"`
	SessionID           string   `json:"session_id"`
	LiveSessionCount    int      `json:"live_session_count"`
	StatusBarFields     []string `json:"status_bar_fields"`
}

// WelcomeToolEntry describes a single tool in `hermes_welcome_data`.
type WelcomeToolEntry struct {
	Name    string `json:"name"`
	Toolset string `json:"toolset"`
	Enabled bool   `json:"enabled"`
}

// WelcomeToolsetEntry describes a toolset row in `hermes_welcome_data`.
type WelcomeToolsetEntry struct {
	Name  string   `json:"name"`
	Count int      `json:"count"`
	Tools []string `json:"tools"`
}

// WelcomeSkillEntry describes a skill entry in `hermes_welcome_data`.
type WelcomeSkillEntry struct {
	Name     string `json:"name"`
	Category string `json:"category"`
}

// WelcomeMCPEntry describes an MCP server row in `hermes_welcome_data`.
type WelcomeMCPEntry struct {
	Name      string `json:"name"`
	Transport string `json:"transport"`
	Connected bool   `json:"connected"`
	Disabled  bool   `json:"disabled"`
	Tools     int    `json:"tools"`
	Status    string `json:"status"`
}

// WelcomeData is the structured payload emitted by surface extension's
// `hermes_welcome_data` widget (`__HERMES_WELCOME_DATA__:` + JSON).
type WelcomeData struct {
	Tools             []WelcomeToolEntry    `json:"tools"`
	Toolsets          []WelcomeToolsetEntry `json:"toolsets"`
	Skills            []WelcomeSkillEntry   `json:"skills"`
	SkillsCount       int                   `json:"skills_count"`
	ToolsCount        int                   `json:"tools_count"`
	MCPServers        []WelcomeMCPEntry     `json:"mcp_servers"`
	Version           string                `json:"version"`
	ReleaseDate       string                `json:"release_date"`
	SessionID         string                `json:"session_id"`
	Profile           string                `json:"profile"`
	Skin              string                `json:"skin"`
	Cwd               string                `json:"cwd"`
	SystemPromptChars int                   `json:"system_prompt_chars"`
}

func fmtCommaInt(n int) string {
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
	}
	for i := rem; i < len(s); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

// Upstream caduceus braille art (ui-tui/src/banner.ts:55-71) and gradient.
var caduceusBrailleArt = []string{
	"⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⢀⣀⡀⠀⣀⣀⠀⢀⣀⡀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀",
	"⠀⠀⠀⠀⠀⠀⢀⣠⣴⣾⣿⣿⣇⠸⣿⣿⠇⣸⣿⣿⣷⣦⣄⡀⠀⠀⠀⠀⠀⠀",
	"⠀⢀⣠⣴⣶⠿⠋⣩⡿⣿⡿⠻⣿⡇⢠⡄⢸⣿⠟⢿⣿⢿⣍⠙⠿⣶⣦⣄⡀⠀",
	"⠀⠀⠉⠉⠁⠶⠟⠋⠀⠉⠀⢀⣈⣁⡈⢁⣈⣁⡀⠀⠉⠀⠙⠻⠶⠈⠉⠉⠀⠀",
	"⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⣴⣿⡿⠛⢁⡈⠛⢿⣿⣦⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀",
	"⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠿⣿⣦⣤⣈⠁⢠⣴⣿⠿⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀",
	"⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠈⠉⠻⢿⣿⣦⡉⠁⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀",
	"⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠘⢷⣦⣈⠛⠃⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀",
	"⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⢠⣴⠦⠈⠙⠿⣦⡄⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀",
	"⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠸⣿⣤⡈⠁⢤⣿⠇⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀",
	"⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠉⠛⠷⠄⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀",
	"⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⢀⣀⠑⢶⣄⡀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀",
	"⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⣿⠁⢰⡆⠈⡿⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀",
	"⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠈⠳⠈⣡⠞⠁⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀",
	"⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠈⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀",
}

// Upstream ares skin hero art (hermes_cli/skin_engine.py:126-139).
var aresHeroArt = []string{
	"⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⣤⣤⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀",
	"⠀⠀⠀⠀⠀⠀⠀⠀⠀⢀⣴⣿⠟⠻⣿⣦⡀⠀⠀⠀⠀⠀⠀⠀⠀⠀",
	"⠀⠀⠀⠀⠀⠀⠀⣠⣾⡿⠋⠀⠀⠀⠙⢿⣷⣄⠀⠀⠀⠀⠀⠀⠀",
	"⠀⠀⠀⠀⠀⢀⣾⡿⠋⠀⠀⢠⡄⠀⠀⠙⢿⣷⡀⠀⠀⠀⠀⠀",
	"⠀⠀⠀⠀⣰⣿⠟⠀⠀⠀⣰⣿⣿⣆⠀⠀⠀⠻⣿⣆⠀⠀⠀⠀",
	"⠀⠀⠀⢰⣿⠏⠀⠀⢀⣾⡿⠉⢿⣷⡀⠀⠀⠹⣿⡆⠀⠀⠀",
	"⠀⠀⠀⣿⡟⠀⠀⣠⣿⠟⠀⠀⠀⠻⣿⣄⠀⠀⢻⣿⠀⠀⠀",
	"⠀⠀⠀⣿⡇⠀⠀⠙⠋⠀⠀⚔⠀⠀⠙⠋⠀⠀⢸⣿⠀⠀⠀",
	"⠀⠀⠀⢿⣧⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⣼⡿⠀⠀⠀",
	"⠀⠀⠀⠘⢿⣷⣄⠀⠀⠀⠀⠀⠀⠀⠀⠀⣠⣾⡿⠃⠀⠀⠀",
	"⠀⠀⠀⠀⠈⠻⣿⣷⣦⣤⣀⣀⣤⣤⣶⣿⠿⠋⠀⠀⠀⠀",
	"⠀⠀⠀⠀⠀⠀⠀⠉⠛⠿⠿⠿⠿⠛⠉⠀⠀⠀⠀⠀⠀⠀",
	"⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀⚔⠀⠀⠀⠀⠀⠀⠀⠀⠀⠀",
	"⠀⠀⠀⠀⠀⠀⠀⠀war god online⠀⠀⠀⠀⠀⠀⠀⠀",
}

// Upstream CADUC_GRADIENT: 0=primary, 1=accent, 2=border, 3=muted.
var caduceusGradient = [15]int{2, 2, 1, 1, 0, 0, 1, 1, 2, 2, 3, 3, 3, 3, 3}

// Upstream ui-tui/src/i18n/en/content.ts kaomoji faces, emoji frames, ascii frames, and verbs.
var upstreamKaomojiFaces = []string{
	"(｡•́︿•̀｡)",
	"(◔_◔)",
	"(¬‿¬)",
	"( •_•)>⌐■-■",
	"(⌐■_■)",
	"(´･_･`)",
	"◉_◉",
	"(°ロ°)",
	"( ˘⌣˘)♡",
	"ヽ(>∀<☆)☆",
	"٩(๑❛ᴗ❛๑)۶",
	"(⊙_⊙)",
	"(¬_¬)",
	"( ͡° ͜ʖ ͡°)",
}

var upstreamEmojiFrames = []string{"☤ ", "🌀", "🤔", "✨", "🍵", "🔮"}
var upstreamASCIIFrames = []string{"|", "/", "-", "\\"}
var upstreamBrailleFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

var upstreamBusyVerbs = []string{
	"pondering",
	"contemplating",
	"musing",
	"cogitating",
	"ruminating",
	"deliberating",
	"mulling",
	"reflecting",
	"processing",
	"reasoning",
	"analyzing",
	"computing",
	"synthesizing",
	"formulating",
	"brainstorming",
}

// defaultWelcomeToolsets returns the standard pig-hermes toolset catalog when
// the extension has not yet pushed a `__HERMES_WELCOME_DATA__` widget.
func defaultWelcomeToolsets() []WelcomeToolsetEntry {
	return []WelcomeToolsetEntry{
		{Name: "browser-use", Count: 1, Tools: []string{"browser_exec"}},
		{Name: "clarify", Count: 1, Tools: []string{"clarify"}},
		{Name: "code_execution", Count: 1, Tools: []string{"execute_code"}},
		{Name: "delegation", Count: 1, Tools: []string{"delegate_task"}},
		{Name: "file", Count: 4, Tools: []string{"patch", "read_file", "search_files", "write_file"}},
		{Name: "memory", Count: 1, Tools: []string{"memory"}},
		{Name: "other", Count: 3, Tools: []string{"tool_call", "tool_describe", "tool_search"}},
		{Name: "skills", Count: 3, Tools: []string{"skill_manage", "skill_view", "skills_list"}},
		{Name: "terminal", Count: 2, Tools: []string{"process", "terminal"}},
		{Name: "todo", Count: 1, Tools: []string{"todo"}},
		{Name: "web", Count: 2, Tools: []string{"web_extract", "web_search"}},
	}
}

func stripToolsetSuffix(s string) string {
	return strings.TrimSuffix(s, "_tools")
}

// truncListLine ports branding.tsx:truncLine.
func truncListLine(pfx string, items []string, lineBudget int) string {
	sorted := append([]string(nil), items...)
	sort.Strings(sorted)
	line := ""
	shown := 0
	for _, item := range sorted {
		next := item
		if line != "" {
			next = line + ", " + item
		}
		if visibleWidth(pfx)+visibleWidth(next) > lineBudget {
			if line != "" {
				return fmt.Sprintf("%s, …+%d", line, len(sorted)-shown)
			}
			return item + ", …"
		}
		line = next
		shown++
	}
	return line
}

// padOrClipVisible pads with spaces or clips an ANSI line to exact cell width w.
func padOrClipVisible(line string, w int) string {
	if w <= 0 {
		return ""
	}
	cur := visibleWidth(line)
	if cur > w {
		return truncateANSI(line, w)
	}
	if cur < w {
		return line + strings.Repeat(" ", w-cur)
	}
	return line
}

// renderUpstreamSessionPanel renders upstream ui-tui/src/components/branding.tsx:SessionPanel
// with exact 2-column layout (caduceus + model/cwd/session on left; brand header +
// Available Tools accordion + Available Skills accordion + summary on right).
func renderUpstreamSessionPanel(
	footer *fe.Footer,
	extFooter string,
	welcome *WelcomeData,
	chrome *ChromeState,
	appVersion string,
	isOMH bool,
	width int,
	p palette,
	toolsOpen bool,
	skillsOpen bool,
) []string {
	const (
		goldPrimary = "#FFD700"
		goldAccent  = "#FFBF00"
		bronzeEdge  = "#CD7F32"
		mutedGold   = "#B8860B"
		listFade    = "#DCBF74" // mix(#B8860B, #FFF8DC, 0.5)
		sessionGray = "#8B8682"
		toolsMax    = 8
		skillsMax   = 8
	)

	model := ""
	cwd := ""
	if footer != nil {
		if m := strings.TrimSpace(footer.Routed.Model); m != "" {
			model = m
		} else if m := strings.TrimSpace(footer.Model); m != "" {
			model = m
		}
		cwd = strings.TrimSpace(footer.Cwd)
	}
	if extModel, extLoc := extractExtFooterMeta(extFooter); extModel != "" || extLoc != "" {
		if isModelUnconfigured(model) && extModel != "" {
			model = extModel
		}
		if cwd == "" && extLoc != "" {
			cwd = extLoc
		}
	}
	if welcome != nil && strings.TrimSpace(welcome.Cwd) != "" {
		cwd = strings.TrimSpace(welcome.Cwd)
	}
	if cwd == "" {
		if wd, err := os.Getwd(); err == nil {
			cwd = wd
		}
	}
	if idx := strings.LastIndex(model, "/"); idx >= 0 {
		model = model[idx+1:]
	}
	if isModelUnconfigured(model) {
		const (
			goldPrimary = "#FFD700"
			goldAccent  = "#FFBF00"
			bronzeEdge  = "#CD7F32"
		)
		boxW := min(width, 118)
		innerW := max(16, boxW-6)
		actionRow := func(cmd, desc string) string {
			colW := 16
			if len(cmd) >= colW {
				colW = len(cmd) + 2
			}
			return truncateANSI(fg(goldAccent, cmd)+strings.Repeat(" ", colW-len(cmd))+fg(p.muted, desc), innerW)
		}
		centerTitle := "Setup Required"
		padLeft := max(0, (innerW-visibleWidth(centerTitle))/2)
		inner := []string{
			strings.Repeat(" ", padLeft) + fgBold(goldPrimary, centerTitle),
			"",
			fg(p.muted, truncatePlain("Hermes needs a model provider before the TUI can start a session.", innerW)),
			"",
			fgBold(goldAccent, "Actions"),
			actionRow("/setup", "run the first-time setup wizard in-place (adds a provider)"),
			actionRow("/model", "pick a model (needs a session — add a provider first)"),
			actionRow("Ctrl+C", "exit and run `pig-hermes setup` manually"),
			"",
			fg(p.dim, truncatePlain("Run `pig-hermes dashboard` to configure providers & models in the web UI.", innerW)),
		}
		return renderRoundedBox("", inner, boxW, bronzeEdge, goldPrimary)
	}

	sid := ""
	if welcome != nil && strings.TrimSpace(welcome.SessionID) != "" {
		sid = strings.TrimSpace(welcome.SessionID)
	} else if chrome != nil && strings.TrimSpace(chrome.SessionID) != "" {
		sid = strings.TrimSpace(chrome.SessionID)
	}

	// Build toolsets map.
	toolMap := make(map[string][]string)
	toolsTotal := 0
	if welcome != nil && len(welcome.Toolsets) > 0 {
		for _, ts := range welcome.Toolsets {
			if len(ts.Tools) > 0 {
				toolMap[ts.Name] = append(toolMap[ts.Name], ts.Tools...)
				toolsTotal += len(ts.Tools)
			} else if ts.Count > 0 {
				toolsTotal += ts.Count
			}
		}
	} else if welcome != nil && len(welcome.Tools) > 0 {
		for _, t := range welcome.Tools {
			if !t.Enabled {
				continue
			}
			ts := t.Toolset
			if ts == "" {
				ts = "other"
			}
			toolMap[ts] = append(toolMap[ts], t.Name)
			toolsTotal++
		}
	}
	if len(toolMap) == 0 {
		for _, ts := range defaultWelcomeToolsets() {
			toolMap[ts.Name] = ts.Tools
			toolsTotal += len(ts.Tools)
		}
	}
	if welcome != nil && welcome.ToolsCount > toolsTotal {
		toolsTotal = welcome.ToolsCount
	}

	toolKeys := make([]string, 0, len(toolMap))
	for k := range toolMap {
		toolKeys = append(toolKeys, k)
	}
	sort.Strings(toolKeys)

	// Build skills map.
	skillMap := make(map[string][]string)
	skillsTotal := 0
	if welcome != nil && len(welcome.Skills) > 0 {
		for _, sk := range welcome.Skills {
			cat := sk.Category
			if cat == "" {
				cat = "general"
			}
			skillMap[cat] = append(skillMap[cat], sk.Name)
			skillsTotal++
		}
	}
	if welcome != nil && welcome.SkillsCount > skillsTotal {
		skillsTotal = welcome.SkillsCount
	}
	skillKeys := make([]string, 0, len(skillMap))
	for k := range skillMap {
		skillKeys = append(skillKeys, k)
	}
	sort.Strings(skillKeys)
	skillsCatCount := len(skillKeys)

	// MCP servers summary.
	mcpConnected := 0
	if welcome != nil {
		for _, srv := range welcome.MCPServers {
			if srv.Connected {
				mcpConnected++
			}
		}
	}

	// Upstream branding.tsx geometry:
	// cols = width, artWidth = 30, leftW = min(30+4, floor(cols*0.4)) = 34,
	// wide = cols >= 90 && leftW + 40 < cols,
	// w = wide ? cols - leftW - 14 : cols - 12
	// Box has borderStyle="round" paddingX={2} paddingY={1}:
	// outer box width = (wide ? leftW + 2 + w : w) + 6 = cols - 2 (at 120 cols -> 118, matching upstream's 118!).
	skinName := ""
	if welcome != nil {
		skinName = strings.ToLower(strings.TrimSpace(welcome.Skin))
	}
	cols := max(20, width)
	artW := 30
	if skinName == "ares" {
		// Upstream branding.tsx:221 computes leftW = min(artWidth(heroLines)+4, floor(cols*0.4));
		// Ares hero art max width is 30 -> leftW = 34 (same as default).
		artW = 30
	}
	leftW := min(artW+4, cols*4/10)
	wide := cols >= 90 && leftW+40 < cols
	rightW := max(20, cols-10)
	if wide {
		rightW = max(20, cols-leftW-12)
	}
	lineBudget := max(12, rightW-2)

	brandTitle := "PiG-Hermes"
	if isOMH {
		brandTitle = "Oh-My-Hermes PiG"
	} else if skinName == "ares" {
		brandTitle = "Ares Agent"
	}
	ver := strings.TrimSpace(appVersion)
	if welcome != nil && strings.TrimSpace(welcome.Version) != "" {
		ver = strings.TrimSpace(welcome.Version)
	}
	if ver != "" {
		if !strings.HasPrefix(ver, "v") {
			ver = "v" + ver
		}
		brandTitle += " " + ver
	}
	if welcome != nil && strings.TrimSpace(welcome.ReleaseDate) != "" {
		brandTitle += " (" + strings.TrimSpace(welcome.ReleaseDate) + ")"
	}
	providerTag := "PiG-Hermes"
	if isOMH {
		providerTag = "Oh-My-Hermes"
	}

	// Build right column (infoColumn).
	var rightCol []string
	if wide {
		padL := (rightW - visibleWidth(brandTitle)) / 2
		if padL < 0 {
			padL = 0
		}
		rightCol = append(rightCol, strings.Repeat(" ", padL)+fgBold(goldPrimary, brandTitle))
		rightCol = append(rightCol, "")
		rightCol = append(rightCol, "")
	} else {
		modelDisp := model
		if isModelUnconfigured(modelDisp) {
			modelDisp = "setup required"
		}
		rightCol = append(rightCol, fg(goldAccent, modelDisp)+fg(mutedGold, " · "+providerTag))
		rightCol = append(rightCol, fg(mutedGold, truncatePlain(cwd, rightW)))
		if sid != "" {
			rightCol = append(rightCol, fg(p.label, "Session: ")+fg(sessionGray, sid))
		}
		rightCol = append(rightCol, "", "")
	}
	// Available Tools accordion (expanded by default).
	toolsGlyph := "▸ "
	if toolsOpen {
		toolsGlyph = "▾ "
	}
	rightCol = append(rightCol, fg(goldAccent, toolsGlyph)+fgBold(goldAccent, "Available Tools"))
	if toolsOpen {
		shown := toolKeys
		overflow := 0
		if len(shown) > toolsMax {
			overflow = len(shown) - toolsMax
			shown = shown[:toolsMax]
		}
		for _, k := range shown {
			lbl := stripToolsetSuffix(k)
			pfx := lbl + ": "
			val := truncListLine(pfx, toolMap[k], lineBudget)
			rightCol = append(rightCol, fg(p.label, pfx)+fg(listFade, val))
		}
		if overflow > 0 {
			rightCol = append(rightCol, fg(mutedGold, fmt.Sprintf("(and %d more toolsets…)", overflow)))
		}
	}

	// Blank line before Skills accordion (marginTop=1).
	rightCol = append(rightCol, "")

	// Available Skills accordion (collapsed by default).
	skillsGlyph := "▸ "
	if skillsOpen {
		skillsGlyph = "▾ "
	}
	skillsHdr := fg(goldAccent, skillsGlyph) + fgBold(goldAccent, "Available Skills") +
		fg(mutedGold, fmt.Sprintf(" (%d)", skillsTotal))
	if skillsCatCount == 1 {
		skillsHdr += fg(mutedGold, " in 1 category")
	} else if skillsCatCount > 1 {
		skillsHdr += fg(mutedGold, fmt.Sprintf(" in %d categories", skillsCatCount))
	}
	rightCol = append(rightCol, skillsHdr)
	if skillsOpen && len(skillKeys) > 0 {
		shown := skillKeys
		overflow := 0
		if len(shown) > skillsMax {
			overflow = len(shown) - skillsMax
			shown = shown[:skillsMax]
		}
		for _, k := range shown {
			lbl := stripToolsetSuffix(k)
			pfx := lbl + ": "
			val := truncListLine(pfx, skillMap[k], lineBudget)
			rightCol = append(rightCol, fg(p.label, pfx)+fg(listFade, val))
		}
		if overflow > 0 {
			rightCol = append(rightCol, fg(mutedGold, fmt.Sprintf("(and %d more categories…)", overflow)))
		}
	}
	// System Prompt accordion (collapsed by default; matches upstream branding.tsx:448-461).
	// Upstream renders `<Text />` (one blank line) only between sections; when System Prompt
	// is absent, summary sits directly below Available Skills (matching row 26 in upstream).
	if welcome != nil && welcome.SystemPromptChars > 0 {
		rightCol = append(rightCol, "")
		sysHdr := fg(goldAccent, "▸ ") + fgBold(goldAccent, "System Prompt") +
			fg(mutedGold, " — "+fmtCommaInt(welcome.SystemPromptChars)+" chars")
		rightCol = append(rightCol, sysHdr)
	}
	// Summary line (matches upstream row 27: `19 tools · 43 skills · /help for commands`).
	summary := fmt.Sprintf("%d tools · %d skills", toolsTotal, skillsTotal)
	if mcpConnected > 0 {
		summary += fmt.Sprintf(" · %d MCP", mcpConnected)
	}
	rightCol = append(rightCol, fg(p.text, summary+" · ")+fg(mutedGold, "/help for commands"))
	// Combine columns.
	var inner []string
	inner = append(inner, "") // paddingY=1 top
	if wide {
		gradPalette := [4]string{goldPrimary, goldAccent, bronzeEdge, mutedGold}
		var leftCol []string
		if skinName == "ares" {
			aresColors := [14]string{"#9F1C1C", "#9F1C1C", "#C7A96B", "#C7A96B", "#DD4A3A", "#DD4A3A", "#9F1C1C", "#9F1C1C", "#6B1717", "#6B1717", "#C7A96B", "#C7A96B", "#DD4A3A", "#6B1717"}
			for i, artLine := range aresHeroArt {
				leftCol = append(leftCol, padOrClipVisible(fg(aresColors[i], artLine), artW))
			}
		} else {
			for i, artLine := range caduceusBrailleArt {
				c := gradPalette[caduceusGradient[i]]
				leftCol = append(leftCol, fg(c, artLine))
			}
		}
		modelDisp := model
		if isModelUnconfigured(modelDisp) {
			modelDisp = "setup required"
		}
		leftCol = append(leftCol, fg(goldAccent, modelDisp)+fg(mutedGold, " · "+providerTag))
		leftCol = append(leftCol, fg(mutedGold, truncatePlain(cwd, leftW)))
		if sid != "" {
			leftCol = append(leftCol, fg(p.label, "Session: ")+fg(sessionGray, sid))
		}

		maxRows := max(len(leftCol), len(rightCol))
		gap := "  "
		for i := range maxRows {
			lStr := ""
			if i < len(leftCol) {
				lStr = leftCol[i]
			}
			rStr := ""
			if i < len(rightCol) {
				rStr = rightCol[i]
			}
			// Upstream Ink renders `⚔` (U+2694) as width 2 while tui.VisibleWidth
			// measures it as width 1; reduce leftW by its count so the right column
			// aligns identically with upstream on the Ares skin.
			adjLeftW := leftW - strings.Count(stripANSI(lStr), "⚔")
			inner = append(inner, padOrClipVisible(lStr, adjLeftW)+gap+padOrClipVisible(rStr, rightW))
		}
	} else {
		for _, rStr := range rightCol {
			inner = append(inner, padOrClipVisible(rStr, rightW))
		}
	}
	inner = append(inner, "") // paddingY=1 bottom

	contentW := rightW
	if wide {
		contentW = leftW + 2 + rightW
	}
	// Box total width: " " + "╭" + (contentW+4) "─" + "╮" = contentW + 7 (matches upstream's 116 at 120 cols).
	boxInnerW := contentW + 4
	borderTop := " " + fg(bronzeEdge, "╭"+strings.Repeat("─", boxInnerW)+"╮")
	borderBot := " " + fg(bronzeEdge, "╰"+strings.Repeat("─", boxInnerW)+"╯")
	box := make([]string, 0, len(inner)+2)
	box = append(box, borderTop)
	for _, row := range inner {
		rowW := contentW - strings.Count(stripANSI(row), "⚔")
		box = append(box, " "+fg(bronzeEdge, "│")+"  "+padOrClipVisible(row, rowW)+"  "+fg(bronzeEdge, "│"))
	}
	box = append(box, borderBot)
	return box
}

// statusRuleBusyIndicator renders upstream appChrome.tsx:FaceTicker for the
// configured indicator style (`kaomoji`, `emoji`, `ascii`, `unicode`).
func statusRuleBusyIndicator(working *fe.Working, spinFrame int, style string, p palette) string {
	style = strings.ToLower(strings.TrimSpace(style))
	if style == "" {
		style = "kaomoji"
	}
	var frame string
	showVerb := true
	switch style {
	case "emoji":
		frame = upstreamEmojiFrames[spinFrame%len(upstreamEmojiFrames)]
	case "ascii":
		frame = upstreamASCIIFrames[spinFrame%len(upstreamASCIIFrames)]
	case "unicode":
		frame = upstreamBrailleFrames[spinFrame%len(upstreamBrailleFrames)]
		showVerb = false
	default:
		frame = upstreamKaomojiFaces[(spinFrame/4)%len(upstreamKaomojiFaces)]
	}
	msg := strings.TrimSpace(working.Message)
	verb := ""
	if msg != "" && msg != "Working..." && msg != "working…" {
		verb = msg
	} else if showVerb {
		verb = upstreamBusyVerbs[(spinFrame/4)%len(upstreamBusyVerbs)] + "…"
	}
	dur := ""
	if !working.StartedAt.IsZero() && !strings.Contains(verb, " · ") {
		dur = " · " + fmtHermesDuration(time.Since(working.StartedAt))
	}
	if verb != "" {
		return fg(p.accent, frame+" "+verb+dur)
	}
	return fg(p.accent, frame+dur)
}

// renderStatusRuleFull ports upstream ui-tui/src/components/appChrome.tsx:StatusRule
// with full segment order, progressive disclosure breakpoints, battery/focus/
// compressions/cache/latency/tps/voice/session-count/bg/subagents/resume-hint,
// and status_bar_fields filtering.
func renderStatusRuleFull(
	footer *fe.Footer,
	working *fe.Working,
	chrome *ChromeState,
	spinFrame int,
	width int,
	p palette,
	startedAt time.Time,
	sessionCount int,
) string {
	if width < 10 {
		return ""
	}
	if chrome != nil && (chrome.StatusbarHidden || strings.EqualFold(chrome.StatusbarPosition, "off")) {
		return ""
	}

	const mutedGold = "#B8860B"
	sep := fg(mutedGold, " │ ")
	sepW := 3

	var fieldSet map[string]bool
	if chrome != nil && len(chrome.StatusBarFields) > 0 {
		fieldSet = make(map[string]bool, len(chrome.StatusBarFields))
		for _, f := range chrome.StatusBarFields {
			fieldSet[f] = true
		}
	}
	okField := func(name string) bool {
		return fieldSet == nil || fieldSet[name]
	}

	// Progressive disclosure breakpoints (appChrome.tsx:statusBarSegments).
	compactCtx := width < 72
	segBar := width >= 72
	segDuration := width >= 76
	segCompressions := width >= 80
	segVoice := width >= 84
	segBg := width >= 88
	segSubagents := width >= 92
	segCacheHit := width >= 96
	segLatency := width >= 104
	segTps := width >= 110

	var leftParts []string

	// 0. Battery (pinned first when enabled).
	if chrome != nil && chrome.BatteryEnabled && chrome.BatteryPct >= 0 && okField("battery") {
		glyph := "🔋"
		if chrome.BatteryCharging {
			glyph = "⚡"
		}
		bColor := p.ok
		switch {
		case chrome.BatteryPct <= 10:
			bColor = p.err
		case chrome.BatteryPct <= 25:
			bColor = p.warn
		case chrome.BatteryPct <= 50:
			bColor = p.primary
		}
		leftParts = append(leftParts, fg(bColor, fmt.Sprintf("%s %d%%", glyph, chrome.BatteryPct)))
	}

	// 1. Status / busy FaceTicker slot.
	if working != nil {
		indStyle := "kaomoji"
		if chrome != nil && chrome.IndicatorStyle != "" {
			indStyle = chrome.IndicatorStyle
		}
		leftParts = append(leftParts, statusRuleBusyIndicator(working, spinFrame, indStyle, p))
	} else {
		leftParts = append(leftParts, fg(p.ok, "ready"))
	}

	// 2. Model (+ reasoning effort + fast).
	var rightLabel string
	var rightIsTitle bool
	if footer != nil {
		model := strings.TrimSpace(footer.Model)
		if footer.Routed.Model != "" {
			model = footer.Routed.Model
		}
		if model != "" && model != "unknown" {
			modelDisp := shortHermesModelLabel(model)
			effort := strings.TrimSpace(footer.ThinkingLevel)
			effortWire := ""
			if chrome != nil && strings.TrimSpace(chrome.ReasoningEffort) != "" {
				effort = strings.TrimSpace(chrome.ReasoningEffort)
				effortWire = strings.TrimSpace(chrome.ReasoningEffortWire)
			}
			effortLow := strings.ToLower(effort)
			if effortLow != "" && effortLow != "off" && effortLow != "medium" && effortLow != "normal" && effortLow != "default" {
				if effortWire != "" && !strings.EqualFold(effortWire, effortLow) {
					modelDisp += " " + effortLow + "→" + strings.ToLower(effortWire)
				} else {
					modelDisp += " " + effortLow
				}
			}
			if chrome != nil && chrome.Fast {
				modelDisp += " fast"
			}
			leftParts = append(leftParts, fg(mutedGold, modelDisp))
		}

		// 3. Context tokens (essential).
		ctxTokens := footer.ContextUsage.Tokens
		ctxWin := footer.ContextUsage.ContextWindow
		hasCtx := ctxWin > 0 && !footer.ContextUsage.Unknown && ctxTokens > 0
		if hasCtx && (okField("context_detail") || okField("context_pct")) {
			if compactCtx {
				leftParts = append(leftParts, fg(mutedGold, fmtCompactCount(ctxTokens)+" tok"))
			} else {
				leftParts = append(leftParts, fg(mutedGold, fmtCompactCount(ctxTokens)+"/"+fmtCompactCount(ctxWin)))
			}
		}

		// Focus mode badge (pinned, never drops).
		if chrome != nil && chrome.FocusMode {
			leftParts = append(leftParts, fg(p.warn, "◉ focus"))
		}

		// Right label (session title or cwd/branch).
		if chrome != nil && strings.TrimSpace(chrome.SessionTitle) != "" && okField("title") {
			rightLabel = strings.TrimSpace(chrome.SessionTitle)
			rightIsTitle = true
		} else if footer.SessionName != "" && okField("title") {
			rightLabel = footer.SessionName
			rightIsTitle = true
		} else if footer.Cwd != "" {
			rightLabel = footer.Cwd
			if footer.GitBranch != "" {
				rightLabel += " (" + footer.GitBranch + ")"
			}
		}

		// Compute left/right widths matching upstream appChrome.tsx:statusRuleWidths (lines 315-334):
		// reserve essentialWidth on the left so rightLabel yields first on narrow terminals.
		if rightLabel != "" && !rightIsTitle && visibleWidth(rightLabel) > 28 {
			rightLabel = truncateLeftCwd(rightLabel, 28)
		}
		rightDisplay := rightLabel
		if rightIsTitle && rightLabel != "" {
			rightDisplay = " " + rightLabel + " "
		}
		essentialWidth := 2 + visibleWidth(strings.Join(leftParts, sep)) // "─ " + essentials
		desiredSepW := 3
		baseMinLeft := 8
		if width < 24 {
			desiredSepW = 1
			baseMinLeft = 1
		}
		minLeftW := min(width, max(baseMinLeft, essentialWidth))
		maxRightW := max(0, width-desiredSepW-minLeftW)
		rightW := 0
		sepRuleW := 0
		if rightDisplay != "" && maxRightW > 0 {
			rightW = min(visibleWidth(rightDisplay), maxRightW)
			if rightW > 0 {
				sepRuleW = desiredSepW
			}
		}
		leftW := max(1, width-sepRuleW-rightW)
		tailBudget := max(0, leftW-essentialWidth)
		fits := func(segText string) bool {
			need := sepW + visibleWidth(segText)
			if tailBudget >= need {
				tailBudget -= need
				return true
			}
			return false
		}

		// 4. Context bar + %.
		if segBar && hasCtx && okField("context_pct") {
			pct := footer.ContextUsage.Percent
			if pct < 0 {
				pct = 0
			}
			if pct > 100 {
				pct = 100
			}
			barColor := "#8FBC8F"
			switch {
			case pct >= 95:
				barColor = p.err
			case pct > 80:
				barColor = p.warn
			case pct >= 50:
				barColor = p.primary
			}
			filled := int(pct/10.0 + 0.5)
			if filled > 10 {
				filled = 10
			}
			barPlain := fmt.Sprintf("[%s] %.0f%%", strings.Repeat("█", filled)+strings.Repeat("░", 10-filled), pct)
			if fits(barPlain) {
				barStyled := fg(barColor, "["+strings.Repeat("█", filled)+strings.Repeat("░", 10-filled)+"]") +
					" " + fg(barColor, fmt.Sprintf("%.0f%%", pct))
				leftParts = append(leftParts, barStyled)
			}
		}

		// 5. Session duration (upstream appChrome.tsx:658 reserves MAX_DURATION_WIDTH = 7
		// for `"59m 59s"` so lower-priority tail segments like `1 session` drop cleanly on narrow terminals).
		if segDuration && okField("duration") && !startedAt.IsZero() {
			durText := fmtHermesDuration(time.Since(startedAt))
			const maxDurReserve = "59m 59s"
			if fits(maxDurReserve) {
				leftParts = append(leftParts, fg(mutedGold, durText))
			}
		}

		// 6. Idle since last turn (`✓ 58s`): hide immediately at 0s (upstream IdleSince
		// shows once >=1s elapsed or when budget permits).
		if segDuration && working == nil && !footer.LastTurnEndedAt.IsZero() && time.Since(footer.LastTurnEndedAt) >= time.Second {
			idleText := "✓ " + fmtHermesDuration(time.Since(footer.LastTurnEndedAt))
			if fits(idleText) {
				leftParts = append(leftParts, fg(mutedGold, idleText))
			}
		}

		// 7. Compressions (`cmp N`).
		if segCompressions && okField("compressions") && chrome != nil && chrome.Compressions > 0 {
			cmpText := fmt.Sprintf("cmp %d", chrome.Compressions)
			if fits(cmpText) {
				cmpColor := mutedGold
				if chrome.Compressions >= 10 {
					cmpColor = p.err
				} else if chrome.Compressions >= 5 {
					cmpColor = p.warn
				}
				leftParts = append(leftParts, fg(cmpColor, cmpText))
			}
		}

		// 8. Cache hit (`◎ 27%`): upstream appChrome.tsx:675 omits cache_hit_pct when
		// no cache reads occurred (0% with zero CacheRead tokens).
		if segCacheHit && okField("cache_hit") && footer.LatestCacheHitRate != nil && footer.UsageTotals.CacheRead > 0 {
			ch := int(*footer.LatestCacheHitRate + 0.5)
			chText := fmt.Sprintf("◎ %d%%", ch)
			if fits(chText) {
				chColor := mutedGold
				if ch >= 70 {
					chColor = "#8FBC8F"
				} else if ch >= 40 {
					chColor = p.primary
				}
				leftParts = append(leftParts, fg(chColor, chText))
			}
		}

		// 9. Latency (`◷ 1.9s`).
		if segLatency && okField("latency") && footer.LastTurnFirstOutput > 0 {
			latText := fmt.Sprintf("◷ %.1fs", footer.LastTurnFirstOutput.Seconds())
			if fits(latText) {
				leftParts = append(leftParts, fg(mutedGold, latText))
			}
		}

		// 10. Output throughput (`↑ 3 t/s`).
		if segTps && okField("tps") && footer.LastTurnTokensPerSec > 0 {
			tpsText := fmt.Sprintf("↑ %.0f t/s", footer.LastTurnTokensPerSec)
			if fits(tpsText) {
				leftParts = append(leftParts, fg(mutedGold, tpsText))
			}
		}

		// 11. Voice label (only when provided by extension; upstream omits `voice off`
		// once a turn has produced context usage and title on narrow/mid widths).
		if segVoice && okField("voice") && chrome != nil && strings.TrimSpace(chrome.VoiceLabel) != "" {
			vl := strings.TrimSpace(chrome.VoiceLabel)
			if !(strings.EqualFold(vl, "voice off") && rightIsTitle) && fits(vl) {
				vc := mutedGold
				if strings.HasPrefix(vl, "●") {
					vc = p.err
				} else if strings.HasPrefix(vl, "◉") {
					vc = p.warn
				}
				leftParts = append(leftParts, fg(vc, vl))
			}
		}
		// 12. Session count (`N sessions` / `1 session` when > 0, matching upstream).
		if sessionCount > 0 {
			scText := fmt.Sprintf("%d sessions", sessionCount)
			if sessionCount == 1 {
				scText = "1 session"
			}
			if fits(scText) {
				leftParts = append(leftParts, fg(p.accent, scText))
			}
		}

		// 13. Background tasks (`N bg`).
		if segBg && okField("bg_tasks") && chrome != nil && chrome.BgTasks > 0 {
			bgText := fmt.Sprintf("%d bg", chrome.BgTasks)
			if fits(bgText) {
				leftParts = append(leftParts, fg(mutedGold, bgText))
			}
		}

		// 14. Active subagents (`⛓ N`) + idle resume hint.
		if segSubagents && okField("bg_subagents") && chrome != nil && chrome.ActiveSubagents > 0 {
			subText := fmt.Sprintf("⛓ %d", chrome.ActiveSubagents)
			if fits(subText) {
				leftParts = append(leftParts, fg(mutedGold, subText))
			}
			if working == nil {
				hint := "↩ resumes when subagent finishes"
				if chrome.ActiveSubagents > 1 {
					hint = fmt.Sprintf("↩ resumes when %d subagents finish", chrome.ActiveSubagents)
				}
				if fits(hint) {
					leftParts = append(leftParts, "\x1b[2m"+fg(mutedGold, hint)+"\x1b[22m")
				}
			}
		}
	}

	left := " " + fg(p.border, "─") + " " + strings.Join(leftParts, sep)
	if rightLabel == "" {
		return truncateANSI(left, width)
	}
	// Upstream appChrome.tsx:624,880-889: sessionTitle is wrapped in spaces and
	// rendered with Ink `wrap="truncate-end"` (right-truncation with `…`), while
	// cwdLabel is pre-shortened with left-truncation (`…/tail`).
	rightDisplay := rightLabel + " "
	if rightIsTitle {
		rightDisplay = " " + rightLabel + " "
	}
	leftVis := visibleWidth(left)
	sepStr := " " + fg(p.border, "─") + " "
	sepVis := 3
	if width < 24 {
		sepStr = " "
		sepVis = 1
	}
	availRight := width - leftVis - sepVis
	if availRight <= 0 {
		return truncateANSI(left, width)
	}
	if visibleWidth(rightDisplay) > availRight {
		if rightIsTitle {
			rightDisplay = truncatePlain(rightDisplay, availRight)
		} else {
			rightDisplay = truncateLeftCwd(rightDisplay, availRight)
		}
	}
	rightStyled := fg(p.label, rightDisplay)
	if rightIsTitle {
		rightStyled = fgBold(p.accent, rightDisplay)
	}
	gap := width - leftVis - sepVis - visibleWidth(rightDisplay)
	if gap < 0 {
		gap = 0
	}
	return left + strings.Repeat(" ", gap) + sepStr + rightStyled
}

// formatUserDisplayText ports upstream ui-tui/src/domain/messages.ts:userDisplay
// (LONG_MSG = 8000): collapses very long user prompts to first 4 words (<= 80 chars)
// plus "[long message]" marker.
func formatUserDisplayText(text string) string {
	const longMsgLimit = 8000
	if len([]rune(text)) <= longMsgLimit {
		return text
	}
	first := strings.TrimSpace(strings.SplitN(text, "\n", 2)[0])
	words := strings.Fields(first)
	prefix := first
	if len(words) > 1 {
		if len(words) > 4 {
			words = words[:4]
		}
		prefix = strings.Join(words, " ")
	}
	if r := []rune(prefix); len(r) > 80 {
		prefix = string(r[:80])
	}
	if prefix == "" {
		prefix = "message"
	}
	return prefix + " … [long message]"
}

// composeHermesTabTitle ports upstream ui-tui/src/domain/paths.ts:composeTabTitle.
func composeHermesTabTitle(marker, sessionName, model, cwd string) string {
	name := strings.TrimSpace(sessionName)
	if r := []rune(name); len(r) > 28 {
		name = string(r[:27]) + "…"
	}
	var segs []string
	if name != "" {
		segs = append(segs, name)
	}
	if m := strings.TrimSpace(model); m != "" {
		segs = append(segs, m)
	}
	if c := strings.TrimSpace(cwd); c != "" {
		segs = append(segs, c)
	}
	if len(segs) == 0 {
		return marker
	}
	return marker + " " + strings.Join(segs, " · ")
}

// stickyPromptForScrollLocked returns the most recent user prompt above the
// current scroll viewport for ComposerHintRow (`↳ <prompt>`).
func (s *session) stickyPromptForScrollLocked() string {
	if s.scrollOffset <= 0 {
		return ""
	}
	var last string
	for _, n := range s.mainNodes {
		if md, ok := n.node.(fe.MarkdownText); ok && md.Role == fe.RoleUser {
			first := strings.TrimSpace(strings.SplitN(md.Text, "\n", 2)[0])
			if first != "" {
				last = first
			}
		}
	}
	return last
}
