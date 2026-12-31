package surface

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/todo"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/agents"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/sessions"
)

// Control prefixes sent via ctx.SetWidget / ctx.SetWidgetRenderer so the native
// pig-hermes frontend can intercept structured live state and render the exact
// upstream TodoPanel and QueuedMessages dock widgets.
const (
	dockTodoWidgetPrefix  = "__HERMES_DOCK_TODO__:"
	dockQueueWidgetPrefix = "__HERMES_DOCK_QUEUE__:"
)

// syncTodoDockWidget pushes the active session's todo list to the dock widget channel
// so the native frontend renders upstream's docked TodoPanel above the StatusRule.
// Only emitted when a custom frontend is active so stock TUI never renders raw
// `__HERMES_DOCK_TODO__:` carrier markers.
func (s *state) syncTodoDockWidget(ctx sdk.Context) {
	if !safeHasUI(ctx) || !customFrontendCheck(ctx) {
		return
	}
	sid, _ := ctx.GetSessionID()
	items := todo.Default().Get(sid)
	if len(items) == 0 && sid != "default" {
		items = todo.Default().Get("default")
	}
	if len(items) == 0 {
		_ = ctx.SetWidget("hermes_todo_dock", nil)
		return
	}
	payload, err := json.Marshal(items)
	if err != nil {
		return
	}
	_ = ctx.SetWidget("hermes_todo_dock", []string{dockTodoWidgetPrefix + string(payload)})
}

// syncQueueDockWidget pushes the active /queue prompt list to the dock widget channel
// so the native frontend renders upstream's docked QueuedMessages 3-row window.
// Only emitted when a custom frontend is active so stock TUI never renders raw
// `__HERMES_DOCK_QUEUE__:` carrier markers.
func (s *state) syncQueueDockWidget(ctx sdk.Context) {
	if !safeHasUI(ctx) || !customFrontendCheck(ctx) {
		return
	}
	s.mu.RLock()
	items := append([]string(nil), s.promptQueue...)
	s.mu.RUnlock()
	if len(items) == 0 {
		_ = ctx.SetWidget("hermes_queue_dock", nil)
		return
	}
	payload, err := json.Marshal(items)
	if err != nil {
		return
	}
	_ = ctx.SetWidget("hermes_queue_dock", []string{dockQueueWidgetPrefix + string(payload)})
}

// ── Live /agents overlay (subagents, background processes, cron jobs) ────────

type agentsOverlayRow struct {
	kind   string // "subagent", "process", "cron"
	id     string
	status string
	label  string
	detail string
}

type agentsOverlayComponent struct {
	title         string
	rows          []agentsOverlayRow
	selected      int
	tab           int // 0=all, 1=subagents, 2=processes, 3=cron
	tailLines     []string
	tailTitle     string
	steerMode     bool
	steerBuf      string
	nativeOverlay bool
}

func (c *agentsOverlayComponent) filtered() []agentsOverlayRow {
	if c.tab == 0 {
		return c.rows
	}
	want := ""
	switch c.tab {
	case 1:
		want = "subagent"
	case 2:
		want = "process"
	case 3:
		want = "cron"
	}
	out := make([]agentsOverlayRow, 0, len(c.rows))
	for _, r := range c.rows {
		if r.kind == want {
			out = append(out, r)
		}
	}
	return out
}

