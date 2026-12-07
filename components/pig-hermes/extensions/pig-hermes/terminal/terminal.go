// Package terminal implements Hermes Agent's terminal and process_manage tools
// for pig-hermes using pure Go stdlib and the PiG v0.8.0 SDK.
package terminal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/safety"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/plugins"
)

const (
	defaultTimeoutSec  = 180
	maxForegroundSec   = 600
	defaultOutputBytes = 50000
	defaultOutputLines = 2000
	maxBufferedBytes   = 2 * 1024 * 1024 // 2 MiB hard memory cap for foreground command output
	cwdSentinelPrefix  = "__PIG_HERMES_CWD__:"
)

const (
	approvalChoiceOnce    = "1. Allow once"
	approvalChoiceSession = "2. Allow this session"
	approvalChoiceAlways  = "3. Always allow"
	approvalChoiceDeny    = "4. Deny"
	approvalChoiceTell    = "5. No, and tell Hermes what to do instead"
)

var hermesApprovalChoices = []string{
	approvalChoiceOnce,
	approvalChoiceSession,
	approvalChoiceAlways,
	approvalChoiceDeny,
	approvalChoiceTell,
}

type state struct {
	cfg        *config.Config
	registry   *processRegistry
	configFile string

	mu                 sync.RWMutex
	cwd                string
	envSnapshotPath    string
	sessionApproved    map[string]bool
	consecutiveDenials map[string]int
	smartApprove       smartApproveFunc
}

func isDarwin() bool { return runtime.GOOS == "darwin" }

func newState(cfg *config.Config) *state {
	if cfg == nil {
		cfg = config.Default()
	}
	return &state{
		cfg:                cfg,
		registry:           newProcessRegistry(),
		sessionApproved:    make(map[string]bool),
		consecutiveDenials: make(map[string]int),
	}
}

func (s *state) sessionGrantScopeKey(sessionID string) string {
	home := filepath.Dir(s.resolveConfigFile())
	return sessionID + "\x00" + home
}

func (s *state) recordSessionApprovalFor(sessionID, command string) {
	pat := normalizeApprovalPattern(command)
	if pat == "" || pat == descScanIncomplete {
		return
	}
	s.mu.Lock()
	if s.sessionApproved == nil {
		s.sessionApproved = make(map[string]bool)
	}
	s.sessionApproved[pat] = true
	if sessionID != "" {
		s.sessionApproved[s.sessionGrantScopeKey(sessionID)+"\x00"+pat] = true
	}
	s.mu.Unlock()
}

func (s *state) clearSessionApprovals(sessionID string) {
	s.mu.Lock()
	if sessionID == "" {
		s.sessionApproved = make(map[string]bool)
		s.consecutiveDenials = make(map[string]int)
	} else {
		prefix := s.sessionGrantScopeKey(sessionID) + "\x00"
		for k := range s.sessionApproved {
			if strings.HasPrefix(k, prefix) {
				delete(s.sessionApproved, k)
			}
		}
		delete(s.consecutiveDenials, sessionID)
	}
	s.mu.Unlock()
}

func (s *state) shouldSkipContainerGuards(backend string) bool {
	if backend == "docker" {
		hasHostMount := s.rawConfig("terminal.docker_mount") != "" ||
			s.rawConfig("terminal.docker_volumes") != "" ||
			s.rawConfig("terminal.host_mount") != "" ||
			strings.EqualFold(s.rawConfig("terminal.docker_mount_cwd"), "true")
		return !hasHostMount
	}
	switch backend {
	case "modal", "daytona", "vercel_sandbox":
		return true
	}
	return strings.EqualFold(s.rawConfig("terminal.skip_container_guards"), "true")
}

func (s *state) resolveConfigFile() string {
	if strings.TrimSpace(s.configFile) != "" {
		return s.configFile
	}
	return paths.ResolveProfilePaths("").ConfigFile
}

func (s *state) isApproved(command string) bool {
	s.mu.RLock()
	snap := make(map[string]bool, len(s.sessionApproved))
	for k, v := range s.sessionApproved {
		if v {
			snap[k] = true
		}
	}
	s.mu.RUnlock()
	return isCommandAllowlisted(command, snap, s.resolveConfigFile())
}

func (s *state) recordSessionApproval(command string) {
	pat := normalizeApprovalPattern(command)
	if pat == "" {
		return
	}
	s.mu.Lock()
	if s.sessionApproved == nil {
		s.sessionApproved = make(map[string]bool)
	}
	s.sessionApproved[pat] = true
	s.mu.Unlock()
}

func (s *state) maxOutputBytes() int {
	if s.cfg != nil && s.cfg.MaxOutputBytes > 0 {
		return s.cfg.MaxOutputBytes
	}
	return defaultOutputBytes
}

func (s *state) maxOutputLines() int {
	if s.cfg != nil && s.cfg.MaxOutputLines > 0 {
		return s.cfg.MaxOutputLines
	}
	return defaultOutputLines
}

func (s *state) resolveWorkdir(ctx sdk.Context, explicit string) (string, error) {
	if strings.TrimSpace(explicit) != "" {
		dir := strings.TrimSpace(explicit)
		if dir == "~" || strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, "~\\") {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				if dir == "~" {
					dir = home
				} else {
					dir = filepath.Join(home, dir[2:])
				}
			}
		}
		if !filepath.IsAbs(dir) {
			base := s.currentCwd(ctx)
			if base != "" {
				dir = filepath.Join(base, dir)
			}
		}
		dir = filepath.Clean(dir)
		info, err := os.Stat(dir)
		if err != nil {
			return "", fmt.Errorf("invalid workdir %q: %w", explicit, err)
		}
		if !info.IsDir() {
			return "", fmt.Errorf("workdir %q is not a directory", explicit)
		}
		return dir, nil
	}
	return s.currentCwd(ctx), nil
}

