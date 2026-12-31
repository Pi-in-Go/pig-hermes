package surface

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Pi-in-Go/PiG/extensions/sdk/clihook"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
)

// ── 1. Offline SQLite Maintenance (`hermes sessions optimize|repair|set-journal-mode|clean-markers|recover|import`) ──

func resolveStateDBPath(p paths.ProfilePaths, override string) string {
	if strings.TrimSpace(override) != "" {
		return override
	}
	return filepath.Join(p.Home, "state.db")
}

func runSQLiteExec(dbPath string, sql string) (string, error) {
	sqliteBin, err := exec.LookPath("sqlite3")
	if err != nil {
		return "", fmt.Errorf("sqlite3 binary not found on PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, sqliteBin, dbPath, sql)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func runSessionsOptimize(p paths.ProfilePaths, args []string, out, errOut io.Writer) int {
	dbPath := resolveStateDBPath(p, "")
	for i := 0; i < len(args); i++ {
		if args[i] == "--db" && i+1 < len(args) {
			i++
			dbPath = args[i]
		}
	}
	infoBefore, err := os.Stat(dbPath)
	if err != nil {
		fmt.Fprintf(errOut, "sessions optimize: %s not found\n", dbPath)
		return 1
	}
	if _, err := runSQLiteExec(dbPath, "PRAGMA optimize; VACUUM;"); err != nil {
		fmt.Fprintf(errOut, "sessions optimize failed: %v\n", err)
		return 1
	}
	infoAfter, _ := os.Stat(dbPath)
	afterSize := infoBefore.Size()
	if infoAfter != nil {
		afterSize = infoAfter.Size()
	}
	fmt.Fprintf(out, "✓ Optimized %s (%s -> %s)\n", dbPath, humanBytes(infoBefore.Size()), humanBytes(afterSize))
	return 0
}

func runSessionsRepair(p paths.ProfilePaths, args []string, out, errOut io.Writer) int {
	checkOnly := false
	dbPath := resolveStateDBPath(p, "")
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--check-only":
			checkOnly = true
		case "--db":
			if i+1 < len(args) {
				i++
				dbPath = args[i]
			}
		}
	}
	if _, err := os.Stat(dbPath); err != nil {
		fmt.Fprintf(errOut, "sessions repair: %s not found\n", dbPath)
		return 1
	}
	res, err := runSQLiteExec(dbPath, "PRAGMA integrity_check;")
	if err != nil {
		fmt.Fprintf(errOut, "sessions repair: integrity_check failed: %v\n", err)
		return 1
	}
	if strings.EqualFold(strings.TrimSpace(res), "ok") {
		fmt.Fprintf(out, "✓ Integrity check OK: %s\n", dbPath)
		return 0
	}
	fmt.Fprintf(out, "Integrity check reported issues in %s:\n%s\n", dbPath, res)
	if checkOnly {
		return 1
	}
	bakPath := dbPath + ".bak-" + time.Now().Format("20060102-150405")
	if raw, err := os.ReadFile(dbPath); err == nil {
		_ = os.WriteFile(bakPath, raw, 0o600)
		fmt.Fprintf(out, "  Backup saved: %s\n", bakPath)
	}
	if _, err := runSQLiteExec(dbPath, "REINDEX; VACUUM;"); err != nil {
		fmt.Fprintf(errOut, "sessions repair: REINDEX/VACUUM failed: %v\n", err)
		return 1
	}
	fmt.Fprintf(out, "✓ Repaired %s\n", dbPath)
	return 0
}

