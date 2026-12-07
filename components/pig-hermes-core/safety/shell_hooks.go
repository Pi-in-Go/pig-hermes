package safety

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Shell hook constants matching upstream agent/shell_hooks.py.
const (
	ShellHookDefaultTimeoutSec = 60
	ShellHookMaxTimeoutSec     = 300
	ShellHookAllowlistFilename = "shell-hooks-allowlist.json"
	ShellHookBlockExitCode     = 2
	ShellHookDefaultBlockMsg   = "Blocked by shell hook."
	ShellHookStderrLimit       = 400
)

// ShellUnsupportedHooks are Python-plugin-only events that shell hooks loudly refuse.
var ShellUnsupportedHooks = map[string]bool{
	"transform_api_error_classification": true,
}

// ShellBlockingEvents are events where exit-2 blocking and fail_closed apply.
var ShellBlockingEvents = map[string]bool{
	"pre_tool_call": true,
}

// ShellToolEvents are events where regex `matcher` is honored.
var ShellToolEvents = map[string]bool{
	"pre_tool_call":  true,
	"post_tool_call": true,
}

// ShellScriptExtensions are script file suffixes checked by ScriptMtimeISO / ScriptIsExecutable.
var ShellScriptExtensions = map[string]bool{
	".sh": true, ".bash": true, ".zsh": true, ".dash": true, ".ksh": true,
	".py": true, ".rb": true, ".pl": true, ".js": true, ".mjs": true,
	".ts": true, ".ps1": true, ".bat": true,
}

// ValidShellHooks is the set of 50 valid hook events in upstream hermes_cli/plugins.py:VALID_HOOKS.
var ValidShellHooks = map[string]bool{
	"pre_tool_call": true, "post_tool_call": true, "on_tool_error": true,
	"pre_llm_call": true, "post_llm_call": true, "on_llm_error": true,
	"pre_turn": true, "post_turn": true, "on_turn_start": true, "on_turn_end": true,
	"pre_verify": true, "post_verify": true,
	"on_session_start": true, "on_session_end": true, "on_session_reset": true,
	"on_session_resume": true, "on_session_compact": true, "pre_compact": true, "post_compact": true,
	"pre_approval_request": true, "post_approval_response": true,
	"on_message_received": true, "on_message_sent": true,
	"pre_response": true, "post_response": true,
	"on_agent_start": true, "on_agent_stop": true, "on_subagent_start": true, "on_subagent_stop": true,
	"on_memory_save": true, "on_memory_delete": true, "on_skill_load": true, "on_skill_create": true,
	"on_file_read": true, "on_file_write": true, "on_file_patch": true,
	"on_terminal_exec": true, "on_cron_trigger": true, "on_checkpoint": true,
	"on_model_switch": true, "on_profile_switch": true, "on_config_reload": true,
	"on_mcp_connect": true, "on_mcp_disconnect": true, "on_error": true,
	"on_interrupt": true, "on_shutdown": true, "on_startup": true,
	"on_human_input_request": true, "transform_api_error_classification": true,
}

// ShellHookSpec is the parsed, validated representation of one `hooks:` entry.
type ShellHookSpec struct {
	Event           string
	Command         string
	Matcher         string
	CompiledMatcher *regexp.Regexp
	TimeoutSec      int
	FailClosed      bool
}

// MatchesTool reports whether the hook should fire for toolName.
func (s ShellHookSpec) MatchesTool(toolName string) bool {
	if s.Matcher == "" {
		return true
	}
	if toolName == "" {
		return false
	}
	if s.CompiledMatcher == nil {
		return toolName == s.Matcher
	}
	loc := s.CompiledMatcher.FindStringIndex(toolName)
	return loc != nil && loc[0] == 0 && loc[1] == len(toolName)
}

// ShellHookParseResult holds parsed specs, warnings, and whether parsing was complete
// (complete=false when a malformed/unknown entry was dropped).
type ShellHookParseResult struct {
	Specs    []ShellHookSpec
	Warnings []string
	Complete bool
}

