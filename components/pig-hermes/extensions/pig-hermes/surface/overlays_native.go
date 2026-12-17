package surface

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

const hermesOverlayPrefix = "__HERMES_OVERLAY_B64__:"

type overlayEnvelope struct {
	Kind string `json:"kind"`
	Data any    `json:"data"`
}

func encodeHermesOverlay(kind string, data any, width int) []string {
	raw, err := json.Marshal(overlayEnvelope{Kind: kind, Data: data})
	if err != nil {
		return []string{""}
	}
	payload := hermesOverlayPrefix + base64.StdEncoding.EncodeToString(raw)
	if width < 20 {
		width = 80
	}
	// Split into chunks narrower than the host overlay inner width so the host
	// never truncates or injects extra spaces into the JSON payload.
	chunkW := width - 6
	if chunkW < 24 {
		chunkW = 24
	}
	var lines []string
	for len(payload) > 0 {
		if len(payload) <= chunkW {
			lines = append(lines, payload)
			break
		}
		lines = append(lines, payload[:chunkW])
		payload = payload[chunkW:]
	}
	return lines
}

// ── Native Pager Overlay (/tools, /status) ───────────────────────────────────

type pagerOverlayData struct {
	Title    string   `json:"title"`
	Lines    []string `json:"lines"`
	Offset   int      `json:"offset"`
	PageSize int      `json:"page_size"`
	Width    int      `json:"width,omitempty"`
}

type hermesPagerComponent struct {
	title    string
	lines    []string
	offset   int
	pageSize int
	width    int
}

func (c *hermesPagerComponent) Render(width int) []string {
	ps := c.pageSize
	if ps <= 0 {
		ps = 26
	}
	return encodeHermesOverlay("pager", pagerOverlayData{
		Title:    c.title,
		Lines:    c.lines,
		Offset:   c.offset,
		PageSize: ps,
		Width:    c.width,
	}, width)
}

func (c *hermesPagerComponent) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	ps := c.pageSize
	if ps <= 0 {
		ps = 26
	}
	maxOff := len(c.lines) - ps
	if maxOff < 0 {
		maxOff = 0
	}
	switch data {
	case "\x1b", "q", "Q", "\x03":
		return sdk.RemoteComponentResult{Done: true, Value: map[string]any{"dismissed": true}}, nil
	case "\x1b[A", "k":
		if c.offset > 0 {
			c.offset--
		}
	case "\x1b[B", "j":
		if c.offset < maxOff {
			c.offset++
		}
	case "\x1b[6~", " ", "\r", "\n":
		c.offset += ps
		if c.offset > maxOff {
			c.offset = maxOff
		}
	case "\x1b[5~", "b", "B":
		c.offset -= ps
		if c.offset < 0 {
			c.offset = 0
		}
	case "g":
		c.offset = 0
	case "G":
		c.offset = maxOff
	}
	return sdk.RemoteComponentResult{}, nil
}
func openHermesPagerOverlay(ctx sdk.Context, title string, lines []string, pageSize int, width int) bool {
	if !customFrontendCheck(ctx) {
		return false
	}
	comp := &hermesPagerComponent{
		title:    title,
		lines:    lines,
		pageSize: pageSize,
		width:    width,
	}
	raw, err := ctx.Custom(comp, sdk.RemoteOverlayOptions{
		Overlay: true,
	})
	if err != nil {
		return false
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return false
	}
	dismissed, _ := m["dismissed"].(bool)
	if dismissed {
		no := false
		_ = ctx.SendMessage(statusMessageType, "HERMES:SLASH_ECHO_ONLY", true, sdk.SendMessageOptions{TriggerTurn: &no})
	}
	return dismissed
}

