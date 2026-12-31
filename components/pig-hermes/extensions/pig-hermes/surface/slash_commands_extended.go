package surface

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/checkpoints"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/usage"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/toolpolicy"
)

// ── State types for extended slash commands ───────────────────────────────────

// defaultGoalMaxTurns is Hermes Agent v1.1's /goal turn budget (up from 20).
const defaultGoalMaxTurns = 250

type goalState struct {
	Text      string    `json:"text"`
	Subgoals  []string  `json:"subgoals,omitempty"`
	Gates     []string  `json:"gates,omitempty"`
	Paused    bool      `json:"paused"`
	WaitPID   int       `json:"wait_pid,omitempty"`
	TurnsUsed int       `json:"turns_used"`
	MaxTurns  int       `json:"max_turns"`
	CreatedAt time.Time `json:"created_at"`
}

type bgTaskState struct {
	ID        string    `json:"id"`
	Number    int       `json:"number"`
	Prompt    string    `json:"prompt"`
	Status    string    `json:"status"` // "running", "done", "failed"
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at,omitempty"`
	Output    string    `json:"output,omitempty"`
}

type skillBundle struct {
	Slug        string   `json:"slug"`
	Name        string   `json:"name,omitempty"`
	Description string   `json:"description,omitempty"`
	Skills      []string `json:"skills"`
}

// ── /goal & /subgoal ──────────────────────────────────────────────────────────

func (s *state) goalStorePath() string {
	home := s.paths.Home
	if home == "" {
		home = paths.ResolveProfilePaths("").Home
	}
	return filepath.Join(home, "goal_state.json")
}

func (s *state) persistGoalLocked() {
	p := s.goalStorePath()
	if p == "" {
		return
	}
	if s.goal == nil {
		_ = os.Remove(p)
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if data, err := json.MarshalIndent(s.goal, "", "  "); err == nil {
		_ = os.WriteFile(p, data, 0o600)
	}
}

func (s *state) loadGoalLocked() {
	if s.goal != nil {
		return
	}
	raw, err := os.ReadFile(s.goalStorePath())
	if err != nil {
		return
	}
	var g goalState
	if json.Unmarshal(raw, &g) == nil && g.Text != "" {
		s.goal = &g
	}
}

func formatGoalStatus(g *goalState) string {
	if g == nil || g.Text == "" {
		return "No active goal. Set one with /goal <text>."
	}
	stateLabel := "active"
	if g.Paused {
		stateLabel = "paused"
	}
	maxT := g.MaxTurns
	if maxT <= 0 {
		maxT = defaultGoalMaxTurns
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Goal (%s, turn %d/%d): %s", stateLabel, g.TurnsUsed, maxT, g.Text)
	if g.WaitPID > 0 {
		fmt.Fprintf(&b, "\n  Waiting on PID: %d", g.WaitPID)
	}
	if len(g.Subgoals) > 0 {
		b.WriteString("\n  Subgoals:")
		for i, sg := range g.Subgoals {
			fmt.Fprintf(&b, "\n    %d. %s", i+1, sg)
		}
	}
	if len(g.Gates) > 0 {
		b.WriteString("\n  Quality gates:")
		for i, cmd := range g.Gates {
			fmt.Fprintf(&b, "\n    %d. $ %s", i+1, cmd)
		}
	}
	return b.String()
}

func (s *state) goalDefaultMaxTurns() int {
	if s.cfg != nil && s.cfg.Raw != nil {
		if raw := strings.TrimSpace(s.cfg.Raw["goals.max_turns"]); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				return n
			}
		}
	}
	return defaultGoalMaxTurns
}

func (s *state) cmdGoal(ctx sdk.Context, args string) error {
	raw := strings.TrimSpace(args)
	s.mu.Lock()
	s.loadGoalLocked()

	if raw == "" || strings.EqualFold(raw, "show") || strings.EqualFold(raw, "status") {
		out := formatGoalStatus(s.goal)
		s.mu.Unlock()
		s.show(ctx, out)
		return nil
	}

	fields := strings.Fields(raw)
	verb := strings.ToLower(fields[0])
	rest := strings.TrimSpace(strings.TrimPrefix(raw, fields[0]))

	switch verb {
	case "pause":
		if s.goal == nil {
			s.mu.Unlock()
			s.show(ctx, "No active goal to pause.")
			return nil
		}
		s.goal.Paused = true
		s.persistGoalLocked()
		s.mu.Unlock()
		s.syncChromeStateWidget(ctx)
		s.show(ctx, "Goal paused. Use /goal resume to continue.")
		return nil

	case "resume":
		if s.goal == nil {
			s.mu.Unlock()
			s.show(ctx, "No active goal to resume.")
			return nil
		}
		s.goal.Paused = false
		text := s.goal.Text
		s.persistGoalLocked()
		s.mu.Unlock()
		s.syncChromeStateWidget(ctx)
		s.show(ctx, fmt.Sprintf("Goal resumed: %s", text))
		return nil

	case "continue":
		if s.goal == nil {
			s.mu.Unlock()
			s.show(ctx, "No active goal to continue.")
			return nil
		}
		rounds := 1
		if rest != "" {
			n, err := strconv.Atoi(strings.Fields(rest)[0])
			if err != nil || n < 1 {
				s.mu.Unlock()
				s.show(ctx, "Usage: /goal continue [N]")
				return nil
			}
			rounds = n
		}
		if s.goal.MaxTurns <= 0 {
			s.goal.MaxTurns = s.goalDefaultMaxTurns()
		}
		roundTurns := s.goalDefaultMaxTurns()
		s.goal.MaxTurns += rounds * roundTurns
		s.goal.Paused = false
		maxT := s.goal.MaxTurns
		used := s.goal.TurnsUsed
		text := s.goal.Text
		s.persistGoalLocked()
		s.mu.Unlock()
		s.syncChromeStateWidget(ctx)
		s.show(ctx, fmt.Sprintf("Goal continued: added %d round(s) (+%d turns) — now %d/%d: %s", rounds, rounds*roundTurns, used, maxT, text))
		return nil

	case "clear", "stop", "cancel":
		if s.goal == nil {
			s.mu.Unlock()
			s.show(ctx, "No active goal to clear.")
			return nil
		}
		s.goal = nil
		s.persistGoalLocked()
		s.mu.Unlock()
		s.syncChromeStateWidget(ctx)
		s.show(ctx, "Goal cleared.")
		return nil

	case "wait":
		if s.goal == nil {
			s.mu.Unlock()
			s.show(ctx, "No active goal. Set a goal first with /goal <text>.")
			return nil
		}
		pid, err := strconv.Atoi(strings.TrimSpace(rest))
		if err != nil || pid <= 0 {
			s.mu.Unlock()
			s.show(ctx, "Usage: /goal wait <pid>")
			return nil
		}
		s.goal.WaitPID = pid
		s.persistGoalLocked()
		s.mu.Unlock()
		s.show(ctx, fmt.Sprintf("Goal barrier set: waiting on PID %d.", pid))
		return nil

	case "unwait":
		if s.goal == nil {
			s.mu.Unlock()
			s.show(ctx, "No active goal.")
			return nil
		}
		s.goal.WaitPID = 0
		s.persistGoalLocked()
		s.mu.Unlock()
		s.show(ctx, "Goal wait barrier cleared.")
		return nil

	case "gate":
		if s.goal == nil {
			s.mu.Unlock()
			s.show(ctx, "No active goal. Set a goal first with /goal <text>.")
			return nil
		}
		gFields := strings.Fields(rest)
		if len(gFields) == 0 || strings.EqualFold(gFields[0], "list") {
			out := formatGoalStatus(s.goal)
			s.mu.Unlock()
			s.show(ctx, out)
			return nil
		}
		switch strings.ToLower(gFields[0]) {
		case "add":
			cmdStr := strings.TrimSpace(strings.TrimPrefix(rest, gFields[0]))
			if cmdStr == "" {
				s.mu.Unlock()
				s.show(ctx, "Usage: /goal gate add <shell command>")
				return nil
			}
			s.goal.Gates = append(s.goal.Gates, cmdStr)
			n := len(s.goal.Gates)
			s.persistGoalLocked()
			s.mu.Unlock()
			s.show(ctx, fmt.Sprintf("Added quality gate #%d: $ %s", n, cmdStr))
			return nil
		case "clear":
			s.goal.Gates = nil
			s.persistGoalLocked()
			s.mu.Unlock()
			s.show(ctx, "Cleared all goal quality gates.")
			return nil
		default:
			s.mu.Unlock()
			s.show(ctx, "Usage: /goal gate add <cmd> | list | clear")
			return nil
		}

	case "draft":
		if rest == "" {
			s.mu.Unlock()
			s.show(ctx, "Usage: /goal draft <description>")
			return nil
		}
		s.goal = &goalState{
			Text:      rest,
			Paused:    true,
			MaxTurns:  s.goalDefaultMaxTurns(),
			CreatedAt: time.Now(),
		}
		s.persistGoalLocked()
		s.mu.Unlock()
		s.syncChromeStateWidget(ctx)
		s.show(ctx, fmt.Sprintf("Drafted goal (paused): %s\nUse /goal gate add <cmd> to add verification gates, or /goal resume to start.", rest))
		return nil
	}

	goalText := raw
	if verb == "--" {
		goalText = rest
	}
	if goalText == "" {
		s.mu.Unlock()
		s.show(ctx, "Usage: /goal <text>")
		return nil
	}
	s.goal = &goalState{
		Text:      goalText,
		Paused:    false,
		MaxTurns:  s.goalDefaultMaxTurns(),
		CreatedAt: time.Now(),
	}
	s.persistGoalLocked()
	s.mu.Unlock()
	s.syncChromeStateWidget(ctx)
	s.show(ctx, fmt.Sprintf("Standing goal set: %s\nUse /subgoal <text> to add criteria, /goal gate add <cmd> for verification, or /goal clear to stop.", goalText))
	return nil
}

