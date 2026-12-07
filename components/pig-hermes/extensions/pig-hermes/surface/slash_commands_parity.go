package surface

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/checkpoints"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/sessions"
)

// ── /reasoning ───────────────────────────────────────────────────────────────

// canonicalEffortLadder matches upstream agent/reasoning_effort.py:EFFORT_LADDER.
var canonicalEffortLadder = []string{
	"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra",
}

func isValidEffortWord(v string) bool {
	for _, e := range canonicalEffortLadder {
		if e == v {
			return true
		}
	}
	return false
}

// splitScopeFlags splits `--global` / `--session` from a slash command argument,
// matching upstream hermes_cli/cli_commands_mixin.py:_split_scope_flags.
func splitScopeFlags(raw string) (arg string, explicitGlobal bool) {
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(raw)))
	kept := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		switch tok {
		case "--global":
			explicitGlobal = true
		case "--session":
			// explicit no-op (session scope is the default)
		default:
			kept = append(kept, tok)
		}
	}
	return strings.Join(kept, " "), explicitGlobal
}

func scopeOutcomeLabel(explicitGlobal, saved bool) string {
	if saved {
		return "saved to config.yaml"
	}
	if explicitGlobal {
		return "session only — failed to save config.yaml"
	}
	return "this session only; add --global to save"
}

func (s *state) cmdReasoning(ctx sdk.Context, args string) error {
	raw := strings.TrimSpace(args)
	if raw == "" {
		level := "default"
		if cur, err := ctx.GetThinkingLevel(); err == nil && strings.TrimSpace(cur) != "" {
			level = cur
		}
		s.mu.RLock()
		showR := s.showReasoning
		fullR := s.reasoningFull
		if s.reasoningLevel != "" {
			level = s.reasoningLevel
		}
		s.mu.RUnlock()
		displayState := "shown"
		if !showR {
			displayState = "hidden"
		}
		fullState := "clamped"
		if fullR {
			fullState = "full"
		}
		s.show(ctx, fmt.Sprintf(
			"Reasoning effort: %s\nReasoning display: %s (%s)\nUsage: /reasoning [none|minimal|low|medium|high|xhigh|max|ultra] [--global] | [show|hide|full|clamp]",
			level, displayState, fullState,
		))
		return nil
	}

	arg, explicitGlobal := splitScopeFlags(raw)
	switch arg {
	case "show", "on":
		s.mu.Lock()
		s.showReasoning = true
		s.mu.Unlock()
		_ = config.SetKey(s.paths.ConfigFile, "display.platforms.cli.show_reasoning", "true")
		s.show(ctx, "Reasoning display: shown (saved to config.yaml)")
		return nil
	case "hide", "off":
		s.mu.Lock()
		s.showReasoning = false
		s.mu.Unlock()
		_ = config.SetKey(s.paths.ConfigFile, "display.platforms.cli.show_reasoning", "false")
		s.show(ctx, "Reasoning display: hidden (saved to config.yaml)")
		return nil
	case "full", "all":
		s.mu.Lock()
		s.reasoningFull = true
		showR := s.showReasoning
		s.mu.Unlock()
		_ = config.SetKey(s.paths.ConfigFile, "display.reasoning_full", "true")
		msg := "Reasoning display: full (saved to config.yaml)"
		if !showR {
			msg += "\n  Note: reasoning display is currently hidden; run `/reasoning show` to display it."
		}
		s.show(ctx, msg)
		return nil
	case "clamp", "collapse", "short":
		s.mu.Lock()
		s.reasoningFull = false
		s.mu.Unlock()
		_ = config.SetKey(s.paths.ConfigFile, "display.reasoning_full", "false")
		s.show(ctx, "Reasoning display: clamped (saved to config.yaml)")
		return nil
	}

	// Effort level change.
	if arg == "med" {
		arg = "medium"
	}
	if !isValidEffortWord(arg) {
		s.show(ctx, fmt.Sprintf(
			"Unknown argument: %s\nValid effort levels: %s\nValid display toggles: show, hide, on, off, full, clamp\nScope flags: --session (default), --global",
			arg, strings.Join(canonicalEffortLadder, ", "),
		))
		return nil
	}

	hostLevel := arg
	switch arg {
	case "none":
		hostLevel = "off"
	case "ultra":
		hostLevel = "max"
	}
	ctx.SetThinkingLevel(hostLevel)
	s.mu.Lock()
	s.reasoningLevel = arg
	s.mu.Unlock()

	saved := false
	if explicitGlobal && s.paths.ConfigFile != "" {
		saved = config.SetKey(s.paths.ConfigFile, "agent.reasoning_effort", arg) == nil
	}
	s.show(ctx, fmt.Sprintf("Reasoning effort set to %s (%s)", arg, scopeOutcomeLabel(explicitGlobal, saved)))
	return nil
}

// ── /fast ────────────────────────────────────────────────────────────────────

// fastTierSpec matches upstream hermes_cli/cli_commands_mixin.py:_FAST_TIERS
// and agent/fast_mode.py.
type fastTierSpec struct {
	serviceTier string // "", "priority", "auto", "cold", "ultrafast"
	savedValue  string // "normal", "fast", "auto", "cold", "ultrafast"
}

var fastTiers = map[string]fastTierSpec{
	"fast":      {serviceTier: "priority", savedValue: "fast"},
	"on":        {serviceTier: "priority", savedValue: "fast"},
	"priority":  {serviceTier: "priority", savedValue: "fast"},
	"normal":    {serviceTier: "", savedValue: "normal"},
	"off":       {serviceTier: "", savedValue: "normal"},
	"default":   {serviceTier: "", savedValue: "normal"},
	"standard":  {serviceTier: "", savedValue: "normal"},
	"none":      {serviceTier: "", savedValue: "normal"},
	"auto":      {serviceTier: "auto", savedValue: "auto"},
	"cold":      {serviceTier: "cold", savedValue: "cold"},
	"ultrafast": {serviceTier: "ultrafast", savedValue: "ultrafast"},
	"ultra":     {serviceTier: "ultrafast", savedValue: "ultrafast"},
}

func serviceTierWord(tier string) string {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "priority":
		return "fast"
	case "":
		return "normal"
	default:
		return tier
	}
}

func fastFeatureLabel(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	switch {
	case strings.Contains(m, "claude"):
		return "Anthropic Fast Mode"
	case strings.Contains(m, "gpt") || strings.Contains(m, "codex") || strings.HasPrefix(m, "o1") || strings.HasPrefix(m, "o3") || strings.HasPrefix(m, "o4"):
		return "OpenAI Priority Processing"
	default:
		return "Fast mode"
	}
}

