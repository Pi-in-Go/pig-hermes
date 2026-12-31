package frontend

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	ternfe "github.com/MichaelKinsy/pigpen/piglets/pig-tern/frontend"
	fe "github.com/Pi-in-Go/PiG/extensions/sdk/frontend"
	"github.com/stencil-hq/tern/sdk/go/tern"
	"github.com/stencil-hq/tern/sdk/go/tern/ui"
)

// hermesDockLinesMapper maps Hermes's non-View RegionDock fe.Lines widgets:
//   - __HERMES_CHROME_STATE__ / __HERMES_WELCOME_DATA__ carrier widgets: decoded
//     into uiState and hidden (never shown as raw markers).
//   - __HERMES_DOCK_TODO__: rendered as a native ui.Checklist.
//   - __HERMES_DOCK_QUEUE__: rendered as a native read-only list of queued prompts
//     (matching the ANSI dock, which has no interactive actions).
//   - hermes_input_rule ("☤ hermes ·"): hidden because Tern's native editor already
//     frames and separates the composer.
func hermesDockLinesMapper(ctx ternfe.DockLinesContext, uiState *hermesNativeUIState) ([]tern.Element, bool) {
	if ctx.ID == "dock.below" {
		return nil, false
	}

	var (
		els        []tern.Element
		handledAny bool
		plainRest  []string
		pendingTag string
		pendingBuf strings.Builder
	)

	flush := func() bool {
		if pendingTag == "" {
			return false
		}
		data := decodeHermesPayload(pendingBuf.String())
		if len(data) == 0 {
			return false
		}
		switch pendingTag {
		case hermesChromeStatePrefix:
			var cs ChromeState
			if json.Unmarshal(data, &cs) == nil {
				if uiState != nil {
					uiState.mu.Lock()
					cp := cs
					uiState.chrome = &cp
					uiState.mu.Unlock()
				}
				pendingTag = ""
				pendingBuf.Reset()
				return true
			}
		case hermesWelcomeDataPrefix:
			var wd WelcomeData
			if json.Unmarshal(data, &wd) == nil {
				if uiState != nil {
					uiState.mu.Lock()
					cp := wd
					uiState.welcome = &cp
					uiState.mu.Unlock()
				}
				pendingTag = ""
				pendingBuf.Reset()
				return true
			}
		case hermesDockTodoPrefix:
			var items []TodoItem
			if json.Unmarshal(data, &items) == nil {
				if len(items) > 0 {
					els = append(els, buildHermesDockTodoChecklist(items))
				}
				pendingTag = ""
				pendingBuf.Reset()
				return true
			}
		case hermesDockQueuePrefix:
			var queued []string
			if json.Unmarshal(data, &queued) == nil {
				if len(queued) > 0 {
					els = append(els, buildHermesDockQueueList(queued))
				}
				pendingTag = ""
				pendingBuf.Reset()
				return true
			}
		}
		return false
	}

	// Check for an explicit inline prompt marker (__HERMES_INLINE_END__:<payload>)
	// emitted by approvalPromptComponent or clarifyPromptComponent in Overlay: false mode.
	// When present, render a native Tern card with clickable choice buttons and drop
	// any trailing PiG stock footer lines appended after the marker.
	if inlineCard, ok := decodeHermesInlinePromptCard(ctx.ID, ctx.Lines.Lines, uiState); ok {
		return []tern.Element{inlineCard}, true
	}

	for _, raw := range ctx.Lines.Lines {
		plain := strings.TrimSpace(stripANSI(raw))
		if strings.Contains(plain, "☤ hermes ·") {
			handledAny = true
			continue
		}
		matchedTag := ""
		for _, tag := range []string{
			hermesChromeStatePrefix,
			hermesWelcomeDataPrefix,
			hermesDockTodoPrefix,
			hermesDockQueuePrefix,
		} {
			if strings.HasPrefix(plain, tag) {
				matchedTag = tag
				break
			}
		}
		if matchedTag != "" {
			handledAny = true
			pendingTag = matchedTag
			pendingBuf.Reset()
			pendingBuf.WriteString(strings.TrimPrefix(plain, matchedTag))
			flush()
			continue
		}
		if pendingTag != "" {
			pendingBuf.WriteString(plain)
			flush()
			continue
		}
		if plain != "" {
			plainRest = append(plainRest, raw)
		}
	}

	if !handledAny {
		return nil, false
	}
	if len(plainRest) > 0 {
		els = append(els, ui.Ansi{
			Common: ui.Common{Key: "rest"},
			Text:   strings.Join(plainRest, "\n"),
		})
	}
	return els, true
}

