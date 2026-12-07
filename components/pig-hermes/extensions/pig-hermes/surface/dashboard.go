package surface

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/MichaelKinsy/PiG/extensions/sdk/clihook"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/memory"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/safety"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/agents"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/sessions"
)

const (
	defaultDashboardHost = "127.0.0.1"
	defaultDashboardPort = 8787
	maxDashboardBody     = 2 << 20 // 2 MiB
)

func runDashboardSubcommand(env clihook.Env, args []string) int {
	return runDashboardCLIWithIO(args, envOut(env), envErr(env))
}

// runDashboardCLI launches the embedded Hermes Web Dashboard HTTP server using
// discard writers when invoked outside clihook (use runDashboardSubcommand or
// runDashboardCLIWithIO for explicit streams).
func runDashboardCLI(args []string) int {
	return runDashboardCLIWithIO(args, io.Discard, io.Discard)
}

func runDashboardCLIWithIO(args []string, out, errOut io.Writer) int {
	host := defaultDashboardHost
	port := defaultDashboardPort
	noOpen := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-h" || arg == "--help":
			fmt.Fprintln(out, "Usage: pig-hermes dashboard [--port 8787] [--host 127.0.0.1] [--no-open]")
			fmt.Fprintln(out, "  --port N     TCP port to bind (default 8787; 0 for ephemeral)")
			fmt.Fprintln(out, "  --host ADDR  Bind address (default 127.0.0.1; loopback-only by default)")
			fmt.Fprintln(out, "  --no-open    Do not automatically open the browser")
			return 0
		case arg == "--no-open":
			noOpen = true
		case arg == "--port":
			if i+1 >= len(args) {
				fmt.Fprintln(errOut, "dashboard: --port requires a value")
				return 2
			}
			i++
			n, err := parseDashboardPort(args[i])
			if err != nil {
				fmt.Fprintf(errOut, "dashboard: %v\n", err)
				return 2
			}
			port = n
		case strings.HasPrefix(arg, "--port="):
			n, err := parseDashboardPort(strings.TrimPrefix(arg, "--port="))
			if err != nil {
				fmt.Fprintf(errOut, "dashboard: %v\n", err)
				return 2
			}
			port = n
		case arg == "--host":
			if i+1 >= len(args) {
				fmt.Fprintln(errOut, "dashboard: --host requires a value")
				return 2
			}
			i++
			host = strings.TrimSpace(args[i])
		case strings.HasPrefix(arg, "--host="):
			host = strings.TrimSpace(strings.TrimPrefix(arg, "--host="))
		default:
			fmt.Fprintf(errOut, "dashboard: unknown flag %q\n", arg)
			return 2
		}
	}

	if host == "" {
		host = defaultDashboardHost
	}

	p := paths.ResolveProfilePaths("")
	cfg, err := config.Load(p.ConfigFile, p.EnvFile)
	if err != nil || cfg == nil {
		cfg = config.Default()
	}
	memStore := memory.NewStore(p.MemoriesDir, cfg.MemoryLimit, cfg.UserLimit)

	addr := net.JoinHostPort(host, strconv.Itoa(port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintf(errOut, "dashboard: listen %s: %v\n", addr, err)
		return 1
	}

	actualPort := port
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok {
		actualPort = tcpAddr.Port
	}
	displayHost := host
	if displayHost == "0.0.0.0" || displayHost == "::" {
		displayHost = "127.0.0.1"
	}
	url := fmt.Sprintf("http://%s:%d", displayHost, actualPort)
	fmt.Fprintf(out, "Hermes Dashboard listening on %s\n", url)

	if !noOpen {
		openDashboardBrowser(url)
	}

	srv := &http.Server{
		Handler:           newDashboardHandler(p, cfg, memStore),
		ReadHeaderTimeout: 10 * time.Second,
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ln)
	}()

	select {
	case <-sigCh:
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		return 0
	case serveErr := <-errCh:
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			fmt.Fprintf(errOut, "dashboard: server error: %v\n", serveErr)
			return 1
		}
		return 0
	}
}

func parseDashboardPort(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 || n > 65535 {
		return 0, fmt.Errorf("invalid --port %q (must be 0-65535)", s)
	}
	return n, nil
}

func openDashboardBrowser(url string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "open", url)
	case "windows":
		cmd = exec.CommandContext(ctx, "rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.CommandContext(ctx, "xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return
	}
	go func() {
		defer cancel()
		_ = cmd.Wait()
	}()
}

// ── HTTP handler & API endpoints ─────────────────────────────────────────────

type dashboardServer struct {
	paths    paths.ProfilePaths
	cfg      *config.Config
	memStore *memory.Store
}