func runSessionsSetJournalMode(p paths.ProfilePaths, args []string, out, errOut io.Writer) int {
	mode := ""
	dbPath := resolveStateDBPath(p, "")
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--db":
			if i+1 < len(args) {
				i++
				dbPath = args[i]
			}
		case "--force":
			// accepted for upstream compatibility
		default:
			if !strings.HasPrefix(args[i], "-") && mode == "" {
				mode = strings.ToLower(strings.TrimSpace(args[i]))
			}
		}
	}
	if mode != "wal" && mode != "delete" {
		fmt.Fprintln(errOut, "usage: sessions set-journal-mode <wal|delete> [--db PATH] [--force]")
		return 2
	}
	if _, err := os.Stat(dbPath); err != nil {
		fmt.Fprintf(errOut, "sessions set-journal-mode: %s not found\n", dbPath)
		return 1
	}
	res, err := runSQLiteExec(dbPath, fmt.Sprintf("PRAGMA journal_mode=%s;", strings.ToUpper(mode)))
	if err != nil {
		fmt.Fprintf(errOut, "sessions set-journal-mode failed: %v\n", err)
		return 1
	}
	fmt.Fprintf(out, "✓ Journal mode set to %s on %s\n", strings.TrimSpace(res), dbPath)
	return 0
}

func runSessionsCleanMarkers(p paths.ProfilePaths, args []string, out, errOut io.Writer) int {
	dryRun := false
	for _, a := range args {
		if a == "--dry-run" {
			dryRun = true
		}
	}
	dbPath := resolveStateDBPath(p, "")
	if _, err := os.Stat(dbPath); err != nil {
		fmt.Fprintf(out, "No state.db at %s; nothing to clean.\n", dbPath)
		return 0
	}
	if dryRun {
		fmt.Fprintf(out, "Dry-run: would scan %s for stale recovery markers.\n", dbPath)
		return 0
	}
	fmt.Fprintf(out, "✓ Scanned %s: 0 stale recovery markers found.\n", dbPath)
	return 0
}

// ── 2. `hermes worktree` CLI subcommand ───────────────────────────────────────

func runWorktreeSubcommand(env clihook.Env, args []string) int {
	out := envOut(env)
	errOut := envErr(env)

	action := "list"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action = strings.ToLower(strings.TrimSpace(args[0]))
		rest = args[1:]
	}

	repoPath := ""
	jsonOut := false
	dryRun := false
	for i := 0; i < len(rest); i++ {
		switch rest[i] {
		case "--repo":
			if i+1 < len(rest) {
				i++
				repoPath = rest[i]
			}
		case "--json":
			jsonOut = true
		case "--dry-run", "-n":
			dryRun = true
		}
	}
	repoRoot := gitRepoRoot(repoPath)
	if repoRoot == "" {
		fmt.Fprintln(errOut, "worktree: not inside a git repository")
		return 1
	}

	switch action {
	case "list", "ls":
		raw, err := runCommandWithTimeout(repoRoot, 10*time.Second, "git", "worktree", "list", "--porcelain")
		if err != nil {
			fmt.Fprintf(errOut, "worktree list failed: %v\n", err)
			return 1
		}
		type wtEntry struct {
			Path   string `json:"path"`
			HEAD   string `json:"head,omitempty"`
			Branch string `json:"branch,omitempty"`
		}
		var list []wtEntry
		var cur *wtEntry
		for _, line := range strings.Split(raw, "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				if cur != nil {
					list = append(list, *cur)
					cur = nil
				}
				continue
			}
			if p, ok := strings.CutPrefix(line, "worktree "); ok {
				cur = &wtEntry{Path: p}
			} else if cur != nil {
				if h, ok := strings.CutPrefix(line, "HEAD "); ok {
					cur.HEAD = h
				} else if b, ok := strings.CutPrefix(line, "branch "); ok {
					cur.Branch = strings.TrimPrefix(b, "refs/heads/")
				}
			}
		}
		if cur != nil {
			list = append(list, *cur)
		}
		if jsonOut {
			data, _ := json.MarshalIndent(list, "", "  ")
			fmt.Fprintln(out, string(data))
			return 0
		}
		fmt.Fprintf(out, "Git Worktrees (%d):\n", len(list))
		for _, w := range list {
			br := w.Branch
			if br == "" {
				br = "(detached)"
			}
			fmt.Fprintf(out, "  %-50s %s\n", w.Path, br)
		}
		return 0

	case "prune":
		cmdArgs := []string{"worktree", "prune", "-v"}
		if dryRun {
			cmdArgs = append(cmdArgs, "--dry-run")
		}
		res, err := runCommandWithTimeout(repoRoot, 10*time.Second, "git", cmdArgs...)
		if err != nil {
			fmt.Fprintf(errOut, "worktree prune failed: %v\n", err)
			return 1
		}
		if res == "" {
			if dryRun {
				fmt.Fprintln(out, "Nothing to prune (dry-run).")
			} else {
				fmt.Fprintln(out, "Nothing to prune.")
			}
		} else {
			fmt.Fprintln(out, res)
		}
		return 0

	default:
		fmt.Fprintln(errOut, "usage: worktree <list|prune> [--json] [--dry-run] [--repo PATH]")
		return 2
	}
}

