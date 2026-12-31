package frontend

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// Structured overlay payload prefix emitted by pig-hermes extension custom
// overlay components (Render) so the native frontend renders upstream's exact
// double-line FloatBox overlays (/tools, /status, /skills, /sessions, /model)
// directly with upstream layout, colours, hints, and scroll indicators.
const hermesOverlayPrefix = "__HERMES_OVERLAY__:"
const hermesOverlayB64Prefix = "__HERMES_OVERLAY_B64__:"

type hermesOverlayEnvelope struct {
	Kind string          `json:"kind"`
	Data json.RawMessage `json:"data"`
}

type hermesPagerOverlayData struct {
	Title    string   `json:"title"`
	Lines    []string `json:"lines"`
	Offset   int      `json:"offset"`
	PageSize int      `json:"page_size"`
	Width    int      `json:"width,omitempty"`
}

type hermesSkillsHubOverlayData struct {
	Stage         string   `json:"stage"` // "category" | "skill" | "actions"
	SelectedCat   string   `json:"selected_cat,omitempty"`
	Categories    []string `json:"categories,omitempty"`
	CategoryCount []int    `json:"category_counts,omitempty"`
	Skills        []string `json:"skills,omitempty"`
	Selected      int      `json:"selected"`
	SkillName     string   `json:"skill_name,omitempty"`
	SkillDesc     string   `json:"skill_desc,omitempty"`
	SkillPath     string   `json:"skill_path,omitempty"`
	Err           string   `json:"err,omitempty"`
}

type hermesSessionRowData struct {
	Kind         string `json:"kind"` // "live" | "history"
	ID           string `json:"id"`
	Current      bool   `json:"current,omitempty"`
	Status       string `json:"status,omitempty"`
	Model        string `json:"model,omitempty"`
	Title        string `json:"title,omitempty"`
	Age          string `json:"age,omitempty"`
	MessageCount int    `json:"message_count,omitempty"`
	ConfirmDel   bool   `json:"confirm_del,omitempty"`
}

type hermesSessionsOverlayData struct {
	LiveCount      int                    `json:"live_count"`
	ResumableCount int                    `json:"resumable_count"`
	Rows           []hermesSessionRowData `json:"rows"`
	Selected       int                    `json:"selected"` // 0 = +new, 1.. = Rows[i-1]
	Draft          string                 `json:"draft,omitempty"`
	DraftModel     string                 `json:"draft_model,omitempty"`
	Err            string                 `json:"err,omitempty"`
}

type hermesModelProviderData struct {
	Slug          string   `json:"slug"`
	Name          string   `json:"name"`
	AuthType      string   `json:"auth_type"` // "api_key" | "oauth_*" | "aws_sdk" | "vertex"
	Authenticated bool     `json:"authenticated"`
	IsCurrent     bool     `json:"is_current"`
	TotalModels   int      `json:"total_models"`
	Warning       string   `json:"warning,omitempty"`
	Models        []string `json:"models,omitempty"`
}

type hermesModelPickerOverlayData struct {
	Stage         string                    `json:"stage"` // "provider" | "model" | "reasoning"
	CurrentModel  string                    `json:"current_model"`
	Filter        string                    `json:"filter"`
	PersistGlobal bool                      `json:"persist_global"`
	Providers     []hermesModelProviderData `json:"providers,omitempty"`
	ProviderIdx   int                       `json:"provider_idx"`
	ProviderName  string                    `json:"provider_name,omitempty"`
	Models        []string                  `json:"models,omitempty"`
	ModelIdx      int                       `json:"model_idx"`
	PendingModel  string                    `json:"pending_model,omitempty"`
	ReasoningRows []string                  `json:"reasoning_rows,omitempty"`
	ReasoningIdx  int                       `json:"reasoning_idx"`
	Warning       string                    `json:"warning,omitempty"`
	Err           string                    `json:"err,omitempty"`
	Notice        string                    `json:"notice,omitempty"`
}