func (c *agentsOverlayComponent) Render(width int) []string {
	if width < 40 {
		width = 40
	}
	if c.nativeOverlay {
		type wireRow struct {
			Kind   string `json:"kind"`
			ID     string `json:"id"`
			Status string `json:"status"`
			Label  string `json:"label"`
			Detail string `json:"detail"`
		}
		vis := c.filtered()
		outRows := make([]wireRow, 0, len(vis))
		for _, r := range vis {
			outRows = append(outRows, wireRow{
				Kind:   r.kind,
				ID:     r.id,
				Status: r.status,
				Label:  r.label,
				Detail: r.detail,
			})
		}
		return encodeHermesOverlay("agents", map[string]any{
			"rows":       outRows,
			"selected":   c.selected,
			"steer_mode": c.steerMode,
			"steer_buf":  c.steerBuf,
			"tail_title": c.tailTitle,
			"tail_lines": c.tailLines,
		}, width)
	}
	tabs := []string{"All", "Subagents", "Processes", "Cron"}
	var tabParts []string
	for i, t := range tabs {
		if i == c.tab {
			tabParts = append(tabParts, "["+t+"]")
		} else {
			tabParts = append(tabParts, " "+t+" ")
		}
	}
	lines := []string{
		c.title + "   " + strings.Join(tabParts, " "),
		"",
	}
	if len(c.tailLines) > 0 {
		lines = append(lines, "Tail: "+c.tailTitle)
		lines = append(lines, c.tailLines...)
		lines = append(lines, "", "Esc/Enter back to roster")
		return lines
	}
	if c.steerMode {
		lines = append(lines, "Steer prompt: "+c.steerBuf+"▌", "", "Enter send · Esc cancel")
		return lines
	}
	vis := c.filtered()
	if len(vis) == 0 {
		lines = append(lines, "  (no active subagents, background processes, or cron jobs)")
	} else {
		if c.selected >= len(vis) {
			c.selected = len(vis) - 1
		}
		if c.selected < 0 {
			c.selected = 0
		}
		for i, r := range vis {
			prefix := "  "
			if i == c.selected {
				prefix = "▸ "
			}
			row := fmt.Sprintf("%s[%s] %-10s %s", prefix, r.kind, r.status, r.label)
			if len(row) > width-4 {
				row = row[:width-5] + "…"
			}
			lines = append(lines, row)
		}
	}
	lines = append(lines, "", "Tab switch view · ↑/↓ select · t tail · s steer · Esc/q close")
	return lines
}

func (c *agentsOverlayComponent) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	if c.steerMode {
		switch data {
		case "\x1b":
			c.steerMode = false
			c.steerBuf = ""
			return sdk.RemoteComponentResult{}, nil
		case "\r", "\n":
			text := strings.TrimSpace(c.steerBuf)
			c.steerMode = false
			c.steerBuf = ""
			if text != "" {
				return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "steer", "text": text}}, nil
			}
			return sdk.RemoteComponentResult{}, nil
		case "\x7f", "\b":
			if len(c.steerBuf) > 0 {
				runes := []rune(c.steerBuf)
				c.steerBuf = string(runes[:len(runes)-1])
			}
			return sdk.RemoteComponentResult{}, nil
		default:
			if len(data) > 0 && data[0] >= 32 {
				c.steerBuf += data
			}
			return sdk.RemoteComponentResult{}, nil
		}
	}
	if len(c.tailLines) > 0 {
		if data == "\x1b" || data == "\r" || data == "\n" || data == "q" {
			c.tailLines = nil
			c.tailTitle = ""
		}
		return sdk.RemoteComponentResult{}, nil
	}
	vis := c.filtered()
	switch data {
	case "\x1b", "q", "Q", "\x03":
		return sdk.RemoteComponentResult{Done: true, Value: nil}, nil
	case "\t":
		c.tab = (c.tab + 1) % 4
		c.selected = 0
	case "\x1b[A", "k":
		if c.selected > 0 {
			c.selected--
		}
	case "\x1b[B", "j":
		if c.selected < len(vis)-1 {
			c.selected++
		}
	case "g":
		c.selected = 0
	case "G":
		if len(vis) > 0 {
			c.selected = len(vis) - 1
		}
	case "t", "T", "d", "D", "\x1b[C", "\r", "\n":
		if c.selected >= 0 && c.selected < len(vis) {
			r := vis[c.selected]
			c.tailTitle = r.label
			c.tailLines = strings.Split(r.detail, "\n")
			if len(c.tailLines) > 14 {
				c.tailLines = c.tailLines[len(c.tailLines)-14:]
			}
		}
	case "s", "S", "e", "E":
		c.steerMode = true
		c.steerBuf = ""
	case "x", "X":
		if c.selected >= 0 && c.selected < len(vis) {
			r := vis[c.selected]
			return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "stop", "kind": r.kind, "id": r.id}}, nil
		}
	case "p", "P":
		if c.selected >= 0 && c.selected < len(vis) {
			r := vis[c.selected]
			return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "pause", "kind": r.kind, "id": r.id, "status": r.status}}, nil
		}
	}
	return sdk.RemoteComponentResult{}, nil
}