func (s *state) cmdFast(ctx sdk.Context, args string) error {
	raw := strings.TrimSpace(args)
	model := safeContextModel(ctx)
	feature := fastFeatureLabel(model)
	usage := "Usage: /fast [normal|fast|auto|cold|ultrafast|status] [--global]"

	if raw == "" || strings.EqualFold(raw, "status") {
		s.mu.RLock()
		tier := s.serviceTier
		s.mu.RUnlock()
		s.show(ctx, fmt.Sprintf("%s: %s\n%s", feature, serviceTierWord(tier), usage))
		return nil
	}

	arg, explicitGlobal := splitScopeFlags(raw)
	spec, ok := fastTiers[arg]
	if !ok {
		s.show(ctx, fmt.Sprintf("Unknown argument: %s\n%s", arg, usage))
		return nil
	}
	if spec.serviceTier == "ultrafast" {
		feature = "Ultrafast mode"
	}

	if err := ctx.SetServiceTier(spec.serviceTier); err != nil {
		s.show(ctx, fmt.Sprintf("Failed to set %s: %v", feature, err))
		return nil
	}

	s.mu.Lock()
	s.serviceTier = spec.serviceTier
	s.mu.Unlock()
	s.syncFrontendChrome(ctx, false)

	saved := false
	if explicitGlobal && s.paths.ConfigFile != "" {
		saved = config.SetKey(s.paths.ConfigFile, "agent.service_tier", spec.savedValue) == nil
	}
	s.show(ctx, fmt.Sprintf("%s set to %s (%s)", feature, strings.ToUpper(spec.savedValue), scopeOutcomeLabel(explicitGlobal, saved)))
	return nil
}

// ── /diff ────────────────────────────────────────────────────────────────────