// tryRenderHermesOverlay checks whether an incoming fe.Overlay carries a
// structured `__HERMES_OVERLAY__:<json>` payload from the pig-hermes extension
// and, if so, renders it natively with upstream's exact double-line FloatBox
// layout, colours, and width.
func tryRenderHermesOverlay(lines []string, termWidth, termRows int, p palette) ([]string, bool) {
	raw, ok := extractHermesOverlayJSON(lines)
	if !ok {
		return nil, false
	}
	var env hermesOverlayEnvelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil {
		return nil, false
	}
	switch env.Kind {
	case "pager":
		var d hermesPagerOverlayData
		if json.Unmarshal(env.Data, &d) != nil {
			return nil, false
		}
		return renderHermesPagerOverlay(d, termWidth, termRows, p), true
	case "skills_hub":
		var d hermesSkillsHubOverlayData
		if json.Unmarshal(env.Data, &d) != nil {
			return nil, false
		}
		return renderHermesSkillsHubOverlay(d, termWidth, p), true
	case "sessions":
		var d hermesSessionsOverlayData
		if json.Unmarshal(env.Data, &d) != nil {
			return nil, false
		}
		return renderHermesSessionsOverlay(d, termWidth, p), true
	case "model_picker":
		var d hermesModelPickerOverlayData
		if json.Unmarshal(env.Data, &d) != nil {
			return nil, false
		}
		return renderHermesModelPickerOverlay(d, termWidth, p), true
	case "agents":
		var d hermesAgentsOverlayData
		if json.Unmarshal(env.Data, &d) != nil {
			return nil, false
		}
		return renderHermesAgentsOverlay(d, termWidth, termRows, p), true
	case "journey":
		var d hermesJourneyOverlayData
		if json.Unmarshal(env.Data, &d) != nil {
			return nil, false
		}
		return renderHermesJourneyOverlay(d, termWidth, termRows, p), true
	default:
		return nil, false
	}
}

// extractHermesOverlayJSON strips any host box borders (┌─/│/└─) and reassembles
// the wrapped `__HERMES_OVERLAY__:{...}` JSON payload emitted by a Custom component.
func extractHermesOverlayJSON(lines []string) (string, bool) {
	var b strings.Builder
	found := false
	isB64 := false
	for _, raw := range lines {
		plain := stripANSI(raw)
		trimmed := strings.TrimSpace(plain)
		if trimmed == "" {
			continue
		}
		// Skip host modal top/bottom frame lines if present.
		if strings.HasPrefix(trimmed, "┌") || strings.HasPrefix(trimmed, "└") {
			continue
		}
		// Strip host modal side borders `│ ... │` if present.
		if strings.HasPrefix(trimmed, "│") && strings.HasSuffix(trimmed, "│") {
			runes := []rune(trimmed)
			if len(runes) >= 2 {
				trimmed = strings.TrimSpace(string(runes[1 : len(runes)-1]))
			}
		}
		if !found {
			if idx := strings.Index(trimmed, hermesOverlayB64Prefix); idx >= 0 {
				found = true
				isB64 = true
				b.WriteString(trimmed[idx+len(hermesOverlayB64Prefix):])
			} else if idx := strings.Index(trimmed, hermesOverlayPrefix); idx >= 0 {
				found = true
				b.WriteString(trimmed[idx+len(hermesOverlayPrefix):])
			}
		} else {
			b.WriteString(trimmed)
		}
	}
	if !found {
		return "", false
	}
	if isB64 {
		decoded, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(b.String()), ""))
		if err != nil {
			return "", false
		}
		return string(decoded), true
	}
	return b.String(), true
}

// renderFloatBoxSized wraps inner lines in Hermes's double-bordered FloatBox
// sized to exact innerWidth (matching upstream FloatBox paddingX=1, alignSelf="flex-start").
func renderFloatBoxSized(inner []string, innerW int, termWidth int, borderHex string) []string {
	if termWidth < 8 {
		return inner
	}
	maxInner := termWidth - 5 // " " + "║ " + innerW + " ║" -> outer box width = termWidth - 1 (121 at 122 cols)
	if maxInner < 10 {
		maxInner = 10
	}
	if innerW > maxInner {
		innerW = maxInner
	}
	if innerW < 10 {
		innerW = 10
	}
	boxW := innerW + 4
	top := " " + fg(borderHex, "╔"+strings.Repeat("═", boxW-2)+"╗")
	bot := " " + fg(borderHex, "╚"+strings.Repeat("═", boxW-2)+"╝")
	side := fg(borderHex, "║")

	out := make([]string, 0, len(inner)+2)
	out = append(out, top)
	for _, line := range inner {
		padded := padRight(line, innerW)
		out = append(out, " "+side+" "+padded+" "+side)
	}
	out = append(out, bot)
	return out
}