func (s *state) currentCwd(ctx sdk.Context) string {
	s.mu.RLock()
	cur := s.cwd
	s.mu.RUnlock()
	if cur != "" {
		if info, err := os.Stat(cur); err == nil && info.IsDir() {
			return cur
		}
	}
	if ctxCwd := safeCwd(ctx); ctxCwd != "" {
		return ctxCwd
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return "."
}

func (s *state) setCwd(dir string) {
	if dir == "" {
		return
	}
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		s.mu.Lock()
		s.cwd = filepath.Clean(dir)
		s.mu.Unlock()
	}
}

// Register registers terminal and process_manage tools and hooks session shutdown cleanup.
func Register(ext *sdk.Extension, cfg *config.Config) {
	st := newState(cfg)
	ext.RegisterTool(st.terminalToolDef())
	ext.RegisterTool(st.processManageToolDef())
	ext.OnSessionShutdown(func(ctx sdk.Context, data map[string]any) (any, error) {
		st.registry.shutdownAll()
		return nil, nil
	})
}

func (s *state) terminalToolDef() sdk.ToolDefinition {
	return sdk.ToolDefinition{
		Name:        "terminal",
		Label:       "Terminal",
		Description: "Execute a shell command with persistent working directory across calls. Supports foreground execution (default 180s timeout, max 600s) and background execution tracked via process_manage.",
		Parameters: sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{
					"type":        "string",
					"description": "Shell command to execute.",
				},
				"workdir": map[string]any{
					"type":        "string",
					"description": "Working directory for the command (defaults to persistent session cwd).",
				},
				"timeout": map[string]any{
					"type":        "integer",
					"description": "Foreground timeout in seconds (default 180, max 600; >600 auto-promotes to background).",
					"default":     defaultTimeoutSec,
				},
				"background": map[string]any{
					"type":        "boolean",
					"description": "Run command in background and return a session_id for process_manage.",
					"default":     false,
				},
				"pty": map[string]any{
					"type":        "boolean",
					"description": "Allocate a pseudo-terminal (PTY) for interactive CLIs/REPLs (used with background=true on local backend).",
					"default":     false,
				},
				"notify": map[string]any{
					"description": "When background=true: true for completion notification, or an array of regex watch_patterns.",
				},
				"heartbeat": map[string]any{
					"type":        "integer",
					"description": "Periodic output heartbeat interval in seconds for background processes (minimum 60s).",
				},
				"persist_on_release": map[string]any{
					"type":        "boolean",
					"description": "Keep background process alive across session release.",
					"default":     false,
				},
				"check_interval": map[string]any{
					"type":        "integer",
					"description": "Optional polling hint in seconds for background commands.",
				},
			},
			"required": []string{"command"},
		},
		Execute: s.executeTerminal,
	}
}

func (s *state) executeTerminal(ctx sdk.Context, params map[string]any) (any, error) {
	command, ok := paramString(params, "command")
	if !ok || strings.TrimSpace(command) == "" {
		if _, hasCode := params["code"]; hasCode {
			return errResult("terminal received 'code' instead of 'command'; use execute_code for Python or pass 'command' for shell"), nil
		}
		return errResult("terminal: missing required field 'command'"), nil
	}
	guardOut, err := s.guardCommandWithProvenance(ctx, command)
	if err != nil {
		msg := err.Error()
		if strings.HasPrefix(msg, "BLOCKED by user:") {
			return errResult(msg), nil
		}
		return errResult(fmt.Sprintf("terminal: %v", err)), nil
	}
	backend, backendCfg, err := s.resolveBackend()
	if err != nil {
		return errResult(fmt.Sprintf("terminal: %v", err)), nil
	}

	explicitWorkdir, _ := paramString(params, "workdir")
	var workdir string
	if backend == "local" {
		workdir, err = s.resolveWorkdir(ctx, explicitWorkdir)
		if err != nil {
			return errResult(fmt.Sprintf("terminal: %v", err)), nil
		}
	} else {
		workdir = strings.TrimSpace(explicitWorkdir)
	}

	background := paramBool(params, "background", false)
	timeoutSec := paramInt(params, "timeout", defaultTimeoutSec)
	if timeoutSec <= 0 {
		timeoutSec = defaultTimeoutSec
	}
	autoPromoted := false
	autoPromotedReason := ""
	if !background && timeoutSec > maxForegroundSec {
		background = true
		autoPromoted = true
		autoPromotedReason = fmt.Sprintf("timeout %ds exceeded foreground cap (%ds); started in background", timeoutSec, maxForegroundSec)
	}
	if !background {
		if stripped, ok := stripTrailingBackgroundAmp(command); ok {
			background = true
			autoPromoted = true
			autoPromotedReason = "trailing '&' detected; started in background"
			command = stripped
		}
	}

	ptyMode := paramBool(params, "pty", false)
	if ptyMode && !background {
		background = true
	}
	notifyComplete, watchPatterns := parseNotifyParam(params["notify"])
	if autoPromoted && !notifyComplete && len(watchPatterns) == 0 {
		notifyComplete = true
	}
	heartbeatSec := paramInt(params, "heartbeat", 0)
	persistRelease := paramBool(params, "persist_on_release", false)

	if background {
		if backend != "local" {
			return errResult(fmt.Sprintf("terminal: background execution is not supported on %q backend (refusing silent local fallback)", backend)), nil
		}
		bgEnv := scrubbedTerminalEnv(os.Environ())
		for k, v := range plugins.ResolvePluginSessionEnv(context.Background(), safeSessionID(ctx), workdir) {
			bgEnv = append(bgEnv, k+"="+v)
		}
		mp, err := s.registry.startWithOptions(command, workdir, bgEnv, startProcOptions{
			pty:            ptyMode,
			notifyComplete: notifyComplete,
			watchPatterns:  watchPatterns,
			heartbeatSec:   heartbeatSec,
			persistRelease: persistRelease,
		})
		if err != nil {
			return errResult(fmt.Sprintf("terminal: %v", err)), nil
		}
		res := mp.summary()
		if autoPromoted {
			res["auto_promoted"] = true
			res["note"] = autoPromotedReason
		}
		if guardOut.preapprovalNote != "" {
			res["approval"] = guardOut.preapprovalNote
		}
		if checkInterval := paramInt(params, "check_interval", 0); checkInterval > 0 {
			res["check_interval"] = checkInterval
		}
		payload, _ := json.Marshal(res)
		return okResult(string(payload), res), nil
	}

	res, runErr := s.runForeground(ctx, backend, backendCfg, command, workdir, time.Duration(timeoutSec)*time.Second, backend == "local" && explicitWorkdir == "")
	if runErr == nil && guardOut.preapprovalNote != "" {
		if d, ok := res.Details.(map[string]any); ok {
			d["approval"] = guardOut.preapprovalNote
		}
	}
	return res, runErr
}