func (s *state) cmdAgents(ctx sdk.Context, _ string) error {
	var rows []agentsOverlayRow

	// 1. Subagent / cron jobs from cron store.
	if s.paths.CronJobsFile != "" {
		store := agents.NewCronStore(s.paths.CronJobsFile)
		if jobs, err := store.List(true); err == nil {
			for _, j := range jobs {
				st := "active"
				if j.State == "paused" {
					st = "paused"
				}
				rows = append(rows, agentsOverlayRow{
					kind:   "cron",
					id:     j.ID,
					status: st,
					label:  fmt.Sprintf("%s (%s) — %s", j.ID, j.ScheduleDisplay, truncateLine(j.Prompt, 45)),
					detail: fmt.Sprintf("Job ID: %s\nSchedule: %s\nState: %s\nPrompt: %s", j.ID, j.ScheduleDisplay, j.State, j.Prompt),
				})
			}
		}
	}

	// 2. Heartbeat / loop background tasks in surface state.
	s.mu.RLock()
	if s.heartbeat != nil && s.heartbeat.prompt != "" {
		st := s.heartbeat.status
		if st == "" {
			st = "active"
		}
		rows = append(rows, agentsOverlayRow{
			kind:   "subagent",
			id:     "heartbeat",
			status: st,
			label:  fmt.Sprintf("heartbeat (every %ds) — %s", s.heartbeat.intervalSeconds, truncateLine(s.heartbeat.prompt, 40)),
			detail: fmt.Sprintf("Heartbeat every %ds\nStatus: %s\nFires: %d\nPrompt: %s", s.heartbeat.intervalSeconds, st, s.heartbeat.fireCount, s.heartbeat.prompt),
		})
	}
	if s.loop != nil && s.loop.spec.Prompt != "" {
		st := s.loop.status
		if st == "" {
			st = "active"
		}
		rows = append(rows, agentsOverlayRow{
			kind:   "subagent",
			id:     "loop",
			status: st,
			label:  fmt.Sprintf("loop (every %ds, %d ticks) — %s", s.loop.spec.IntervalSeconds, s.loop.ticks, truncateLine(s.loop.spec.Prompt, 36)),
			detail: fmt.Sprintf("Loop every %ds\nTicks: %d\nStatus: %s\nPrompt: %s", s.loop.spec.IntervalSeconds, s.loop.ticks, st, s.loop.spec.Prompt),
		})
	}
	for _, t := range s.bgTasks {
		rows = append(rows, agentsOverlayRow{
			kind:   "process",
			id:     t.ID,
			status: t.Status,
			label:  fmt.Sprintf("#%d %s — %s", t.Number, t.ID, truncateLine(t.Prompt, 40)),
			detail: fmt.Sprintf("Task #%d (%s)\nStatus: %s\nPrompt: %s", t.Number, t.ID, t.Status, t.Prompt),
		})
	}
	s.mu.RUnlock()

	if !safeHasUI(ctx) {
		if len(rows) == 0 {
			s.show(ctx, "No active subagents, background processes, or cron jobs.")
			return nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Hermes Agents & Background Jobs (%d):\n", len(rows))
		for _, r := range rows {
			fmt.Fprintf(&b, "  - [%s] %-8s %s\n", r.kind, r.status, r.label)
		}
		s.show(ctx, strings.TrimRight(b.String(), "\n"))
		return nil
	}

	comp := &agentsOverlayComponent{
		title:         fmt.Sprintf("Hermes Agents (%d)", len(rows)),
		rows:          rows,
		nativeOverlay: customFrontendCheck(ctx),
	}
	res, err := ctx.Custom(comp, sdk.RemoteOverlayOptions{
		Title:          "Agents",
		Overlay:        true,
		WidthFraction:  0.84,
		HeightFraction: 0.72,
	})
	if err == nil {
		if m, ok := res.(map[string]any); ok {
			action, _ := m["action"].(string)
			kind, _ := m["kind"].(string)
			id, _ := m["id"].(string)
			switch action {
			case "steer":
				if txt, _ := m["text"].(string); strings.TrimSpace(txt) != "" {
					return s.cmdSteer(ctx, txt)
				}
			case "stop":
				return s.handleAgentsStopAction(ctx, kind, id)
			case "pause":
				curStatus, _ := m["status"].(string)
				return s.handleAgentsPauseAction(ctx, kind, id, curStatus)
			}
		}
	}
	return nil
}

func (s *state) handleAgentsStopAction(ctx sdk.Context, kind, id string) error {
	switch kind {
	case "process":
		s.mu.Lock()
		for _, t := range s.bgTasks {
			if t.ID == id && t.Status == "running" {
				t.Status = "stopped"
			}
		}
		s.mu.Unlock()
		s.syncChromeStateWidget(ctx)
		s.show(ctx, fmt.Sprintf("Stopped background task %s.", id))
	case "subagent":
		if id == "heartbeat" {
			return s.cmdHeartbeat(ctx, "clear")
		}
		if id == "loop" {
			return s.cmdLoop(ctx, "stop")
		}
	case "cron":
		if s.paths.CronJobsFile != "" {
			store := agents.NewCronStore(s.paths.CronJobsFile)
			if _, err := store.Pause(id); err == nil {
				s.show(ctx, fmt.Sprintf("Paused cron job %s.", id))
			}
		}
	}
	return nil
}

func (s *state) handleAgentsPauseAction(ctx sdk.Context, kind, id, curStatus string) error {
	paused := strings.EqualFold(curStatus, "paused")
	switch kind {
	case "subagent":
		if id == "heartbeat" {
			if paused {
				return s.cmdHeartbeat(ctx, "resume")
			}
			return s.cmdHeartbeat(ctx, "pause")
		}
		if id == "loop" {
			if paused {
				return s.cmdLoop(ctx, "resume")
			}
			return s.cmdLoop(ctx, "pause")
		}
	case "cron":
		if s.paths.CronJobsFile != "" {
			store := agents.NewCronStore(s.paths.CronJobsFile)
			if paused {
				if _, err := store.Resume(id); err == nil {
					s.show(ctx, fmt.Sprintf("Resumed cron job %s.", id))
				}
			} else {
				if _, err := store.Pause(id); err == nil {
					s.show(ctx, fmt.Sprintf("Paused cron job %s.", id))
				}
			}
		}
	}
	return nil
}

// ── Live 3-stage Skills Hub overlay (category -> skill -> inspect/install) ───

type skillsHubComponent struct {
	categories []string
	byCategory map[string][]discoveredSkill
	stage      string // "category", "skill", "actions"
	catIdx     int
	skillIdx   int
	err        string
}

func skillsHubWindowOffset(selected, total, visible int) int {
	if total <= visible {
		return 0
	}
	off := selected - visible/2
	if maxOff := total - visible; off > maxOff {
		off = maxOff
	}
	if off < 0 {
		off = 0
	}
	return off
}

func (c *skillsHubComponent) currentCat() string {
	if c.catIdx >= 0 && c.catIdx < len(c.categories) {
		return c.categories[c.catIdx]
	}
	return ""
}

func (c *skillsHubComponent) currentSkill() (discoveredSkill, bool) {
	cat := c.currentCat()
	list := c.byCategory[cat]
	if c.skillIdx >= 0 && c.skillIdx < len(list) {
		return list[c.skillIdx], true
	}
	return discoveredSkill{}, false
}

func (c *skillsHubComponent) Render(width int) []string {
	return c.RenderNative(width)
}

func (c *skillsHubComponent) RenderPlain(width int) []string {
	if width < 40 {
		width = 40
	}
	var lines []string
	switch c.stage {
	case "category":
		lines = append(lines, "Skills Hub", "select a category")
		if len(c.categories) == 0 {
			lines = append(lines, "No skills installed yet. Type /skills browse to see the catalog, or /skills install <name>.")
			lines = append(lines, "Esc/q cancel")
		} else {
			off := skillsHubWindowOffset(c.catIdx, len(c.categories), 12)
			end := off + 12
			if end > len(c.categories) {
				end = len(c.categories)
			}
			if off > 0 {
				lines = append(lines, fmt.Sprintf(" ↑ %d more", off))
			}
			for i := off; i < end; i++ {
				cat := c.categories[i]
				prefix := "  "
				if i == c.catIdx {
					prefix = "▸ "
				}
				lines = append(lines, fmt.Sprintf("%s%d. %s · %d skills", prefix, i-off+1, cat, len(c.byCategory[cat])))
			}
			if end < len(c.categories) {
				lines = append(lines, fmt.Sprintf(" ↓ %d more", len(c.categories)-end))
			}
			lines = append(lines, "↑/↓ select · Enter open · 1-9,0 quick · Esc/q cancel")
		}
	case "skill":
		cat := c.currentCat()
		list := c.byCategory[cat]
		lines = append(lines, cat, fmt.Sprintf("%d skill(s)", len(list)))
		if len(list) == 0 {
			lines = append(lines, "no skills in this category", "Esc back · q close")
			break
		}
		off := skillsHubWindowOffset(c.skillIdx, len(list), 12)
		end := off + 12
		if end > len(list) {
			end = len(list)
		}
		if off > 0 {
			lines = append(lines, fmt.Sprintf(" ↑ %d more", off))
		}
		for i := off; i < end; i++ {
			prefix := "  "
			if i == c.skillIdx {
				prefix = "▸ "
			}
			lines = append(lines, fmt.Sprintf("%s%d. %s", prefix, i-off+1, list[i].Name))
		}
		if end < len(list) {
			lines = append(lines, fmt.Sprintf(" ↓ %d more", len(list)-end))
		}
		lines = append(lines, "↑/↓ select · Enter open · 1-9,0 quick · Esc back · q close")
	case "actions":
		sk, _ := c.currentSkill()
		lines = append(lines, sk.Name, catOrSkill(c.currentCat()))
		if sk.Description != "" {
			lines = append(lines, sk.Description)
		}
		if sk.Path != "" {
			lines = append(lines, "path: "+sk.Path)
		}
		if c.err != "" {
			lines = append(lines, "error: "+c.err)
		}
		lines = append(lines, "i reinspect · x reinstall · Enter/Esc back · q close")
	}
	return lines
}

func catOrSkill(cat string) string {
	if cat == "" {
		return "skill"
	}
	return cat
}

func (c *skillsHubComponent) quickSelect(key string) (int, bool) {
	n := 0
	switch key {
	case "0":
		n = 10
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		n = int(key[0] - '0')
	default:
		return 0, false
	}
	return n, true
}

func (c *skillsHubComponent) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	switch c.stage {
	case "category":
		switch data {
		case "\x1b", "q", "Q", "\x03":
			return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "cancel"}}, nil
		case "\x1b[A", "k":
			if c.catIdx > 0 {
				c.catIdx--
			}
		case "\x1b[B", "j":
			if c.catIdx < len(c.categories)-1 {
				c.catIdx++
			}
		case "\r", "\n":
			if len(c.categories) > 0 {
				c.stage = "skill"
				c.skillIdx = 0
			}
		default:
			if n, ok := c.quickSelect(data); ok && n <= len(c.categories) && n <= 10 {
				next := skillsHubWindowOffset(c.catIdx, len(c.categories), 12) + n - 1
				if next >= 0 && next < len(c.categories) {
					c.catIdx = next
					c.stage = "skill"
					c.skillIdx = 0
				}
			}
		}
	case "skill":
		list := c.byCategory[c.currentCat()]
		switch data {
		case "\x1b", "\x1b[D", "h", "\x7f", "\b":
			c.stage = "category"
		case "q", "Q", "\x03":
			return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "cancel"}}, nil
		case "\x1b[A", "k":
			if c.skillIdx > 0 {
				c.skillIdx--
			}
		case "\x1b[B", "j":
			if c.skillIdx < len(list)-1 {
				c.skillIdx++
			}
		case "\r", "\n":
			if len(list) > 0 {
				c.stage = "actions"
				c.err = ""
			}
		default:
			if n, ok := c.quickSelect(data); ok && n <= len(list) && n <= 10 {
				next := skillsHubWindowOffset(c.skillIdx, len(list), 12) + n - 1
				if next >= 0 && next < len(list) {
					c.skillIdx = next
					c.stage = "actions"
					c.err = ""
				}
			}
		}
	case "actions":
		sk, ok := c.currentSkill()
		switch data {
		case "\x1b", "\x1b[D", "h", "\r", "\n":
			c.stage = "skill"
			c.err = ""
		case "q", "Q", "\x03":
			return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "cancel"}}, nil
		case "i", "I":
			if ok {
				if raw, err := os.ReadFile(sk.Path); err != nil {
					c.err = err.Error()
				} else {
					fm := parseSkillFrontmatterFields(string(raw))
					c.err = ""
					if fm.Name != "" {
						sk.Name = fm.Name
					}
					if fm.Description != "" {
						sk.Description = fm.Description
					}
					list := c.byCategory[c.currentCat()]
					if c.skillIdx >= 0 && c.skillIdx < len(list) {
						list[c.skillIdx] = sk
					}
				}
			}
		case "x", "X":
			if ok {
				return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "install", "name": sk.Name, "path": sk.Path}}, nil
			}
		}
	}
	return sdk.RemoteComponentResult{}, nil
}

