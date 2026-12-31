package surface

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
)

// Widget keys and structured control prefixes agreed with piglets/pig-hermes/frontend.
const (
	chromeStateWidgetKey    = "hermes_chrome_state"
	chromeStateWidgetPrefix = "__HERMES_CHROME_STATE__:"

	welcomeDataWidgetKey    = "hermes_welcome_data"
	welcomeDataWidgetPrefix = "__HERMES_WELCOME_DATA__:"
)

// ChromeStatePayload is the structured JSON payload sent over widget
// `hermes_chrome_state` (`__HERMES_CHROME_STATE__:` + JSON) so the native
// pig-hermes frontend can honor `/statusbar`, `/timestamps`, `/focus`,
// `/battery`, `/busy`, `/indicator`, `/reasoning`, `/fast`, `/goal`,
// `/worktree`, `/pet`, `/yolo`, and active background/subagent counts.
type ChromeStatePayload struct {
	StatusbarHidden     bool     `json:"statusbar_hidden"`
	StatusbarPosition   string   `json:"statusbar_position,omitempty"`
	ShowTimestamps      bool     `json:"show_timestamps"`
	FocusMode           bool     `json:"focus_mode"`
	BatteryEnabled      bool     `json:"battery_enabled"`
	BatteryPct          int      `json:"battery_pct"`
	BatteryCharging     bool     `json:"battery_charging"`
	BusyMode            string   `json:"busy_mode,omitempty"`
	VoiceLabel          string   `json:"voice_label,omitempty"`
	Profile             string   `json:"profile,omitempty"`
	Yolo                bool     `json:"yolo"`
	Worktree            string   `json:"worktree,omitempty"`
	Goal                string   `json:"goal,omitempty"`
	PetSlug             string   `json:"pet_slug,omitempty"`
	IndicatorStyle      string   `json:"indicator_style,omitempty"`
	ReasoningEffort     string   `json:"reasoning_effort,omitempty"`
	ReasoningEffortWire string   `json:"reasoning_effort_wire,omitempty"`
	Fast                bool     `json:"fast"`
	Compressions        int      `json:"compressions"`
	ActiveSubagents     int      `json:"active_subagents"`
	BgTasks             int      `json:"bg_tasks"`
	SessionTitle        string   `json:"session_title,omitempty"`
	SessionID           string   `json:"session_id,omitempty"`
	LiveSessionCount    int      `json:"live_session_count"`
	StatusBarFields     []string `json:"status_bar_fields,omitempty"`
}

// WelcomeToolEntry describes a single tool for the welcome `Available Tools` panel.
type WelcomeToolEntry struct {
	Name    string `json:"name"`
	Toolset string `json:"toolset"`
	Enabled bool   `json:"enabled"`
}

// WelcomeToolsetEntry groups enabled tools by toolset for the welcome panel.
type WelcomeToolsetEntry struct {
	Name  string   `json:"name"`
	Count int      `json:"count"`
	Tools []string `json:"tools"`
}

// WelcomeSkillEntry describes a discovered skill and its category.
type WelcomeSkillEntry struct {
	Name     string `json:"name"`
	Category string `json:"category"`
}

// WelcomeMCPEntry describes a configured MCP server for the welcome panel.
type WelcomeMCPEntry struct {
	Name      string `json:"name"`
	Transport string `json:"transport,omitempty"`
	Connected bool   `json:"connected"`
	Tools     int    `json:"tools"`
	Status    string `json:"status,omitempty"`
}

// WelcomeDataPayload is the structured JSON payload sent over widget
// `hermes_welcome_data` (`__HERMES_WELCOME_DATA__:` + JSON) so the native
// pig-hermes frontend renders upstream's `SessionPanel` (`Available Tools`,
// `Available Skills (N) in M categories`, MCP servers, session ID, version).
type WelcomeDataPayload struct {
	Tools             []WelcomeToolEntry    `json:"tools"`
	Toolsets          []WelcomeToolsetEntry `json:"toolsets"`
	Skills            []WelcomeSkillEntry   `json:"skills"`
	SkillsCount       int                   `json:"skills_count"`
	ToolsCount        int                   `json:"tools_count"`
	MCPServers        []WelcomeMCPEntry     `json:"mcp_servers,omitempty"`
	Version           string                `json:"version,omitempty"`
	ReleaseDate       string                `json:"release_date,omitempty"`
	SessionID         string                `json:"session_id,omitempty"`
	Profile           string                `json:"profile,omitempty"`
	Skin              string                `json:"skin,omitempty"`
	CWD               string                `json:"cwd,omitempty"`
	SystemPromptChars int                   `json:"system_prompt_chars,omitempty"`
}

