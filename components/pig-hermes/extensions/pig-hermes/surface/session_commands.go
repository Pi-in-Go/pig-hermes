package surface

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/memory"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/safety"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/memoryskills"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/sessions"
)

// ── /context & /ctx ──────────────────────────────────────────────────────────

func (s *state) cmdContext(ctx sdk.Context, arg string) error {
	// Upstream gateway/session_tui_reads.py:81-120 (`_context`):
	// counts by role, Model, Provider: auto, optional Context usage / Compressions,
	// rendered in the pager overlay (createSlashHandler.ts:159-163).
	rawEntries, _ := ctx.GetEntries()
	parsed := parseRawSessionEntries(rawEntries)
	var userCnt, asstCnt, toolCnt, sysCnt, total int
	for _, e := range parsed {
		switch e.Role {
		case "user":
			userCnt++
			total++
		case "assistant":
			asstCnt++
			total++
		case "tool", "toolResult":
			toolCnt++
			total++
		case "system":
			sysCnt++
			total++
		}
	}

	var lines []string
	if total == 0 {
		lines = append(lines, "Conversation is empty (no messages yet).")
	} else {
		lines = append(lines, fmt.Sprintf("Conversation: %d messages", total))
	}
	lines = append(lines, fmt.Sprintf("  user: %d, assistant: %d, tool: %d, system: %d", userCnt, asstCnt, toolCnt, sysCnt))
	model := ""
	if info, err := ctx.GetModelInfo(); err == nil && info != nil {
		model = strings.TrimSpace(info.ID)
	}
	if model == "" && s.cfg != nil {
		model = strings.TrimSpace(s.cfg.Model)
	}
	if model != "" {
		lines = append(lines, "Model: "+model)
	}
	lines = append(lines, "Provider: auto")
	if cu, err := ctx.GetContextUsage(); err == nil && cu != nil && cu.Tokens != nil && *cu.Tokens > 0 {
		if cu.ContextWindow > 0 {
			pct := float64(*cu.Tokens) / float64(cu.ContextWindow) * 100.0
			lines = append(lines, fmt.Sprintf("Context usage: %s / %s tokens (%.1f%%)",
				formatCommaInt(*cu.Tokens), formatCommaInt(cu.ContextWindow), pct))
		} else {
			lines = append(lines, fmt.Sprintf("Context usage: %s tokens", formatCommaInt(*cu.Tokens)))
		}
	}
	s.mu.RLock()
	cmp := s.compressions
	s.mu.RUnlock()
	if cmp > 0 {
		lines = append(lines, fmt.Sprintf("Compressions: %s", formatCommaInt(cmp)))
	}
	if strings.EqualFold(strings.TrimSpace(arg), "all") || strings.EqualFold(strings.TrimSpace(arg), "full") || strings.EqualFold(strings.TrimSpace(arg), "details") {
		cwd := strings.TrimSpace(ctx.Cwd())
		entries := memoryskills.BuildContextManifest(cwd, s.paths)
		_, memChars, memLimit, _ := s.memStore.ReadLive(memory.TargetMemory)
		_, userChars, userLimit, _ := s.memStore.ReadLive(memory.TargetUser)
		lines = append(lines, "", "Context files:")
		for _, l := range strings.Split(memoryskills.RenderContextManifest(entries), "\n") {
			lines = append(lines, "  "+l)
		}
		lines = append(lines, "",
			fmt.Sprintf("Memory: MEMORY.md %d/%d chars (%d%%), USER.md %d/%d chars (%d%%)",
				memChars, memLimit, calcPercent(memChars, memLimit),
				userChars, userLimit, calcPercent(userChars, userLimit)))
	}
	if openHermesPagerOverlay(ctx, "Context", lines, 0, 0) {
		return nil
	}
	s.show(ctx, strings.Join(lines, "\n"))
	return nil
}

