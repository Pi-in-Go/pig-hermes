package terminal

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/safety"
	"os"
	"strings"
	"unicode/utf8"
)

const (
	approvalLinesPerPage = 10
	approvalWarnGoldHex  = "#FFD700"
	approvalDimHex       = "#B8860B"
	approvalTextHex      = "#FFF8DC"
	approvalAccentHex    = "#FFBF00"
	approvalANSIReset    = "\x1b[0m"
)

type approvalChoiceOption struct {
	key   string
	label string
}

var approvalModalOptions = []approvalChoiceOption{
	{key: "once", label: approvalChoiceOnce},
	{key: "session", label: approvalChoiceSession},
	{key: "always", label: approvalChoiceAlways},
	{key: "deny", label: approvalChoiceDeny},
	{key: "tell", label: approvalChoiceTell},
}

// approvalResult is the JSON-serializable result returned by approvalPromptComponent.
type approvalResult struct {
	Choice string `json:"choice"`
	Reason string `json:"reason,omitempty"`
}

// approvalPromptComponent renders Hermes's double-bordered dangerous-command approval
// modal as an sdk.RemoteComponent matching upstream ui-tui/src/components/prompts.tsx.
type approvalPromptComponent struct {
	command       string
	reason        string
	title         string
	options       []approvalChoiceOption
	oneShot       bool
	smartDenied   bool
	emitInlineEnd bool
	cursor        int
	page          int
	tellMode      bool
	tellInput     string
	invalidate    func()
}

var (
	_ sdk.RemoteComponent            = (*approvalPromptComponent)(nil)
	_ sdk.RemoteComponentInvalidator = (*approvalPromptComponent)(nil)
)

func newApprovalPromptComponent(command, reason string) *approvalPromptComponent {
	return newApprovalPromptComponentWithMode(command, reason, false)
}

func newApprovalPromptComponentWithMode(command, reason string, oneShot bool) *approvalPromptComponent {
	return newApprovalPromptComponentOptions(command, reason, !oneShot, !oneShot, false, "")
}

func newApprovalPromptComponentOptions(command, reason string, allowPermanent, allowSession, smartDenied bool, title string) *approvalPromptComponent {
	oneShot := smartDenied || !allowSession
	var opts []approvalChoiceOption
	if oneShot {
		opts = []approvalChoiceOption{
			{key: "once", label: approvalChoiceOnce},
			{key: "deny", label: approvalChoiceDeny},
			{key: "tell", label: approvalChoiceTell},
		}
	} else if !allowPermanent {
		opts = []approvalChoiceOption{
			{key: "once", label: approvalChoiceOnce},
			{key: "session", label: approvalChoiceSession},
			{key: "deny", label: approvalChoiceDeny},
			{key: "tell", label: approvalChoiceTell},
		}
	} else {
		opts = approvalModalOptions
	}
	return &approvalPromptComponent{
		command:     sanitizeApprovalDisplay(strings.TrimSpace(command)),
		reason:      sanitizeApprovalDisplay(strings.TrimSpace(reason)),
		title:       sanitizeApprovalDisplay(strings.TrimSpace(title)),
		options:     opts,
		oneShot:     oneShot,
		smartDenied: smartDenied,
	}
}

// sanitizeApprovalDisplay redacts secrets and makes hidden content in an approval-prompt
// string visible: tabs -> 2 spaces, control/C1/bidi/variation-selector runes -> visible escapes,
// 3+ consecutive blank lines and 21+/65+ whitespace padding runs collapsed.
func sanitizeApprovalDisplay(s string) string {
	redacted := safety.RedactText(s, safety.RedactOptions{Force: true})
	return sanitizeApprovalDisplayText(redacted)
}

func (c *approvalPromptComponent) SetInvalidate(fn func()) {
	c.invalidate = fn
}

func (c *approvalPromptComponent) notifyChanged() {
	if c.invalidate != nil {
		c.invalidate()
	}
}