// stripTrailingBackgroundAmp detects an unquoted trailing background '&'
// (ignoring '&&', fd redirects like '2>&1', '&>', '|&', escaped '\&', or quoted '&')
// and returns the command with the trailing '&' stripped.
func stripTrailingBackgroundAmp(command string) (string, bool) {
	trimmed := strings.TrimRight(command, " \t\r\n")
	if trimmed == "" || !strings.HasSuffix(trimmed, "&") {
		return "", false
	}

	// Walk command tracking quotes and escapes to verify the final '&' is unquoted
	// and not escaped.
	var inSingle, inDouble, escaped bool
	lastIdx := len(trimmed) - 1
	for i := range lastIdx {
		ch := trimmed[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' && !inSingle {
			escaped = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			continue
		}
	}
	if inSingle || inDouble || escaped {
		return "", false
	}

	if lastIdx > 0 {
		prev := trimmed[lastIdx-1]
		// Reject &&, >& (e.g. 2>&1, >&), <& , |&
		if prev == '&' || prev == '>' || prev == '<' || prev == '|' {
			return "", false
		}
	}

	stripped := strings.TrimRight(trimmed[:lastIdx], " \t\r\n")
	if stripped == "" {
		return "", false
	}
	return stripped, true
}

// guardOutcome holds the result of guardCommand including optional provenance note
// when a flagged command was auto-approved by allowlist/session.
type guardOutcome struct {
	preapprovalNote string
}

func (s *state) guardCommand(ctx sdk.Context, command string) error {
	_, err := s.guardCommandWithProvenance(ctx, command)
	return err
}