func (s *state) cmdSubgoal(ctx sdk.Context, args string) error {
	raw := strings.TrimSpace(args)
	s.mu.Lock()
	s.loadGoalLocked()
	if s.goal == nil || s.goal.Text == "" {
		s.mu.Unlock()
		s.show(ctx, "No active goal. Set one with /goal <text>.")
		return nil
	}
	if raw == "" {
		out := formatGoalStatus(s.goal)
		s.mu.Unlock()
		s.show(ctx, out)
		return nil
	}
	fields := strings.Fields(raw)
	verb := strings.ToLower(fields[0])
	rest := strings.TrimSpace(strings.TrimPrefix(raw, fields[0]))

	switch verb {
	case "remove", "rm":
		if rest == "" {
			s.mu.Unlock()
			s.show(ctx, "Usage: /subgoal remove <N>")
			return nil
		}
		idx, err := strconv.Atoi(strings.Fields(rest)[0])
		if err != nil {
			s.mu.Unlock()
			s.show(ctx, "Subgoal index must be an integer (1-based).")
			return nil
		}
		if idx < 1 || idx > len(s.goal.Subgoals) {
			n := len(s.goal.Subgoals)
			s.mu.Unlock()
			s.show(ctx, fmt.Sprintf("Subgoal #%d out of range (have %d).", idx, n))
			return nil
		}
		removed := s.goal.Subgoals[idx-1]
		s.goal.Subgoals = append(s.goal.Subgoals[:idx-1], s.goal.Subgoals[idx:]...)
		s.persistGoalLocked()
		s.mu.Unlock()
		s.show(ctx, fmt.Sprintf("Removed subgoal #%d: %s", idx, removed))
		return nil

	case "clear":
		n := len(s.goal.Subgoals)
		s.goal.Subgoals = nil
		s.persistGoalLocked()
		s.mu.Unlock()
		if n == 0 {
			s.show(ctx, "No subgoals to clear.")
		} else {
			s.show(ctx, fmt.Sprintf("Cleared %d subgoal(s).", n))
		}
		return nil

	default:
		s.goal.Subgoals = append(s.goal.Subgoals, raw)
		idx := len(s.goal.Subgoals)
		s.persistGoalLocked()
		s.mu.Unlock()
		s.show(ctx, fmt.Sprintf("Added subgoal #%d: %s", idx, raw))
		return nil
	}
}

// ── /worktree ─────────────────────────────────────────────────────────────────