func formatCommaInt(n int) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
	}
	for i := rem; i < len(s); i += 3 {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

// ── /sessions [query] ────────────────────────────────────────────────────────

type sessionListItem struct {
	ID           string
	Title        string
	Source       string // "pig" or "hermes"
	MessageCount int
	StartedAt    string // display age (upstream picker uses started_at)
	UpdatedAt    string
	SortKey      string
}

func (s *state) cmdSessions(ctx sdk.Context, args string) error {
	query := strings.TrimSpace(args)
	lower := strings.ToLower(query)
	if lower == "list" || lower == "ls" || lower == "browse" {
		query = ""
	}

	activeFile := ""
	if sf, err := ctx.GetSessionFile(); err == nil && sf != nil {
		activeFile = *sf
	}
	pigDirs := sessions.DefaultSessionDirs(activeFile)

	// Collect PiG JSONL sessions.
	pigResp := sessions.ExecuteSearch(pigDirs, sessions.SearchParams{
		Query: query,
		Limit: 20,
		Sort:  "newest",
	})

	// Collect upstream Hermes state.db sessions (read-only).
	// Respect HERMES_HOME / s.paths.Home strictly; only fall back to ~/.hermes
	// when neither HERMES_HOME nor s.paths.Home is set.
	var stateDBs []string
	seenDB := make(map[string]bool)
	addDB := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		if seenDB[clean] {
			return
		}
		if info, err := os.Stat(clean); err == nil && !info.IsDir() {
			seenDB[clean] = true
			stateDBs = append(stateDBs, clean)
		}
	}
	if envHome := strings.TrimSpace(os.Getenv("HERMES_HOME")); envHome != "" {
		addDB(filepath.Join(envHome, "state.db"))
	}
	if s.paths.Home != "" {
		addDB(filepath.Join(s.paths.Home, "state.db"))
	}
	if s.paths.RootHome != "" {
		addDB(filepath.Join(s.paths.RootHome, "state.db"))
	}
	if len(stateDBs) == 0 && strings.TrimSpace(os.Getenv("HERMES_HOME")) == "" && s.paths.Home == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			addDB(filepath.Join(home, ".hermes", "state.db"))
		}
	}
	var hermesResp sessions.SearchResponse
	if len(stateDBs) > 0 {
		hermesResp = sessions.ExecuteSearch(nil, sessions.SearchParams{
			Query:        query,
			Limit:        20,
			Sort:         "newest",
			StateDBPaths: stateDBs,
		})
	}

	seenID := make(map[string]bool)
	var items []sessionListItem

	appendResp := func(resp sessions.SearchResponse, source string) {
		if resp.Mode == "browse" {
			for _, sess := range resp.Sessions {
				if sess.SessionID == "" || seenID[sess.SessionID] {
					continue
				}
				seenID[sess.SessionID] = true
				title := strings.TrimSpace(sess.Title)
				if title == "" {
					title = strings.TrimSpace(sess.Preview)
				}
				if title == "" {
					title = "(untitled)"
				}
				ts := sess.UpdatedAt
				if ts == "" {
					ts = sess.When
				}
				items = append(items, sessionListItem{
					ID:           sess.SessionID,
					Title:        truncateLine(title, 60),
					Source:       source,
					MessageCount: sess.MessageCount,
					StartedAt:    sess.When,
					UpdatedAt:    ts,
					SortKey:      ts,
				})
			}
			return
		}
		for _, hit := range resp.Results {
			if hit.SessionID == "" || seenID[hit.SessionID] {
				continue
			}
			seenID[hit.SessionID] = true
			title := strings.TrimSpace(hit.Title)
			if title == "" {
				title = strings.TrimSpace(hit.Snippet)
			}
			if title == "" {
				title = "(untitled)"
			}
			ts := hit.When
			if ts == "" {
				ts = hit.Timestamp
			}
			items = append(items, sessionListItem{
				ID:           hit.SessionID,
				Title:        truncateLine(title, 60),
				Source:       source,
				MessageCount: hit.TotalMessages,
				StartedAt:    hit.When,
				UpdatedAt:    ts,
				SortKey:      ts,
			})
		}
	}

	appendResp(pigResp, "pig")
	appendResp(hermesResp, "hermes")

	sort.Slice(items, func(i, j int) bool {
		if items[i].SortKey != items[j].SortKey {
			return items[i].SortKey > items[j].SortKey
		}
		return items[i].ID < items[j].ID
	})
	if len(items) > 20 {
		items = items[:20]
	}

	// Interactive Live/Stored Sessions Overlay when invoked bare (`/sessions`) with UI,
	// matching upstream where `/sessions` always shows the live session even with 0 stored sessions.
	if strings.TrimSpace(args) == "" && safeHasUI(ctx) {
		var live []sessionListItem
		if curID, err := ctx.GetSessionID(); err == nil && strings.TrimSpace(curID) != "" {
			live = append(live, sessionListItem{
				ID:     curID,
				Title:  nonEmptyOr(strings.TrimSpace(ctx.SessionName()), "(untitled)"),
				Source: "live",
			})
		}
		if picked, ok := openSessionsOverlay(ctx, live, items); ok {
			action, _ := picked["action"].(string)
			if action == "cancel" {
				no := false
				_ = ctx.SendMessage(statusMessageType, "HERMES:SLASH_ECHO_ONLY", true, sdk.SendMessageOptions{TriggerTurn: &no})
				return nil
			}
			if action == "refresh" {
				return s.cmdSessions(ctx, "")
			}
			id, _ := picked["id"].(string)
			if action == "new" {
				_, _ = ctx.NewSession(nil)
				if prompt, _ := picked["prompt"].(string); strings.TrimSpace(prompt) != "" {
					_ = ctx.SendUserMessage(strings.TrimSpace(prompt), "")
				}
				return nil
			}
			for _, it := range items {
				if it.ID == id {
					if action == "delete" {
						if it.Source == "hermes" {
							s.show(ctx, fmt.Sprintf("Session %s is read-only from Hermes state.db (not modified).", it.ID))
						} else {
							s.show(ctx, fmt.Sprintf("Session %s marked for deletion (use `pig-hermes sessions prune` to remove from disk).", it.ID))
						}
						return nil
					}
					if it.Source == "hermes" {
						if err := s.importAndResumeHermesSession(ctx, stateDBs, it.ID); err == nil {
							return nil
						}
					} else if it.Source == "pig" {
						if path := findPigSessionFile(pigDirs, it.ID); path != "" {
							if res, err := ctx.SwitchSession(path, nil); err == nil && !res.Cancelled {
								s.show(ctx, fmt.Sprintf("Resumed session %s (%s).", it.ID, it.Title))
								return nil
							}
						}
					}
					s.show(ctx, fmt.Sprintf("Session %s [%s]\n  Title   : %s\n  Messages: %d\n  Updated : %s\n\nResume with `/resume` or `pig-hermes --resume %s`.", it.ID, it.Source, it.Title, it.MessageCount, it.UpdatedAt, it.ID))
					return nil
				}
			}
			return nil
		}
	}

	if len(items) == 0 {
		if query != "" {
			s.show(ctx, fmt.Sprintf("No sessions matched %q.", query))
		} else {
			s.show(ctx, "No saved sessions found.")
		}
		return nil
	}
	var b strings.Builder
	if query != "" {
		fmt.Fprintf(&b, "Sessions matching %q (%d):\n", query, len(items))
	} else {
		fmt.Fprintf(&b, "Recent Sessions (%d):\n", len(items))
	}
	for _, it := range items {
		fmt.Fprintf(&b, "  - %-16s [%s]  %3d msgs  %s\n", it.ID, it.Source, it.MessageCount, it.Title)
	}
	b.WriteString("\nResume with PiG /resume (or `hermes --resume <id>` / `session_search(session_id=...)`).")
	s.show(ctx, b.String())
	return nil
}