func splitShellWords(s string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	escaped := false
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for _, r := range s {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		switch r {
		case '"', '\'':
			quote = r
		case ' ', '\t', '\n', '\r':
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return out
}

func runGitCommand(dir string, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func (s *state) cmdDiff(ctx sdk.Context, args string) error {
	statOnly := false
	mode := "working"
	var filterPaths []string

	for _, tok := range splitShellWords(strings.TrimSpace(args)) {
		switch strings.ToLower(tok) {
		case "--stat", "stat":
			statOnly = true
		case "staged", "--staged", "cached", "--cached":
			mode = "staged"
		case "all", "--all", "head":
			mode = "all"
		case "session":
			mode = "session"
		case "working":
			mode = "working"
		default:
			filterPaths = append(filterPaths, tok)
		}
	}

	cwd := strings.TrimSpace(ctx.Cwd())
	if cwd == "" {
		cwd = strings.TrimSpace(os.Getenv("TERMINAL_CWD"))
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}

	if mode == "session" {
		mgr := checkpoints.Default()
		if mgr == nil && s.paths.Home != "" {
			mgr = checkpoints.NewManager(s.paths.Home)
		}
		if mgr == nil {
			s.show(ctx, "Session checkpoint diff is not available. Use `/diff`, `/diff staged`, or `/diff all`.")
			return nil
		}
		baseHash := mgr.SessionBaseline(cwd)
		if baseHash == "" {
			s.show(ctx, fmt.Sprintf("No session checkpoints recorded yet for %s. Make a file edit first or use `/diff`.", cwd))
			return nil
		}
		res := mgr.Diff(cwd, baseHash, statOnly)
		if !res.Success {
			s.show(ctx, "✗ "+res.Error)
			return nil
		}
		if res.Stat == "" && res.Diff == "" {
			s.show(ctx, "No changes since session baseline checkpoint.")
			return nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Session diff since checkpoint %s:\n", baseHash[:min(8, len(baseHash))])
		if res.Stat != "" {
			b.WriteString(res.Stat)
			b.WriteString("\n")
		}
		if !statOnly && res.Diff != "" {
			lines := strings.Split(res.Diff, "\n")
			if len(lines) > 400 {
				b.WriteString(strings.Join(lines[:400], "\n"))
				fmt.Fprintf(&b, "\n... (%d more lines; use `/diff session --stat`)", len(lines)-400)
			} else {
				b.WriteString(res.Diff)
			}
		}
		s.show(ctx, strings.TrimRight(b.String(), "\n"))
		return nil
	}

	// Verify git repository.
	if _, stderr, err := runGitCommand(cwd, "rev-parse", "--is-inside-work-tree"); err != nil {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = "Not inside a git repository."
		}
		s.show(ctx, msg)
		return nil
	}

	var baseArgs []string
	label := "Working tree changes"
	switch mode {
	case "staged":
		baseArgs = []string{"diff", "--cached"}
		label = "Staged changes"
	case "all":
		baseArgs = []string{"diff", "HEAD"}
		label = "All changes vs HEAD"
	default:
		baseArgs = []string{"diff"}
		label = "Working tree changes"
	}

	statArgs := append(append([]string{}, baseArgs...), "--stat")
	diffArgs := append([]string{}, baseArgs...)
	if len(filterPaths) > 0 {
		statArgs = append(statArgs, "--")
		statArgs = append(statArgs, filterPaths...)
		diffArgs = append(diffArgs, "--")
		diffArgs = append(diffArgs, filterPaths...)
	}

	statOut, _, _ := runGitCommand(cwd, statArgs...)
	diffOut := ""
	if !statOnly {
		diffOut, _, _ = runGitCommand(cwd, diffArgs...)
	}

	var untracked []string
	if mode == "working" || mode == "all" {
		uArgs := []string{"ls-files", "--others", "--exclude-standard"}
		if len(filterPaths) > 0 {
			uArgs = append(uArgs, "--")
			uArgs = append(uArgs, filterPaths...)
		}
		if uOut, _, uErr := runGitCommand(cwd, uArgs...); uErr == nil {
			for _, line := range strings.Split(strings.TrimSpace(uOut), "\n") {
				if t := strings.TrimSpace(line); t != "" {
					untracked = append(untracked, t)
				}
			}
		}
	}

	statTrim := strings.TrimRight(statOut, "\n")
	diffTrim := strings.TrimRight(diffOut, "\n")
	if statTrim == "" && diffTrim == "" && len(untracked) == 0 {
		s.show(ctx, "No changes.")
		return nil
	}

	var b strings.Builder
	if statTrim != "" {
		fmt.Fprintf(&b, "%s:\n%s", label, statTrim)
	}
	if len(untracked) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("Untracked files:")
		limit := len(untracked)
		if limit > 20 {
			limit = 20
		}
		for _, rel := range untracked[:limit] {
			fmt.Fprintf(&b, "\n  + %s", rel)
		}
		if len(untracked) > 20 {
			fmt.Fprintf(&b, "\n  ... and %d more", len(untracked)-20)
		}
	}
	if diffTrim != "" && !statOnly {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		lines := strings.Split(diffTrim, "\n")
		const maxLines = 400
		if len(lines) > maxLines {
			b.WriteString(strings.Join(lines[:maxLines], "\n"))
			fmt.Fprintf(&b, "\n\n... %d more lines (run `/diff --stat` for a compact summary)", len(lines)-maxLines)
		} else {
			b.WriteString(diffTrim)
		}
	}
	s.show(ctx, b.String())
	return nil
}

// ── /branch & /fork ──────────────────────────────────────────────────────────

func parseBranchArgs(raw string) (here bool, name string) {
	tokens := strings.Fields(strings.TrimSpace(raw))
	var rest []string
	for _, tok := range tokens {
		if tok == "--here" {
			here = true
			continue
		}
		rest = append(rest, tok)
	}
	return here, strings.TrimSpace(strings.Join(rest, " "))
}

func (s *state) cmdBranch(ctx sdk.Context, args string) error {
	if s.isBusy() {
		s.show(ctx, "Cannot run /branch while a turn is in progress.")
		return nil
	}
	rawEntries, err := ctx.GetEntries()
	if err != nil {
		s.show(ctx, fmt.Sprintf("Failed to read session entries: %v", err))
		return nil
	}
	parsed := parseRawSessionEntries(rawEntries)
	if len(parsed) == 0 {
		s.show(ctx, "No conversation history to branch.")
		return nil
	}

	_, branchName := parseBranchArgs(args)
	parentID, _ := ctx.GetSessionID()

	leafID := ""
	if lf, err := ctx.GetLeafID(); err == nil && lf != nil {
		leafID = strings.TrimSpace(*lf)
	}
	if leafID == "" {
		for i := len(parsed) - 1; i >= 0; i-- {
			if parsed[i].ID != "" {
				leafID = parsed[i].ID
				break
			}
		}
	}
	if leafID == "" {
		s.show(ctx, "Could not locate a branch point in the current session.")
		return nil
	}

	res, err := ctx.Fork(leafID, nil)
	if err != nil {
		s.show(ctx, fmt.Sprintf("Failed to branch session: %v", err))
		return nil
	}
	if res.Cancelled {
		s.show(ctx, "Branch cancelled.")
		return nil
	}

	if branchName == "" {
		base := strings.TrimSpace(ctx.SessionName())
		if base == "" {
			base = "branch"
		}
		branchName = base + " (branch)"
	}
	_ = ctx.SetSessionName(branchName)

	newID, _ := ctx.GetSessionID()
	if parentID != "" && newID != "" && parentID != newID {
		sessions.TransferSessionYolo(ctx, parentID, newID)
	}
	userCount := 0
	for _, e := range parsed {
		if e.Role == "user" {
			userCount++
		}
	}
	s.show(ctx, fmt.Sprintf(
		"Branched session %q (%d user turn(s)).\n  Original session: %s\n  Branch session:   %s",
		branchName, userCount, nonEmptyOr(parentID, "(unknown)"), nonEmptyOr(newID, "(unknown)"),
	))
	return nil
}

// ── /rewind ──────────────────────────────────────────────────────────────────

func (s *state) cmdRewind(ctx sdk.Context, args string) error {
	if s.isBusy() {
		s.show(ctx, "Cannot run /rewind while a turn is in progress.")
		return nil
	}

	fields := strings.Fields(strings.TrimSpace(args))
	fork := false
	if len(fields) > 0 && strings.EqualFold(fields[0], "fork") {
		fork = true
		fields = fields[1:]
	}

	rawEntries, err := ctx.GetEntries()
	if err != nil {
		s.show(ctx, fmt.Sprintf("Failed to read session entries: %v", err))
		return nil
	}
	parsed := parseRawSessionEntries(rawEntries)

	type userPrompt struct {
		idx   int
		entry exportedEntry
	}
	var prompts []userPrompt
	for i, e := range parsed {
		if e.Role == "user" && strings.TrimSpace(e.Content) != "" {
			prompts = append(prompts, userPrompt{idx: i, entry: e})
		}
	}
	if len(prompts) == 0 {
		s.show(ctx, "Nothing to rewind: no prior user prompts in this session.")
		return nil
	}

	var chosen int // 1-based ordinal
	if len(fields) == 0 && !fork {
		if ctx.HasUI() {
			options := make([]string, 0, len(prompts))
			for i, p := range prompts {
				options = append(options, fmt.Sprintf("%d. %s", i+1, truncateLine(strings.ReplaceAll(p.entry.Content, "\n", " "), 72)))
			}
			choice, ok, selErr := ctx.Select("Rewind to prompt (edit & resend)", options)
			if selErr != nil || !ok {
				return nil
			}
			chosenStr, _ := choice.(string)
			for i, opt := range options {
				if opt == chosenStr {
					chosen = i + 1
					break
				}
			}
			if chosen == 0 {
				return nil
			}
		} else {
			var b strings.Builder
			fmt.Fprintf(&b, "Prior prompts (%d) — use `/rewind <N>` or `/rewind fork <N>`:\n", len(prompts))
			for i, p := range prompts {
				fmt.Fprintf(&b, "  %d. %s\n", i+1, truncateLine(strings.ReplaceAll(p.entry.Content, "\n", " "), 72))
			}
			s.show(ctx, strings.TrimRight(b.String(), "\n"))
			return nil
		}
	} else {
		if len(fields) != 1 {
			s.show(ctx, "Usage: /rewind [N | fork N]")
			return nil
		}
		n, convErr := strconv.Atoi(fields[0])
		if convErr != nil || n < 1 || n > len(prompts) {
			s.show(ctx, fmt.Sprintf("Invalid prompt number %q (valid range: 1..%d).", fields[0], len(prompts)))
			return nil
		}
		chosen = n
	}

	target := prompts[chosen-1]
	parentEntryID := strings.TrimSpace(target.entry.ParentID)
	if parentEntryID == "" && target.idx > 0 {
		parentEntryID = strings.TrimSpace(parsed[target.idx-1].ID)
	}

	if fork {
		forkTarget := parentEntryID
		if forkTarget == "" {
			forkTarget = target.entry.ID
		}
		res, forkErr := ctx.Fork(forkTarget, nil)
		if forkErr != nil {
			s.show(ctx, fmt.Sprintf("Failed to fork before prompt #%d: %v", chosen, forkErr))
			return nil
		}
		if res.Cancelled {
			s.show(ctx, "Rewind fork cancelled.")
			return nil
		}
		ctx.SetEditorText(target.entry.Content)
		s.show(ctx, fmt.Sprintf("Forked before prompt #%d and prefilled the composer for editing.", chosen))
		return nil
	}

	if parentEntryID != "" {
		res, navErr := ctx.NavigateTree(parentEntryID, nil)
		if navErr != nil {
			s.show(ctx, fmt.Sprintf("Could not rewind to prompt #%d: %v", chosen, navErr))
			return nil
		}
		if res.Cancelled {
			s.show(ctx, "Rewind cancelled.")
			return nil
		}
	}
	ctx.SetEditorText(target.entry.Content)
	s.show(ctx, fmt.Sprintf("Rewound to prompt #%d — edit in the composer and press Enter to resend.", chosen))
	return nil
}

// ── /queue & /q ──────────────────────────────────────────────────────────────

func (s *state) cmdQueue(ctx sdk.Context, args string) error {
	payload := strings.TrimSpace(args)
	if payload == "" {
		return s.queueList(ctx)
	}

	verb := payload
	rest := ""
	if idx := strings.IndexAny(payload, " \t"); idx >= 0 {
		verb = payload[:idx]
		rest = strings.TrimSpace(payload[idx+1:])
	}
	lowVerb := strings.ToLower(verb)

	if lowVerb == "add" {
		if rest == "" {
			s.show(ctx, "Usage: /queue add <prompt>")
			return nil
		}
		return s.queueEnqueue(ctx, rest)
	}

	switch lowVerb {
	case "list", "ls":
		if rest == "" {
			return s.queueList(ctx)
		}
	case "clear":
		if rest == "" {
			s.mu.Lock()
			n := len(s.promptQueue)
			s.promptQueue = nil
			s.mu.Unlock()
			s.syncQueueDockWidget(ctx)
			if n == 0 {
				s.show(ctx, "Queue is already empty.")
			} else {
				s.show(ctx, fmt.Sprintf("Cleared %d queued prompt(s).", n))
			}
			return nil
		}
	case "rm", "remove", "del", "delete":
		if rest != "" {
			toks := strings.Fields(rest)
			if n, err := strconv.Atoi(toks[0]); err == nil {
				s.mu.Lock()
				if n < 1 || n > len(s.promptQueue) {
					size := len(s.promptQueue)
					s.mu.Unlock()
					s.show(ctx, fmt.Sprintf("Queue index %d out of range (1..%d).", n, size))
					return nil
				}
				removed := s.promptQueue[n-1]
				s.promptQueue = append(s.promptQueue[:n-1], s.promptQueue[n:]...)
				s.mu.Unlock()
				s.syncQueueDockWidget(ctx)
				s.show(ctx, fmt.Sprintf("Removed queued prompt #%d: %q", n, truncateLine(removed, 60)))
				return nil
			}
		}
	case "edit":
		if rest != "" {
			toks := strings.SplitN(rest, " ", 2)
			if n, err := strconv.Atoi(toks[0]); err == nil {
				if len(toks) < 2 || strings.TrimSpace(toks[1]) == "" {
					s.show(ctx, "Usage: /queue edit <N> <new prompt>")
					return nil
				}
				newText := strings.TrimSpace(toks[1])
				s.mu.Lock()
				if n < 1 || n > len(s.promptQueue) {
					size := len(s.promptQueue)
					s.mu.Unlock()
					s.show(ctx, fmt.Sprintf("Queue index %d out of range (1..%d).", n, size))
					return nil
				}
				s.promptQueue[n-1] = newText
				s.mu.Unlock()
				s.show(ctx, fmt.Sprintf("Updated queued prompt #%d: %q", n, truncateLine(newText, 60)))
				return nil
			}
		}
	case "move", "mv":
		if rest != "" {
			toks := strings.Fields(rest)
			if len(toks) >= 2 {
				src, err1 := strconv.Atoi(toks[0])
				dst, err2 := strconv.Atoi(toks[1])
				if err1 == nil && err2 == nil {
					s.mu.Lock()
					size := len(s.promptQueue)
					if src < 1 || src > size || dst < 1 || dst > size {
						s.mu.Unlock()
						s.show(ctx, fmt.Sprintf("Move indices out of range (queue size: %d).", size))
						return nil
					}
					item := s.promptQueue[src-1]
					s.promptQueue = append(s.promptQueue[:src-1], s.promptQueue[src:]...)
					idx := dst - 1
					s.promptQueue = append(s.promptQueue[:idx], append([]string{item}, s.promptQueue[idx:]...)...)
					s.mu.Unlock()
					s.show(ctx, fmt.Sprintf("Moved queued prompt #%d to position #%d.", src, dst))
					return nil
				}
			}
		}
	}

	// Anything else (e.g. `/queue clear the logs`) is treated as a prompt to enqueue.
	return s.queueEnqueue(ctx, payload)
}

func (s *state) queueList(ctx sdk.Context) error {
	s.mu.RLock()
	items := append([]string(nil), s.promptQueue...)
	s.mu.RUnlock()
	if len(items) == 0 {
		s.show(ctx, "Queue is empty. Use `/queue <prompt>` to queue a follow-up prompt.")
		return nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Queued prompts (%d):\n", len(items))
	for i, item := range items {
		fmt.Fprintf(&b, "  %d. %s\n", i+1, truncateLine(item, 80))
	}
	s.show(ctx, strings.TrimRight(b.String(), "\n"))
	return nil
}

func (s *state) queueEnqueue(ctx sdk.Context, prompt string) error {
	s.mu.Lock()
	s.promptQueue = append(s.promptQueue, prompt)
	pos := len(s.promptQueue)
	busy := s.busy
	s.mu.Unlock()

	if busy {
		_ = ctx.SendUserMessage(prompt, "followUp")
	}
	s.syncQueueDockWidget(ctx)
	s.show(ctx, fmt.Sprintf("Queued prompt #%d: %q", pos, truncateLine(prompt, 60)))
	if !busy {
		s.drainNextQueuedPrompt(ctx)
	}
	return nil
}

func (s *state) drainNextQueuedPrompt(ctx sdk.Context) {
	s.mu.Lock()
	if s.busy || len(s.promptQueue) == 0 {
		s.mu.Unlock()
		return
	}
	next := s.promptQueue[0]
	s.promptQueue = s.promptQueue[1:]
	s.mu.Unlock()
	s.syncQueueDockWidget(ctx)
	_ = ctx.SendUserMessage(next, "")
}

// ── /steer & /s ──────────────────────────────────────────────────────────────

func (s *state) cmdSteer(ctx sdk.Context, args string) error {
	payload := strings.TrimSpace(args)
	if payload == "" {
		s.show(ctx, "Usage: /steer <prompt> — inject a steering message after the next tool call without interrupting")
		return nil
	}
	if s.isBusy() {
		if err := ctx.SendUserMessage(payload, "steer"); err != nil {
			s.show(ctx, fmt.Sprintf("Failed to steer: %v", err))
			return nil
		}
		s.show(ctx, fmt.Sprintf("Steering message queued for after the next tool call: %q", truncateLine(payload, 60)))
		return nil
	}
	return s.queueEnqueue(ctx, payload)
}

// ── /btw ─────────────────────────────────────────────────────────────────────

func (s *state) cmdBtw(ctx sdk.Context, args string) error {
	question := strings.TrimSpace(args)
	if question == "" {
		s.show(ctx, "Usage: /btw <question> — ask a side question about the current conversation without mutating history")
		return nil
	}

	rawEntries, _ := ctx.GetEntries()
	parsed := parseRawSessionEntries(rawEntries)

	// Build a compact read-only history snapshot for the one-shot Complete call.
	messages := make([]map[string]any, 0, len(parsed)+1)
	for _, e := range parsed {
		if (e.Role == "user" || e.Role == "assistant") && strings.TrimSpace(e.Content) != "" {
			messages = append(messages, map[string]any{
				"role":    e.Role,
				"content": e.Content,
			})
		}
	}
	messages = append(messages, map[string]any{
		"role":    "user",
		"content": "[Side question — answer concisely from the conversation above without using tools or modifying state]\n" + question,
	})

	modelID := safeContextModel(ctx)
	providerID := strings.TrimSpace(ctx.ModelProvider())
	modelObj := map[string]any{"id": modelID}
	if providerID != "" {
		modelObj["provider"] = providerID
	}

	var authObj map[string]any
	if providerID != "" && modelID != "" {
		if rawAuth, err := ctx.GetModelAuth(providerID, modelID); err == nil && len(rawAuth) > 0 {
			_ = json.Unmarshal(rawAuth, &authObj)
		}
	}

	req := map[string]any{
		"systemPrompt": "You are Hermes answering a quick side question (/btw) about the ongoing conversation. Be concise, direct, and do not assume any tools will run.",
		"messages":     messages,
	}

	rawResp, err := ctx.Complete(modelObj, req, authObj)
	if err != nil {
		s.show(ctx, fmt.Sprintf("/btw failed: %v", err))
		return nil
	}
	answer := extractCompletionText(rawResp)
	if answer == "" {
		s.show(ctx, fmt.Sprintf("/btw (%s): (no answer returned)", truncateLine(question, 60)))
		return nil
	}
	s.show(ctx, fmt.Sprintf("/btw — %s\n%s\n%s", truncateLine(question, 60), strings.Repeat("─", 40), answer))
	return nil
}

func extractCompletionText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return strings.TrimSpace(string(raw))
	}
	if s, ok := obj["text"].(string); ok && strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	if content, ok := obj["content"]; ok {
		b, _ := json.Marshal(content)
		if t := strings.TrimSpace(extractEntryText(b)); t != "" {
			return t
		}
	}
	if msg, ok := obj["message"].(map[string]any); ok {
		if content, ok := msg["content"]; ok {
			b, _ := json.Marshal(content)
			if t := strings.TrimSpace(extractEntryText(b)); t != "" {
				return t
			}
		}
	}
	return ""
}

// ── /rollback ────────────────────────────────────────────────────────────────

func (s *state) cmdRollback(ctx sdk.Context, args string) error {
	cwd := strings.TrimSpace(ctx.Cwd())
	if cwd == "" {
		cwd = strings.TrimSpace(os.Getenv("TERMINAL_CWD"))
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}

	fields := strings.Fields(strings.TrimSpace(args))
	restoreAll := false
	var rest []string
	for _, f := range fields {
		low := strings.ToLower(f)
		if low == "--all" || low == "--force" {
			restoreAll = true
			continue
		}
		rest = append(rest, f)
	}

	mgr := checkpoints.Default()
	if mgr == nil && s.paths.Home != "" {
		mgr = checkpoints.NewManager(s.paths.Home)
		checkpoints.SetDefault(mgr)
	}
	if mgr == nil {
		s.show(ctx, "Checkpoint manager is unavailable.")
		return nil
	}

	if len(rest) == 0 {
		entries := mgr.List(cwd)
		scope := cwd
		if len(entries) == 0 {
			entries = mgr.ListAll()
			scope = "all directories"
		}
		if len(entries) == 0 {
			s.show(ctx, fmt.Sprintf("No filesystem checkpoints found for %s.\nCheckpoints are captured automatically before write_file / patch edits (disable with `checkpoints.enabled: false`).", cwd))
			return nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Checkpoints (%s, %d):\n", scope, len(entries))
		for _, e := range entries {
			fmt.Fprintf(&b, "  %d. %s  %s  %s\n", e.Number, e.ShortHash, e.Timestamp, e.Reason)
		}
		b.WriteString("\nUse `/rollback <N>` to restore, `/rollback diff <N>` to inspect, or `/rollback <N> --all` to overwrite hand-edits.")
		s.show(ctx, strings.TrimRight(b.String(), "\n"))
		return nil
	}

	isDiff := strings.EqualFold(rest[0], "diff")
	if isDiff && len(rest) < 2 {
		s.show(ctx, "Usage: /rollback diff <N|hash>")
		return nil
	}
	entries := mgr.List(cwd)
	if len(entries) == 0 {
		s.show(ctx, fmt.Sprintf("No filesystem checkpoints found for %s.", cwd))
		return nil
	}

	refTok := rest[0]
	if isDiff {
		refTok = rest[1]
	}
	targetHash := ""
	if n, err := strconv.Atoi(refTok); err == nil && n >= 1 && n <= len(entries) {
		targetHash = entries[n-1].Hash
	} else {
		for _, e := range entries {
			if strings.HasPrefix(e.Hash, refTok) || strings.EqualFold(e.ShortHash, refTok) {
				targetHash = e.Hash
				break
			}
		}
	}
	if targetHash == "" {
		s.show(ctx, fmt.Sprintf("Checkpoint %q not found (1..%d available).", refTok, len(entries)))
		return nil
	}

	if isDiff {
		res := mgr.Diff(cwd, targetHash, false)
		if !res.Success {
			s.show(ctx, "✗ "+res.Error)
			return nil
		}
		if res.Stat == "" && res.Diff == "" {
			s.show(ctx, "No changes since checkpoint "+targetHash[:min(8, len(targetHash))]+".")
			return nil
		}
		var b strings.Builder
		if res.Stat != "" {
			b.WriteString(res.Stat)
			b.WriteString("\n")
		}
		if res.Diff != "" {
			lines := strings.Split(res.Diff, "\n")
			if len(lines) > 80 {
				b.WriteString(strings.Join(lines[:80], "\n"))
				fmt.Fprintf(&b, "\n... (%d more lines)", len(lines)-80)
			} else {
				b.WriteString(res.Diff)
			}
		}
		s.show(ctx, strings.TrimRight(b.String(), "\n"))
		return nil
	}

	filePath := ""
	if len(rest) > 1 {
		filePath = rest[1]
	}
	res := mgr.Restore(cwd, targetHash, filePath, restoreAll)
	if !res.Success {
		s.show(ctx, "✗ "+res.Error)
		return nil
	}
	if res.FilePath != "" {
		s.show(ctx, fmt.Sprintf("Restored %s to checkpoint %s (%s).\nPre-rollback safety snapshot saved: %s", res.FilePath, res.RestoredTo, res.Reason, res.PreRestoreHash))
	} else {
		s.show(ctx, fmt.Sprintf("Restored working tree to checkpoint %s (%s).\nPre-rollback safety snapshot saved: %s", res.RestoredTo, res.Reason, res.PreRestoreHash))
	}
	return nil
}

// ── /heartbeat & /hb ─────────────────────────────────────────────────────────

const minHeartbeatIntervalSeconds = 60

var heartbeatIntervalRe = regexp.MustCompile(`(?i)^\s*(?:every\s+)?(\d+(?:\.\d+)?)\s*(s|sec|secs|seconds?|m|min|mins|minutes?|h|hr|hrs|hours?|d|days?)\s*$`)

// ParseHeartbeatInterval parses "10m" / "every 2h" / "every 90 minutes" into seconds.
// Returns (seconds, ok); returns (-1, true) when valid syntax but below the 60s floor.
func ParseHeartbeatInterval(text string) (int, bool) {
	m := heartbeatIntervalRe.FindStringSubmatch(strings.TrimSpace(text))
	if len(m) != 3 {
		return 0, false
	}
	val, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	unit := strings.ToLower(m[2])
	mult := 1.0
	switch {
	case strings.HasPrefix(unit, "s"):
		mult = 1
	case strings.HasPrefix(unit, "m"):
		mult = 60
	case strings.HasPrefix(unit, "h"):
		mult = 3600
	case strings.HasPrefix(unit, "d"):
		mult = 86400
	}
	sec := int(val * mult)
	if sec < minHeartbeatIntervalSeconds {
		return -1, true
	}
	return sec, true
}

// FormatCompactInterval renders seconds as "10m", "2h", "1d", or "90s".
func FormatCompactInterval(seconds int) string {
	if seconds <= 0 {
		return "0s"
	}
	switch {
	case seconds%86400 == 0:
		return fmt.Sprintf("%dd", seconds/86400)
	case seconds%3600 == 0:
		return fmt.Sprintf("%dh", seconds/3600)
	case seconds%60 == 0:
		return fmt.Sprintf("%dm", seconds/60)
	default:
		return fmt.Sprintf("%ds", seconds)
	}
}

type heartbeatState struct {
	prompt          string
	intervalSeconds int
	status          string // "active", "paused"
	createdAt       time.Time
	lastFiredAt     time.Time
	fireCount       int
	stopCh          chan struct{}
}

func (s *state) stopHeartbeatLocked() {
	if s.heartbeat != nil && s.heartbeat.stopCh != nil {
		close(s.heartbeat.stopCh)
		s.heartbeat.stopCh = nil
	}
}

func (s *state) startHeartbeatLoopLocked(ctx sdk.Context) {
	if s.heartbeat == nil || s.heartbeat.status != "active" || s.heartbeat.intervalSeconds <= 0 {
		return
	}
	if s.heartbeat.stopCh != nil {
		close(s.heartbeat.stopCh)
	}
	stopCh := make(chan struct{})
	s.heartbeat.stopCh = stopCh
	interval := time.Duration(s.heartbeat.intervalSeconds) * time.Second
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				s.mu.Lock()
				hb := s.heartbeat
				if hb == nil || hb.status != "active" || s.busy {
					s.mu.Unlock()
					continue
				}
				hb.lastFiredAt = time.Now()
				hb.fireCount++
				prompt := fmt.Sprintf(
					"[Heartbeat — recurring instruction, fires every %s]\n%s\n\nIf there is nothing meaningful to do or report for this instruction right now, reply briefly that nothing has changed and stop — do not invent work.",
					FormatCompactInterval(hb.intervalSeconds), hb.prompt,
				)
				s.mu.Unlock()
				_ = ctx.SendUserMessage(prompt, "")
			}
		}
	}()
}