// ParseShellHooks parses a `hooks:` config map matching upstream agent/shell_hooks.py:_parse_hooks.
func ParseShellHooks(hooksCfg map[string]any) ShellHookParseResult {
	res := ShellHookParseResult{Complete: true}
	if len(hooksCfg) == 0 {
		return res
	}
	events := make([]string, 0, len(hooksCfg))
	for k := range hooksCfg {
		events = append(events, k)
	}
	sort.Strings(events)

	for _, eventName := range events {
		rawEntries := hooksCfg[eventName]
		if eventName == "output_spill" || eventName == "outbound" {
			continue
		}
		if ShellUnsupportedHooks[eventName] {
			res.Warnings = append(res.Warnings, fmt.Sprintf("hook event %q is Python-plugin-only: shell hooks cannot return its directive, so this registration is refused", eventName))
			continue
		}
		if !ValidShellHooks[eventName] {
			if sug := closestHookName(eventName); sug != "" {
				res.Warnings = append(res.Warnings, fmt.Sprintf("unknown hook event %q in hooks: config — did you mean %q?", eventName, sug))
			} else {
				res.Warnings = append(res.Warnings, fmt.Sprintf("unknown hook event %q in hooks: config", eventName))
			}
			res.Complete = false
			continue
		}
		if rawEntries == nil {
			continue
		}
		list, ok := rawEntries.([]any)
		if !ok {
			if typed, ok2 := rawEntries.([]map[string]any); ok2 {
				list = make([]any, len(typed))
				for i, m := range typed {
					list[i] = m
				}
			} else {
				res.Warnings = append(res.Warnings, fmt.Sprintf("hooks.%s must be a list of hook definitions", eventName))
				res.Complete = false
				continue
			}
		}
		for i, raw := range list {
			spec, warn, ok := parseSingleShellHook(eventName, i, raw)
			if warn != "" {
				res.Warnings = append(res.Warnings, warn)
			}
			if !ok {
				res.Complete = false
				continue
			}
			res.Specs = append(res.Specs, spec)
		}
	}
	return res
}

func parseSingleShellHook(event string, idx int, raw any) (ShellHookSpec, string, bool) {
	m, ok := raw.(map[string]any)
	if !ok {
		return ShellHookSpec{}, fmt.Sprintf("hooks.%s[%d] must be a mapping with a 'command' key", event, idx), false
	}
	cmdStr, _ := m["command"].(string)
	cmdStr = strings.TrimSpace(cmdStr)
	if cmdStr == "" {
		return ShellHookSpec{}, fmt.Sprintf("hooks.%s[%d] is missing a non-empty 'command' field", event, idx), false
	}
	var warnParts []string
	var matcher string
	if mv, exists := m["matcher"]; exists && mv != nil {
		if ms, ok := mv.(string); ok {
			matcher = strings.TrimSpace(ms)
		} else {
			warnParts = append(warnParts, fmt.Sprintf("hooks.%s[%d].matcher must be a string regex; ignoring", event, idx))
		}
	}
	if matcher != "" && !ShellToolEvents[event] {
		warnParts = append(warnParts, fmt.Sprintf("hooks.%s[%d].matcher=%q ignored (only honored for pre_tool_call / post_tool_call)", event, idx, matcher))
		matcher = ""
	}
	var compiled *regexp.Regexp
	if matcher != "" {
		re, err := regexp.Compile(matcher)
		if err != nil {
			warnParts = append(warnParts, fmt.Sprintf("hooks.%s[%d].matcher=%q invalid regex (%v); using literal match", event, idx, matcher, err))
		} else {
			compiled = re
		}
	}
	timeout := ShellHookDefaultTimeoutSec
	if tv, exists := m["timeout"]; exists && tv != nil {
		switch v := tv.(type) {
		case int:
			timeout = v
		case float64:
			timeout = int(v)
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				timeout = n
			} else {
				warnParts = append(warnParts, fmt.Sprintf("hooks.%s[%d].timeout invalid; using default %ds", event, idx, ShellHookDefaultTimeoutSec))
			}
		default:
			warnParts = append(warnParts, fmt.Sprintf("hooks.%s[%d].timeout invalid; using default %ds", event, idx, ShellHookDefaultTimeoutSec))
		}
	}
	if timeout < 1 {
		timeout = ShellHookDefaultTimeoutSec
	} else if timeout > ShellHookMaxTimeoutSec {
		timeout = ShellHookMaxTimeoutSec
	}
	failClosed := false
	fcRaw, hasFC := m["fail_closed"]
	if !hasFC {
		fcRaw, hasFC = m["failClosed"]
	}
	if hasFC && fcRaw != nil {
		if b, ok := fcRaw.(bool); ok {
			failClosed = b
		} else {
			warnParts = append(warnParts, fmt.Sprintf("hooks.%s[%d].fail_closed must be boolean; using false", event, idx))
		}
	}
	if failClosed && !ShellBlockingEvents[event] {
		warnParts = append(warnParts, fmt.Sprintf("hooks.%s[%d].fail_closed=true ignored on non-blocking event %s", event, idx, event))
		failClosed = false
	}
	return ShellHookSpec{
		Event:           event,
		Command:         cmdStr,
		Matcher:         matcher,
		CompiledMatcher: compiled,
		TimeoutSec:      timeout,
		FailClosed:      failClosed,
	}, strings.Join(warnParts, "; "), true
}