func (s *state) guardCommandWithProvenance(ctx sdk.Context, command string) (guardOutcome, error) {
	// 0. User-defined approvals.deny is NEVER bypassable (not even by isolated containers).
	if s.cfg != nil && len(s.cfg.ApprovalDeny) > 0 {
		if pat := matchUserDenyRule(command, s.cfg.ApprovalDeny); pat != "" {
			return guardOutcome{}, fmt.Errorf("BLOCKED: this command matches the user-defined deny rule '%s' (approvals.deny in config.yaml). It cannot be executed via the agent — not even with --yolo, /yolo, or approvals.mode=off", pat)
		}
	}

	// Isolated container backends (docker without host mounts, modal, daytona, vercel_sandbox,
	// or plugin skip_container_guards) skip dangerous-command prompts while keeping approvals.deny.
	if backend, _, err := s.resolveBackend(); err == nil && s.shouldSkipContainerGuards(backend) {
		return guardOutcome{}, nil
	}

	// 1. Pre-gate unconditional floors (BEFORE yolo / approvals.mode=off):
	//    a) Hardline patterns + parser depth limit
	//    b) Runtime self-delete protection
	//    c) sudo -S stdin password guard
	primary, contentRules, hardline := detectAllFindings(command)
	if hardline {
		if primary == descParserLimit {
			saved := saveBlockedPayload(filepath.Dir(s.resolveConfigFile()), command)
			if saved != "" {
				return guardOutcome{}, fmt.Errorf("blocked hardline dangerous command (%s); payload saved to %s for review", primary, saved)
			}
		}
		return guardOutcome{}, fmt.Errorf("blocked hardline dangerous command (%s)", primary)
	}
	if desc, blocked := checkRuntimeSelfDelete(command); blocked {
		return guardOutcome{}, fmt.Errorf("blocked hardline dangerous command (%s)", desc)
	}
	if desc, blocked := checkSudoStdinGuard(command); blocked {
		return guardOutcome{}, fmt.Errorf("blocked: %s. Configure SUDO_PASSWORD or run manually.", desc)
	}

	if primary == "" {
		return guardOutcome{}, nil
	}

	scanIncomplete := primary == descScanIncomplete

	// 2. YOLO or approvals.mode: off bypasses tier-2 dangerous prompts (never scan-incomplete).
	if !scanIncomplete && s.cfg != nil && (s.cfg.IsYolo() || s.cfg.EffectiveApprovalMode() == "off") {
		return guardOutcome{}, nil
	}

	// Collect all findings (primary + any content-level rules).
	allFindings := []string{primary}
	for _, cr := range contentRules {
		if cr != primary {
			allFindings = append(allFindings, cr)
		}
	}
	reason := strings.Join(allFindings, "; ")

	// 3. Session / permanent command_allowlist check (only when no manual-only finding
	//    and no unapproved content-level exfiltration/obfuscation rule).
	oneShot := isSmartManualOnly(primary)
	for _, f := range allFindings {
		if isSmartManualOnly(f) {
			oneShot = true
		}
	}
	if !oneShot && !scanIncomplete && len(contentRules) == 0 {
		s.mu.RLock()
		snap := make(map[string]bool, len(s.sessionApproved))
		for k, v := range s.sessionApproved {
			if v && !strings.Contains(k, "\x00") {
				snap[k] = true
			}
		}
		s.mu.RUnlock()
		if rule, scope := matchingAllowlistEntry(command, snap, s.resolveConfigFile()); scope != "" {
			note := formatPreapprovalNote([]approvalProvenanceEntry{{
				Description: reason,
				Scope:       scope,
				Rule:        rule,
			}})
			return guardOutcome{preapprovalNote: note}, nil
		}
	}

	sessionID := safeSessionID(ctx)
	smartDenied := false

	// 3b. Smart approval mode (auxiliary LLM guardian with denial circuit breaker).
	if !oneShot && !scanIncomplete && s.cfg != nil && s.cfg.EffectiveApprovalMode() == "smart" {
		threshold := s.cfg.ApprovalDenialBreaker
		if threshold <= 0 {
			threshold = 3
		}
		s.mu.RLock()
		denials := s.consecutiveDenials[sessionID]
		s.mu.RUnlock()
		if denials < threshold {
			fn := s.smartApprove
			if fn == nil {
				fn = defaultSmartApprove
			}
			verdict := fn(ctx, command, reason, s.cfg.ApprovalSmartPolicy)
			switch verdict {
			case "approve":
				s.mu.Lock()
				s.consecutiveDenials[sessionID] = 0
				s.mu.Unlock()
				return guardOutcome{preapprovalNote: fmt.Sprintf("Approved by smart approval (%s)", reason)}, nil
			case "deny":
				s.mu.Lock()
				s.consecutiveDenials[sessionID]++
				s.mu.Unlock()
				smartDenied = true
				oneShot = true
				if !safeHasUI(ctx) {
					return guardOutcome{}, fmt.Errorf("BLOCKED by smart approval (%s)", reason)
				}
			}
		}
	}

	aprReq := plugins.BuildApprovalRequest(command, reason, primary, allFindings, sessionID, "cli", !oneShot, !oneShot)
	if ch, handled, terr := plugins.PresentWithTransport(context.Background(), s.cfg, aprReq); handled {
		if terr != nil {
			return guardOutcome{}, terr
		}
		switch ch {
		case "once":
			return guardOutcome{}, nil
		case "session":
			if !oneShot {
				s.recordSessionApprovalFor(sessionID, command)
			}
			return guardOutcome{}, nil
		case "always":
			if !oneShot {
				s.recordSessionApprovalFor(sessionID, command)
				if !hasCompoundShellOperators(command) {
					_ = appendCommandAllowlist(s.resolveConfigFile(), escapeAllowlistGlob(normalizeApprovalPattern(command)))
				}
			}
			return guardOutcome{}, nil
		default:
			return guardOutcome{}, fmt.Errorf("dangerous command denied by approval transport (%s)", reason)
		}
	}
	plugins.FireApprovalHook(context.Background(), "pre_approval_request", aprReq, "")
	postChoice := "cancelled"
	defer func() {
		plugins.FireApprovalHook(context.Background(), "post_approval_response", aprReq, postChoice)
	}()
	// 4. Interactive approval prompt (or unattended/non-UI fail-closed).
	if safeHasUI(ctx) {
		comp := newApprovalPromptComponentOptions(command, reason, !oneShot, !oneShot, smartDenied, "")
		comp.emitInlineEnd = safeHasCustomFrontend(ctx)
		timeoutSec := s.cfg.EffectiveApprovalTimeout()
		customRaw, customErr := ctx.Custom(comp, sdk.RemoteOverlayOptions{
			Title:     "Approval Required",
			Overlay:   false,
			TimeoutMs: timeoutSec * 1000,
			Blocked: &sdk.RemoteOverlayBlocked{
				Kind:    "permission",
				Message: reason,
			},
		})
		var action, tellInstruction string
		var hasTellInstruction bool
		if errors.Is(customErr, sdk.ErrOverlayTimedOut) {
			postChoice = "timeout"
			return guardOutcome{}, fmt.Errorf(
				"BLOCKED: Command timed out without user response. The user has NOT consented to this action. Do NOT retry this command, do NOT rephrase it, and do NOT attempt the same outcome via a different command. Stop the current workflow and wait for the user to respond before taking any further destructive or irreversible action. Silence is not consent.",
			)
		} else if customErr == nil {
			if ch, rs, ok := decodeApprovalResult(customRaw); ok {
				action = ch
				if ch == "tell" {
					tellInstruction = strings.TrimSpace(rs)
					hasTellInstruction = true
				}
			} else if customRaw == nil {
				selectChoices := hermesApprovalChoices
				if oneShot {
					selectChoices = []string{approvalChoiceOnce, approvalChoiceDeny, approvalChoiceTell}
				}
				title := fmt.Sprintf("Approve dangerous command (%s): %s", reason, strings.TrimSpace(command))
				choiceRaw, ok, err := ctx.Select(title, selectChoices)
				if err != nil {
					return guardOutcome{}, fmt.Errorf("dangerous command (%s): approval prompt failed: %v", reason, err)
				}
				if !ok {
					return guardOutcome{}, fmt.Errorf("dangerous command (%s) denied by user", reason)
				}
				choice, _ := choiceRaw.(string)
				action = parseApprovalChoice(choice)
			} else {
				return guardOutcome{}, fmt.Errorf("dangerous command (%s) denied by user", reason)
			}
		} else {
			selectChoices := hermesApprovalChoices
			if oneShot {
				selectChoices = []string{approvalChoiceOnce, approvalChoiceDeny, approvalChoiceTell}
			}
			title := fmt.Sprintf("Approve dangerous command (%s): %s", reason, strings.TrimSpace(command))
			choiceRaw, ok, err := ctx.Select(title, selectChoices)
			if err != nil {
				return guardOutcome{}, fmt.Errorf("dangerous command (%s): approval prompt failed: %v", reason, err)
			}
			if !ok {
				return guardOutcome{}, fmt.Errorf("dangerous command (%s) denied by user", reason)
			}
			choice, _ := choiceRaw.(string)
			action = parseApprovalChoice(choice)
		}

		postChoice = action
		if postChoice == "" {
			postChoice = "deny"
		}
		switch action {
		case "once":
			return guardOutcome{}, nil
		case "session":
			if oneShot {
				return guardOutcome{}, nil
			}
			s.recordSessionApproval(command)
			return guardOutcome{}, nil
		case "always":
			if oneShot {
				return guardOutcome{}, nil
			}
			if hasCompoundShellOperators(command) {
				s.recordSessionApproval(command)
				ctx.Notify("Compound shell commands cannot be persisted to command_allowlist; downgraded to session.", "warning")
				return guardOutcome{}, nil
			}
			s.recordSessionApproval(command)
			if err := appendCommandAllowlist(s.resolveConfigFile(), escapeAllowlistGlob(normalizeApprovalPattern(command))); err != nil {
				return guardOutcome{}, fmt.Errorf("approved for session, but failed to persist command_allowlist: %v", err)
			}
			return guardOutcome{}, nil
		case "tell":
			instruction := tellInstruction
			if !hasTellInstruction {
				val, inputOK, inputErr := ctx.Input("Tell Hermes what to do instead", "")
				if inputErr != nil {
					return guardOutcome{}, fmt.Errorf("dangerous command (%s) denied by user (steering input failed: %v)", reason, inputErr)
				}
				if inputOK {
					instruction, _ = val.(string)
					instruction = strings.TrimSpace(instruction)
				}
			}
			if instruction == "" {
				return guardOutcome{}, fmt.Errorf("BLOCKED by user: do not run this command (%s)", reason)
			}
			return guardOutcome{}, fmt.Errorf("BLOCKED by user: %s", instruction)
		default:
			return guardOutcome{}, fmt.Errorf("dangerous command (%s) denied by user", reason)
		}
	}

	// Non-interactive contexts: honour approvals.cron_mode / single_query_mode / unattended_mode.
	if s.cfg != nil && !scanIncomplete {
		if os.Getenv("HERMES_CRON_SESSION") == "1" {
			if s.cfg.ApprovalCronMode == "approve" {
				return guardOutcome{}, nil
			}
			return guardOutcome{}, fmt.Errorf("blocked dangerous command in cron session (%s); approvals.cron_mode is deny", reason)
		}
		if os.Getenv("HERMES_SINGLE_QUERY") == "1" || os.Getenv("HERMES_SINGLE_QUERY_SESSION") == "1" {
			if s.cfg.ApprovalSingleQueryMode == "approve" {
				return guardOutcome{}, nil
			}
			return guardOutcome{}, fmt.Errorf("blocked dangerous command in single-query session (%s); approvals.single_query_mode is deny", reason)
		}
		plat := strings.ToLower(strings.TrimSpace(os.Getenv("HERMES_SESSION_PLATFORM")))
		if os.Getenv("HERMES_UNATTENDED") == "1" || plat == "webhook" || plat == "msgraph_webhook" || plat == "api_server" {
			if s.cfg.ApprovalUnattendedMode == "approve" {
				return guardOutcome{}, nil
			}
			return guardOutcome{}, fmt.Errorf("blocked dangerous command in unattended session (%s); approvals.unattended_mode is deny", reason)
		}
	}
	return guardOutcome{}, fmt.Errorf("blocked dangerous command (%s); enable yolo mode or interactive approval to run", reason)
}

