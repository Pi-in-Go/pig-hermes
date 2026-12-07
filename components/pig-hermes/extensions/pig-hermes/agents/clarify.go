package agents

import (
	"fmt"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

const (
	clarifyOtherOption      = "Other (type your answer)"
	clarifyDoneOption       = "Done (submit selection)"
	clarifyRecommendedLabel = "(Recommended)"
	clarifyMaxLoops         = 64
)

// markRecommended ports upstream tools/clarify_tool.py:mark_recommended:
// appends "(Recommended)" to the first choice only when 2+ choices are offered
// and the first choice does not already end with the label (case-insensitive).
func markRecommended(choices []string) []string {
	if len(choices) < 2 {
		return choices
	}
	first := strings.TrimSpace(choices[0])
	if first == "" || first != stripRecommended(first) {
		return choices
	}
	out := make([]string, len(choices))
	copy(out, choices)
	out[0] = first + " " + clarifyRecommendedLabel
	return out
}

// stripRecommended ports upstream tools/clarify_tool.py:strip_recommended:
// removes a trailing "(Recommended)" suffix (case-insensitive) so presentation
// never leaks into user_response returned to the model.
func stripRecommended(text string) string {
	trimmed := strings.TrimSpace(text)
	if len(trimmed) >= len(clarifyRecommendedLabel) &&
		strings.EqualFold(trimmed[len(trimmed)-len(clarifyRecommendedLabel):], clarifyRecommendedLabel) {
		return strings.TrimSpace(trimmed[:len(trimmed)-len(clarifyRecommendedLabel)])
	}
	return trimmed
}

// clarifyUI abstracts the interactive UI methods of sdk.Context for unit testing.
type clarifyUI interface {
	HasUI() bool
	Select(title string, options []string) (any, bool, error)
	Input(title, placeholder string) (any, bool, error)
}

func registerClarifyTool(ext *sdk.Extension) {
	ext.RegisterTool(sdk.ToolDefinition{
		Name:          "clarify",
		Label:         "Clarify",
		Description:   "Ask the user one or more clarifying questions (multiple-choice or open-ended). Supports single `question` or multi-question `questions` batch. In headless/non-interactive mode, returns a structured notice without blocking.",
		PromptSnippet: "Ask the user clarifying question(s) with optional choices using clarify.",
		Parameters: sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"question": map[string]any{
					"type":        "string",
					"description": "The question to ask the user (for single-question mode).",
				},
				"choices": map[string]any{
					"type":        "array",
					"items":       map[string]any{"type": "string"},
					"description": "Optional list of choices for multiple-choice selection.",
				},
				"allow_multiple": map[string]any{
					"type":        "boolean",
					"description": "When true and choices are provided, allow selecting multiple choices.",
				},
				"default": map[string]any{
					"type":        "string",
					"description": "Optional default answer used as placeholder or fallback in non-interactive mode.",
				},
				"questions": map[string]any{
					"type":        "array",
					"description": "Optional batch of structured clarifying questions (each with id, question, choices, allow_multiple, default).",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"id":             map[string]any{"type": "string"},
							"question":       map[string]any{"type": "string"},
							"choices":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
							"allow_multiple": map[string]any{"type": "boolean"},
							"default":        map[string]any{"type": "string"},
						},
						"required": []string{"question"},
					},
				},
			},
		},
		Execute: func(ctx sdk.Context, params map[string]any) (any, error) {
			return executeClarify(ctx, params), nil
		},
	})
}

func executeClarify(ui clarifyUI, params map[string]any) sdk.ToolResult {
	// Multi-question batch mode (matching upstream clarify_tool.py).
	if rawQs, ok := params["questions"].([]any); ok && len(rawQs) > 0 {
		return executeClarifyBatch(ui, rawQs)
	}
	return executeClarifySingle(ui, params)
}