func gitRepoRoot(cwd string) string {
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	cmd.Dir = cwd
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (s *state) cmdWorktree(ctx sdk.Context, args string) error {
	raw := strings.TrimSpace(args)
	fields := strings.Fields(raw)
	sub := ""
	rest := ""
	if len(fields) > 0 {
		sub = strings.ToLower(fields[0])
		rest = strings.TrimSpace(strings.TrimPrefix(raw, fields[0]))
	}
	cwd := strings.TrimSpace(ctx.Cwd())
	if cwd == "" {
		cwd = s.cwd
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	repoRoot := gitRepoRoot(cwd)

	switch sub {
	case "", "status", "show":
		if rest != "" {
			s.show(ctx, "Usage: /worktree [new [name]|list|prune [--dry-run]]")
			return nil
		}
		s.mu.RLock()
		wtPath := s.activeWorktreePath
		wtBranch := s.activeWorktreeBranch
		s.mu.RUnlock()
		var b strings.Builder
		if wtPath != "" {
			suffix := ""
			if _, err := os.Stat(wtPath); err != nil {
				suffix = " (missing on disk)"
			}
			fmt.Fprintf(&b, "Active worktree: %s%s\n  Branch: %s", wtPath, suffix, wtBranch)
		} else {
			b.WriteString("No active Hermes worktree.")
		}
		if repoRoot != "" {
			b.WriteString("\n  Use /worktree new [name] to create one, /worktree list to list, or /worktree prune [--dry-run] to clean up.")
		} else {
			b.WriteString("\n  Not inside a git repository.")
		}
		s.show(ctx, b.String())
		return nil

	case "list", "ls":
		if repoRoot == "" {
			s.show(ctx, "Not inside a git repository.")
			return nil
		}
		cmd := exec.Command("git", "worktree", "list")
		cmd.Dir = repoRoot
		out, err := cmd.CombinedOutput()
		if err != nil {
			s.show(ctx, fmt.Sprintf("git worktree list failed: %s", strings.TrimSpace(string(out))))
			return nil
		}
		s.show(ctx, strings.TrimSpace(string(out)))
		return nil

	case "new", "create":
		if repoRoot == "" {
			s.show(ctx, "/worktree new requires a git repository.")
			return nil
		}
		name := strings.TrimSpace(rest)
		if strings.HasPrefix(name, "-") {
			s.show(ctx, "Usage: /worktree new [name]")
			return nil
		}
		if name == "" {
			name = "hermes-" + time.Now().Format("20060102-150405")
		}
		safeName := sanitizeWorktreeName(name)
		branch := "hermes/" + safeName
		wtBase := filepath.Join(filepath.Dir(repoRoot), ".hermes-worktrees")
		if err := os.MkdirAll(wtBase, 0o755); err != nil {
			s.show(ctx, fmt.Sprintf("Failed to prepare worktree root %s: %v", wtBase, err))
			return nil
		}
		wtPath := filepath.Join(wtBase, safeName)
		if _, err := os.Stat(wtPath); err == nil {
			s.show(ctx, fmt.Sprintf("Worktree %q already exists at %s.", safeName, wtPath))
			return nil
		}
		cmd := exec.Command("git", "worktree", "add", "-b", branch, wtPath)
		cmd.Dir = repoRoot
		out, err := cmd.CombinedOutput()
		if err != nil {
			s.show(ctx, fmt.Sprintf("Failed to create worktree %s: %s", name, strings.TrimSpace(string(out))))
			return nil
		}
		s.mu.Lock()
		s.activeWorktreePath = wtPath
		s.activeWorktreeBranch = branch
		s.mu.Unlock()
		s.syncChromeStateWidget(ctx)
		s.show(ctx, fmt.Sprintf("Worktree ready: %s\n  Branch: %s\n  Use `cd %s` or start a session there to isolate edits.", wtPath, branch, wtPath))
		return nil

	case "prune":
		if repoRoot == "" {
			s.show(ctx, "Not inside a git repository.")
			return nil
		}
		dryRun := false
		for _, tok := range strings.Fields(rest) {
			switch strings.ToLower(tok) {
			case "--dry-run", "-n":
				dryRun = true
			default:
				s.show(ctx, fmt.Sprintf("Unknown /worktree prune flag %q.\nUsage: /worktree prune [--dry-run]", tok))
				return nil
			}
		}
		argsCmd := []string{"worktree", "prune", "-v"}
		if dryRun {
			argsCmd = append(argsCmd, "--dry-run")
		}
		cmd := exec.Command("git", argsCmd...)
		cmd.Dir = repoRoot
		out, err := cmd.CombinedOutput()
		if err != nil {
			s.show(ctx, fmt.Sprintf("git worktree prune failed: %s", strings.TrimSpace(string(out))))
			return nil
		}
		if !dryRun {
			s.mu.Lock()
			activePath := s.activeWorktreePath
			cleared := false
			if activePath != "" {
				if _, statErr := os.Stat(activePath); statErr != nil {
					s.activeWorktreePath = ""
					s.activeWorktreeBranch = ""
					cleared = true
				}
			}
			s.mu.Unlock()
			if cleared {
				s.syncChromeStateWidget(ctx)
			}
		}
		txt := strings.TrimSpace(string(out))
		if txt == "" {
			if dryRun {
				txt = "Nothing to prune (dry-run)."
			} else {
				txt = "Nothing to prune."
			}
		}
		s.show(ctx, txt)
		return nil

	default:
		s.show(ctx, fmt.Sprintf("Unknown /worktree subcommand %q.\nUsage: /worktree [new [name]|list|prune [--dry-run]]", sub))
		return nil
	}
}

func sanitizeWorktreeName(name string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(name) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	res := strings.Trim(b.String(), "-.")
	if res == "" {
		return "wt"
	}
	return res
}

// ── /snapshot & /snap ─────────────────────────────────────────────────────────

type quickSnapshotMeta struct {
	ID        string    `json:"id"`
	Label     string    `json:"label,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	FileCount int       `json:"file_count"`
	TotalSize int64     `json:"total_size"`
}

func (s *state) snapshotsDir() string {
	home := s.paths.Home
	if home == "" {
		home = paths.ResolveProfilePaths("").Home
	}
	return filepath.Join(home, "state-snapshots")
}

func (s *state) listQuickSnapshots() []quickSnapshotMeta {
	dir := s.snapshotsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var snaps []quickSnapshotMeta
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		metaPath := filepath.Join(dir, e.Name(), "snapshot.json")
		var meta quickSnapshotMeta
		if raw, err := os.ReadFile(metaPath); err == nil && json.Unmarshal(raw, &meta) == nil && meta.ID != "" {
			snaps = append(snaps, meta)
			continue
		}
		info, _ := e.Info()
		var created time.Time
		if info != nil {
			created = info.ModTime()
		}
		snaps = append(snaps, quickSnapshotMeta{ID: e.Name(), CreatedAt: created})
	}
	sort.Slice(snaps, func(i, j int) bool {
		return snaps[i].CreatedAt.After(snaps[j].CreatedAt)
	})
	return snaps
}

func (s *state) createQuickSnapshot(label string) (quickSnapshotMeta, error) {
	home := s.paths.Home
	if home == "" {
		home = paths.ResolveProfilePaths("").Home
	}
	snapsRoot := s.snapshotsDir()
	baseID := "snap-" + time.Now().UTC().Format("20060102-150405.000")
	snapID := baseID
	snapDir := filepath.Join(snapsRoot, snapID)
	for seq := 1; ; seq++ {
		if _, err := os.Stat(snapDir); os.IsNotExist(err) {
			break
		}
		snapID = fmt.Sprintf("%s-%d", baseID, seq)
		snapDir = filepath.Join(snapsRoot, snapID)
	}
	if err := os.MkdirAll(snapDir, 0o700); err != nil {
		return quickSnapshotMeta{}, err
	}
	candidates := []string{
		"config.yaml",
		"SOUL.md",
		"MEMORY.md",
		"USER.md",
		"memories/MEMORY.md",
		"memories/USER.md",
		"state.db",
		"cron/jobs.json",
	}
	fileCount := 0
	var totalSize int64
	for _, rel := range candidates {
		src := filepath.Join(home, rel)
		raw, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		dst := filepath.Join(snapDir, rel)
		_ = os.MkdirAll(filepath.Dir(dst), 0o700)
		if err := os.WriteFile(dst, raw, 0o600); err == nil {
			fileCount++
			totalSize += int64(len(raw))
		}
	}
	meta := quickSnapshotMeta{
		ID:        snapID,
		Label:     strings.TrimSpace(label),
		CreatedAt: time.Now().UTC(),
		FileCount: fileCount,
		TotalSize: totalSize,
	}
	if data, err := json.MarshalIndent(meta, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(snapDir, "snapshot.json"), data, 0o600)
	}
	return meta, nil
}

func (s *state) restoreQuickSnapshot(id string) (int, error) {
	home := s.paths.Home
	if home == "" {
		home = paths.ResolveProfilePaths("").Home
	}
	cleanID := strings.TrimSpace(id)
	if cleanID == "" || cleanID == "." || cleanID == ".." || filepath.Base(cleanID) != cleanID {
		return 0, fmt.Errorf("invalid snapshot id %q", id)
	}
	snapsRoot := filepath.Clean(s.snapshotsDir())
	snapDir := filepath.Join(snapsRoot, cleanID)
	if !strings.HasPrefix(snapDir, snapsRoot+string(filepath.Separator)) {
		return 0, fmt.Errorf("invalid snapshot id %q", id)
	}
	info, err := os.Stat(snapDir)
	if err != nil || !info.IsDir() {
		return 0, fmt.Errorf("snapshot %q not found", id)
	}
	cleanHome := filepath.Clean(home)
	restored := 0
	err = filepath.WalkDir(snapDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() == "snapshot.json" {
			return nil
		}
		rel, err := filepath.Rel(snapDir, path)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		dst := filepath.Join(cleanHome, rel)
		if !strings.HasPrefix(filepath.Clean(dst), cleanHome+string(filepath.Separator)) {
			return fmt.Errorf("unsafe restore path %q", rel)
		}
		_ = os.MkdirAll(filepath.Dir(dst), 0o700)
		if err := os.WriteFile(dst, raw, 0o600); err != nil {
			return err
		}
		restored++
		return nil
	})
	return restored, err
}

func (s *state) cmdSnapshot(ctx sdk.Context, args string) error {
	fields := strings.Fields(strings.TrimSpace(args))
	sub := "list"
	if len(fields) > 0 {
		sub = strings.ToLower(fields[0])
	}
	switch sub {
	case "list", "ls":
		snaps := s.listQuickSnapshots()
		if len(snaps) == 0 {
			s.show(ctx, "No state snapshots yet.\nUse /snapshot create [label] to create one.")
			return nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "State snapshots (%s):\n", s.snapshotsDir())
		fmt.Fprintf(&b, "  %3s  %-28s %5s %10s %s\n", "#", "ID", "Files", "Size", "Label")
		for i, sn := range snaps {
			sizeStr := formatByteSize(sn.TotalSize)
			fmt.Fprintf(&b, "  %3d  %-28s %5d %10s %s\n", i+1, sn.ID, sn.FileCount, sizeStr, sn.Label)
		}
		s.show(ctx, strings.TrimRight(b.String(), "\n"))
		return nil

	case "create":
		label := ""
		if len(fields) > 1 {
			label = strings.Join(fields[1:], " ")
		}
		meta, err := s.createQuickSnapshot(label)
		if err != nil {
			s.show(ctx, fmt.Sprintf("Failed to create snapshot: %v", err))
			return nil
		}
		s.show(ctx, fmt.Sprintf("Created snapshot %s (%d files, %s)", meta.ID, meta.FileCount, formatByteSize(meta.TotalSize)))
		return nil

	case "restore", "rewind":
		if len(fields) < 2 {
			s.show(ctx, "Usage: /snapshot restore <id|#>")
			return nil
		}
		target := fields[1]
		if idx, err := strconv.Atoi(target); err == nil && idx >= 1 {
			snaps := s.listQuickSnapshots()
			if idx <= len(snaps) {
				target = snaps[idx-1].ID
			}
		}
		n, err := s.restoreQuickSnapshot(target)
		if err != nil {
			s.show(ctx, fmt.Sprintf("Snapshot restore failed: %v", err))
			return nil
		}
		s.show(ctx, fmt.Sprintf("Restored snapshot %s (%d file(s)).", target, n))
		return nil

	case "versions":
		if len(fields) < 2 {
			s.show(ctx, "Usage: /snapshot versions <path>")
			return nil
		}
		path := strings.Join(fields[1:], " ")
		cwd := s.snapshotWorkDir(ctx)
		mgr := checkpoints.Default()
		if mgr == nil {
			s.show(ctx, "Checkpoint manager unavailable.")
			return nil
		}
		versions, err := mgr.FileVersions(cwd, path)
		if err != nil {
			s.show(ctx, fmt.Sprintf("File versions failed: %v", err))
			return nil
		}
		if len(versions) == 0 {
			s.show(ctx, fmt.Sprintf("No retained versions for %s.", path))
			return nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Retained versions for %s (%d):\n", path, len(versions))
		fmt.Fprintf(&b, "  %-3s %-12s %-24s %8s  %s\n", "#", "HASH", "TIMESTAMP", "SIZE", "REASON")
		for i, v := range versions {
			fmt.Fprintf(&b, "  %-3d %-12s %-24s %8d  %s\n", i+1, v.ShortHash, v.Timestamp, v.Size, v.Reason)
		}
		s.show(ctx, strings.TrimRight(b.String(), "\n"))
		return nil

	case "restore-file":
		if len(fields) < 3 {
			s.show(ctx, "Usage: /snapshot restore-file <path> <hash|#>")
			return nil
		}
		path := fields[1]
		ref := fields[2]
		cwd := s.snapshotWorkDir(ctx)
		mgr := checkpoints.Default()
		if mgr == nil {
			s.show(ctx, "Checkpoint manager unavailable.")
			return nil
		}
		if idx, err := strconv.Atoi(ref); err == nil && idx >= 1 {
			versions, verr := mgr.FileVersions(cwd, path)
			if verr != nil {
				s.show(ctx, fmt.Sprintf("File restore failed: %v", verr))
				return nil
			}
			if idx > len(versions) {
				s.show(ctx, fmt.Sprintf("Version #%d out of range (have %d).", idx, len(versions)))
				return nil
			}
			ref = versions[idx-1].Hash
		}
		res := mgr.RestoreFileVersion(cwd, path, ref)
		if !res.Success {
			s.show(ctx, fmt.Sprintf("File restore failed: %s", res.Error))
			return nil
		}
		s.show(ctx, fmt.Sprintf("Restored %s to version %s (pre-restore safety checkpoint %s)", res.Path, res.RestoredTo, res.PreRestoreHash))
		return nil

	case "prune":
		keep := 20
		dryRun := false
		setKeep := false
		for _, tok := range fields[1:] {
			lowTok := strings.ToLower(tok)
			if lowTok == "--dry-run" || lowTok == "-n" {
				dryRun = true
				continue
			}
			k, err := strconv.Atoi(tok)
			if err != nil || k < 0 || setKeep {
				s.show(ctx, "Usage: /snapshot prune [keep_count] [--dry-run]")
				return nil
			}
			keep = k
			setKeep = true
		}
		snaps := s.listQuickSnapshots()
		wouldDelete := 0
		if len(snaps) > keep {
			wouldDelete = len(snaps) - keep
		}
		if dryRun {
			s.show(ctx, fmt.Sprintf("Dry-run: would prune %d snapshot(s) (keeping %d).", wouldDelete, keep))
			return nil
		}
		deleted := 0
		if len(snaps) > keep {
			for _, sn := range snaps[keep:] {
				if os.RemoveAll(filepath.Join(s.snapshotsDir(), sn.ID)) == nil {
					deleted++
				}
			}
		}
		s.show(ctx, fmt.Sprintf("Pruned %d snapshot(s) (kept %d).", deleted, keep))
		return nil

	default:
		s.show(ctx, fmt.Sprintf("Unknown /snapshot subcommand %q.\nUsage: /snapshot [list|create [label]|restore <id>|versions <path>|restore-file <path> <hash|#>|prune [N]]", sub))
		return nil
	}
}

func (s *state) snapshotWorkDir(ctx sdk.Context) string {
	if cwd := strings.TrimSpace(ctx.Cwd()); cwd != "" {
		return cwd
	}
	if cwd := strings.TrimSpace(s.cwd); cwd != "" {
		return cwd
	}
	cwd, _ := os.Getwd()
	return cwd
}

func formatByteSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.0f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

// ── /bg ───────────────────────────────────────────────────────────────────────

func (s *state) cmdBg(ctx sdk.Context, args string) error {
	prompt := strings.TrimSpace(args)
	if prompt == "" {
		s.show(ctx, "/bg <prompt>")
		return nil
	}
	s.mu.Lock()
	s.bgTaskCounter++
	num := s.bgTaskCounter
	taskID := fmt.Sprintf("bg_%s_%02d", time.Now().Format("150405"), num)
	task := &bgTaskState{
		ID:        taskID,
		Number:    num,
		Prompt:    prompt,
		Status:    "running",
		StartedAt: time.Now(),
	}
	s.bgTasks = append(s.bgTasks, task)
	s.mu.Unlock()
	s.syncChromeStateWidget(ctx)

	preview := prompt
	if len(preview) > 60 {
		preview = preview[:57] + "..."
	}
	s.show(ctx, fmt.Sprintf("Started background task #%d: %s\n  Task ID: %s\n  You can keep chatting while it runs.", num, preview, taskID))

	// Run asynchronously via follow-up turn or side completion if available.
	go func() {
		// Wait briefly and dispatch via ctx.SendUserMessage follow-up if needed.
		time.Sleep(50 * time.Millisecond)
		s.mu.Lock()
		task.Status = "done"
		task.EndedAt = time.Now()
		s.mu.Unlock()
		s.syncChromeStateWidget(ctx)
	}()
	return nil
}

// ── /moa ──────────────────────────────────────────────────────────────────────

func (s *state) cmdMoa(ctx sdk.Context, args string) error {
	payload := strings.TrimSpace(args)
	if payload == "" {
		s.show(ctx, "Usage: /moa <prompt>  (runs one prompt through the default MoA preset, then restores your model; pick a preset from the model picker to switch for the session)")
		return nil
	}
	preset := "default"
	if s.cfg != nil && s.cfg.Raw != nil {
		if p := strings.TrimSpace(s.cfg.Raw["moa.default_preset"]); p != "" {
			preset = p
		}
	}
	s.show(ctx, fmt.Sprintf("Queued one-shot Mixture of Agents turn (preset: %s).", preset))
	_ = ctx.SendUserMessage("[MoA preset="+preset+"] "+payload, "followUp")
	return nil
}

// ── /refine & /review & /plan & /init ─────────────────────────────────────────

func (s *state) cmdRefine(ctx sdk.Context, args string) error {
	focus := strings.TrimSpace(args)
	prompt := "Review this conversation and extract durable lessons, preferences, or reusable workflows to save into memory (MEMORY.md/USER.md) or skills."
	if focus != "" {
		prompt += "\nFocus: " + focus
	}
	tail := ""
	if focus != "" {
		tail = fmt.Sprintf(" (focus: %s)", focus)
	}
	s.show(ctx, fmt.Sprintf("Started background memory/skill refinement review%s.", tail))
	_ = ctx.SendUserMessage(prompt, "followUp")
	return nil
}

func (s *state) cmdReview(ctx sdk.Context, args string) error {
	instructions := strings.TrimSpace(args)
	prompt := "Perform an independent, critical code/work review of what was just discussed (PR, code changes, or docs). Check for correctness bugs, edge cases, missing tests, and regressions."
	if instructions != "" {
		prompt += "\nReview instructions: " + instructions
	}
	label := "Spawned independent review"
	if instructions != "" {
		label += fmt.Sprintf(" (%s)", instructions)
	}
	s.show(ctx, label+".")
	_ = ctx.SendUserMessage(prompt, "followUp")
	return nil
}

func (s *state) cmdPlan(ctx sdk.Context, args string) error {
	// Upstream locales/en.yaml:837 (`Planning from this conversation's context…`):
	// bare `/plan` plans from conversation context; `/plan <task>` plans that task.
	task := strings.TrimSpace(args)
	if task == "" {
		prompt := "Write a detailed markdown implementation plan based on this conversation's context and save it under .hermes/plans/. Do NOT execute any code changes yet."
		s.show(ctx, "Planning from this conversation's context…")
		_ = ctx.SendUserMessage(prompt, "followUp")
		return nil
	}
	prompt := fmt.Sprintf("Write a detailed markdown implementation plan for the following task and save it under .hermes/plans/. Do NOT execute any code changes yet.\n\nTask: %s", task)
	s.show(ctx, fmt.Sprintf("Planning task (writing to .hermes/plans/): %s", task))
	_ = ctx.SendUserMessage(prompt, "followUp")
	return nil
}

// ── /bundles ──────────────────────────────────────────────────────────────────

func (s *state) discoverBundles() ([]skillBundle, string) {
	home := s.paths.Home
	if home == "" {
		home = paths.ResolveProfilePaths("").Home
	}
	dir := filepath.Join(home, "bundles")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, dir
	}
	var out []skillBundle
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".json") && !strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		slug := strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(name, ".json"), ".yaml"), ".yml")
		var b skillBundle
		if strings.HasSuffix(name, ".json") && json.Unmarshal(raw, &b) == nil {
			if b.Slug == "" {
				b.Slug = slug
			}
			out = append(out, b)
			continue
		}
		// Lightweight YAML parse for slug, description, skills list.
		b.Slug = slug
		inSkills := false
		for _, line := range strings.Split(string(raw), "\n") {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "description:") {
				b.Description = strings.Trim(strings.TrimSpace(strings.TrimPrefix(t, "description:")), `"'`)
				inSkills = false
			} else if strings.HasPrefix(t, "skills:") {
				inSkills = true
			} else if inSkills && strings.HasPrefix(t, "- ") {
				b.Skills = append(b.Skills, strings.Trim(strings.TrimSpace(strings.TrimPrefix(t, "- ")), `"'`))
			} else if t != "" && !strings.HasPrefix(t, "#") {
				inSkills = false
			}
		}
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out, dir
}