// batteryReading holds a lightweight OS battery probe result.
type batteryReading struct {
	available bool
	pct       int
	charging  bool
}

// readBattery probes OS battery percentage on macOS (`pmset -g batt`) or Linux
// (`/sys/class/power_supply/BAT*`). Returns available=false on desktop/no-battery hosts.
func readBattery() batteryReading {
	switch runtime.GOOS {
	case "darwin":
		out, err := exec.Command("pmset", "-g", "batt").Output()
		if err != nil {
			return batteryReading{pct: -1}
		}
		text := string(out)
		idx := strings.IndexByte(text, '%')
		if idx <= 0 {
			return batteryReading{pct: -1}
		}
		start := idx - 1
		for start >= 0 && text[start] >= '0' && text[start] <= '9' {
			start--
		}
		pct, err := strconv.Atoi(text[start+1 : idx])
		if err != nil {
			return batteryReading{pct: -1}
		}
		lower := strings.ToLower(text)
		charging := strings.Contains(lower, "; charging") || strings.Contains(lower, "; charged") || strings.Contains(lower, "ac power")
		return batteryReading{available: true, pct: pct, charging: charging}
	case "linux":
		entries, err := os.ReadDir("/sys/class/power_supply")
		if err != nil {
			return batteryReading{pct: -1}
		}
		for _, e := range entries {
			if !strings.HasPrefix(e.Name(), "BAT") {
				continue
			}
			base := filepath.Join("/sys/class/power_supply", e.Name())
			rawCap, err := os.ReadFile(filepath.Join(base, "capacity"))
			if err != nil {
				continue
			}
			pct, err := strconv.Atoi(strings.TrimSpace(string(rawCap)))
			if err != nil {
				continue
			}
			rawStatus, _ := os.ReadFile(filepath.Join(base, "status"))
			st := strings.ToLower(strings.TrimSpace(string(rawStatus)))
			return batteryReading{
				available: true,
				pct:       pct,
				charging:  st == "charging" || st == "full",
			}
		}
		return batteryReading{pct: -1}
	default:
		return batteryReading{pct: -1}
	}
}

func (b batteryReading) format() string {
	if !b.available {
		return "no battery"
	}
	suffix := ""
	if b.charging {
		suffix = " (charging)"
	}
	return strconv.Itoa(b.pct) + "%" + suffix
}

func (s *state) buildChromeStatePayload(ctx sdk.Context) ChromeStatePayload {
	s.mu.RLock()
	hidden := s.statusbarHidden
	pos := s.statusbarPosition
	if pos == "" {
		if hidden {
			pos = "off"
		} else {
			pos = "top"
		}
	}
	showTS := s.showTimestamps
	focus := s.focusMode
	battEnabled := s.batteryEnabled
	busyMode := s.busyInputMode
	if busyMode == "" {
		busyMode = "queue"
	}
	profile := s.paths.ProfileName
	if profile == "" {
		profile = "default"
	}
	yolo := s.cfg != nil && s.cfg.IsYolo()
	worktree := s.activeWorktreeBranch
	goalText := ""
	if s.goal != nil && s.goal.Text != "" && !s.goal.Paused {
		goalText = s.goal.Text
	}
	petSlug := ""
	if s.petEnabled {
		petSlug = s.petSlug
	}
	indStyle := s.indicatorStyle
	if indStyle == "" {
		indStyle = IndicatorKaomoji
	}
	effort := s.reasoningLevel
	fast := s.serviceTier == "priority" || s.serviceTier == "fast" || s.serviceTier == "ultrafast"
	compressions := s.compressions
	bgTasks := s.bgTaskActiveCountLocked()
	title := s.sessionTitle
	var fields []string
	if s.cfg != nil && s.cfg.Raw != nil {
		if raw := strings.TrimSpace(s.cfg.Raw["display.status_bar_fields"]); raw != "" {
			for _, f := range strings.Split(raw, ",") {
				if ft := strings.TrimSpace(f); ft != "" {
					fields = append(fields, ft)
				}
			}
		}
	}
	s.mu.RUnlock()

	battPct := -1
	battCharging := false
	if battEnabled {
		b := readBattery()
		if b.available {
			battPct = b.pct
			battCharging = b.charging
		}
	}

	sid := ""
	if id, err := ctx.GetSessionID(); err == nil {
		sid = strings.TrimSpace(id)
		if len(sid) > 8 {
			sid = sid[:8]
		}
	}

	return ChromeStatePayload{
		StatusbarHidden:   hidden,
		StatusbarPosition: pos,
		ShowTimestamps:    showTS,
		FocusMode:         focus,
		BatteryEnabled:    battEnabled,
		BatteryPct:        battPct,
		BatteryCharging:   battCharging,
		BusyMode:          busyMode,
		VoiceLabel:        "voice off",
		Profile:           profile,
		Yolo:              yolo,
		Worktree:          worktree,
		Goal:              goalText,
		PetSlug:           petSlug,
		IndicatorStyle:    indStyle,
		ReasoningEffort:   effort,
		Fast:              fast,
		Compressions:      compressions,
		ActiveSubagents:   0,
		BgTasks:           bgTasks,
		SessionTitle:      title,
		SessionID:         sid,
		LiveSessionCount:  1,
		StatusBarFields:   fields,
	}
}