func executeClarifyBatch(ui clarifyUI, rawQs []any) sdk.ToolResult {
	answers := make([]map[string]any, 0, len(rawQs))
	allAnswered := true
	anyCancelled := false
	for idx, item := range rawQs {
		qMap, ok := item.(map[string]any)
		if !ok {
			return errorResult(fmt.Sprintf("clarify: questions[%d] must be an object", idx))
		}
		res := executeClarifySingle(ui, qMap)
		if res.IsError {
			return res
		}
		var entry map[string]any
		if m, ok := res.Details.(map[string]any); ok {
			entry = make(map[string]any, len(m)+1)
			for k, v := range m {
				entry[k] = v
			}
		} else {
			entry = map[string]any{}
		}
		if id := strings.TrimSpace(paramString(qMap, "id")); id != "" {
			entry["id"] = id
		} else {
			entry["id"] = fmt.Sprintf("q%d", idx+1)
		}
		if ans, _ := entry["answered"].(bool); !ans {
			allAnswered = false
		}
		if out, _ := entry["outcome"].(string); out == "cancelled" {
			anyCancelled = true
		}
		answers = append(answers, entry)
	}
	outcome := "submitted"
	if ui == nil || !ui.HasUI() {
		outcome = "non_interactive"
	} else if anyCancelled {
		outcome = "cancelled"
	}
	return jsonResult(map[string]any{
		"outcome":  outcome,
		"answered": allAnswered,
		"answers":  answers,
	}, false)
}