func (s *state) cmdHeartbeat(ctx sdk.Context, args string) error {
	raw := strings.TrimSpace(args)
	low := strings.ToLower(raw)

	if raw == "" || low == "status" {
		s.mu.RLock()
		hb := s.heartbeat
		s.mu.RUnlock()
		if hb == nil {
			s.show(ctx, "No heartbeat set for this session. Usage: `/heartbeat every <interval> <prompt>`")
			return nil
		}
		s.show(ctx, fmt.Sprintf("Heartbeat [%s]: every %s (fired %d time(s)) — %q",
			hb.status, FormatCompactInterval(hb.intervalSeconds), hb.fireCount, hb.prompt))
		return nil
	}

	switch low {
	case "pause":
		s.mu.Lock()
		if s.heartbeat == nil {
			s.mu.Unlock()
			s.show(ctx, "No heartbeat set to pause.")
			return nil
		}
		s.heartbeat.status = "paused"
		s.stopHeartbeatLocked()
		p := s.heartbeat.prompt
		s.mu.Unlock()
		s.show(ctx, fmt.Sprintf("Heartbeat paused: %q", p))
		return nil

	case "resume":
		s.mu.Lock()
		if s.heartbeat == nil {
			s.mu.Unlock()
			s.show(ctx, "No heartbeat set to resume.")
			return nil
		}
		s.heartbeat.status = "active"
		interval := s.heartbeat.intervalSeconds
		p := s.heartbeat.prompt
		s.startHeartbeatLoopLocked(ctx)
		s.mu.Unlock()
		s.show(ctx, fmt.Sprintf("Heartbeat resumed (every %s): %q", FormatCompactInterval(interval), p))
		return nil

	case "clear", "stop", "off":
		s.mu.Lock()
		if s.heartbeat == nil {
			s.mu.Unlock()
			s.show(ctx, "No heartbeat set.")
			return nil
		}
		s.stopHeartbeatLocked()
		s.heartbeat = nil
		s.mu.Unlock()
		s.show(ctx, "Heartbeat cleared.")
		return nil
	}

	// Set: `every <interval> <prompt>` or `<interval> <prompt>`.
	tokens := strings.Fields(raw)
	var interval int
	var ok bool
	var prompt string
	if len(tokens) >= 2 && strings.EqualFold(tokens[0], "every") {
		interval, ok = ParseHeartbeatInterval("every " + tokens[1])
		if len(tokens) > 2 {
			prompt = strings.TrimSpace(strings.Join(tokens[2:], " "))
		}
	} else if len(tokens) >= 1 {
		interval, ok = ParseHeartbeatInterval(tokens[0])
		if ok && interval > 0 && len(tokens) > 1 {
			prompt = strings.TrimSpace(strings.Join(tokens[1:], " "))
		}
	}
	if !ok {
		s.show(ctx, "Usage: /heartbeat [every <interval> <prompt> | status | pause | resume | clear]")
		return nil
	}
	if interval < 0 {
		s.show(ctx, fmt.Sprintf("Heartbeat interval must be at least %ds.", minHeartbeatIntervalSeconds))
		return nil
	}
	if prompt == "" {
		s.show(ctx, "Heartbeat requires a prompt: `/heartbeat every <interval> <prompt>`")
		return nil
	}

	s.mu.Lock()
	s.stopHeartbeatLocked()
	s.heartbeat = &heartbeatState{
		prompt:          prompt,
		intervalSeconds: interval,
		status:          "active",
		createdAt:       time.Now(),
	}
	s.startHeartbeatLoopLocked(ctx)
	s.mu.Unlock()

	s.show(ctx, fmt.Sprintf("Heartbeat set (every %s): %q\n  Session-scoped and in-process; use `hermes cron` for durable schedules.",
		FormatCompactInterval(interval), prompt))
	return nil
}