type hermesInlinePromptData struct {
	Kind          string   `json:"kind"` // "approval" | "clarify"
	Title         string   `json:"title"`
	Command       string   `json:"command,omitempty"`
	Choices       []string `json:"choices,omitempty"`
	Selected      int      `json:"selected"`
	TellMode      bool     `json:"tell_mode,omitempty"`
	Typing        bool     `json:"typing,omitempty"`
	Custom        string   `json:"custom,omitempty"`
	AllowMultiple bool     `json:"allow_multiple,omitempty"`
}

func decodeHermesInlinePromptCard(nodeID string, lines []string, uiState *hermesNativeUIState) (tern.Element, bool) {
	for _, raw := range lines {
		plain := strings.TrimSpace(stripANSI(raw))
		if !strings.HasPrefix(plain, hermesInlineEndPrefix) {
			continue
		}
		payload := decodeHermesPayload(strings.TrimPrefix(plain, hermesInlineEndPrefix))
		if len(payload) == 0 {
			return nil, false
		}
		var d hermesInlinePromptData
		if err := json.Unmarshal(payload, &d); err != nil || d.Kind == "" {
			return nil, false
		}
		return buildHermesInlinePromptCard(nodeID, d, uiState), true
	}
	return nil, false
}

func buildHermesInlinePromptCard(nodeID string, d hermesInlinePromptData, uiState *hermesNativeUIState) tern.Element {
	role := "hermes.inline." + d.Kind
	head := strings.TrimSpace(d.Title)
	if head == "" {
		if d.Kind == "approval" {
			head = "Approval Required"
		} else {
			head = "Clarify"
		}
	}
	var children []tern.Element
	if d.Command != "" {
		children = append(children, ui.Code{
			Common: ui.Common{Key: "command", Role: role + ".command"},
			Text:   d.Command,
		})
	}
	if len(d.Choices) > 0 {
		btns := make([]tern.Element, 0, len(d.Choices))
		for i, ch := range d.Choices {
			choiceIdx := i
			choiceLabel := ch
			variant := ui.ButtonQuiet
			if i == d.Selected {
				variant = ui.ButtonPrimary
			}
			btns = append(btns, ui.Button{
				Common: ui.Common{
					Key:  fmt.Sprintf("choice-%d", choiceIdx+1),
					Role: role + ".choice",
					OnClick: func(*tern.Action) {
						if uiState != nil {
							uiState.invokeAct(fe.Action{
								Node: nodeID,
								Kind: fe.Choose,
								Item: strconv.Itoa(choiceIdx + 1),
							})
						}
					},
				},
				Text:    fmt.Sprintf("%d. %s", choiceIdx+1, choiceLabel),
				Variant: variant,
				Size:    ui.SizeSM,
			})
		}
		children = append(children, ui.Row{
			Common:   ui.Common{Key: "choices", Role: role + ".choices"},
			Gap:      ui.GapSM,
			Children: btns,
		})
	}
	foot := ui.Button{
		Common: ui.Common{
			Key:  "cancel",
			Role: role + ".cancel",
			OnClick: func(*tern.Action) {
				if uiState != nil {
					uiState.invokeAct(fe.Action{Node: nodeID, Kind: fe.Dismiss})
				}
			},
		},
		Text:    "Cancel",
		Keys:    []string{"escape"},
		Variant: ui.ButtonQuiet,
		Size:    ui.SizeSM,
	}
	children = append(children, foot)
	return ui.Card{
		Common:   ui.Common{Key: d.Kind, Role: role},
		Head:     ui.T(head),
		Children: children,
	}
}

