package frontend

import (
	"encoding/base64"
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	fe "github.com/MichaelKinsy/PiG/extensions/sdk/frontend"
	"github.com/MichaelKinsy/PiG/extensions/sdk/tui"
	ternfe "github.com/MichaelKinsy/pigpen/piglets/pig-tern/frontend"
	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

const (
	hermesBrandName    = "pig-hermes"
	hermesBrandVersion = "0.1.0"
	hermesBrandMark    = "☤"

	hermesChromeStatePrefix = "__HERMES_CHROME_STATE__:"
	hermesWelcomeDataPrefix = "__HERMES_WELCOME_DATA__:"
	hermesDockTodoPrefix    = "__HERMES_DOCK_TODO__:"
	hermesDockQueuePrefix   = "__HERMES_DOCK_QUEUE__:"
)

// hermesNativeUIState holds interactive native-Tern state shared across hooks
// (sidebar refresh trigger, latest decoded welcome/chrome snapshots).
type hermesNativeUIState struct {
	mu      sync.Mutex
	refresh func()
	welcome *WelcomeData
	chrome  *ChromeState
	act     func(fe.Action)
}

func (u *hermesNativeUIState) setRefresh(fn func()) {
	u.mu.Lock()
	u.refresh = fn
	u.mu.Unlock()
}

func (u *hermesNativeUIState) setAct(fn func(fe.Action)) {
	u.mu.Lock()
	u.act = fn
	u.mu.Unlock()
}

func (u *hermesNativeUIState) invokeAct(a fe.Action) {
	u.mu.Lock()
	fn := u.act
	u.mu.Unlock()
	if fn != nil {
		fn(a)
	}
}
func (u *hermesNativeUIState) cachedWelcome() (WelcomeData, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.welcome == nil {
		return WelcomeData{}, false
	}
	return *u.welcome, true
}

func (u *hermesNativeUIState) cachedChrome() (ChromeState, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.chrome == nil {
		return ChromeState{}, false
	}
	return *u.chrome, true
}

// hermesNativeFrontend wraps ternfe.FrontendWith so that:
//   - PIG_HERMES_STOCK_TUI=1 declines both native and ANSI (falling back to PiG's stock TUI).
//   - A nil Getenv on fe.Env (used by some unit tests) declines cleanly.
type hermesNativeFrontend struct {
	inner   fe.Frontend
	uiState *hermesNativeUIState
}

func newHermesNativeFrontend() fe.Frontend {
	uiState := &hermesNativeUIState{}
	return hermesNativeFrontend{
		uiState: uiState,
		inner: ternfe.FrontendWith(ternfe.Options{
			Brand: &ternfe.Brand{
				Name:    hermesBrandName,
				Version: hermesBrandVersion,
				Welcome: func(ctx ternfe.WelcomeContext) (tern.WireNode, bool) {
					return hermesWelcomeNode(ctx, uiState)
				},
			},
			ToolMapper:  hermesToolMapper,
			ToolGrouper: hermesToolGrouper(),
			SideRegion: &ternfe.SideRegion{
				Side:       ui.SideRight,
				Variant:    ui.OverlayEdge,
				Size:       ui.SizeSM,
				Role:       "hermes.sidebar",
				Head:       ui.T(hermesBrandMark + " " + hermesBrandName),
				SetRefresh: uiState.setRefresh,
				Nodes: func(ctx ternfe.SideRegionContext) []tern.Element {
					return hermesSideRegionNodes(ctx, uiState)
				},
			},
			WorkingRenderer: hermesWorkingRenderer,
			TurnReceipt: func(ctx ternfe.TurnReceiptContext) (tern.Element, bool) {
				return hermesTurnReceipt(ctx, uiState)
			},
			FormCardRenderer: &ternfe.FormCardRenderer{
				Build:    hermesFormCardBuild,
				OnAction: hermesFormCardAction,
			},
			ToastMapper: hermesToastMapper,
			AssistantTurnFooter: func(ctx ternfe.AssistantTurnContext) (tern.WireNode, bool) {
				return hermesAssistantTurnFooter(ctx, uiState)
			},
			FooterFilter: hermesFooterFilter,
			DockLinesMapper: func(ctx ternfe.DockLinesContext) ([]tern.Element, bool) {
				return hermesDockLinesMapper(ctx, uiState)
			},
			OverlayMapper: hermesOverlayMapper,
			StructuredTranscript: fe.StructuredTranscriptOptions{
				Toasts:         true,
				AssistantTurns: true,
				FormCards:      true,
			},
		}),
	}
}

func (f hermesNativeFrontend) Open(env fe.Env) (fe.Session, error) {
	if env.Getenv == nil {
		return nil, nil
	}
	if env.Getenv("PIG_HERMES_STOCK_TUI") == "1" {
		return nil, nil
	}
	if f.uiState != nil {
		f.uiState.setAct(env.Act)
	}
	return f.inner.Open(env)
}

// hermesWelcomeNode builds pig-hermes's native Tern welcome card replacing PiG's
// startup header lines. Uses the piglet's own name ("pig-hermes") and mark ("☤"),
// and surfaces real SessionPanel fields when WelcomeData/ChromeState have arrived.
func hermesWelcomeNode(ctx ternfe.WelcomeContext, uiState *hermesNativeUIState) (tern.WireNode, bool) {
	name := strings.TrimSpace(ctx.Name)
	if name == "" {
		name = hermesBrandName
	}
	head := hermesBrandMark + " " + name
	ver := strings.TrimSpace(ctx.Version)
	if uiState != nil {
		if wd, ok := uiState.cachedWelcome(); ok && strings.TrimSpace(wd.Version) != "" {
			ver = strings.TrimSpace(wd.Version)
		}
	}
	if ver != "" {
		head += " v" + strings.TrimPrefix(ver, "v")
	}

	children := []tern.WireNode{
		{
			ID: ctx.ID + ".sub",
			K:  tern.KindText,
			P: map[string]any{
				"spans": []any{
					map[string]any{"t": "PiG", "s": "accent"},
					map[string]any{"t": " · ", "s": "dim"},
					map[string]any{"t": "/model", "s": "mono"},
					map[string]any{"t": " models · ", "s": "dim"},
					map[string]any{"t": "/sessions", "s": "mono"},
					map[string]any{"t": " sessions · ", "s": "dim"},
					map[string]any{"t": "/tools", "s": "mono"},
					map[string]any{"t": " tools · ", "s": "dim"},
					map[string]any{"t": "/diff", "s": "mono"},
					map[string]any{"t": " diff", "s": "dim"},
				},
			},
		},
	}

	if uiState != nil {
		if wd, ok := uiState.cachedWelcome(); ok {
			var kvItems []any
			if wd.Profile != "" {
				kvItems = append(kvItems, map[string]any{"k": "Profile", "v": wd.Profile})
			}
			if wd.SessionID != "" {
				kvItems = append(kvItems, map[string]any{"k": "Session", "v": wd.SessionID})
			}
			if wd.Cwd != "" {
				kvItems = append(kvItems, map[string]any{"k": "Workspace", "v": wd.Cwd})
			}
			if wd.ToolsCount > 0 {
				kvItems = append(kvItems, map[string]any{"k": "Tools", "v": fmt.Sprintf("%d in %d toolsets", wd.ToolsCount, len(wd.Toolsets))})
			}
			if wd.SkillsCount > 0 {
				kvItems = append(kvItems, map[string]any{"k": "Skills", "v": strconv.Itoa(wd.SkillsCount)})
			}
			if len(wd.MCPServers) > 0 {
				connected := 0
				for _, srv := range wd.MCPServers {
					if srv.Connected {
						connected++
					}
				}
				kvItems = append(kvItems, map[string]any{"k": "MCP", "v": fmt.Sprintf("%d/%d connected", connected, len(wd.MCPServers))})
			}
			if len(kvItems) > 0 {
				children = append(children, tern.WireNode{
					ID: ctx.ID + ".meta",
					K:  tern.KindKV,
					P:  map[string]any{"items": kvItems},
				})
			}
		}
	}

	return tern.WireNode{
		ID: ctx.ID,
		K:  tern.KindCard,
		P: map[string]any{
			"role": "hermes.welcome",
			"head": head,
		},
		C: children,
	}, true
}

// hermesToolMapper maps Hermes tools (terminal, process_manage, read_file,
// write_file, patch, search_files, todo_list, delegate_task, clarify,
// memory, skills_list, skill_view, skill_manage, session_search,
// cronjob_manage, web_search, web_extract, browser_exec, execute_code,
// vision_analyze, image_generate, text_to_speech, and stock aliases)
// to native TSP kinds with upstream Hermes titles and targets.
func hermesToolMapper(id string, tool fe.ToolCard) (ternfe.ToolPresentation, bool) {
	name := strings.ToLower(strings.TrimSpace(tool.Name))
	argStr := func(keys ...string) string {
		if tool.Arguments == nil {
			return ""
		}
		for _, k := range keys {
			if v, ok := tool.Arguments[k]; ok && v != nil {
				s := strings.TrimSpace(fmt.Sprint(v))
				if s != "" && s != "<nil>" {
					return s
				}
			}
		}
		return ""
	}

	switch name {
	case "terminal", "bash":
		cmd := oneLineHermes(argStr("command", "cmd"))
		if cmd == "" {
			cmd = oneLineHermes(strings.TrimPrefix(strings.TrimSpace(tool.Header), "$ "))
		}
		running := tool.Status == fe.ToolRunning || tool.Status == fe.ToolPending
		workdir := argStr("workdir", "cwd")
		props := map[string]any{
			"lang": "bash",
			"presentation": map[string]any{
				"kind":    "command",
				"command": cmd,
				"running": running,
				"output":  tool.Output,
			},
			"preview":    map[string]any{"lines": 6},
			"liveOrigin": running,
		}
		if workdir != "" && workdir != "." {
			props["cwd"] = workdir
		}
		var meta []any
		if workdir != "" && workdir != "." {
			meta = append(meta, workdir)
		}
		if tool.Elapsed > 0 {
			meta = append(meta, fmtHermesDuration(tool.Elapsed))
		}
		badges := hermesToolStatusBadges(tool.Status)
		if tool.Arguments != nil {
			if bg, ok := tool.Arguments["background"].(bool); ok && bg {
				badges = append([]any{map[string]any{"text": "bg", "tone": "info"}}, badges...)
			}
		}
		var body []tern.WireNode
		if strings.TrimSpace(tool.Output) != "" {
			body = append(body, tern.WireNode{
				ID: id + ".out",
				K:  tern.KindCode,
				P: map[string]any{
					"text": tool.Output,
					"lang": "text",
				},
			})
		}
		return ternfe.ToolPresentation{
			Kind:       tern.KindShell,
			Role:       "hermes.tool.terminal",
			Title:      "Terminal",
			Target:     cmd,
			TargetKind: "command",
			Badges:     badges,
			Meta:       meta,
			Props:      props,
			Body:       body,
		}, true

	case "patch", "edit", "write_file", "write":
		return mapHermesDiffTool(id, name, tool, argStr), true

	case "todo_list", "todo":
		return mapHermesTodoTool(id, tool), true

	case "delegate_task", "task":
		return mapHermesDelegateTool(id, tool, argStr), true

	case "read_file", "read":
		p := argStr("path", "file_path", "file")
		var meta []any
		if off := argStr("offset"); off != "" && off != "0" && off != "1" {
			meta = append(meta, "L"+off)
		}
		if lim := argStr("limit"); lim != "" && lim != "0" {
			meta = append(meta, lim+" lines")
		}
		var body []tern.WireNode
		if strings.TrimSpace(tool.Output) != "" {
			body = append(body, tern.WireNode{
				ID: id + ".out",
				K:  tern.KindCode,
				P: map[string]any{
					"text": tool.Output,
					"lang": hermesLangFromPath(p),
				},
			})
		}
		return ternfe.ToolPresentation{
			Kind:       tern.KindTool,
			Role:       "hermes.tool.read_file",
			Title:      "Read File",
			Target:     p,
			TargetKind: "path",
			Meta:       meta,
			Body:       body,
		}, true

	case "search_files", "grep", "find":
		pat := argStr("pattern", "query")
		dir := argStr("path", "dir")
		var meta []any
		if dir != "" && dir != "." {
			meta = append(meta, dir)
		}
		var body []tern.WireNode
		if strings.TrimSpace(tool.Output) != "" {
			body = append(body, tern.WireNode{
				ID: id + ".out",
				K:  tern.KindCode,
				P: map[string]any{
					"text": tool.Output,
					"lang": "text",
				},
			})
		}
		return ternfe.ToolPresentation{
			Kind:       tern.KindTool,
			Role:       "hermes.tool.search_files",
			Title:      "Search Files",
			Target:     pat,
			TargetKind: "pattern",
			Meta:       meta,
			Body:       body,
		}, true

	case "process_manage":
		action := argStr("action")
		pid := argStr("session_id", "pid", "id")
		target := strings.TrimSpace(action + " " + pid)
		var body []tern.WireNode
		if strings.TrimSpace(tool.Output) != "" {
			body = append(body, tern.WireNode{
				ID: id + ".out",
				K:  tern.KindCode,
				P:  map[string]any{"text": tool.Output, "lang": "text"},
			})
		}
		return ternfe.ToolPresentation{
			Kind:       tern.KindTool,
			Role:       "hermes.tool.process_manage",
			Title:      "Process Manage",
			Target:     target,
			TargetKind: "text",
			Body:       body,
		}, true

	case "clarify":
		q := oneLineHermes(argStr("question", "prompt", "title"))
		if q == "" && tool.Arguments != nil {
			if rawQs, ok := tool.Arguments["questions"].([]any); ok && len(rawQs) > 0 {
				if first, ok := rawQs[0].(map[string]any); ok {
					if qt, ok := first["question"].(string); ok {
						q = oneLineHermes(qt)
					}
				}
			}
		}
		var body []tern.WireNode
		if strings.TrimSpace(tool.Output) != "" {
			body = append(body, tern.WireNode{
				ID: id + ".out",
				K:  tern.KindText,
				P:  map[string]any{"text": tool.Output},
			})
		}
		return ternfe.ToolPresentation{
			Kind:       tern.KindTool,
			Role:       "hermes.tool.clarify",
			Title:      "Clarify",
			Target:     q,
			TargetKind: "text",
			Body:       body,
		}, true

	case "memory":
		action := argStr("action")
		target := argStr("target")
		summary := strings.TrimSpace(action + " " + target)
		var body []tern.WireNode
		if strings.TrimSpace(tool.Output) != "" {
			body = append(body, tern.WireNode{
				ID: id + ".out",
				K:  tern.KindText,
				P:  map[string]any{"text": tool.Output},
			})
		}
		return ternfe.ToolPresentation{
			Kind:       tern.KindTool,
			Role:       "hermes.tool.memory",
			Title:      "Memory",
			Target:     summary,
			TargetKind: "text",
			Body:       body,
		}, true

	case "skills_list", "skill_view", "skill_manage":
		target := argStr("name", "skill", "category", "action")
		var body []tern.WireNode
		if strings.TrimSpace(tool.Output) != "" {
			body = append(body, tern.WireNode{
				ID: id + ".out",
				K:  tern.KindText,
				P:  map[string]any{"text": tool.Output},
			})
		}
		return ternfe.ToolPresentation{
			Kind:       tern.KindTool,
			Role:       "hermes.tool." + name,
			Title:      hermesToolDisplayName(name),
			Target:     target,
			TargetKind: "text",
			Body:       body,
		}, true

	case "session_search":
		q := argStr("query")
		var body []tern.WireNode
		if strings.TrimSpace(tool.Output) != "" {
			body = append(body, tern.WireNode{
				ID: id + ".out",
				K:  tern.KindText,
				P:  map[string]any{"text": tool.Output},
			})
		}
		return ternfe.ToolPresentation{
			Kind:       tern.KindTool,
			Role:       "hermes.tool.session_search",
			Title:      "Session Search",
			Target:     q,
			TargetKind: "query",
			Body:       body,
		}, true

	case "web_search", "web_extract":
		target := argStr("query", "url")
		tk := "query"
		if name == "web_extract" {
			tk = "text"
		}
		var body []tern.WireNode
		if strings.TrimSpace(tool.Output) != "" {
			body = append(body, tern.WireNode{
				ID: id + ".out",
				K:  tern.KindText,
				P:  map[string]any{"text": tool.Output},
			})
		}
		return ternfe.ToolPresentation{
			Kind:       tern.KindTool,
			Role:       "hermes.tool." + name,
			Title:      hermesToolDisplayName(name),
			Target:     target,
			TargetKind: tk,
			Body:       body,
		}, true

	case "browser_exec", "execute_code", "cronjob_manage", "vision_analyze", "image_generate", "text_to_speech":
		target := hermesToolArgPreview(tool)
		var body []tern.WireNode
		if strings.TrimSpace(tool.Output) != "" {
			body = append(body, tern.WireNode{
				ID: id + ".out",
				K:  tern.KindCode,
				P:  map[string]any{"text": tool.Output, "lang": "text"},
			})
		}
		return ternfe.ToolPresentation{
			Kind:       tern.KindTool,
			Role:       "hermes.tool." + name,
			Title:      hermesToolDisplayName(name),
			Target:     target,
			TargetKind: "text",
			Body:       body,
		}, true
	}

	return ternfe.ToolPresentation{}, false
}

func mapHermesDiffTool(id, name string, tool fe.ToolCard, argStr func(...string) string) ternfe.ToolPresentation {
	title := hermesToolDisplayName(name)
	diffPath, diffText := extractToolUnifiedDiff(tool)
	if diffPath == "" {
		diffPath = argStr("path", "file_path", "file")
	}
	var body []tern.WireNode
	var meta []any
	if diffText != "" {
		added, removed := countHermesDiffLines(diffText)
		if added > 0 || removed > 0 {
			meta = append(meta, fmt.Sprintf("+%d −%d", added, removed))
		}
		body = append(body, tern.WireNode{
			ID: id + ".diff",
			K:  tern.KindDiff,
			P: map[string]any{
				"path": diffPath,
				"text": diffText,
			},
		})
	} else if strings.TrimSpace(tool.Output) != "" {
		body = append(body, tern.WireNode{
			ID: id + ".out",
			K:  tern.KindCode,
			P: map[string]any{
				"text": tool.Output,
				"lang": hermesLangFromPath(diffPath),
			},
		})
	}
	return ternfe.ToolPresentation{
		Kind:       tern.KindTool,
		Role:       "hermes.tool." + name,
		Title:      title,
		Target:     diffPath,
		TargetKind: "path",
		Meta:       meta,
		Body:       body,
	}
}

func mapHermesTodoTool(_ string, tool fe.ToolCard) ternfe.ToolPresentation {
	var tasks []any
	if tool.Arguments != nil {
		if rawTodos, ok := tool.Arguments["todos"].([]any); ok {
			for _, item := range rawTodos {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				content := strings.TrimSpace(fmt.Sprint(m["content"]))
				if content == "" || content == "<nil>" {
					continue
				}
				status := strings.ToLower(strings.TrimSpace(fmt.Sprint(m["status"])))
				tasks = append(tasks, map[string]any{
					"text":   content,
					"status": hermesTodoStatus(status),
				})
			}
		}
	}
	if len(tasks) == 0 {
		var body []tern.WireNode
		if strings.TrimSpace(tool.Output) != "" {
			body = append(body, tern.WireNode{
				ID: "todo.out",
				K:  tern.KindText,
				P:  map[string]any{"text": tool.Output},
			})
		}
		return ternfe.ToolPresentation{
			Kind:       tern.KindTool,
			Role:       "hermes.tool.todo_list",
			Title:      "Todo List",
			Target:     "read",
			TargetKind: "text",
			Body:       body,
		}
	}
	return ternfe.ToolPresentation{
		Kind: tern.KindChecklist,
		Role: "hermes.tool.todo_list",
		Props: map[string]any{
			"mode": "list",
			"phases": []any{
				map[string]any{
					"name":  "Tasks",
					"tasks": tasks,
				},
			},
		},
	}
}

func hermesTodoStatus(status string) string {
	switch status {
	case "completed", "done":
		return "done"
	case "in_progress", "active", "running":
		return "active"
	case "cancelled", "canceled":
		return "skipped"
	default:
		return "pending"
	}
}

func mapHermesDelegateTool(_ string, tool fe.ToolCard, argStr func(...string) string) ternfe.ToolPresentation {
	agentName := argStr("identity", "category", "task_id", "lane_id")
	if agentName == "" {
		agentName = "subagent"
	}
	task := oneLineHermes(argStr("goal", "message"))
	if task == "" && tool.Arguments != nil {
		if rawTasks, ok := tool.Arguments["tasks"].([]any); ok && len(rawTasks) > 0 {
			task = fmt.Sprintf("%d delegated tasks", len(rawTasks))
			if first, ok := rawTasks[0].(map[string]any); ok {
				if g, ok := first["goal"].(string); ok && strings.TrimSpace(g) != "" {
					task = oneLineHermes(g)
					if len(rawTasks) > 1 {
						task += fmt.Sprintf(" (+%d more)", len(rawTasks)-1)
					}
				}
			}
		}
	}
	if task == "" {
		task = argStr("action")
	}
	status := "running"
	switch tool.Status {
	case fe.ToolDone:
		status = "done"
	case fe.ToolError:
		status = "error"
	case fe.ToolCancelled:
		status = "stopped"
	}
	props := map[string]any{
		"name":   agentName,
		"task":   task,
		"status": status,
	}
	if tool.Elapsed > 0 {
		props["took"] = tool.Elapsed.Milliseconds()
	}
	return ternfe.ToolPresentation{
		Kind:  tern.KindAgent,
		Role:  "hermes.tool.delegate_task",
		Props: props,
	}
}

// hermesToolGrouper folds consecutive read-only inspection calls
// (read_file, search_files, skills_list, skill_view, session_search,
// web_search, web_extract, and stock read/grep/find/ls) into a single
// collapsible ToolTrail summary node, mirroring upstream thinking.tsx:ToolTrail.
func hermesToolGrouper() *ternfe.ToolGrouper {
	return &ternfe.ToolGrouper{
		Match: func(tool fe.ToolCard) (string, bool) {
			switch strings.ToLower(strings.TrimSpace(tool.Name)) {
			case "read_file", "read", "search_files", "grep", "find", "ls",
				"skills_list", "skill_view", "session_search", "web_search", "web_extract":
				return "hermes_trail", true
			}
			return "", false
		},
		MinRun: 2,
		Build: func(leaderID, _ string, entries []ternfe.ToolGroupEntry) (tern.WireNode, bool) {
			active := false
			hasErr := false
			totalTokens := 0
			body := make([]tern.WireNode, 0, len(entries))
			for i, e := range entries {
				if e.Tool.Status == fe.ToolRunning || e.Tool.Status == fe.ToolPending {
					active = true
				}
				if e.Tool.Status == fe.ToolError {
					hasErr = true
				}
				totalTokens += estimateToolCardTokens(e.Tool)
				label := hermesToolDisplayName(e.Tool.Name)
				arg := hermesToolArgPreview(e.Tool)
				spans := []any{map[string]any{"t": label, "s": "accent"}}
				if arg != "" {
					spans = append(spans, map[string]any{"t": " " + arg, "s": "mono"})
				}
				if e.Tool.Elapsed > 0 {
					spans = append(spans, map[string]any{"t": fmt.Sprintf(" (%.1fs)", e.Tool.Elapsed.Seconds()), "s": "dim"})
				}
				body = append(body, tern.WireNode{
					ID: fmt.Sprintf("%s.m%d", leaderID, i),
					K:  tern.KindText,
					P:  map[string]any{"spans": spans},
				})
			}
			status := string(fe.ToolDone)
			badge := map[string]any{"text": "done", "tone": "success"}
			if active {
				status = string(fe.ToolRunning)
				badge = map[string]any{"text": "running", "tone": "info"}
			} else if hasErr {
				status = string(fe.ToolError)
				badge = map[string]any{"text": "error", "tone": "error"}
			}
			target := fmt.Sprintf("%d calls", len(entries))
			if totalTokens > 0 {
				target += fmt.Sprintf(" · ~%s tokens", fmtCompactCount(totalTokens))
			}
			return tern.WireNode{
				ID: leaderID,
				K:  tern.KindTool,
				P: map[string]any{
					"role":        "hermes.group.trail",
					"name":        "read_file",
					"title":       "Tool calls",
					"target":      target,
					"targetKind":  "text",
					"status":      status,
					"badges":      []any{badge},
					"collapsible": true,
					"collapsed":   true,
				},
				C: body,
			}, true
		},
	}
}

// hermesSideRegionNodes builds pig-hermes's right-hand session & status sidebar
// in Tern's layer when the pane is wide enough (>= 100 cols) and footer state is present.
// Every field comes from real fe.Footer, ChromeState, or WelcomeData snapshots.
func hermesSideRegionNodes(ctx ternfe.SideRegionContext, uiState *hermesNativeUIState) []tern.Element {
	if !ctx.HasFooter || ctx.Cols < 100 {
		return nil
	}
	f := ctx.Footer
	var (
		wd    WelcomeData
		hasWD bool
		cs    ChromeState
		hasCS bool
	)
	if uiState != nil {
		wd, hasWD = uiState.cachedWelcome()
		cs, hasCS = uiState.cachedChrome()
	}

	var els []tern.Element

	// 1. Session & Model KV (from Footer + ChromeState + WelcomeData).
	var kvItems []ui.Pair
	model := strings.TrimSpace(f.Model)
	if strings.TrimSpace(f.Routed.Model) != "" {
		model = strings.TrimSpace(f.Routed.Model)
	}
	if model != "" && model != "unknown" {
		mDisp := shortHermesModelLabel(model)
		if hasCS && cs.Fast {
			mDisp += " fast"
		}
		kvItems = append(kvItems, ui.Pair{K: ui.T("Model"), V: ui.T(mDisp)})
	}
	effort := strings.TrimSpace(f.ThinkingLevel)
	if hasCS && strings.TrimSpace(cs.ReasoningEffort) != "" {
		effort = strings.TrimSpace(cs.ReasoningEffort)
	}
	if effort != "" {
		kvItems = append(kvItems, ui.Pair{K: ui.T("Reasoning"), V: ui.T(effort)})
	}
	if hasCS && cs.Profile != "" {
		kvItems = append(kvItems, ui.Pair{K: ui.T("Profile"), V: ui.T(cs.Profile)})
	} else if hasWD && wd.Profile != "" {
		kvItems = append(kvItems, ui.Pair{K: ui.T("Profile"), V: ui.T(wd.Profile)})
	}
	if cwd := strings.TrimSpace(f.Cwd); cwd != "" {
		kvItems = append(kvItems, ui.Pair{K: ui.T("Workspace"), V: ui.T(cwd)})
	}
	if branch := strings.TrimSpace(f.GitBranch); branch != "" {
		kvItems = append(kvItems, ui.Pair{K: ui.T("Branch"), V: ui.T(branch)})
	}
	if sid := strings.TrimSpace(ctx.SessionID); sid != "" {
		if len(sid) > 8 {
			sid = sid[:8]
		}
		kvItems = append(kvItems, ui.Pair{K: ui.T("Session"), V: ui.T(sid)})
	} else if hasWD && wd.SessionID != "" {
		kvItems = append(kvItems, ui.Pair{K: ui.T("Session"), V: ui.T(wd.SessionID)})
	}
	if hasCS {
		if cs.Yolo {
			kvItems = append(kvItems, ui.Pair{K: ui.T("Approvals"), V: ui.T("YOLO")})
		}
		if cs.FocusMode {
			kvItems = append(kvItems, ui.Pair{K: ui.T("Focus"), V: ui.T("on")})
		}
		if cs.Worktree != "" {
			kvItems = append(kvItems, ui.Pair{K: ui.T("Worktree"), V: ui.T(cs.Worktree)})
		}
		if cs.Goal != "" {
			kvItems = append(kvItems, ui.Pair{K: ui.T("Goal"), V: ui.T(cs.Goal)})
		}
		if cs.Compressions > 0 {
			kvItems = append(kvItems, ui.Pair{K: ui.T("Compactions"), V: ui.T(strconv.Itoa(cs.Compressions))})
		}
		if cs.BgTasks > 0 {
			kvItems = append(kvItems, ui.Pair{K: ui.T("Bg tasks"), V: ui.T(strconv.Itoa(cs.BgTasks))})
		}
		if cs.BatteryEnabled && cs.BatteryPct >= 0 {
			label := fmt.Sprintf("%d%%", cs.BatteryPct)
			if cs.BatteryCharging {
				label += " charging"
			}
			kvItems = append(kvItems, ui.Pair{K: ui.T("Battery"), V: ui.T(label)})
		}
	}
	if len(kvItems) > 0 {
		els = append(els, ui.KV{
			Common: ui.Common{Key: "session", Role: "hermes.sidebar.session"},
			Items:  kvItems,
		})
	}

	// 2. Context usage meter (from Footer.ContextUsage).
	if !f.ContextUsage.Unknown && f.ContextUsage.ContextWindow > 0 {
		pct := f.ContextUsage.Percent
		if pct < 0 {
			pct = 0
		}
		if pct > 100 {
			pct = 100
		}
		frac := pct / 100.0
		tone := ui.ToneSuccess
		switch {
		case pct >= 90:
			tone = ui.ToneError
		case pct >= 70:
			tone = ui.ToneWarning
		}
		els = append(els, ui.Col{
			Common: ui.Common{Key: "context", Role: "hermes.sidebar.context"},
			Children: []tern.Element{
				ui.Text{
					Common: ui.Common{Key: "label"},
					Spans: []ui.Span{
						{T: "Context ", S: "muted"},
						{T: fmt.Sprintf("%s/%s (%.0f%%)", fmtCompactCount(f.ContextUsage.Tokens), fmtCompactCount(f.ContextUsage.ContextWindow), pct), S: "mono"},
					},
				},
				ui.Meter{
					Common: ui.Common{Key: "bar", Tone: tone},
					Value:  &frac,
				},
			},
		})
	}

	// 3. Session panel inventory (Tools / Skills / MCP from WelcomeData).
	if hasWD && (wd.ToolsCount > 0 || wd.SkillsCount > 0 || len(wd.MCPServers) > 0) {
		var invItems []ui.Pair
		if wd.ToolsCount > 0 {
			names := make([]string, 0, len(wd.Toolsets))
			for _, ts := range wd.Toolsets {
				names = append(names, stripToolsetSuffix(ts.Name))
			}
			sort.Strings(names)
			val := fmt.Sprintf("%d", wd.ToolsCount)
			if len(names) > 0 {
				val += " (" + strings.Join(names, ", ") + ")"
			}
			invItems = append(invItems, ui.Pair{K: ui.T("Tools"), V: ui.T(val)})
		}
		if wd.SkillsCount > 0 {
			invItems = append(invItems, ui.Pair{K: ui.T("Skills"), V: ui.T(strconv.Itoa(wd.SkillsCount))})
		}
		if len(wd.MCPServers) > 0 {
			connected := 0
			for _, srv := range wd.MCPServers {
				if srv.Connected {
					connected++
				}
			}
			invItems = append(invItems, ui.Pair{K: ui.T("MCP"), V: ui.T(fmt.Sprintf("%d/%d connected", connected, len(wd.MCPServers)))})
		}
		if len(invItems) > 0 {
			els = append(els, ui.KV{
				Common: ui.Common{Key: "inventory", Role: "hermes.sidebar.inventory"},
				Items:  invItems,
			})
		}
	}

	return els
}

// hermesWorkingRenderer draws Hermes's working row with spinner, elapsed timer,
// and interruptible Stop button wired to Env.Interrupt.
func hermesWorkingRenderer(ctx ternfe.WorkingContext) (tern.Element, bool) {
	msg := strings.TrimSpace(stripANSI(ctx.Working.Message))
	if msg == "" {
		msg = "Working"
	}
	tone := ui.Tone("")
	if ctx.Working.Kind == fe.WorkingRetry {
		tone = ui.ToneWarning
	}
	children := []tern.Element{
		ui.Spinner{
			Common: ui.Common{Key: "spin", Role: "hermes.working.spinner", Tone: tone},
			Style:  ui.SpinnerBraille,
			Label:  ui.T(msg),
		},
	}
	if !ctx.StartedAt.IsZero() {
		children = append(children, ui.Elapsed{
			Common: ui.Common{Key: "elapsed", Role: "hermes.working.elapsed"},
			Format: ui.ElapsedShort,
		})
	}
	if ctx.Interrupt != nil {
		interrupt := ctx.Interrupt
		children = append(children, ui.Button{
			Common: ui.Common{
				Key:     "stop",
				Role:    "hermes.working.stop",
				Tone:    ui.ToneError,
				OnClick: func(*tern.Action) { interrupt() },
			},
			Text: "Stop",
			Keys: []string{"escape"},
		})
	}
	return ui.Row{
		Common:   ui.Common{Key: ctx.ID, Role: "hermes.working"},
		Children: children,
	}, true
}

// hermesTurnReceipt renders a concise post-turn receipt in the dock once idle
// (model, reasoning effort, duration, context left).
func hermesTurnReceipt(ctx ternfe.TurnReceiptContext, uiState *hermesNativeUIState) (tern.Element, bool) {
	var spans []ui.Span
	addSep := func() {
		if len(spans) > 0 {
			spans = append(spans, ui.Span{T: " · ", S: "dim"})
		}
	}
	if ctx.HasFooter {
		model := strings.TrimSpace(ctx.Footer.Model)
		if strings.TrimSpace(ctx.Footer.Routed.Model) != "" {
			model = strings.TrimSpace(ctx.Footer.Routed.Model)
		}
		if model != "" && model != "unknown" {
			spans = append(spans, ui.Span{T: shortHermesModelLabel(model), S: "accent"})
		}
		effort := strings.TrimSpace(ctx.Footer.ThinkingLevel)
		if uiState != nil {
			if cs, ok := uiState.cachedChrome(); ok && strings.TrimSpace(cs.ReasoningEffort) != "" {
				effort = strings.TrimSpace(cs.ReasoningEffort)
			}
		}
		if effort != "" && !strings.EqualFold(effort, "off") {
			addSep()
			spans = append(spans, ui.Span{T: effort, S: "muted"})
		}
	}
	if ctx.Duration > 0 {
		addSep()
		spans = append(spans, ui.Span{T: fmtHermesDuration(ctx.Duration), S: "muted"})
	}
	if ctx.HasFooter && !ctx.Footer.ContextUsage.Unknown && ctx.Footer.ContextUsage.ContextWindow > 0 {
		leftPct := math.Max(0, 100-ctx.Footer.ContextUsage.Percent)
		addSep()
		spans = append(spans, ui.Span{T: fmt.Sprintf("%.0f%% context left", leftPct), S: "muted"})
	}
	if len(spans) == 0 {
		return nil, false
	}
	return ui.Text{
		Common: ui.Common{Key: "receipt", Role: "hermes.receipt"},
		Spans:  spans,
	}, true
}

// hermesFormCardBuild draws Hermes's inline approval or single-choice clarify
// FormCards with numbered choices (1..N) and Esc cancel. Multi-field or free-text
// forms fall back to pig-tern's built-in form card.
func hermesFormCardBuild(ctx ternfe.FormCardContext) (tern.WireNode, bool) {
	choiceField, desc, ok := findHermesSingleChoiceField(ctx.Card)
	if !ok {
		return tern.WireNode{}, false
	}
	title := strings.TrimSpace(ctx.Card.Title)
	if title == "" {
		title = "Input Required"
	}
	children := make([]tern.WireNode, 0, len(choiceField.Options)+2)
	if desc != "" {
		children = append(children, tern.WireNode{
			ID: ctx.ID + ".desc",
			K:  tern.KindText,
			P:  map[string]any{"spans": []any{map[string]any{"t": desc, "s": "muted"}}},
		})
	}
	for i, opt := range choiceField.Options {
		num := i + 1
		label := opt.Label
		if label == "" {
			label = opt.Value
		}
		if !strings.HasPrefix(label, fmt.Sprintf("%d.", num)) {
			label = fmt.Sprintf("%d. %s", num, label)
		}
		tone := ""
		lower := strings.ToLower(label)
		switch {
		case strings.Contains(lower, "deny") || strings.Contains(lower, "cancel") || strings.HasPrefix(lower, "no"):
			tone = string(ui.ToneError)
		case num == 1:
			tone = string(ui.ToneAccent)
		}
		p := map[string]any{
			"role":    "hermes.form.choice",
			"text":    label,
			"actions": map[string]any{"click": fmt.Sprintf("hermes.pick.%d", i)},
		}
		if num <= 9 {
			p["keys"] = []any{strconv.Itoa(num)}
		}
		if tone != "" {
			p["tone"] = tone
		}
		if opt.Description != "" {
			p["title"] = opt.Description
		}
		children = append(children, tern.WireNode{
			ID: fmt.Sprintf("%s.choice.%d", ctx.ID, i),
			K:  tern.KindButton,
			P:  p,
		})
	}
	children = append(children, tern.WireNode{
		ID: ctx.ID + ".cancel",
		K:  tern.KindButton,
		P: map[string]any{
			"role":    "hermes.form.cancel",
			"text":    "Esc · Cancel",
			"variant": string(ui.ButtonQuiet),
			"actions": map[string]any{"click": "form.cancel"},
			"keys":    []any{"escape"},
		},
	})
	return tern.WireNode{
		ID: ctx.ID,
		K:  tern.KindCard,
		P: map[string]any{
			"role": "hermes.form",
			"head": hermesBrandMark + " " + title,
			"tone": string(ui.ToneWarning),
		},
		C: children,
	}, true
}

func hermesFormCardAction(ctx ternfe.FormCardContext, ev *tern.Action) {
	if ev == nil || !strings.HasPrefix(ev.Act, "hermes.pick.") {
		return
	}
	idx, err := strconv.Atoi(strings.TrimPrefix(ev.Act, "hermes.pick."))
	if err != nil || idx < 0 {
		return
	}
	choiceField, _, ok := findHermesSingleChoiceField(ctx.Card)
	if !ok || idx >= len(choiceField.Options) {
		return
	}
	values := make(map[string]any, len(ctx.Values)+1)
	for k, v := range ctx.Values {
		values[k] = v
	}
	values[choiceField.ID] = choiceField.Options[idx].Value
	ctx.Submit(true, values, ctx.Notes)
}

func findHermesSingleChoiceField(card fe.FormCard) (fe.FormField, string, bool) {
	var fields []fe.FormField
	var desc string
	for _, sec := range card.Sections {
		if desc == "" && strings.TrimSpace(sec.Description) != "" {
			desc = strings.TrimSpace(sec.Description)
		}
		fields = append(fields, sec.Fields...)
	}
	if len(fields) != 1 {
		return fe.FormField{}, "", false
	}
	f := fields[0]
	if (f.Kind != "select" && f.Kind != "radio") || len(f.Options) == 0 {
		return fe.FormField{}, "", false
	}
	if desc == "" {
		desc = strings.TrimSpace(f.Description)
	}
	return f, desc, true
}

// hermesToastMapper renders compaction notices as a horizontal rule divider
// and suppresses PiG's stock boot "hid N tools" toast (matching render.go).
func hermesToastMapper(id string, toast fe.Toast) (tern.WireNode, bool) {
	if isSuppressedBootToast(toast) {
		return tern.WireNode{
			ID: id,
			K:  tern.KindSpacer,
			P:  map[string]any{"hidden": true},
		}, true
	}
	text := strings.TrimSpace(tui.StripTerminalSequences(toast.Text))
	if text == "" && len(toast.Lines) > 0 {
		text = strings.TrimSpace(tui.StripTerminalSequences(strings.Join(toast.Lines, " ")))
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "compact") || strings.Contains(lower, "compress") {
		return tern.WireNode{
			ID: id,
			K:  tern.KindRule,
			P: map[string]any{
				"role":  "hermes.compaction",
				"label": text,
			},
		}, true
	}
	return tern.WireNode{}, false
}

// hermesAssistantTurnFooter appends a per-turn footer (model · reasoning · duration)
// to settled assistant turns in RegionMain.
func hermesAssistantTurnFooter(ctx ternfe.AssistantTurnContext, uiState *hermesNativeUIState) (tern.WireNode, bool) {
	if ctx.Turn.Streaming {
		return tern.WireNode{}, false
	}
	var spans []any
	addSep := func() {
		if len(spans) > 0 {
			spans = append(spans, map[string]any{"t": " · ", "s": "dim"})
		}
	}
	if ctx.HasFooter {
		model := strings.TrimSpace(ctx.Footer.Model)
		if strings.TrimSpace(ctx.Footer.Routed.Model) != "" {
			model = strings.TrimSpace(ctx.Footer.Routed.Model)
		}
		if model != "" && model != "unknown" {
			spans = append(spans, map[string]any{"t": shortHermesModelLabel(model), "s": "accent"})
		}
		effort := strings.TrimSpace(ctx.Footer.ThinkingLevel)
		if uiState != nil {
			if cs, ok := uiState.cachedChrome(); ok && strings.TrimSpace(cs.ReasoningEffort) != "" {
				effort = strings.TrimSpace(cs.ReasoningEffort)
			}
		}
		if effort != "" && !strings.EqualFold(effort, "off") {
			addSep()
			spans = append(spans, map[string]any{"t": effort, "s": "muted"})
		}
	}
	if ctx.Turn.TurnUsage != nil && ctx.Turn.TurnUsage.Duration > 0 {
		addSep()
		spans = append(spans, map[string]any{"t": fmtHermesDuration(ctx.Turn.TurnUsage.Duration), "s": "muted"})
	}
	if len(spans) == 0 {
		return tern.WireNode{}, false
	}
	return tern.WireNode{
		ID: ctx.ID + ".footer",
		K:  tern.KindText,
		P: map[string]any{
			"role":  "hermes.turn.footer",
			"spans": spans,
		},
	}, true
}

// hermesFooterFilter strips machine-readable __HERMES_* payloads from
// Footer.ExtensionStatuses before pig-tern renders the bottom status strip.
func hermesFooterFilter(f fe.Footer) fe.Footer {
	if len(f.ExtensionStatuses) == 0 {
		return f
	}
	cleaned := make([]string, 0, len(f.ExtensionStatuses))
	for _, raw := range f.ExtensionStatuses {
		plain := strings.TrimSpace(tui.StripTerminalSequences(raw))
		if isHermesMachineStatus(plain) {
			continue
		}
		if plain != "" {
			cleaned = append(cleaned, raw)
		}
	}
	f.ExtensionStatuses = cleaned
	return f
}

func isHermesMachineStatus(plain string) bool {
	return strings.Contains(plain, hermesChromeStatePrefix) ||
		strings.Contains(plain, hermesWelcomeDataPrefix) ||
		strings.Contains(plain, hermesDockTodoPrefix) ||
		strings.Contains(plain, hermesDockQueuePrefix)
}
func decodeHermesPayload(raw string) []byte {
	if strings.HasPrefix(raw, "b64:") {
		if dec, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(raw, "b64:")); err == nil {
			return dec
		}
		return nil
	}
	return []byte(raw)
}

