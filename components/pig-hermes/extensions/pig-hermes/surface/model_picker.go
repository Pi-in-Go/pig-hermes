package surface

import (
	"fmt"
	"sort"
	"strings"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

// cmdModel implements Hermes's 2-step provider -> model picker using PiG's
// extension Select UI (`ctx.Select`) and `ctx.ModelRegistry()` / `ctx.SetModel`.
// When arguments are given (`/model <provider/model>` or `/model <id>`), switches directly.
func (s *state) cmdModel(ctx sdk.Context, args string) error {
	trimmed := strings.TrimSpace(args)
	if trimmed != "" {
		spec := trimmed
		if !strings.Contains(spec, "/") {
			if models, err := ctx.ModelRegistry().GetAvailable(); err == nil {
				for _, m := range models {
					if id := stringField(m, "id"); strings.EqualFold(id, spec) {
						if ok, err := ctx.SetModel(m); err != nil {
							s.show(ctx, fmt.Sprintf("Failed to switch model to %s: %v", spec, err))
							return nil
						} else if ok {
							s.show(ctx, fmt.Sprintf("Model switched to %s/%s", stringField(m, "provider"), id))
							return nil
						}
					}
				}
			}
		}
		ok, err := ctx.SetModelNamed(spec)
		if err != nil {
			s.show(ctx, fmt.Sprintf("Failed to switch model to %s: %v", spec, err))
			return nil
		}
		if !ok {
			s.show(ctx, fmt.Sprintf("Model %q is not available (provider not authenticated).", spec))
			return nil
		}
		s.show(ctx, fmt.Sprintf("Model switched to %s", spec))
		return nil
	}

	if !ctx.HasUI() {
		s.show(ctx, fmt.Sprintf("Current model: %s", ctx.Model()))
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

	// Group models by provider.
	byProvider := make(map[string][]map[string]any)
	for _, m := range available {
		prov := stringField(m, "provider")
		if prov == "" {
			prov = "other"
		}
		byProvider[prov] = append(byProvider[prov], m)
	}
	providers := make([]string, 0, len(byProvider))
	for p := range byProvider {
		providers = append(providers, p)
	}
	sort.Strings(providers)

	curModel := strings.TrimSpace(ctx.Model())

	// Step 1: Select provider (matching upstream Hermes `Select provider (step 1/2)`).
	provOptions := make([]string, 0, len(providers))
	for i, p := range providers {
		models := byProvider[p]
		marker := "○"
		for _, m := range models {
			if stringField(m, "id") == curModel || fmt.Sprintf("%s/%s", p, stringField(m, "id")) == curModel {
				marker = "*"
				break
			}
		}
		provOptions = append(provOptions, fmt.Sprintf("%d. %s %s · %d models", i+1, marker, p, len(models)))
	}

	provTitle := "Select provider (step 1/2)"
	if curModel != "" {
		provTitle += " · Current: " + curModel
	}
	choice, ok, err := ctx.Select(provTitle, provOptions)
	if err != nil || !ok {
		return nil
	}
	chosenStr, _ := choice.(string)
	selectedProv := ""
	for i, opt := range provOptions {
		if opt == chosenStr {
			selectedProv = providers[i]
			break
		}
	}
	if selectedProv == "" {
		return nil
	}

	// Step 2: Select model within chosen provider (`Select model (step 2/2)`).
	models := byProvider[selectedProv]
	sort.Slice(models, func(i, j int) bool {
		return stringField(models[i], "id") < stringField(models[j], "id")
	})
	modelOptions := make([]string, 0, len(models))
	for _, m := range models {
		id := stringField(m, "id")
		if id == curModel || fmt.Sprintf("%s/%s", selectedProv, id) == curModel {
			modelOptions = append(modelOptions, "✓ "+id)
		} else {
			modelOptions = append(modelOptions, "  "+id)
		}
	}

	modelChoice, ok, err := ctx.Select(fmt.Sprintf("Select model — %s (step 2/2)", selectedProv), modelOptions)
	if err != nil || !ok {
		return nil
	}
	chosenModelStr, _ := modelChoice.(string)
	for i, opt := range modelOptions {
		if opt == chosenModelStr {
			target := models[i]
			if switched, err := ctx.SetModel(target); err != nil {
				s.show(ctx, fmt.Sprintf("Failed to switch model: %v", err))
			} else if switched {
				s.show(ctx, fmt.Sprintf("Model switched to %s/%s", selectedProv, stringField(target, "id")))
			}
			return nil
		}
	}
	return nil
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