// formatUpstreamToolsLines renders upstream canonicalSessionCommands.ts:renderToolsListing:
//
//	+------------------------------------------------------------------------------+
//	|                            (^_^)/ Available Tools                            |
//	+------------------------------------------------------------------------------+
//	  [toolset]
//	    * tool_name            - First sentence of description.
//
//	  Total: N tools  ヽ(^o^)ノ
func formatUpstreamToolsLines(tools []sdk.ToolInfo, activeSet map[string]bool) []string {
	type toolEntry struct {
		name string
		desc string
	}
	bySection := make(map[string][]toolEntry)
	total := 0
	for _, t := range tools {
		if len(activeSet) > 0 && !activeSet[t.Name] {
			continue
		}
		sec := toolsetCategoryFor(t.Name)
		desc := firstSentence(t.Description)
		bySection[sec] = append(bySection[sec], toolEntry{name: t.Name, desc: desc})
		total++
	}
	if total == 0 {
		return []string{"(;_;) No tools available"}
	}
	sections := make([]string, 0, len(bySection))
	for sec := range bySection {
		sections = append(sections, sec)
	}
	sort.Strings(sections)

	const title = "(^_^)/ Available Tools"
	pad := 78 - len(title)
	leftPad := pad / 2
	rightPad := pad - leftPad
	rule := "+" + strings.Repeat("-", 78) + "+"
	lines := []string{
		rule,
		"|" + strings.Repeat(" ", leftPad) + title + strings.Repeat(" ", rightPad) + "|",
		rule,
		"",
	}
	for _, sec := range sections {
		entries := bySection[sec]
		sort.Slice(entries, func(i, j int) bool { return entries[i].name < entries[j].name })
		lines = append(lines, fmt.Sprintf("  [%s]", sec))
		for _, e := range entries {
			lines = append(lines, fmt.Sprintf("    * %-20s - %s", e.name, e.desc))
		}
		lines = append(lines, "")
	}
	lines = append(lines, fmt.Sprintf("  Total: %d tools  ヽ(^o^)ノ", total))
	return lines
}

func firstSentence(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	// Upstream hermes_cli/cli_info_mixin.py:451 splits on ". " (period+space)
	// while keeping common abbreviations like "e.g." / "i.e." / "etc." intact.
	searchFrom := 0
	for searchFrom < len(s) {
		rel := strings.Index(s[searchFrom:], ". ")
		if rel < 0 {
			break
		}
		pos := searchFrom + rel
		prefix := strings.ToLower(s[:pos+1])
		if strings.HasSuffix(prefix, "e.g.") || strings.HasSuffix(prefix, "i.e.") || strings.HasSuffix(prefix, "etc.") || strings.HasSuffix(prefix, "vs.") {
			searchFrom = pos + 2
			continue
		}
		s = s[:pos+1]
		break
	}
	if len(s) > 84 {
		s = s[:83] + "…"
	}
	return s
}

// ── Native Skills Hub Overlay (/skills) ──────────────────────────────────────

type skillsHubOverlayData struct {
	Stage         string   `json:"stage"`
	SelectedCat   string   `json:"selected_cat,omitempty"`
	Categories    []string `json:"categories,omitempty"`
	CategoryCount []int    `json:"category_counts,omitempty"`
	Skills        []string `json:"skills,omitempty"`
	Selected      int      `json:"selected"`
	SkillName     string   `json:"skill_name,omitempty"`
	SkillDesc     string   `json:"skill_desc,omitempty"`
	SkillPath     string   `json:"skill_path,omitempty"`
	Detail        string   `json:"detail,omitempty"`
	Err           string   `json:"err,omitempty"`
}

func (c *skillsHubComponent) RenderNative(width int) []string {
	switch c.stage {
	case "skill":
		cat := c.currentCat()
		list := c.byCategory[cat]
		names := make([]string, len(list))
		for i, sk := range list {
			names[i] = sk.Name
		}
		return encodeHermesOverlay("skills_hub", skillsHubOverlayData{
			Stage:       "skill",
			SelectedCat: cat,
			Skills:      names,
			Selected:    c.skillIdx,
		}, width)
	case "actions":
		sk, _ := c.currentSkill()
		return encodeHermesOverlay("skills_hub", skillsHubOverlayData{
			Stage:       "actions",
			SelectedCat: c.currentCat(),
			SkillName:   sk.Name,
			SkillDesc:   sk.Description,
			SkillPath:   sk.Path,
			Detail:      c.detail,
		}, width)
	default:
		counts := make([]int, len(c.categories))
		for i, cat := range c.categories {
			counts[i] = len(c.byCategory[cat])
		}
		return encodeHermesOverlay("skills_hub", skillsHubOverlayData{
			Stage:         "category",
			Categories:    c.categories,
			CategoryCount: counts,
			Selected:      c.catIdx,
		}, width)
	}
}