// newDashboardHandler constructs the HTTP handler for the embedded Hermes Web Dashboard.
func newDashboardHandler(p paths.ProfilePaths, cfg *config.Config, memStore *memory.Store) http.Handler {
	if cfg == nil {
		var err error
		cfg, err = config.Load(p.ConfigFile, p.EnvFile)
		if err != nil || cfg == nil {
			cfg = config.Default()
		}
	}
	if memStore == nil {
		memStore = memory.NewStore(p.MemoriesDir, cfg.MemoryLimit, cfg.UserLimit)
	}
	ds := &dashboardServer{
		paths:    p,
		cfg:      cfg,
		memStore: memStore,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", ds.handleIndex)
	mux.HandleFunc("/api/overview", ds.handleOverview)
	mux.HandleFunc("/api/memory", ds.handleMemory)
	mux.HandleFunc("/api/skills", ds.handleSkills)
	mux.HandleFunc("/api/cron", ds.handleCron)
	mux.HandleFunc("/api/config", ds.handleConfig)
	mux.HandleFunc("/api/sessions", ds.handleSessions)
	return mux
}

func writeDashboardJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	var generic any
	if b, err := json.Marshal(v); err == nil && json.Unmarshal(b, &generic) == nil {
		v = safety.RedactStructured(generic)
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeDashboardError(w http.ResponseWriter, status int, msg string) {
	writeDashboardJSON(w, status, map[string]string{"error": msg})
}

func (ds *dashboardServer) loadCurrentConfig() *config.Config {
	loaded, err := config.Load(ds.paths.ConfigFile, ds.paths.EnvFile)
	if err == nil && loaded != nil {
		return loaded
	}
	if ds.cfg != nil {
		return ds.cfg
	}
	return config.Default()
}

func (ds *dashboardServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeDashboardError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = io.WriteString(w, dashboardHTML)
	}
}

// ── /api/overview ────────────────────────────────────────────────────────────

type dashboardOverviewResponse struct {
	Home            string `json:"home"`
	RootHome        string `json:"root_home"`
	Profile         string `json:"profile"`
	ConfigPath      string `json:"config_path"`
	ConfigExists    bool   `json:"config_exists"`
	SoulPath        string `json:"soul_path"`
	SoulExists      bool   `json:"soul_exists"`
	Model           string `json:"model"`
	Provider        string `json:"provider"`
	Skin            string `json:"skin"`
	Toolset         string `json:"toolset"`
	UpstreamVersion string `json:"upstream_version"`
	Counts          struct {
		Skills        int `json:"skills"`
		MemoryEntries int `json:"memory_entries"`
		UserEntries   int `json:"user_entries"`
		CronJobs      int `json:"cron_jobs"`
		Sessions      int `json:"sessions"`
	} `json:"counts"`
	MemoryUsage struct {
		MemoryChars int `json:"memory_chars"`
		MemoryLimit int `json:"memory_limit"`
		UserChars   int `json:"user_chars"`
		UserLimit   int `json:"user_limit"`
	} `json:"memory_usage"`
}

func fileExists(path string) bool {
	if path == "" {
		return false
	}
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}

func (ds *dashboardServer) handleOverview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeDashboardError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	cfg := ds.loadCurrentConfig()
	memEntries, memUsed, memLimit, _ := ds.memStore.ReadLive(memory.TargetMemory)
	userEntries, userUsed, userLimit, _ := ds.memStore.ReadLive(memory.TargetUser)
	skills := discoverSkills(ds.paths.SkillsDir)
	jobs, _ := agents.NewCronStore(ds.paths.CronJobsFile).List(true)
	sessRecs, _ := collectDashboardSessions(ds.paths)

	var resp dashboardOverviewResponse
	resp.Home = ds.paths.Home
	resp.RootHome = ds.paths.RootHome
	resp.Profile = ds.paths.ProfileName
	if resp.Profile == "" {
		resp.Profile = "default"
	}
	resp.ConfigPath = ds.paths.ConfigFile
	resp.ConfigExists = fileExists(ds.paths.ConfigFile)
	resp.SoulPath = ds.paths.SoulFile
	resp.SoulExists = fileExists(ds.paths.SoulFile)
	resp.Model = cfg.Model
	resp.Provider = cfg.Provider
	resp.Skin = cfg.Skin
	resp.Toolset = cfg.Toolset
	resp.UpstreamVersion = config.UpstreamVersion

	resp.Counts.Skills = len(skills)
	resp.Counts.MemoryEntries = len(memEntries)
	resp.Counts.UserEntries = len(userEntries)
	resp.Counts.CronJobs = len(jobs)
	resp.Counts.Sessions = len(sessRecs)

	resp.MemoryUsage.MemoryChars = memUsed
	resp.MemoryUsage.MemoryLimit = memLimit
	resp.MemoryUsage.UserChars = userUsed
	resp.MemoryUsage.UserLimit = userLimit

	writeDashboardJSON(w, http.StatusOK, resp)
}

// ── /api/memory ──────────────────────────────────────────────────────────────

type dashboardMemoryDoc struct {
	Content string   `json:"content"`
	Entries []string `json:"entries"`
	Chars   int      `json:"chars"`
	Limit   int      `json:"limit"`
	Percent int      `json:"percent"`
	Path    string   `json:"path"`
}

type dashboardMemoryResponse struct {
	Memory dashboardMemoryDoc `json:"memory"`
	User   dashboardMemoryDoc `json:"user"`
}

type dashboardMemoryUpdateRequest struct {
	Target  string  `json:"target,omitempty"`  // "memory" or "user"
	Content *string `json:"content,omitempty"` // used with Target
	Memory  *string `json:"memory,omitempty"`  // optional direct MEMORY.md content
	User    *string `json:"user,omitempty"`    // optional direct USER.md content
}

