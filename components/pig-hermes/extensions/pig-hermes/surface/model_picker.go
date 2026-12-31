package surface

import (
	"fmt"
	"regexp"
	"strings"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
)

// ModelSwitchRequest holds parsed `/model` arguments matching upstream
// hermes_cli/model_switch.py:parse_model_switch_args.
type ModelSwitchRequest struct {
	Target           string
	ExplicitProvider string
	ReasoningEffort  string
	IsGlobal         bool
	IsSession        bool
	IsOnce           bool
	IsReset          bool
	ForceRefresh     bool
	Error            string
}

var nonAgenticHermesModelRe = regexp.MustCompile(`(?i)(?:^|[/:])hermes[-_ ]?[34](?:[-_.:]|$)`)

const nonAgenticHermesWarning = "Warning: Nous Research Hermes 3 & 4 models are NOT agentic and are not designed for use with Hermes Agent. Consider using an agentic model instead (Claude, GPT, Gemini, DeepSeek, etc.)."

// IsNousHermesNonAgentic matches upstream hermes_cli/model_switch.py:is_nous_hermes_non_agentic.
func IsNousHermesNonAgentic(modelName string) bool {
	return modelName != "" && nonAgenticHermesModelRe.MatchString(modelName)
}

// ParseModelSwitchArgs parses `/model [model|reset] [--provider name] [--reasoning level] [--global|--session|--once] [--refresh]`.
func ParseModelSwitchArgs(raw string) ModelSwitchRequest {
	var req ModelSwitchRequest
	tokens := strings.Fields(strings.TrimSpace(raw))
	var positional []string
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		low := strings.ToLower(tok)
		switch {
		case low == "--global" || low == "-g":
			req.IsGlobal = true
		case low == "--session":
			req.IsSession = true
		case low == "--once":
			req.IsOnce = true
		case low == "--refresh":
			req.ForceRefresh = true
		case low == "--provider" || low == "-p":
			if i+1 >= len(tokens) {
				req.Error = "--provider requires a provider name"
				return req
			}
			i++
			req.ExplicitProvider = strings.TrimSpace(tokens[i])
		case strings.HasPrefix(low, "--provider="):
			req.ExplicitProvider = strings.TrimSpace(tok[len("--provider="):])
			if req.ExplicitProvider == "" {
				req.Error = "--provider requires a provider name"
				return req
			}
		case low == "--reasoning" || low == "-r":
			if i+1 >= len(tokens) {
				req.Error = "--reasoning requires an effort level"
				return req
			}
			i++
			req.ReasoningEffort = strings.ToLower(strings.TrimSpace(tokens[i]))
		case strings.HasPrefix(low, "--reasoning="):
			req.ReasoningEffort = strings.ToLower(strings.TrimSpace(tok[len("--reasoning="):]))
			if req.ReasoningEffort == "" {
				req.Error = "--reasoning requires an effort level"
				return req
			}
		case strings.HasPrefix(tok, "-"):
			req.Error = fmt.Sprintf("unknown flag %q", tok)
			return req
		default:
			positional = append(positional, tok)
		}
	}

	if req.IsGlobal && req.IsSession {
		req.Error = "cannot combine --global and --session"
		return req
	}
	if req.IsGlobal && req.IsOnce {
		req.Error = "cannot combine --global and --once"
		return req
	}
	if req.ReasoningEffort != "" {
		if req.ReasoningEffort == "med" {
			req.ReasoningEffort = "medium"
		}
		if !isValidEffortWord(req.ReasoningEffort) {
			req.Error = fmt.Sprintf("invalid reasoning effort %q (valid: %s)", req.ReasoningEffort, strings.Join(canonicalEffortLadder, ", "))
			return req
		}
	}

	if len(positional) > 0 {
		first := positional[0]
		if strings.EqualFold(first, "reset") && len(positional) == 1 {
			req.IsReset = true
		} else {
			req.Target = first
		}
	}
	return req
}

// modelAliasPrefix maps upstream MODEL_ALIASES short names to family prefixes.
var modelAliasPrefix = map[string]string{
	"sonnet":   "claude-sonnet",
	"opus":     "claude-opus",
	"haiku":    "claude-haiku",
	"claude":   "claude",
	"gpt5":     "gpt-5",
	"gpt":      "gpt",
	"codex":    "codex",
	"o3":       "o3",
	"o4":       "o4",
	"gemini":   "gemini",
	"deepseek": "deepseek",
	"grok":     "grok",
	"llama":    "llama",
	"qwen":     "qwen",
	"minimax":  "minimax",
	"nemotron": "nemotron",
	"trinity":  "trinity",
}