// ── Native Sessions Overlay (/sessions) ──────────────────────────────────────

type sessionRowPayload struct {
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

type sessionsOverlayPayload struct {
	LiveCount      int                 `json:"live_count"`
	ResumableCount int                 `json:"resumable_count"`
	Rows           []sessionRowPayload `json:"rows"`
	Selected       int                 `json:"selected"`
	Draft          string              `json:"draft,omitempty"`
	DraftModel     string              `json:"draft_model,omitempty"`
	Err            string              `json:"err,omitempty"`
}

func relativeSessionAgeString(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "today"
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02"} {
		if ts, err := time.Parse(layout, raw); err == nil {
			days := time.Since(ts).Hours() / 24
			if days < 1 {
				return "today"
			}
			if days < 2 {
				return "yesterday"
			}
			return fmt.Sprintf("%dd ago", int(days))
		}
	}
	return "today"
}

// ── Native Model Picker Overlay (/model) ─────────────────────────────────────

type upstreamProviderCatalogEntry struct {
	Slug     string
	Name     string
	AuthType string // "api_key" | "oauth_device_code" | "oauth_external" | "oauth_minimax" | "aws_sdk" | "vertex"
	KeyEnv   string
	Aliases  []string
}

// upstreamProviderCatalog matches upstream hermes_cli/inventory.py:build_model_options_payload
// canonical provider order (50 providers) verbatim.
var upstreamProviderCatalog = []upstreamProviderCatalogEntry{
	{Slug: "nous", Name: "Nous Portal", AuthType: "oauth_device_code"},
	{Slug: "fireworks", Name: "Fireworks AI", AuthType: "api_key", Aliases: []string{"fireworks-ai", "fw"}},
	{Slug: "openrouter", Name: "OpenRouter", AuthType: "api_key"},
	{Slug: "novita", Name: "NovitaAI", AuthType: "api_key", Aliases: []string{"novita-ai", "novitaai"}},
	{Slug: "lmstudio", Name: "LM Studio", AuthType: "api_key"},
	{Slug: "anthropic", Name: "Anthropic", AuthType: "api_key"},
	{Slug: "openai-codex", Name: "ChatGPT or Codex Subscription", AuthType: "oauth_external"},
	{Slug: "openai-api", Name: "OpenAI API", AuthType: "api_key", Aliases: []string{"openai"}},
	{Slug: "alibaba", Name: "Qwen Cloud", AuthType: "api_key", Aliases: []string{"dashscope", "qwen"}},
	{Slug: "xai-oauth", Name: "xAI Grok OAuth (SuperGrok / Premium+)", AuthType: "oauth_external"},
	{Slug: "xiaomi", Name: "Xiaomi MiMo", AuthType: "api_key"},
	{Slug: "tencent-tokenhub", Name: "Tencent TokenHub", AuthType: "api_key"},
	{Slug: "tencent-tokenplan", Name: "Tencent TokenPlan", AuthType: "api_key"},
	{Slug: "nvidia", Name: "NVIDIA NIM", AuthType: "api_key"},
	{Slug: "huggingface", Name: "Hugging Face", AuthType: "api_key"},
	{Slug: "gemini", Name: "Google AI Studio", AuthType: "api_key", Aliases: []string{"google", "google-gemini", "google-ai-studio"}},
	{Slug: "vertex", Name: "Google Vertex AI", AuthType: "vertex", Aliases: []string{"google-vertex"}},
	{Slug: "deepseek", Name: "DeepSeek", AuthType: "api_key"},
	{Slug: "xai", Name: "xAI", AuthType: "api_key"},
	{Slug: "zai", Name: "Z.AI / GLM", AuthType: "api_key", Aliases: []string{"zhipu", "glm"}},
	{Slug: "kimi-coding", Name: "Kimi / Kimi Coding Plan", AuthType: "api_key", Aliases: []string{"moonshot", "kimi"}},
	{Slug: "kimi-coding-cn", Name: "Kimi / Moonshot (China)", AuthType: "api_key"},
	{Slug: "stepfun", Name: "StepFun Step Plan", AuthType: "api_key"},
	{Slug: "minimax", Name: "MiniMax", AuthType: "api_key"},
	{Slug: "minimax-oauth", Name: "MiniMax (OAuth)", AuthType: "oauth_minimax"},
	{Slug: "minimax-cn", Name: "MiniMax (China)", AuthType: "api_key"},
	{Slug: "ollama-cloud", Name: "Ollama Cloud", AuthType: "api_key", Aliases: []string{"ollama"}},
	{Slug: "arcee", Name: "Arcee AI", AuthType: "api_key"},
	{Slug: "gmi", Name: "GMI Cloud", AuthType: "api_key"},
	{Slug: "kilocode", Name: "Kilo Code", AuthType: "api_key"},
	{Slug: "opencode-zen", Name: "OpenCode Zen", AuthType: "api_key"},
	{Slug: "opencode-go", Name: "OpenCode Go", AuthType: "api_key"},
	{Slug: "bedrock", Name: "AWS Bedrock", AuthType: "aws_sdk", Aliases: []string{"amazon-bedrock"}},
	{Slug: "azure-foundry", Name: "Azure Foundry", AuthType: "api_key", Aliases: []string{"azure", "azure-openai"}},
	{Slug: "ai-gateway", Name: "Vercel AI Gateway", AuthType: "api_key", Aliases: []string{"vercel"}},
	{Slug: "qwen-oauth", Name: "Qwen OAuth (Portal)", AuthType: "oauth_external"},
	{Slug: "actual", Name: "Actual Computer", AuthType: "api_key"},
	{Slug: "alibaba-cn", Name: "Alibaba Cloud DashScope (China)", AuthType: "api_key"},
	{Slug: "alibaba-token-plan", Name: "Alibaba Cloud (Token Plan)", AuthType: "api_key"},
	{Slug: "alibaba-token-plan-cn", Name: "Alibaba Cloud (Token Plan, China)", AuthType: "api_key"},
	{Slug: "alibaba-coding-plan", Name: "Alibaba Cloud (Coding Plan)", AuthType: "api_key"},
	{Slug: "alibaba-coding-plan-cn", Name: "Alibaba Cloud (Coding Plan, China)", AuthType: "api_key"},
	{Slug: "commandcode", Name: "CommandCode", AuthType: "api_key"},
	{Slug: "commandcode-anthropic", Name: "CommandCode (Anthropic)", AuthType: "api_key"},
	{Slug: "custom", Name: "Custom endpoint", AuthType: "api_key"},
	{Slug: "deepinfra", Name: "DeepInfra", AuthType: "api_key", KeyEnv: "DEEPINFRA_API_KEY"},
	{Slug: "meta-ai", Name: "Meta Model API", AuthType: "api_key", KeyEnv: "META_API_KEY"},
	{Slug: "nebius-token-factory", Name: "Nebius Token Factory", AuthType: "api_key", KeyEnv: "NEBIUS_API_KEY", Aliases: []string{"nebius"}},
	{Slug: "router", Name: "Ramp Router", AuthType: "api_key", KeyEnv: "ROUTER_API_KEY"},
	{Slug: "upstage", Name: "Upstage Solar", AuthType: "api_key", KeyEnv: "UPSTAGE_API_KEY"},
}