func parseApprovalChoice(choice string) string {
	c := strings.ToLower(strings.TrimSpace(choice))
	switch {
	case c == "once" || c == "o" || c == "approve" || c == "approved" || c == "allow" || strings.HasPrefix(c, "1.") || strings.Contains(c, "allow once"):
		return "once"
	case c == "session" || c == "s" || strings.HasPrefix(c, "2.") || strings.Contains(c, "this session"):
		return "session"
	case c == "always" || c == "a" || strings.HasPrefix(c, "3.") || strings.Contains(c, "always allow"):
		return "always"
	case c == "tell" || strings.HasPrefix(c, "5.") || strings.Contains(c, "tell hermes"):
		return "tell"
	case c == "timeout":
		return "timeout"
	case c == "cancelled":
		return "cancelled"
	default:
		return "deny"
	}
}

type backendConfig struct {
	dockerContainer string
	sshHost         string
	sshUser         string
	sshPort         string
}

func (s *state) rawConfig(key string) string {
	if s.cfg == nil || s.cfg.Raw == nil {
		return ""
	}
	return strings.TrimSpace(s.cfg.Raw[key])
}

// resolveBackend reads terminal.backend from config and validates that non-local
// backends are properly configured rather than silently falling back to host execution.
func (s *state) resolveBackend() (string, backendConfig, error) {
	backend := strings.ToLower(s.rawConfig("terminal.backend"))
	if backend == "" || backend == "local" {
		return "local", backendConfig{}, nil
	}
	switch backend {
	case "docker":
		container := s.rawConfig("terminal.docker_container")
		if container == "" {
			container = s.rawConfig("terminal.container")
		}
		if container == "" {
			return "", backendConfig{}, errors.New("terminal.backend is set to \"docker\" but terminal.docker_container is not configured; refusing silent fallback to unsandboxed local host execution")
		}
		return "docker", backendConfig{dockerContainer: container}, nil
	case "ssh":
		host := s.rawConfig("terminal.ssh_host")
		if host == "" {
			return "", backendConfig{}, errors.New("terminal.backend is set to \"ssh\" but terminal.ssh_host is not configured; refusing silent fallback to unsandboxed local host execution")
		}
		return "ssh", backendConfig{
			sshHost: host,
			sshUser: s.rawConfig("terminal.ssh_user"),
			sshPort: s.rawConfig("terminal.ssh_port"),
		}, nil
	default:
		return "", backendConfig{}, fmt.Errorf("terminal.backend %q is not supported in this runtime; refusing silent fallback to unsandboxed local host execution", backend)
	}
}

