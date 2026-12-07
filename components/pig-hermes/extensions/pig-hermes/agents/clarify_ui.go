package agents

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

const (
	clarifyAccentANSI = "\x1b[38;2;255;191;0m"
	clarifyTextANSI   = "\x1b[38;2;255;248;220m"
	clarifyMutedANSI  = "\x1b[38;2;184;134;11m"
	clarifyResetANSI  = "\x1b[0m"
)

// clarifyPromptComponent renders upstream Hermes's inline ClarifyPrompt
// (`ui-tui/src/components/prompts.tsx:ClarifyPrompt`) directly in the editor slot
// (Overlay: false), without a double-bordered modal box.
type clarifyPromptComponent struct {
	question      string
	choices       []string
	allowMultiple bool
	defaultVal    string
	emitInlineEnd bool
	sel           int
	picked        map[int]bool
	typing        bool
	custom        string
	invalidate    func()
}

var (
	_ sdk.RemoteComponent            = (*clarifyPromptComponent)(nil)
	_ sdk.RemoteComponentInvalidator = (*clarifyPromptComponent)(nil)
)

func newClarifyPromptComponent(question string, choices []string, allowMultiple bool, defaultVal string) *clarifyPromptComponent {
	return &clarifyPromptComponent{
		question:      question,
		choices:       choices,
		allowMultiple: allowMultiple,
		defaultVal:    defaultVal,
		picked:        make(map[int]bool),
		typing:        len(choices) == 0,
	}
}

func (c *clarifyPromptComponent) SetInvalidate(fn func()) {
	c.invalidate = fn
}

func (c *clarifyPromptComponent) notify() {
	if c.invalidate != nil {
		c.invalidate()
	}
}

func (c *clarifyPromptComponent) Render(width int) []string {
	lines := []string{
		fmt.Sprintf(" \x1b[1m%sask%s %s1 question%s", clarifyAccentANSI, clarifyResetANSI, clarifyTextANSI, clarifyResetANSI),
		fmt.Sprintf(" \x1b[1m%s▸ %s%s", clarifyTextANSI, c.question, clarifyResetANSI),
	}
	if c.typing || len(c.choices) == 0 {
		lines = append(lines, fmt.Sprintf("   %s> %s%s%s█%s", clarifyAccentANSI, clarifyResetANSI, clarifyTextANSI, c.custom, clarifyResetANSI))
		lines = append(lines, fmt.Sprintf(" %s0/1 answered · Enter confirm and continue · Esc cancel%s", clarifyMutedANSI, clarifyResetANSI))
		if c.emitInlineEnd {
			meta, _ := json.Marshal(map[string]any{
				"kind":     "clarify",
				"title":    c.question,
				"typing":   true,
				"custom":   c.custom,
				"selected": c.sel,
			})
			lines = append(lines, "__HERMES_INLINE_END__:b64:"+base64.StdEncoding.EncodeToString(meta))
		}
		return lines
	}

	allOpts := make([]string, 0, len(c.choices)+1)
	for i, ch := range c.choices {
		if i == 0 && len(c.choices) >= 2 && !strings.Contains(ch, "(Recommended)") {
			allOpts = append(allOpts, ch+" (Recommended)")
		} else {
			allOpts = append(allOpts, ch)
		}
	}
	allOpts = append(allOpts, "Other (type your answer)")
	for i, opt := range allOpts {
		prefix := "  "
		color := clarifyMutedANSI
		if i == c.sel {
			prefix = "▸ "
			color = "\x1b[1m" + clarifyAccentANSI
		}
		box := ""
		if c.allowMultiple && i < len(c.choices) {
			if c.picked[i] {
				box = "[x] "
			} else {
				box = "[ ] "
			}
		}
		lines = append(lines, fmt.Sprintf("   %s%s%s%d. %s%s", color, prefix, box, i+1, opt, clarifyResetANSI))
	}
	hint := "↑/↓ select · Enter confirm and continue · Tab/Shift+Tab switch question · Esc/Ctrl+C cancel"
	if c.allowMultiple {
		hint = "Space toggle · " + hint
	}
	lines = append(lines, fmt.Sprintf(" %s0/1 answered · %s%s", clarifyMutedANSI, hint, clarifyResetANSI))
	if c.emitInlineEnd {
		meta, _ := json.Marshal(map[string]any{
			"kind":           "clarify",
			"title":          c.question,
			"choices":        allOpts,
			"selected":       c.sel,
			"allow_multiple": c.allowMultiple,
		})
		lines = append(lines, "__HERMES_INLINE_END__:b64:"+base64.StdEncoding.EncodeToString(meta))
	}
	return lines
}

func (c *clarifyPromptComponent) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	if data == "" {
		return sdk.RemoteComponentResult{}, nil
	}
	// Esc / Ctrl+C cancels.
	if data == "\x1b" || data == "\x03" {
		if c.typing && len(c.choices) > 0 {
			c.typing = false
			c.notify()
			return sdk.RemoteComponentResult{}, nil
		}
		return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"cancelled": true}}, nil
	}
	if c.typing || len(c.choices) == 0 {
		switch data {
		case "\r", "\n":
			ans := strings.TrimSpace(c.custom)
			if ans == "" && c.defaultVal != "" {
				ans = c.defaultVal
			}
			return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"answer": ans}}, nil
		case "\x7f", "\b":
			r := []rune(c.custom)
			if len(r) > 0 {
				c.custom = string(r[:len(r)-1])
				c.notify()
			}
		default:
			if len(data) == 1 && data[0] >= 32 && data[0] < 127 {
				c.custom += data
				c.notify()
			}
		}
		return sdk.RemoteComponentResult{}, nil
	}

	maxSel := len(c.choices) // last index is "Other"
	switch data {
	case "\x1b[A", "k":
		if c.sel > 0 {
			c.sel--
			c.notify()
		}
	case "\x1b[B", "j":
		if c.sel < maxSel {
			c.sel++
			c.notify()
		}
	case " ":
		if c.allowMultiple && c.sel < len(c.choices) {
			c.picked[c.sel] = !c.picked[c.sel]
			c.notify()
		}
	case "\r", "\n":
		if c.sel == len(c.choices) {
			c.typing = true
			c.notify()
			return sdk.RemoteComponentResult{}, nil
		}
		if c.allowMultiple {
			var chosen []string
			for i, ch := range c.choices {
				if c.picked[i] {
					chosen = append(chosen, ch)
				}
			}
			if len(chosen) == 0 {
				chosen = []string{c.choices[c.sel]}
			}
			return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"answers": chosen}}, nil
		}
		return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"answer": c.choices[c.sel]}}, nil
	default:
		if len(data) == 1 && data[0] >= '1' && data[0] <= '9' {
			idx := int(data[0] - '1')
			if idx < len(c.choices) {
				if c.allowMultiple {
					c.picked[idx] = !c.picked[idx]
					c.notify()
					return sdk.RemoteComponentResult{}, nil
				}
				return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"answer": c.choices[idx]}}, nil
			}
		}
	}
	return sdk.RemoteComponentResult{}, nil
}