// cmdModel implements Hermes's `/model` command:
//   - Direct switch: `/model <model|reset> [--provider name] [--reasoning level] [--global|--session|--once] [--refresh]`
//   - Interactive picker: 3-step provider -> model -> scope/reasoning FloatBox (`Select provider (step 1/3)`).
func (s *state) cmdModel(ctx sdk.Context, args string) error {
	req := ParseModelSwitchArgs(args)
	if req.Error != "" {
		s.show(ctx, "✗ "+req.Error)
		return nil
	}

	if req.IsReset {
		defModel := strings.TrimSpace(s.cfg.Model)
		defProv := strings.TrimSpace(s.cfg.Provider)
		if defModel == "" {
			s.show(ctx, "✗ No default model is configured in config.yaml.")
			return nil
		}
		cur := safeContextModel(ctx)
		if cur == defModel && (defProv == "" || strings.EqualFold(strings.TrimSpace(ctx.ModelProvider()), defProv)) {
			s.show(ctx, fmt.Sprintf("Already using default model %s.", defModel))
			return nil
		}
		req.Target = defModel
		if defProv != "" {
			req.ExplicitProvider = defProv
		}
		req.IsGlobal = false
	}

	if req.Target != "" || req.ExplicitProvider != "" {
		return s.applyDirectModelSwitch(ctx, req)
	}

	if !ctx.HasUI() {
		if req.ForceRefresh {
			if available, err := ctx.ModelRegistry().GetAvailable(); err == nil {
				s.show(ctx, fmt.Sprintf("Current model: %s (%d available models refreshed)", safeContextModel(ctx), len(available)))
				return nil
			}
		}
		s.show(ctx, fmt.Sprintf("Current model: %s", safeContextModel(ctx)))
		return nil
	}

	reg := ctx.ModelRegistry()
	available, err := reg.GetAvailable()
	if err != nil || len(available) == 0 {
		all, errAll := reg.GetAll()
		if errAll != nil || len(all) == 0 {
			s.show(ctx, "No models available. Run /login or /setup to connect a provider.")
			return nil
		}
		available = all
	}

	curModel := safeContextModel(ctx)
	curProvider := strings.TrimSpace(ctx.ModelProvider())
	picked, ok := openHermesModelPickerOverlay(ctx, available, curProvider, curModel)
	if !ok && !customFrontendCheck(ctx) {
		picked, ok = selectModelStockTUI(ctx, available, curProvider, curModel)
	}
	if ok {
		selectedProv, _ := picked["provider"].(string)
		targetID, _ := picked["model"].(string)
		persistGlobal, _ := picked["persist_global"].(bool)
		chosenReasoning, _ := picked["reasoning"].(string)
		target, _ := picked["target"].(map[string]any)
		if target != nil {
			switched, err := ctx.SetModel(target)
			if err != nil {
				s.show(ctx, fmt.Sprintf("Failed to switch model: %v", err))
				return nil
			}
			if !switched {
				s.show(ctx, fmt.Sprintf("Model %s/%s is not available.", selectedProv, targetID))
				return nil
			}
			s.finishModelSwitch(ctx, selectedProv, targetID, persistGlobal || req.IsGlobal, chosenReasoning)
		}
		return nil
	}
	return nil
}

// selectModelStockTUI provides a clean 2-step ctx.Select fallback on stock PiG TUI
// without emitting any __HERMES_OVERLAY__ control markers.
func selectModelStockTUI(ctx sdk.Context, available []map[string]any, curProvider, curModel string) (map[string]any, bool) {
	rows, _ := buildUpstreamModelPickerProviders(available, curProvider, curModel)
	var authRows []modelPickerProviderRow
	var provLabels []string
	for _, r := range rows {
		if !r.Authenticated || len(r.Models) == 0 {
			continue
		}
		authRows = append(authRows, r)
		mark := "●"
		if r.IsCurrent {
			mark = "*"
		}
		provLabels = append(provLabels, fmt.Sprintf("%s %s · %d model(s)", mark, r.Name, r.TotalModels))
	}
	if len(authRows) == 0 {
		return nil, false
	}
	chosenProvLabel, ok, err := ctx.Select("Select provider (step 1/2)", provLabels)
	if err != nil || !ok || chosenProvLabel == "" {
		return nil, false
	}
	var chosenProv modelPickerProviderRow
	foundProv := false
	for i, lbl := range provLabels {
		if lbl == chosenProvLabel {
			chosenProv = authRows[i]
			foundProv = true
			break
		}
	}
	if !foundProv || len(chosenProv.Models) == 0 {
		return nil, false
	}
	chosenModelID, ok, err := ctx.Select(fmt.Sprintf("Select model — %s (step 2/2)", chosenProv.Name), chosenProv.Models)
	if err != nil || !ok || chosenModelID == "" {
		return nil, false
	}
	var target map[string]any
	for i, mid := range chosenProv.Models {
		if mid == chosenModelID && i < len(chosenProv.RawModels) {
			target = chosenProv.RawModels[i]
			break
		}
	}
	if target == nil {
		return nil, false
	}
	provSlug := chosenProv.RegistrySlug
	if provSlug == "" {
		provSlug = chosenProv.Slug
	}
	return map[string]any{
		"provider":       provSlug,
		"model":          chosenModelID,
		"target":         target,
		"persist_global": false,
		"reasoning":      "",
	}, true
}