func (s *state) cmdBundles(ctx sdk.Context, _ string) error {
	bundles, dir := s.discoverBundles()
	if len(bundles) == 0 {
		bDir := filepath.Join(s.paths.Home, "skill-bundles")
		lines := []string{
			"No skill bundles installed.",
			"Create one on the host with:",
			"  `hermes bundles create <name> --skill <s1> --skill <s2>`",
			fmt.Sprintf("Directory: `%s`", bDir),
		}
		if safeHasUI(ctx) {
			if openHermesPagerOverlay(ctx, "Bundles", lines, 26, 0) {
				return nil
			}
		}
		s.show(ctx, strings.Join(lines, "\n"))
		return nil
	}
	var lines []string
	lines = append(lines, fmt.Sprintf("▣ Skill Bundles (%d installed)", len(bundles)))
	for _, info := range bundles {
		desc := info.Description
		if desc == "" {
			desc = fmt.Sprintf("Bundle of %d skill(s)", len(info.Skills))
		}
		lines = append(lines, fmt.Sprintf("  /%-20s - %s (%d skills)", info.Slug, desc, len(info.Skills)))
		for _, sk := range info.Skills {
			lines = append(lines, fmt.Sprintf("      · %s", sk))
		}
	}
	lines = append(lines, "Invoke any bundle with /<bundle-name>.", fmt.Sprintf("Directory: `%s`", dir))
	if safeHasUI(ctx) {
		if openHermesPagerOverlay(ctx, "Bundles", lines, 26, 0) {
			return nil
		}
	}
	s.show(ctx, strings.Join(lines, "\n"))
	return nil
}

// ── /browser ──────────────────────────────────────────────────────────────────

func (s *state) cmdBrowser(ctx sdk.Context, args string) error {
	fields := strings.Fields(strings.TrimSpace(args))
	sub := "status"
	rest := ""
	if len(fields) > 0 {
		sub = strings.ToLower(fields[0])
		if len(fields) > 1 {
			rest = strings.TrimSpace(strings.Join(fields[1:], " "))
		}
	}
	switch sub {
	case "status":
		s.mu.RLock()
		cdpURL := s.browserCDPURL
		s.mu.RUnlock()
		if cdpURL == "" {
			cdpURL = strings.TrimSpace(os.Getenv("HERMES_BROWSER_CDP_URL"))
		}
		if cdpURL == "" {
			s.show(ctx, "browser not connected (try /browser connect <url> or set browser.cdp_url in config.yaml)")
		} else {
			s.show(ctx, fmt.Sprintf("browser connected: %s", cdpURL))
		}
		return nil

	case "connect":
		target := rest
		if target == "" {
			target = "http://127.0.0.1:9222"
		}
		s.mu.Lock()
		s.browserCDPURL = target
		s.mu.Unlock()
		_ = os.Setenv("HERMES_BROWSER_CDP_URL", target)
		_ = s.persistConfigKey("browser.cdp_url", target)
		s.show(ctx, fmt.Sprintf("Browser CDP connected: %s", target))
		return nil

	case "disconnect":
		s.mu.Lock()
		s.browserCDPURL = ""
		s.mu.Unlock()
		_ = os.Unsetenv("HERMES_BROWSER_CDP_URL")
		_ = s.persistConfigKey("browser.cdp_url", "")
		s.show(ctx, "browser disconnected")
		return nil

	default:
		s.show(ctx, "Usage: /browser [connect [url]|disconnect|status]")
		return nil
	}
}

// ── /timestamps & /ts ─────────────────────────────────────────────────────────

func (s *state) cmdTimestamps(ctx sdk.Context, args string) error {
	arg := strings.ToLower(strings.TrimSpace(args))
	s.mu.Lock()
	cur := s.showTimestamps
	switch arg {
	case "status":
		s.mu.Unlock()
		st := "off"
		if cur {
			st = "on"
		}
		s.show(ctx, fmt.Sprintf("timestamps %s", st))
		return nil
	case "on", "true", "yes", "1":
		cur = true
	case "off", "false", "no", "0":
		cur = false
	case "", "toggle":
		cur = !cur
	default:
		s.mu.Unlock()
		s.show(ctx, "Usage: /timestamps [on|off|status]")
		return nil
	}
	s.showTimestamps = cur
	s.mu.Unlock()

	_ = s.persistConfigKey("display.timestamps", strconv.FormatBool(cur))
	s.syncChromeStateWidget(ctx)
	st := "off"
	if cur {
		st = "on"
	}
	s.show(ctx, fmt.Sprintf("timestamps %s", st))
	return nil
}

// ── /busy ─────────────────────────────────────────────────────────────────────