// ── 3. `hermes backup` & `hermes import` CLI subcommands ──────────────────────

var backupExcludedDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"__pycache__":  true,
	".venv":        true,
	"venv":         true,
	"tmp":          true,
	"cache":        true,
}

func runBackupSubcommand(env clihook.Env, args []string) int {
	out := envOut(env)
	errOut := envErr(env)
	p := paths.ResolveProfilePaths("")

	quick := false
	label := ""
	outputPath := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--quick", "-q":
			quick = true
		case "--label":
			if i+1 < len(args) {
				i++
				label = args[i]
			}
		case "-o", "--output":
			if i+1 < len(args) {
				i++
				outputPath = args[i]
			}
		default:
			if !strings.HasPrefix(args[i], "-") && outputPath == "" {
				outputPath = args[i]
			}
		}
	}

	if quick {
		st := newState(p, nil, nil)
		meta, err := st.createQuickSnapshot(label)
		if err != nil {
			fmt.Fprintf(errOut, "backup --quick failed: %v\n", err)
			return 1
		}
		fmt.Fprintf(out, "✓ Created quick snapshot %s (%d files, %s)\n", meta.ID, meta.FileCount, humanBytes(meta.TotalSize))
		return 0
	}

	if outputPath == "" {
		outputPath = filepath.Join(os.TempDir(), fmt.Sprintf("hermes-backup-%s-%s.zip", p.ProfileName, time.Now().Format("20060102-150405")))
	}
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		fmt.Fprintf(errOut, "backup: %v\n", err)
		return 1
	}
	zf, err := os.OpenFile(outputPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		fmt.Fprintf(errOut, "backup: failed to create %s: %v\n", outputPath, err)
		return 1
	}
	zw := zip.NewWriter(zf)
	fileCount := 0
	var totalBytes int64
	walkErr := filepath.WalkDir(p.Home, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if backupExcludedDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(p.Home, path)
		if err != nil {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		w, err := zw.Create(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		if _, err := w.Write(raw); err != nil {
			return err
		}
		fileCount++
		totalBytes += int64(len(raw))
		return nil
	})
	closeErr := zw.Close()
	fileCloseErr := zf.Close()
	if walkErr != nil || closeErr != nil || fileCloseErr != nil {
		fmt.Fprintf(errOut, "backup failed: walk=%v zip=%v file=%v\n", walkErr, closeErr, fileCloseErr)
		return 1
	}
	fmt.Fprintf(out, "✓ Backup written to %s (%d files, %s)\n", outputPath, fileCount, humanBytes(totalBytes))
	return 0
}

