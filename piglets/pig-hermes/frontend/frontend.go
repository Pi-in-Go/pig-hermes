// Package frontend is pig-hermes's native Hermes TUI frontend slot member
// (inherited automatically by oh-my-hermes-pig via extends:).
//
// It implements PiG's extensions/sdk/frontend.Frontend contract (D91) and
// renders the interactive session in Hermes Agent's real ui-tui visual language:
//   - Floating double-bordered FloatBox (╔═══╗ / ║ ... ║ / ╚═══╝) ABOVE the
//     composer for slash-command and @-file autocomplete suggestions (up to 16
//     rows, 2-column aligned name + description, active selection chip).
//   - Borderless Hermes `❯ ` prompt composer (with `$ ` in shell mode and
//     placeholder hint when empty).
//   - Single-line Hermes StatusRule (`─ status │ model │ ctx bar │ cwd`)
//     anchored above the composer.
//   - Double-bordered FloatBox rendering for /model, /settings, selectors,
//     confirm dialogs, and overlays.
//   - Hermes-styled transcript (user prompt rows, assistant markdown, thinking
//     blocks, and compact `┊ ` tool cards).
package frontend

import (
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
	ternfe "github.com/MichaelKinsy/pigpen/piglets/pig-tern/frontend"
)

// Frontend is the member's factory, the symbol the Piglet build registers.
func Frontend() fe.Frontend {
	return ternfe.Or(newHermesNativeFrontend(), &hermesFrontend{})
}

type hermesFrontend struct{}

func (f *hermesFrontend) Open(env fe.Env) (fe.Session, error) {
	if env.Getenv != nil && env.Getenv("PIG_HERMES_STOCK_TUI") == "1" {
		return nil, nil
	}
	cols := env.Columns
	rows := 24
	if c, r, ok := queryTerminalSize(); ok {
		if c > 0 {
			cols = c
		}
		if r > 0 {
			rows = r
		}
	}
	if cols <= 0 {
		cols = 80
	}
	s := &session{
		env:                env,
		cols:               cols,
		rows:               rows,
		theme:              defaultPalette(),
		colorPolicy:        resolveTerminalColorPolicy(env.Getenv),
		syncOutput:         isSynchronizedOutputSupported(env.Getenv),
		mouseMode:          MouseModeButtons,
		mainNodes:          make([]treeNode, 0, 16),
		dockNodes:          make([]treeNode, 0, 6),
		overlays:           make([]treeNode, 0, 2),
		sectionExpanded:    make(map[string]bool),
		inputSel:           inputSelection{anchor: -1},
		startedAt:          time.Now(),
		placeholder:        pickHermesPlaceholder(),
		welcomeToolsOpen:   true,
		terminalFocused:    true,
		pendingFocusCursor: -1,
		sessionCount:       1,
	}
	s.enterAltScreenLocked()
	s.stopResize = watchResize(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.closed || s.suspended {
			return
		}
		if c, r, ok := queryTerminalSize(); ok {
			changed := c != s.cols || r != s.rows
			s.cols = c
			s.rows = r
			if changed && len(s.prevLines) > 0 {
				s.prevLines = nil
				_ = s.paintLocked()
			}
		}
	})
	return s, nil
}

type treeNode struct {
	id   string
	node fe.Node
}