func (c *approvalPromptComponent) Render(width int) []string {
	if width < 24 {
		width = 24
	}
	innerWidth := width - 2 // inside '║' ... '║'
	contentWidth := innerWidth - 2
	if contentWidth < 10 {
		contentWidth = 10
	}

	gold := approvalColor(approvalWarnGoldHex)
	accent := approvalColor(approvalAccentHex)
	text := approvalColor(approvalTextHex)
	dim := approvalColor(approvalDimHex)

	header := "⚠ approval required"
	if c.title != "" {
		header = "⚠ " + c.title
	} else if c.smartDenied {
		header = "⚠ smart approval denied — override?"
	}
	if c.reason != "" {
		header += " · " + c.reason
	}
	headerClipped := " " + approvalTruncate(header, max(innerWidth-4, 1)) + " "
	headerVis := approvalVisibleWidth(headerClipped)
	leftEq := 1
	rightEq := innerWidth - leftEq - headerVis
	if rightEq < 0 {
		rightEq = 0
	}

	topLine := gold + "╔" + strings.Repeat("═", leftEq) + headerClipped + strings.Repeat("═", rightEq) + "╗" + approvalANSIReset
	botLine := gold + "╚" + strings.Repeat("═", innerWidth) + "╝" + approvalANSIReset
	sepLine := gold + "╠" + strings.Repeat("═", innerWidth) + "╣" + approvalANSIReset

	boxRow := func(colored string) string {
		clipped := approvalTruncateANSI(colored, contentWidth)
		pad := contentWidth - approvalVisibleWidth(clipped)
		if pad < 0 {
			pad = 0
		}
		return gold + "║" + approvalANSIReset + " " + clipped + strings.Repeat(" ", pad) + " " + gold + "║" + approvalANSIReset
	}

	wrappedCmd := wrapApprovalLines(c.command, contentWidth)
	totalLines := len(wrappedCmd)
	totalPages := (totalLines + approvalLinesPerPage - 1) / approvalLinesPerPage
	if totalPages < 1 {
		totalPages = 1
	}
	page := c.page % totalPages
	if page < 0 {
		page = 0
	}
	startIdx := page * approvalLinesPerPage
	endIdx := startIdx + approvalLinesPerPage
	if endIdx > totalLines {
		endIdx = totalLines
	}

	lines := make([]string, 0, approvalLinesPerPage+12)
	lines = append(lines, topLine)
	for _, cmdLine := range wrappedCmd[startIdx:endIdx] {
		lines = append(lines, boxRow(text+cmdLine+approvalANSIReset))
	}
	if totalLines > approvalLinesPerPage {
		pager := fmt.Sprintf("Lines %d-%d of %d · v for more", startIdx+1, endIdx, totalLines)
		lines = append(lines, boxRow(dim+pager+approvalANSIReset))
	}
	lines = append(lines, sepLine)

	if c.tellMode {
		lines = append(lines, boxRow(accent+"Tell Hermes what to do instead:"+approvalANSIReset))
		lines = append(lines, boxRow(text+"> "+c.tellInput+"█"+approvalANSIReset))
		lines = append(lines, boxRow(dim+"Enter submit · Esc back"+approvalANSIReset))
	} else {
		opts := c.activeOptions()
		for i, opt := range opts {
			if i == c.cursor {
				lines = append(lines, boxRow("\x1b[1m"+gold+"▸ "+opt.label+approvalANSIReset))
			} else {
				lines = append(lines, boxRow(text+"  "+opt.label+approvalANSIReset))
			}
		}
		hint := fmt.Sprintf("↑/↓ select · Enter confirm · 1-%d quick pick · Esc/Ctrl+C deny", len(opts))
		if totalLines > approvalLinesPerPage {
			hint = "v page · " + hint
		}
		lines = append(lines, boxRow(dim+hint+approvalANSIReset))
	}

	lines = append(lines, botLine)
	if c.emitInlineEnd {
		opts := c.activeOptions()
		choiceLabels := make([]string, 0, len(opts))
		for _, o := range opts {
			choiceLabels = append(choiceLabels, o.label)
		}
		meta, _ := json.Marshal(map[string]any{
			"kind":      "approval",
			"title":     header,
			"command":   c.command,
			"choices":   choiceLabels,
			"selected":  c.cursor,
			"tell_mode": c.tellMode,
		})
		lines = append(lines, "__HERMES_INLINE_END__:b64:"+base64.StdEncoding.EncodeToString(meta))
	}
	return lines
}