// ── /loop & /proactive ───────────────────────────────────────────────────────

const (
	defaultLoopMinIntervalSeconds = 30
	defaultLoopMaxTicks           = 100
	defaultLoopSelfPacedSeconds   = 60
)

var loopIntervalTokenRe = regexp.MustCompile(`(?i)^(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?$`)

// ParseLoopIntervalToken parses "30s" / "5m" / "2h" / "1h30m" into seconds.
func ParseLoopIntervalToken(token string) (int, bool) {
	t := strings.TrimSpace(token)
	if t == "" {
		return 0, false
	}
	m := loopIntervalTokenRe.FindStringSubmatch(t)
	if len(m) != 4 || (m[1] == "" && m[2] == "" && m[3] == "") {
		return 0, false
	}
	h, _ := strconv.Atoi(m[1])
	min, _ := strconv.Atoi(m[2])
	sec, _ := strconv.Atoi(m[3])
	total := h*3600 + min*60 + sec
	if total <= 0 {
		return 0, false
	}
	return total, true
}

// LoopSpec holds parsed /loop arguments.
type LoopSpec struct {
	IntervalSeconds int // 0 = self-paced
	Prompt          string
	Times           int
	Until           string
}

var (
	loopTimesRe = regexp.MustCompile(`\s--times\s+(\S+)`)
	loopUntilRe = regexp.MustCompile(`(?s)\s--until\s+(.+)$`)
)