type formState struct {
	formID     string
	fieldIdx   int
	optIdx     int
	multiCheck map[string]map[string]bool // fieldID -> optionValue -> checked
	singlePick map[string]string          // fieldID -> optionValue
	textVal    map[string]string          // fieldID -> text/number value
}
type session struct {
	mu sync.Mutex

	env   fe.Env
	cols  int
	rows  int
	theme palette
	mark  fe.Mark

	mainNodes []treeNode
	dockNodes []treeNode
	overlays  []treeNode

	// Fullscreen alternate-screen differential renderer state.
	prevLines  []string
	prevWidth  int
	prevHeight int
	cursorRow  int // 0-based hardware cursor row (-1 if hidden)
	cursorCol  int // 0-based hardware cursor col (-1 if hidden)
	inAltScr   bool
	suspended  bool
	closed     bool
	stopResize func()

	// Terminal capability policy (ui-ink color clamping, DEC 2026 gating, mouse presets).
	colorPolicy terminalColorPolicy
	syncOutput  bool
	mouseMode   MouseTrackingMode

	// Transcript viewport scroll state (lines scrolled up from bottom).
	scrollOffset int
	maxScroll    int

	// Rendered viewport tracking for mouse hit-testing, selection, hyperlinks, and toggles.
	lastComposed      []string
	lastPlainRows     []string
	lastSoftWrap      []bool
	lastNoSelectLeft  []int
	lastToggleHits    []toggleHitbox
	lastTranscriptH   int
	lastComposerStart int
	lastComposerRows  int
	sectionExpanded   map[string]bool
	transcriptSel     transcriptSelection
	inputSel          inputSelection
	rewind            RewindBrowseState
	lastEscAt         time.Time

	// Active inline FormCard interaction state.
	form formState
	// Session metadata for upstream-parity StatusRule & rotating placeholder.
	startedAt    time.Time
	placeholder  string
	sessionCount int
	// Extension-pushed chrome & welcome state (__HERMES_CHROME_STATE__, __HERMES_WELCOME_DATA__).
	chromeState        *ChromeState
	welcomeData        *WelcomeData
	welcomeToolsOpen   bool
	welcomeSkillsOpen  bool
	lastFooter         *fe.Footer
	terminalFocused    bool
	pendingFocusCursor int // >= 0 while an async s.env.Edit cursor move is in flight
	pendingSlashEcho   string
	slashEchoByNodeID  map[string]string

	// Busy working indicator ticker.
	spinFrame   int
	spinRunning bool
	spinCancel  chan struct{}
	// Last terminal title emitted via OSC 0/2 (matching upstream useTerminalTitle).
	lastWindowTitle string
}

// Compile-time checks for D91 ScreenSession and StructuredTranscriptSession.
var (
	_ fe.ScreenSession               = (*session)(nil)
	_ fe.StructuredTranscriptSession = (*session)(nil)
	_ fe.HardwareCursorSession       = (*session)(nil)
)

func (s *session) HardwareCursor() (row, col int, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.suspended || s.cursorRow < 0 || s.cursorCol < 0 {
		return 0, 0, false
	}
	return s.cursorRow, s.cursorCol, true
}

func (s *session) Screen() (fe.Screen, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.suspended {
		return fe.Screen{}, false
	}
	cols, rows := s.cols, s.rows
	if cols <= 0 {
		cols = 80
	}
	if rows <= 0 {
		rows = 24
	}
	return fe.Screen{Columns: cols, Rows: rows}, true
}

func (s *session) StructuredTranscript() fe.StructuredTranscriptOptions {
	return fe.StructuredTranscriptOptions{
		Toasts:         true,
		AssistantTurns: true,
		FormCards:      true,
	}
}

func (s *session) mouseEnabled() bool {
	if s.env.Getenv != nil && s.env.Getenv("PIG_HERMES_NO_MOUSE") == "1" {
		return false
	}
	return s.mouseMode != MouseModeOff
}

func (s *session) mouseClicksDisabled() bool {
	return envBoolOn(getenvOrOS(s.env.Getenv, "HERMES_TUI_DISABLE_MOUSE_CLICKS"))
}

func (s *session) setMouseModeLocked(mode MouseTrackingMode) {
	s.mouseMode = mode
	if s.inAltScr && s.env.Out != nil {
		_, _ = io.WriteString(s.env.Out, switchMouseTrackingSequence(mode))
	}
}

func (s *session) enterAltScreenLocked() {
	if s.inAltScr || s.env.Out == nil {
		return
	}
	seq := "\x1b[?1049h\x1b[?7l\x1b[?1004h\x1b[2J\x1b[H"
	if s.mouseEnabled() {
		seq += switchMouseTrackingSequence(s.mouseMode)
	}
	_, _ = io.WriteString(s.env.Out, seq)
	s.inAltScr = true
}

