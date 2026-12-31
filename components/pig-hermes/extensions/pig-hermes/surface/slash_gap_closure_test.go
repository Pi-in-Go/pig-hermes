package surface_test

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/memory"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/surface"
)

func initTestGitRepo(t *testing.T, dir string) {
	t.Helper()
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "-q")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test User")
	runGit("config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "-q", "-m", "initial")
}

type gapHost struct {
	t        *testing.T
	nc       net.Conn
	writeMu  sync.Mutex
	mu       sync.Mutex
	calls    []hostCall
	pending  map[string]chan json.RawMessage
	handlers map[string][]int
	nextID   int
	onCall   func(method string, args map[string]any) (any, string)
	runDone  chan error
}

func setupGapSurface(t *testing.T, p paths.ProfilePaths, cwd string, onCall func(method string, args map[string]any) (any, string)) (*gapHost, paths.ProfilePaths) {
	t.Helper()
	if p.Home == "" {
		home := t.TempDir()
		p = paths.ProfilePaths{
			ProfileName:  "default",
			Home:         home,
			RootHome:     home,
			ProfilesDir:  filepath.Join(home, "profiles"),
			ConfigFile:   filepath.Join(home, "config.yaml"),
			EnvFile:      filepath.Join(home, ".env"),
			MemoriesDir:  filepath.Join(home, "memories"),
			SkillsDir:    filepath.Join(home, "skills"),
			CronDir:      filepath.Join(home, "cron"),
			CronJobsFile: filepath.Join(home, "cron", "jobs.json"),
			SoulFile:     filepath.Join(home, "SOUL.md"),
		}
	}
	if cwd == "" {
		cwd = t.TempDir()
	}
	cfg := config.Default()
	mem := memory.NewStore(p.MemoriesDir, cfg.MemoryLimit, cfg.UserLimit)
	ext := sdk.New("pig-hermes-gap-test")
	surface.Register(ext, p, cfg, mem)

	hostSide, extSide := net.Pipe()
	h := &gapHost{
		t:        t,
		nc:       hostSide,
		pending:  make(map[string]chan json.RawMessage),
		handlers: make(map[string][]int),
		onCall:   onCall,
		runDone:  make(chan error, 1),
	}
	go func() { h.runDone <- ext.RunWithConn(extSide) }()

	first := h.readFrame()
	for first.Type == "call" && first.Call != nil {
		h.answerCall(first)
		first = h.readFrame()
	}
	if first.Type != "register" || first.Register == nil {
		t.Fatalf("expected register frame, got %+v", first)
	}
	for _, hd := range first.Register.Handlers {
		h.handlers[hd.Event] = append(h.handlers[hd.Event], hd.HandlerID)
	}
	stateRaw, _ := json.Marshal(map[string]any{"hasUI": true})
	h.writeFrame(map[string]any{
		"type": "ready",
		"ready": map[string]any{
			"session_name": "",
			"cwd":          cwd,
			"mode":         "tui",
			"width":        80,
			"state":        json.RawMessage(stateRaw),
		},
	})
	go h.serveLoop()
	t.Cleanup(func() {
		h.writeFrame(map[string]any{"type": "shutdown", "shutdown": map[string]any{"reason": "test"}})
		select {
		case <-h.runDone:
		case <-time.After(5 * time.Second):
			t.Errorf("extension did not stop after shutdown")
		}
		_ = h.nc.Close()
	})
	return h, p
}

func (h *gapHost) readFrame() wireFrame {
	var hdr [4]byte
	if _, err := io.ReadFull(h.nc, hdr[:]); err != nil {
		h.t.Fatalf("read header: %v", err)
	}
	buf := make([]byte, binary.BigEndian.Uint32(hdr[:]))
	if _, err := io.ReadFull(h.nc, buf); err != nil {
		h.t.Fatalf("read body: %v", err)
	}
	var f wireFrame
	if err := json.Unmarshal(buf, &f); err != nil {
		h.t.Fatalf("unmarshal frame: %v", err)
	}
	return f
}

func (h *gapHost) writeFrame(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(data)))
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	_, _ = h.nc.Write(hdr[:])
	_, _ = h.nc.Write(data)
}