// overlayWindowOffset mirrors upstream ui-tui/src/components/overlayControls.tsx:29-30:
// Math.max(0, Math.min(selected - Math.floor(visible / 2), count - visible)).
func overlayWindowOffset(selected, total, visible int) int {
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

func renderChipLine(text string, innerW int, active bool, inactiveColor string, p palette) string {
	clipped := truncatePlain(text, innerW)
	if !active {
		return fg(inactiveColor, clipped)
	}
	bg := bgSeq(p.selectedBg)
	line := bg + "\x1b[1m" + fgSeq(p.text) + clipped + "\x1b[22m"
	if w := visibleWidth(line); w < innerW {
		line += strings.Repeat(" ", innerW-w)
	}
	return line + resetAll
}

// renderHermesPagerOverlay renders upstream ui-tui/src/components/appOverlays.tsx
// pager FloatBox used by `/tools` and `/status`:
//
//	╔════════════════════════════════════════╗
//	║                                        ║
//	║                 Title                  ║
//	║                                        ║
//	║  <content line>                        ║
//	║                                        ║
//	║  ↑↓/jk line · ... · Esc/q close (X/Y)  ║
//	║                                        ║
//	╚════════════════════════════════════════╝
func renderHermesPagerOverlay(d hermesPagerOverlayData, termWidth, termRows int, p palette) []string {
	pageSize := d.PageSize
	if pageSize <= 0 {
		pageSize = termRows - 14
		if pageSize < 8 {
			pageSize = 8
		}
		if pageSize > 26 {
			pageSize = 26
		}
	}
	offset := d.Offset
	if offset < 0 {
		offset = 0
	}
	if len(d.Lines) > 0 && offset >= len(d.Lines) {
		offset = len(d.Lines) - 1
	}
	end := offset + pageSize
	if end > len(d.Lines) {
		end = len(d.Lines)
	}
	// Upstream appOverlays.tsx:426 renders `<Text>{line}</Text>` for each line in
	// `pager.lines.slice(...)`; Ink collapses empty `<Text>{""}</Text>` to 0 rows
	// while keeping `pager.lines.length` in the footer count.
	visible := make([]string, 0, end-offset)
	for _, l := range d.Lines[offset:end] {
		if l != "" {
			visible = append(visible, l)
		}
	}
	var hint string
	if offset+pageSize < len(d.Lines) {
		shown := offset + pageSize
		if shown > len(d.Lines) {
			shown = len(d.Lines)
		}
		hint = fmt.Sprintf("↑↓/jk line · Enter/Space/PgDn page · b/PgUp back · g/G top/bottom · Esc/q close (%d/%d)", shown, len(d.Lines))
	} else {
		hint = fmt.Sprintf("end · ↑↓/jk · b/PgUp back · g top · Esc/q close (%d lines)", len(d.Lines))
	}
	for len(visible) > 0 && visible[len(visible)-1] == "" {
		visible = visible[:len(visible)-1]
	}

	// Upstream FloatBox has paddingX=1, and the inner pager Box has paddingX=1, paddingY=1
	// (total 2 spaces on each side inside ║). Shrink-to-fit widest visible line, title, or hint.
	contentW := visibleWidth(hint)
	if tw := visibleWidth(d.Title); tw > contentW {
		contentW = tw
	}
	for _, l := range visible {
		if lw := visibleWidth(l); lw > contentW {
			contentW = lw
		}
	}
	if d.Width > 0 && d.Width < contentW {
		contentW = d.Width
	}
	maxContentW := termWidth - 7 // " " + "║  " + contentW + "  ║" -> outer box width = termWidth - 1 (121 at 122 cols)
	if maxContentW < 24 {
		maxContentW = 24
	}
	if contentW > maxContentW {
		contentW = maxContentW
	}
	innerW := contentW + 2 // extra 1-col paddingX on each side inside FloatBox

	rows := make([]string, 0, len(visible)+7)
	rows = append(rows, "") // top paddingY=1
	if d.Title != "" {
		tClip := truncatePlain(d.Title, contentW)
		tw := visibleWidth(tClip)
		leftPad := (contentW - tw) / 2
		if leftPad < 0 {
			leftPad = 0
		}
		rows = append(rows, " "+strings.Repeat(" ", leftPad)+fgBold(p.primary, tClip))
		rows = append(rows, "") // marginBottom=1 under title
	}
	for _, l := range visible {
		if visibleWidth(l) <= contentW {
			rows = append(rows, " "+fg(p.text, l))
		} else {
			// Upstream appOverlays.tsx:426 renders `<Text>{line}</Text>` which wraps long
			// lines at word boundaries while preserving leading and internal column spacing.
			for _, wl := range wrapPreservingSpaces(l, contentW) {
				rows = append(rows, " "+fg(p.text, wl))
			}
		}
	}
	rows = append(rows, "") // marginTop=1 above hint
	rows = append(rows, " "+fg(p.muted, truncatePlain(hint, contentW)))
	rows = append(rows, "") // bottom paddingY=1

	return renderFloatBoxSized(rows, innerW, termWidth, p.border)
}

// renderHermesSkillsHubOverlay renders upstream ui-tui/src/components/skillsHub.tsx
// inside Hermes's double-bordered FloatBox (MIN_WIDTH=40, MAX_WIDTH=90, VISIBLE=12).
func renderHermesSkillsHubOverlay(d hermesSkillsHubOverlayData, termWidth int, p palette) []string {
	const visibleCount = 12
	innerW := termWidth - 6
	if innerW > 90 {
		innerW = 90
	}
	if innerW < 40 {
		innerW = 40
	}
	if innerW > termWidth-6 && termWidth-6 > 10 {
		innerW = termWidth - 6
	}

	if d.Stage == "" || d.Stage == "category" {
		if d.Err != "" {
			var rows []string
			for _, l := range wrapMultilinePlain("error: "+d.Err, innerW) {
				rows = append(rows, fg(p.label, l))
			}
			rows = append(rows, fg(p.muted, "Esc/q cancel"))
			return renderFloatBoxSized(rows, innerW, termWidth, p.border)
		}
		if len(d.Categories) == 0 {
			var rows []string
			for _, l := range wrapMultilinePlain("No skills installed yet. Type /skills browse to see the catalog, or /skills install <name>.", innerW) {
				rows = append(rows, fg(p.muted, l))
			}
			rows = append(rows, fg(p.muted, "Esc/q cancel"))
			return renderFloatBoxSized(rows, innerW, termWidth, p.border)
		}
	}
	var rows []string
	switch d.Stage {
	case "skill":
		rows = append(rows, fgBold(p.accent, truncatePlain(d.SelectedCat, innerW)))
		rows = append(rows, fg(p.muted, fmt.Sprintf("%d skill(s)", len(d.Skills))))
		if len(d.Skills) == 0 {
			rows = append(rows, fg(p.muted, "no skills in this category"))
			rows = append(rows, fg(p.muted, "Esc back · q close"))
			return renderFloatBoxSized(rows, innerW, termWidth, p.border)
		}
		off := overlayWindowOffset(d.Selected, len(d.Skills), visibleCount)
		if off > 0 {
			rows = append(rows, fg(p.muted, fmt.Sprintf(" ↑ %d more", off)))
		}
		end := off + visibleCount
		if end > len(d.Skills) {
			end = len(d.Skills)
		}
		for i := off; i < end; i++ {
			active := i == d.Selected
			prefix := "  "
			if active {
				prefix = "▸ "
			}
			label := fmt.Sprintf("%s%d. %s", prefix, i-off+1, d.Skills[i])
			rows = append(rows, renderChipLine(label, innerW, active, p.muted, p))
		}
		if end < len(d.Skills) {
			rows = append(rows, fg(p.muted, fmt.Sprintf(" ↓ %d more", len(d.Skills)-end)))
		}
		rows = append(rows, fg(p.muted, "↑/↓ select · Enter open · 1-9,0 quick · Esc back · q close"))

	case "actions":
		rows = append(rows, fgBold(p.accent, truncatePlain(d.SkillName, innerW)))
		if d.SelectedCat != "" {
			rows = append(rows, fg(p.muted, truncatePlain(d.SelectedCat, innerW)))
		}
		if d.SkillDesc != "" {
			for _, l := range wrapMultilinePlain(d.SkillDesc, innerW) {
				rows = append(rows, fg(p.text, l))
			}
		}
		if d.SkillPath != "" {
			for _, l := range wrapMultilinePlain("path: "+d.SkillPath, innerW) {
				rows = append(rows, fg(p.muted, l))
			}
		}
		if d.Err != "" {
			for _, l := range wrapMultilinePlain("error: "+d.Err, innerW) {
				rows = append(rows, fg(p.label, l))
			}
		}
		rows = append(rows, fg(p.muted, "i reinspect · x reinstall · Enter/Esc back · q close"))

	default: // "category"
		rows = append(rows, fgBold(p.accent, "Skills Hub"))
		rows = append(rows, fg(p.muted, "select a category"))
		off := overlayWindowOffset(d.Selected, len(d.Categories), visibleCount)
		if off > 0 {
			rows = append(rows, fg(p.muted, fmt.Sprintf(" ↑ %d more", off)))
		}
		end := off + visibleCount
		if end > len(d.Categories) {
			end = len(d.Categories)
		}
		for i := off; i < end; i++ {
			active := i == d.Selected
			prefix := "  "
			if active {
				prefix = "▸ "
			}
			cnt := 0
			if i < len(d.CategoryCount) {
				cnt = d.CategoryCount[i]
			}
			label := fmt.Sprintf("%s%d. %s · %d skills", prefix, i-off+1, d.Categories[i], cnt)
			rows = append(rows, renderChipLine(label, innerW, active, p.muted, p))
		}
		if end < len(d.Categories) {
			rows = append(rows, fg(p.muted, fmt.Sprintf(" ↓ %d more", len(d.Categories)-end)))
		}
		rows = append(rows, fg(p.muted, "↑/↓ select · Enter open · 1-9,0 quick · Esc/q cancel"))
	}

	return renderFloatBoxSized(rows, innerW, termWidth, p.border)
}

func fixedCol(s string, w int) string {
	clipped := truncatePlain(s, w)
	vw := visibleWidth(clipped)
	if vw < w {
		return clipped + strings.Repeat(" ", w-vw)
	}
	return clipped
}

// renderHermesSessionsOverlay renders upstream ui-tui/src/components/activeSessionSwitcher.tsx
// inside Hermes's double-bordered FloatBox (MIN_WIDTH=64, MAX_WIDTH=128, VISIBLE=12):
// pinned `+ new` row first, then live sessions, then resumable history sessions.
func renderHermesSessionsOverlay(d hermesSessionsOverlayData, termWidth int, p palette) []string {
	const visibleCount = 12
	innerW := termWidth - 6
	if innerW > 128 {
		innerW = 128
	}
	if innerW < 64 && termWidth-6 >= 64 {
		innerW = 64
	}
	if innerW > termWidth-6 {
		innerW = termWidth - 6
	}
	if innerW < 24 {
		innerW = 24
	}

	titleColW := innerW - (2 + 5 + 11 + 11 + 18)
	if titleColW < 8 {
		titleColW = 8
	}

	var rows []string
	rows = append(rows, fgBold(p.accent, "Sessions"))
	rows = append(rows, fg(p.muted, fmt.Sprintf("%d live · %d resumable", d.LiveCount, d.ResumableCount)))
	if d.Err != "" {
		rows = append(rows, fg(p.label, truncatePlain("error: "+d.Err, innerW)))
	}

	// Pinned row 0: + new
	newSelected := d.Selected == 0
	draftModel := d.DraftModel
	if draftModel == "" {
		draftModel = "current/default"
	}
	promptTitle := "Start a new live session"
	if strings.TrimSpace(d.Draft) != "" {
		promptTitle = strings.TrimSpace(d.Draft)
	}
	newPfx := "  "
	if newSelected {
		newPfx = "▸ "
	}
	newPlain := newPfx + fixedCol(" +", 5) + fixedCol("new", 11) + fixedCol("✎ draft", 11) + fixedCol(draftModel, 18) + truncatePlain(promptTitle, titleColW)
	if newSelected {
		rows = append(rows, renderChipLine(newPlain, innerW, true, p.muted, p))
	} else {
		line := fg(p.muted, newPfx) +
			fg(p.accent, fixedCol(" +", 5)) +
			fg(p.accent, fixedCol("new", 11)) +
			fg(p.muted, fixedCol("✎ draft", 11)) +
			fg(p.muted, fixedCol(draftModel, 18)) +
			fg(p.muted, truncatePlain(promptTitle, titleColW))
		rows = append(rows, line)
	}

	listLen := len(d.Rows)
	selInList := d.Selected - 1
	if selInList < 0 {
		selInList = 0
	}
	off := overlayWindowOffset(selInList, listLen, visibleCount)
	if off > 0 {
		rows = append(rows, fg(p.muted, fmt.Sprintf(" ↑ %d more", off)))
	}
	if listLen == 0 {
		rows = append(rows, fg(p.muted, "no other sessions — Enter on +new to start one"))
	} else {
		end := off + visibleCount
		if end > listLen {
			end = listLen
		}
		for idx := off; idx < end; idx++ {
			r := d.Rows[idx]
			rowNum := idx + 1
			active := d.Selected == rowNum
			pfx := "  "
			if active {
				pfx = "▸ "
			}
			numCol := fixedCol(fmt.Sprintf("%2d.", rowNum), 5)

			if r.Kind == "history" {
				title := r.Title
				if r.ConfirmDel {
					title = "press d again to delete"
				} else if title == "" {
					title = "(untitled)"
				}
				idCol := fixedCol(r.ID, 11)
				ageCol := fixedCol(r.Age, 11)
				msgCol := fixedCol(fmt.Sprintf("%d msgs", r.MessageCount), 18)
				titleText := truncatePlain(title, titleColW)
				if active {
					rows = append(rows, renderChipLine(pfx+numCol+idCol+ageCol+msgCol+titleText, innerW, true, p.muted, p))
				} else {
					tColor := p.muted
					if r.ConfirmDel {
						tColor = p.label
					}
					rows = append(rows, fg(p.muted, pfx+numCol+idCol+ageCol+msgCol)+fg(tColor, titleText))
				}
				continue
			}

			// Live session row
			idLabel := r.ID
			if r.Current {
				idLabel = "current"
			}
			idCol := fixedCol(idLabel, 11)
			status := r.Status
			if status == "" {
				status = "idle"
			}
			statusCol := fixedCol(sessionStatusGlyph(status)+" "+status, 11)
			model := r.Model
			if model == "" {
				model = "model?"
			}
			if slash := strings.LastIndex(model, "/"); slash >= 0 {
				model = model[slash+1:]
			}
			modelCol := fixedCol(model, 18)
			title := r.Title
			if title == "" {
				title = "(untitled)"
			}
			titleText := truncatePlain(title, titleColW)
			if active {
				rows = append(rows, renderChipLine(pfx+numCol+idCol+statusCol+modelCol+titleText, innerW, true, p.muted, p))
			} else {
				idColor := p.muted
				if r.Current {
					idColor = p.label
				}
				stColor := p.muted
				if status == "working" {
					stColor = p.ok
				} else if status == "waiting" {
					stColor = p.label
				}
				rows = append(rows, fg(p.muted, pfx+numCol)+fg(idColor, idCol)+fg(stColor, statusCol)+fg(p.muted, modelCol+titleText))
			}
		}
		if end < listLen {
			rows = append(rows, fg(p.muted, fmt.Sprintf(" ↓ %d more", listLen-end)))
		}
	}

	rows = append(rows, "")
	if newSelected {
		rows = append(rows, fg(p.label, "prompt › ")+fg(p.text, d.Draft))
		rows = append(rows, fg(p.label, "New row:")+fg(p.muted, " type prompt · ")+fg(p.accent, "Enter")+fg(p.muted, " start · ")+fg(p.accent, "Tab")+fg(p.muted, " model"))
		rows = append(rows, fg(p.muted, "model: "+draftModel))
	} else {
		selectedHistory := d.Selected >= 1 && d.Selected <= len(d.Rows) && d.Rows[d.Selected-1].Kind == "history"
		if selectedHistory {
			rows = append(rows, fg(p.label, "Resumable:")+fg(p.muted, " ")+fg(p.accent, "Enter")+fg(p.muted, " resume · ")+fg(p.accent, "d")+fg(p.muted, " delete"))
		} else {
			rows = append(rows, fg(p.label, "Session row:")+fg(p.muted, " ")+fg(p.accent, "Enter")+fg(p.muted, " switch · ")+fg(p.accent, "Ctrl+D")+fg(p.muted, " close"))
		}
		rows = append(rows, fg(p.muted, "Select ")+fg(p.accent, "+new")+fg(p.muted, " to type a prompt"))
	}
	rows = append(rows, fg(p.accent, "↑↓")+fg(p.muted, " move · ")+fg(p.accent, "Ctrl+N")+fg(p.muted, " new · ")+fg(p.accent, "Ctrl+R")+fg(p.muted, " refresh · ")+fg(p.accent, "Esc")+fg(p.muted, " close"))

	return renderFloatBoxSized(rows, innerW, termWidth, p.border)
}

// renderHermesModelPickerOverlay renders upstream ui-tui/src/components/modelPicker.tsx
// inside Hermes's double-bordered FloatBox (MIN_WIDTH=40, MAX_WIDTH=90, VISIBLE=12).
func renderHermesModelPickerOverlay(d hermesModelPickerOverlayData, termWidth int, p palette) []string {
	const visibleCount = 12
	innerW := termWidth - 6
	if innerW > 90 {
		innerW = 90
	}
	if innerW < 40 {
		innerW = 40
	}
	if innerW > termWidth-6 && termWidth-6 > 10 {
		innerW = termWidth - 6
	}

	persistScope := "session"
	if d.PersistGlobal {
		persistScope = "global"
	}
	persistLine := fmt.Sprintf("persist: %s · ^g toggle", persistScope)

	var rows []string
	switch d.Stage {
	case "reasoning":
		rows = append(rows, fgBold(p.accent, "Reasoning effort (step 3/3)"))
		rows = append(rows, fg(p.muted, truncatePlain(d.PendingModel+" · applies with the switch (same scope) · Esc back", innerW)))
		for i, r := range d.ReasoningRows {
			active := i == d.ReasoningIdx
			pfx := "  "
			if active {
				pfx = "▸ "
			}
			rows = append(rows, renderChipLine(fmt.Sprintf("%s%d. %s", pfx, i+1, r), innerW, active, p.muted, p))
		}
		rows = append(rows, fg(p.muted, persistLine))
		rows = append(rows, fg(p.muted, "↑/↓ select · Enter switch · Esc back · q close"))

	case "model":
		rows = append(rows, fgBold(p.accent, "Select model (step 2/3)"))
		provName := d.ProviderName
		if provName == "" {
			provName = "(unknown provider)"
		}
		rows = append(rows, fg(p.muted, truncatePlain(provName+" · Esc back", innerW)))
		if d.Filter != "" {
			rows = append(rows, fg(p.accent, truncatePlain("filter: "+d.Filter+"▎", innerW)))
		} else {
			rows = append(rows, fg(p.muted, "type to filter · ↑/↓ select"))
		}
		if d.Warning != "" {
			rows = append(rows, fg(p.label, truncatePlain("warning: "+d.Warning, innerW)))
		} else {
			rows = append(rows, " ")
		}
		off := overlayWindowOffset(d.ModelIdx, len(d.Models), visibleCount)
		if off > 0 {
			rows = append(rows, fg(p.muted, fmt.Sprintf(" ↑ %d more", off)))
		} else {
			rows = append(rows, " ")
		}
		for i := range visibleCount {
			idx := off + i
			if idx >= len(d.Models) {
				if i == 0 && len(d.Models) == 0 {
					if d.Filter != "" {
						rows = append(rows, fg(p.muted, "no models match filter"))
					} else {
						rows = append(rows, fg(p.muted, "no models listed for this provider"))
					}
				} else {
					rows = append(rows, " ")
				}
				continue
			}
			m := d.Models[idx]
			active := idx == d.ModelIdx
			pfx := "  "
			if active {
				pfx = "▸ "
			} else if m == d.CurrentModel {
				pfx = "* "
			}
			rows = append(rows, renderChipLine(fmt.Sprintf("%s%d. %s", pfx, idx+1, m), innerW, active, p.muted, p))
		}
		if off+visibleCount < len(d.Models) {
			rows = append(rows, fg(p.muted, fmt.Sprintf(" ↓ %d more", len(d.Models)-off-visibleCount)))
		} else {
			rows = append(rows, " ")
		}
		rows = append(rows, fg(p.muted, persistLine))
		if len(d.Models) > 0 {
			rows = append(rows, fg(p.muted, "↑/↓ select · Enter next · Esc clear/back · q close"))
		} else {
			rows = append(rows, fg(p.muted, "Esc back · q close"))
		}

	default: // "provider"
		curModel := d.CurrentModel
		if curModel == "" {
			curModel = "(unknown)"
		}
		rows = append(rows, fgBold(p.accent, "Select provider (step 1/3)"))
		rows = append(rows, fg(p.muted, "Full model IDs on the next step · Enter to continue"))
		rows = append(rows, fg(p.muted, truncatePlain("Current: "+curModel, innerW)))
		if d.Filter != "" {
			rows = append(rows, fg(p.accent, truncatePlain("filter: "+d.Filter+"▎", innerW)))
		} else {
			rows = append(rows, fg(p.muted, "type to filter · ↑/↓ select"))
		}
		warnLine := d.Warning
		if warnLine == "" && d.ProviderIdx >= 0 && d.ProviderIdx < len(d.Providers) {
			warnLine = d.Providers[d.ProviderIdx].Warning
		}
		if d.Notice != "" {
			rows = append(rows, fg(p.label, truncatePlain(d.Notice, innerW)))
		} else if warnLine != "" {
			rows = append(rows, fg(p.label, truncatePlain("warning: "+warnLine, innerW)))
		} else {
			rows = append(rows, " ")
		}

		off := overlayWindowOffset(d.ProviderIdx, len(d.Providers), visibleCount)
		if off > 0 {
			rows = append(rows, fg(p.muted, fmt.Sprintf(" ↑ %d more", off)))
		} else {
			rows = append(rows, " ")
		}
		if d.Filter != "" && len(d.Providers) == 0 {
			rows = append(rows, fg(p.muted, "no providers match"))
		} else {
			for i := 0; i < visibleCount; i++ {
				idx := off + i
				if idx >= len(d.Providers) {
					rows = append(rows, " ")
					continue
				}
				prov := d.Providers[idx]
				active := idx == d.ProviderIdx
				authMark := "○"
				if prov.Authenticated {
					if prov.IsCurrent {
						authMark = "*"
					} else {
						authMark = "●"
					}
				}
				var suffix string
				if !prov.Authenticated {
					if prov.AuthType == "api_key" {
						suffix = "(no key)"
					} else {
						suffix = "(needs setup)"
					}
				} else if prov.TotalModels == 1 {
					suffix = "1 model"
				} else {
					suffix = fmt.Sprintf("%d models", prov.TotalModels)
				}
				pfx := "  "
				if active {
					pfx = "▸ "
				}
				rowText := fmt.Sprintf("%s%d. %s %s · %s", pfx, idx+1, authMark, prov.Name, suffix)
				col := p.muted
				if !prov.Authenticated {
					col = p.label
				}
				rows = append(rows, renderChipLine(rowText, innerW, active, col, p))
			}
		}
		if off+visibleCount < len(d.Providers) {
			rows = append(rows, fg(p.muted, fmt.Sprintf(" ↓ %d more", len(d.Providers)-off-visibleCount)))
		} else {
			rows = append(rows, " ")
		}
		rows = append(rows, fg(p.muted, persistLine))
		rows = append(rows, fg(p.muted, "↑/↓ select · Enter choose · ^d disconnect · Esc clear/back · q close"))
	}

	return renderFloatBoxSized(rows, innerW, termWidth, p.border)
}

type hermesAgentsOverlayRow struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Status string `json:"status"`
	Label  string `json:"label"`
	Detail string `json:"detail"`
}