func (s *session) leaveAltScreenLocked() {
	if !s.inAltScr || s.env.Out == nil {
		return
	}
	seq := ""
	if s.mouseEnabled() {
		seq += decDisableMouseAll
	}
	seq += "\x1b[?1004l\x1b[?7h\x1b[?25h\x1b[?1049l"
	_, _ = io.WriteString(s.env.Out, seq)
	s.inAltScr = false
}
func (s *session) InputReady() {}

func (s *session) Columns() (main, dock int) {
	// Returning (0, 0) tells PiG's TuiSurface to use the live terminal width on
	// every frame so resize events automatically reflow main and dock regions.
	return 0, 0
}

func isTerminalQueryResponse(data string) bool {
	if data == "" {
		return false
	}
	if strings.HasPrefix(data, "\x1b]10;") || strings.HasPrefix(data, "\x1b]11;") || strings.HasPrefix(data, "\x1b]4;") {
		return true
	}
	if strings.HasPrefix(data, "\x1b[?") && strings.HasSuffix(data, "c") {
		return true
	}
	if strings.HasPrefix(data, "\x1b[?997;") && strings.HasSuffix(data, "n") {
		return true
	}
	return false
}

type ctrlCComposerAction int

const (
	ctrlCActionClear ctrlCComposerAction = iota
	ctrlCActionInterrupt
	ctrlCActionExit
)

// resolveCtrlCComposerAction ports upstream ui-tui/src/app/useInputHandlers.ts:86-100:
// non-empty composer always clears (even mid-stream), else busy interrupts, else exit.
func resolveCtrlCComposerAction(hasDraft, busy bool) ctrlCComposerAction {
	if hasDraft {
		return ctrlCActionClear
	}
	if busy {
		return ctrlCActionInterrupt
	}
	return ctrlCActionExit
}