func groupSkillsByCategory(skills []discoveredSkill, skillsDir string) ([]string, map[string][]discoveredSkill) {
	root := skillsDir
	if resolved, err := filepath.EvalSymlinks(skillsDir); err == nil && resolved != "" {
		root = resolved
	}
	byCat := make(map[string][]discoveredSkill)
	for _, sk := range skills {
		if sk.Path != "" && skillRequiresUnavailableToolset(sk.Path) {
			continue
		}
		cat := "general"
		if sk.Path != "" && root != "" {
			cat = skillPathCategory(sk.Path, root)
		}
		byCat[cat] = append(byCat[cat], sk)
	}
	cats := make([]string, 0, len(byCat))
	for c := range byCat {
		cats = append(cats, c)
	}
	sort.Strings(cats)
	return cats, byCat
}

func openSkillsHubOverlay(ctx sdk.Context, skills []discoveredSkill, skillsDir string) (map[string]any, bool) {
	if !customFrontendCheck(ctx) {
		return nil, false
	}
	cats, byCat := groupSkillsByCategory(skills, skillsDir)

	comp := &skillsHubComponent{
		categories: cats,
		byCategory: byCat,
		stage:      "category",
	}
	raw, err := ctx.Custom(comp, sdk.RemoteOverlayOptions{
		Overlay: true,
	})
	if err != nil {
		return nil, false
	}
	if m, ok := raw.(map[string]any); ok {
		return m, true
	}
	return nil, false
}