type hermesAgentsOverlayData struct {
	Rows      []hermesAgentsOverlayRow `json:"rows"`
	Selected  int                      `json:"selected"`
	SteerMode bool                     `json:"steer_mode"`
	SteerBuf  string                   `json:"steer_buf"`
	TailTitle string                   `json:"tail_title"`
	TailLines []string                 `json:"tail_lines"`
}

// renderHermesAgentsOverlay renders upstream ui-tui/src/components/agentsOverlay.tsx:978-1073
// fullscreen Spawn tree dashboard (`Spawn tree   d0 · N agents  caps d1/10`, empty state,
// live rows, and bottom keybinding footer).
func renderHermesAgentsOverlay(d hermesAgentsOverlayData, termWidth, termRows int, p palette) []string {
	if termWidth < 20 {
		termWidth = 80
	}
	if termRows < 8 {
		termRows = 24
	}
	const mutedGold = "#B8860B"
	innerW := termWidth - 2
	if innerW < 16 {
		innerW = 16
	}
	out := make([]string, termRows)
	count := len(d.Rows)
	agentWord := "agents"
	if count == 1 {
		agentWord = "agent"
	}
	// Row 1 (0-indexed; paddingY=1 top): header line
	header := " " + fgBold(p.primary, "Spawn tree") + fg(mutedGold, fmt.Sprintf("   d0 · %d %s  caps d1/10", count, agentWord))
	out[1] = truncateANSI(header, termWidth)
	// Row 3: body
	if d.SteerMode {
		out[3] = truncateANSI(" "+fg(p.text, "Steer prompt: "+d.SteerBuf+"▌"), termWidth)
	} else if len(d.TailLines) > 0 {
		out[3] = truncateANSI(" "+fgBold(p.accent, "Tail: "+d.TailTitle), termWidth)
		for idx, l := range d.TailLines {
			r := 4 + idx
			if r >= termRows-3 {
				break
			}
			out[r] = truncateANSI(" "+fg(p.text, l), termWidth)
		}
	} else if count == 0 {
		out[3] = truncateANSI(" "+fg(mutedGold, "No subagents this turn. Trigger delegate_task to populate the tree."), termWidth)
	} else {
		for idx, row := range d.Rows {
			r := 3 + idx
			if r >= termRows-3 {
				break
			}
			prefix := "  "
			if idx == d.Selected {
				prefix = "▸ "
			}
			line := fmt.Sprintf("%s[%s] %-10s %s", prefix, row.Kind, row.Status, row.Label)
			out[r] = truncateANSI(" "+fg(p.text, truncatePlain(line, innerW)), termWidth)
		}
	}
	// Bottom footer (paddingY=1 bottom): rows termRows-3 and termRows-2
	if termRows >= 6 {
		out[termRows-3] = truncateANSI(" "+fg(p.accent, "Enter/t tail · d detail · e steer · x stop · Esc back"), termWidth)
		listHint := "↑↓/jk move · g/G top/bottom · Enter tail · d/→ detail · e steer · t tail · x stop · X subtree · p pause · s sort:spawn · f filter:all · Esc back"
		out[termRows-2] = truncateANSI(" "+fg(mutedGold, truncatePlain(listHint, innerW)), termWidth)
	}
	return out
}

// wrapPreservingSpaces wraps s to maxW visible columns at space boundaries without
// collapsing runs of internal spaces (matching Ink <Text> word-wrap on aligned tables).
func wrapPreservingSpaces(s string, maxW int) []string {
	if maxW <= 0 || visibleWidth(s) <= maxW {
		return []string{s}
	}
	var out []string
	rest := s
	for visibleWidth(rest) > maxW {
		// Find last space within maxW columns.
		runes := []rune(rest)
		cut := 0
		lastSpace := -1
		col := 0
		for i, r := range runes {
			rw := runeWidth(r)
			if col+rw > maxW {
				break
			}
			col += rw
			cut = i + 1
			if r == ' ' {
				lastSpace = i
			}
		}
		if lastSpace > 0 {
			out = append(out, string(runes[:lastSpace]))
			rest = strings.TrimLeft(string(runes[lastSpace+1:]), " ")
		} else if cut > 0 {
			out = append(out, string(runes[:cut]))
			rest = string(runes[cut:])
		} else {
			break
		}
	}
	if rest != "" {
		out = append(out, rest)
	}
	return out
}