func (s *session) HandleInput(data string) bool {
	// DEC 1004 focus reporting (CSI I = focused, CSI O = blurred).
	if data == "\x1b[I" || data == "\x1b[O" {
		s.mu.Lock()
		s.terminalFocused = data == "\x1b[I"
		s.mu.Unlock()
		return true
	}
	if isTerminalQueryResponse(data) {
		return false
	}
	// Ignore Kitty key-release events so they never trigger duplicate actions.
	if tui.IsKeyRelease(data) {
		return false
	}
	s.mu.Lock()
	if s.closed || s.suspended {
		s.mu.Unlock()
		return false
	}
	// Never hijack active PiG Selector, Settings, or Overlay modals.
	if _, ok := s.findSelectorLocked(); ok {
		s.mu.Unlock()
		return false
	}
	if _, ok := s.findSettingsLocked(); ok {
		s.mu.Unlock()
		return false
	}
	if len(s.overlays) > 0 {
		s.mu.Unlock()
		return false
	}

	// Handle active inline FormCard navigation/submission when present.
	if card, ok := s.findActiveFormCardLocked(); ok {
		if handled, submit := s.handleFormInputLocked(card, data); handled {
			_ = s.paintLocked()
			s.mu.Unlock()
			if submit != nil && s.env.SubmitForm != nil {
				s.env.SubmitForm(*submit)
			}
			return true
		}
	}
	// RewindBrowse active bar navigation (Esc Esc on empty idle composer).
	if s.rewind.Active {
		if handled, post := s.handleRewindInputLocked(data); handled {
			_ = s.paintLocked()
			s.mu.Unlock()
			if post != nil {
				post()
			}
			return true
		}
	}

	// Upstream ui-tui/src/app/useInputHandlers.ts: single Esc does not dismiss
	// the slash completion popup while `/` remains in the composer (double-Esc
	// clears the draft). Consume single Esc when completions are open so PiG's
	// editor does not prematurely dismiss the popup on first Esc.
	if tui.MatchesKey(data, tui.Key.Escape) {
		if ed, hasEd := s.findEditorLocked(); hasEd && ed.Autocomplete != nil && len(ed.Autocomplete.Items) > 0 && ed.Text != "" {
			now := time.Now()
			if !s.lastEscAt.IsZero() && now.Sub(s.lastEscAt) <= 500*time.Millisecond {
				s.lastEscAt = time.Time{}
				// Double-Esc: fall through to PiG to clear/dismiss.
			} else {
				s.lastEscAt = now
				s.mu.Unlock()
				return true
			}
		}
		if ed, hasEd := s.findEditorLocked(); hasEd && ed.Text == "" && !s.transcriptSel.hasSelection() {
			if _, busy := s.findWorkingLocked(); !busy {
				now := time.Now()
				if !s.lastEscAt.IsZero() && now.Sub(s.lastEscAt) <= 500*time.Millisecond {
					s.lastEscAt = time.Time{}
					if targets := s.collectUserPromptsLocked(); len(targets) > 0 {
						s.rewind = RewindBrowseState{
							Active:  true,
							Targets: targets,
							Idx:     len(targets) - 1,
						}
						_ = s.paintLocked()
						s.mu.Unlock()
						return true
					}
				} else {
					s.lastEscAt = now
				}
			}
		}
	}

	// Upstream ui-tui/src/app/useInputHandlers.ts:resolveCtrlCComposerAction:
	//   2) empty draft while busy -> interrupt active turn via env.Interrupt()
	//   3) empty draft while idle -> fall through to PiG's Ctrl+C exit path.
	if data == "\x03" || tui.MatchesKey(data, tui.Key.Ctrl("c")) {
		hasDraft := false
		var draftLen int
		if ed, hasEd := s.findEditorLocked(); hasEd && ed.Text != "" {
			hasDraft = true
			draftLen = len([]rune(ed.Text))
		}
		_, isBusy := s.findWorkingLocked()
		switch resolveCtrlCComposerAction(hasDraft, isBusy) {
		case ctrlCActionClear:
			s.inputSel.clear()
			editFn := s.env.Edit
			s.mu.Unlock()
			if editFn != nil {
				editFn(fe.Edit{From: 0, To: draftLen, Text: "", Cursor: 0, Len: draftLen})
				return true
			}
			return false
		case ctrlCActionInterrupt:
			intFn := s.env.Interrupt
			s.mu.Unlock()
			if intFn != nil {
				intFn()
				return true
			}
			return false
		case ctrlCActionExit:
			// Let PiG's stock Ctrl+C clear/exit escalation handle idle empty composer.
		}
	}

	// SGR mouse press/drag/release (selection, click-to-toggle, hyperlinks, composer click/right-click).
	if ev, ok := parseSGRMouse(data); ok {
		if handled, post := s.handleMouseInputLocked(ev); handled {
			s.mu.Unlock()
			if post != nil {
				post()
			}
			return true
		}
	}

	// Transcript scrolling: PgUp/PgDn, Shift+Up/Shift+Down, End (when scrolled & editor empty),
	// and SGR/X10 mouse wheel events.
	if delta, jumpBottom, ok := s.parseScrollInputLocked(data); ok {
		if jumpBottom {
			s.scrollOffset = 0
		} else {
			s.scrollOffset += delta
			if s.scrollOffset < 0 {
				s.scrollOffset = 0
			}
			if s.scrollOffset > s.maxScroll {
				s.scrollOffset = s.maxScroll
			}
		}
		_ = s.paintLocked()
		s.mu.Unlock()
		return true
	}

	// Record submitted slash command text so the ensuing `[hermes-surface]` reply
	// can echo `·  /cmd` directly above `·  <reply>`, matching upstream Hermes TUI.
	if (data == "\r" || data == "\n") && len(s.overlays) == 0 {
		if ed, ok := s.findEditorLocked(); ok {
			trimmed := strings.TrimSpace(ed.Text)
			if strings.HasPrefix(trimmed, "/") {
				s.pendingSlashEcho = trimmed
			}
		}
	}

	// Composer selection (Shift+arrows), redo (Ctrl+Y / Ctrl+Shift+Z), paste hotkeys, paste chip expansion.
	if handled, post := s.handleComposerKeyInputLocked(data); handled {
		s.mu.Unlock()
		if post != nil {
			post()
		}
		return true
	}

	s.mu.Unlock()
	return false
}