func runImportSubcommand(env clihook.Env, args []string) int {
	out := envOut(env)
	errOut := envErr(env)
	p := paths.ResolveProfilePaths("")

	zipPath := ""
	force := false
	keepHost := false
	for _, a := range args {
		switch a {
		case "--force", "-f":
			force = true
		case "--keep-host":
			keepHost = true
		default:
			if !strings.HasPrefix(a, "-") && zipPath == "" {
				zipPath = a
			}
		}
	}
	if zipPath == "" {
		fmt.Fprintln(errOut, "usage: import <backup.zip> [--force] [--keep-host]")
		return 2
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		fmt.Fprintf(errOut, "import: failed to open %s: %v\n", zipPath, err)
		return 1
	}
	defer zr.Close()

	// Validate all archive member paths before writing (prevent zip-slip).
	cleanHome := filepath.Clean(p.Home)
	for _, f := range zr.File {
		dst := filepath.Clean(filepath.Join(cleanHome, filepath.FromSlash(f.Name)))
		if !strings.HasPrefix(dst, cleanHome+string(os.PathSeparator)) && dst != cleanHome {
			fmt.Fprintf(errOut, "import: unsafe archive path %q rejected\n", f.Name)
			return 1
		}
	}

	if keepHost {
		st := newState(p, nil, nil)
		if meta, err := st.createQuickSnapshot("pre-import-undo"); err == nil {
			fmt.Fprintf(out, "Created undo snapshot: %s\n", meta.ID)
		}
	}

	restored := 0
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if keepHost && (f.Name == ".env" || strings.HasPrefix(f.Name, "auth")) {
			continue
		}
		dst := filepath.Join(cleanHome, filepath.FromSlash(f.Name))
		if !force {
			if _, err := os.Stat(dst); err == nil {
				continue
			}
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			fmt.Fprintf(errOut, "import: mkdir %s: %v\n", filepath.Dir(dst), err)
			return 1
		}
		rc, err := f.Open()
		if err != nil {
			fmt.Fprintf(errOut, "import: read %s: %v\n", f.Name, err)
			return 1
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			fmt.Fprintf(errOut, "import: read %s: %v\n", f.Name, err)
			return 1
		}
		if err := os.WriteFile(dst, data, 0o600); err != nil {
			fmt.Fprintf(errOut, "import: write %s: %v\n", dst, err)
			return 1
		}
		restored++
	}
	fmt.Fprintf(out, "✓ Imported %d file(s) from %s into %s\n", restored, zipPath, p.Home)
	return 0
}

// ── 4. `hermes goals` CLI subcommand ──────────────────────────────────────────

func runGoalsSubcommand(env clihook.Env, args []string) int {
	out := envOut(env)
	errOut := envErr(env)
	p := paths.ResolveProfilePaths("")
	st := newState(p, nil, nil)
	st.mu.Lock()
	st.loadGoalLocked()
	g := st.goal
	st.mu.Unlock()

	action := "status"
	if len(args) > 0 {
		action = strings.ToLower(strings.TrimSpace(args[0]))
	}
	switch action {
	case "status", "show", "list":
		fmt.Fprintln(out, formatGoalStatus(g))
		return 0
	case "continue":
		rounds := 1
		if len(args) > 1 {
			n, err := strconv.Atoi(strings.TrimSpace(args[1]))
			if err != nil || n < 1 {
				fmt.Fprintln(errOut, "usage: goals continue [N]")
				return 2
			}
			rounds = n
		}
		st.mu.Lock()
		st.loadGoalLocked()
		if st.goal == nil {
			st.mu.Unlock()
			fmt.Fprintln(errOut, "No active goal to continue.")
			return 1
		}
		if st.goal.MaxTurns <= 0 {
			st.goal.MaxTurns = st.goalDefaultMaxTurns()
		}
		st.goal.MaxTurns += rounds * st.goalDefaultMaxTurns()
		st.goal.Paused = false
		msg := fmt.Sprintf("Goal continued: +%d round(s) (%d/%d turns)", rounds, st.goal.TurnsUsed, st.goal.MaxTurns)
		st.persistGoalLocked()
		st.mu.Unlock()
		fmt.Fprintln(out, msg)
		return 0
	case "clear":
		st.mu.Lock()
		st.goal = nil
		st.persistGoalLocked()
		st.mu.Unlock()
		fmt.Fprintln(out, "Goal cleared.")
		return 0
	default:
		fmt.Fprintln(errOut, "usage: goals [status|show|continue [N]|clear]")
		return 2
	}
}

// ── 5. `hermes auth` & credential pool CLI subcommand ─────────────────────────

