// Package checkpoints implements Hermes's transparent shadow-git filesystem checkpoint
// store (~/.hermes/checkpoints/store) so write_file and patch automatically snapshot
// working directories once per turn and `/rollback` + `/diff session` can list, diff,
// and restore checkpoints.
package checkpoints

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/safety"
)

const (
	storeDirName    = "store"
	refsPrefix      = "refs/hermes"
	indexesDirName  = "indexes"
	projectsDirName = "projects"
	takenAtTrailer  = "Hermes-Taken-At"
	defaultMaxCount = 50
)

var defaultExcludes = []string{
	"node_modules/", "dist/", "build/", "target/", "out/", ".next/", ".nuxt/",
	"__pycache__/", "*.pyc", "*.pyo", ".cache/", ".pytest_cache/", ".mypy_cache/",
	".ruff_cache/", "coverage/", ".coverage", ".venv/", "venv/", "env/",
	".git/", ".hg/", ".svn/", ".DS_Store", "*.swp", "*.swo", "*~",
}

// Entry describes one recorded checkpoint commit for a working directory.
type Entry struct {
	Number    int    `json:"number"`
	Hash      string `json:"hash"`
	ShortHash string `json:"short_hash"`
	Reason    string `json:"reason"`
	Timestamp string `json:"timestamp"`
	WorkDir   string `json:"workdir"`
	TakenAt   string `json:"taken_at,omitempty"`
}

// DiffResult holds the stat and unified diff between a checkpoint and the working tree.
type DiffResult struct {
	Success bool
	Stat    string
	Diff    string
	Error   string
}

// RestoreResult describes the outcome of restoring a checkpoint.
type RestoreResult struct {
	Success        bool
	RestoredTo     string
	Reason         string
	PreRestoreHash string
	FilePath       string
	Error          string
}

type projectMeta struct {
	WorkDir   string `json:"workdir"`
	CreatedAt string `json:"created_at"`
	LastTouch string `json:"last_touch"`
}

// Manager manages the shadow-git checkpoint store under <hermesHome>/checkpoints.
type Manager struct {
	mu               sync.Mutex
	baseDir          string
	maxSnapshots     int
	turnTakenWorkdir map[string]bool
	sessionBaseline  map[string]string // projectHash -> first checkpoint hash in this session
}

// NewManager creates a Manager rooted at <hermesHome>/checkpoints.
func NewManager(hermesHome string) *Manager {
	base := filepath.Join(strings.TrimSpace(hermesHome), "checkpoints")
	return &Manager{
		baseDir:          base,
		maxSnapshots:     defaultMaxCount,
		turnTakenWorkdir: make(map[string]bool),
		sessionBaseline:  make(map[string]string),
	}
}

var (
	defaultMu  sync.RWMutex
	defaultMgr *Manager
)

// SetDefault installs the process-wide checkpoint manager for the active Hermes home.
func SetDefault(m *Manager) {
	defaultMu.Lock()
	defaultMgr = m
	defaultMu.Unlock()
}

// Default returns the active checkpoint manager, lazily initialized from HERMES_HOME / ~/.hermes.
func Default() *Manager {
	defaultMu.RLock()
	m := defaultMgr
	defaultMu.RUnlock()
	if m != nil {
		return m
	}
	home := strings.TrimSpace(os.Getenv("HERMES_HOME"))
	if home == "" {
		if uh, err := os.UserHomeDir(); err == nil && uh != "" {
			home = filepath.Join(uh, ".hermes")
		}
	}
	if home == "" {
		return nil
	}
	m = NewManager(home)
	SetDefault(m)
	return m
}

// ResetTurn clears the per-turn dedupe map so the next file mutation takes a fresh snapshot.
func (m *Manager) ResetTurn() {
	if m == nil {
		return
	}
	m.mu.Lock()
	clear(m.turnTakenWorkdir)
	m.mu.Unlock()
}

func (m *Manager) storeDir() string {
	return filepath.Join(m.baseDir, storeDirName)
}

func projectHash(workdir string) string {
	clean := filepath.Clean(workdir)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil && resolved != "" {
		clean = resolved
	}
	sum := sha256.Sum256([]byte(clean))
	return hex.EncodeToString(sum[:8])
}

func (m *Manager) refName(hash16 string) string {
	return refsPrefix + "/" + hash16
}

