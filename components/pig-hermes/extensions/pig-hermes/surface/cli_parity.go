package surface

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/sessions"
)

// ── Enhanced `hermes sessions` actions (prune, archive, browse, export formats) ──

func runSessionsBrowse(p paths.ProfilePaths, args []string, out, errOut io.Writer) int {
	query := ""
	limit := 30
	sourceFilter := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--limit", "-n":
			if i+1 >= len(args) {
				fmt.Fprintln(errOut, "sessions browse: --limit requires a number")
				return 1
			}
			i++
			if n, err := strconv.Atoi(args[i]); err == nil && n > 0 {
				limit = n
			}
		case "--source":
			if i+1 >= len(args) {
				fmt.Fprintln(errOut, "sessions browse: --source requires a value")
				return 1
			}
			i++
			sourceFilter = strings.ToLower(strings.TrimSpace(args[i]))
		case "--query", "-q":
			if i+1 >= len(args) {
				fmt.Fprintln(errOut, "sessions browse: --query requires a value")
				return 1
			}
			i++
			query = strings.ToLower(strings.TrimSpace(args[i]))
		default:
			if !strings.HasPrefix(args[i], "-") && query == "" {
				query = strings.ToLower(strings.TrimSpace(args[i]))
			}
		}
	}

	recs, _ := collectAllSessions(p)
	var matches []cliSessionRecord
	for _, r := range recs {
		if sourceFilter != "" && strings.ToLower(r.Source) != sourceFilter {
			continue
		}
		if query != "" {
			if !strings.Contains(strings.ToLower(r.Title), query) &&
				!strings.Contains(strings.ToLower(r.ID), query) &&
				!strings.Contains(strings.ToLower(r.Model), query) {
				continue
			}
		}
		matches = append(matches, r)
	}
	if len(matches) == 0 {
		fmt.Fprintln(out, "No matching sessions found.")
		return 0
	}
	if len(matches) > limit {
		matches = matches[:limit]
	}

	fmt.Fprintf(out, "Hermes Sessions (%d shown)\n", len(matches))
	fmt.Fprintf(out, "%-4s %-34s %-16s %-8s %5s  %s\n", "#", "Title", "Last Active", "Source", "Msgs", "ID")
	fmt.Fprintf(out, "%-4s %-34s %-16s %-8s %5s  %s\n", "---", "----------------------------------", "----------------", "--------", "-----", "--")
	for i, r := range matches {
		title := r.Title
		if r.Pinned {
			title = "★ " + title
		}
		when := "-"
		if !r.UpdatedAt.IsZero() {
			when = r.UpdatedAt.UTC().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(out, "%-4d %-34s %-16s %-8s %5d  %s\n", i+1, truncateCol(title, 34), when, r.Source, len(r.Messages), r.ID)
	}
	fmt.Fprintln(out, "\nResume with: hermes --resume <id>  |  Export with: hermes sessions export <id> --format md|qmd|json|jsonl|html|trace")
	return 0
}