// ParseLoopArgs matches upstream hermes_cli/loops.py:parse_loop_args.
func ParseLoopArgs(text string) (LoopSpec, error) {
	raw := strings.TrimSpace(text)
	if raw == "" {
		return LoopSpec{}, fmt.Errorf("empty")
	}
	var spec LoopSpec
	if m := loopTimesRe.FindStringSubmatchIndex(raw); m != nil {
		val := raw[m[2]:m[3]]
		n, err := strconv.Atoi(val)
		if err != nil || n < 1 {
			return LoopSpec{}, fmt.Errorf("--times expects a positive integer, got %q", val)
		}
		spec.Times = n
		raw = strings.TrimSpace(raw[:m[0]] + raw[m[1]:])
	}
	if m := loopUntilRe.FindStringSubmatchIndex(raw); m != nil {
		spec.Until = strings.TrimSpace(raw[m[2]:m[3]])
		raw = strings.TrimSpace(raw[:m[0]])
	}

	parts := strings.SplitN(raw, " ", 2)
	if len(parts) == 2 && strings.EqualFold(parts[0], "every") {
		raw = strings.TrimSpace(parts[1])
		parts = strings.SplitN(raw, " ", 2)
	}
	if len(parts) >= 1 {
		if sec, ok := ParseLoopIntervalToken(parts[0]); ok {
			spec.IntervalSeconds = sec
			if len(parts) > 1 {
				raw = strings.TrimSpace(parts[1])
			} else {
				raw = ""
			}
		}
	}
	if raw == "" {
		return LoopSpec{}, fmt.Errorf("missing prompt (usage: /loop [interval] <prompt>)")
	}
	spec.Prompt = raw
	return spec, nil
}

