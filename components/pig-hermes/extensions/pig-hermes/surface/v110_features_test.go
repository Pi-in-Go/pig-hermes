package surface_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/checkpoints"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/memory"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/surface"
)

func setupSurfaceWithConfig(t *testing.T, mutate func(*config.Config)) (*fakeHost, paths.ProfilePaths, *memory.Store, *config.Config) {
	t.Helper()
	home := t.TempDir()
	p := paths.ProfilePaths{
		ProfileName: "default",
		Home:        home,
		RootHome:    home,
		ConfigFile:  filepath.Join(home, "config.yaml"),
		EnvFile:     filepath.Join(home, ".env"),
		MemoriesDir: filepath.Join(home, "memories"),
		SkillsDir:   filepath.Join(home, "skills"),
		SoulFile:    filepath.Join(home, "SOUL.md"),
	}
	cfg := config.Default()
	if mutate != nil {
		mutate(cfg)
	}
	store := memory.NewStore(p.MemoriesDir, cfg.MemoryLimit, cfg.UserLimit)
	ext := sdk.New("pig-hermes-v110-test")
	surface.Register(ext, p, cfg, store)
	h := startFakeHost(t, ext, nil)
	return h, p, store, cfg
}

func TestGoalDefault250TurnsAndContinue(t *testing.T) {
	h, _ := setupParitySurface(t, nil)
	h.runCommand("goal", "Ship v1.1")
	h.runCommand("goal", "status")
	if got := lastShownText(h); !strings.Contains(got, "turn 0/250") {
		t.Fatalf("new goal should default to 250 turns, got %q", got)
	}
	h.runCommand("goal", "continue 2")
	if got := lastShownText(h); !strings.Contains(got, "added 2 round(s)") || !strings.Contains(got, "+500 turns") {
		t.Fatalf("unexpected /goal continue output: %q", got)
	}
	h.runCommand("goal", "status")
	if got := lastShownText(h); !strings.Contains(got, "0/750") {
		t.Fatalf("expected max turns 750 after continue 2, got %q", got)
	}
	h.runCommand("goal", "pause")
	h.runCommand("goal", "continue")
	h.runCommand("goal", "status")
	if got := lastShownText(h); !strings.Contains(got, "active, turn 0/1000") {
		t.Fatalf("expected paused goal resumed and 1000 turns, got %q", got)
	}
}

func TestApprovalsToolsListAndTestSlashCommands(t *testing.T) {
	h, _, _, _ := setupSurfaceWithConfig(t, func(cfg *config.Config) {
		cfg.ApprovalTools = map[string]string{
			"send_message":             "allow",
			"send_*":                   "ask",
			"send_message(to=bad@*)":   "deny",
			"send_message(to=alice@*)": "allow",
		}
	})
	h.runCommand("approvals", "")
	if got := lastShownText(h); !strings.Contains(got, "approvals.tools rules: 4") {
		t.Fatalf("unexpected /approvals status: %q", got)
	}
	h.runCommand("approvals", "list")
	if got := lastShownText(h); !strings.Contains(got, "send_message(to=bad@*)") || !strings.Contains(got, "deny") {
		t.Fatalf("unexpected /approvals list: %q", got)
	}
	h.runCommand("approvals", "test send_message to=bad@example.com")
	if got := lastShownText(h); !strings.Contains(got, "Verdict: deny") || !strings.Contains(got, "send_message(to=bad@*)") {
		t.Fatalf("unexpected /approvals test deny: %q", got)
	}
	h.runCommand("approvals", "test send_message to=ok@example.com")
	if got := lastShownText(h); !strings.Contains(got, "Verdict: ask") {
		t.Fatalf("unexpected /approvals test ask: %q", got)
	}
	h.runCommand("approvals", "test web_search")
	if got := lastShownText(h); !strings.Contains(got, "Verdict: allow") {
		t.Fatalf("unexpected /approvals test default allow: %q", got)
	}
}

func TestMemoryPendingReviewApproveAndReject(t *testing.T) {
	h, p, store, cfg := setupSurfaceWithConfig(t, func(cfg *config.Config) {
		cfg.MemoryReviewChanges = true
	})
	pending := memory.NewPendingStore(p.MemoriesDir)
	first, err := pending.Add("sess-1", memory.TargetMemory, []memory.Operation{{Action: "add", Content: "Reviewed fact one"}})
	if err != nil {
		t.Fatal(err)
	}
	h.runCommand("memory", "pending")
	if got := lastShownText(h); !strings.Contains(got, first.ID) || !strings.Contains(got, "Reviewed fact one") {
		t.Fatalf("unexpected /memory pending: %q", got)
	}
	h.runCommand("memory", "approve "+first.ID)
	if got := lastShownText(h); !strings.Contains(got, "Approved "+first.ID) {
		t.Fatalf("unexpected /memory approve: %q", got)
	}
	entries, _, _, err := store.ReadLive(memory.TargetMemory)
	if err != nil || len(entries) != 1 || entries[0] != "Reviewed fact one" {
		t.Fatalf("approved memory not applied: entries=%v err=%v", entries, err)
	}

	second, err := pending.Add("sess-1", memory.TargetUser, []memory.Operation{{Action: "add", Content: "Rejected fact"}})
	if err != nil {
		t.Fatal(err)
	}
	h.runCommand("memory", "reject "+second.ID)
	if got := lastShownText(h); !strings.Contains(got, "Rejected pending memory change") {
		t.Fatalf("unexpected /memory reject: %q", got)
	}
	userEntries, _, _, _ := store.ReadLive(memory.TargetUser)
	if len(userEntries) != 0 {
		t.Fatalf("rejected memory should not apply: %v", userEntries)
	}

	h.runCommand("memory", "approval off")
	if cfg.MemoryReviewChanges {
		t.Fatal("expected /memory approval off to disable review gate")
	}
	h.runCommand("memory", "approval")
	if got := lastShownText(h); !strings.Contains(got, "off") {
		t.Fatalf("unexpected /memory approval status: %q", got)
	}
}