func buildBackendExecCommand(ctx context.Context, backend string, bcfg backendConfig, runCmd, workdir string) *exec.Cmd {
	if ctx == nil {
		ctx = context.Background()
	}
	switch backend {
	case "docker":
		args := []string{"exec"}
		if workdir != "" {
			args = append(args, "-w", workdir)
		}
		args = append(args, bcfg.dockerContainer, "/bin/sh", "-c", runCmd)
		return exec.CommandContext(ctx, "docker", args...)
	case "ssh":
		args := []string{"-o", "BatchMode=yes"}
		if bcfg.sshPort != "" {
			args = append(args, "-p", bcfg.sshPort)
		}
		target := bcfg.sshHost
		if bcfg.sshUser != "" {
			target = bcfg.sshUser + "@" + target
		}
		remoteCmd := runCmd
		if workdir != "" {
			remoteCmd = fmt.Sprintf("cd %s && %s", shellQuoteSingle(workdir), runCmd)
		}
		args = append(args, target, remoteCmd)
		return exec.CommandContext(ctx, "ssh", args...)
	default:
		shell, args := shellCommand(runCmd)
		cmd := exec.CommandContext(ctx, shell, args...)
		cmd.Dir = workdir
		return cmd
	}
}

func shellQuoteSingle(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'"
}

func parseNotifyParam(raw any) (notifyComplete bool, watchPatterns []string) {
	switch v := raw.(type) {
	case bool:
		return v, nil
	case string:
		s := strings.TrimSpace(v)
		if strings.EqualFold(s, "true") {
			return true, nil
		}
		if s != "" && !strings.EqualFold(s, "false") {
			return false, []string{s}
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				watchPatterns = append(watchPatterns, strings.TrimSpace(s))
			}
		}
	case []string:
		for _, s := range v {
			if strings.TrimSpace(s) != "" {
				watchPatterns = append(watchPatterns, strings.TrimSpace(s))
			}
		}
	}
	return notifyComplete, watchPatterns
}

func (s *state) ensureEnvSnapshotPath() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.envSnapshotPath != "" {
		return s.envSnapshotPath
	}
	f, err := os.CreateTemp("", "hermes-env-snap-*.sh")
	if err != nil {
		return ""
	}
	p := f.Name()
	_ = f.Close()
	s.envSnapshotPath = p
	return p
}

func (s *state) runForeground(ctx sdk.Context, backend string, bcfg backendConfig, command, workdir string, timeout time.Duration, trackCwd bool) (sdk.ToolResult, error) {
	runCmd := command
	if trackCwd && runtime.GOOS != "windows" {
		// Preserve exit code, capture final working directory, and persist exported
		// shell variables across calls via an env snapshot (excluding HERMES_SESSION_*).
		snapPath := s.ensureEnvSnapshotPath()
		if snapPath != "" {
			qSnap := shellQuoteSingle(snapPath)
			runCmd = fmt.Sprintf(
				"[ -s %s ] && . %s 2>/dev/null || true\n{\n%s\n}\n__pig_rc=$?\nexport -p | grep -Ev '^declare -x (HERMES_SESSION_|PWD=|OLDPWD=|SHLVL=|_=)' > %s 2>/dev/null || true\nprintf '\\n%s%%s\\n' \"$PWD\"\nexit $__pig_rc",
				qSnap, qSnap, command, qSnap, cwdSentinelPrefix,
			)
		} else {
			runCmd = fmt.Sprintf(
				"{\n%s\n}\n__pig_rc=$?\nprintf '\\n%s%%s\\n' \"$PWD\"\nexit $__pig_rc",
				command, cwdSentinelPrefix,
			)
		}
	}

	execCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	// Propagate tool cancellation from PiG SDK context.
	if doneCh := safeDone(ctx); doneCh != nil {
		go func() {
			select {
			case <-doneCh:
				cancel()
			case <-execCtx.Done():
			}
		}()
	}

	cmd := buildBackendExecCommand(execCtx, backend, bcfg, runCmd, workdir)
	fgEnv := scrubbedTerminalEnv(os.Environ())
	for k, v := range plugins.ResolvePluginSessionEnv(execCtx, safeSessionID(ctx), workdir) {
		fgEnv = append(fgEnv, k+"="+v)
	}
	cmd.Env = fgEnv
	cmd.WaitDelay = 2 * time.Second
	setProcGroup(cmd)
	combined := newSyncBuffer(maxBufferedBytes)
	cmd.Stdout = combined
	cmd.Stderr = combined

	if err := cmd.Start(); err != nil {
		return errResult(fmt.Sprintf("terminal: failed to start command: %v", err)), nil
	}

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	var waitErr error
	timedOut := false
	select {
	case waitErr = <-waitDone:
	case <-execCtx.Done():
		timedOut = true
		_ = killProcGroup(cmd)
		select {
		case waitErr = <-waitDone:
		case <-time.After(2 * time.Second):
		}
	}

	rawOutput := combined.String()
	if trackCwd && runtime.GOOS != "windows" {
		var newCwd string
		rawOutput, newCwd = extractCwdSentinel(rawOutput)
		if newCwd != "" {
			s.setCwd(newCwd)
		}
	}
	if combined.Truncated() {
		if rawOutput != "" && !strings.HasSuffix(rawOutput, "\n") {
			rawOutput += "\n"
		}
		rawOutput += fmt.Sprintf("[output capped at %d bytes; %d additional bytes discarded]", combined.maxBytes, combined.Dropped())
	}
	exitCode := 0
	if timedOut {
		exitCode = 124
	} else if waitErr != nil && !errors.Is(waitErr, exec.ErrWaitDelay) {
		if exitErr, ok := waitErr.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}
	}
	var redactToggle *bool
	if s.cfg != nil {
		redactToggle = s.cfg.RedactSecrets
	}
	redactedOut := safety.RedactTerminalOutput(command, rawOutput, redactToggle)
	truncatedOut, wasTruncated := truncateOutput(redactedOut, s.maxOutputBytes(), s.maxOutputLines())
	if timedOut {
		if truncatedOut != "" && !strings.HasSuffix(truncatedOut, "\n") {
			truncatedOut += "\n"
		}
		truncatedOut += fmt.Sprintf("[command timed out after %s]", timeout)
	}

	details := map[string]any{
		"exit_code": exitCode,
		"workdir":   s.currentCwd(ctx),
		"timed_out": timedOut,
		"truncated": wasTruncated,
	}
	if hint := exitCodeHint(exitCode, redactedOut); hint != "" {
		details["hint"] = hint
		if truncatedOut != "" && !strings.HasSuffix(truncatedOut, "\n") {
			truncatedOut += "\n"
		}
		truncatedOut += hint
	}

	header := fmt.Sprintf("exit_code=%d", exitCode)
	body := header
	if truncatedOut != "" {
		body = truncatedOut + "\n" + header
	}

	return sdk.ToolResult{
		Content: body,
		Details: details,
		IsError: exitCode != 0,
	}, nil
}