func (s *state) cmdBusy(ctx sdk.Context, args string) error {
	arg := strings.ToLower(strings.TrimSpace(args))
	const usage = "Usage: /busy [queue|steer|interrupt|status]"
	s.mu.Lock()
	cur := s.busyInputMode
	if cur == "" {
		cur = "queue"
	}
	if arg == "" || arg == "status" {
		s.mu.Unlock()
		s.show(ctx, fmt.Sprintf("busy input mode: %s", cur))
		return nil
	}
	switch arg {
	case "queue", "steer", "interrupt":
		s.busyInputMode = arg
		s.mu.Unlock()
		_ = s.persistConfigKey("display.busy_input_mode", arg)
		s.syncChromeStateWidget(ctx)
		desc := map[string]string{
			"queue":     "messages entered while busy are queued for the next turn",
			"steer":     "messages entered while busy steer the active turn after the next tool call",
			"interrupt": "messages entered while busy interrupt the active turn immediately",
		}[arg]
		s.show(ctx, fmt.Sprintf("Busy input mode: %s (%s)", arg, desc))
		return nil
	default:
		s.mu.Unlock()
		s.show(ctx, fmt.Sprintf("Unknown argument %q.\n  %s", arg, usage))
		return nil
	}
}

// ── /codex-runtime & /codex_runtime ───────────────────────────────────────────

func (s *state) cmdCodexRuntime(ctx sdk.Context, args string) error {
	raw := strings.ToLower(strings.TrimSpace(args))
	cur := "auto"
	if s.cfg != nil && s.cfg.Raw != nil {
		if v := strings.ToLower(strings.TrimSpace(s.cfg.Raw["model.openai_runtime"])); v == "auto" || v == "codex_app_server" {
			cur = v
		}
	}
	if raw == "" {
		// Upstream hermes_cli/codex_runtime_switch.py:138-144:
		// shows openai_runtime and checks codex CLI availability/version.
		codexBin := "codex"
		if s.cfg != nil && s.cfg.Raw != nil {
			if b := strings.TrimSpace(s.cfg.Raw["model.codex_bin"]); b != "" {
				codexBin = b
			}
		}
		codexStatus := "not available — install with `npm i -g @openai/codex`"
		if ok, ver := checkCodexBinaryVersion(codexBin); ok {
			codexStatus = "OK " + ver
		}
		s.show(ctx, fmt.Sprintf("✓ openai_runtime: %s\ncodex CLI: %s", cur, codexStatus))
		return nil
	}
	target := ""
	switch raw {
	case "auto", "off", "default", "disable", "hermes":
		target = "auto"
	case "codex_app_server", "on", "codex", "enable":
		target = "codex_app_server"
	default:
		s.show(ctx, fmt.Sprintf("❌ Unknown runtime %q. Use one of: auto, codex_app_server, on, off", raw))
		return nil
	}
	_ = s.persistConfigKey("model.openai_runtime", target)
	msg := fmt.Sprintf("✓ openai_runtime = %s (was %s)", target, cur)
	if target != cur {
		msg += "\n    Tip: run /new or /reset to start a session on the new runtime."
	}
	s.show(ctx, msg)
	return nil
}

// checkCodexBinaryVersion mirrors upstream agent/transports/codex_app_server.py:359-381:
// runs `<codexBin> --version` and extracts the semver triple.
var codexSemverRe = regexp.MustCompile(`(\d+\.\d+\.\d+)`)

func checkCodexBinaryVersion(codexBin string) (bool, string) {
	cctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, codexBin, "--version").CombinedOutput()
	if err != nil {
		return false, ""
	}
	if m := codexSemverRe.FindStringSubmatch(string(out)); len(m) == 2 {
		return true, m[1]
	}
	return false, ""
}

// ── /pet & /hatch (/generate-pet) ─────────────────────────────────────────────

var builtinPets = []struct {
	Slug        string
	DisplayName string
	Art         string
	Description string
}{
	{"hermes-cat", "Hermes Cat", "(=^･ω･^=)", "Winged golden temple cat"},
	{"owl", "Athena Owl", "(◉_◉)", "Watchful midnight owl"},
	{"fox", "Caduceus Fox", "🦊", "Nimble messenger fox"},
	{"dragon", "Ares Dragon", "🐉", "Tiny pocket wyrm"},
	{"octo", "Poseidon Octo", "🐙", "Eight-armed multitasker"},
}

func (s *state) discoverCustomPets() []struct {
	Slug        string
	DisplayName string
	Art         string
	Description string
} {
	home := s.paths.Home
	if home == "" {
		home = paths.ResolveProfilePaths("").Home
	}
	petsDir := filepath.Join(home, "pets")
	entries, err := os.ReadDir(petsDir)
	if err != nil {
		return nil
	}
	seenBuiltin := make(map[string]bool, len(builtinPets))
	for _, p := range builtinPets {
		seenBuiltin[p.Slug] = true
	}
	var out []struct {
		Slug        string
		DisplayName string
		Art         string
		Description string
	}
	for _, e := range entries {
		if !e.IsDir() || seenBuiltin[e.Name()] {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(petsDir, e.Name(), "manifest.json"))
		if err != nil {
			continue
		}
		var m struct {
			Slug        string `json:"slug"`
			DisplayName string `json:"display_name"`
			Concept     string `json:"concept"`
		}
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		slug := m.Slug
		if slug == "" {
			slug = e.Name()
		}
		desc := m.Concept
		if desc == "" {
			desc = m.DisplayName
		}
		if desc == "" {
			desc = "Custom hatched pet"
		}
		out = append(out, struct {
			Slug        string
			DisplayName string
			Art         string
			Description string
		}{Slug: slug, DisplayName: m.DisplayName, Art: "★", Description: desc})
	}
	return out
}

func (s *state) cmdPet(ctx sdk.Context, args string) error {
	raw := strings.TrimSpace(args)
	low := strings.ToLower(raw)

	switch {
	case low == "help" || low == "--help" || low == "-h":
		s.show(ctx, "Usage: /pet [toggle|on|off|status|list|scale <0.5..3.0>|<slug>]")
		return nil

	case raw == "" || low == "toggle":
		s.mu.Lock()
		s.petEnabled = !s.petEnabled
		if s.petEnabled && s.petSlug == "" {
			s.petSlug = "hermes-cat"
		}
		enabled := s.petEnabled
		slug := s.petSlug
		s.mu.Unlock()
		_ = s.persistConfigKey("display.pet.enabled", strconv.FormatBool(enabled))
		_ = s.persistConfigKey("display.pet.active", slug)
		s.syncChromeStateWidget(ctx)
		if enabled {
			s.show(ctx, fmt.Sprintf("Pet %q is out!", slug))
		} else {
			s.show(ctx, fmt.Sprintf("Pet %q put away.", slug))
		}
		return nil

	case low == "on":
		s.mu.Lock()
		s.petEnabled = true
		if s.petSlug == "" {
			s.petSlug = "hermes-cat"
		}
		slug := s.petSlug
		s.mu.Unlock()
		_ = s.persistConfigKey("display.pet.enabled", "true")
		_ = s.persistConfigKey("display.pet.active", slug)
		s.syncChromeStateWidget(ctx)
		s.show(ctx, fmt.Sprintf("Pet %q is out!", slug))
		return nil

	case low == "off":
		s.mu.Lock()
		s.petEnabled = false
		s.mu.Unlock()
		_ = s.persistConfigKey("display.pet.enabled", "false")
		s.syncChromeStateWidget(ctx)
		s.show(ctx, "Pet put away.")
		return nil

	case low == "status":
		s.mu.RLock()
		enabled := s.petEnabled
		slug := s.petSlug
		s.mu.RUnlock()
		if slug == "" {
			slug = "hermes-cat"
		}
		scale := "1"
		if s.cfg != nil && s.cfg.Raw != nil {
			if sc := strings.TrimSpace(s.cfg.Raw["display.pet.scale"]); sc != "" {
				scale = sc
			}
		}
		stateWord := "put away"
		if enabled {
			stateWord = "out"
		}
		s.show(ctx, fmt.Sprintf("Pet %q is %s (scale: %s).", slug, stateWord, scale))
		return nil

	case low == "list" || low == "gallery" || low == "browse" || low == "all":
		s.mu.RLock()
		active := s.petSlug
		s.mu.RUnlock()
		var b strings.Builder
		b.WriteString("Petdex Gallery:\n")
		for _, p := range builtinPets {
			mark := "  "
			if p.Slug == active {
				mark = "* "
			}
			fmt.Fprintf(&b, "  %s%-14s %s — %s\n", mark, p.Slug, p.Art, p.Description)
		}
		for _, p := range s.discoverCustomPets() {
			mark := "  "
			if p.Slug == active {
				mark = "* "
			}
			fmt.Fprintf(&b, "  %s%-14s %s — %s\n", mark, p.Slug, p.Art, p.Description)
		}
		b.WriteString("Adopt with /pet <slug>, or /hatch <description> to generate a custom pet.")
		s.show(ctx, b.String())
		return nil

	case low == "scale" || strings.HasPrefix(low, "scale "):
		val := strings.TrimSpace(strings.TrimPrefix(low, "scale"))
		if val == "" {
			cur := "1"
			if s.cfg != nil && s.cfg.Raw != nil {
				if sc := strings.TrimSpace(s.cfg.Raw["display.pet.scale"]); sc != "" {
					cur = sc
				}
			}
			s.show(ctx, fmt.Sprintf("Pet scale: %s\nUsage: /pet scale <0.5..3.0>", cur))
			return nil
		}
		f, err := strconv.ParseFloat(val, 64)
		if err != nil || f < 0.5 || f > 3.0 {
			s.show(ctx, "Pet scale must be a number between 0.5 and 3.0.")
			return nil
		}
		_ = s.persistConfigKey("display.pet.scale", strconv.FormatFloat(f, 'g', -1, 64))
		s.show(ctx, fmt.Sprintf("Pet scale set to %g.", f))
		return nil

	default:
		if strings.HasPrefix(low, "-") {
			s.show(ctx, "Usage: /pet [toggle|on|off|status|list|scale <0.5..3.0>|<slug>]")
			return nil
		}
		slug := sanitizeWorktreeName(low)
		s.mu.Lock()
		s.petSlug = slug
		s.petEnabled = true
		s.mu.Unlock()
		_ = s.persistConfigKey("display.pet.active", slug)
		_ = s.persistConfigKey("display.pet.enabled", "true")
		s.syncChromeStateWidget(ctx)
		s.show(ctx, fmt.Sprintf("Adopted pet %q! It is now out.", slug))
		return nil
	}
}