func (ds *dashboardServer) buildMemoryResponse() dashboardMemoryResponse {
	memEntries, memUsed, memLimit, _ := ds.memStore.ReadLive(memory.TargetMemory)
	userEntries, userUsed, userLimit, _ := ds.memStore.ReadLive(memory.TargetUser)

	if memEntries == nil {
		memEntries = []string{}
	}
	if userEntries == nil {
		userEntries = []string{}
	}

	memPath := filepath.Join(ds.paths.MemoriesDir, "MEMORY.md")
	userPath := filepath.Join(ds.paths.MemoriesDir, "USER.md")

	memRaw, _ := os.ReadFile(memPath)
	userRaw, _ := os.ReadFile(userPath)

	return dashboardMemoryResponse{
		Memory: dashboardMemoryDoc{
			Content: string(memRaw),
			Entries: memEntries,
			Chars:   memUsed,
			Limit:   memLimit,
			Percent: calcPercent(memUsed, memLimit),
			Path:    memPath,
		},
		User: dashboardMemoryDoc{
			Content: string(userRaw),
			Entries: userEntries,
			Chars:   userUsed,
			Limit:   userLimit,
			Percent: calcPercent(userUsed, userLimit),
			Path:    userPath,
		},
	}
}

func (ds *dashboardServer) handleMemory(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeDashboardJSON(w, http.StatusOK, ds.buildMemoryResponse())

	case http.MethodPut:
		var req dashboardMemoryUpdateRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, maxDashboardBody)).Decode(&req); err != nil {
			writeDashboardError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON body: %v", err))
			return
		}

		updated := false
		if req.Target != "" {
			if req.Content == nil {
				writeDashboardError(w, http.StatusBadRequest, "missing content for target")
				return
			}
			var filename string
			switch strings.ToLower(strings.TrimSpace(req.Target)) {
			case "memory", "memory.md":
				filename = "MEMORY.md"
			case "user", "user.md":
				filename = "USER.md"
			default:
				writeDashboardError(w, http.StatusBadRequest, fmt.Sprintf("invalid target %q (expected memory or user)", req.Target))
				return
			}
			if err := atomicWriteFile(filepath.Join(ds.paths.MemoriesDir, filename), []byte(*req.Content), 0o600); err != nil {
				writeDashboardError(w, http.StatusInternalServerError, fmt.Sprintf("write %s: %v", filename, err))
				return
			}
			updated = true
		}

		if req.Memory != nil {
			if err := atomicWriteFile(filepath.Join(ds.paths.MemoriesDir, "MEMORY.md"), []byte(*req.Memory), 0o600); err != nil {
				writeDashboardError(w, http.StatusInternalServerError, fmt.Sprintf("write MEMORY.md: %v", err))
				return
			}
			updated = true
		}
		if req.User != nil {
			if err := atomicWriteFile(filepath.Join(ds.paths.MemoriesDir, "USER.md"), []byte(*req.User), 0o600); err != nil {
				writeDashboardError(w, http.StatusInternalServerError, fmt.Sprintf("write USER.md: %v", err))
				return
			}
			updated = true
		}

		if !updated {
			writeDashboardError(w, http.StatusBadRequest, "no memory content provided")
			return
		}

		writeDashboardJSON(w, http.StatusOK, ds.buildMemoryResponse())

	default:
		writeDashboardError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// ── /api/skills ──────────────────────────────────────────────────────────────

type dashboardSkillItem struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
}

func (ds *dashboardServer) handleSkills(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeDashboardError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	skills := discoverSkills(ds.paths.SkillsDir)
	items := make([]dashboardSkillItem, 0, len(skills))
	for _, s := range skills {
		if q != "" &&
			!strings.Contains(strings.ToLower(s.Name), q) &&
			!strings.Contains(strings.ToLower(s.Description), q) {
			continue
		}
		items = append(items, dashboardSkillItem{
			Name:        s.Name,
			Description: s.Description,
			Path:        s.Path,
		})
	}
	writeDashboardJSON(w, http.StatusOK, map[string]any{
		"dir":    ds.paths.SkillsDir,
		"count":  len(items),
		"skills": items,
	})
}

// ── /api/cron ────────────────────────────────────────────────────────────────

func (ds *dashboardServer) handleCron(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeDashboardError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	jobs, err := agents.NewCronStore(ds.paths.CronJobsFile).List(true)
	if err != nil {
		writeDashboardError(w, http.StatusInternalServerError, fmt.Sprintf("read cron jobs: %v", err))
		return
	}
	if jobs == nil {
		jobs = []agents.CronJob{}
	}
	writeDashboardJSON(w, http.StatusOK, map[string]any{
		"file":  ds.paths.CronJobsFile,
		"count": len(jobs),
		"jobs":  jobs,
	})
}

// ── /api/config ──────────────────────────────────────────────────────────────

type dashboardConfigResponse struct {
	Path     string            `json:"path"`
	Exists   bool              `json:"exists"`
	Model    string            `json:"model"`
	Provider string            `json:"provider"`
	BaseURL  string            `json:"base_url"`
	Skin     string            `json:"skin"`
	Toolset  string            `json:"toolset"`
	Skins    []string          `json:"skins"`
	Raw      map[string]string `json:"raw"`
	EnvKeys  map[string]string `json:"env_keys"`
}

type dashboardConfigUpdateRequest struct {
	Model    *string `json:"model,omitempty"`
	Provider *string `json:"provider,omitempty"`
	BaseURL  *string `json:"base_url,omitempty"`
	Skin     *string `json:"skin,omitempty"`
	Toolset  *string `json:"toolset,omitempty"`
}

func isDashboardSecretKey(k string) bool {
	u := strings.ToUpper(strings.TrimSpace(k))
	if strings.HasSuffix(u, "_KEY") || strings.HasSuffix(u, "_TOKEN") {
		return true
	}
	return isSecretKey(u)
}

func maskDashboardConfigMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		if isDashboardSecretKey(k) {
			out[k] = redactSecret(v)
		} else {
			out[k] = v
		}
	}
	return out
}