// importAndResumeHermesSession reads a stored session from upstream Hermes's
// state.db (read-only) and imports its messages into a new PiG piglet session
// via ctx.NewSession setup callback. Nothing is written to the Hermes home.
func (s *state) importAndResumeHermesSession(ctx sdk.Context, stateDBs []string, sessionID string) error {
	ps := sessions.LoadStateDBSession(stateDBs, sessionID)
	if ps == nil {
		return fmt.Errorf("hermes session %q not found", sessionID)
	}
	title := strings.TrimSpace(ps.Title)
	if title == "" {
		title = fmt.Sprintf("Resumed %s", ps.ID)
	}
	res, err := ctx.NewSession(map[string]any{
		"setup": sdk.SetupFunc(func(sm sdk.SetupSessionManager) error {
			if title != "" {
				_, _ = sm.AppendSessionInfo(title)
			}
			_, _ = sm.AppendCustomEntry("hermes:imported_session", map[string]any{
				"source":            "hermes_state_db",
				"hermes_session_id": ps.ID,
				"model":             ps.Model,
				"message_count":     len(ps.Messages),
			})
			for _, m := range ps.Messages {
				ts := m.Timestamp.UnixMilli()
				if m.Timestamp.IsZero() {
					ts = time.Now().UnixMilli()
				}
				switch m.Role {
				case "user":
					_, _ = sm.AppendMessage(map[string]any{
						"role":      "user",
						"content":   m.Content,
						"timestamp": ts,
					})
				case "assistant":
					content := make([]map[string]any, 0, 1+len(m.ToolCalls))
					if strings.TrimSpace(m.Content) != "" {
						content = append(content, map[string]any{
							"type": "text",
							"text": m.Content,
						})
					}
					for _, tc := range m.ToolCalls {
						var args any = map[string]any{}
						if strings.TrimSpace(tc.Arguments) != "" {
							var parsed any
							if json.Unmarshal([]byte(tc.Arguments), &parsed) == nil {
								args = parsed
							}
						}
						content = append(content, map[string]any{
							"type":      "toolCall",
							"id":        tc.ID,
							"name":      tc.Name,
							"arguments": args,
						})
					}
					if len(content) == 0 {
						continue
					}
					_, _ = sm.AppendMessage(map[string]any{
						"role":      "assistant",
						"content":   content,
						"timestamp": ts,
					})
				case "tool":
					_, _ = sm.AppendMessage(map[string]any{
						"role":       "toolResult",
						"toolCallId": m.ToolCallID,
						"toolName":   m.ToolName,
						"content": []map[string]any{
							{"type": "text", "text": m.Content},
						},
						"isError":   m.IsError,
						"timestamp": ts,
					})
				}
			}
			return nil
		}),
	})
	if err != nil {
		return err
	}
	if res.Cancelled {
		return fmt.Errorf("session import cancelled")
	}
	s.show(ctx, fmt.Sprintf("Resumed Hermes session %s (%d msgs) into a new piglet session.", ps.ID, len(ps.Messages)))
	return nil
}