type modelPickerProviderRow struct {
	Slug          string           `json:"slug"`
	Name          string           `json:"name"`
	AuthType      string           `json:"auth_type"`
	Authenticated bool             `json:"authenticated"`
	IsCurrent     bool             `json:"is_current"`
	TotalModels   int              `json:"total_models"`
	Warning       string           `json:"warning,omitempty"`
	Models        []string         `json:"models,omitempty"`
	RawModels     []map[string]any `json:"-"`
	RegistrySlug  string           `json:"-"`
}

type modelPickerOverlayPayload struct {
	Stage         string                   `json:"stage"`
	CurrentModel  string                   `json:"current_model"`
	Filter        string                   `json:"filter"`
	PersistGlobal bool                     `json:"persist_global"`
	Providers     []modelPickerProviderRow `json:"providers,omitempty"`
	ProviderIdx   int                      `json:"provider_idx"`
	ProviderName  string                   `json:"provider_name,omitempty"`
	Models        []string                 `json:"models,omitempty"`
	ModelIdx      int                      `json:"model_idx"`
	PendingModel  string                   `json:"pending_model,omitempty"`
	ReasoningRows []string                 `json:"reasoning_rows,omitempty"`
	ReasoningIdx  int                      `json:"reasoning_idx"`
	Warning       string                   `json:"warning,omitempty"`
	Notice        string                   `json:"notice,omitempty"`
}