func closestHookName(target string) string {
	best := ""
	bestDist := 4
	for name := range ValidShellHooks {
		d := levenshtein(target, name)
		if d < bestDist {
			bestDist = d
			best = name
		}
	}
	return best
}

func levenshtein(a, b string) int {
	if a == b {
		return 0
	}
	la, lb := len(a), len(b)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	prev := make([]int, lb+1)
	curr := make([]int, lb+1)
	for j := range lb + 1 {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		curr[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			m := del
			if ins < m {
				m = ins
			}
			if sub < m {
				m = sub
			}
			curr[j] = m
		}
		prev, curr = curr, prev
	}
	return prev[lb]
}

// --- Allowlist & consent store ($HERMES_HOME/shell-hooks-allowlist.json mode 0600) ---

// ShellHookApproval records one approved (event, command) pair.
type ShellHookApproval struct {
	Event                 string `json:"event"`
	Command               string `json:"command"`
	ApprovedAt            string `json:"approved_at"`
	ScriptMtimeAtApproval string `json:"script_mtime_at_approval,omitempty"`
}

// ShellHookAllowlist is the on-disk JSON schema for shell-hooks-allowlist.json.
type ShellHookAllowlist struct {
	Approvals []ShellHookApproval `json:"approvals"`
}

var allowlistMu sync.Mutex

// ShellHookAllowlistPath returns $HERMES_HOME/shell-hooks-allowlist.json.
func ShellHookAllowlistPath(hermesHome string) string {
	return filepath.Join(hermesHome, ShellHookAllowlistFilename)
}

// LoadShellHookAllowlist reads the allowlist, returning (list, readable).
// Missing file is readable (empty); corrupted file is not readable.
func LoadShellHookAllowlist(hermesHome string) (ShellHookAllowlist, bool) {
	p := ShellHookAllowlistPath(hermesHome)
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ShellHookAllowlist{Approvals: []ShellHookApproval{}}, true
		}
		return ShellHookAllowlist{Approvals: []ShellHookApproval{}}, false
	}
	// Strip UTF-8 BOM if present.
	raw = []byte(strings.TrimPrefix(string(raw), "\xef\xbb\xbf"))
	var data ShellHookAllowlist
	if err := json.Unmarshal(raw, &data); err != nil {
		return ShellHookAllowlist{Approvals: []ShellHookApproval{}}, false
	}
	if data.Approvals == nil {
		data.Approvals = []ShellHookApproval{}
	}
	return data, true
}