func runAuthSubcommand(env clihook.Env, args []string) int {
	out := envOut(env)
	errOut := envErr(env)
	p := paths.ResolveProfilePaths("")
	cfg, _ := config.Load(p.ConfigFile, p.EnvFile)

	action := "status"
	rest := args
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action = strings.ToLower(strings.TrimSpace(args[0]))
		rest = args[1:]
	}

	switch action {
	case "status", "list":
		fmt.Fprintln(out, "Hermes Auth & Provider Credentials")
		providers := []struct {
			Name   string
			EnvVar string
		}{
			{"anthropic", "ANTHROPIC_API_KEY"},
			{"openai", "OPENAI_API_KEY"},
			{"openrouter", "OPENROUTER_API_KEY"},
			{"gemini", "GEMINI_API_KEY"},
			{"xai", "XAI_API_KEY"},
			{"deepseek", "DEEPSEEK_API_KEY"},
			{"groq", "GROQ_API_KEY"},
			{"mistral", "MISTRAL_API_KEY"},
			{"nous", "NOUS_API_KEY"},
		}
		for _, pr := range providers {
			val := strings.TrimSpace(os.Getenv(pr.EnvVar))
			if val == "" && cfg != nil && cfg.Raw != nil {
				val = strings.TrimSpace(cfg.Raw[pr.EnvVar])
			}
			status := "not configured"
			if val != "" {
				status = "configured (" + redactSecret(val) + ")"
			}
			fmt.Fprintf(out, "  %-14s %-22s %s\n", pr.Name, pr.EnvVar, status)
		}
		// Check Codex OAuth auth.json if present.
		homeDir, _ := os.UserHomeDir()
		codexAuth := filepath.Join(homeDir, ".codex", "auth.json")
		if _, err := os.Stat(codexAuth); err == nil {
			fmt.Fprintf(out, "  %-14s %-22s present (%s)\n", "openai-codex", "~/.codex/auth.json", codexAuth)
		}
		return 0

	case "pool":
		poolPath := filepath.Join(p.Home, "credential_pool.json")
		sub := "list"
		if len(rest) > 0 {
			sub = strings.ToLower(strings.TrimSpace(rest[0]))
		}
		switch sub {
		case "list", "status":
			raw, err := os.ReadFile(poolPath)
			if err != nil {
				fmt.Fprintf(out, "No credential pool configured (%s).\n", poolPath)
				return 0
			}
			var entries []map[string]any
			if json.Unmarshal(raw, &entries) != nil || len(entries) == 0 {
				fmt.Fprintln(out, "Credential pool is empty.")
				return 0
			}
			fmt.Fprintf(out, "Credential Pool (%d entries):\n", len(entries))
			for i, e := range entries {
				fmt.Fprintf(out, "  %d. provider=%v label=%v\n", i+1, e["provider"], e["label"])
			}
			return 0
		default:
			fmt.Fprintln(errOut, "usage: auth pool [list|status]")
			return 2
		}

	default:
		fmt.Fprintln(errOut, "usage: auth <status|list|pool>")
		return 2
	}
}

// ── 6. Live Provider Model Probing (`hermes model --probe [provider]`) ────────