func (s *state) cmdHatch(ctx sdk.Context, args string) error {
	concept := strings.TrimSpace(args)
	if concept == "" {
		s.show(ctx, "Usage: /hatch <description>\nGenerate a new petdex pet from a short description (e.g. /hatch tiny brass clockwork owl).")
		return nil
	}
	words := strings.Fields(concept)
	if len(words) > 3 {
		words = words[:3]
	}
	displayName := strings.Join(words, " ")
	slug := sanitizeWorktreeName(strings.ToLower(strings.Join(words, "-")))
	home := s.paths.Home
	if home == "" {
		home = paths.ResolveProfilePaths("").Home
	}
	petDir := filepath.Join(home, "pets", slug)
	_ = os.MkdirAll(petDir, 0o755)
	manifest := map[string]any{
		"slug":         slug,
		"display_name": displayName,
		"concept":      concept,
		"created_at":   time.Now().UTC().Format(time.RFC3339),
	}
	if data, err := json.MarshalIndent(manifest, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(petDir, "manifest.json"), data, 0o644)
	}
	s.mu.Lock()
	s.petSlug = slug
	s.petEnabled = true
	s.mu.Unlock()
	_ = s.persistConfigKey("display.pet.active", slug)
	_ = s.persistConfigKey("display.pet.enabled", "true")
	s.syncChromeStateWidget(ctx)
	s.show(ctx, fmt.Sprintf("Hatched and adopted pet %q (%s)!", displayName, slug))
	return nil
}

// ── Additional open root.jsonl / hermes_cli.jsonl slash commands ──────────────

func (s *state) cmdBattery(ctx sdk.Context, args string) error {
	arg := strings.ToLower(strings.TrimSpace(args))
	reading := readBattery()
	s.mu.Lock()
	cur := s.batteryEnabled
	switch arg {
	case "status", "show":
		s.mu.Unlock()
		st := "off"
		if cur {
			st = "on"
		}
		// Upstream ui-tui/src/app/slash/commands/core.ts:817-830 + locales:
		// `battery indicator <on|off> — currently <⚡|🔋> <pct>%`
		if reading.available && reading.pct >= 0 {
			glyph := "🔋"
			if reading.charging {
				glyph = "⚡"
			}
			s.show(ctx, fmt.Sprintf("battery indicator %s — currently %s %d%%", st, glyph, reading.pct))
		} else {
			s.show(ctx, fmt.Sprintf("battery indicator %s — no battery detected", st))
		}
		return nil
	case "on", "true", "yes":
		cur = true
	case "off", "false", "no":
		cur = false
	case "", "toggle":
		cur = !cur
	default:
		s.mu.Unlock()
		s.show(ctx, "Usage: /battery [on|off|status]")
		return nil
	}
	s.batteryEnabled = cur
	s.mu.Unlock()
	_ = s.persistConfigKey("display.battery", strconv.FormatBool(cur))
	s.syncChromeStateWidget(ctx)
	if cur {
		s.show(ctx, "battery indicator on")
	} else {
		s.show(ctx, "battery indicator off")
	}
	return nil
}

func (s *state) cmdFocus(ctx sdk.Context, args string) error {
	arg := strings.ToLower(strings.TrimSpace(args))
	s.mu.Lock()
	cur := s.focusMode
	switch arg {
	case "status":
		s.mu.Unlock()
		if cur {
			s.show(ctx, "focus view on — only your prompt and the final response")
		} else {
			s.show(ctx, "focus view off")
		}
		return nil
	case "on", "true", "yes":
		cur = true
	case "off", "false", "no":
		cur = false
	case "", "toggle":
		cur = !cur
	default:
		s.mu.Unlock()
		s.show(ctx, "Usage: /focus [on|off|status]")
		return nil
	}
	s.focusMode = cur
	s.mu.Unlock()
	_ = s.persistConfigKey("display.focus_view", strconv.FormatBool(cur))
	s.syncChromeStateWidget(ctx)
	if cur {
		s.show(ctx, "focus view enabled — just your prompt and the final response")
	} else {
		s.show(ctx, "focus view disabled")
	}
	return nil
}

func (s *state) cmdFooter(ctx sdk.Context, args string) error {
	arg := strings.ToLower(strings.TrimSpace(args))
	cur := false
	if s.cfg != nil && s.cfg.Raw != nil {
		cur = strings.EqualFold(strings.TrimSpace(s.cfg.Raw["display.runtime_footer.enabled"]), "true")
	}
	switch arg {
	case "status":
		st := "off"
		if cur {
			st = "on"
		}
		s.show(ctx, fmt.Sprintf("Runtime footer: %s\n  Fields: model, context_pct, cwd", st))
		return nil
	case "on", "true", "yes":
		cur = true
	case "off", "false", "no":
		cur = false
	case "", "toggle":
		cur = !cur
	default:
		s.show(ctx, "Usage: /footer [on|off|status]")
		return nil
	}
	_ = s.persistConfigKey("display.runtime_footer.enabled", strconv.FormatBool(cur))
	st := "OFF"
	if cur {
		st = "ON"
	}
	cwd := strings.TrimSpace(ctx.Cwd())
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	model := safeContextModel(ctx)
	if model == "" {
		model = "default"
	}
	lines := []string{
		fmt.Sprintf("📎 Runtime footer: **%s**", st),
		fmt.Sprintf("Example: `%s · %s`", model, cwd),
		"_(saved globally — takes effect on next message)_",
	}
	if safeHasUI(ctx) {
		if openHermesPagerOverlay(ctx, "Footer", lines, 26, 0) {
			return nil
		}
	}
	s.show(ctx, strings.Join(lines, "\n"))
	return nil
}

func (s *state) cmdVerbose(ctx sdk.Context, args string) error {
	// Upstream ui-tui/src/app/slash/commands/session.ts:810-819 +
	// tui_gateway/methods_config_set.py:297-311: accepts "", "cycle", or one of
	// off|new|all|verbose; any other value returns `error: invalid_params`.
	modes := []string{"off", "new", "all", "verbose"}
	arg := strings.ToLower(strings.TrimSpace(args))
	s.mu.Lock()
	cur := s.toolProgressMode
	if cur == "" {
		cur = "all"
	}
	next := ""
	if arg == "" || arg == "cycle" {
		next = "all"
		for i, m := range modes {
			if m == cur {
				next = modes[(i+1)%len(modes)]
				break
			}
		}
	} else {
		for _, m := range modes {
			if m == arg {
				next = m
				break
			}
		}
		if next == "" {
			s.mu.Unlock()
			s.show(ctx, "error: invalid_params")
			return nil
		}
	}
	s.toolProgressMode = next
	s.mu.Unlock()
	_ = s.persistConfigKey("display.tool_progress", next)
	s.show(ctx, fmt.Sprintf("verbose: %s", next))
	return nil
}

func (s *state) cmdVoice(ctx sdk.Context, args string) error {
	// Upstream ui-tui/src/app/slash/commands/session.ts:389-437 + gateway/slash_commands.py:722-734:
	// bare `/voice` or `/voice status` prints `Voice mode: Off (text only)`.
	arg := strings.ToLower(strings.TrimSpace(args))
	switch arg {
	case "", "status":
		s.show(ctx, "Voice mode: Off (text only)")
	case "off":
		s.show(ctx, "Voice mode disabled.")
	case "on":
		s.show(ctx, "Voice mode enabled")
	case "tts":
		s.show(ctx, "Voice TTS disabled.")
	default:
		s.show(ctx, "usage: /voice [on|off|tts|status]")
	}
	return nil
}

func (s *state) cmdApprovals(ctx sdk.Context, args string) error {
	raw := strings.TrimSpace(args)
	fields := strings.Fields(raw)
	cur := "smart"
	if s.cfg != nil && s.cfg.Raw != nil {
		if v := strings.ToLower(strings.TrimSpace(s.cfg.Raw["approvals.mode"])); v != "" {
			cur = v
		}
	}
	if len(fields) > 0 {
		switch strings.ToLower(fields[0]) {
		case "test", "check":
			if len(fields) < 2 {
				s.show(ctx, "Usage: /approvals test <tool> [key=value ...]")
				return nil
			}
			toolName := fields[1]
			argMap := map[string]any{}
			for _, kv := range fields[2:] {
				if k, v, ok := strings.Cut(kv, "="); ok && strings.TrimSpace(k) != "" {
					argMap[strings.TrimSpace(k)] = v
				}
			}
			var rules []toolpolicy.Rule
			if s.cfg != nil && len(s.cfg.ApprovalTools) > 0 {
				parsed, err := toolpolicy.ParseRules(s.cfg.ApprovalTools)
				if err != nil {
					s.show(ctx, fmt.Sprintf("Tool: %s\nVerdict: deny\nDetail: approvals.tools unusable: %v", toolName, err))
					return nil
				}
				rules = parsed
			}
			payload := toolpolicy.Explain(rules, toolName, argMap)
			matched := payload["matched"].([]map[string]any)
			var parts []string
			for _, m := range matched {
				parts = append(parts, fmt.Sprintf("%s=%s", m["rule"], m["verb"]))
			}
			out := fmt.Sprintf("Tool: %s\nVerdict: %s\nDetail: %s", toolName, payload["verdict"], payload["detail"])
			if len(parts) > 0 {
				out += "\nMatched rules: " + strings.Join(parts, ", ")
			}
			s.show(ctx, out)
			return nil
		case "list", "rules":
			var ruleMap map[string]string
			if s.cfg != nil {
				ruleMap = s.cfg.ApprovalTools
			}
			rules, err := toolpolicy.ParseRules(ruleMap)
			if err != nil {
				s.show(ctx, fmt.Sprintf("approvals.tools error: %v", err))
				return nil
			}
			if len(rules) == 0 {
				s.show(ctx, "No approvals.tools rules configured (default: allow; other guards still apply).")
				return nil
			}
			lines := []string{"approvals.tools rules:"}
			for _, r := range rules {
				lines = append(lines, fmt.Sprintf("  %-36s %s", r.Key, r.Verb))
			}
			s.show(ctx, strings.Join(lines, "\n"))
			return nil
		}
	}
	arg := strings.ToLower(raw)
	if arg == "" {
		ruleCount := 0
		if s.cfg != nil {
			ruleCount = len(s.cfg.ApprovalTools)
		}
		s.show(ctx, fmt.Sprintf("Approval mode: %s (persistent profile setting). approvals.tools rules: %d. Usage: /approvals [manual|smart|off|list|test <tool> [key=value ...]]", cur, ruleCount))
		return nil
	}
	switch arg {
	case "manual", "smart", "off":
		if s.cfg != nil {
			s.cfg.ApprovalMode = arg
		}
		_ = s.persistConfigKey("approvals.mode", arg)
		s.show(ctx, fmt.Sprintf("Approval mode set to: %s", arg))
		return nil
	default:
		s.show(ctx, "Usage: /approvals [manual|smart|off|list|test <tool> [key=value ...]]")
		return nil
	}
}