// SaveShellHookAllowlist atomically persists the allowlist with mode 0600.
func SaveShellHookAllowlist(hermesHome string, data ShellHookAllowlist) error {
	allowlistMu.Lock()
	defer allowlistMu.Unlock()
	p := ShellHookAllowlistPath(hermesHome)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, encoded, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// ApproveShellHook records (event, command) in the profile allowlist.
func ApproveShellHook(hermesHome, event, command string) error {
	data, _ := LoadShellHookAllowlist(hermesHome)
	for i, e := range data.Approvals {
		if e.Event == event && e.Command == command {
			data.Approvals[i].ApprovedAt = time.Now().UTC().Format(time.RFC3339)
			data.Approvals[i].ScriptMtimeAtApproval = ScriptMtimeISO(command)
			return SaveShellHookAllowlist(hermesHome, data)
		}
	}
	data.Approvals = append(data.Approvals, ShellHookApproval{
		Event:                 event,
		Command:               command,
		ApprovedAt:            time.Now().UTC().Format(time.RFC3339),
		ScriptMtimeAtApproval: ScriptMtimeISO(command),
	})
	return SaveShellHookAllowlist(hermesHome, data)
}

// RevokeShellHook removes matching entries from the allowlist.
func RevokeShellHook(hermesHome, event, command string) error {
	data, readable := LoadShellHookAllowlist(hermesHome)
	if !readable {
		return errors.New("shell hook allowlist is unreadable")
	}
	kept := make([]ShellHookApproval, 0, len(data.Approvals))
	for _, e := range data.Approvals {
		if (event == "" || e.Event == event) && e.Command == command {
			continue
		}
		kept = append(kept, e)
	}
	data.Approvals = kept
	return SaveShellHookAllowlist(hermesHome, data)
}

// AllowlistEntryFor returns the matching allowlist entry for (event, command), if any.
func AllowlistEntryFor(hermesHome, event, command string) *ShellHookApproval {
	data, readable := LoadShellHookAllowlist(hermesHome)
	if !readable {
		return nil
	}
	for i := range data.Approvals {
		e := &data.Approvals[i]
		if e.Event == event && e.Command == command {
			return e
		}
	}
	return nil
}

// IsShellHookConsented reports whether (event, command) is consented via allowlist,
// HERMES_ACCEPT_HOOKS=1, or hooksAutoAccept.
func IsShellHookConsented(hermesHome, event, command string, hooksAutoAccept bool) bool {
	if hooksAutoAccept {
		return true
	}
	env := strings.ToLower(strings.TrimSpace(os.Getenv("HERMES_ACCEPT_HOOKS")))
	if env == "1" || env == "true" || env == "yes" || env == "on" {
		return true
	}
	return AllowlistEntryFor(hermesHome, event, command) != nil
}

// --- Wire protocol, subprocess execution, and response parsing ---

// ShellHookPayload is the stdin JSON wire payload sent to hook scripts.
type ShellHookPayload struct {
	HookEventName string         `json:"hook_event_name"`
	ToolName      string         `json:"tool_name,omitempty"`
	ToolInput     map[string]any `json:"tool_input,omitempty"`
	SessionID     string         `json:"session_id"`
	Cwd           string         `json:"cwd"`
	Profile       string         `json:"profile"`
	Extra         map[string]any `json:"extra"`
}

// SerializeShellHookPayload builds the canonical stdin JSON payload.
func SerializeShellHookPayload(event, toolName string, toolInput map[string]any, sessionID, cwd, profile string, extra map[string]any) (string, error) {
	if cwd == "" {
		if wd, err := os.Getwd(); err == nil {
			cwd = wd
		}
	}
	ex := make(map[string]any, len(extra)+1)
	for k, v := range extra {
		ex[k] = v
	}
	if _, has := ex["kanban_task_id"]; !has {
		ex["kanban_task_id"] = nil
	}
	payload := ShellHookPayload{
		HookEventName: event,
		ToolName:      toolName,
		ToolInput:     toolInput,
		SessionID:     sessionID,
		Cwd:           cwd,
		Profile:       profile,
		Extra:         ex,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// ShellHookSpawnResult holds the outcome of one hook subprocess run.
type ShellHookSpawnResult struct {
	ReturnCode     int
	HasReturnCode  bool
	Stdout         string
	Stderr         string
	TimedOut       bool
	ElapsedSeconds float64
	Error          string
}

// SplitHookCommandLine splits a hook command string into argv without a shell (preserving Windows backslashes).
func SplitHookCommandLine(cmd string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inToken := false
	var quote byte
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if quote != 0 {
			if ch == '\\' && quote == '"' && i+1 < len(cmd) && (cmd[i+1] == '"' || cmd[i+1] == '\\') {
				cur.WriteByte(cmd[i+1])
				i++
				continue
			}
			if ch == quote {
				quote = 0
				continue
			}
			cur.WriteByte(ch)
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			inToken = true
			continue
		}
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
			continue
		}
		if ch == '\\' && runtime.GOOS != "windows" && i+1 < len(cmd) {
			cur.WriteByte(cmd[i+1])
			inToken = true
			i++
			continue
		}
		cur.WriteByte(ch)
		inToken = true
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote in hook command")
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args, nil
}

// SpawnShellHook executes spec.Command with stdinJSON on stdin (shell=false, bounded timeout).
func SpawnShellHook(ctx context.Context, spec ShellHookSpec, stdinJSON string) ShellHookSpawnResult {
	res := ShellHookSpawnResult{}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("HERMES_DISABLE_SHELL_HOOKS")), "1") {
		res.Error = "shell_hooks disabled by host feature policy"
		return res
	}
	expanded := spec.Command
	if strings.HasPrefix(expanded, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			expanded = filepath.Join(home, expanded[2:])
		}
	}
	argv, err := SplitHookCommandLine(expanded)
	if err != nil {
		res.Error = fmt.Sprintf("command %q cannot be parsed: %v", spec.Command, err)
		return res
	}
	if len(argv) == 0 {
		res.Error = "empty command"
		return res
	}
	timeout := time.Duration(spec.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = ShellHookDefaultTimeoutSec * time.Second
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	t0 := time.Now()
	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Env = ScrubChildEnv(os.Environ(), nil)
	cmd.Stdin = strings.NewReader(stdinJSON)
	var stdoutBuf, stderrBuf strings.Builder
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	err = cmd.Run()
	res.ElapsedSeconds = time.Since(t0).Seconds()
	res.Stdout = stdoutBuf.String()
	res.Stderr = stderrBuf.String()

	if runCtx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
		res.Error = fmt.Sprintf("timed out after %ds", spec.TimeoutSec)
		return res
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			res.ReturnCode = exitErr.ExitCode()
			res.HasReturnCode = true
			return res
		}
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			res.Error = "command not found"
			return res
		}
		if errors.Is(err, os.ErrPermission) {
			res.Error = "command not executable"
			return res
		}
		res.Error = err.Error()
		return res
	}
	res.ReturnCode = 0
	res.HasReturnCode = true
	return res
}