func runSessionsPruneOrArchive(p paths.ProfilePaths, args []string, archiveOnly bool, out, errOut io.Writer) int {
	cmdName := "prune"
	if archiveOnly {
		cmdName = "archive"
	}

	var (
		olderThanDays int
		sourceFilter  string
		modelFilter   string
		maxMsgs       = -1
		includePinned bool
		dryRun        bool
		yes           bool
	)
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--older-than":
			if i+1 >= len(args) {
				fmt.Fprintf(errOut, "sessions %s: --older-than requires days (e.g. 30 or 30d)\n", cmdName)
				return 1
			}
			i++
			v := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(args[i])), "d")
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				fmt.Fprintf(errOut, "sessions %s: invalid --older-than %q\n", cmdName, args[i])
				return 1
			}
			olderThanDays = n
		case "--source":
			if i+1 >= len(args) {
				fmt.Fprintf(errOut, "sessions %s: --source requires a value\n", cmdName)
				return 1
			}
			i++
			sourceFilter = strings.ToLower(strings.TrimSpace(args[i]))
		case "--model":
			if i+1 >= len(args) {
				fmt.Fprintf(errOut, "sessions %s: --model requires a value\n", cmdName)
				return 1
			}
			i++
			modelFilter = strings.ToLower(strings.TrimSpace(args[i]))
		case "--max-messages":
			if i+1 >= len(args) {
				fmt.Fprintf(errOut, "sessions %s: --max-messages requires a number\n", cmdName)
				return 1
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 0 {
				fmt.Fprintf(errOut, "sessions %s: invalid --max-messages %q\n", cmdName, args[i])
				return 1
			}
			maxMsgs = n
		case "--include-pinned":
			includePinned = true
		case "--dry-run":
			dryRun = true
		case "--yes", "-y":
			yes = true
		default:
			fmt.Fprintf(errOut, "sessions %s: unknown flag %q\n", cmdName, args[i])
			return 1
		}
	}

	// Default older-than is 30d when no other filter is specified (matches upstream prune default).
	if olderThanDays == 0 && sourceFilter == "" && modelFilter == "" && maxMsgs < 0 {
		olderThanDays = 30
	}

	cutoff := time.Now().UTC().Add(-time.Duration(olderThanDays) * 24 * time.Hour)
	recs, _ := collectAllSessions(p)
	var matched []cliSessionRecord
	for _, r := range recs {
		if r.Pinned && !includePinned {
			continue
		}
		if olderThanDays > 0 && !r.UpdatedAt.IsZero() && r.UpdatedAt.After(cutoff) {
			continue
		}
		if sourceFilter != "" && strings.ToLower(r.Source) != sourceFilter {
			continue
		}
		if modelFilter != "" && !strings.Contains(strings.ToLower(r.Model), modelFilter) {
			continue
		}
		if maxMsgs >= 0 && len(r.Messages) > maxMsgs {
			continue
		}
		matched = append(matched, r)
	}

	if len(matched) == 0 {
		fmt.Fprintf(out, "No sessions matched %s criteria.\n", cmdName)
		return 0
	}

	if dryRun || !yes {
		verb := "Would prune"
		if archiveOnly {
			verb = "Would archive"
		}
		fmt.Fprintf(out, "%s %d session(s) (pass --yes to apply):\n", verb, len(matched))
		for _, r := range matched {
			fmt.Fprintf(out, "  - %s  %-10s  %s\n", r.ID, r.Source, truncateCol(r.Title, 40))
		}
		return 0
	}

	meta := loadSessionMeta(p)
	count := 0
	for _, r := range matched {
		if archiveOnly {
			meta.Deleted[r.ID] = true
			count++
			continue
		}
		if !r.IsStateDB && r.FilePath != "" {
			if err := os.Remove(r.FilePath); err == nil || os.IsNotExist(err) {
				count++
			}
		} else {
			meta.Deleted[r.ID] = true
			count++
		}
		delete(meta.Pinned, r.ID)
		delete(meta.Renamed, r.ID)
	}
	if err := saveSessionMeta(p, meta); err != nil {
		fmt.Fprintf(errOut, "sessions %s: %v\n", cmdName, err)
		return 1
	}
	if archiveOnly {
		fmt.Fprintf(out, "✓ Archived %d session(s).\n", count)
	} else {
		fmt.Fprintf(out, "✓ Pruned %d session(s).\n", count)
	}
	return 0
}

