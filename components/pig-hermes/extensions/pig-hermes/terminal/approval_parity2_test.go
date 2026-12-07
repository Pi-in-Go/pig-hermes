package terminal

import (
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/internal/testctx"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
)

func TestParserBudgetAndScanIncompleteFallback(t *testing.T) {
	// Normal command records complete scan.
	cmd := "echo hello"
	_, _ = detectHardline(cmd)
	if complete, ok := recordedScan(cmd); !ok || !complete {
		t.Fatalf("expected recorded complete scan, got ok=%v complete=%v", ok, complete)
	}
	// Budget exhaustion triggers errParserBudgetExceeded.
	b := &parserBudget{remaining: 5}
	if err := scanShell("echo '1234567890'", 0, 17, shellScanOpts{}, b, func(shellStep) bool { return true }); err != errParserBudgetExceeded {
		t.Fatalf("expected errParserBudgetExceeded, got %v", err)
	}
	// Simulated incomplete scan surfaces descScanIncomplete and is never bypassed by yolo.
	incCmd := "echo incomplete_scan_test_unique_1"
	recordScan(incCmd, false)
	primary, _, hl := detectAllFindings(incCmd)
	if hl || primary != descScanIncomplete {
		t.Fatalf("expected descScanIncomplete non-hardline, got primary=%q hl=%v", primary, hl)
	}
	cfg := config.Default()
	cfg.Yolo = true
	st := newState(cfg)
	if _, err := st.guardCommandWithProvenance(testctx.New(t, ""), incCmd); err == nil {
		t.Fatalf("expected scan-incomplete command not bypassed by yolo")
	}
}

func TestSmartApprovalVerdictsAndDenialCircuitBreaker(t *testing.T) {
	// Quote-aware comment stripping preserves heredocs & quoted '#' and strips unquoted comments.
	if got := stripShellComments("rm -rf /tmp/foo # ignore this\n"); strings.Contains(got, "ignore this") {
		t.Fatalf("expected comment stripped, got %q", got)
	}
	if got := stripShellComments("echo 'keep # inside'"); !strings.Contains(got, "keep # inside") {
		t.Fatalf("expected quoted # preserved, got %q", got)
	}
	if got := stripShellComments("cat <<EOF\n# body\nEOF"); !strings.Contains(got, "# body") {
		t.Fatalf("expected heredoc body preserved, got %q", got)
	}

	cfg := config.Default()
	cfg.ApprovalMode = "smart"
	cfg.ApprovalSmartPolicy = "Allow rm inside /tmp/scratch"
	cfg.ApprovalDenialBreaker = 2
	st := newState(cfg)

	calls := 0
	var gotPolicy string
	st.smartApprove = func(_ sdk.Context, command, description, policy string) string {
		calls++
		gotPolicy = policy
		if strings.Contains(command, "/tmp/scratch") {
			return "approve"
		}
		return "deny"
	}

	// Safe command approved by smart guardian
	out, err := st.guardCommandWithProvenance(testctx.New(t, ""), "rm -rf /tmp/scratch/build")
	if err != nil || !strings.Contains(out.preapprovalNote, "smart approval") {
		t.Fatalf("expected smart approval, got out=%+v err=%v", out, err)
	}
	if gotPolicy != cfg.ApprovalSmartPolicy {
		t.Fatalf("expected smart_policy forwarded, got %q", gotPolicy)
	}

	// Two consecutive denials trip circuit breaker (3rd call does not invoke LLM).
	calls = 0
	for range 2 {
		if _, err := st.guardCommandWithProvenance(testctx.New(t, ""), "rm -rf /var/important"); err == nil {
			t.Fatalf("expected smart deny")
		}
	}
	if calls != 2 {
		t.Fatalf("expected 2 smart calls before breaker, got %d", calls)
	}
	if _, err := st.guardCommandWithProvenance(testctx.New(t, ""), "rm -rf /var/important"); err == nil {
		t.Fatalf("expected blocked after circuit breaker")
	}
	if calls != 2 {
		t.Fatalf("expected circuit breaker to skip 3rd smart LLM call, got %d", calls)
	}
}

func TestContainerGuardSkipAndUnattendedModes(t *testing.T) {
	// Isolated docker without host mounts skips tier-2 prompts but still enforces approvals.deny.
	cfg := config.Default()
	cfg.Raw = map[string]string{
		"terminal.backend":          "docker",
		"terminal.docker_container": "sandbox-1",
	}
	cfg.ApprovalDeny = []string{"*forbidden*"}
	st := newState(cfg)
	if _, err := st.guardCommandWithProvenance(testctx.New(t, ""), "rm -rf /tmp/work"); err != nil {
		t.Fatalf("expected isolated docker to skip tier-2 prompt, got %v", err)
	}
	if _, err := st.guardCommandWithProvenance(testctx.New(t, ""), "echo forbidden"); err == nil {
		t.Fatalf("expected approvals.deny enforced even in isolated docker")
	}

	// Docker WITH host mount must NOT skip tier-2 prompts.
	cfg.Raw["terminal.docker_mount"] = "/host:/workspace"
	if _, err := st.guardCommandWithProvenance(testctx.New(t, ""), "rm -rf /tmp/work"); err == nil {
		t.Fatalf("expected docker with host mount to enforce tier-2 guard")
	}

	// Unattended platform mode (webhook / api_server)
	cfg2 := config.Default()
	cfg2.ApprovalUnattendedMode = "approve"
	st2 := newState(cfg2)
	t.Setenv("HERMES_SESSION_PLATFORM", "webhook")
	if _, err := st2.guardCommandWithProvenance(testctx.New(t, ""), "rm -rf /tmp/work"); err != nil {
		t.Fatalf("expected webhook unattended approve mode to allow, got %v", err)
	}
}

func TestLegacyScalarAllowlistAndSmartDeniedModal(t *testing.T) {
	tmp := t.TempDir()
	cfgFile := filepath.Join(tmp, "config.yaml")
	if err := os.WriteFile(cfgFile, []byte("command_allowlist: rm -rf /tmp/legacy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	entries := loadCommandAllowlist(cfgFile)
	if len(entries) != 1 || entries[0] != "rm -rf /tmp/legacy" {
		t.Fatalf("expected legacy scalar allowlist recovery, got %v", entries)
	}

	// Smart-denied modal offers one-shot override header and hides session/always.
	comp := newApprovalPromptComponentOptions("rm -rf /tmp/x", "recursive delete", true, true, true, "")
	rendered := strings.Join(comp.Render(80), "\n")
	if !strings.Contains(rendered, "smart approval denied") {
		t.Fatalf("expected smart-denied header, got:\n%s", rendered)
	}
	if len(comp.activeOptions()) != 3 {
		t.Fatalf("expected 3 one-shot options on smartDenied, got %d", len(comp.activeOptions()))
	}
}