// ParseShellHookResponse parses hook stdout JSON according to event dialect rules.
// Supports Hermes (`action`/`message`/`args`) and Claude-Code (`decision`/`reason`/`tool_input`).
func ParseShellHookResponse(event, stdout string) map[string]any {
	trimmed := strings.TrimSpace(stdout)
	if trimmed == "" {
		return nil
	}
	var data map[string]any
	if err := json.Unmarshal([]byte(trimmed), &data); err != nil || data == nil {
		return nil
	}
	switch event {
	case "pre_tool_call":
		return parsePreToolCallResponse(data)
	case "pre_verify":
		return parsePreVerifyResponse(data)
	case "pre_llm_call":
		return parsePreLLMCallResponse(data)
	default:
		return parseContextResponse(data)
	}
}

func blockMsgFrom(primary, secondary any) string {
	if s, ok := primary.(string); ok && strings.TrimSpace(s) != "" {
		return s
	}
	if s, ok := secondary.(string); ok && strings.TrimSpace(s) != "" {
		return s
	}
	return ShellHookDefaultBlockMsg
}

func parsePreToolCallResponse(data map[string]any) map[string]any {
	if data["action"] == "block" {
		return map[string]any{"action": "block", "message": blockMsgFrom(data["message"], data["reason"])}
	}
	if data["decision"] == "block" {
		return map[string]any{"action": "block", "message": blockMsgFrom(data["reason"], data["message"])}
	}
	if data["action"] == "modify" {
		if args, ok := data["args"].(map[string]any); ok {
			return map[string]any{"action": "modify", "args": args}
		}
	}
	if data["decision"] == "modify" {
		if args, ok := data["tool_input"].(map[string]any); ok {
			return map[string]any{"action": "modify", "args": args}
		}
	}
	if data["action"] == "approve" {
		out := map[string]any{"action": "approve"}
		if s, ok := data["message"].(string); ok && strings.TrimSpace(s) != "" {
			out["message"] = strings.TrimSpace(s)
		}
		if s, ok := data["rule_key"].(string); ok && strings.TrimSpace(s) != "" {
			out["rule_key"] = strings.TrimSpace(s)
		}
		return out
	}
	return nil
}

func parsePreVerifyResponse(data map[string]any) map[string]any {
	act := strings.ToLower(strings.TrimSpace(fmt.Sprint(data["action"])))
	if act == "" || act == "<nil>" {
		act = strings.ToLower(strings.TrimSpace(fmt.Sprint(data["decision"])))
	}
	msg, _ := data["message"].(string)
	if strings.TrimSpace(msg) == "" {
		msg, _ = data["reason"].(string)
	}
	if (act == "continue" || act == "block") && strings.TrimSpace(msg) != "" {
		return map[string]any{"action": "continue", "message": strings.TrimSpace(msg)}
	}
	return nil
}

func parsePreLLMCallResponse(data map[string]any) map[string]any {
	if data["action"] == "block" {
		return map[string]any{"action": "block", "message": blockMsgFrom(data["message"], data["reason"])}
	}
	if data["decision"] == "block" {
		return map[string]any{"action": "block", "message": blockMsgFrom(data["reason"], data["message"])}
	}
	return parseContextResponse(data)
}

func parseContextResponse(data map[string]any) map[string]any {
	if s, ok := data["context"].(string); ok && strings.TrimSpace(s) != "" {
		return map[string]any{"context": s}
	}
	return nil
}