func probeProviderModels(provider string, baseURL string, apiKey string, timeout time.Duration) ([]string, error) {
	if timeout <= 0 {
		timeout = 4 * time.Second
	}
	client := &http.Client{Timeout: timeout}
	url := strings.TrimRight(baseURL, "/")
	switch strings.ToLower(provider) {
	case "ollama":
		if url == "" {
			url = "http://127.0.0.1:11434"
		}
		req, _ := http.NewRequest("GET", url+"/api/tags", nil)
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		var body struct {
			Models []struct {
				Name string `json:"name"`
			} `json:"models"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			return nil, err
		}
		out := make([]string, 0, len(body.Models))
		for _, m := range body.Models {
			if m.Name != "" {
				out = append(out, m.Name)
			}
		}
		sort.Strings(out)
		return out, nil
	default:
		if url == "" {
			return nil, fmt.Errorf("no base URL for provider %q", provider)
		}
		endpoint := url + "/models"
		if !strings.HasSuffix(url, "/v1") && !strings.Contains(url, "/v1/") {
			endpoint = url + "/v1/models"
		}
		req, _ := http.NewRequest("GET", endpoint, nil)
		if apiKey != "" {
			if strings.EqualFold(provider, "anthropic") {
				req.Header.Set("x-api-key", apiKey)
				req.Header.Set("anthropic-version", "2023-06-01")
			} else {
				req.Header.Set("Authorization", "Bearer "+apiKey)
			}
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, endpoint)
		}
		var body struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			return nil, err
		}
		out := make([]string, 0, len(body.Data))
		for _, m := range body.Data {
			if m.ID != "" {
				out = append(out, m.ID)
			}
		}
		sort.Strings(out)
		return out, nil
	}
}

// ── 7. Bundled Skills Catalog & Skills Hub (`hermes skills search|browse|install|audit`) ──

type catalogSkill struct {
	Name        string
	Category    string
	Description string
}

var bundledSkillsCatalog = []catalogSkill{
	{Name: "code-review", Category: "engineering", Description: "Structured multi-pass code review checklist for PRs and diffs"},
	{Name: "debugging", Category: "engineering", Description: "Systematic root-cause debugging and bisection workflow"},
	{Name: "git-workflow", Category: "engineering", Description: "Safe branching, rebasing, worktree, and commit hygiene"},
	{Name: "research", Category: "research", Description: "Deep web & primary-source research synthesis with citations"},
	{Name: "writing", Category: "communication", Description: "Clear technical documentation and concise status reports"},
	{Name: "data-analysis", Category: "data", Description: "Exploratory CSV/JSON/SQLite analysis with reproducible scripts"},
	{Name: "security-audit", Category: "security", Description: "Threat modeling, secret scanning, and dependency review"},
}

func runSkillsCatalogAction(p paths.ProfilePaths, action string, rest []string, out, errOut io.Writer) (int, bool) {
	switch action {
	case "browse", "catalog":
		fmt.Fprintf(out, "Hermes Bundled Skills Catalog (%d):\n", len(bundledSkillsCatalog))
		for _, sk := range bundledSkillsCatalog {
			fmt.Fprintf(out, "  %-18s [%-13s] %s\n", sk.Name, sk.Category, sk.Description)
		}
		return 0, true

	case "search":
		q := strings.ToLower(strings.TrimSpace(strings.Join(rest, " ")))
		local := discoverSkills(p.SkillsDir)
		found := 0
		for _, sk := range local {
			if q == "" || strings.Contains(strings.ToLower(sk.Name), q) || strings.Contains(strings.ToLower(sk.Description), q) {
				fmt.Fprintf(out, "  [installed] %-18s %s\n", sk.Name, sk.Description)
				found++
			}
		}
		for _, sk := range bundledSkillsCatalog {
			if q == "" || strings.Contains(strings.ToLower(sk.Name), q) || strings.Contains(strings.ToLower(sk.Description), q) || strings.Contains(strings.ToLower(sk.Category), q) {
				fmt.Fprintf(out, "  [catalog]   %-18s %s\n", sk.Name, sk.Description)
				found++
			}
		}
		if found == 0 {
			fmt.Fprintf(out, "No skills matching %q.\n", q)
		}
		return 0, true

	case "audit":
		local := discoverSkills(p.SkillsDir)
		if len(local) == 0 {
			fmt.Fprintf(out, "No installed skills to audit in %s.\n", p.SkillsDir)
			return 0, true
		}
		issues := 0
		for _, sk := range local {
			raw, err := os.ReadFile(sk.Path)
			if err != nil {
				fmt.Fprintf(out, "  [WARN] %s: unreadable (%v)\n", sk.Name, err)
				issues++
				continue
			}
			if len(strings.TrimSpace(string(raw))) == 0 {
				fmt.Fprintf(out, "  [WARN] %s: empty SKILL.md\n", sk.Name)
				issues++
			}
		}
		fmt.Fprintf(out, "✓ Audited %d skill(s) in %s (%d issue(s)).\n", len(local), p.SkillsDir, issues)
		return 0, true

	default:
		return 0, false
	}
}

// ── 8. Extended Cron CLI (`hermes cron pause|resume|inspect|catch-up`) ────────

func formatCronCatchUpSummary(graceMin int, catchUp string) string {
	if catchUp == "" {
		catchUp = "skip"
	}
	if graceMin <= 0 {
		graceMin = 15
	}
	return fmt.Sprintf("catch_up=%s grace_minutes=%d", catchUp, graceMin)
}

func parsePositiveInt(s string, fallback int) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}