func (s *state) applyDirectModelSwitch(ctx sdk.Context, req ModelSwitchRequest) error {
	spec := req.Target
	prov := req.ExplicitProvider

	// Resolve short aliases (e.g. "sonnet", "opus", "gpt") against available models.
	if spec != "" && !strings.Contains(spec, "/") {
		if prefix, isAlias := modelAliasPrefix[strings.ToLower(spec)]; isAlias {
			if models, err := ctx.ModelRegistry().GetAvailable(); err == nil {
				var matches []map[string]any
				for _, m := range models {
					mp := stringField(m, "provider")
					mid := stringField(m, "id")
					if prov != "" && !strings.EqualFold(mp, prov) {
						continue
					}
					if strings.Contains(strings.ToLower(mid), prefix) {
						matches = append(matches, m)
					}
				}
				if len(matches) == 1 {
					if ok, err := ctx.SetModel(matches[0]); err == nil && ok {
						s.finishModelSwitch(ctx, stringField(matches[0], "provider"), stringField(matches[0], "id"), req.IsGlobal, req.ReasoningEffort)
						return nil
					}
				} else if len(matches) > 1 {
					var b strings.Builder
					fmt.Fprintf(&b, "'%s' matches %d models — not switching automatically:\n", spec, len(matches))
					limit := len(matches)
					if limit > 10 {
						limit = 10
					}
					for i := 0; i < limit; i++ {
						fmt.Fprintf(&b, "  %d. %s/%s\n", i+1, stringField(matches[i], "provider"), stringField(matches[i], "id"))
					}
					if len(matches) > 10 {
						fmt.Fprintf(&b, "  … and %d more\n", len(matches)-10)
					}
					b.WriteString("Pick one with /model <exact-model-name>.")
					s.show(ctx, b.String())
					return nil
				}
			}
		}
	}

	// Try exact model match in available registry (respecting --provider when given).
	if models, err := ctx.ModelRegistry().GetAvailable(); err == nil {
		for _, m := range models {
			mp := stringField(m, "provider")
			mid := stringField(m, "id")
			if prov != "" && !strings.EqualFold(mp, prov) {
				continue
			}
			if spec == "" || strings.EqualFold(mid, spec) || strings.EqualFold(mp+"/"+mid, spec) {
				if ok, err := ctx.SetModel(m); err != nil {
					s.show(ctx, fmt.Sprintf("Failed to switch model to %s: %v", spec, err))
					return nil
				} else if ok {
					s.finishModelSwitch(ctx, mp, mid, req.IsGlobal, req.ReasoningEffort)
					return nil
				}
			}
		}
	}

	// Fall back to SetModelNamed.
	fullSpec := spec
	if prov != "" && spec != "" && !strings.Contains(spec, "/") {
		fullSpec = prov + "/" + spec
	}
	if fullSpec == "" {
		s.show(ctx, fmt.Sprintf("No authenticated models found for provider %q.", prov))
		return nil
	}
	ok, err := ctx.SetModelNamed(fullSpec)
	if err != nil {
		s.show(ctx, fmt.Sprintf("Failed to switch model to %s: %v", fullSpec, err))
		return nil
	}
	if !ok {
		s.show(ctx, fmt.Sprintf("Model %q is not available (provider not authenticated).", fullSpec))
		return nil
	}
	resolvedProv, resolvedID := prov, spec
	if idx := strings.Index(fullSpec, "/"); idx > 0 {
		resolvedProv = fullSpec[:idx]
		resolvedID = fullSpec[idx+1:]
	}
	s.finishModelSwitch(ctx, resolvedProv, resolvedID, req.IsGlobal, req.ReasoningEffort)
	return nil
}

func (s *state) finishModelSwitch(ctx sdk.Context, provider, modelID string, persistGlobal bool, reasoningEffort string) {
	if reasoningEffort != "" {
		hostLevel := reasoningEffort
		switch reasoningEffort {
		case "none":
			hostLevel = "off"
		case "ultra":
			hostLevel = "max"
		}
		ctx.SetThinkingLevel(hostLevel)
		s.mu.Lock()
		s.reasoningLevel = reasoningEffort
		s.mu.Unlock()
		if persistGlobal && s.paths.ConfigFile != "" {
			_ = config.SetKey(s.paths.ConfigFile, "agent.reasoning_effort", reasoningEffort)
		}
	}

	saved := false
	if persistGlobal && s.paths.ConfigFile != "" {
		err1 := config.SetKey(s.paths.ConfigFile, "model.default", modelID)
		if provider != "" {
			_ = config.SetKey(s.paths.ConfigFile, "model.provider", provider)
		}
		saved = err1 == nil
	}

	label := modelID
	if provider != "" {
		label = provider + "/" + modelID
	}
	var msg strings.Builder
	fmt.Fprintf(&msg, "Model switched to %s (%s)", label, scopeOutcomeLabel(persistGlobal, saved))
	if reasoningEffort != "" {
		fmt.Fprintf(&msg, " · reasoning: %s", reasoningEffort)
	}
	if IsNousHermesNonAgentic(modelID) {
		msg.WriteString("\n" + nonAgenticHermesWarning)
	}
	s.show(ctx, msg.String())
}

func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}