// parseScrollInputLocked recognizes transcript scroll keys and mouse wheel events.
// Positive delta scrolls UP (into history); negative delta scrolls DOWN (toward latest).
func (s *session) parseScrollInputLocked(data string) (delta int, jumpBottom bool, ok bool) {
	halfPage := s.rows / 2
	if halfPage < 1 {
		halfPage = 1
	}
	editorEmpty := true
	if ed, hasEd := s.findEditorLocked(); hasEd && ed.Text != "" {
		editorEmpty = false
	}

	switch {
	case tui.MatchesKey(data, tui.Key.PageUp) || tui.MatchesKey(data, tui.Key.Shift(tui.Key.Up)):
		if s.maxScroll > 0 || s.scrollOffset > 0 {
			return halfPage, false, true
		}
		return 0, false, false
	case tui.MatchesKey(data, tui.Key.PageDown) || tui.MatchesKey(data, tui.Key.Shift(tui.Key.Down)):
		if s.maxScroll > 0 || s.scrollOffset > 0 {
			return -halfPage, false, true
		}
		return 0, false, false
	case tui.MatchesKey(data, tui.Key.End):
		if editorEmpty && s.scrollOffset > 0 {
			return 0, true, true
		}
		return 0, false, false
	}
	// SGR mouse wheel: \x1b[<64;x;yM (wheel up) / \x1b[<65;x;yM (wheel down).
	if strings.HasPrefix(data, "\x1b[<") && (strings.HasSuffix(data, "M") || strings.HasSuffix(data, "m")) {
		body := data[3 : len(data)-1]
		if semi := strings.IndexByte(body, ';'); semi > 0 {
			switch body[:semi] {
			case "64":
				return 3, false, true
			case "65":
				return -3, false, true
			}
		}
	}

	// Legacy X10 mouse wheel: \x1b[M<cb><cx><cy> where cb=96 (wheel up) or 97 (wheel down).
	if len(data) == 6 && strings.HasPrefix(data, "\x1b[M") {
		switch data[3] {
		case 96:
			return 3, false, true
		case 97:
			return -3, false, true
		}
	}
	return 0, false, false
}

func (s *session) Suspend() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopSpinnerLocked()
	s.suspended = true
	s.leaveAltScreenLocked()
	s.prevLines = nil
}

func (s *session) Resume() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.suspended = false
	s.prevLines = nil
	s.enterAltScreenLocked()
	_ = s.paintLocked()
}

func (s *session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	if s.stopResize != nil {
		s.stopResize()
		s.stopResize = nil
	}
	s.stopSpinnerLocked()
	s.leaveAltScreenLocked()
	s.prevLines = nil
	return nil
}

func (s *session) Apply(frame fe.Frame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	// Refresh terminal size on Apply as a fallback when resize signals are unavailable.
	if c, r, ok := queryTerminalSize(); ok && c > 0 && r > 0 {
		if c != s.cols || r != s.rows {
			s.cols = c
			s.rows = r
			s.prevLines = nil
		}
	}
	if frame.Theme != nil {
		s.theme = paletteFromTheme(frame.Theme)
	}
	if frame.Mark != nil && len(frame.Mark.Pixels) > 0 {
		s.mark = *frame.Mark
	}
	for _, op := range frame.Ops {
		s.applyOpLocked(op)
	}
	if w, ok := s.findWorkingLocked(); ok {
		interval := w.Interval
		if interval < 80*time.Millisecond {
			interval = 100 * time.Millisecond
		}
		s.startSpinnerLocked(interval)
	} else {
		s.stopSpinnerLocked()
	}
	if !s.suspended {
		return s.paintLocked()
	}
	return nil
}