func findPigSessionFile(dirs []string, sessionID string) string {
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			if strings.Contains(e.Name(), sessionID) {
				return filepath.Join(d, e.Name())
			}
		}
	}
	return ""
}

// ── /save <md|json> [path] ───────────────────────────────────────────────────

type exportedEntry struct {
	ID        string `json:"id,omitempty"`
	ParentID  string `json:"parent_id,omitempty"`
	Type      string `json:"type"`
	Role      string `json:"role,omitempty"`
	Timestamp string `json:"timestamp,omitempty"`
	Content   string `json:"content,omitempty"`
}

func (s *state) cmdSave(ctx sdk.Context, args string) error {
	rawEntries, err := ctx.GetEntries()
	if err != nil {
		s.show(ctx, fmt.Sprintf("Failed to read session entries: %v", err))
		return nil
	}
	parsed := parseRawSessionEntries(rawEntries)
	hasConv := false
	for _, e := range parsed {
		if e.Role == "user" || e.Role == "assistant" {
			hasConv = true
			break
		}
	}
	if !hasConv {
		s.show(ctx, "no conversation yet")
		return nil
	}
	fields := strings.Fields(strings.TrimSpace(args))
	if len(fields) == 0 {
		fields = []string{"json"}
	}

	format := strings.ToLower(fields[0])
	switch format {
	case "md", "markdown":
		format = "md"
	case "json":
		format = "json"
	default:
		s.show(ctx, fmt.Sprintf("Unsupported export format %q. Usage: /save <md|json> [path]", fields[0]))
		return nil
	}

	rawEntries, err = ctx.GetEntries()
	if err != nil {
		s.show(ctx, fmt.Sprintf("Failed to read session entries: %v", err))
		return nil
	}

	var outPath string
	if len(fields) > 1 {
		outPath = strings.TrimSpace(strings.Join(fields[1:], " "))
		if !filepath.IsAbs(outPath) {
			if cwd := strings.TrimSpace(ctx.Cwd()); cwd != "" {
				outPath = filepath.Join(cwd, outPath)
			}
		}
	} else {
		ts := time.Now().UTC().Format("20060102-150405")
		outPath = filepath.Join(s.paths.Home, "exports", fmt.Sprintf("session-%s.%s", ts, format))
	}

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		s.show(ctx, fmt.Sprintf("Failed to create export directory: %v", err))
		return nil
	}

	parsed = parseRawSessionEntries(rawEntries)
	sessionID, _ := ctx.GetSessionID()

	var payload []byte
	if format == "json" {
		rawDoc := map[string]any{
			"session_id":  sessionID,
			"exported_at": time.Now().UTC().Format(time.RFC3339),
			"count":       len(parsed),
			"entries":     parsed,
		}
		// Round-trip through JSON into generic maps/slices so safety.RedactStructured
		// scrubs every string leaf fail-closed before writing to disk.
		var generic any
		if b, merr := json.Marshal(rawDoc); merr == nil {
			_ = json.Unmarshal(b, &generic)
		}
		doc := safety.RedactStructured(generic)
		payload, err = json.MarshalIndent(doc, "", "  ")
		if err != nil {
			s.show(ctx, fmt.Sprintf("Failed to encode JSON export: %v", err))
			return nil
		}
		payload = append(payload, '\n')
	} else {
		payload = []byte(safety.RedactForEgress(renderEntriesMarkdown(sessionID, parsed), false, true))
	}
	if err := os.WriteFile(outPath, payload, 0o600); err != nil {
		s.show(ctx, fmt.Sprintf("Failed to write export %s: %v", outPath, err))
		return nil
	}

	s.show(ctx, fmt.Sprintf("Saved %d session entries as %s to %s", len(parsed), format, outPath))
	return nil
}