func (ds *dashboardServer) buildConfigResponse() dashboardConfigResponse {
	cfg := ds.loadCurrentConfig()
	rawMasked := maskDashboardConfigMap(cfg.Raw)

	envMasked := map[string]string{}
	if envBytes, err := os.ReadFile(ds.paths.EnvFile); err == nil {
		parsed := config.ParseDotEnv(string(envBytes))
		envMasked = maskDashboardConfigMap(parsed)
	}

	skins := make([]string, len(builtinSkinOrder))
	copy(skins, builtinSkinOrder)

	return dashboardConfigResponse{
		Path:     ds.paths.ConfigFile,
		Exists:   fileExists(ds.paths.ConfigFile),
		Model:    cfg.Model,
		Provider: cfg.Provider,
		BaseURL:  cfg.BaseURL,
		Skin:     cfg.Skin,
		Toolset:  cfg.Toolset,
		Skins:    skins,
		Raw:      rawMasked,
		EnvKeys:  envMasked,
	}
}

func updateConfigYAMLKeys(configFile string, updates map[string]string) error {
	var lines []string
	if raw, err := os.ReadFile(configFile); err == nil {
		trimmed := strings.TrimRight(string(raw), "\n")
		if trimmed != "" {
			lines = strings.Split(trimmed, "\n")
		}
	}

	keys := make([]string, 0, len(updates))
	for k := range updates {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, key := range keys {
		val := strings.ReplaceAll(strings.TrimSpace(updates[key]), "\n", " ")
		prefix := key + ":"
		replaced := false
		for i, l := range lines {
			if strings.HasPrefix(strings.TrimSpace(l), prefix) && !strings.HasPrefix(l, " ") && !strings.HasPrefix(l, "\t") {
				lines[i] = key + ": " + val
				replaced = true
				break
			}
		}
		if !replaced {
			lines = append(lines, key+": "+val)
		}
	}

	out := strings.Join(lines, "\n") + "\n"
	return atomicWriteFile(configFile, []byte(out), 0o600)
}

func (ds *dashboardServer) handleConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeDashboardJSON(w, http.StatusOK, ds.buildConfigResponse())

	case http.MethodPut:
		var req dashboardConfigUpdateRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, maxDashboardBody)).Decode(&req); err != nil {
			writeDashboardError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON body: %v", err))
			return
		}

		updates := make(map[string]string)
		if req.Model != nil {
			updates["model"] = strings.TrimSpace(*req.Model)
		}
		if req.Provider != nil {
			updates["provider"] = strings.TrimSpace(*req.Provider)
		}
		if req.BaseURL != nil {
			updates["base_url"] = strings.TrimSpace(*req.BaseURL)
		}
		if req.Skin != nil {
			updates["skin"] = strings.TrimSpace(*req.Skin)
		}
		if req.Toolset != nil {
			updates["toolset"] = strings.TrimSpace(*req.Toolset)
		}
		if len(updates) == 0 {
			writeDashboardError(w, http.StatusBadRequest, "no config fields provided")
			return
		}

		if err := updateConfigYAMLKeys(ds.paths.ConfigFile, updates); err != nil {
			writeDashboardError(w, http.StatusInternalServerError, fmt.Sprintf("write config.yaml: %v", err))
			return
		}
		if reloaded, err := config.Load(ds.paths.ConfigFile, ds.paths.EnvFile); err == nil && reloaded != nil {
			ds.cfg = reloaded
		}
		writeDashboardJSON(w, http.StatusOK, ds.buildConfigResponse())

	default:
		writeDashboardError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// ── /api/sessions ────────────────────────────────────────────────────────────

type dashboardSessionItem struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Source       string `json:"source"`
	Model        string `json:"model"`
	StartedAt    string `json:"started_at,omitempty"`
	UpdatedAt    string `json:"updated_at,omitempty"`
	Pinned       bool   `json:"pinned"`
	MessageCount int    `json:"message_count"`
}

func (ds *dashboardServer) handleSessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeDashboardError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	recs, totalBytes := collectDashboardSessions(ds.paths)
	items := make([]dashboardSessionItem, 0, len(recs))
	for _, rec := range recs {
		var started, updated string
		if !rec.StartedAt.IsZero() {
			started = rec.StartedAt.UTC().Format(time.RFC3339)
		}
		if !rec.UpdatedAt.IsZero() {
			updated = rec.UpdatedAt.UTC().Format(time.RFC3339)
		}
		items = append(items, dashboardSessionItem{
			ID:           rec.ID,
			Title:        rec.Title,
			Source:       rec.Source,
			Model:        rec.Model,
			StartedAt:    started,
			UpdatedAt:    updated,
			Pinned:       rec.Pinned,
			MessageCount: len(rec.Messages),
		})
	}
	writeDashboardJSON(w, http.StatusOK, map[string]any{
		"count":       len(items),
		"total_bytes": totalBytes,
		"sessions":    items,
	})
}