// syncChromeStateWidget pushes the structured chrome/status-rule state to the
// native pig-hermes frontend via widget `hermes_chrome_state`.
// Only emitted when a custom frontend is active so stock TUI never renders raw
// `__HERMES_CHROME_STATE__:` carrier markers.
func (s *state) syncChromeStateWidget(ctx sdk.Context) {
	if !safeHasUI(ctx) || !customFrontendCheck(ctx) {
		return
	}
	payload, err := json.Marshal(s.buildChromeStatePayload(ctx))
	if err != nil {
		return
	}
	_ = ctx.SetWidget(chromeStateWidgetKey, []string{chromeStateWidgetPrefix + "b64:" + base64.StdEncoding.EncodeToString(payload)}, sdk.WidgetOptions{})
}

// toolsetCategoryFor returns the display toolset group name for a Hermes tool.
func toolsetCategoryFor(toolName string) string {
	switch toolName {
	case "terminal", "process_manage":
		return "terminal"
	case "read_file", "write_file", "patch", "search_files":
		return "file"
	case "web_search", "web_extract":
		return "web"
	case "skills_list", "skill_view", "skill_manage":
		return "skills"
	case "memory":
		return "memory"
	case "todo_list":
		return "todo"
	case "session_search":
		return "session_search"
	case "delegate_task":
		return "delegation"
	case "execute_code":
		return "code_execution"
	case "cronjob_manage":
		return "cronjob"
	case "clarify":
		return "clarify"
	case "tool_search", "tool_describe", "tool_call":
		return "other"
	case "browser_exec":
		return "browser-use"
	case "vision_analyze":
		return "vision"
	case "image_generate":
		return "image_gen"
	case "text_to_speech":
		return "tts"
	default:
		if strings.HasPrefix(toolName, "mcp__") {
			parts := strings.SplitN(strings.TrimPrefix(toolName, "mcp__"), "__", 2)
			if len(parts) > 0 && parts[0] != "" {
				return "mcp:" + parts[0]
			}
			return "mcp"
		}
		return "other"
	}
}

func (s *state) buildWelcomeDataPayload(ctx sdk.Context) WelcomeDataPayload {
	s.mu.RLock()
	profile := s.paths.ProfileName
	if profile == "" {
		profile = "default"
	}
	skin := s.skin
	cwd := s.cwd
	skillsDir := s.paths.SkillsDir
	toolsetName := s.toolset
	sysPromptChars := s.systemPromptChars
	s.mu.RUnlock()
	if cwd == "" {
		cwd, _ = os.Getwd()
	}

	var activeTools []string
	if names, err := ctx.GetActiveTools(); err == nil && len(names) > 0 {
		activeTools = filterHermesWelcomeTools(names)
	}
	if len(activeTools) == 0 {
		activeTools = ResolveToolsetTools(toolsetName)
	}

	groupOrder := make([]string, 0, 16)
	groups := make(map[string][]string)
	tools := make([]WelcomeToolEntry, 0, len(activeTools))
	for _, name := range activeTools {
		cat := toolsetCategoryFor(name)
		if _, exists := groups[cat]; !exists {
			groupOrder = append(groupOrder, cat)
		}
		groups[cat] = append(groups[cat], name)
		tools = append(tools, WelcomeToolEntry{
			Name:    name,
			Toolset: cat,
			Enabled: true,
		})
	}
	toolsets := make([]WelcomeToolsetEntry, 0, len(groupOrder))
	for _, g := range groupOrder {
		tsTools := groups[g]
		sort.Strings(tsTools)
		toolsets = append(toolsets, WelcomeToolsetEntry{
			Name:  g,
			Count: len(tsTools),
			Tools: tsTools,
		})
	}

	skillsRoot := skillsDir
	if resolved, err := filepath.EvalSymlinks(skillsDir); err == nil && resolved != "" {
		skillsRoot = resolved
	}
	discovered := discoverSkills(skillsDir)
	skills := make([]WelcomeSkillEntry, 0, len(discovered))
	for _, sk := range discovered {
		if sk.Path != "" && skillRequiresUnavailableToolset(sk.Path) {
			continue
		}
		cat := "general"
		if sk.Path != "" && skillsRoot != "" {
			if rel, err := filepath.Rel(skillsRoot, filepath.Dir(sk.Path)); err == nil && rel != "." && rel != "" {
				parts := strings.Split(filepath.ToSlash(rel), "/")
				if len(parts) > 1 && parts[0] != "" {
					cat = parts[0]
				}
			}
		}
		skills = append(skills, WelcomeSkillEntry{
			Name:     sk.Name,
			Category: cat,
		})
	}

	var mcpServers []WelcomeMCPEntry
	if s.cfg != nil && len(s.cfg.MCPServers) > 0 {
		names := make([]string, 0, len(s.cfg.MCPServers))
		for k := range s.cfg.MCPServers {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			srv := s.cfg.MCPServers[k]
			transport := "stdio"
			if strings.TrimSpace(srv.URL) != "" {
				transport = "http"
			}
			status := "configured"
			if !srv.Enabled {
				status = "disabled"
			}
			toolCount := len(groups["mcp:"+k])
			mcpServers = append(mcpServers, WelcomeMCPEntry{
				Name:      k,
				Transport: transport,
				Connected: status != "disabled" && toolCount > 0,
				Tools:     toolCount,
				Status:    status,
			})
		}
	}

	sid := ""
	if id, err := ctx.GetSessionID(); err == nil {
		sid = strings.TrimSpace(id)
		if len(sid) > 8 {
			sid = sid[:8]
		}
	}

	return WelcomeDataPayload{
		Tools:             tools,
		Toolsets:          toolsets,
		Skills:            skills,
		SkillsCount:       len(skills),
		ToolsCount:        len(tools),
		MCPServers:        mcpServers,
		Version:           "2026.9.24",
		ReleaseDate:       "2026-09-24",
		SessionID:         sid,
		Profile:           profile,
		Skin:              skin,
		CWD:               cwd,
		SystemPromptChars: sysPromptChars,
	}
}