func buildHermesDockTodoChecklist(items []TodoItem) tern.Element {
	ordered := todoTree(items)
	todos := make([]ui.Todo, 0, len(ordered))
	done := 0
	for i, n := range ordered {
		if n.item.Status == "completed" {
			done++
		}
		id := n.item.ID
		if id == "" {
			id = strconv.Itoa(i)
		}
		text := sanitizePlain(n.item.Content)
		if n.depth > 0 {
			text = strings.Repeat("  ", min(n.depth, 4)) + text
		}
		todos = append(todos, ui.Todo{
			ID:     id,
			Text:   ui.T(text),
			Status: hermesDockTodoState(n.item.Status),
		})
	}
	return ui.Checklist{
		Common: ui.Common{Key: "todo", Role: "hermes.dock.todo"},
		Mode:   ui.ChecklistHUD,
		Phases: []ui.Phase{{
			ID:    "tasks",
			Title: ui.T(fmt.Sprintf("Tasks (%d/%d)", done, len(items))),
			Items: todos,
		}},
	}
}

func hermesDockTodoState(status string) ui.TodoState {
	switch status {
	case "completed", "done":
		return ui.TodoDone
	case "in_progress", "active", "running":
		return ui.TodoActive
	case "cancelled", "canceled":
		return ui.TodoDropped
	default:
		return ui.TodoPending
	}
}

func buildHermesDockQueueList(queued []string) tern.Element {
	items := make([]tern.Element, 0, len(queued))
	for i, q := range queued {
		items = append(items, ui.Item{
			Common: ui.Common{Key: strconv.Itoa(i)},
			Label:  ui.T(fmt.Sprintf("%d. %s", i+1, compactPreview(q, 96))),
		})
	}
	return ui.Card{
		Common:  ui.Common{Key: "queue", Role: "hermes.dock.queue"},
		Head:    ui.T(fmt.Sprintf("Queued (%d)", len(queued))),
		Variant: ui.CardBare,
		Children: []tern.Element{
			ui.List{
				CommonWithoutMax: ui.CommonWithoutMax{Key: "list"},
				Max:              ui.MaxLines(queueWindowSize),
				Children:         items,
			},
		},
	}
}

// hermesOverlayMapper decodes __HERMES_OVERLAY_B64__ / __HERMES_OVERLAY__
// payloads on non-View RegionOverlay nodes and draws them as display-only
// native Tern mirrors of the real keyboard-driven overlay components.
// No clickable buttons or item handlers are emitted because Hermes's custom
// overlay components accept keyboard input only (pass-through keys reach PiG).
func hermesOverlayMapper(ctx ternfe.OverlayContext) (tern.Element, bool) {
	raw, ok := extractHermesOverlayJSON(ctx.Overlay.Lines)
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
		return buildHermesPagerOverlay(ctx, d), true
	case "model_picker":
		var d hermesModelPickerOverlayData
		if json.Unmarshal(env.Data, &d) != nil {
			return nil, false
		}
		return buildHermesModelPickerOverlay(ctx, d), true
	case "sessions":
		var d hermesSessionsOverlayData
		if json.Unmarshal(env.Data, &d) != nil {
			return nil, false
		}
		return buildHermesSessionsOverlay(ctx, d), true
	case "skills_hub":
		var d hermesSkillsHubOverlayData
		if json.Unmarshal(env.Data, &d) != nil {
			return nil, false
		}
		return buildHermesSkillsHubOverlay(ctx, d), true
	case "journey":
		var d hermesJourneyOverlayData
		if json.Unmarshal(env.Data, &d) != nil {
			return nil, false
		}
		return buildHermesJourneyOverlay(ctx, d), true
	default:
		return buildHermesFallbackDecodedOverlay(ctx, env.Kind, raw), true
	}
}