// collectDashboardSessions scans the profile's sessions/ directory and state.db
// without walking unrelated global PiG session directories.
func collectDashboardSessions(p paths.ProfilePaths) ([]cliSessionRecord, int64) {
	meta := loadSessionMeta(p)
	var records []cliSessionRecord
	seenID := make(map[string]bool)
	var totalBytes int64

	var dirs []string
	if p.Home != "" {
		dirs = append(dirs, filepath.Join(p.Home, "sessions"))
	}
	if p.RootHome != "" && p.RootHome != p.Home {
		dirs = append(dirs, filepath.Join(p.RootHome, "sessions"))
	}

	for _, dir := range dirs {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		_ = filepath.WalkDir(dir, func(fp string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl") {
				return nil
			}
			if fi, err := d.Info(); err == nil {
				totalBytes += fi.Size()
			}
			ps, err := sessions.ParseSessionFile(fp)
			if err != nil || ps == nil || ps.ID == "" {
				return nil
			}
			if meta.Deleted[ps.ID] || seenID[ps.ID] {
				return nil
			}
			seenID[ps.ID] = true
			title := ps.Title
			if title == "" {
				title = firstUserPreview(ps.Messages)
			}
			if renamed, ok := meta.Renamed[ps.ID]; ok && renamed != "" {
				title = renamed
			}
			records = append(records, cliSessionRecord{
				ID:        ps.ID,
				Title:     title,
				Source:    "hermes",
				Model:     ps.Model,
				FilePath:  ps.FilePath,
				StartedAt: ps.StartedAt,
				UpdatedAt: ps.UpdatedAt,
				Pinned:    meta.Pinned[ps.ID],
				Messages:  ps.Messages,
			})
			return nil
		})
	}

	for _, dbPath := range candidateStateDBPaths(p) {
		if fi, err := os.Stat(dbPath); err == nil && !fi.IsDir() {
			totalBytes += fi.Size()
		}
		for _, rec := range readStateDBSessions(dbPath) {
			if meta.Deleted[rec.ID] || seenID[rec.ID] {
				continue
			}
			seenID[rec.ID] = true
			if renamed, ok := meta.Renamed[rec.ID]; ok && renamed != "" {
				rec.Title = renamed
			}
			rec.Pinned = meta.Pinned[rec.ID]
			records = append(records, rec)
		}
	}

	sort.Slice(records, func(i, j int) bool {
		if !records[i].UpdatedAt.Equal(records[j].UpdatedAt) {
			return records[i].UpdatedAt.After(records[j].UpdatedAt)
		}
		return records[i].ID < records[j].ID
	})
	return records, totalBytes
}

// ── Embedded Zero-Dependency Dashboard SPA ───────────────────────────────────

const dashboardHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>PIG HERMES — Dashboard</title>
<style>
  :root {
    --bg: #101014;
    --surface: #1a1a2e;
    --surface-2: #141422;
    --border: #2a2a44;
    --text: #ececf4;
    --muted: #9898b0;
    --gold: #FFD700;
    --amber: #FFBF00;
    --bronze: #CD7F32;
    --emerald: #25C99B;
    --danger: #f06277;
  }
  * { box-sizing: border-box; }
  body {
    margin: 0;
    background: var(--bg);
    color: var(--text);
    font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Inter", monospace, sans-serif;
    line-height: 1.5;
  }
  header {
    display: flex;
    align-items: center;
    justify-content: space-between;
    padding: 16px 24px;
    background: var(--surface);
    border-bottom: 1px solid var(--border);
    gap: 16px;
    flex-wrap: wrap;
  }
  .brand {
    display: flex;
    align-items: center;
    gap: 12px;
  }
  .brand-title {
    font-weight: 800;
    letter-spacing: 0.08em;
    font-size: 1.15rem;
    color: var(--gold);
  }
  .pig-badge {
    display: inline-flex;
    align-items: center;
    padding: 2px 10px;
    border-radius: 999px;
    font-size: 0.72rem;
    font-weight: 700;
    letter-spacing: 0.06em;
    background: rgba(37, 201, 155, 0.14);
    color: var(--emerald);
    border: 1px solid rgba(37, 201, 155, 0.45);
  }
  .profile-pill {
    font-size: 0.82rem;
    color: var(--amber);
    background: rgba(255, 215, 0, 0.08);
    border: 1px solid rgba(205, 127, 50, 0.45);
    padding: 4px 12px;
    border-radius: 999px;
  }
  nav.tabs {
    display: flex;
    gap: 6px;
    padding: 12px 24px 0;
    background: var(--surface-2);
    border-bottom: 1px solid var(--border);
    overflow-x: auto;
  }
  nav.tabs button {
    background: transparent;
    border: none;
    border-bottom: 2px solid transparent;
    color: var(--muted);
    padding: 10px 16px;
    font-size: 0.9rem;
    font-weight: 600;
    cursor: pointer;
    white-space: nowrap;
    transition: color 0.15s, border-color 0.15s;
  }
  nav.tabs button:hover { color: var(--text); }
  nav.tabs button.active {
    color: var(--gold);
    border-bottom-color: var(--gold);
  }
  main {
    max-width: 1120px;
    margin: 0 auto;
    padding: 24px;
  }
  section.panel { display: none; }
  section.panel.active { display: block; }
  .grid {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(200px, 1fr));
    gap: 16px;
    margin-bottom: 20px;
  }
  .card {
    background: var(--surface);
    border: 1px solid var(--border);
    border-radius: 10px;
    padding: 16px 18px;
  }
  .card h3 {
    margin: 0 0 8px;
    font-size: 0.8rem;
    text-transform: uppercase;
    letter-spacing: 0.08em;
    color: var(--muted);
  }
  .metric {
    font-size: 1.75rem;
    font-weight: 700;
    color: var(--gold);
  }
  .mono {
    font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
    font-size: 0.85rem;
    word-break: break-all;
  }
  .status-ok { color: var(--emerald); font-weight: 600; }
  .status-miss { color: var(--bronze); font-weight: 600; }
  .two-col {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(360px, 1fr));
    gap: 18px;
  }
  textarea, input[type="text"], select {
    width: 100%;
    background: var(--bg);
    color: var(--text);
    border: 1px solid var(--border);
    border-radius: 8px;
    padding: 10px 12px;
    font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
    font-size: 0.86rem;
  }
  textarea { min-height: 280px; resize: vertical; }
  textarea:focus, input:focus, select:focus {
    outline: none;
    border-color: var(--gold);
  }
  .btn {
    background: linear-gradient(135deg, var(--gold), var(--bronze));
    color: #101014;
    border: none;
    border-radius: 8px;
    padding: 9px 18px;
    font-weight: 700;
    cursor: pointer;
    font-size: 0.86rem;
  }
  .btn:hover { filter: brightness(1.08); }
  .btn-secondary {
    background: transparent;
    color: var(--amber);
    border: 1px solid var(--bronze);
  }
  .gauge-track {
    width: 100%;
    height: 8px;
    background: var(--bg);
    border-radius: 999px;
    overflow: hidden;
    margin: 6px 0 12px;
    border: 1px solid var(--border);
  }
  .gauge-fill {
    height: 100%;
    background: linear-gradient(90deg, var(--emerald), var(--gold));
    transition: width 0.2s ease;
  }
  .gauge-fill.warn { background: linear-gradient(90deg, var(--amber), var(--danger)); }
  .row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    margin-bottom: 10px;
  }
  table {
    width: 100%;
    border-collapse: collapse;
    font-size: 0.88rem;
  }
  th, td {
    text-align: left;
    padding: 10px 12px;
    border-bottom: 1px solid var(--border);
  }
  th {
    color: var(--amber);
    font-size: 0.78rem;
    text-transform: uppercase;
    letter-spacing: 0.06em;
  }
  .toast {
    position: fixed;
    right: 20px;
    bottom: 20px;
    background: var(--surface);
    border: 1px solid var(--emerald);
    color: var(--text);
    padding: 10px 16px;
    border-radius: 8px;
    font-size: 0.86rem;
    display: none;
  }
  .toast.error { border-color: var(--danger); }
  .field { margin-bottom: 14px; }
  .field label {
    display: block;
    font-size: 0.8rem;
    color: var(--muted);
    margin-bottom: 6px;
    text-transform: uppercase;
    letter-spacing: 0.05em;
  }
  .empty { color: var(--muted); padding: 18px 0; text-align: center; }