func hermesToolStatusBadges(status fe.ToolStatus) []any {
	switch status {
	case fe.ToolPending:
		return []any{map[string]any{"text": "pending", "tone": "muted"}}
	case fe.ToolRunning:
		return []any{map[string]any{"text": "running", "tone": "info"}}
	case fe.ToolDone:
		return []any{map[string]any{"text": "done", "tone": "success"}}
	case fe.ToolError:
		return []any{map[string]any{"text": "error", "tone": "error"}}
	case fe.ToolCancelled:
		return []any{map[string]any{"text": "cancelled", "tone": "warning"}}
	default:
		return nil
	}
}

func countHermesDiffLines(diffText string) (added, removed int) {
	inHunk := false
	for _, line := range strings.Split(diffText, "\n") {
		if strings.HasPrefix(line, "@@") {
			inHunk = true
			continue
		}
		if !inHunk {
			continue
		}
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			added++
		} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
			removed++
		}
	}
	return added, removed
}

func oneLineHermes(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.Join(strings.Fields(s), " ")
}

func hermesLangFromPath(p string) string {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(p), "."))
	switch ext {
	case "go":
		return "go"
	case "ts", "tsx":
		return "typescript"
	case "js", "jsx", "mjs", "cjs":
		return "javascript"
	case "py":
		return "python"
	case "rs":
		return "rust"
	case "sh", "bash", "zsh":
		return "bash"
	case "json":
		return "json"
	case "yaml", "yml":
		return "yaml"
	case "md", "markdown":
		return "markdown"
	case "sql":
		return "sql"
	case "toml":
		return "toml"
	default:
		return "text"
	}
}