// formatSessionExport renders a session record in md, qmd, json, jsonl, html, or trace format,
// optionally filtered to user-prompts only (`only == "user-prompts"`).
func formatSessionExport(target *cliSessionRecord, format, only string) ([]byte, error) {
	msgs := target.Messages
	if strings.EqualFold(strings.TrimSpace(only), "user-prompts") {
		var filtered []sessions.SessionMessage
		for _, m := range msgs {
			if strings.EqualFold(m.Role, "user") {
				filtered = append(filtered, m)
			}
		}
		msgs = filtered
	}

	switch format {
	case "json":
		obj := map[string]any{
			"id":         target.ID,
			"title":      target.Title,
			"source":     target.Source,
			"model":      target.Model,
			"started_at": target.StartedAt.UTC().Format(time.RFC3339),
			"updated_at": target.UpdatedAt.UTC().Format(time.RFC3339),
			"messages":   msgs,
		}
		data, err := json.MarshalIndent(obj, "", "  ")
		if err != nil {
			return nil, err
		}
		return append(data, '\n'), nil

	case "jsonl":
		var b strings.Builder
		header, _ := json.Marshal(map[string]any{
			"type":       "session",
			"id":         target.ID,
			"title":      target.Title,
			"source":     target.Source,
			"model":      target.Model,
			"started_at": target.StartedAt.UTC().Format(time.RFC3339),
			"updated_at": target.UpdatedAt.UTC().Format(time.RFC3339),
		})
		b.Write(header)
		b.WriteByte('\n')
		for _, m := range msgs {
			row, _ := json.Marshal(map[string]any{
				"type":      "message",
				"role":      m.Role,
				"content":   m.Content,
				"timestamp": m.Timestamp,
			})
			b.Write(row)
			b.WriteByte('\n')
		}
		return []byte(b.String()), nil

	case "trace":
		// Claude Code / Hermes trace JSONL format (one JSON object per turn).
		var b strings.Builder
		for i, m := range msgs {
			row, _ := json.Marshal(map[string]any{
				"sessionId": target.ID,
				"index":     i,
				"type":      m.Role,
				"message": map[string]any{
					"role":    m.Role,
					"content": m.Content,
				},
				"timestamp": m.Timestamp,
			})
			b.Write(row)
			b.WriteByte('\n')
		}
		return []byte(b.String()), nil

	case "html":
		var b strings.Builder
		b.WriteString("<!DOCTYPE html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n")
		fmt.Fprintf(&b, "<title>%s</title>\n", html.EscapeString(target.Title))
		b.WriteString("<style>body{font-family:system-ui,sans-serif;max-width:900px;margin:2rem auto;padding:0 1rem;background:#12121a;color:#f5f0dc}header{border-bottom:1px solid #cd7f32;padding-bottom:1rem;margin-bottom:1.5rem}.msg{margin:1rem 0;padding:1rem;border-radius:8px;background:#1a1a2e}.role{font-weight:700;color:#ffd700;margin-bottom:.4rem;text-transform:uppercase;font-size:.8rem}pre{white-space:pre-wrap;font-family:inherit;margin:0}</style>\n")
		b.WriteString("</head>\n<body>\n<header>\n")
		fmt.Fprintf(&b, "<h1>%s</h1>\n", html.EscapeString(target.Title))
		fmt.Fprintf(&b, "<p>Session: <code>%s</code> · Source: %s", html.EscapeString(target.ID), html.EscapeString(target.Source))
		if target.Model != "" {
			fmt.Fprintf(&b, " · Model: <code>%s</code>", html.EscapeString(target.Model))
		}
		b.WriteString("</p>\n</header>\n<main>\n")
		for _, m := range msgs {
			fmt.Fprintf(&b, "<section class=\"msg\"><div class=\"role\">%s</div><pre>%s</pre></section>\n",
				html.EscapeString(m.Role), html.EscapeString(m.Content))
		}
		b.WriteString("</main>\n</body>\n</html>\n")
		return []byte(b.String()), nil

	case "qmd":
		var b strings.Builder
		b.WriteString("---\n")
		fmt.Fprintf(&b, "title: %q\n", target.Title)
		fmt.Fprintf(&b, "session_id: %q\n", target.ID)
		fmt.Fprintf(&b, "source: %q\n", target.Source)
		if target.Model != "" {
			fmt.Fprintf(&b, "model: %q\n", target.Model)
		}
		fmt.Fprintf(&b, "date: %q\n", target.UpdatedAt.UTC().Format(time.RFC3339))
		b.WriteString("format: html\n---\n\n")
		for _, m := range msgs {
			fmt.Fprintf(&b, "### %s\n\n%s\n\n", strings.ToUpper(m.Role), m.Content)
		}
		return []byte(b.String()), nil

	default: // "md"
		var b strings.Builder
		fmt.Fprintf(&b, "# %s\n\n", target.Title)
		fmt.Fprintf(&b, "- **Session ID:** %s\n", target.ID)
		fmt.Fprintf(&b, "- **Source:** %s\n", target.Source)
		if target.Model != "" {
			fmt.Fprintf(&b, "- **Model:** %s\n", target.Model)
		}
		fmt.Fprintf(&b, "- **Updated:** %s\n\n", target.UpdatedAt.UTC().Format(time.RFC3339))
		for _, m := range msgs {
			fmt.Fprintf(&b, "### %s\n\n%s\n\n", strings.ToUpper(m.Role), m.Content)
		}
		return []byte(b.String()), nil
	}
}

// ── Enhanced `hermes doctor` diagnostic checks ───────────────────────────────