</style>
</head>
<body>
<header>
  <div class="brand">
    <span class="brand-title">⚕ PIG HERMES</span>
    <span class="pig-badge">PiG · SINGLE-BINARY</span>
  </div>
  <div class="profile-pill" id="header-profile">profile: default</div>
</header>

<nav class="tabs" role="tablist">
  <button class="active" data-tab="overview">Overview</button>
  <button data-tab="memory">Memory</button>
  <button data-tab="skills">Skills</button>
  <button data-tab="cron">Cron</button>
  <button data-tab="config">Config &amp; Models</button>
  <button data-tab="sessions">Sessions</button>
</nav>

<main>
  <section id="tab-overview" class="panel active">
    <div class="grid">
      <div class="card"><h3>Skills</h3><div class="metric" id="ov-skills">-</div></div>
      <div class="card"><h3>Memories</h3><div class="metric" id="ov-memories">-</div></div>
      <div class="card"><h3>Cron Jobs</h3><div class="metric" id="ov-cron">-</div></div>
      <div class="card"><h3>Sessions</h3><div class="metric" id="ov-sessions">-</div></div>
    </div>
    <div class="card">
      <h3>Environment &amp; Profile Status</h3>
      <table>
        <tbody>
          <tr><th>Hermes Home</th><td class="mono" id="ov-home">-</td></tr>
          <tr><th>Active Profile</th><td class="mono" id="ov-profile">-</td></tr>
          <tr><th>config.yaml</th><td id="ov-config">-</td></tr>
          <tr><th>SOUL.md</th><td id="ov-soul">-</td></tr>
          <tr><th>Active Model</th><td class="mono" id="ov-model">-</td></tr>
          <tr><th>Skin / Toolset</th><td class="mono" id="ov-skin">-</td></tr>
        </tbody>
      </table>
    </div>
  </section>

  <section id="tab-memory" class="panel">
    <div class="two-col">
      <div class="card">
        <div class="row">
          <h3>MEMORY.md</h3>
          <span class="mono" id="mem-budget">0 / 2200</span>
        </div>
        <div class="gauge-track"><div class="gauge-fill" id="mem-gauge" style="width:0%"></div></div>
        <textarea id="mem-editor" placeholder="Curated agent memories separated by §"></textarea>
        <div class="row" style="margin-top:12px;">
          <span class="mono" id="mem-path" style="color:var(--muted)"></span>
          <button class="btn" id="save-memory">Save MEMORY.md</button>
        </div>
      </div>
      <div class="card">
        <div class="row">
          <h3>USER.md</h3>
          <span class="mono" id="user-budget">0 / 1375</span>
        </div>
        <div class="gauge-track"><div class="gauge-fill" id="user-gauge" style="width:0%"></div></div>
        <textarea id="user-editor" placeholder="User preferences &amp; profile notes"></textarea>
        <div class="row" style="margin-top:12px;">
          <span class="mono" id="user-path" style="color:var(--muted)"></span>
          <button class="btn" id="save-user">Save USER.md</button>
        </div>
      </div>
    </div>
  </section>

  <section id="tab-skills" class="panel">
    <div class="card">
      <div class="row">
        <h3>Installed Skills</h3>
        <input type="text" id="skills-search" placeholder="Search skills..." style="max-width:300px;">
      </div>
      <table>
        <thead><tr><th>Name</th><th>Description</th><th>Path</th></tr></thead>
        <tbody id="skills-body"><tr><td colspan="3" class="empty">Loading...</td></tr></tbody>
      </table>
    </div>
  </section>

  <section id="tab-cron" class="panel">
    <div class="card">
      <div class="row">
        <h3>Scheduled Cron Jobs</h3>
        <button class="btn btn-secondary" id="refresh-cron">Refresh</button>
      </div>
      <table>
        <thead><tr><th>ID</th><th>Name / Prompt</th><th>Schedule</th><th>State</th><th>Next Run</th></tr></thead>
        <tbody id="cron-body"><tr><td colspan="5" class="empty">Loading...</td></tr></tbody>
      </table>
    </div>
  </section>

  <section id="tab-config" class="panel">
    <div class="two-col">
      <div class="card">
        <h3>Model, Provider &amp; Skin</h3>
        <div class="field"><label for="cfg-provider">Provider</label><input type="text" id="cfg-provider"></div>
        <div class="field"><label for="cfg-model">Model</label><input type="text" id="cfg-model"></div>
        <div class="field"><label for="cfg-baseurl">Base URL</label><input type="text" id="cfg-baseurl"></div>
        <div class="field"><label for="cfg-skin">Skin</label><select id="cfg-skin"></select></div>
        <div class="field"><label for="cfg-toolset">Toolset</label><input type="text" id="cfg-toolset"></div>
        <button class="btn" id="save-config">Save config.yaml</button>
      </div>
      <div class="card">
        <h3>Resolved Keys (Secrets Masked)</h3>
        <table>
          <thead><tr><th>Key</th><th>Value</th></tr></thead>
          <tbody id="cfg-raw-body"><tr><td colspan="2" class="empty">Loading...</td></tr></tbody>
        </table>
      </div>
    </div>
  </section>

  <section id="tab-sessions" class="panel">
    <div class="card">
      <div class="row">
        <h3>Recent Sessions</h3>
        <button class="btn btn-secondary" id="refresh-sessions">Refresh</button>
      </div>
      <table>
        <thead><tr><th>Title</th><th>Source</th><th>Model</th><th>Messages</th><th>Updated</th><th>ID</th></tr></thead>
        <tbody id="sessions-body"><tr><td colspan="6" class="empty">Loading...</td></tr></tbody>
      </table>
    </div>
  </section>