func (s *session) applyOpLocked(op fe.Op) {
	var target *[]treeNode
	switch op.Region {
	case fe.RegionMain:
		target = &s.mainNodes
	case fe.RegionDock:
		target = &s.dockNodes
	case fe.RegionOverlay:
		target = &s.overlays
	default:
		return
	}
	list := *target
	switch op.Kind {
	case fe.Insert:
		idx := op.Index
		if idx < 0 {
			idx = 0
		}
		if idx > len(list) {
			idx = len(list)
		}
		entry := treeNode{id: op.ID, node: op.Node}
		list = append(list, treeNode{})
		copy(list[idx+1:], list[idx:])
		list[idx] = entry
		if op.Region == fe.RegionMain {
			if md, ok := op.Node.(fe.MarkdownText); ok && md.Role == fe.RoleUser {
				s.scrollOffset = 0
			}
		}
	case fe.Update:
		if op.Region == fe.RegionDock {
			if _, ok := op.Node.(fe.Editor); ok {
				s.pendingFocusCursor = -1
			}
		}
		if op.Index >= 0 && op.Index < len(list) && list[op.Index].id == op.ID {
			list[op.Index].node = op.Node
		} else {
			for i := range list {
				if list[i].id == op.ID {
					list[i].node = op.Node
					break
				}
			}
		}
	case fe.Remove:
		if op.Index >= 0 && op.Index < len(list) && list[op.Index].id == op.ID {
			list = append(list[:op.Index], list[op.Index+1:]...)
		} else {
			for i := range list {
				if list[i].id == op.ID {
					list = append(list[:i], list[i+1:]...)
					break
				}
			}
		}
	}
	*target = list
}

func (s *session) findWorkingLocked() (fe.Working, bool) {
	for _, n := range s.dockNodes {
		if w, ok := n.node.(fe.Working); ok {
			return w, true
		}
	}
	return fe.Working{}, false
}

func (s *session) findEditorLocked() (fe.Editor, bool) {
	for _, n := range s.dockNodes {
		if ed, ok := n.node.(fe.Editor); ok {
			return ed, true
		}
	}
	return fe.Editor{}, false
}

func (s *session) findSelectorLocked() (fe.Selector, bool) {
	for _, n := range s.dockNodes {
		if sel, ok := n.node.(fe.Selector); ok {
			return sel, true
		}
	}
	return fe.Selector{}, false
}

func (s *session) findSettingsLocked() (fe.Settings, bool) {
	for _, n := range s.dockNodes {
		if st, ok := n.node.(fe.Settings); ok {
			return st, true
		}
	}
	return fe.Settings{}, false
}

func (s *session) findActiveFormCardLocked() (fe.FormCard, bool) {
	for i := len(s.mainNodes) - 1; i >= 0; i-- {
		if fc, ok := s.mainNodes[i].node.(fe.FormCard); ok {
			return fc, true
		}
	}
	return fe.FormCard{}, false
}

func flattenFormFields(card fe.FormCard) []fe.FormField {
	var fields []fe.FormField
	for _, sec := range card.Sections {
		fields = append(fields, sec.Fields...)
	}
	return fields
}

func isTextFormField(f fe.FormField) bool {
	if len(f.Options) > 0 {
		return false
	}
	switch strings.ToLower(f.Kind) {
	case "text", "textarea", "number", "":
		return true
	default:
		return false
	}
}

func (s *session) ensureFormStateLocked(card fe.FormCard) {
	if s.form.formID == card.FormID {
		return
	}
	s.form = formState{
		formID:     card.FormID,
		multiCheck: make(map[string]map[string]bool),
		singlePick: make(map[string]string),
		textVal:    make(map[string]string),
	}
	fields := flattenFormFields(card)
	for _, f := range fields {
		if strings.EqualFold(f.Kind, "checkbox") {
			m := make(map[string]bool)
			switch def := f.Default.(type) {
			case []string:
				for _, v := range def {
					m[v] = true
				}
			case []any:
				for _, v := range def {
					if sv, ok := v.(string); ok {
						m[sv] = true
					}
				}
			case string:
				if def != "" {
					m[def] = true
				}
			}
			s.form.multiCheck[f.ID] = m
		} else if len(f.Options) > 0 {
			if def, ok := f.Default.(string); ok && def != "" {
				s.form.singlePick[f.ID] = def
			} else {
				s.form.singlePick[f.ID] = f.Options[0].Value
			}
		} else {
			switch def := f.Default.(type) {
			case string:
				s.form.textVal[f.ID] = def
			case int:
				s.form.textVal[f.ID] = strconv.Itoa(def)
			case int64:
				s.form.textVal[f.ID] = strconv.FormatInt(def, 10)
			case float64:
				s.form.textVal[f.ID] = strconv.FormatFloat(def, 'f', -1, 64)
			}
		}
	}
	if len(fields) > 0 {
		s.syncFormOptIdxLocked(fields[0])
	}
}