// syncWelcomeDataWidget pushes the structured welcome panel payload to the
// native pig-hermes frontend via widget `hermes_welcome_data`.
// Only emitted when a custom frontend is active so stock TUI never renders raw
// `__HERMES_WELCOME_DATA__:` carrier markers.
func (s *state) syncWelcomeDataWidget(ctx sdk.Context) {
	if !safeHasUI(ctx) || !customFrontendCheck(ctx) {
		return
	}
	payload, err := json.Marshal(s.buildWelcomeDataPayload(ctx))
	if err != nil {
		return
	}
	_ = ctx.SetWidget(welcomeDataWidgetKey, []string{welcomeDataWidgetPrefix + "b64:" + base64.StdEncoding.EncodeToString(payload)}, sdk.WidgetOptions{})
}

// syncFrontendChrome pushes chrome state (and optionally welcome data) to the frontend.
func (s *state) syncFrontendChrome(ctx sdk.Context, includeWelcome bool) {
	s.syncChromeStateWidget(ctx)
	if includeWelcome {
		s.syncWelcomeDataWidget(ctx)
	}
}

// bgTaskActiveCountLocked counts currently running background tasks. Caller holds s.mu.
func (s *state) bgTaskActiveCountLocked() int {
	n := 0
	for _, t := range s.bgTasks {
		if t.Status == "running" {
			n++
		}
	}
	return n
}

// persistConfigKey writes a dotted config key to the active profile's config.yaml.
func (s *state) persistConfigKey(key, value string) error {
	cfgPath := s.paths.ConfigFile
	if cfgPath == "" {
		cfgPath = paths.ResolveProfilePaths("").ConfigFile
	}
	if cfgPath == "" {
		return nil
	}
	if s.cfg != nil {
		if s.cfg.Raw == nil {
			s.cfg.Raw = map[string]string{}
		}
		s.cfg.Raw[key] = value
	}
	return config.SetKey(cfgPath, key, value)
}

func formatTimeHHMM(t time.Time) string {
	return t.Format("15:04")
}

// filterHermesWelcomeTools mirrors upstream tui_gateway/server.py:_session_info,
// which counts tools belonging to Hermes's active toolsets, configured MCP servers,
// and Hermes plugins — excluding unrelated ambient PiG user-extension tools (such
// as `fetch_content` / `get_search_content` from `~/.pig/agent/extensions/*`).
func filterHermesWelcomeTools(active []string) []string {
	known := make(map[string]bool, len(hermesCoreTools))
	for _, name := range hermesCoreTools {
		known[name] = true
	}
	out := make([]string, 0, len(active))
	for _, name := range active {
		if known[name] || strings.HasPrefix(name, "mcp__") || strings.HasPrefix(name, "hermes_plugin_") || strings.HasPrefix(name, "omh_") {
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return active
	}
	return out
}