func (h *gapHost) answerCall(f wireFrame) {
	args := map[string]any{}
	_ = json.Unmarshal(f.Call.Args, &args)
	h.mu.Lock()
	h.calls = append(h.calls, hostCall{Method: f.Call.Method, Args: args})
	h.mu.Unlock()
	go func() {
		var result any = map[string]any{}
		var errMsg string
		if h.onCall != nil {
			result, errMsg = h.onCall(f.Call.Method, args)
		}
		if errMsg != "" {
			h.writeFrame(map[string]any{
				"type":        "call_result",
				"id":          f.ID,
				"call_result": map[string]any{"error": map[string]any{"message": errMsg}},
			})
			return
		}
		if result == nil {
			result = map[string]any{}
		}
		h.writeFrame(map[string]any{
			"type":        "call_result",
			"id":          f.ID,
			"call_result": map[string]any{"result": result},
		})
	}()
}

func (h *gapHost) serveLoop() {
	for {
		var hdr [4]byte
		if _, err := io.ReadFull(h.nc, hdr[:]); err != nil {
			return
		}
		buf := make([]byte, binary.BigEndian.Uint32(hdr[:]))
		if _, err := io.ReadFull(h.nc, buf); err != nil {
			return
		}
		var f wireFrame
		if json.Unmarshal(buf, &f) != nil {
			continue
		}
		switch f.Type {
		case "call":
			if f.Call != nil {
				h.answerCall(f)
			}
		case "response":
			h.mu.Lock()
			ch := h.pending[f.ID]
			delete(h.pending, f.ID)
			h.mu.Unlock()
			if ch == nil || f.Response == nil {
				continue
			}
			ch <- f.Response.Result
		}
	}
}

func (h *gapHost) roundTrip(request map[string]any) json.RawMessage {
	h.t.Helper()
	h.mu.Lock()
	h.nextID++
	id := fmt.Sprintf("r%d", h.nextID)
	ch := make(chan json.RawMessage, 1)
	h.pending[id] = ch
	h.mu.Unlock()

	h.writeFrame(map[string]any{"type": "request", "id": id, "request": request})
	select {
	case res := <-ch:
		return res
	case <-time.After(5 * time.Second):
		h.t.Fatalf("timed out waiting for %v", request["method"])
		return nil
	}
}

func (h *gapHost) runCommand(name, args string) {
	h.t.Helper()
	argv, _ := json.Marshal(args)
	h.roundTrip(map[string]any{
		"method": "command",
		"tool":   name,
		"args":   json.RawMessage(argv),
	})
}

func (h *gapHost) fireEvent(event string, payload map[string]any) {
	h.t.Helper()
	if payload == nil {
		payload = map[string]any{}
	}
	payload["type"] = event
	raw, _ := json.Marshal(payload)
	h.mu.Lock()
	ids := append([]int(nil), h.handlers[event]...)
	h.mu.Unlock()
	for _, hid := range ids {
		h.roundTrip(map[string]any{
			"method":     "event",
			"event":      event,
			"handler_id": hid,
			"args":       json.RawMessage(raw),
		})
	}
}

func (h *gapHost) lastShownText() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := len(h.calls) - 1; i >= 0; i-- {
		if h.calls[i].Method == "sendMessage" {
			if msg, ok := h.calls[i].Args["message"].(map[string]any); ok {
				if content, ok := msg["content"].(string); ok {
					return content
				}
			}
		}
	}
	return ""
}