var modelReasoningLabels = []string{
	"xhigh",
	"high",
	"medium",
	"low",
	"minimal",
	"none (disable reasoning)",
	"Keep current effort",
}

var modelReasoningValues = []string{
	"xhigh",
	"high",
	"medium",
	"low",
	"minimal",
	"none",
	"",
}

type modelPickerComponent struct {
	stage         string // "provider" | "model" | "reasoning"
	currentModel  string
	filter        string
	persistGlobal bool
	providers     []modelPickerProviderRow
	providerIdx   int
	modelIdx      int
	pendingModel  string
	pendingTarget map[string]any
	pendingProv   string
	reasoningIdx  int
	notice        string
}

func (c *modelPickerComponent) filteredProviders() []modelPickerProviderRow {
	q := strings.ToLower(strings.TrimSpace(c.filter))
	if q == "" {
		return c.providers
	}
	var out []modelPickerProviderRow
	for _, p := range c.providers {
		if strings.Contains(strings.ToLower(p.Name), q) ||
			strings.Contains(strings.ToLower(p.Slug), q) ||
			strings.Contains(strings.ToLower(p.RegistrySlug), q) {
			out = append(out, p)
		}
	}
	return out
}

func (c *modelPickerComponent) selectedProvider() (modelPickerProviderRow, bool) {
	provs := c.filteredProviders()
	if c.providerIdx < 0 || c.providerIdx >= len(provs) {
		return modelPickerProviderRow{}, false
	}
	return provs[c.providerIdx], true
}

func (c *modelPickerComponent) filteredModels() ([]string, []map[string]any) {
	prov, ok := c.selectedProvider()
	if !ok {
		return nil, nil
	}
	q := strings.ToLower(strings.TrimSpace(c.filter))
	if q == "" {
		return prov.Models, prov.RawModels
	}
	var names []string
	var raws []map[string]any
	for i, m := range prov.Models {
		if strings.Contains(strings.ToLower(m), q) {
			names = append(names, m)
			if i < len(prov.RawModels) {
				raws = append(raws, prov.RawModels[i])
			}
		}
	}
	return names, raws
}

func (c *modelPickerComponent) Render(width int) []string {
	provs := c.filteredProviders()
	if c.providerIdx >= len(provs) && len(provs) > 0 {
		c.providerIdx = 0
	}
	payload := modelPickerOverlayPayload{
		Stage:         c.stage,
		CurrentModel:  c.currentModel,
		Filter:        c.filter,
		PersistGlobal: c.persistGlobal,
		Providers:     provs,
		ProviderIdx:   c.providerIdx,
		Notice:        c.notice,
	}
	if c.stage == "model" {
		if prov, ok := c.selectedProvider(); ok {
			payload.ProviderName = prov.Name
			payload.Warning = prov.Warning
		}
		models, _ := c.filteredModels()
		if c.modelIdx >= len(models) && len(models) > 0 {
			c.modelIdx = 0
		}
		payload.Models = models
		payload.ModelIdx = c.modelIdx
	} else if c.stage == "reasoning" {
		payload.PendingModel = c.pendingModel
		payload.ReasoningRows = modelReasoningLabels
		payload.ReasoningIdx = c.reasoningIdx
	}
	return encodeHermesOverlay("model_picker", payload, width)
}