func (c *approvalPromptComponent) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	if data == "" {
		return sdk.RemoteComponentResult{}, nil
	}

	// Ctrl+C always denies immediately (legacy or Kitty protocol).
	if tui.MatchesKey(data, tui.Key.Ctrl("c")) {
		return sdk.RemoteComponentResult{
			Done:  true,
			Value: approvalResult{Choice: "deny"},
		}, nil
	}

	if c.tellMode {
		return c.handleTellInput(data)
	}

	switch {
	case tui.MatchesKey(data, tui.Key.Escape):
		return sdk.RemoteComponentResult{
			Done:  true,
			Value: approvalResult{Choice: "deny"},
		}, nil
	case tui.MatchesKey(data, tui.Key.Enter):
		return c.confirmChoice(c.cursor)
	case tui.MatchesKey(data, tui.Key.Up) || data == "k" || data == "K":
		opts := c.activeOptions()
		c.cursor = (c.cursor - 1 + len(opts)) % len(opts)
		c.notifyChanged()
		return sdk.RemoteComponentResult{}, nil
	case tui.MatchesKey(data, tui.Key.Down) || data == "j" || data == "J":
		opts := c.activeOptions()
		c.cursor = (c.cursor + 1) % len(opts)
		c.notifyChanged()
		return sdk.RemoteComponentResult{}, nil
	case data == "v" || data == "V":
		c.page++
		c.notifyChanged()
		return sdk.RemoteComponentResult{}, nil
	case data == "1", data == "o", data == "O":
		return c.confirmChoiceKey("once")
	case data == "2", data == "s", data == "S":
		if c.oneShot {
			if data == "2" {
				return c.confirmChoice(1)
			}
			return sdk.RemoteComponentResult{}, nil
		}
		return c.confirmChoiceKey("session")
	case data == "3", data == "a", data == "A":
		if c.oneShot {
			if data == "3" {
				return c.confirmChoice(2)
			}
			return sdk.RemoteComponentResult{}, nil
		}
		return c.confirmChoiceKey("always")
	case data == "4":
		return c.confirmChoice(3)
	case data == "5":
		return c.confirmChoice(4)
	}
	return sdk.RemoteComponentResult{}, nil
}

func (c *approvalPromptComponent) activeOptions() []approvalChoiceOption {
	if len(c.options) > 0 {
		return c.options
	}
	return approvalModalOptions
}

func (c *approvalPromptComponent) confirmChoiceKey(key string) (sdk.RemoteComponentResult, error) {
	opts := c.activeOptions()
	for i, opt := range opts {
		if opt.key == key {
			return c.confirmChoice(i)
		}
	}
	return sdk.RemoteComponentResult{}, nil
}

func (c *approvalPromptComponent) confirmChoice(idx int) (sdk.RemoteComponentResult, error) {
	opts := c.activeOptions()
	if idx < 0 || idx >= len(opts) {
		return sdk.RemoteComponentResult{
			Done:  true,
			Value: approvalResult{Choice: "deny"},
		}, nil
	}
	key := opts[idx].key
	if key == "tell" {
		c.cursor = idx
		c.tellMode = true
		c.notifyChanged()
		return sdk.RemoteComponentResult{}, nil
	}
	return sdk.RemoteComponentResult{
		Done:  true,
		Value: approvalResult{Choice: key},
	}, nil
}

