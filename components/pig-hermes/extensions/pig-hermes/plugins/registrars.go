package plugins

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// RegisteredSkill is a skill registered dynamically by a Python plugin via ctx.register_skill.
type RegisteredSkill struct {
	PluginKey   string
	Name        string
	Path        string
	Description string
}

type pluginRPCEntry struct {
	pluginKey string
	worker    *Worker
}

type pluginSessionEnvEntry struct {
	pluginKey string
	worker    *Worker
	refID     string
	names     []string
}

type pluginIdleTaskEntry struct {
	pluginKey     string
	worker        *Worker
	name          string
	intervalHours float64
	minIdleHours  float64
	lastRun       time.Time
}

var (
	regMu             sync.RWMutex
	registeredSkills  = make(map[string][]RegisteredSkill) // pluginKey -> skills
	registeredRPCs    = make(map[string]pluginRPCEntry)    // rpcName -> entry
	registeredEnvList []pluginSessionEnvEntry
	registeredIdle    []*pluginIdleTaskEntry
	lastActivityTime  = time.Now()
)

func registerPluginSkills(pluginKey string, skills []RegisteredSkill) {
	if len(skills) == 0 {
		return
	}
	regMu.Lock()
	registeredSkills[pluginKey] = append([]RegisteredSkill(nil), skills...)
	regMu.Unlock()
}

// RegisteredPluginSkills returns all skills registered by loaded Python plugins.
func RegisteredPluginSkills() []RegisteredSkill {
	regMu.RLock()
	defer regMu.RUnlock()
	var out []RegisteredSkill
	for _, list := range registeredSkills {
		out = append(out, list...)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].PluginKey < out[j].PluginKey
	})
	return out
}

func registerPluginRPC(name, pluginKey string, w *Worker) {
	if name == "" || w == nil {
		return
	}
	regMu.Lock()
	registeredRPCs[name] = pluginRPCEntry{pluginKey: pluginKey, worker: w}
	regMu.Unlock()
}

// ListPluginRPCs returns sorted names of all plugin-registered RPC methods.
func ListPluginRPCs() []string {
	regMu.RLock()
	defer regMu.RUnlock()
	out := make([]string, 0, len(registeredRPCs))
	for k := range registeredRPCs {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// CallPluginRPC dispatches a registered plugin RPC method by name.
func CallPluginRPC(ctx context.Context, name string, params map[string]any) (any, error) {
	regMu.RLock()
	entry, ok := registeredRPCs[strings.TrimSpace(name)]
	regMu.RUnlock()
	if !ok || entry.worker == nil {
		return nil, fmt.Errorf("unknown plugin RPC: %q", name)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(ctx, defaultCallTimeout)
	defer cancel()
	raw, err := entry.worker.Call(callCtx, "call_rpc", map[string]any{
		"name":   strings.TrimSpace(name),
		"params": params,
	})
	if err != nil {
		return nil, err
	}
	var wrapper struct {
		Result any `json:"result"`
	}
	if err := json.Unmarshal(raw, &wrapper); err != nil {
		return nil, err
	}
	return wrapper.Result, nil
}

func registerPluginSessionEnv(pluginKey string, w *Worker, refID string, names []string) {
	if w == nil || refID == "" {
		return
	}
	regMu.Lock()
	registeredEnvList = append(registeredEnvList, pluginSessionEnvEntry{
		pluginKey: pluginKey,
		worker:    w,
		refID:     refID,
		names:     append([]string(nil), names...),
	})
	regMu.Unlock()
}

// ResolvePluginSessionEnv invokes all registered plugin session-env resolvers
// and returns merged KEY=VALUE pairs (restricted to each resolver's declared names when non-empty).
func ResolvePluginSessionEnv(ctx context.Context, sessionID, cwd string) map[string]string {
	regMu.RLock()
	entries := append([]pluginSessionEnvEntry(nil), registeredEnvList...)
	regMu.RUnlock()
	if len(entries) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	out := make(map[string]string)
	for _, entry := range entries {
		if entry.worker == nil || entry.worker.closed.Load() {
			continue
		}
		allowed := make(map[string]bool, len(entry.names))
		for _, n := range entry.names {
			allowed[n] = true
		}
		callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		raw, err := entry.worker.Call(callCtx, "call_session_env", map[string]any{
			"ref_id": entry.refID,
			"context": map[string]any{
				"session_id": sessionID,
				"cwd":        cwd,
			},
		})
		cancel()
		if err != nil {
			continue
		}
		var res struct {
			Env map[string]string `json:"env"`
		}
		if json.Unmarshal(raw, &res) != nil || len(res.Env) == 0 {
			continue
		}
		for k, v := range res.Env {
			if len(allowed) > 0 && !allowed[k] {
				continue
			}
			out[k] = v
		}
	}
	return out
}

func registerPluginIdleTask(pluginKey string, w *Worker, name string, intervalHours, minIdleHours float64) {
	if w == nil || name == "" {
		return
	}
	if intervalHours <= 0 {
		intervalHours = 24.0
	}
	if minIdleHours < 0 {
		minIdleHours = 0
	}
	regMu.Lock()
	registeredIdle = append(registeredIdle, &pluginIdleTaskEntry{
		pluginKey:     pluginKey,
		worker:        w,
		name:          name,
		intervalHours: intervalHours,
		minIdleHours:  minIdleHours,
	})
	regMu.Unlock()
}

// TouchActivity records user/agent activity for plugin idle-task scheduling.
func TouchActivity() {
	regMu.Lock()
	lastActivityTime = time.Now()
	regMu.Unlock()
}

// RunDueIdleTasks runs any registered plugin idle tasks whose min_idle_hours
// and interval_hours have elapsed relative to now. Returns the names of tasks run.
func RunDueIdleTasks(ctx context.Context, now time.Time) []string {
	if now.IsZero() {
		now = time.Now()
	}
	regMu.RLock()
	idleDur := now.Sub(lastActivityTime)
	tasks := append([]*pluginIdleTaskEntry(nil), registeredIdle...)
	regMu.RUnlock()
	if len(tasks) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var ran []string
	for _, t := range tasks {
		if t.worker == nil || t.worker.closed.Load() {
			continue
		}
		minIdle := time.Duration(t.minIdleHours * float64(time.Hour))
		if idleDur < minIdle {
			continue
		}
		interval := time.Duration(t.intervalHours * float64(time.Hour))
		regMu.RLock()
		last := t.lastRun
		regMu.RUnlock()
		if !last.IsZero() && now.Sub(last) < interval {
			continue
		}
		callCtx, cancel := context.WithTimeout(ctx, defaultCallTimeout)
		_, err := t.worker.Call(callCtx, "call_idle_task", map[string]any{"name": t.name})
		cancel()
		if err == nil {
			regMu.Lock()
			t.lastRun = now
			regMu.Unlock()
			ran = append(ran, t.name)
		}
	}
	return ran
}

// ResetPluginRegistriesForTest clears global plugin registrar tables (tests only).
func ResetPluginRegistriesForTest() {
	regMu.Lock()
	registeredSkills = make(map[string][]RegisteredSkill)
	registeredRPCs = make(map[string]pluginRPCEntry)
	registeredEnvList = nil
	registeredIdle = nil
	lastActivityTime = time.Now()
	regMu.Unlock()
}
