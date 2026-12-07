package frontend

import (
	"runtime"
	"strings"
	"time"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
)

const (
	multiClickWindow = 500 * time.Millisecond
	inputMultiClick  = 400 * time.Millisecond
)

// handleMouseInputLocked dispatches SGR mouse press/drag/release events for:
//   - Transcript click-to-toggle tool-trail / subagent accordion headers
//   - Transcript hyperlink click (OSC-8 or plain URL)
//   - Transcript click-drag / double-click word / triple-click line selection
//   - Transcript right-click copy selection
//   - Composer left-click cursor placement, multi-click select-all, drag selection,
//     and right-click copy-or-paste
//
// Returns (handled, postUnlockFn).
func (s *session) handleMouseInputLocked(ev sgrMouseEvent) (bool, func()) {
	// Wheel events are handled by parseScrollInputLocked.
	if ev.button == 64 || ev.button == 65 {
		return false, nil
	}

	inComposer := s.lastComposerStart >= 0 &&
		ev.row >= s.lastComposerStart &&
		ev.row < s.lastComposerStart+s.lastComposerRows

	// Right-click (button == 2, press).
	if ev.button == 2 && !ev.release && !ev.motion {
		if inComposer {
			if ed, ok := s.findEditorLocked(); ok {
				runes := []rune(ed.Text)
				if lo, hi, hasSel := s.inputSel.selRange(len(runes)); hasSel {
					copied := string(runes[lo:hi])
					s.inputSel.clear()
					_ = s.paintLocked()
					return true, func() { writeClipboardSystem(s.env.Out, s.env.Getenv, copied) }
				}
				// No composer selection -> paste clipboard into composer.
				return true, func() {
					if clip := readClipboardSystem(); clip != "" {
						s.pasteTextIntoEditor(clip)
					}
				}
			}
		}
		if s.transcriptSel.hasSelection() {
			copied := extractSelectedTranscriptText(&s.transcriptSel, s.lastPlainRows, s.lastSoftWrap, s.lastNoSelectLeft)
			s.transcriptSel.clear()
			_ = s.paintLocked()
			if copied != "" {
				return true, func() { writeClipboardSystem(s.env.Out, s.env.Getenv, copied) }
			}
			return true, nil
		}
		return true, nil
	}

	if s.mouseClicksDisabled() {
		return false, nil
	}

	// Left-button mouse interactions.
	if ev.button == 0 {
		// Release.
		if ev.release {
			if s.inputSel.dragging {
				s.inputSel.dragging = false
				var autoCopy string
				if runtime.GOOS == "darwin" {
					if ed, ok := s.findEditorLocked(); ok {
						runes := []rune(ed.Text)
						if lo, hi, hasSel := s.inputSel.selRange(len(runes)); hasSel {
							autoCopy = string(runes[lo:hi])
						}
					}
				}
				_ = s.paintLocked()
				if autoCopy != "" {
					return true, func() { writeClipboardSystem(s.env.Out, s.env.Getenv, autoCopy) }
				}
				return true, nil
			}
			if s.transcriptSel.isDragging {
				wasDrag := s.transcriptSel.hasSelection()
				s.transcriptSel.finish()
				if !wasDrag {
					// Bare click (no drag) in transcript -> check toggle hitboxes first, then hyperlink.
					s.transcriptSel.clear()
					for _, hit := range s.lastToggleHits {
						if hit.viewportRow == ev.row {
							if ev.shift || ev.ctrl {
								// Shift+click / Ctrl+click expands or collapses all sections uniformly.
								target := !s.isSectionExpandedLocked(hit.sectionKey)
								for _, all := range s.lastToggleHits {
									s.sectionExpanded[all.sectionKey] = target
								}
							} else {
								s.sectionExpanded[hit.sectionKey] = !s.isSectionExpandedLocked(hit.sectionKey)
							}
							_ = s.paintLocked()
							return true, nil
						}
					}
					if ev.row >= 0 && ev.row < len(s.lastComposed) {
						if u := extractHyperlinkAt(s.lastComposed[ev.row], ev.col); u != "" {
							_ = s.paintLocked()
							return true, func() { _ = openExternalURL(u) }
						}
					}
				} else if runtime.GOOS == "darwin" {
					copied := extractSelectedTranscriptText(&s.transcriptSel, s.lastPlainRows, s.lastSoftWrap, s.lastNoSelectLeft)
					_ = s.paintLocked()
					if copied != "" {
						return true, func() { writeClipboardSystem(s.env.Out, s.env.Getenv, copied) }
					}
					return true, nil
				}
				_ = s.paintLocked()
				return true, nil
			}
			return true, nil
		}

		// Motion while dragging.
		if ev.motion {
			if s.inputSel.dragging {
				if ed, ok := s.findEditorLocked(); ok {
					localRow := ev.row - s.lastComposerStart
					localCol := max(ev.col-3, 0)
					off := composerOffsetFromPos(ed.Text, s.cols-3, localRow, localCol)
					s.inputSel.focus = off
					_ = s.paintLocked()
					if s.env.Edit != nil {
						edit := buildEditorEdit(ed, off, off, "", off)
						return true, func() { s.env.Edit(edit) }
					}
				}
				return true, nil
			}
			if s.transcriptSel.isDragging {
				row := min(max(ev.row, 0), max(s.lastTranscriptH-1, 0))
				col := min(max(ev.col, 0), max(s.cols-1, 0))
				s.transcriptSel.update(row, col)
				_ = s.paintLocked()
				return true, nil
			}
			return true, nil
		}

		// Press.
		if inComposer {
			s.transcriptSel.clear()
			if ed, ok := s.findEditorLocked(); ok {
				localRow := ev.row - s.lastComposerStart
				localCol := max(ev.col-3, 0)
				off := composerOffsetFromPos(ed.Text, s.cols-3, localRow, localCol)
				now := time.Now()
				if now.Sub(s.inputSel.lastClickAt) <= inputMultiClick && s.inputSel.lastClickOffset == off && len([]rune(ed.Text)) > 0 {
					// Multi-click selects all text in composer (upstream textInput.tsx:1826).
					s.inputSel.anchor = 0
					s.inputSel.focus = len([]rune(ed.Text))
					s.inputSel.dragging = false
					s.inputSel.lastClickAt = now
					_ = s.paintLocked()
					return true, nil
				}
				s.inputSel.lastClickAt = now
				s.inputSel.lastClickOffset = off
				s.inputSel.anchor = off
				s.inputSel.focus = off
				s.inputSel.dragging = true
				_ = s.paintLocked()
				if s.env.Edit != nil {
					edit := buildEditorEdit(ed, off, off, "", off)
					return true, func() { s.env.Edit(edit) }
				}
			}
			return true, nil
		}

		// Press inside transcript region.
		if ev.row >= 0 && ev.row < s.lastTranscriptH {
			s.inputSel.clear()
			now := time.Now()
			sameSpot := now.Sub(s.transcriptSel.lastClickAt) <= multiClickWindow &&
				absInt(ev.row-s.transcriptSel.lastClickRow) <= 1 &&
				absInt(ev.col-s.transcriptSel.lastClickCol) <= 1
			if sameSpot {
				s.transcriptSel.clickCount++
			} else {
				s.transcriptSel.clickCount = 1
			}
			s.transcriptSel.lastClickAt = now
			s.transcriptSel.lastClickRow = ev.row
			s.transcriptSel.lastClickCol = ev.col

			switch s.transcriptSel.clickCount {
			case 2:
				plain := ""
				if ev.row < len(s.lastPlainRows) {
					plain = s.lastPlainRows[ev.row]
				}
				s.transcriptSel.selectWordAt(ev.row, ev.col, plain)
			case 3:
				s.transcriptSel.selectLineAt(ev.row, s.cols)
				s.transcriptSel.clickCount = 0
			default:
				s.transcriptSel.start(ev.row, ev.col, ev.alt)
			}
			_ = s.paintLocked()
			return true, nil
		}
	}

	return false, nil
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func (s *session) isSectionExpandedLocked(key string) bool {
	if v, ok := s.sectionExpanded[key]; ok {
		return v
	}
	// Default: thinking collapsed unless expanded; tools expanded by default.
	if strings.HasPrefix(key, "tools:") {
		return true
	}
	return false
}

// handleComposerKeyInputLocked handles composer selection (Shift+Left/Right/Home/End),
// Cmd+A select-all, Cmd+C copy selection, Ctrl+Y / Cmd+Shift+Z redo, Alt+V / Ctrl+V paste,
// and delete/replace active selection.
func (s *session) handleComposerKeyInputLocked(data string) (bool, func()) {
	ed, ok := s.findEditorLocked()
	if !ok {
		return false, nil
	}
	runes := []rune(ed.Text)
	cur := utf16OffsetToRuneOffset(ed.Text, ed.Cursor)
	if s.pendingFocusCursor >= 0 && s.pendingFocusCursor <= len(runes) {
		cur = s.pendingFocusCursor
	}
	lo, hi, hasSel := s.inputSel.selRange(len(runes))
	// Esc clears active transcript or composer selection first.
	if tui.MatchesKey(data, tui.Key.Escape) {
		if s.transcriptSel.hasSelection() {
			s.transcriptSel.clear()
			_ = s.paintLocked()
			return true, nil
		}
		if hasSel {
			s.inputSel.clear()
			_ = s.paintLocked()
			return true, nil
		}
		return false, nil
	}

	// Shift+Left / Shift+Right / Shift+Home / Shift+End extend composer selection.
	if tui.MatchesKey(data, tui.Key.Shift(tui.Key.Left)) ||
		tui.MatchesKey(data, tui.Key.Shift(tui.Key.Right)) ||
		tui.MatchesKey(data, tui.Key.Shift(tui.Key.Home)) ||
		tui.MatchesKey(data, tui.Key.Shift(tui.Key.End)) {
		if s.inputSel.anchor < 0 {
			s.inputSel.anchor = cur
		}
		nextCur := cur
		switch {
		case tui.MatchesKey(data, tui.Key.Shift(tui.Key.Left)):
			if nextCur > 0 {
				nextCur--
			}
		case tui.MatchesKey(data, tui.Key.Shift(tui.Key.Right)):
			if nextCur < len(runes) {
				nextCur++
			}
		case tui.MatchesKey(data, tui.Key.Shift(tui.Key.Home)):
			nextCur = 0
		case tui.MatchesKey(data, tui.Key.Shift(tui.Key.End)):
			nextCur = len(runes)
		}
		s.inputSel.focus = nextCur
		s.pendingFocusCursor = nextCur
		// Optimistically update the cached editor cursor so rapid Shift+Left bursts
		// in a single terminal read advance the selection on every keystroke.
		for i := range s.dockNodes {
			if e, ok := s.dockNodes[i].node.(fe.Editor); ok {
				e.Cursor = runeOffsetToUTF16(e.Text, nextCur)
				s.dockNodes[i].node = e
				break
			}
		}
		_ = s.paintLocked()
		if s.env.Edit != nil {
			edit := buildEditorEdit(ed, nextCur, nextCur, "", nextCur)
			return true, func() { s.env.Edit(edit) }
		}
		return true, nil
	}

	// Ctrl+Y or Ctrl+Shift+Z -> Redo from redoStack.
	if tui.MatchesKey(data, tui.Key.Ctrl("y")) || tui.MatchesKey(data, tui.Key.CtrlShift("z")) {
		if len(s.inputSel.redoStack) > 0 {
			snap := s.inputSel.redoStack[len(s.inputSel.redoStack)-1]
			s.inputSel.redoStack = s.inputSel.redoStack[:len(s.inputSel.redoStack)-1]
			s.inputSel.clear()
			if s.env.Edit != nil {
				edit := buildEditorEdit(ed, 0, len(runes), snap.text, snap.cursor)
				return true, func() { s.env.Edit(edit) }
			}
		}
		return true, nil
	}

	// Ctrl+Z -> snapshot current state for Redo, then delegate Undo to PiG.
	if tui.MatchesKey(data, tui.Key.Ctrl("z")) {
		s.inputSel.redoStack = append(s.inputSel.redoStack, editorSnapshot{text: ed.Text, cursor: cur})
		s.inputSel.clear()
		if s.env.Undo != nil {
			return true, func() { s.env.Undo() }
		}
		return false, nil
	}

	// Alt+V / Ctrl+V -> paste clipboard text (collapsing multi-line pastes into [[ ... ]] chip).
	if data == "\x1bv" || data == "\x1bV" || data == "\x16" {
		return true, func() {
			if clip := readClipboardSystem(); clip != "" {
				s.pasteTextIntoEditor(clip)
			}
		}
	}

	// If composer has an active selection:
	if hasSel {
		// Backspace / Delete deletes the selected range.
		if tui.MatchesKey(data, tui.Key.Backspace) || tui.MatchesKey(data, tui.Key.Delete) {
			s.inputSel.clear()
			if s.env.Edit != nil {
				edit := buildEditorEdit(ed, lo, hi, "", lo)
				return true, func() { s.env.Edit(edit) }
			}
			return true, nil
		}
		// Plain Left / Right collapses selection to start / end.
		if tui.MatchesKey(data, tui.Key.Left) {
			s.inputSel.clear()
			_ = s.paintLocked()
			if s.env.Edit != nil {
				edit := buildEditorEdit(ed, lo, lo, "", lo)
				return true, func() { s.env.Edit(edit) }
			}
			return true, nil
		}
		if tui.MatchesKey(data, tui.Key.Right) {
			s.inputSel.clear()
			_ = s.paintLocked()
			if s.env.Edit != nil {
				edit := buildEditorEdit(ed, hi, hi, "", hi)
				return true, func() { s.env.Edit(edit) }
			}
			return true, nil
		}
	}

	// Expand paste chips before Enter submit if any exist.
	if tui.MatchesKey(data, tui.Key.Enter) && len(s.inputSel.pasteChips) > 0 && ed.Sendable && s.env.Send != nil {
		expanded := s.inputSel.expandPasteChips(ed.Text)
		s.inputSel.pasteChips = nil
		s.inputSel.expanded = nil
		s.inputSel.clear()
		edit := buildEditorEdit(ed, 0, len(runes), "", 0)
		return true, func() {
			if s.env.Edit != nil {
				s.env.Edit(edit)
			}
			s.env.Send(expanded)
		}
	}

	// Any other key clears selection highlight.
	if hasSel && !strings.HasPrefix(data, "\x1b[<") {
		s.inputSel.clear()
	}
	return false, nil
}

// pasteTextIntoEditor inserts pasted text into the editor, collapsing multi-line
// pastes (>= 4 lines or >= 200 chars) into an upstream-style `[[ ... ]]` chip.
func (s *session) pasteTextIntoEditor(clip string) {
	s.mu.Lock()
	ed, ok := s.findEditorLocked()
	if !ok || s.env.Edit == nil {
		s.mu.Unlock()
		return
	}
	normalized := strings.ReplaceAll(strings.ReplaceAll(clip, "\r\n", "\n"), "\r", "\n")
	normalized = strings.TrimRight(normalized, "\n")
	if normalized == "" {
		s.mu.Unlock()
		return
	}
	runes := []rune(ed.Text)
	from := utf16OffsetToRuneOffset(ed.Text, ed.Cursor)
	to := from
	if lo, hi, hasSel := s.inputSel.selRange(len(runes)); hasSel {
		from, to = lo, hi
		s.inputSel.clear()
	}
	insert := normalized
	lineCount := strings.Count(normalized, "\n") + 1
	if lineCount >= 4 || len([]rune(normalized)) >= 200 {
		label := pasteTokenLabel(normalized, lineCount)
		s.inputSel.pasteChips = append(s.inputSel.pasteChips, composerPasteChip{
			label: label,
			text:  normalized,
		})
		insert = label
	}
	newCur := from + len([]rune(insert))
	edit := buildEditorEdit(ed, from, to, insert, newCur)
	s.mu.Unlock()
	s.env.Edit(edit)
}

func (s *session) collectUserPromptsLocked() []string {
	var targets []string
	for _, entry := range s.mainNodes {
		if md, ok := entry.node.(fe.MarkdownText); ok && md.Role == fe.RoleUser {
			if txt := strings.TrimSpace(md.Text); txt != "" {
				targets = append(targets, txt)
			}
		}
	}
	return targets
}

// handleRewindInputLocked handles RewindBrowse navigation (←/h older, →/l newer,
// Enter edit into composer, f fork via /fork, Esc/q close), porting rewindBrowse.tsx.
func (s *session) handleRewindInputLocked(data string) (bool, func()) {
	if len(s.rewind.Targets) == 0 {
		s.rewind.Active = false
		return false, nil
	}
	switch {
	case tui.MatchesKey(data, tui.Key.Escape), data == "q", data == "Q":
		s.rewind.Active = false
		return true, nil
	case tui.MatchesKey(data, tui.Key.Left), data == "h":
		if s.rewind.Idx > 0 {
			s.rewind.Idx--
		}
		return true, nil
	case tui.MatchesKey(data, tui.Key.Right), data == "l":
		if s.rewind.Idx < len(s.rewind.Targets)-1 {
			s.rewind.Idx++
		}
		return true, nil
	case tui.MatchesKey(data, tui.Key.Enter):
		chosen := s.rewind.Targets[s.rewind.Idx]
		s.rewind.Active = false
		if ed, ok := s.findEditorLocked(); ok && s.env.Edit != nil {
			edit := buildEditorEdit(ed, 0, len([]rune(ed.Text)), chosen, len([]rune(chosen)))
			return true, func() { s.env.Edit(edit) }
		}
		return true, nil
	case data == "f", data == "F":
		s.rewind.Active = false
		if s.env.Send != nil {
			return true, func() { s.env.Send("/fork") }
		}
		return true, nil
	default:
		// Any other key closes rewind browse and lets the composer handle it.
		s.rewind.Active = false
		return false, nil
	}
}