func (m *Manager) indexPath(hash16 string) string {
	return filepath.Join(m.storeDir(), indexesDirName, hash16)
}

func (m *Manager) projectMetaPath(hash16 string) string {
	return filepath.Join(m.storeDir(), projectsDirName, hash16+".json")
}

func (m *Manager) ensureStoreLocked() error {
	store := m.storeDir()
	if _, err := os.Stat(filepath.Join(store, "HEAD")); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Join(store, indexesDirName), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(store, projectsDirName), 0o755); err != nil {
		return err
	}
	if _, _, err := runShadowGit(store, "", "", "init", "--bare", store); err != nil {
		return fmt.Errorf("init shadow checkpoint store: %w", err)
	}
	excludeDir := filepath.Join(store, "info")
	_ = os.MkdirAll(excludeDir, 0o755)
	_ = os.WriteFile(filepath.Join(excludeDir, "exclude"), []byte(strings.Join(defaultExcludes, "\n")+"\n"), 0o644)
	return nil
}

func runShadowGit(storeDir, workTree, indexFile string, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	env := safety.ScrubChildEnv(os.Environ(), nil)
	env = append(env,
		"GIT_DIR="+storeDir,
		"GIT_AUTHOR_NAME=Hermes Checkpoint",
		"GIT_AUTHOR_EMAIL=checkpoint@hermes.local",
		"GIT_COMMITTER_NAME=Hermes Checkpoint",
		"GIT_COMMITTER_EMAIL=checkpoint@hermes.local",
		"GIT_TERMINAL_PROMPT=0",
	)
	if workTree != "" {
		env = append(env, "GIT_WORK_TREE="+workTree)
		cmd.Dir = workTree
	}
	if indexFile != "" {
		env = append(env, "GIT_INDEX_FILE="+indexFile)
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

// EnsureTurnSnapshot captures a checkpoint for workDir at most once per turn.
func (m *Manager) EnsureTurnSnapshot(workDir, reason string) (string, error) {
	if m == nil || strings.TrimSpace(workDir) == "" {
		return "", nil
	}
	hash16 := projectHash(workDir)
	m.mu.Lock()
	if m.turnTakenWorkdir[hash16] {
		m.mu.Unlock()
		return "", nil
	}
	m.mu.Unlock()

	sha, err := m.Create(workDir, reason)
	if err == nil {
		m.mu.Lock()
		m.turnTakenWorkdir[hash16] = true
		m.mu.Unlock()
	}
	return sha, err
}

// Create unconditionally snapshots workDir into the shadow store and updates refs/hermes/<hash16>.
func (m *Manager) Create(workDir, reason string) (string, error) {
	if m == nil {
		return "", fmt.Errorf("checkpoint manager not initialized")
	}
	absDir, err := filepath.Abs(strings.TrimSpace(workDir))
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(absDir); err != nil || !info.IsDir() {
		return "", fmt.Errorf("workdir %q is not a directory", absDir)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.ensureStoreLocked(); err != nil {
		return "", err
	}
	hash16 := projectHash(absDir)
	store := m.storeDir()
	idxFile := m.indexPath(hash16)
	ref := m.refName(hash16)

	// Stage current working tree into per-project shadow index.
	if _, stderr, err := runShadowGit(store, absDir, idxFile, "add", "-A"); err != nil {
		return "", fmt.Errorf("checkpoint stage failed: %s (%w)", strings.TrimSpace(stderr), err)
	}
	treeOut, stderr, err := runShadowGit(store, absDir, idxFile, "write-tree")
	if err != nil {
		return "", fmt.Errorf("checkpoint write-tree failed: %s (%w)", strings.TrimSpace(stderr), err)
	}
	treeHash := strings.TrimSpace(treeOut)

	// Look up current parent commit on refs/hermes/<hash16>.
	parentHash := ""
	if out, _, err := runShadowGit(store, "", "", "rev-parse", "--verify", ref); err == nil {
		parentHash = strings.TrimSpace(out)
		// Avoid creating duplicate empty snapshot if tree is identical to parent.
		if pTree, _, terr := runShadowGit(store, "", "", "rev-parse", parentHash+"^{tree}"); terr == nil && strings.TrimSpace(pTree) == treeHash {
			if _, hasBase := m.sessionBaseline[hash16]; !hasBase {
				m.sessionBaseline[hash16] = parentHash
			}
			return parentHash, nil
		}
	}

	if strings.TrimSpace(reason) == "" {
		reason = "before file edit"
	}
	now := time.Now().UTC().Format(time.RFC3339)
	msg := fmt.Sprintf("%s\n\n%s: %s\n", strings.TrimSpace(reason), takenAtTrailer, now)

	commitArgs := []string{"commit-tree", treeHash}
	if parentHash != "" {
		commitArgs = append(commitArgs, "-p", parentHash)
	}
	commitArgs = append(commitArgs, "-m", msg)
	commitOut, stderr, err := runShadowGit(store, absDir, idxFile, commitArgs...)
	if err != nil {
		return "", fmt.Errorf("checkpoint commit-tree failed: %s (%w)", strings.TrimSpace(stderr), err)
	}
	commitHash := strings.TrimSpace(commitOut)

	if _, stderr, err := runShadowGit(store, "", "", "update-ref", ref, commitHash); err != nil {
		return "", fmt.Errorf("checkpoint update-ref failed: %s (%w)", strings.TrimSpace(stderr), err)
	}

	// Update project metadata.
	metaPath := m.projectMetaPath(hash16)
	meta := projectMeta{WorkDir: absDir, CreatedAt: now, LastTouch: now}
	if raw, err := os.ReadFile(metaPath); err == nil {
		var prev projectMeta
		if json.Unmarshal(raw, &prev) == nil && prev.CreatedAt != "" {
			meta.CreatedAt = prev.CreatedAt
		}
	}
	if b, err := json.MarshalIndent(meta, "", "  "); err == nil {
		_ = os.WriteFile(metaPath, b, 0o644)
	}

	if _, hasBase := m.sessionBaseline[hash16]; !hasBase {
		m.sessionBaseline[hash16] = commitHash
	}
	return commitHash, nil
}

// List returns checkpoints for workDir newest-first (numbered 1..N).
func (m *Manager) List(workDir string) []Entry {
	if m == nil || strings.TrimSpace(workDir) == "" {
		return nil
	}
	absDir, err := filepath.Abs(strings.TrimSpace(workDir))
	if err != nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listForHashLocked(projectHash(absDir), absDir)
}

// ListAll returns checkpoints across all recorded projects newest-first.
func (m *Manager) ListAll() []Entry {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	projDir := filepath.Join(m.storeDir(), projectsDirName)
	files, err := os.ReadDir(projDir)
	if err != nil {
		return nil
	}
	var all []Entry
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		hash16 := strings.TrimSuffix(f.Name(), ".json")
		raw, err := os.ReadFile(filepath.Join(projDir, f.Name()))
		if err != nil {
			continue
		}
		var meta projectMeta
		if json.Unmarshal(raw, &meta) != nil {
			continue
		}
		all = append(all, m.listForHashLocked(hash16, meta.WorkDir)...)
	}
	sort.Slice(all, func(i, j int) bool {
		return all[i].Timestamp > all[j].Timestamp
	})
	for i := range all {
		all[i].Number = i + 1
	}
	return all
}

func (m *Manager) listForHashLocked(hash16, workDir string) []Entry {
	store := m.storeDir()
	ref := m.refName(hash16)
	out, _, err := runShadowGit(store, "", "", "log", fmt.Sprintf("-n%d", m.maxSnapshots), "--format=%H\t%h\t%cI\t%s", ref)
	if err != nil || strings.TrimSpace(out) == "" {
		return nil
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	entries := make([]Entry, 0, len(lines))
	for i, line := range lines {
		parts := strings.SplitN(line, "\t", 4)
		if len(parts) < 4 {
			continue
		}
		entries = append(entries, Entry{
			Number:    i + 1,
			Hash:      parts[0],
			ShortHash: parts[1],
			Timestamp: parts[2],
			Reason:    parts[3],
			WorkDir:   workDir,
		})
	}
	return entries
}

// SessionBaseline returns the earliest checkpoint hash captured in this session for workDir
// (or the oldest available checkpoint if none was recorded in this process yet).
func (m *Manager) SessionBaseline(workDir string) string {
	if m == nil || strings.TrimSpace(workDir) == "" {
		return ""
	}
	absDir, err := filepath.Abs(strings.TrimSpace(workDir))
	if err != nil {
		return ""
	}
	hash16 := projectHash(absDir)
	m.mu.Lock()
	base := m.sessionBaseline[hash16]
	m.mu.Unlock()
	if base != "" {
		return base
	}
	entries := m.List(absDir)
	if len(entries) == 0 {
		return ""
	}
	return entries[len(entries)-1].Hash
}

// Diff compares targetHash against the current working tree of workDir.
func (m *Manager) Diff(workDir, targetHash string, statOnly bool) DiffResult {
	if m == nil {
		return DiffResult{Error: "checkpoint manager not initialized"}
	}
	absDir, err := filepath.Abs(strings.TrimSpace(workDir))
	if err != nil {
		return DiffResult{Error: err.Error()}
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	hash16 := projectHash(absDir)
	store := m.storeDir()
	idxFile := m.indexPath(hash16)

	// Refresh index to see untracked files too.
	_, _, _ = runShadowGit(store, absDir, idxFile, "add", "-A")
	statOut, stderr, err := runShadowGit(store, absDir, idxFile, "diff", "--cached", "--stat", targetHash)
	if err != nil {
		return DiffResult{Error: fmt.Sprintf("checkpoint diff failed: %s", strings.TrimSpace(stderr))}
	}
	diffOut := ""
	if !statOnly {
		diffOut, _, _ = runShadowGit(store, absDir, idxFile, "diff", "--cached", targetHash)
	}
	return DiffResult{
		Success: true,
		Stat:    strings.TrimRight(statOut, "\n"),
		Diff:    strings.TrimRight(diffOut, "\n"),
	}
}

// Restore restores workDir (or a single filePath) back to targetHash.
// Before restoring, it saves a safety pre-restore checkpoint.
func (m *Manager) Restore(workDir, targetHash, filePath string, restoreAll bool) RestoreResult {
	if m == nil {
		return RestoreResult{Error: "checkpoint manager not initialized"}
	}
	absDir, err := filepath.Abs(strings.TrimSpace(workDir))
	if err != nil {
		return RestoreResult{Error: err.Error()}
	}

	// Save a pre-restore safety snapshot first.
	preHash, _ := m.Create(absDir, "pre-rollback safety snapshot")

	m.mu.Lock()
	defer m.mu.Unlock()

	hash16 := projectHash(absDir)
	store := m.storeDir()
	idxFile := m.indexPath(hash16)

	// Look up commit subject for reporting.
	reason := ""
	if subj, _, err := runShadowGit(store, "", "", "show", "-s", "--format=%s", targetHash); err == nil {
		reason = strings.TrimSpace(subj)
	}

	if strings.TrimSpace(filePath) != "" {
		rel := strings.TrimSpace(filePath)
		if filepath.IsAbs(rel) {
			if r, err := filepath.Rel(absDir, rel); err == nil {
				rel = r
			}
		}
		if _, stderr, err := runShadowGit(store, absDir, idxFile, "checkout", targetHash, "--", rel); err != nil {
			return RestoreResult{Error: fmt.Sprintf("restore %s failed: %s", rel, strings.TrimSpace(stderr))}
		}
		return RestoreResult{
			Success:        true,
			RestoredTo:     shortHash(targetHash),
			Reason:         reason,
			PreRestoreHash: shortHash(preHash),
			FilePath:       rel,
		}
	}

	// Find files present in current tree but absent from targetHash so we can remove agent-created files on full restore.
	var toRemove []string
	if restoreAll && preHash != "" {
		if diffNames, _, err := runShadowGit(store, absDir, idxFile, "diff", "--name-only", "--diff-filter=A", targetHash, preHash); err == nil {
			for _, line := range strings.Split(strings.TrimSpace(diffNames), "\n") {
				line = strings.TrimSpace(line)
				if line != "" {
					toRemove = append(toRemove, line)
				}
			}
		}
	}

	if _, stderr, err := runShadowGit(store, absDir, idxFile, "checkout", targetHash, "--", "."); err != nil {
		return RestoreResult{Error: fmt.Sprintf("restore failed: %s", strings.TrimSpace(stderr))}
	}
	for _, rel := range toRemove {
		_ = os.Remove(filepath.Join(absDir, rel))
	}

	return RestoreResult{
		Success:        true,
		RestoredTo:     shortHash(targetHash),
		Reason:         reason,
		PreRestoreHash: shortHash(preHash),
	}
}

func shortHash(h string) string {
	h = strings.TrimSpace(h)
	if len(h) > 8 {
		return h[:8]
	}
	return h
}