func (c *approvalPromptComponent) handleTellInput(data string) (sdk.RemoteComponentResult, error) {
	switch {
	case tui.MatchesKey(data, tui.Key.Escape):
		c.tellMode = false
		c.notifyChanged()
		return sdk.RemoteComponentResult{}, nil
	case tui.MatchesKey(data, tui.Key.Enter):
		return sdk.RemoteComponentResult{
			Done: true,
			Value: approvalResult{
				Choice: "tell",
				Reason: strings.TrimSpace(c.tellInput),
			},
		}, nil
	case tui.MatchesKey(data, tui.Key.Backspace):
		if len(c.tellInput) > 0 {
			_, size := utf8.DecodeLastRuneInString(c.tellInput)
			c.tellInput = c.tellInput[:len(c.tellInput)-size]
			c.notifyChanged()
		}
		return sdk.RemoteComponentResult{}, nil
	case tui.MatchesKey(data, tui.Key.Ctrl("u")):
		c.tellInput = ""
		c.notifyChanged()
		return sdk.RemoteComponentResult{}, nil
	}

	if ch, ok := tui.DecodePrintableKey(data); ok && ch != "" {
		c.tellInput += ch
		c.notifyChanged()
		return sdk.RemoteComponentResult{}, nil
	}

	// Ignore CSI/escape sequences in text input mode.
	if strings.HasPrefix(data, "\x1b") {
		return sdk.RemoteComponentResult{}, nil
	}

	var added strings.Builder
	for _, r := range data {
		if r == '\r' || r == '\n' {
			continue
		}
		if r >= 0x20 && r != 0x7f {
			added.WriteRune(r)
		}
	}
	if added.Len() > 0 {
		c.tellInput += added.String()
		c.notifyChanged()
	}
	return sdk.RemoteComponentResult{}, nil
}

func decodeApprovalResult(raw any) (choice string, tellReason string, ok bool) {
	switch v := raw.(type) {
	case approvalResult:
		return v.Choice, v.Reason, v.Choice != ""
	case *approvalResult:
		if v == nil {
			return "", "", false
		}
		return v.Choice, v.Reason, v.Choice != ""
	case map[string]any:
		ch, _ := v["choice"].(string)
		rs, _ := v["reason"].(string)
		return ch, rs, ch != ""
	case string:
		if strings.TrimSpace(v) != "" {
			return parseApprovalChoice(v), "", true
		}
	}
	return "", "", false
}

func wrapApprovalLines(text string, width int) []string {
	if width <= 0 {
		width = 60
	}
	if strings.TrimSpace(text) == "" {
		return []string{"(empty command)"}
	}
	var out []string
	for _, rawLine := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if rawLine == "" {
			out = append(out, "")
			continue
		}
		rem := rawLine
		for len(rem) > 0 {
			if approvalVisibleWidth(rem) <= width {
				out = append(out, rem)
				break
			}
			// Try word-boundary wrap first.
			cutByte := 0
			lastSpaceByte := -1
			w := 0
			for i, r := range rem {
				rw := tui.VisibleWidth(string(r))
				if w+rw > width {
					break
				}
				w += rw
				cutByte = i + utf8.RuneLen(r)
				if r == ' ' || r == '\t' {
					lastSpaceByte = i
				}
			}
			if cutByte == 0 {
				_, size := utf8.DecodeRuneInString(rem)
				cutByte = size
			}
			if lastSpaceByte > 0 {
				out = append(out, strings.TrimRight(rem[:lastSpaceByte], " \t"))
				rem = strings.TrimLeft(rem[lastSpaceByte+1:], " \t")
			} else {
				out = append(out, rem[:cutByte])
				rem = rem[cutByte:]
			}
		}
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

func approvalColor(hex string) string {
	if os.Getenv("NO_COLOR") != "" {
		return ""
	}
	s := strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(s) != 6 {
		return ""
	}
	var r, g, b uint8
	if _, err := fmt.Sscanf(s, "%02x%02x%02x", &r, &g, &b); err != nil {
		return ""
	}
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", r, g, b)
}

func approvalStripANSI(s string) string {
	return tui.StripTerminalSequences(s)
}

func approvalVisibleWidth(s string) int {
	return tui.VisibleWidth(s)
}

func approvalTruncate(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if tui.VisibleWidth(s) <= maxWidth {
		return s
	}
	if maxWidth == 1 {
		return tui.TruncateToWidth(s, 1, "", false)
	}
	return tui.TruncateToWidth(s, maxWidth, "…", false)
}

func approvalTruncateANSI(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if tui.VisibleWidth(s) <= maxWidth {
		return s
	}
	if maxWidth == 1 {
		return tui.TruncateToWidth(s, 1, "", false)
	}
	return tui.TruncateToWidth(s, maxWidth, "…", false)
}