// runExtendedDoctorChecks executes upstream hermes_cli/doctor.py checks beyond
// the basic config/memories/skills/cron checks.
func runExtendedDoctorChecks(p paths.ProfilePaths, cfg *config.Config, out io.Writer) int {
	exitCode := 0

	// .env file presence & permissions check (0600 recommended).
	if info, err := os.Stat(p.EnvFile); err == nil {
		perm := info.Mode().Perm()
		if perm&0o077 != 0 {
			fmt.Fprintf(out, "  [WARN] env file permissions too broad (%04o): %s (recommend chmod 600)\n", perm, p.EnvFile)
		} else {
			fmt.Fprintf(out, "  [OK]   env file: %s (mode %04o)\n", p.EnvFile, perm)
		}
	} else {
		fmt.Fprintf(out, "  [INFO] env file: %s (not found)\n", p.EnvFile)
	}

	// state.db check.
	stateDB := filepath.Join(p.Home, "state.db")
	if info, err := os.Stat(stateDB); err == nil {
		fmt.Fprintf(out, "  [OK]   state.db: %s (%s)\n", stateDB, humanBytes(info.Size()))
	} else {
		fmt.Fprintf(out, "  [INFO] state.db: %s (not initialized)\n", stateDB)
	}

	// Checkpoint store check.
	cpDir := filepath.Join(p.Home, "checkpoints")
	if entries, err := os.ReadDir(cpDir); err == nil {
		fmt.Fprintf(out, "  [OK]   checkpoint store: %s (%d entries)\n", cpDir, len(entries))
	} else {
		fmt.Fprintf(out, "  [INFO] checkpoint store: %s (none)\n", cpDir)
	}

	// Profiles check.
	profNames := listProfileNames(p)
	fmt.Fprintf(out, "  [OK]   profiles: %d (%s)\n", len(profNames), strings.Join(profNames, ", "))

	// Skins directory check (custom YAML skins).
	userSkins := LoadUserSkins(p.Home)
	if len(userSkins) > 0 {
		fmt.Fprintf(out, "  [OK]   custom skins: %d loaded from %s/skins\n", len(userSkins), p.Home)
	}

	// Config-driven checks (retired session reset timers, MCP security, xAI retirement, plugins lists).
	if cfg != nil && cfg.Raw != nil {
		// Retired session reset timers check.
		for _, k := range []string{"session_reset.idle_minutes", "session_reset.at_hour", "session_reset.mode"} {
			if strings.TrimSpace(cfg.Raw[k]) != "" {
				fmt.Fprintf(out, "  [WARN] retired session reset key %q in config.yaml (automatic session reset timers were removed in Hermes 2026.9)\n", k)
			}
		}

		// xAI retired model check.
		if m := strings.ToLower(strings.TrimSpace(cfg.Model)); strings.Contains(m, "grok-2") || strings.Contains(m, "grok-beta") {
			fmt.Fprintf(out, "  [WARN] model %q uses a retired xAI model family; switch to a current model with `/model`\n", cfg.Model)
		}

		// Terminal backend check.
		backend := strings.TrimSpace(cfg.Raw["terminal.backend"])
		if backend == "" {
			backend = "local"
		}
		fmt.Fprintf(out, "  [OK]   terminal backend: %s\n", backend)

		// MCP security check: flag plaintext secrets in mcp_servers.*.env.
		var mcpWarn []string
		for k, v := range cfg.Raw {
			if strings.HasPrefix(k, "mcp_servers.") && strings.Contains(k, ".env.") {
				val := strings.TrimSpace(v)
				if val != "" && !strings.HasPrefix(val, "${") && isSecretKey(k) {
					mcpWarn = append(mcpWarn, k)
				}
			}
		}
		sort.Strings(mcpWarn)
		for _, k := range mcpWarn {
			fmt.Fprintf(out, "  [WARN] MCP security: %s appears to contain an inline secret; prefer ${ENV_VAR} reference\n", k)
		}

		// Plugins in both enabled and disabled lists.
		enabledRaw := strings.TrimSpace(cfg.Raw["plugins.enabled"])
		disabledRaw := strings.TrimSpace(cfg.Raw["plugins.disabled"])
		if enabledRaw != "" && disabledRaw != "" {
			enSet := make(map[string]bool)
			for _, part := range strings.Split(enabledRaw, ",") {
				if t := strings.TrimSpace(part); t != "" {
					enSet[t] = true
				}
			}
			for _, part := range strings.Split(disabledRaw, ",") {
				if t := strings.TrimSpace(part); t != "" && enSet[t] {
					fmt.Fprintf(out, "  [WARN] plugin %q appears in both plugins.enabled and plugins.disabled\n", t)
				}
			}
		}
	}

	return exitCode
}