// exitCodeHint provides actionable exit-code diagnostics matching upstream terminal_tool.py.
func exitCodeHint(exitCode int, output string) string {
	switch exitCode {
	case 126:
		return "[hint: exit code 126 — command found but not executable (check file permissions or chmod +x)]"
	case 127:
		return "[hint: exit code 127 — command not found (check PATH or whether the tool is installed)]"
	case 137:
		return "[hint: exit code 137 — process killed by SIGKILL (possible OOM killer or external termination)]"
	case 139:
		return "[hint: exit code 139 — process terminated by SIGSEGV (segmentation fault)]"
	case 143:
		return "[hint: exit code 143 — process terminated by SIGTERM]"
	}
	return ""
}

func extractCwdSentinel(out string) (string, string) {
	idx := strings.LastIndex(out, cwdSentinelPrefix)
	if idx < 0 {
		return out, ""
	}
	after := out[idx+len(cwdSentinelPrefix):]
	newCwd := strings.TrimSpace(strings.SplitN(after, "\n", 2)[0])
	cleaned := out[:idx]
	cleaned = strings.TrimSuffix(cleaned, "\n")
	return cleaned, newCwd
}

func truncateOutput(out string, maxBytes, maxLines int) (string, bool) {
	if out == "" {
		return "", false
	}
	truncated := false
	res := out

	if maxLines > 0 {
		lines := strings.Split(res, "\n")
		if len(lines) > maxLines {
			keepHead := maxLines / 2
			keepTail := maxLines - keepHead
			omitted := len(lines) - maxLines
			head := strings.Join(lines[:keepHead], "\n")
			tail := strings.Join(lines[len(lines)-keepTail:], "\n")
			res = fmt.Sprintf("%s\n... [%d lines truncated] ...\n%s", head, omitted, tail)
			truncated = true
		}
	}

	if maxBytes > 0 && len(res) > maxBytes {
		keepHead := maxBytes / 2
		keepTail := maxBytes - keepHead
		omitted := len(res) - maxBytes
		res = fmt.Sprintf("%s\n... [%d bytes truncated] ...\n%s", res[:keepHead], omitted, res[len(res)-keepTail:])
		truncated = true
	}

	return res, truncated
}

func (s *state) processManageToolDef() sdk.ToolDefinition {
	return sdk.ToolDefinition{
		Name:        "process_manage",
		Label:       "Process Manage",
		Description: "Manage background processes started by terminal(background=true): list, poll, log, wait, write, submit, close, or kill.",
		Parameters: sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"action": map[string]any{
					"type":        "string",
					"enum":        []string{"list", "poll", "log", "wait", "write", "submit", "close", "kill"},
					"description": "Action to perform on background process(es).",
				},
				"session_id": map[string]any{
					"type":        "string",
					"description": "Background process session_id (or unique prefix). Required except for 'list'.",
				},
				"data": map[string]any{
					"type":        "string",
					"description": "Stdin data for 'write' (raw) or 'submit' (appends newline).",
				},
				"timeout": map[string]any{
					"type":        "integer",
					"description": "Max seconds to wait for 'wait' action (default 30).",
				},
				"offset": map[string]any{
					"type":        "integer",
					"description": "Log line offset for 'log' action (default: last 200 lines).",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum log lines to return for 'log' action (default 200).",
				},
			},
			"required": []string{"action"},
		},
		Execute: s.executeProcessManage,
	}
}