func (c *modelPickerComponent) HandleInput(data string) (sdk.RemoteComponentResult, error) {
	c.notice = ""
	// Ctrl+G toggles persistGlobal on every list stage (matching upstream modelPicker.tsx).
	if data == "\x07" {
		c.persistGlobal = !c.persistGlobal
		return sdk.RemoteComponentResult{}, nil
	}
	if data == "\x03" {
		return sdk.RemoteComponentResult{Done: true, Value: nil}, nil
	}

	switch c.stage {
	case "reasoning":
		switch data {
		case "\x1b":
			c.stage = "model"
			c.reasoningIdx = 0
		case "q", "Q":
			return sdk.RemoteComponentResult{Done: true, Value: nil}, nil
		case "\x1b[A", "k":
			if c.reasoningIdx > 0 {
				c.reasoningIdx--
			}
		case "\x1b[B", "j":
			if c.reasoningIdx < len(modelReasoningLabels)-1 {
				c.reasoningIdx++
			}
		case "\r", "\n":
			val := ""
			if c.reasoningIdx >= 0 && c.reasoningIdx < len(modelReasoningValues) {
				val = modelReasoningValues[c.reasoningIdx]
			}
			return sdk.RemoteComponentResult{Done: true, Value: map[string]any{
				"provider":       c.pendingProv,
				"model":          c.pendingModel,
				"target":         c.pendingTarget,
				"persist_global": c.persistGlobal,
				"reasoning":      val,
			}}, nil
		}
		return sdk.RemoteComponentResult{}, nil

	case "model":
		models, raws := c.filteredModels()
		switch data {
		case "\x1b":
			if c.filter != "" {
				c.filter = ""
				c.modelIdx = 0
			} else {
				c.stage = "provider"
				c.modelIdx = 0
			}
		case "q":
			if c.filter == "" {
				return sdk.RemoteComponentResult{Done: true, Value: nil}, nil
			}
			c.filter += data
			c.modelIdx = 0
		case "\x1b[A":
			if c.modelIdx > 0 {
				c.modelIdx--
			}
		case "\x1b[B":
			if c.modelIdx < len(models)-1 {
				c.modelIdx++
			}
		case "\x7f", "\b":
			if len(c.filter) > 0 {
				r := []rune(c.filter)
				c.filter = string(r[:len(r)-1])
				c.modelIdx = 0
			}
		case "\r", "\n":
			if c.modelIdx >= 0 && c.modelIdx < len(models) {
				prov, _ := c.selectedProvider()
				c.pendingProv = prov.RegistrySlug
				if c.pendingProv == "" {
					c.pendingProv = prov.Slug
				}
				c.pendingModel = models[c.modelIdx]
				if c.modelIdx < len(raws) {
					c.pendingTarget = raws[c.modelIdx]
				}
				c.stage = "reasoning"
				c.reasoningIdx = len(modelReasoningLabels) - 1 // default "Keep current effort"
			}
		default:
			if len(data) == 1 && data[0] >= 32 && data[0] < 127 {
				c.filter += data
				c.modelIdx = 0
			}
		}
		return sdk.RemoteComponentResult{}, nil

	default: // "provider"
		provs := c.filteredProviders()
		switch data {
		case "\x1b":
			if c.filter != "" {
				c.filter = ""
				c.providerIdx = 0
			} else {
				return sdk.RemoteComponentResult{Done: true, Value: nil}, nil
			}
		case "q":
			if c.filter == "" {
				return sdk.RemoteComponentResult{Done: true, Value: nil}, nil
			}
			c.filter += data
			c.providerIdx = 0
		case "\x1b[A":
			if c.providerIdx > 0 {
				c.providerIdx--
			}
		case "\x1b[B":
			if c.providerIdx < len(provs)-1 {
				c.providerIdx++
			}
		case "\x7f", "\b":
			if len(c.filter) > 0 {
				r := []rune(c.filter)
				c.filter = string(r[:len(r)-1])
				c.providerIdx = 0
			}
		case "\x04": // Ctrl+D disconnect
			if prov, ok := c.selectedProvider(); ok {
				if !prov.Authenticated {
					c.notice = fmt.Sprintf("Provider %s is not connected.", prov.Name)
				} else {
					c.notice = fmt.Sprintf("Use /logout or remove %s credentials from .env / auth.json to disconnect.", prov.Name)
				}
			}
		case "\r", "\n":
			if prov, ok := c.selectedProvider(); ok {
				if !prov.Authenticated || len(prov.Models) == 0 {
					if prov.AuthType == "api_key" {
						c.notice = fmt.Sprintf("Provider %s has no API key configured — run /setup or /login", prov.Name)
					} else {
						c.notice = fmt.Sprintf("Provider %s needs setup — run /login or `pig-hermes model`", prov.Name)
					}
					return sdk.RemoteComponentResult{}, nil
				}
				// Re-index to full providers slice before clearing filter.
				for i, fp := range c.providers {
					if fp.Slug == prov.Slug {
						c.providerIdx = i
						break
					}
				}
				c.filter = ""
				c.modelIdx = 0
				c.stage = "model"
			}
		default:
			if len(data) == 1 && data[0] >= 32 && data[0] < 127 {
				c.filter += data
				c.providerIdx = 0
			}
		}
		return sdk.RemoteComponentResult{}, nil
	}
}