</main>

<div class="toast" id="toast"></div>

<script>
(function() {
  const $ = (id) => document.getElementById(id);
  function showToast(msg, isErr) {
    const t = $("toast");
    t.textContent = msg;
    t.className = "toast" + (isErr ? " error" : "");
    t.style.display = "block";
    clearTimeout(t._timer);
    t._timer = setTimeout(() => { t.style.display = "none"; }, 2800);
  }
  function esc(s) {
    return String(s == null ? "" : s)
      .replace(/&/g, "&amp;").replace(/</g, "&lt;")
      .replace(/>/g, "&gt;").replace(/"/g, "&quot;");
  }
  async function api(path, opts) {
    const res = await fetch(path, opts);
    const data = await res.json();
    if (!res.ok) throw new Error(data.error || ("HTTP " + res.status));
    return data;
  }

  document.querySelectorAll("nav.tabs button").forEach((btn) => {
    btn.addEventListener("click", () => {
      document.querySelectorAll("nav.tabs button").forEach((b) => b.classList.remove("active"));
      document.querySelectorAll("section.panel").forEach((p) => p.classList.remove("active"));
      btn.classList.add("active");
      $("tab-" + btn.dataset.tab).classList.add("active");
      loadTab(btn.dataset.tab);
    });
  });

  async function loadOverview() {
    const d = await api("/api/overview");
    $("header-profile").textContent = "profile: " + d.profile;
    $("ov-skills").textContent = d.counts.skills;
    $("ov-memories").textContent = d.counts.memory_entries + d.counts.user_entries;
    $("ov-cron").textContent = d.counts.cron_jobs;
    $("ov-sessions").textContent = d.counts.sessions;
    $("ov-home").textContent = d.home;
    $("ov-profile").textContent = d.profile;
    $("ov-config").innerHTML = (d.config_exists ? '<span class="status-ok">present</span> ' : '<span class="status-miss">missing</span> ') + '<span class="mono">' + esc(d.config_path) + '</span>';
    $("ov-soul").innerHTML = (d.soul_exists ? '<span class="status-ok">present</span> ' : '<span class="status-miss">missing</span> ') + '<span class="mono">' + esc(d.soul_path) + '</span>';
    $("ov-model").textContent = (d.provider ? d.provider + " / " : "") + (d.model || "(default)");
    $("ov-skin").textContent = (d.skin || "default") + " · " + (d.toolset || "default");
  }

  function renderMemory(d) {
    $("mem-editor").value = d.memory.content || "";
    $("user-editor").value = d.user.content || "";
    $("mem-budget").textContent = d.memory.chars + " / " + d.memory.limit + " chars (" + d.memory.percent + "%)";
    $("user-budget").textContent = d.user.chars + " / " + d.user.limit + " chars (" + d.user.percent + "%)";
    $("mem-path").textContent = d.memory.path || "";
    $("user-path").textContent = d.user.path || "";
    const mp = Math.min(100, d.memory.percent || 0);
    const up = Math.min(100, d.user.percent || 0);
    $("mem-gauge").style.width = mp + "%";
    $("mem-gauge").className = "gauge-fill" + (mp >= 85 ? " warn" : "");
    $("user-gauge").style.width = up + "%";
    $("user-gauge").className = "gauge-fill" + (up >= 85 ? " warn" : "");
  }

  async function loadMemory() {
    renderMemory(await api("/api/memory"));
  }

  async function saveMemoryTarget(target, content) {
    try {
      const d = await api("/api/memory", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ target, content })
      });
      renderMemory(d);
      showToast("Saved " + (target === "memory" ? "MEMORY.md" : "USER.md"));
    } catch (e) {
      showToast(e.message, true);
    }
  }
  $("save-memory").addEventListener("click", () => saveMemoryTarget("memory", $("mem-editor").value));
  $("save-user").addEventListener("click", () => saveMemoryTarget("user", $("user-editor").value));

  async function loadSkills(q) {
    const url = q ? ("/api/skills?q=" + encodeURIComponent(q)) : "/api/skills";
    const d = await api(url);
    const body = $("skills-body");
    if (!d.skills || d.skills.length === 0) {
      body.innerHTML = '<tr><td colspan="3" class="empty">No skills found in ' + esc(d.dir) + '</td></tr>';
      return;
    }
    body.innerHTML = d.skills.map((s) =>
      '<tr><td class="mono">' + esc(s.name) + '</td><td>' + esc(s.description) + '</td><td class="mono">' + esc(s.path) + '</td></tr>'
    ).join("");
  }
  $("skills-search").addEventListener("input", (e) => loadSkills(e.target.value));

  async function loadCron() {
    const d = await api("/api/cron");
    const body = $("cron-body");
    if (!d.jobs || d.jobs.length === 0) {
      body.innerHTML = '<tr><td colspan="5" class="empty">No scheduled cron jobs</td></tr>';
      return;
    }
    body.innerHTML = d.jobs.map((j) => {
      const sched = j.schedule_display || (j.schedule && (j.schedule.display || j.schedule.expr || j.schedule.run_at)) || "-";
      const state = !j.enabled ? "paused" : (j.state || "scheduled");
      return '<tr><td class="mono">' + esc(j.id) + '</td><td>' + esc(j.name || j.prompt) + '</td><td class="mono">' + esc(sched) + '</td><td>' + esc(state) + '</td><td class="mono">' + esc(j.next_run_at || "-") + '</td></tr>';
    }).join("");
  }
  $("refresh-cron").addEventListener("click", loadCron);

  async function loadConfig() {
    const d = await api("/api/config");
    $("cfg-provider").value = d.provider || "";
    $("cfg-model").value = d.model || "";
    $("cfg-baseurl").value = d.base_url || "";
    $("cfg-toolset").value = d.toolset || "";
    const sel = $("cfg-skin");
    sel.innerHTML = (d.skins || ["default"]).map((sk) =>
      '<option value="' + esc(sk) + '"' + (sk === d.skin ? " selected" : "") + '>' + esc(sk) + '</option>'
    ).join("");
    const rows = [];
    Object.keys(d.raw || {}).sort().forEach((k) => rows.push([k, d.raw[k]]));
    Object.keys(d.env_keys || {}).sort().forEach((k) => rows.push([".env:" + k, d.env_keys[k]]));
    const body = $("cfg-raw-body");
    if (rows.length === 0) {
      body.innerHTML = '<tr><td colspan="2" class="empty">No keys set</td></tr>';
      return;
    }
    body.innerHTML = rows.map(([k, v]) =>
      '<tr><td class="mono">' + esc(k) + '</td><td class="mono">' + esc(v) + '</td></tr>'
    ).join("");
  }
  $("save-config").addEventListener("click", async () => {
    try {
      await api("/api/config", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          provider: $("cfg-provider").value,
          model: $("cfg-model").value,
          base_url: $("cfg-baseurl").value,
          skin: $("cfg-skin").value,
          toolset: $("cfg-toolset").value
        })
      });
      await loadConfig();
      showToast("Saved config.yaml");
    } catch (e) {
      showToast(e.message, true);
    }
  });

  async function loadSessions() {
    const d = await api("/api/sessions");
    const body = $("sessions-body");
    if (!d.sessions || d.sessions.length === 0) {
      body.innerHTML = '<tr><td colspan="6" class="empty">No sessions found</td></tr>';
      return;
    }
    body.innerHTML = d.sessions.map((s) =>
      '<tr><td>' + (s.pinned ? "★ " : "") + esc(s.title || "(untitled)") + '</td><td>' + esc(s.source) + '</td><td class="mono">' + esc(s.model || "-") + '</td><td>' + esc(s.message_count) + '</td><td class="mono">' + esc(s.updated_at || "-") + '</td><td class="mono">' + esc(s.id) + '</td></tr>'
    ).join("");
  }
  $("refresh-sessions").addEventListener("click", loadSessions);

  function loadTab(tab) {
    if (tab === "overview") loadOverview().catch((e) => showToast(e.message, true));
    if (tab === "memory") loadMemory().catch((e) => showToast(e.message, true));
    if (tab === "skills") loadSkills($("skills-search").value).catch((e) => showToast(e.message, true));
    if (tab === "cron") loadCron().catch((e) => showToast(e.message, true));
    if (tab === "config") loadConfig().catch((e) => showToast(e.message, true));
    if (tab === "sessions") loadSessions().catch((e) => showToast(e.message, true));
  }
  loadOverview().catch((e) => showToast(e.message, true));
})();
</script>
</body>
</html>
`