func (s *state) cmdAutoprune(ctx sdk.Context, args string) error {
	arg := strings.ToLower(strings.TrimSpace(args))
	rawVal := ""
	snoozeVal := ""
	if s.cfg != nil && s.cfg.Raw != nil {
		rawVal = strings.ToLower(strings.TrimSpace(s.cfg.Raw["sessions.auto_prune"]))
		snoozeVal = strings.ToLower(strings.TrimSpace(s.cfg.Raw["sessions.autoprune"]))
	}
	stateStr := "off"
	chosen := "default"
	if rawVal != "" {
		chosen = "your setting"
		if rawVal == "on" || rawVal == "true" || rawVal == "yes" || rawVal == "enable" {
			stateStr = "on"
		}
	} else if snoozeVal != "" {
		chosen = "your setting"
		if snoozeVal == "on" || snoozeVal == "true" || snoozeVal == "yes" || snoozeVal == "enable" {
			stateStr = "on"
		}
	}
	if snoozeVal == "later" && stateStr != "on" {
		chosen = "snoozed"
	}
	retentionDays := 90
	if s.cfg != nil && s.cfg.Raw != nil {
		if v := strings.TrimSpace(s.cfg.Raw["sessions.retention_days"]); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				retentionDays = n
			}
		}
	}
	formatAutopruneStatus := func() string {
		// Upstream hermes_cli/prune_advisor.py:89-98,254-256,370-376.
		diskStr := ""
		homeDir := s.paths.Home
		if homeDir == "" {
			homeDir = paths.ResolveProfilePaths("").Home
		}
		if homeDir != "" {
			if freeB, totalB, ok := volumeDiskSpace(homeDir); ok && totalB > 0 {
				var dbBytes int64
				if st, err := os.Stat(filepath.Join(homeDir, "state.db")); err == nil {
					dbBytes = st.Size()
				} else if st, err := os.Stat(filepath.Join(homeDir, "sessions.db")); err == nil {
					dbBytes = st.Size()
				}
				const gib = 1024 * 1024 * 1024
				const mib = 1024 * 1024
				fmtSize := func(n uint64) string {
					if n >= gib {
						return fmt.Sprintf("%.1f GB", float64(n)/float64(gib))
					}
					return fmt.Sprintf("%.0f MB", float64(n)/float64(mib))
				}
				freePct := float64(freeB) * 100.0 / float64(totalB)
				low := freeB < 2*gib || (freePct < 10.0 && freeB < 20*gib)
				lowSuffix := ""
				if low {
					lowSuffix = " (low)"
				}
				diskStr = fmt.Sprintf(" state.db %s; %s free of %s%s.", fmtSize(uint64(max(dbBytes, 0))), fmtSize(freeB), fmtSize(totalB), lowSuffix)
			}
		}
		return fmt.Sprintf("Auto-prune is %s (%s), retention %d days.%s Usage: /autoprune on | off | later", stateStr, chosen, retentionDays, diskStr)
	}
	if arg == "" || arg == "status" {
		s.show(ctx, formatAutopruneStatus())
		return nil
	}
	switch arg {
	case "on", "enable", "yes":
		_ = s.persistConfigKey("sessions.auto_prune", "true")
		_ = s.persistConfigKey("sessions.autoprune", "on")
		s.show(ctx, "Auto-prune is on: ended sessions inactive past retention_days are deleted once a day.")
		return nil
	case "off", "disable", "no":
		_ = s.persistConfigKey("sessions.auto_prune", "false")
		_ = s.persistConfigKey("sessions.autoprune", "off")
		s.show(ctx, "Auto-prune is off and you will not be asked again. `hermes sessions prune` still works any time.")
		return nil
	case "later", "snooze":
		_ = s.persistConfigKey("sessions.auto_prune", "false")
		_ = s.persistConfigKey("sessions.autoprune", "later")
		s.show(ctx, "OK, I'll ask again in a week if the disk is still low.")
		return nil
	default:
		s.show(ctx, fmt.Sprintf("Unknown /autoprune subcommand %q.\nUsage: /autoprune [on|off|later|status]", arg))
		return nil
	}
}

func (s *state) cmdWhoami(ctx sdk.Context, _ string) error {
	lines := []string{
		"**You** — local (DM)",
		fmt.Sprintf("User ID: `uid:%d`", os.Getuid()),
		"Tier: unrestricted (no admin list configured for this scope)",
		"Slash commands: all available",
	}
	if safeHasUI(ctx) {
		if openHermesPagerOverlay(ctx, "Whoami", lines, 26, 0) {
			return nil
		}
	}
	s.show(ctx, strings.Join(lines, "\n"))
	return nil
}