// ── Live Sessions overlay (Live + Stored tabs, search, delete, close) ────────

type sessionsOverlayComponent struct {
	live       []sessionListItem
	stored     []sessionListItem
	model      string
	sel        int // 0 = +new, 1..len(live) = live, len(live)+1.. = stored
	draft      string
	confirmDel string
}

func (c *sessionsOverlayComponent) totalRows() int {
	return 1 + len(c.live) + len(c.stored)
}

func (c *sessionsOverlayComponent) Render(width int) []string {
	rows := make([]sessionRowPayload, 0, len(c.live)+len(c.stored))
	for i, it := range c.live {
		rows = append(rows, sessionRowPayload{
			Kind:    "live",
			ID:      it.ID,
			Current: i == 0,
			Status:  "idle",
			Model:   c.model,
			Title:   it.Title,
		})
	}
	for _, it := range c.stored {
		age := it.StartedAt
		if strings.TrimSpace(age) == "" {
			age = it.UpdatedAt
		}
		rows = append(rows, sessionRowPayload{
			Kind:         "history",
			ID:           it.ID,
			Title:        it.Title,
			Age:          relativeSessionAgeString(age),
			MessageCount: it.MessageCount,
			ConfirmDel:   c.confirmDel != "" && c.confirmDel == it.ID,
		})
	}
	return encodeHermesOverlay("sessions", sessionsOverlayPayload{
		LiveCount:      len(c.live),
		ResumableCount: len(c.stored),
		Rows:           rows,
		Selected:       c.sel,
		Draft:          c.draft,
		DraftModel:     "current/default",
	}, width)
}