// ── /retry ───────────────────────────────────────────────────────────────────

func (s *state) cmdRetry(ctx sdk.Context, _ string) error {
	rawEntries, err := ctx.GetEntries()
	if err != nil {
		s.show(ctx, fmt.Sprintf("Failed to read session entries: %v", err))
		return nil
	}
	parsed := parseRawSessionEntries(rawEntries)

	lastUser := ""
	for i := len(parsed) - 1; i >= 0; i-- {
		if parsed[i].Role == "user" && strings.TrimSpace(parsed[i].Content) != "" {
			lastUser = parsed[i].Content
			break
		}
	}
	if lastUser == "" {
		s.show(ctx, "nothing to retry")
		return nil
	}

	if err := ctx.SendUserMessage(lastUser, ""); err != nil {
		s.show(ctx, fmt.Sprintf("Failed to retry last user message: %v", err))
		return nil
	}
	return nil
}

// ── /undo [N] ────────────────────────────────────────────────────────────────

func (s *state) cmdUndo(ctx sdk.Context, args string) error {
	turnsToUndo := 1
	if trimmed := strings.TrimSpace(args); trimmed != "" {
		n, err := strconv.Atoi(trimmed)
		if err != nil || n < 1 {
			s.show(ctx, "Usage: /undo [N] (where N >= 1)")
			return nil
		}
		turnsToUndo = n
	}

	rawEntries, err := ctx.GetEntries()
	if err != nil {
		s.show(ctx, fmt.Sprintf("Failed to read session entries: %v", err))
		return nil
	}
	parsed := parseRawSessionEntries(rawEntries)

	var userIndices []int
	for i, e := range parsed {
		if e.Role == "user" {
			userIndices = append(userIndices, i)
		}
	}
	if len(userIndices) == 0 {
		s.show(ctx, "nothing to undo")
		return nil
	}

	if turnsToUndo > len(userIndices) {
		turnsToUndo = len(userIndices)
	}
	cutIdx := userIndices[len(userIndices)-turnsToUndo]
	targetEntry := parsed[cutIdx]

	// Determine the parent entry ID before the undone user turn.
	targetID := strings.TrimSpace(targetEntry.ParentID)
	if targetID == "" && cutIdx > 0 {
		targetID = strings.TrimSpace(parsed[cutIdx-1].ID)
	}

	if targetID != "" {
		res, navErr := ctx.NavigateTree(targetID, nil)
		if navErr == nil {
			if res.Cancelled {
				s.show(ctx, "Undo cancelled.")
				return nil
			}
			s.show(ctx, fmt.Sprintf("Undid %d turn(s) — navigated to entry %s.", turnsToUndo, targetID))
			return nil
		}
		s.show(ctx, fmt.Sprintf("Could not rewind automatically (%v). Last user turn was %q (entry %s); use PiG's /tree command to select an earlier branch point.",
			navErr, truncateLine(targetEntry.Content, 60), targetEntry.ID))
		return nil
	}

	s.show(ctx, fmt.Sprintf("Last user turn (%q) is the first turn in the session (no earlier parent entry). Use /new to start fresh or /tree to inspect branches.",
		truncateLine(targetEntry.Content, 60)))
	return nil
}