func hermesOverlayFoot(ctx ternfe.OverlayContext, hint, confirmLabel, dismissLabel string) tern.Element {
	var btns []tern.Element
	if confirmLabel != "" && ctx.Confirm != nil && !ctx.Overlay.NonCapturing {
		confirm := ctx.Confirm
		btns = append(btns, ui.Button{
			Common: ui.Common{
				Key:     "confirm",
				Role:    "hermes.overlay.confirm",
				OnClick: func(*tern.Action) { confirm() },
			},
			Text: confirmLabel,
			Keys: []string{"enter"},
			Size: ui.SizeSM,
		})
	}
	if ctx.Dismiss != nil && !ctx.Overlay.NonCapturing {
		if dismissLabel == "" {
			dismissLabel = "Close"
		}
		dismiss := ctx.Dismiss
		btns = append(btns, ui.Button{
			Common: ui.Common{
				Key:     "close",
				Role:    "hermes.overlay.close",
				OnClick: func(*tern.Action) { dismiss() },
			},
			Text:    dismissLabel,
			Keys:    []string{"escape"},
			Variant: ui.ButtonQuiet,
			Size:    ui.SizeSM,
		})
	}
	hintEl := ui.Text{
		Common: ui.Common{Key: "hint", Role: "hermes.overlay.hint"},
		Spans:  []ui.Span{{T: hint, S: "dim"}},
	}
	if len(btns) == 0 {
		return hintEl
	}
	return ui.Row{
		Common:  ui.Common{Key: "foot"},
		Align:   ui.AlignCenter,
		Justify: ui.JustifyBetween,
		Children: []tern.Element{
			hintEl,
			ui.Row{
				Common:   ui.Common{Key: "btns"},
				Gap:      ui.GapSM,
				Children: btns,
			},
		},
	}
}

func isUnifiedDiffLines(title string, lines []string) bool {
	if strings.EqualFold(strings.TrimSpace(title), "Diff") {
		for _, l := range lines {
			if strings.HasPrefix(l, "diff --git ") || strings.HasPrefix(l, "@@ ") || strings.HasPrefix(l, "--- ") {
				return true
			}
		}
	}
	return false
}