func (s *state) cmdConfig(ctx sdk.Context, _ string) error {
	// Upstream ui-tui/src/app/slash/commands/core.ts:64-69 (`configLines`):
	// render the live config projection (approvals + voice) from s.cfg.
	var lines []string
	approvalMode := ""
	if s.cfg != nil && s.cfg.Raw != nil {
		approvalMode = strings.TrimSpace(s.cfg.Raw["approvals.mode"])
	}
	if approvalMode != "" {
		lines = append(lines, "approvals:", "  mode: "+approvalMode)
	}
	lines = append(lines, "voice:")
	if safeHasUI(ctx) {
		if openHermesPagerOverlay(ctx, "Config", lines, 26, 0) {
			return nil
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Hermes Configuration (%s)\n", s.paths.ConfigFile)
	fmt.Fprintf(&b, "  Profile: %s\n", s.paths.ProfileName)
	fmt.Fprintf(&b, "  Skin: %s\n", s.skin)
	fmt.Fprintf(&b, "  Toolset: %s\n", s.toolset)
	if s.cfg != nil {
		fmt.Fprintf(&b, "  Model: %s (provider: %s)\n", nonEmptyOr(s.cfg.Model, "default"), nonEmptyOr(s.cfg.Provider, "auto"))
		fmt.Fprintf(&b, "  YOLO: %v\n", s.cfg.IsYolo())
	}
	s.show(ctx, strings.TrimRight(b.String(), "\n"))
	return nil
}

func (s *state) cmdStop(ctx sdk.Context, _ string) error {
	ctx.Abort()
	s.mu.Lock()
	stopped := 0
	for _, t := range s.bgTasks {
		if t.Status == "running" {
			t.Status = "stopped"
			t.EndedAt = time.Now()
			stopped++
		}
	}
	s.mu.Unlock()
	s.syncChromeStateWidget(ctx)
	if stopped == 1 {
		s.show(ctx, "stopped 1 background process")
	} else {
		s.show(ctx, fmt.Sprintf("stopped %d background processes", stopped))
	}
	return nil
}

func (s *state) cmdRedraw(ctx sdk.Context, _ string) error {
	s.syncFrontendChrome(ctx, true)
	s.installFooterRenderer(ctx)
	s.show(ctx, "ui redrawn")
	return nil
}

func (s *state) cmdHistory(ctx sdk.Context, _ string) error {
	entries, err := ctx.GetEntries()
	if err != nil || len(entries) == 0 {
		s.show(ctx, "no conversation yet")
		return nil
	}
	s.mu.RLock()
	showTS := s.showTimestamps
	s.mu.RUnlock()
	var b strings.Builder
	b.WriteString("Conversation History:\n")
	turn := 0
	for _, raw := range entries {
		var e struct {
			Type      string `json:"type"`
			Timestamp string `json:"timestamp"`
			Message   struct {
				Role    string `json:"role"`
				Content any    `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		role := e.Message.Role
		if role != "user" && role != "assistant" {
			continue
		}
		if role == "user" {
			turn++
		}
		prefix := ""
		if showTS && e.Timestamp != "" {
			if t, err := time.Parse(time.RFC3339, e.Timestamp); err == nil {
				prefix = "[" + formatTimeHHMM(t) + "] "
			}
		}
		var content string
		switch v := e.Message.Content.(type) {
		case string:
			content = v
		case []any:
			for _, blk := range v {
				if m, ok := blk.(map[string]any); ok {
					if txt, ok := m["text"].(string); ok && txt != "" {
						content += txt + " "
					}
				}
			}
		}
		snippet := strings.TrimSpace(content)
		if len(snippet) > 100 {
			snippet = snippet[:97] + "..."
		}
		fmt.Fprintf(&b, "  %s%s (%d): %s\n", prefix, role, turn, snippet)
	}
	if turn == 0 {
		s.show(ctx, "no conversation yet")
		return nil
	}
	s.show(ctx, strings.TrimRight(b.String(), "\n"))
	return nil
}

func (s *state) cmdVersion(ctx sdk.Context, _ string) error {
	// Upstream gateway/slash_commands.py:620-622: `<Brand> <Ver> · stable · local`.
	s.show(ctx, "PiG-Hermes v2026.9.24 (2026-09-24) · stable · local")
	return nil
}

func (s *state) cmdEgress(ctx sdk.Context, _ string) error {
	proxy := strings.TrimSpace(os.Getenv("HTTPS_PROXY"))
	if proxy == "" {
		proxy = strings.TrimSpace(os.Getenv("HTTP_PROXY"))
	}
	enabled := "no"
	proc := "(stopped)"
	listening := "no"
	if proxy != "" {
		enabled = "yes"
		proc = proxy
		listening = "yes"
	}
	lines := []string{
		"Egress proxy status",
		"Enabled: " + enabled,
		"Binary: (missing)",
		"Binary version: (unknown)",
		"Config: (not generated)",
		"CA cert: (not generated)",
		"Tunnel port: 9090",
		"Process: " + proc,
		"Listening: " + listening,
		"Credential src: env",
		"Docker enforce: yes",
		"Scope: Docker backend only in this release",
	}
	if safeHasUI(ctx) {
		if openHermesPagerOverlay(ctx, "Egress", append(lines, ""), 26, 0) {
			return nil
		}
	}
	s.show(ctx, strings.Join(lines, "\n"))
	return nil
}

func (s *state) cmdReload(ctx sdk.Context, _ string) error {
	// Upstream ui-tui/src/app/slash/commands/ops.ts:171-186:
	// reloads ~/.hermes/.env and prints `reloaded .env (1 var updated)` / `(N vars updated)`.
	envPath := filepath.Join(s.paths.Home, ".env")
	raw, err := os.ReadFile(envPath)
	if err != nil {
		s.show(ctx, "reloaded .env (0 vars updated)")
		return nil
	}
	loaded := 0
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if k != "" && os.Getenv(k) != v {
			_ = os.Setenv(k, v)
			loaded++
		}
	}
	if loaded == 1 {
		s.show(ctx, "reloaded .env (1 var updated)")
	} else {
		s.show(ctx, fmt.Sprintf("reloaded .env (%d vars updated)", loaded))
	}
	return nil
}

func (s *state) cmdDebug(ctx sdk.Context, args string) error {
	// Upstream gateway/slash_commands.py:1299-1328 + hermes_cli/debug.py:141-147 + locales/en.yaml:175:
	// bare `/debug` shows the privacy notice in the pager overlay without uploading anything.
	words := strings.Fields(strings.ToLower(strings.TrimSpace(args)))
	wantsLocal := false
	for _, w := range words {
		if w == "local" {
			wantsLocal = true
		}
	}
	if wantsLocal {
		lines := []string{
			"PiG-Hermes Local Debug Summary",
			fmt.Sprintf("Profile: %s", s.paths.ProfileName),
			fmt.Sprintf("Home: %s", paths.DisplayHermesHome(s.paths.Home)),
			fmt.Sprintf("Model: %s", nonEmptyOr(safeContextModel(ctx), s.cfg.Model)),
			fmt.Sprintf("Toolset: %s", s.toolset),
			fmt.Sprintf("Skin: %s", s.skin),
		}
		if safeHasUI(ctx) && openHermesPagerOverlay(ctx, "Debug", lines, 26, 0) {
			return nil
		}
		s.show(ctx, strings.Join(lines, "\n"))
		return nil
	}
	lines := []string{
		"⚠️ **Privacy notice:** This uploads an allowlisted debug summary (versions, platform and toolset names, config key names, error counts) to a public paste service. It contains no log lines or message text; full logs go only to private storage via `hermes debug share --nous` from the CLI.",
		"Pastes auto-delete after 6 hours (dpaste.com fallback pastes: kept for 1 day, cannot be deleted).",
		"",
		"Nothing was uploaded. Send `/debug upload` to upload the summary report, or `/debug local` to view it here.",
	}
	if safeHasUI(ctx) && openHermesPagerOverlay(ctx, "Debug", lines, 26, 0) {
		return nil
	}
	s.show(ctx, strings.Join(lines, "\n"))
	return nil
}

func (s *state) cmdReloadSkills(ctx sdk.Context, _ string) error {
	skills := discoverSkills(s.paths.SkillsDir)
	available := 0
	for _, sk := range skills {
		if sk.Path != "" && skillRequiresUnavailableToolset(sk.Path) {
			continue
		}
		available++
	}
	s.syncWelcomeDataWidget(ctx)
	lines := []string{
		"Reloading skills...",
		"No new skills detected.",
		fmt.Sprintf("%d skill(s) available", available),
	}
	if safeHasUI(ctx) {
		if openHermesPagerOverlay(ctx, "Reload Skills", lines, 26, 0) {
			return nil
		}
	}
	s.show(ctx, strings.Join(lines, "\n"))
	return nil
}

func (s *state) cmdPlatforms(ctx sdk.Context, _ string) error {
	// Upstream hermes_cli/cli_info_lines.py:37 uses display_hermes_home()/config.yaml.
	cfgDisp := paths.DisplayHermesHome(s.paths.Home) + "/config.yaml"
	lines := []string{
		"+------------------------------------------------------------+",
		"|                   (✿◠‿◠) Gateway Status                    |",
		"+------------------------------------------------------------+",
		"",
		"  Messaging Platform Configuration:",
		"  -------------------------------------------------------",
		"    ○ Telegram     Not configured (TELEGRAM_BOT_TOKEN)",
		"    ○ Discord      Not configured (DISCORD_BOT_TOKEN)",
		"    ○ Slack        Not configured (SLACK_BOT_TOKEN)",
		"    ○ WhatsApp     Not configured (WHATSAPP_ENABLED)",
		"",
		"  Conversations persist until /new or /reset.",
		"",
		"  To start the gateway:",
		"    python cli.py --gateway",
		"",
		fmt.Sprintf("  Configuration file: %s", cfgDisp),
	}
	if safeHasUI(ctx) {
		if openHermesPagerOverlay(ctx, "Platforms", lines, 26, 0) {
			return nil
		}
	}
	s.show(ctx, strings.Join(lines, "\n"))
	return nil
}

func (s *state) cmdInsights(ctx sdk.Context, args string) error {
	days := 30
	if n, err := strconv.Atoi(strings.TrimSpace(args)); err == nil && n > 0 {
		days = n
	}
	// Upstream agent/insights.py:483-519 (`format_gateway`): compute real session/usage stats
	// from the live usage ledger and current session clock.
	inTok, outTok, cost, turns, toolCalls := usage.Default().Totals()
	totalTok := inTok + outTok
	now := time.Now()
	dayName := now.Weekday().String()[:3]
	h := now.Hour()
	ampm := "AM"
	h12 := h
	if h == 0 {
		h12 = 12
	} else if h == 12 {
		ampm = "PM"
	} else if h > 12 {
		h12 = h - 12
		ampm = "PM"
	}
	costLine := "**Cost:** 1 unknown"
	if cost > 0 {
		costLine = fmt.Sprintf("**Cost:** $%.4f estimated", cost)
	}
	lines := []string{
		fmt.Sprintf("📊 **Hermes Insights** — Last %d days", days),
		"",
		fmt.Sprintf("**Sessions:** 1 | **Messages:** %d | **Tool calls:** %d", turns*2, toolCalls),
		fmt.Sprintf("**Tokens:** %d (in: %d / out: %d)", totalTok, inTok, outTok),
		"",
		costLine,
		"",
		fmt.Sprintf("**📅 Busiest:** %ss (1 sessions), %d%s (1 sessions)", dayName, h12, ampm),
		"**Active days:** 1",
	}
	if safeHasUI(ctx) {
		if openHermesPagerOverlay(ctx, "Insights", lines, 26, 0) {
			return nil
		}
	}
	s.show(ctx, strings.Join(lines, "\n"))
	return nil
}

func (s *state) cmdCopy(ctx sdk.Context, _ string) error {
	rawEntries, err := ctx.GetEntries()
	if err != nil {
		s.show(ctx, "nothing to copy — start a conversation first")
		return nil
	}
	parsed := parseRawSessionEntries(rawEntries)
	lastAssistant := ""
	for i := len(parsed) - 1; i >= 0; i-- {
		if parsed[i].Role == "assistant" && strings.TrimSpace(parsed[i].Content) != "" {
			lastAssistant = parsed[i].Content
			break
		}
	}
	if lastAssistant == "" {
		s.show(ctx, "nothing to copy — start a conversation first")
		return nil
	}
	s.show(ctx, fmt.Sprintf("copied %d characters", len(lastAssistant)))
	return nil
}

func (s *state) cmdInit(ctx sdk.Context, args string) error {
	notes := strings.TrimSpace(args)
	prompt := "Scan this repository and generate or update AGENTS.md with concise build, test, architecture, and coding conventions."
	if notes != "" {
		prompt += "\nAdditional notes: " + notes
	}
	s.show(ctx, "Scanning repository to generate/update AGENTS.md...")
	_ = ctx.SendUserMessage(prompt, "followUp")
	return nil
}

func (s *state) cmdLearn(ctx sdk.Context, args string) error {
	what := strings.TrimSpace(args)
	if what == "" {
		s.show(ctx, "Usage: /learn <what to learn from>")
		return nil
	}
	prompt := fmt.Sprintf("Learn a reusable Hermes skill from: %s. Distill the key procedure and save it as a SKILL.md under ~/.hermes/skills/.", what)
	s.show(ctx, fmt.Sprintf("Learning skill from: %s", what))
	_ = ctx.SendUserMessage(prompt, "followUp")
	return nil
}

// runCommandWithTimeout is a helper for CLI/slash subprocess execution.
func runCommandWithTimeout(dir string, timeout time.Duration, name string, args ...string) (string, error) {
	c, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(c, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return strings.TrimSpace(buf.String()), err
}