// buildUpstreamModelPickerProviders merges PiG's configured/available models with
// upstream Hermes's 50-provider canonical catalog, matching upstream
// hermes_cli/inventory.py:_reorder_canonical: canonical catalog providers appear
// first in canonical order (with `*`/`●` auth marks or `(no key)`/`(needs setup)`),
// and any non-canonical PiG/custom providers appear after them.
func buildUpstreamModelPickerProviders(available []map[string]any, curProvider, curModel string) ([]modelPickerProviderRow, int) {
	byProv := make(map[string][]map[string]any)
	for _, m := range available {
		p := strings.ToLower(strings.TrimSpace(stringField(m, "provider")))
		if p == "" {
			p = "other"
		}
		byProv[p] = append(byProv[p], m)
	}
	for p := range byProv {
		sort.Slice(byProv[p], func(i, j int) bool {
			return stringField(byProv[p][i], "id") < stringField(byProv[p][j], "id")
		})
	}

	curProvLower := strings.ToLower(strings.TrimSpace(curProvider))
	usedProvKeys := make(map[string]bool)

	matchRegistry := func(entry upstreamProviderCatalogEntry) (string, []map[string]any) {
		if ms, ok := byProv[entry.Slug]; ok && len(ms) > 0 {
			return entry.Slug, ms
		}
		for _, alias := range entry.Aliases {
			if ms, ok := byProv[alias]; ok && len(ms) > 0 {
				return alias, ms
			}
		}
		// Upstream hermes_cli/inventory.py:1012-1023 maps custom/non-canonical
		// OpenAI-compatible endpoints (like "stub") onto the canonical "custom"
		// ("Custom endpoint") row when it is the active provider.
		if entry.Slug == "custom" && curProvLower != "" && !usedProvKeys[curProvLower] {
			if ms, ok := byProv[curProvLower]; ok && len(ms) > 0 {
				return curProvLower, ms
			}
		}
		return "", nil
	}

	var authExtra []modelPickerProviderRow
	var catalogRows []modelPickerProviderRow

	for _, entry := range upstreamProviderCatalog {
		regKey, ms := matchRegistry(entry)
		authenticated := len(ms) > 0
		if regKey != "" {
			usedProvKeys[regKey] = true
		}
		var modelIDs []string
		isCur := false
		for _, m := range ms {
			id := stringField(m, "id")
			modelIDs = append(modelIDs, id)
			if curModel != "" && (id == curModel || fmt.Sprintf("%s/%s", regKey, id) == curModel) {
				isCur = true
			}
		}
		if !isCur && curProvLower != "" && (curProvLower == entry.Slug || curProvLower == regKey) {
			isCur = true
		}
		warning := ""
		if !authenticated {
			// Upstream hermes_cli/inventory.py:844-845: unconfigured api_key providers
			// surface `paste <KEY_ENV> to activate`; others surface setup guidance.
			if entry.AuthType == "api_key" && entry.KeyEnv != "" {
				warning = fmt.Sprintf("paste %s to activate", entry.KeyEnv)
			}
		}
		catalogRows = append(catalogRows, modelPickerProviderRow{
			Slug:          entry.Slug,
			Name:          entry.Name,
			AuthType:      entry.AuthType,
			Authenticated: authenticated,
			IsCurrent:     isCur,
			TotalModels:   len(modelIDs),
			Warning:       warning,
			Models:        modelIDs,
			RawModels:     ms,
			RegistrySlug:  regKey,
		})
	}

	// Include any authenticated PiG providers not in upstream's 50-provider list
	// (the ones the user has configured) at the top so the user can always select them.
	extraKeys := make([]string, 0)
	for p := range byProv {
		if !usedProvKeys[p] {
			extraKeys = append(extraKeys, p)
		}
	}
	sort.Strings(extraKeys)
	for _, p := range extraKeys {
		ms := byProv[p]
		modelIDs := make([]string, 0, len(ms))
		isCur := curProvLower == p
		for _, m := range ms {
			id := stringField(m, "id")
			modelIDs = append(modelIDs, id)
			if curModel != "" && (id == curModel || fmt.Sprintf("%s/%s", p, id) == curModel) {
				isCur = true
			}
		}
		authExtra = append(authExtra, modelPickerProviderRow{
			Slug:          p,
			Name:          p,
			AuthType:      "oauth_external",
			Authenticated: true,
			IsCurrent:     isCur,
			TotalModels:   len(modelIDs),
			Models:        modelIDs,
			RawModels:     ms,
			RegistrySlug:  p,
		})
	}

	// Upstream _reorder_canonical: canonical catalog providers first in canonical
	// order, then non-canonical / custom providers after them.
	all := make([]modelPickerProviderRow, 0, len(catalogRows)+len(authExtra))
	all = append(all, catalogRows...)
	all = append(all, authExtra...)

	// Upstream ui-tui/src/components/modelPicker.tsx:167-172:
	// setProviderIdx(Math.max(0, next.findIndex(p => p.is_current))).
	initialIdx := 0
	for i, r := range all {
		if r.IsCurrent {
			initialIdx = i
			break
		}
	}
	return all, initialIdx
}