func buildHermesPagerOverlay(ctx ternfe.OverlayContext, d hermesPagerOverlayData) tern.Element {
	title := strings.TrimSpace(d.Title)
	if title == "" {
		title = "Pager"
	}
	pageSize := d.PageSize
	if pageSize <= 0 {
		pageSize = 26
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
	var visible []string
	if len(d.Lines) > 0 {
		visible = d.Lines[offset:end]
	}

	meta := fmt.Sprintf("%d lines", len(d.Lines))
	if len(d.Lines) > 0 {
		meta = fmt.Sprintf("lines %d-%d of %d", offset+1, end, len(d.Lines))
	}
	hint := "↑↓/jk line · Enter/Space/PgDn page · b/PgUp back · g/G top/bottom · Esc/q close"
	if end < len(d.Lines) {
		hint = fmt.Sprintf("%s (%d/%d)", hint, end, len(d.Lines))
	}

	pageText := strings.Join(visible, "\n")
	var content tern.Element
	if isUnifiedDiffLines(title, d.Lines) {
		content = ui.Diff{
			Common: ui.Common{Key: "diff", Role: "hermes.overlay.pager.diff"},
			Text:   pageText,
		}
	} else {
		content = ui.Code{
			Common: ui.Common{Key: "text", Role: "hermes.overlay.pager.text"},
			Text:   pageText,
			Lang:   "text",
			Wrap:   true,
		}
	}

	return ui.Overlay{
		Common: ui.Common{Key: ctx.ID, Role: "hermes.overlay.pager"},
		Modal:  !ctx.Overlay.NonCapturing,
		Anchor: ui.AnchorCenter,
		Size:   ui.SizeLG,
		Head:   ui.T(title),
		Meta:   ui.T(meta),
		Children: []tern.Element{
			ui.Scroll{
				Common:   ui.Common{Key: "scroll"},
				Bar:      ui.BarAuto,
				Children: []tern.Element{content},
			},
			hermesOverlayFoot(ctx, hint, "", "Close"),
		},
	}
}

func buildHermesModelPickerOverlay(ctx ternfe.OverlayContext, d hermesModelPickerOverlayData) tern.Element {
	var (
		head         string
		meta         string
		items        []tern.Element
		selID        string
		hint         string
		confirmLabel string
		dismissLabel string
	)
	appendMeta := func(part string) {
		if part == "" {
			return
		}
		if meta != "" {
			meta += " · "
		}
		meta += part
	}

	switch d.Stage {
	case "reasoning":
		head = "Reasoning Effort (step 3/3)"
		appendMeta(d.PendingModel)
		if d.PersistGlobal {
			appendMeta("scope: global")
		}
		hint = "↑↓/jk select · Enter confirm · Ctrl+G global · Esc back · q close"
		confirmLabel = "Confirm"
		dismissLabel = "Back"
		for i, label := range d.ReasoningRows {
			key := strconv.Itoa(i)
			prefix := "  "
			if i == d.ReasoningIdx {
				selID = key
				prefix = "▸ "
			}
			items = append(items, ui.Item{
				Common: ui.Common{Key: key},
				Label:  ui.T(prefix + label),
			})
		}
	case "model":
		head = "Select Model (step 2/3)"
		appendMeta(d.ProviderName)
		if d.PersistGlobal {
			appendMeta("scope: global")
		}
		if d.Filter != "" {
			appendMeta("filter: " + d.Filter)
		}
		hint = "type filter · ↑↓ select · Enter next · Ctrl+G global · Esc back · q close"
		confirmLabel = "Next"
		dismissLabel = "Back"
		for i, m := range d.Models {
			key := strconv.Itoa(i)
			prefix := "  "
			if i == d.ModelIdx {
				selID = key
				prefix = "▸ "
			}
			detail := ""
			if m == d.CurrentModel {
				detail = "current"
			}
			items = append(items, ui.Item{
				Common: ui.Common{Key: key},
				Label:  ui.T(prefix + m),
				Detail: ui.T(detail),
			})
		}
	default:
		head = "Select Provider (step 1/3)"
		if d.CurrentModel != "" {
			appendMeta("current: " + d.CurrentModel)
		}
		if d.PersistGlobal {
			appendMeta("scope: global")
		}
		if d.Filter != "" {
			appendMeta("filter: " + d.Filter)
		}
		hint = "type filter · ↑↓ select · Enter open · Ctrl+G global · Esc/q close"
		confirmLabel = "Open"
		dismissLabel = "Close"
		for i, p := range d.Providers {
			key := strconv.Itoa(i)
			prefix := "  "
			if i == d.ProviderIdx {
				selID = key
				prefix = "▸ "
			}
			val := fmt.Sprintf("%d models", p.TotalModels)
			if !p.Authenticated {
				val = "needs setup"
			}
			detail := ""
			if p.IsCurrent {
				detail = "current"
			}
			items = append(items, ui.Item{
				Common: ui.Common{Key: key},
				Label:  ui.T(prefix + p.Name),
				Detail: ui.T(detail),
				Value:  ui.T(val),
			})
		}
	}

	var body []tern.Element
	if d.Warning != "" {
		body = append(body, ui.Text{
			Common: ui.Common{Key: "warn", Tone: ui.ToneWarning},
			Text:   d.Warning,
		})
	}
	if d.Notice != "" {
		body = append(body, ui.Text{
			Common: ui.Common{Key: "notice", Tone: ui.ToneWarning},
			Text:   d.Notice,
		})
	}
	if d.Err != "" {
		body = append(body, ui.Text{
			Common: ui.Common{Key: "err", Tone: ui.ToneError},
			Text:   d.Err,
		})
	}
	body = append(body, ui.List{
		CommonWithoutMax: ui.CommonWithoutMax{Key: "list", Role: "hermes.overlay.model.list"},
		Selected:         selID,
		Filter:           d.Filter,
		Max:              ui.MaxLines(12),
		Children:         items,
	})

	return ui.Overlay{
		Common:   ui.Common{Key: ctx.ID, Role: "hermes.overlay.model_picker"},
		Modal:    !ctx.Overlay.NonCapturing,
		Anchor:   ui.AnchorCenter,
		Size:     ui.SizeMD,
		Head:     ui.T(head),
		Meta:     ui.T(meta),
		Children: append(body, hermesOverlayFoot(ctx, hint, confirmLabel, dismissLabel)),
	}
}

func buildHermesSessionsOverlay(ctx ternfe.OverlayContext, d hermesSessionsOverlayData) tern.Element {
	items := make([]tern.Element, 0, len(d.Rows)+1)
	selID := strconv.Itoa(d.Selected)

	newPrefix := "  "
	if d.Selected == 0 {
		newPrefix = "▸ "
	}
	newDetail := d.DraftModel
	if d.Draft != "" {
		newDetail = d.Draft
	}
	items = append(items, ui.Item{
		Common: ui.Common{Key: "0"},
		Label:  ui.T(newPrefix + "+ new session"),
		Detail: ui.T(newDetail),
	})
	for i, r := range d.Rows {
		rowIdx := i + 1
		key := strconv.Itoa(rowIdx)
		prefix := "  "
		if d.Selected == rowIdx {
			prefix = "▸ "
		}
		title := r.Title
		if title == "" {
			title = "(untitled)"
		}
		detail := r.Kind
		if r.Current {
			detail = "current · " + r.Status
		} else if r.Age != "" {
			detail = fmt.Sprintf("%s · %d msgs", r.Age, r.MessageCount)
		}
		val := r.Model
		if r.ConfirmDel {
			val = "press d again to delete"
		}
		items = append(items, ui.Item{
			Common: ui.Common{Key: key},
			Label:  ui.T(prefix + title),
			Detail: ui.T(detail),
			Value:  ui.T(val),
		})
	}

	hint := "↑↓/jk select · Enter open · Ctrl+N new · d delete · Esc/q close"
	confirmLabel := "Open"
	if d.Selected == 0 {
		hint = "type prompt · Enter start new · ↓ list · Esc close"
		confirmLabel = "New session"
	}

	var body []tern.Element
	if d.Err != "" {
		body = append(body, ui.Text{
			Common: ui.Common{Key: "err", Tone: ui.ToneError},
			Text:   d.Err,
		})
	}
	body = append(body, ui.List{
		CommonWithoutMax: ui.CommonWithoutMax{Key: "list", Role: "hermes.overlay.sessions.list"},
		Selected:         selID,
		Max:              ui.MaxLines(12),
		Children:         items,
	})

	return ui.Overlay{
		Common:   ui.Common{Key: ctx.ID, Role: "hermes.overlay.sessions"},
		Modal:    !ctx.Overlay.NonCapturing,
		Anchor:   ui.AnchorCenter,
		Size:     ui.SizeLG,
		Head:     ui.T("Sessions"),
		Meta:     ui.T(fmt.Sprintf("%d live · %d resumable", d.LiveCount, d.ResumableCount)),
		Children: append(body, hermesOverlayFoot(ctx, hint, confirmLabel, "Close")),
	}
}

func buildHermesSkillsHubOverlay(ctx ternfe.OverlayContext, d hermesSkillsHubOverlayData) tern.Element {
	var (
		head         string
		meta         string
		body         []tern.Element
		selID        string
		hint         string
		confirmLabel string
		dismissLabel string
	)
	if d.Err != "" {
		body = append(body, ui.Text{
			Common: ui.Common{Key: "err", Tone: ui.ToneError},
			Text:   d.Err,
		})
	}

	switch d.Stage {
	case "actions":
		head = d.SkillName
		meta = d.SelectedCat
		hint = "i reinspect · x reinstall · Enter/Esc back · q close"
		dismissLabel = "Back"
		if d.SkillDesc != "" {
			body = append(body, ui.Text{
				Common: ui.Common{Key: "desc"},
				Text:   d.SkillDesc,
			})
		}
		if d.SkillPath != "" {
			body = append(body, ui.Text{
				Common: ui.Common{Key: "path"},
				Text:   "path: " + d.SkillPath,
			})
		}
	case "skill":
		head = d.SelectedCat
		meta = fmt.Sprintf("%d skill(s)", len(d.Skills))
		hint = "↑/↓ select · Enter open · 1-9,0 quick · Esc back · q close"
		confirmLabel = "Open"
		dismissLabel = "Back"
		items := make([]tern.Element, 0, len(d.Skills))
		for i, sk := range d.Skills {
			key := strconv.Itoa(i)
			prefix := "  "
			if i == d.Selected {
				selID = key
				prefix = "▸ "
			}
			items = append(items, ui.Item{
				Common: ui.Common{Key: key},
				Label:  ui.T(fmt.Sprintf("%s%d. %s", prefix, i+1, sk)),
			})
		}
		body = append(body, ui.List{
			CommonWithoutMax: ui.CommonWithoutMax{Key: "list", Role: "hermes.overlay.skills.list"},
			Selected:         selID,
			Max:              ui.MaxLines(12),
			Children:         items,
		})
	default:
		head = "Skills Hub"
		meta = "select a category"
		hint = "↑/↓ select · Enter open · 1-9,0 quick · Esc/q cancel"
		confirmLabel = "Open"
		dismissLabel = "Close"
		items := make([]tern.Element, 0, len(d.Categories))
		for i, cat := range d.Categories {
			key := strconv.Itoa(i)
			prefix := "  "
			if i == d.Selected {
				selID = key
				prefix = "▸ "
			}
			cnt := 0
			if i < len(d.CategoryCount) {
				cnt = d.CategoryCount[i]
			}
			items = append(items, ui.Item{
				Common: ui.Common{Key: key},
				Label:  ui.T(fmt.Sprintf("%s%d. %s", prefix, i+1, cat)),
				Value:  ui.T(fmt.Sprintf("%d skills", cnt)),
			})
		}
		body = append(body, ui.List{
			CommonWithoutMax: ui.CommonWithoutMax{Key: "list", Role: "hermes.overlay.skills.list"},
			Selected:         selID,
			Max:              ui.MaxLines(12),
			Children:         items,
		})
	}

	return ui.Overlay{
		Common:   ui.Common{Key: ctx.ID, Role: "hermes.overlay.skills_hub"},
		Modal:    !ctx.Overlay.NonCapturing,
		Anchor:   ui.AnchorCenter,
		Size:     ui.SizeMD,
		Head:     ui.T(head),
		Meta:     ui.T(meta),
		Children: append(body, hermesOverlayFoot(ctx, hint, confirmLabel, dismissLabel)),
	}
}

func buildHermesJourneyOverlay(ctx ternfe.OverlayContext, d hermesJourneyOverlayData) tern.Element {
	head := "Journey"
	meta := "learned skills & memories over time"
	hint := "↑↓/jk move · Enter/→ open · e edit · d delete · g/G top/bottom · q close"
	var lines []string
	if d.Mode == "item" && d.Item != nil {
		node := d.Item
		label := node.FullLabel
		if label == "" {
			label = node.Label
		}
		head = node.Glyph + " " + label
		if d.ItemBucket != "" {
			meta = d.ItemBucket + " · " + node.Meta
		} else {
			meta = node.Meta
		}
		body := node.Body
		if strings.TrimSpace(body) == "" {
			body = "No additional detail recorded yet."
		}
		lines = strings.Split(body, "\n")
		hint = "↑↓/jk scroll · PgUp/PgDn page · e edit · d delete · Esc/← back · q close"
	} else if d.Count == 0 {
		lines = []string{"No learning yet — your learned skills and memories will start mapping out here as you use Hermes.", "", "Esc/q close"}
	} else {
		var legend []string
		for _, it := range d.Legend {
			legend = append(legend, it.Glyph+" "+it.Label)
		}
		lines = append(lines, strings.Join(legend, "   "))
		if len(d.Categories) > 0 {
			var cats []string
			for _, it := range d.Categories {
				cats = append(cats, it.Glyph+" "+it.Label)
			}
			lines = append(lines, strings.Join(cats, "  "))
		}
		lines = append(lines, "")
		for _, row := range d.Grid {
			lines = append(lines, journeyRowText(row))
		}
		axisGap := 40 - visibleWidth(d.Axis.Start) - visibleWidth(d.Axis.End)
		if axisGap < 1 {
			axisGap = 1
		}
		lines = append(lines, d.Axis.Start+strings.Repeat(" ", axisGap)+d.Axis.End, "")
		start := d.Cursor - 8
		if start < 0 {
			start = 0
		}
		end := start + 16
		if end > len(d.Tree) {
			end = len(d.Tree)
		}
		for idx := start; idx < end; idx++ {
			row := d.Tree[idx]
			active := idx == d.Cursor
			pfx := "  "
			if active {
				pfx = "▸ "
			}
			switch row.Kind {
			case "gap":
				lines = append(lines, "")
			case "slice":
				lines = append(lines, pfx+row.BucketLabel+journeySliceMeta(row))
			case "node":
				if row.Node == nil {
					continue
				}
				rail := "├─"
				if row.Last {
					rail = "└─"
				}
				label := row.Node.FullLabel
				if label == "" {
					label = row.Node.Label
				}
				extra := ""
				if row.Node.Body != "" {
					extra = "  ›"
				}
				lines = append(lines, pfx+rail+" "+row.Node.Glyph+" "+label+"  "+row.Node.Meta+extra)
			}
		}
		lines = append(lines, "")
		if len(d.Summary) > 0 {
			lines = append(lines, strings.Join(d.Summary, " · "))
		}
	}
	if d.Notice != "" {
		lines = append(lines, "", d.Notice)
	}
	return ui.Overlay{
		Common: ui.Common{Key: ctx.ID, Role: "hermes.overlay.journey"},
		Modal:  !ctx.Overlay.NonCapturing,
		Anchor: ui.AnchorCenter,
		Size:   ui.SizeLG,
		Head:   ui.T(head),
		Meta:   ui.T(meta),
		Children: []tern.Element{
			ui.Scroll{
				Common: ui.Common{Key: "scroll"},
				Children: []tern.Element{
					ui.Code{
						Common: ui.Common{Key: "text", Role: "hermes.overlay.journey.text"},
						Text:   strings.Join(lines, "\n"),
						Lang:   "text",
						Wrap:   true,
					},
				},
			},
			hermesOverlayFoot(ctx, hint, "", "Close"),
		},
	}
}

func buildHermesFallbackDecodedOverlay(ctx ternfe.OverlayContext, kind, raw string) tern.Element {
	title := "Overlay"
	if kind != "" {
		title = hermesToolDisplayName(kind)
	}
	return ui.Overlay{
		Common: ui.Common{Key: ctx.ID, Role: "hermes.overlay.decoded"},
		Modal:  !ctx.Overlay.NonCapturing,
		Anchor: ui.AnchorCenter,
		Size:   ui.SizeMD,
		Head:   ui.T(title),
		Children: []tern.Element{
			ui.Scroll{
				Common: ui.Common{Key: "scroll"},
				Children: []tern.Element{
					ui.Code{
						Common: ui.Common{Key: "raw"},
						Text:   raw,
						Lang:   "json",
						Wrap:   true,
					},
				},
			},
			hermesOverlayFoot(ctx, "Esc close", "", "Close"),
		},
	}
}