type loopState struct {
	spec      LoopSpec
	status    string // "active", "paused"
	ticks     int
	createdAt time.Time
	stopCh    chan struct{}
	mu        sync.Mutex
}

func (s *state) stopLoopLocked() {
	if s.loop != nil && s.loop.stopCh != nil {
		close(s.loop.stopCh)
		s.loop.stopCh = nil
	}
}

func (s *state) startLoopTickerLocked(ctx sdk.Context) {
	if s.loop == nil || s.loop.status != "active" {
		return
	}
	if s.loop.stopCh != nil {
		close(s.loop.stopCh)
	}
	stopCh := make(chan struct{})
	s.loop.stopCh = stopCh
	sec := s.loop.spec.IntervalSeconds
	if sec <= 0 {
		sec = defaultLoopSelfPacedSeconds
	}
	go func() {
		ticker := time.NewTicker(time.Duration(sec) * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stopCh:
				return
			case <-ticker.C:
				s.mu.Lock()
				lp := s.loop
				if lp == nil || lp.status != "active" || s.busy {
					s.mu.Unlock()
					continue
				}
				lp.ticks++
				tick := lp.ticks
				maxTicks := lp.spec.Times
				if maxTicks == 0 {
					maxTicks = defaultLoopMaxTicks
				}
				cadence := " (self-paced)"
				if lp.spec.IntervalSeconds > 0 {
					cadence = fmt.Sprintf(" (every %s)", FormatCompactInterval(lp.spec.IntervalSeconds))
				}
				var msg string
				if lp.spec.Until != "" {
					msg = fmt.Sprintf("[/loop wakeup #%d%s]\nRecurring task: %s\n\nStop condition: %s\n\nIf the stop condition is met, end your reply with LOOP_COMPLETE on its own line.",
						tick, cadence, lp.spec.Prompt, lp.spec.Until)
				} else {
					msg = fmt.Sprintf("[/loop wakeup #%d%s]\nRecurring task: %s\n\nIf the task is now complete, end your reply with LOOP_COMPLETE on its own line.",
						tick, cadence, lp.spec.Prompt)
				}
				reachedLimit := maxTicks > 0 && tick >= maxTicks
				if reachedLimit {
					lp.status = "paused"
					close(lp.stopCh)
					lp.stopCh = nil
				}
				s.mu.Unlock()
				_ = ctx.SendUserMessage(msg, "")
				if reachedLimit {
					return
				}
			}
		}
	}()
}