// EvaluateShellHookResult turns a spawn outcome into a hook directive (or nil).
// Enforces exit-code 2 blocking and fail_closed semantics on pre_tool_call.
func EvaluateShellHookResult(spec ShellHookSpec, res ShellHookSpawnResult) map[string]any {
	failClosedBlock := func(reason string) map[string]any {
		if spec.FailClosed && ShellBlockingEvents[spec.Event] {
			return map[string]any{"action": "block", "message": fmt.Sprintf("Blocked by fail-closed shell hook (%s): %s", spec.Event, reason)}
		}
		return nil
	}
	if res.Error != "" || res.TimedOut {
		return failClosedBlock(res.Error)
	}
	if res.HasReturnCode && res.ReturnCode == ShellHookBlockExitCode && ShellBlockingEvents[spec.Event] {
		if parsed := ParseShellHookResponse(spec.Event, res.Stdout); parsed != nil {
			if parsed["action"] == "block" {
				return parsed
			}
		}
		msg := strings.TrimSpace(res.Stderr)
		if len(msg) > ShellHookStderrLimit {
			msg = msg[:ShellHookStderrLimit]
		}
		if msg == "" {
			msg = ShellHookDefaultBlockMsg
		}
		return map[string]any{"action": "block", "message": msg}
	}
	if res.HasReturnCode && res.ReturnCode != 0 {
		return failClosedBlock(fmt.Sprintf("exit code %d", res.ReturnCode))
	}
	trimmedOut := strings.TrimSpace(res.Stdout)
	if trimmedOut == "" {
		return nil
	}
	parsed := ParseShellHookResponse(spec.Event, trimmedOut)
	if parsed == nil && spec.FailClosed && ShellBlockingEvents[spec.Event] {
		// Non-JSON stdout under fail_closed blocks.
		var js any
		if err := json.Unmarshal([]byte(trimmedOut), &js); err != nil {
			return failClosedBlock("non-JSON stdout")
		}
	}
	return parsed
}

// RunShellHookOnce executes one spec against a synthetic payload (for `hermes hooks test` / doctor).
func RunShellHookOnce(ctx context.Context, spec ShellHookSpec, toolName string, toolInput map[string]any, sessionID, cwd, profile string) (ShellHookSpawnResult, map[string]any, error) {
	stdinJSON, err := SerializeShellHookPayload(spec.Event, toolName, toolInput, sessionID, cwd, profile, nil)
	if err != nil {
		return ShellHookSpawnResult{}, nil, err
	}
	res := SpawnShellHook(ctx, spec, stdinJSON)
	directive := EvaluateShellHookResult(spec, res)
	return res, directive, nil
}

// ScriptMtimeISO extracts the first script path from command and returns its UTC mtime ISO string.
func ScriptMtimeISO(command string) string {
	script := extractScriptPath(command)
	if script == "" {
		return ""
	}
	info, err := os.Stat(script)
	if err != nil {
		return ""
	}
	return info.ModTime().UTC().Format(time.RFC3339)
}

// ScriptIsExecutable checks whether the hook's target script exists and is readable/executable.
func ScriptIsExecutable(command string) (bool, string) {
	argv, err := SplitHookCommandLine(command)
	if err != nil || len(argv) == 0 {
		return false, "invalid command"
	}
	target := argv[0]
	if strings.HasPrefix(target, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			target = filepath.Join(home, target[2:])
		}
	}
	if filepath.IsAbs(target) || strings.ContainsRune(target, os.PathSeparator) {
		info, err := os.Stat(target)
		if err != nil {
			return false, "not found"
		}
		if info.IsDir() {
			return false, "is a directory"
		}
		if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
			return false, "not executable"
		}
		return true, ""
	}
	if _, err := exec.LookPath(target); err != nil {
		return false, "command not found in PATH"
	}
	// If second arg is a script path, verify readability.
	if len(argv) > 1 {
		if f, err := os.Open(argv[1]); err == nil {
			_, _ = io.CopyN(io.Discard, f, 1)
			_ = f.Close()
		}
	}
	return true, ""
}

func extractScriptPath(command string) string {
	argv, err := SplitHookCommandLine(command)
	if err != nil || len(argv) == 0 {
		return ""
	}
	for _, tok := range argv {
		ext := strings.ToLower(filepath.Ext(tok))
		if ShellScriptExtensions[ext] {
			p := tok
			if strings.HasPrefix(p, "~/") {
				if home, err := os.UserHomeDir(); err == nil {
					p = filepath.Join(home, p[2:])
				}
			}
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return ""
}