func (c *sessionsOverlayComponent) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	if c.sel == 0 {
		switch data {
		case "\x1b", "\x03":
			return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "cancel"}}, nil
		case "\x12": // Ctrl+R
			return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "refresh"}}, nil
		case "\x1b[B", "j":
			if c.totalRows() > 1 {
				c.sel = 1
			}
		case "\x7f", "\b":
			if len(c.draft) > 0 {
				r := []rune(c.draft)
				c.draft = string(r[:len(r)-1])
			}
		case "\r", "\n":
			return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "new", "prompt": c.draft}}, nil
		default:
			if len(data) == 1 && data[0] >= 32 && data[0] < 127 {
				c.draft += data
			}
		}
		return sdk.RemoteComponentResult{}, nil
	}

	switch data {
	case "\x1b", "q", "Q", "\x03":
		return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "cancel"}}, nil
	case "\x12": // Ctrl+R
		return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "refresh"}}, nil
	case "\x0e": // Ctrl+N — upstream creates a new live session immediately
		return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "new"}}, nil
	case "\x1b[A", "k":
		if c.sel > 0 {
			c.sel--
			c.confirmDel = ""
		}
	case "\x1b[B", "j":
		if c.sel < c.totalRows()-1 {
			c.sel++
			c.confirmDel = ""
		}
	case "\r", "\n":
		idx := c.sel - 1
		if idx >= 0 && idx < len(c.live) {
			return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "switch", "id": c.live[idx].ID}}, nil
		}
		hIdx := idx - len(c.live)
		if hIdx >= 0 && hIdx < len(c.stored) {
			return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "inspect", "id": c.stored[hIdx].ID}}, nil
		}
	case "d", "D":
		hIdx := c.sel - 1 - len(c.live)
		if hIdx >= 0 && hIdx < len(c.stored) {
			id := c.stored[hIdx].ID
			if c.confirmDel == id {
				return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"action": "delete", "id": id}}, nil
			}
			c.confirmDel = id
		}
	}
	return sdk.RemoteComponentResult{}, nil
}

func openSessionsOverlay(ctx sdk.Context, live, stored []sessionListItem) (map[string]any, bool) {
	if !customFrontendCheck(ctx) {
		return nil, false
	}
	initSel := 0
	if len(live) > 0 {
		initSel = 1 // Upstream highlights row 1 (current live session) on open.
	}
	comp := &sessionsOverlayComponent{
		live:   live,
		stored: stored,
		model:  safeContextModel(ctx),
		sel:    initSel,
	}
	raw, err := ctx.Custom(comp, sdk.RemoteOverlayOptions{
		Overlay: true,
	})
	if err != nil {
		return nil, false
	}
	if m, ok := raw.(map[string]any); ok {
		return m, true
	}
	return nil, false
}

var _ = sessions.DefaultSessionDirs