// ── Session Entry Parsing & Markdown Formatting Helpers ──────────────────────

func parseRawSessionEntries(rawEntries []json.RawMessage) []exportedEntry {
	out := make([]exportedEntry, 0, len(rawEntries))
	for _, raw := range rawEntries {
		var envelope struct {
			ID        string          `json:"id"`
			ParentID  string          `json:"parentId"`
			Type      string          `json:"type"`
			Timestamp string          `json:"timestamp"`
			Role      string          `json:"role"`
			Content   json.RawMessage `json:"content"`
			Summary   string          `json:"summary"`
			Message   json.RawMessage `json:"message"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			continue
		}

		e := exportedEntry{
			ID:        envelope.ID,
			ParentID:  envelope.ParentID,
			Type:      envelope.Type,
			Timestamp: envelope.Timestamp,
			Role:      strings.ToLower(strings.TrimSpace(envelope.Role)),
		}

		if len(envelope.Message) > 0 && envelope.Message[0] == '{' {
			var msg struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			}
			if json.Unmarshal(envelope.Message, &msg) == nil {
				if msg.Role != "" {
					e.Role = strings.ToLower(strings.TrimSpace(msg.Role))
				}
				e.Content = extractEntryText(msg.Content)
			}
		} else {
			e.Content = extractEntryText(envelope.Content)
			if e.Content == "" {
				e.Content = envelope.Summary
			}
		}

		out = append(out, e)
	}
	return out
}

func extractEntryText(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
		return ""
	}
	if trimmed[0] == '[' {
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &blocks) == nil {
			var parts []string
			for _, blk := range blocks {
				if blk.Text != "" {
					parts = append(parts, blk.Text)
				}
			}
			return strings.Join(parts, "\n")
		}
	}
	return ""
}

func renderEntriesMarkdown(sessionID string, entries []exportedEntry) string {
	var b strings.Builder
	title := "Hermes Session Export"
	if sessionID != "" {
		title += " — " + sessionID
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	fmt.Fprintf(&b, "_Exported %s_\n\n", time.Now().UTC().Format(time.RFC3339))

	if len(entries) == 0 {
		b.WriteString("_(no entries)_\n")
		return b.String()
	}

	for _, e := range entries {
		heading := e.Role
		if heading == "" {
			heading = e.Type
		}
		if heading == "" {
			heading = "entry"
		}
		heading = strings.ToUpper(heading[:1]) + heading[1:]
		if e.Timestamp != "" {
			fmt.Fprintf(&b, "## %s (%s)\n\n", heading, e.Timestamp)
		} else {
			fmt.Fprintf(&b, "## %s\n\n", heading)
		}
		if strings.TrimSpace(e.Content) != "" {
			b.WriteString(strings.TrimSpace(e.Content))
			b.WriteString("\n\n")
		} else {
			b.WriteString("_(empty)_\n\n")
		}
	}
	return b.String()
}