func TestWorktreeSlashCommandLifecycleAndValidation(t *testing.T) {
	nonGitDir := t.TempDir()
	hNoGit, _ := setupGapSurface(t, paths.ProfilePaths{}, nonGitDir, nil)
	hNoGit.runCommand("worktree", "")
	if !strings.Contains(hNoGit.lastShownText(), "Not inside a git repository") {
		t.Fatalf("expected non-git message, got %q", hNoGit.lastShownText())
	}
	hNoGit.runCommand("worktree", "list")
	if !strings.Contains(hNoGit.lastShownText(), "Not inside a git repository") {
		t.Fatalf("expected non-git list error, got %q", hNoGit.lastShownText())
	}

	parentDir := t.TempDir()
	repoDir := filepath.Join(parentDir, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	initTestGitRepo(t, repoDir)

	h, _ := setupGapSurface(t, paths.ProfilePaths{}, repoDir, nil)

	h.runCommand("worktree", "")
	if !strings.Contains(h.lastShownText(), "No active Hermes worktree.") {
		t.Fatalf("expected no active worktree, got %q", h.lastShownText())
	}

	h.runCommand("worktree", "new -badflag")
	if !strings.Contains(h.lastShownText(), "Usage: /worktree new [name]") {
		t.Fatalf("expected usage for flag-like name, got %q", h.lastShownText())
	}

	h.runCommand("worktree", "new feat-alpha")
	out := h.lastShownText()
	if !strings.Contains(out, "Worktree ready:") || !strings.Contains(out, "hermes/feat-alpha") {
		t.Fatalf("expected worktree ready output, got %q", out)
	}
	wtPath := filepath.Join(parentDir, ".hermes-worktrees", "feat-alpha")
	if _, err := os.Stat(wtPath); err != nil {
		t.Fatalf("expected worktree dir %s: %v", wtPath, err)
	}

	h.runCommand("worktree", "new feat-alpha")
	if !strings.Contains(h.lastShownText(), "already exists") {
		t.Fatalf("expected duplicate worktree rejection, got %q", h.lastShownText())
	}

	h.runCommand("worktree", "status")
	if !strings.Contains(h.lastShownText(), "Active worktree:") || !strings.Contains(h.lastShownText(), "hermes/feat-alpha") {
		t.Fatalf("expected active worktree status, got %q", h.lastShownText())
	}

	h.runCommand("worktree", "list")
	if !strings.Contains(h.lastShownText(), "feat-alpha") {
		t.Fatalf("expected feat-alpha in worktree list, got %q", h.lastShownText())
	}

	h.runCommand("worktree", "prune --bogus")
	if !strings.Contains(h.lastShownText(), "Unknown /worktree prune flag") {
		t.Fatalf("expected unknown prune flag error, got %q", h.lastShownText())
	}

	h.runCommand("worktree", "prune --dry-run")
	if !strings.Contains(h.lastShownText(), "Nothing to prune (dry-run).") {
		t.Fatalf("expected dry-run clean message, got %q", h.lastShownText())
	}

	if err := os.RemoveAll(wtPath); err != nil {
		t.Fatal(err)
	}
	h.runCommand("worktree", "prune")
	h.runCommand("worktree", "status")
	if !strings.Contains(h.lastShownText(), "No active Hermes worktree.") {
		t.Fatalf("expected pruned worktree cleared from active state, got %q", h.lastShownText())
	}

	h.runCommand("worktree", "unknownsub")
	if !strings.Contains(h.lastShownText(), "Unknown /worktree subcommand") {
		t.Fatalf("expected unknown subcommand error, got %q", h.lastShownText())
	}
}

func TestSnapshotSlashCommandMemoriesSafetyAndDryRun(t *testing.T) {
	h, p := setupGapSurface(t, paths.ProfilePaths{}, "", nil)
	if err := os.MkdirAll(p.MemoriesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	memFile := filepath.Join(p.MemoriesDir, "MEMORY.md")
	userFile := filepath.Join(p.MemoriesDir, "USER.md")
	if err := os.WriteFile(p.ConfigFile, []byte("skin: default\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(memFile, []byte("original-memory\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userFile, []byte("original-user\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	h.runCommand("snapshot", "list")
	if !strings.Contains(h.lastShownText(), "No state snapshots yet.") {
		t.Fatalf("expected empty snapshot list, got %q", h.lastShownText())
	}

	h.runCommand("snapshot", "create first")
	if !strings.Contains(h.lastShownText(), "Created snapshot") || !strings.Contains(h.lastShownText(), "3 files") {
		t.Fatalf("expected 3 snapshotted files (config, MEMORY.md, USER.md), got %q", h.lastShownText())
	}
	h.runCommand("snapshot", "create second")
	if !strings.Contains(h.lastShownText(), "Created snapshot") {
		t.Fatalf("expected second snapshot created, got %q", h.lastShownText())
	}

	if err := os.WriteFile(memFile, []byte("mutated-memory\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.runCommand("snapshot", "restore 1")
	if !strings.Contains(h.lastShownText(), "Restored snapshot") {
		t.Fatalf("expected restore confirmation, got %q", h.lastShownText())
	}
	gotMem, _ := os.ReadFile(memFile)
	if string(gotMem) != "original-memory\n" {
		t.Fatalf("expected MEMORY.md restored, got %q", string(gotMem))
	}

	h.runCommand("snapshot", "restore ../../etc/passwd")
	if !strings.Contains(h.lastShownText(), "Snapshot restore failed") {
		t.Fatalf("expected traversal rejection, got %q", h.lastShownText())
	}

	h.runCommand("snapshot", "prune 1 --dry-run")
	if !strings.Contains(h.lastShownText(), "Dry-run: would prune 1 snapshot(s) (keeping 1).") {
		t.Fatalf("expected dry-run prune count, got %q", h.lastShownText())
	}
	h.runCommand("snapshot", "prune 1")
	if !strings.Contains(h.lastShownText(), "Pruned 1 snapshot(s) (kept 1).") {
		t.Fatalf("expected prune confirmation, got %q", h.lastShownText())
	}

	h.runCommand("snapshot", "bogus")
	if !strings.Contains(h.lastShownText(), "Unknown /snapshot subcommand") {
		t.Fatalf("expected unknown snapshot subcommand, got %q", h.lastShownText())
	}
}

func TestPetSlashCommandAllSubcommandsAndHatchedPets(t *testing.T) {
	h, _ := setupGapSurface(t, paths.ProfilePaths{}, "", nil)

	h.runCommand("pet", "status")
	if !strings.Contains(h.lastShownText(), "put away") {
		t.Fatalf("expected pet status put away, got %q", h.lastShownText())
	}
	h.runCommand("pet", "on")
	if !strings.Contains(h.lastShownText(), `Pet "hermes-cat" is out!`) {
		t.Fatalf("expected default pet out on /pet on, got %q", h.lastShownText())
	}
	h.runCommand("pet", "toggle")
	if !strings.Contains(h.lastShownText(), "put away.") {
		t.Fatalf("expected pet put away on toggle, got %q", h.lastShownText())
	}
	h.runCommand("pet", "scale")
	if !strings.Contains(h.lastShownText(), "Usage: /pet scale") {
		t.Fatalf("expected /pet scale usage, got %q", h.lastShownText())
	}
	h.runCommand("pet", "scale 2.5")
	if !strings.Contains(h.lastShownText(), "Pet scale set to 2.5.") {
		t.Fatalf("expected scale 2.5, got %q", h.lastShownText())
	}
	h.runCommand("pet", "scale 9.0")
	if !strings.Contains(h.lastShownText(), "between 0.5 and 3.0") {
		t.Fatalf("expected scale bounds error, got %q", h.lastShownText())
	}
	h.runCommand("pet", "-bogus")
	if !strings.Contains(h.lastShownText(), "Usage: /pet") {
		t.Fatalf("expected flag rejection usage, got %q", h.lastShownText())
	}
	h.runCommand("hatch", "clockwork owl")
	h.runCommand("pet", "list")
	listOut := h.lastShownText()
	if !strings.Contains(listOut, "hermes-cat") || !strings.Contains(listOut, "clockwork-owl") {
		t.Fatalf("expected builtin and hatched pets in /pet list, got %q", listOut)
	}
	h.runCommand("pet", "fox")
	if !strings.Contains(h.lastShownText(), `Adopted pet "fox"!`) {
		t.Fatalf("expected fox adopted, got %q", h.lastShownText())
	}
	h.runCommand("pet", "status")
	if !strings.Contains(h.lastShownText(), `Pet "fox" is out (scale: 2.5).`) {
		t.Fatalf("expected updated pet status, got %q", h.lastShownText())
	}
}

func TestAutopruneAndPlanSlashCommands(t *testing.T) {
	var userMessages []string
	h, _ := setupGapSurface(t, paths.ProfilePaths{}, "", func(method string, args map[string]any) (any, string) {
		if method == "sendUserMessage" {
			if msg, ok := args["text"].(string); ok {
				userMessages = append(userMessages, msg)
			} else if msg, ok := args["content"].(string); ok {
				userMessages = append(userMessages, msg)
			}
		}
		return map[string]any{}, ""
	})

	h.runCommand("autoprune", "status")
	if !strings.Contains(h.lastShownText(), "Auto-prune is off (default), retention 90 days.") {
		t.Fatalf("unexpected default autoprune status: %q", h.lastShownText())
	}
	h.runCommand("autoprune", "on")
	if !strings.Contains(h.lastShownText(), "Auto-prune is on:") {
		t.Fatalf("unexpected autoprune on: %q", h.lastShownText())
	}
	h.runCommand("autoprune", "later")
	if !strings.Contains(h.lastShownText(), "ask again in a week") {
		t.Fatalf("unexpected autoprune later: %q", h.lastShownText())
	}
	h.runCommand("autoprune", "status")
	if !strings.Contains(h.lastShownText(), "Auto-prune is off (snoozed)") {
		t.Fatalf("expected snoozed status after on -> later, got %q", h.lastShownText())
	}
	h.runCommand("autoprune", "off")
	if !strings.Contains(h.lastShownText(), "Auto-prune is off and you will not be asked again") {
		t.Fatalf("unexpected autoprune off: %q", h.lastShownText())
	}
	h.runCommand("autoprune", "bogus")
	if !strings.Contains(h.lastShownText(), "Unknown /autoprune subcommand") {
		t.Fatalf("expected unknown autoprune subcommand, got %q", h.lastShownText())
	}

	h.runCommand("plan", "")
	if !strings.Contains(h.lastShownText(), "Planning from this conversation's context") {
		t.Fatalf("unexpected bare /plan output: %q", h.lastShownText())
	}
	h.runCommand("plan", "add oauth pkce")
	if !strings.Contains(h.lastShownText(), "Planning task (writing to .hermes/plans/): add oauth pkce") {
		t.Fatalf("unexpected /plan task output: %q", h.lastShownText())
	}
	if len(userMessages) < 2 {
		t.Fatalf("expected 2 follow-up plan prompts sent, got %d", len(userMessages))
	}
}

func TestExportAndImportSlashCommands(t *testing.T) {
	rootHome := t.TempDir()
	workHome := filepath.Join(rootHome, "profiles", "work")
	if err := os.MkdirAll(filepath.Join(rootHome, "memories"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootHome, "config.yaml"), []byte("profile: default-marker\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootHome, ".env"), []byte("API_KEY=secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workHome, "config.yaml"), []byte("profile: work-marker\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	cwd := t.TempDir()
	p := paths.ProfilePaths{
		ProfileName: "work",
		Home:        workHome,
		RootHome:    rootHome,
		ProfilesDir: filepath.Join(rootHome, "profiles"),
		ConfigFile:  filepath.Join(workHome, "config.yaml"),
		MemoriesDir: filepath.Join(workHome, "memories"),
		SkillsDir:   filepath.Join(workHome, "skills"),
		SoulFile:    filepath.Join(workHome, "SOUL.md"),
	}
	h, _ := setupGapSurface(t, p, cwd, nil)

	h.runCommand("export", "--badflag")
	if !strings.Contains(h.lastShownText(), "Unknown /export flag") {
		t.Fatalf("expected unknown export flag error, got %q", h.lastShownText())
	}

	h.runCommand("export", "default -o default-rel.tar.gz")
	if !strings.Contains(h.lastShownText(), "Exported profile 'default'") {
		t.Fatalf("expected exported default profile, got %q", h.lastShownText())
	}
	archivePath := filepath.Join(cwd, "default-rel.tar.gz")
	if _, err := os.Stat(archivePath); err != nil {
		t.Fatalf("expected archive at %s: %v", archivePath, err)
	}

	h.runCommand("import", "--badflag")
	if !strings.Contains(h.lastShownText(), "Unknown /import flag") {
		t.Fatalf("expected unknown import flag error, got %q", h.lastShownText())
	}

	h.runCommand("import", "default-rel.tar.gz --name=cloned-def")
	if !strings.Contains(h.lastShownText(), "Imported profile 'cloned-def'") {
		t.Fatalf("expected imported profile message, got %q", h.lastShownText())
	}
	importedCfg, err := os.ReadFile(filepath.Join(rootHome, "profiles", "cloned-def", "config.yaml"))
	if err != nil || !strings.Contains(string(importedCfg), "default-marker") {
		t.Fatalf("expected default profile config imported (not work), got %q err=%v", string(importedCfg), err)
	}
	if _, err := os.Stat(filepath.Join(rootHome, "profiles", "cloned-def", ".env")); err == nil {
		t.Fatalf("expected .env excluded from imported profile")
	}
}

func TestAgentsOverlayCustomFrontendAndBgTask(t *testing.T) {
	restoreTrue := surface.SetCustomFrontendCheckForTest(func(sdk.Context) bool { return true })
	defer restoreTrue()

	h, _ := setupGapSurface(t, paths.ProfilePaths{}, "", func(method string, args map[string]any) (any, string) {
		if method == "ui.custom" {
			return map[string]any{"action": "stop", "kind": "process", "id": ""}, ""
		}
		return map[string]any{}, ""
	})
	h.runCommand("bg", "index workspace")
	h.runCommand("agents", "")
	foundCustom := false
	h.mu.Lock()
	for _, c := range h.calls {
		if c.Method == "ui.custom" {
			foundCustom = true
		}
	}
	h.mu.Unlock()
	if !foundCustom {
		t.Fatalf("expected /agents to open ui.custom overlay")
	}
	time.Sleep(80 * time.Millisecond)
}

func TestStockTUISlashCommandsNoChromeLeaksAndModelSelectFallback(t *testing.T) {
	restoreFalse := surface.SetCustomFrontendCheckForTest(func(sdk.Context) bool { return false })
	defer restoreFalse()

	var leaks []string
	checkClean := func(src, txt string) {
		for _, m := range []string{
			"__HERMES_CHROME_STATE__",
			"__HERMES_WELCOME_DATA__",
			"__HERMES_DOCK_TODO__",
			"__HERMES_DOCK_QUEUE__",
			"__HERMES_OVERLAY_B64__",
			"__HERMES_OVERLAY__",
		} {
			if strings.Contains(txt, m) {
				leaks = append(leaks, src+": "+txt)
			}
		}
	}

	var selectPrompts []string
	var switchedModel map[string]any
	parentDir := t.TempDir()
	repoDir := filepath.Join(parentDir, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	initTestGitRepo(t, repoDir)

	hStock, _ := setupGapSurface(t, paths.ProfilePaths{}, repoDir, func(method string, args map[string]any) (any, string) {
		switch method {
		case "ui.setWidget":
			if rawLines, ok := args["content"].([]any); ok {
				for _, l := range rawLines {
					if s, ok := l.(string); ok {
						checkClean("widget", s)
					}
				}
			}
		case "ui.setStatus":
			if s, ok := args["text"].(string); ok {
				checkClean("status", s)
			}
		case "sendMessage":
			if msg, ok := args["message"].(map[string]any); ok {
				if content, ok := msg["content"].(string); ok {
					checkClean("sendMessage", content)
				}
			}
		case "ui.custom":
			if title, ok := args["title"].(string); ok {
				checkClean("ui.custom.title", title)
			}
			return map[string]any{}, ""
		case "getModelRegistryState":
			return map[string]any{
				"models": []map[string]any{
					{"provider": "anthropic", "id": "claude-sonnet-4-5"},
				},
				"providers": map[string]any{
					"anthropic": map[string]any{"configured": true},
				},
			}, ""
		case "ui.select":
			title, _ := args["title"].(string)
			selectPrompts = append(selectPrompts, title)
			if opts, ok := args["options"].([]any); ok && len(opts) > 0 {
				return map[string]any{"ok": true, "selected": opts[0]}, ""
			}
			return map[string]any{"ok": false}, ""
		case "setModel":
			switchedModel = args
			return map[string]any{"ok": true}, ""
		}
		return map[string]any{}, ""
	})

	hStock.fireEvent("session_start", nil)
	hStock.runCommand("worktree", "new stock-wt")
	hStock.runCommand("pet", "on")
	hStock.runCommand("pet", "scale 1.5")
	hStock.runCommand("pet", "off")
	hStock.runCommand("snapshot", "create stock-snap")
	hStock.runCommand("autoprune", "on")
	hStock.runCommand("plan", "stock plan task")
	hStock.runCommand("bg", "stock bg task")
	hStock.runCommand("agents", "")
	hStock.runCommand("model", "")
	time.Sleep(80 * time.Millisecond)

	if len(leaks) > 0 {
		t.Fatalf("raw __HERMES_*__ markers leaked on stock TUI:\n%s", strings.Join(leaks, "\n"))
	}
	if len(selectPrompts) != 2 {
		t.Fatalf("expected 2-step ctx.Select fallback on stock TUI /model, got prompts=%v", selectPrompts)
	}
	if switchedModel == nil {
		t.Fatalf("expected stock TUI /model fallback to call setModel")
	}
}