func (s *session) syncFormOptIdxLocked(f fe.FormField) {
	s.form.optIdx = 0
	if len(f.Options) == 0 || strings.EqualFold(f.Kind, "checkbox") {
		return
	}
	if cur := s.form.singlePick[f.ID]; cur != "" {
		for i, opt := range f.Options {
			if opt.Value == cur {
				s.form.optIdx = i
				return
			}
		}
	}
}

func (s *session) handleFormInputLocked(card fe.FormCard, data string) (bool, *fe.FormSubmit) {
	s.ensureFormStateLocked(card)
	fields := flattenFormFields(card)
	if len(fields) == 0 {
		return false, nil
	}
	if s.form.fieldIdx < 0 || s.form.fieldIdx >= len(fields) {
		s.form.fieldIdx = 0
	}
	f := fields[s.form.fieldIdx]

	// When the dock editor has non-empty text, don't steal typing keys (j/k/space/text)
	// from the editor; only Esc/Tab/Shift+Tab/arrows/Enter remain active for the form.
	editorHasText := false
	if ed, hasEd := s.findEditorLocked(); hasEd && ed.Text != "" {
		editorHasText = true
	}

	// Esc cancels form (supports both legacy \x1b and Kitty CSI-u \x1b[27u).
	if tui.MatchesKey(data, tui.Key.Escape) {
		return true, &fe.FormSubmit{FormID: card.FormID, Submitted: false}
	}

	// Tab / Shift+Tab navigate between fields.
	if tui.MatchesKey(data, tui.Key.Tab) {
		if len(fields) > 1 {
			s.form.fieldIdx = (s.form.fieldIdx + 1) % len(fields)
			s.syncFormOptIdxLocked(fields[s.form.fieldIdx])
		}
		return true, nil
	}
	if tui.MatchesKey(data, tui.Key.Shift(tui.Key.Tab)) {
		if len(fields) > 1 {
			s.form.fieldIdx = (s.form.fieldIdx - 1 + len(fields)) % len(fields)
			s.syncFormOptIdxLocked(fields[s.form.fieldIdx])
		}
		return true, nil
	}

	// Up / Down navigation (crosses field boundaries when reaching top/bottom of a field).
	isUp := tui.MatchesKey(data, tui.Key.Up) || (!editorHasText && !isTextFormField(f) && data == "k")
	isDown := tui.MatchesKey(data, tui.Key.Down) || (!editorHasText && !isTextFormField(f) && data == "j")
	if isUp {
		if !isTextFormField(f) && s.form.optIdx > 0 {
			s.form.optIdx--
		} else if s.form.fieldIdx > 0 {
			s.form.fieldIdx--
			prev := fields[s.form.fieldIdx]
			if len(prev.Options) > 0 {
				s.form.optIdx = len(prev.Options) - 1
			} else {
				s.form.optIdx = 0
			}
		}
		return true, nil
	}
	if isDown {
		if !isTextFormField(f) && s.form.optIdx+1 < len(f.Options) {
			s.form.optIdx++
		} else if s.form.fieldIdx+1 < len(fields) {
			s.form.fieldIdx++
			s.syncFormOptIdxLocked(fields[s.form.fieldIdx])
		}
		return true, nil
	}

	// Enter: on a non-last field, advance to the next field if current field is text/number
	// or if there are more fields; on the last field (or single-field form), submit.
	if tui.MatchesKey(data, tui.Key.Enter) {
		if !isTextFormField(f) && s.form.optIdx >= 0 && s.form.optIdx < len(f.Options) && !strings.EqualFold(f.Kind, "checkbox") {
			s.form.singlePick[f.ID] = f.Options[s.form.optIdx].Value
		}
		if s.form.fieldIdx+1 < len(fields) {
			s.form.fieldIdx++
			s.syncFormOptIdxLocked(fields[s.form.fieldIdx])
			return true, nil
		}
		vals := make(map[string]any, len(fields))
		for _, fld := range fields {
			if strings.EqualFold(fld.Kind, "checkbox") {
				var picked []string
				for _, opt := range fld.Options {
					if s.form.multiCheck[fld.ID][opt.Value] {
						picked = append(picked, opt.Value)
					}
				}
				vals[fld.ID] = picked
			} else if isTextFormField(fld) {
				raw := s.form.textVal[fld.ID]
				if strings.EqualFold(fld.Kind, "number") && raw != "" {
					if n, err := strconv.ParseFloat(raw, 64); err == nil {
						vals[fld.ID] = n
					} else {
						vals[fld.ID] = raw
					}
				} else {
					vals[fld.ID] = raw
				}
			} else {
				vals[fld.ID] = s.form.singlePick[fld.ID]
			}
		}
		return true, &fe.FormSubmit{FormID: card.FormID, Submitted: true, Values: vals}
	}

	// Text / number field typing (only when dock editor is empty).
	if isTextFormField(f) && !editorHasText {
		if tui.MatchesKey(data, tui.Key.Backspace) {
			cur := []rune(s.form.textVal[f.ID])
			if len(cur) > 0 {
				s.form.textVal[f.ID] = string(cur[:len(cur)-1])
			}
			return true, nil
		}
		ch := ""
		if decoded, ok := tui.DecodePrintableKey(data); ok {
			ch = decoded
		} else if len(data) > 0 && !strings.HasPrefix(data, "\x1b") && data[0] >= 0x20 && data[0] != 0x7f {
			ch = sanitizePlain(data)
		}
		if ch != "" {
			if strings.EqualFold(f.Kind, "number") {
				var filtered strings.Builder
				for _, r := range ch {
					if (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '+' {
						filtered.WriteRune(r)
					}
				}
				ch = filtered.String()
			}
			if ch != "" {
				s.form.textVal[f.ID] += ch
				return true, nil
			}
		}
		return false, nil
	}

	// Space toggles checkbox or selects radio option (only when editor is empty).
	if !editorHasText && tui.MatchesKey(data, tui.Key.Space) {
		if s.form.optIdx >= 0 && s.form.optIdx < len(f.Options) {
			val := f.Options[s.form.optIdx].Value
			if strings.EqualFold(f.Kind, "checkbox") {
				if s.form.multiCheck[f.ID] == nil {
					s.form.multiCheck[f.ID] = make(map[string]bool)
				}
				s.form.multiCheck[f.ID][val] = !s.form.multiCheck[f.ID][val]
			} else {
				s.form.singlePick[f.ID] = val
			}
		}
		return true, nil
	}

	return false, nil
}

func (s *session) startSpinnerLocked(interval time.Duration) {
	if s.spinRunning {
		return
	}
	cancel := make(chan struct{})
	s.spinCancel = cancel
	s.spinRunning = true
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-cancel:
				return
			case <-ticker.C:
				s.mu.Lock()
				if s.closed || s.suspended || !s.spinRunning {
					s.mu.Unlock()
					return
				}
				s.spinFrame++
				_ = s.paintLocked()
				s.mu.Unlock()
			}
		}
	}()
}

func (s *session) stopSpinnerLocked() {
	if !s.spinRunning {
		return
	}
	s.spinRunning = false
	if s.spinCancel != nil {
		close(s.spinCancel)
		s.spinCancel = nil
	}
	s.spinFrame = 0
}