func openHermesModelPickerOverlay(ctx sdk.Context, available []map[string]any, curProvider, curModel string) (map[string]any, bool) {
	if !customFrontendCheck(ctx) {
		return nil, false
	}
	rows, initIdx := buildUpstreamModelPickerProviders(available, curProvider, curModel)
	comp := &modelPickerComponent{
		stage:        "provider",
		currentModel: curModel,
		providers:    rows,
		providerIdx:  initIdx,
	}
	raw, err := ctx.Custom(comp, sdk.RemoteOverlayOptions{
		Overlay: true,
	})
	if err != nil {
		return nil, false
	}
	if m, ok := raw.(map[string]any); ok {
		if dismissed, _ := m["dismissed"].(bool); dismissed {
			no := false
			_ = ctx.SendMessage(statusMessageType, "HERMES:SLASH_ECHO_ONLY", true, sdk.SendMessageOptions{TriggerTurn: &no})
			return nil, false
		}
		return m, true
	}
	no := false
	_ = ctx.SendMessage(statusMessageType, "HERMES:SLASH_ECHO_ONLY", true, sdk.SendMessageOptions{TriggerTurn: &no})
	return nil, false
}

// Keep unused imports satisfied if os/filepath are used in sibling methods.
var (
	_ = os.ReadFile
	_ = filepath.Base
)