func (s *state) cmdLoop(ctx sdk.Context, args string) error {
	raw := strings.TrimSpace(args)
	low := strings.ToLower(raw)

	if raw == "" || low == "status" {
		s.mu.RLock()
		lp := s.loop
		s.mu.RUnlock()
		if lp == nil {
			s.show(ctx, "No active /loop. Usage: `/loop [interval] <prompt> [--times N] [--until <condition>] | status | pause | resume | stop`")
			return nil
		}
		cadence := "self-paced"
		if lp.spec.IntervalSeconds > 0 {
			cadence = "every " + FormatCompactInterval(lp.spec.IntervalSeconds)
		}
		extra := ""
		if lp.spec.Times > 0 {
			extra += fmt.Sprintf(" · limit %d", lp.spec.Times)
		}
		if lp.spec.Until != "" {
			extra += fmt.Sprintf(" · until %q", lp.spec.Until)
		}
		s.show(ctx, fmt.Sprintf("Loop [%s]: %s · ticks=%d%s — %q", lp.status, cadence, lp.ticks, extra, lp.spec.Prompt))
		return nil
	}

	switch low {
	case "pause":
		s.mu.Lock()
		if s.loop == nil {
			s.mu.Unlock()
			s.show(ctx, "No active /loop to pause.")
			return nil
		}
		s.loop.status = "paused"
		s.stopLoopLocked()
		s.mu.Unlock()
		s.show(ctx, "Loop paused.")
		return nil

	case "resume":
		s.mu.Lock()
		if s.loop == nil {
			s.mu.Unlock()
			s.show(ctx, "No /loop to resume.")
			return nil
		}
		s.loop.status = "active"
		s.startLoopTickerLocked(ctx)
		s.mu.Unlock()
		s.show(ctx, "Loop resumed.")
		return nil

	case "stop", "clear", "off":
		s.mu.Lock()
		if s.loop == nil {
			s.mu.Unlock()
			s.show(ctx, "No active /loop.")
			return nil
		}
		s.stopLoopLocked()
		s.loop = nil
		s.mu.Unlock()
		s.show(ctx, "Loop stopped.")
		return nil
	}

	spec, err := ParseLoopArgs(raw)
	if err != nil {
		s.show(ctx, fmt.Sprintf("Invalid /loop arguments: %v\nUsage: /loop [interval] <prompt> [--times N] [--until <condition>] | status | pause | resume | stop", err))
		return nil
	}
	if spec.IntervalSeconds > 0 && spec.IntervalSeconds < defaultLoopMinIntervalSeconds {
		s.show(ctx, fmt.Sprintf("Loop interval must be at least %ds (got %ds).", defaultLoopMinIntervalSeconds, spec.IntervalSeconds))
		return nil
	}

	s.mu.Lock()
	s.stopLoopLocked()
	s.loop = &loopState{
		spec:      spec,
		status:    "active",
		createdAt: time.Now(),
	}
	s.startLoopTickerLocked(ctx)
	s.mu.Unlock()

	cadence := "self-paced"
	if spec.IntervalSeconds > 0 {
		cadence = "every " + FormatCompactInterval(spec.IntervalSeconds)
	}
	s.show(ctx, fmt.Sprintf("Started /loop (%s): %q", cadence, spec.Prompt))
	return nil
}

// ── /statusbar & /sb ─────────────────────────────────────────────────────────

func (s *state) cmdStatusbar(ctx sdk.Context, args string) error {
	arg := strings.ToLower(strings.TrimSpace(args))
	s.mu.Lock()
	hidden := s.statusbarHidden
	pos := s.statusbarPosition
	if pos == "" {
		if hidden {
			pos = "off"
		} else {
			pos = "top"
		}
	}
	switch arg {
	case "on", "show", "enable", "true", "1", "top":
		hidden = false
		pos = "top"
	case "bottom":
		hidden = false
		pos = "bottom"
	case "off", "hide", "disable", "false", "0":
		hidden = true
		pos = "off"
	case "status":
		// inspect only
	default:
		hidden = !hidden
		if hidden {
			pos = "off"
		} else {
			pos = "top"
		}
	}
	s.statusbarHidden = hidden
	s.statusbarPosition = pos
	s.mu.Unlock()

	s.syncChromeStateWidget(ctx)
	if hidden {
		ctx.ClearStatus("hermes")
		_ = ctx.SetFooter(nil)
		s.show(ctx, "Status bar: hidden")
	} else {
		s.updateStatusBar(ctx)
		s.installFooterRenderer(ctx)
		s.show(ctx, "Status bar: shown")
	}
	return nil
}