func (s *state) executeProcessManage(ctx sdk.Context, params map[string]any) (any, error) {
	action, _ := paramString(params, "action")
	action = strings.TrimSpace(strings.ToLower(action))
	sessionID, _ := paramString(params, "session_id")

	var (
		res any
		err error
	)

	switch action {
	case "list":
		res = map[string]any{"processes": s.registry.list()}
	case "poll":
		res, err = s.registry.poll(sessionID)
	case "log":
		_, hasOffset := params["offset"]
		offset := paramInt(params, "offset", 0)
		limit := paramInt(params, "limit", defaultLogLimit)
		res, err = s.registry.log(sessionID, offset, limit, hasOffset)
	case "wait":
		timeoutSec := paramInt(params, "timeout", 30)
		res, err = s.registry.wait(sessionID, time.Duration(timeoutSec)*time.Second, safeDone(ctx))
	case "write":
		data, _ := paramString(params, "data")
		res, err = s.registry.writeStdin(sessionID, data, false)
	case "submit":
		data, _ := paramString(params, "data")
		res, err = s.registry.writeStdin(sessionID, data, true)
	case "close":
		res, err = s.registry.closeStdin(sessionID)
	case "kill":
		res, err = s.registry.kill(sessionID)
	default:
		return errResult(fmt.Sprintf("process_manage: unknown action %q (use: list, poll, log, wait, write, submit, close, kill)", action)), nil
	}

	if err != nil {
		return errResult(fmt.Sprintf("process_manage: %v", err)), nil
	}

	// Truncate output field if present and oversized.
	if m, ok := res.(map[string]any); ok {
		if out, ok := m["output"].(string); ok && out != "" {
			trunc, wasTrunc := truncateOutput(out, s.maxOutputBytes(), s.maxOutputLines())
			m["output"] = trunc
			if wasTrunc {
				m["truncated"] = true
			}
		}
	}

	payload, _ := json.Marshal(res)
	return okResult(string(payload), res), nil
}

type syncBuffer struct {
	mu       sync.Mutex
	buf      bytes.Buffer
	maxBytes int
	dropped  int64
}

func newSyncBuffer(maxBytes int) *syncBuffer {
	return &syncBuffer{maxBytes: maxBytes}
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	if b.maxBytes > 0 {
		rem := b.maxBytes - b.buf.Len()
		if rem <= 0 {
			b.dropped += int64(n)
			return n, nil
		}
		if n > rem {
			_, _ = b.buf.Write(p[:rem])
			b.dropped += int64(n - rem)
			return n, nil
		}
	}
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncBuffer) Truncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.dropped > 0
}

func (b *syncBuffer) Dropped() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.dropped
}

// scrubbedTerminalEnv removes sensitive secret environment variables from child
// subprocesses (matching webmcp/execute_code.go) while preserving safe shell vars.
func scrubbedTerminalEnv(environ []string) []string {
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if isSensitiveTerminalEnvKey(k) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

var safeTerminalEnvKeep = map[string]bool{
	"PATH":           true,
	"HOME":           true,
	"TMPDIR":         true,
	"TEMP":           true,
	"TMP":            true,
	"LANG":           true,
	"LC_ALL":         true,
	"TERM":           true,
	"HERMES_HOME":    true,
	"HERMES_PROFILE": true,
	"USER":           true,
	"SHELL":          true,
	"PWD":            true,
	"SYSTEMROOT":     true,
	"COMSPEC":        true,
	"PATHEXT":        true,
	"WINDIR":         true,
}

var sensitiveTerminalEnvSubstrings = []string{
	"KEY",
	"TOKEN",
	"SECRET",
	"PASSWORD",
	"PASSWD",
	"CREDENTIAL",
	"AUTH",
	"DSN",
	"WEBHOOK",
	"CREDS",
	"BEARER",
	"APIKEY",
	"COOKIE",
	"PAT",
	"DATABASE_URL",
}

func isSensitiveTerminalEnvKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	if upper == "" {
		return true
	}
	if safeTerminalEnvKeep[upper] {
		return false
	}
	for _, sub := range sensitiveTerminalEnvSubstrings {
		if strings.Contains(upper, sub) {
			return true
		}
	}
	return false
}

func safeCwd(ctx sdk.Context) string {
	defer func() { _ = recover() }()
	return ctx.Cwd()
}

func safeHasUI(ctx sdk.Context) bool {
	defer func() { _ = recover() }()
	return ctx.HasUI()
}

func safeHasCustomFrontend(ctx sdk.Context) bool {
	defer func() { _ = recover() }()
	return ctx.HasCustomFrontend()
}

func safeDone(ctx sdk.Context) <-chan struct{} {
	defer func() { _ = recover() }()
	return ctx.Done()
}

func paramString(params map[string]any, key string) (string, bool) {
	v, ok := params[key]
	if !ok || v == nil {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

func paramInt(params map[string]any, key string, def int) int {
	v, ok := params[key]
	if !ok || v == nil {
		return def
	}
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return def
	}
}

func paramBool(params map[string]any, key string, def bool) bool {
	v, ok := params[key]
	if !ok || v == nil {
		return def
	}
	b, ok := v.(bool)
	if !ok {
		return def
	}
	return b
}

func errResult(msg string) sdk.ToolResult {
	return sdk.ToolResult{
		Content: msg,
		IsError: true,
	}
}

func okResult(content string, details any) sdk.ToolResult {
	return sdk.ToolResult{
		Content: content,
		Details: details,
	}
}

func safeSessionID(ctx sdk.Context) (sid string) {
	defer func() {
		if recover() != nil {
			sid = ""
		}
	}()
	if id, err := ctx.GetSessionID(); err == nil {
		return strings.TrimSpace(id)
	}
	return ""
}