func TestSnapshotFileVersionsAndRestoreFile(t *testing.T) {
	root := setupIsolatedHermesEnv(t)
	work := t.TempDir()
	oldCwd, _ := os.Getwd()
	if err := os.Chdir(work); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldCwd) })
	prevMgr := checkpoints.Default()
	checkpoints.SetDefault(checkpoints.NewManager(root))
	t.Cleanup(func() { checkpoints.SetDefault(prevMgr) })

	path := filepath.Join(work, "notes.txt")
	if err := os.WriteFile(path, []byte("alpha\nbeta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr := checkpoints.Default()
	if _, err := mgr.Create(work, "v1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("alpha\nBETA\ngamma\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Create(work, "v2"); err != nil {
		t.Fatal(err)
	}

	res, out, errOut := dispatchCLI("", "files", "versions", "notes.txt")
	if !res.Handled || res.Exit != 0 {
		t.Fatalf("files versions failed: res=%+v out=%q err=%q", res, out, errOut)
	}
	if !strings.Contains(out, "v2") || !strings.Contains(out, "v1") {
		t.Fatalf("expected both versions, got %q", out)
	}
	res, out, errOut = dispatchCLI("", "files", "restore", "notes.txt", "2")
	if !res.Handled || res.Exit != 0 {
		t.Fatalf("files restore failed: res=%+v out=%q err=%q", res, out, errOut)
	}
	if !strings.Contains(out, "Restored notes.txt") {
		t.Fatalf("unexpected restore output: %q", out)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "alpha\nbeta\n" {
		t.Fatalf("restored content = %q (err=%v), want original", got, err)
	}
}

func TestCLIMachinesAddListAllowDenyRemove(t *testing.T) {
	root := setupIsolatedHermesEnv(t)
	res, out, errOut := dispatchCLI("", "machines", "add", "devbox", "alice@devbox.local:2222", "--no-agent")
	if !res.Handled || res.Exit != 0 {
		t.Fatalf("machines add failed: res=%+v out=%q err=%q", res, out, errOut)
	}
	if !strings.Contains(out, "Saved machine devbox") || !strings.Contains(out, "agent access off") {
		t.Fatalf("unexpected machines add output: %q", out)
	}
	rawReg, err := os.ReadFile(filepath.Join(root, "gateway-connections.json"))
	if err != nil {
		t.Fatalf("registry not written: %v", err)
	}
	if !strings.Contains(string(rawReg), `"host": "devbox.local"`) || !strings.Contains(string(rawReg), `"user": "alice"`) || !strings.Contains(string(rawReg), `"port": 2222`) {
		t.Fatalf("unexpected registry: %s", rawReg)
	}
	res, out, errOut = dispatchCLI("", "machines", "list")
	if res.Exit != 0 || !strings.Contains(out, "devbox") || !strings.Contains(out, "ssh://alice@devbox.local:2222") || !strings.Contains(out, "off") {
		t.Fatalf("unexpected machines list: out=%q err=%q", out, errOut)
	}
	res, out, _ = dispatchCLI("", "machines", "allow", "devbox")
	if res.Exit != 0 || !strings.Contains(out, "now on") {
		t.Fatalf("unexpected machines allow: out=%q", out)
	}
	res, out, _ = dispatchCLI("", "machines", "deny", "devbox")
	if res.Exit != 0 || !strings.Contains(out, "now off") {
		t.Fatalf("unexpected machines deny: out=%q", out)
	}
	res, out, _ = dispatchCLI("", "machines", "remove", "devbox")
	if res.Exit != 0 || !strings.Contains(out, "Removed machine devbox") {
		t.Fatalf("unexpected machines remove: out=%q", out)
	}
	res, _, _ = dispatchCLI("", "machines", "add", "bad", "ssh://user:secret@host")
	if !res.Handled || res.Exit != 2 {
		t.Fatalf("expected password ssh target rejected with exit 2, got %+v", res)
	}
}

func TestCLIApprovalsListAndTest(t *testing.T) {
	root := setupIsolatedHermesEnv(t)
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("approvals:\n  tools:\n    send_message: allow\n    send_*: ask\n    send_message(to=bad@*): deny\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, out, errOut := dispatchCLI("", "approvals", "list")
	if !res.Handled || res.Exit != 0 {
		t.Fatalf("approvals list failed: res=%+v out=%q err=%q", res, out, errOut)
	}
	if !strings.Contains(out, "send_*") || !strings.Contains(out, "ask") {
		t.Fatalf("unexpected approvals list output: %q", out)
	}
	res, out, errOut = dispatchCLI("", "approvals", "test", "send_message", `{"to":"bad@example.com"}`)
	if !res.Handled || res.Exit != 0 {
		t.Fatalf("approvals test failed: res=%+v out=%q err=%q", res, out, errOut)
	}
	if !strings.Contains(out, "Verdict: deny") || !strings.Contains(out, "send_message(to=bad@*)") {
		t.Fatalf("unexpected approvals test output: %q", out)
	}
	res, out, _ = dispatchCLI("", "approvals", "test", "send_message", "to=ok@example.com")
	if res.Exit != 0 || !strings.Contains(out, "Verdict: ask") {
		t.Fatalf("unexpected approvals test ask output: %q", out)
	}
}