func executeClarifySingle(ui clarifyUI, params map[string]any) sdk.ToolResult {
	question := strings.TrimSpace(paramString(params, "question"))
	if question == "" {
		return errorResult("clarify requires a non-empty 'question'")
	}
	choices := paramStringSlice(params, "choices")
	allowMultiple, _ := paramBool(params, "allow_multiple")
	defaultVal := strings.TrimSpace(paramString(params, "default"))

	if ui == nil || !ui.HasUI() {
		resp := map[string]any{
			"question": question,
			"outcome":  "non_interactive",
			"answered": false,
			"notice":   "Interactive UI is not available in headless/print mode. Proceed using best judgment or the provided default.",
		}
		if len(choices) > 0 {
			resp["choices_offered"] = choices
		}
		if defaultVal != "" {
			resp["default"] = defaultVal
			resp["user_response"] = defaultVal
		}
		return jsonResult(resp, false)
	}
	// Decorate choices in the tool (matching upstream clarify_tool.py) so every
	// UI surface renders identically while stripping the label from user_response.
	shownChoices := markRecommended(choices)

	// Prefer upstream-style inline ClarifyPrompt in the editor slot when ctx supports Custom.
	if customUI, ok := ui.(interface {
		Custom(factory any, options any) (any, error)
	}); ok {
		comp := newClarifyPromptComponent(question, shownChoices, allowMultiple, defaultVal)
		if feUI, ok := ui.(interface{ HasCustomFrontend() bool }); ok {
			comp.emitInlineEnd = feUI.HasCustomFrontend()
		}
		raw, err := customUI.Custom(comp, sdk.RemoteOverlayOptions{
			Overlay: false,
			Blocked: &sdk.RemoteOverlayBlocked{
				Kind:    "question",
				Message: question,
			},
		})
		if err == nil {
			if m, ok := raw.(map[string]any); ok {
				if cancelled, _ := m["cancelled"].(bool); cancelled {
					// Upstream ui-tui/src/app/useMainApp.ts:852-858 (`formatAbandonedClarify`):
					// persist the cancelled prompt as a system line.
					if msgUI, ok := ui.(interface {
						SendMessage(customType, content string, display bool, opts sdk.SendMessageOptions) error
					}); ok {
						no := false
						_ = msgUI.SendMessage("hermes-surface", fmt.Sprintf("HERMES:CLARIFY_CANCELLED\nask (1 questions)\n  · %s (no answer)\n  (cancelled)", question), true, sdk.SendMessageOptions{TriggerTurn: &no})
					}
					return clarifyCancelledResult(question, choices, defaultVal)
				}
				if ans, ok := m["answer"].(string); ok {
					cleanAns := stripRecommended(ans)
					// Upstream ui-tui/src/app/useMainApp.ts:912-918, clarifyTranscript.ts:16-29 (`clarifySettledRows`):
					// persist the collapsed `Clarify("1 question")` trail and `question → answer` user bubble.
					if msgUI, ok := ui.(interface {
						SendMessage(customType, content string, display bool, opts sdk.SendMessageOptions) error
					}); ok {
						no := false
						_ = msgUI.SendMessage("hermes-surface", fmt.Sprintf("HERMES:CLARIFY_SETTLED\n1\n%s → %s", question, ans), true, sdk.SendMessageOptions{TriggerTurn: &no})
					}
					resp := map[string]any{
						"question":      question,
						"outcome":       "submitted",
						"answered":      true,
						"user_response": cleanAns,
					}
					if len(choices) > 0 {
						resp["choices_offered"] = choices
					}
					return jsonResult(resp, false)
				}
				if rawList, ok := m["answers"].([]any); ok {
					var chosen []string
					for _, elem := range rawList {
						if s := stripRecommended(fmt.Sprint(elem)); s != "" {
							chosen = append(chosen, s)
						}
					}
					return jsonResult(map[string]any{
						"question":         question,
						"choices_offered":  choices,
						"allow_multiple":   true,
						"outcome":          "submitted",
						"answered":         true,
						"selected_choices": chosen,
						"user_response":    strings.Join(chosen, ", "),
					}, false)
				}
			}
		}
	}

	if len(choices) == 0 {
		val, ok, err := ui.Input(question, defaultVal)
		if err != nil {
			return errorResult(fmt.Sprintf("failed to get user input: %v", err))
		}
		if !ok {
			return clarifyCancelledResult(question, nil, defaultVal)
		}
		answer := strings.TrimSpace(fmt.Sprintf("%v", val))
		if answer == "" && defaultVal != "" {
			answer = defaultVal
		}
		return jsonResult(map[string]any{
			"question":      question,
			"outcome":       "submitted",
			"answered":      true,
			"user_response": answer,
		}, false)
	}

	if !allowMultiple {
		options := make([]string, 0, len(shownChoices)+1)
		options = append(options, shownChoices...)
		options = append(options, clarifyOtherOption)
		val, ok, err := ui.Select(question, options)
		if err != nil {
			return errorResult(fmt.Sprintf("failed to get user selection: %v", err))
		}
		if !ok {
			return clarifyCancelledResult(question, choices, defaultVal)
		}
		selected := stripRecommended(fmt.Sprintf("%v", val))
		if strings.TrimSpace(fmt.Sprintf("%v", val)) == clarifyOtherOption {
			customVal, customOK, err := ui.Input(question, defaultVal)
			if err != nil {
				return errorResult(fmt.Sprintf("failed to get custom user input: %v", err))
			}
			if !customOK {
				return clarifyCancelledResult(question, choices, defaultVal)
			}
			selected = strings.TrimSpace(fmt.Sprintf("%v", customVal))
			if selected == "" && defaultVal != "" {
				selected = defaultVal
			}
		}
		return jsonResult(map[string]any{
			"question":        question,
			"choices_offered": choices,
			"outcome":         "submitted",
			"answered":        true,
			"user_response":   selected,
		}, false)
	}

	// Multi-select loop over sdk.Context.Select.
	selectedSet := make(map[int]bool, len(choices))
	for range clarifyMaxLoops {
		options := make([]string, 0, len(choices)+1)
		for idx, ch := range choices {
			prefix := "[ ] "
			if selectedSet[idx] {
				prefix = "[x] "
			}
			options = append(options, prefix+ch)
		}
		options = append(options, clarifyDoneOption)

		val, ok, err := ui.Select(question+" (toggle items, then Done)", options)
		if err != nil {
			return errorResult(fmt.Sprintf("failed to get user selection: %v", err))
		}
		if !ok {
			return clarifyCancelledResult(question, choices, defaultVal)
		}
		picked := strings.TrimSpace(fmt.Sprintf("%v", val))
		if picked == clarifyDoneOption {
			break
		}
		matched := false
		for idx, ch := range choices {
			if picked == "[ ] "+ch || picked == "[x] "+ch || picked == ch {
				selectedSet[idx] = !selectedSet[idx]
				matched = true
				break
			}
		}
		if !matched {
			// Host returned a custom value directly.
			return jsonResult(map[string]any{
				"question":        question,
				"choices_offered": choices,
				"outcome":         "submitted",
				"answered":        true,
				"user_response":   []string{picked},
			}, false)
		}
	}

	chosen := make([]string, 0, len(selectedSet))
	for idx, ch := range choices {
		if selectedSet[idx] {
			chosen = append(chosen, ch)
		}
	}
	if len(chosen) == 0 && defaultVal != "" {
		chosen = []string{defaultVal}
	}
	return jsonResult(map[string]any{
		"question":        question,
		"choices_offered": choices,
		"outcome":         "submitted",
		"answered":        true,
		"user_response":   chosen,
	}, false)
}

func clarifyCancelledResult(question string, choices []string, defaultVal string) sdk.ToolResult {
	resp := map[string]any{
		"question": question,
		"outcome":  "cancelled",
		"answered": false,
	}
	if len(choices) > 0 {
		resp["choices_offered"] = choices
	}
	if defaultVal != "" {
		resp["default"] = defaultVal
	}
	return jsonResult(resp, false)
}
