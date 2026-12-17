package safety

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRedactPatternsAndSurfaces(t *testing.T) {
	// 1. Display mask & non-reusable sentinel
	if got := MaskSecret("sk-proj-1234567890abcdef", 4, 4, 12, "***"); got != "sk-p...cdef" {
		t.Errorf("MaskSecret = %q, want sk-p...cdef", got)
	}
	if got := MaskSecret("short\x1b[31m", 4, 4, 12, "***"); got != "***" {
		t.Errorf("MaskSecret short = %q, want ***", got)
	}
	if got := MaskNonReusable("ghp_1234567890abcdef1234567890"); got != "«redacted:ghp_…»" {
		t.Errorf("MaskNonReusable = %q, want «redacted:ghp_…»", got)
	}

	// 2. Vendor prefixes, JWT, PEM, DB DSN, Webhook, Headers, CLI flags, Telegram, Discord, Zhipu
	samples := []struct {
		name   string
		input  string
		secret string
	}{
		{"openai", "key=sk-proj-abcdefghijklmnopqrstuvwxyz1234", "abcdefghijklmnopqrstuvwxyz"},
		{"github", "token ghp_abcdefghijklmnopqrstuvwxyz123456", "abcdefghijklmnopqrstuvwxyz"},
		{"aws", "AKIAIOSFODNN7EXAMPLE", "AKIAIOSFODNN7EXAMPLE"},
		{"gitlab", "glpat-abcdefghij1234567890", "abcdefghij1234567890"},
		{"zhipu", "0123456789abcdef0123456789abcdef.SecretPart12345678", "SecretPart12345678"},
		{"discord", "mfa." + strings.Repeat("A", 84), strings.Repeat("A", 40)},
		{"telegram", "https://api.telegram.org/bot123456789:ABCDEFGHIJKLMNOPQRSTUVWXYZ1234567890/getMe", "ABCDEFGHIJKLMNOPQRSTUVWXYZ1234567890"},
		{"pem", "-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEA\n-----END RSA PRIVATE KEY-----", "MIIEpAIBAAKCAQEA"},
		{"age", "AGE-SECRET-KEY-1ABCDEFGHIJKLMNOPQRSTUVWXYZ123456", "ABCDEFGHIJKLMNOPQRSTUVWXYZ"},
		{"jwt", "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U", "eyJzdWIiOiIxMjM0NTY3ODkwIn0"},
		{"dsn", "postgres://admin:supersecretpw@db.example.com:5432/app", "supersecretpw"},
		// Assembled at run time: a literal webhook URL trips push protection even as a placeholder.
		{"webhook", "https://hooks.slack.com/" + "services/T00000000/B00000000/" + strings.Repeat("X", 24), strings.Repeat("X", 24)},
		{"auth_header", "Authorization: Bearer my-very-secret-bearer-token-value", "my-very-secret-bearer-token-value"},
		{"cli_flag", "curl --token supersecrettokenvalue1234 https://api.example.com", "supersecrettokenvalue1234"},
		{"json_field", `{"api_key": "my_secret_json_key_value_12345"}`, "my_secret_json_key_value_12345"},
	}
	for _, tc := range samples {
		out := RedactText(tc.input, RedactOptions{Force: true})
		if strings.Contains(out, tc.secret) {
			t.Errorf("%s: secret leaked in %q", tc.name, out)
		}
	}

	// 3. E.164 phone redaction
	phoneOut := RedactText("Call +14155552671 now", RedactOptions{Force: true, RedactPhones: true})
	if strings.Contains(phoneOut, "5552671") {
		t.Errorf("phone number leaked: %q", phoneOut)
	}

	// 4. Vault & external secret-source exact-value redaction runs unconditionally even when Toggle=false.
	off := false
	RegisterVaultValue("VaultExactSecret999!")
	defer ClearVaultValues()
	PublishSecretSourceValues([]string{"ExternalSecretSourceValue123"})
	vOut := RedactText("got VaultExactSecret999! and ExternalSecretSourceValue123", RedactOptions{Toggle: &off})
	if strings.Contains(vOut, "VaultExactSecret999!") || strings.Contains(vOut, "ExternalSecretSourceValue123") {
		t.Errorf("exact-value registries should redact unconditionally, got %q", vOut)
	}

	// 5. Plugin pattern registration rejects bad patterns and accepts valid ones.
	n := RegisterRedactionPatterns("test-plugin", []string{
		"ab|.*",                  // rejected: top-level alternation
		"xy(a+)+",                // rejected: nested unbounded repeat
		"a[0-9]+",                // rejected: <2 literal prefix chars
		"myplug_[A-Za-z0-9]{8,}", // accepted
	})
	if n != 1 {
		t.Errorf("RegisterRedactionPatterns accepted %d, want 1", n)
	}
	pOut := RedactText("token myplug_1234567890abcdef", RedactOptions{Force: true})
	if strings.Contains(pOut, "1234567890abcdef") {
		t.Errorf("plugin pattern did not redact: %q", pOut)
	}

	// 6. CDP URL strict query & userinfo redaction
	cdp := RedactCDPURL("wss://user:pass@localhost:9222/devtools?token=secret123&foo=bar")
	if strings.Contains(cdp, "pass") || strings.Contains(cdp, "secret123") {
		t.Errorf("RedactCDPURL leaked credentials: %q", cdp)
	}

	// 7. File-read non-reusable sentinel
	fOut := RedactFileRead("GITHUB_TOKEN=ghp_abcdefghijklmnopqrstuvwxyz123456", true, nil)
	if !strings.Contains(fOut, "«redacted:") {
		t.Errorf("RedactFileRead expected non-reusable sentinel, got %q", fOut)
	}
}

func TestFileSafetyGuards(t *testing.T) {
	// NT namespace
	if !IsNTNamespacePath(`\\.\PhysicalDrive0`) || !IsNTNamespacePath(`\??\C:\Windows`) {
		t.Errorf("expected NT namespace paths to be detected")
	}
	// Blocked device paths
	if !IsBlockedDevicePath("/dev/zero") || !IsBlockedDevicePath("/proc/self/fd/0") {
		t.Errorf("expected /dev/zero and /proc/self/fd/0 to be blocked")
	}
	// Project .env read block
	if msg := GetReadBlockError(".env.local", "/tmp/proj/.env.local"); msg == "" {
		t.Errorf("expected .env.local to be read-blocked")
	}
	// Write safe roots
	safeDir := t.TempDir()
	t.Setenv("HERMES_WRITE_SAFE_ROOT", safeDir)
	if msg := CheckSafeWriteRoots(filepath.Join(safeDir, "ok.txt")); msg != "" {
		t.Errorf("expected file under safe root to pass, got %q", msg)
	}
	if msg := CheckSafeWriteRoots("/tmp/outside-safe-root.txt"); msg == "" {
		t.Errorf("expected file outside safe root to be denied")
	}
	// Approval classes
	if cls := WriteApprovalClass("/tmp/repo/AGENTS.md"); cls != "protected_instruction_write" {
		t.Errorf("WriteApprovalClass(AGENTS.md) = %q, want protected_instruction_write", cls)
	}
	home, _ := os.UserHomeDir()
	if home != "" {
		if cls := WriteApprovalClass(filepath.Join(home, ".ssh", "config")); cls != "ssh_config_write" {
			t.Errorf("WriteApprovalClass(~/.ssh/config) = %q, want ssh_config_write", cls)
		}
		if cls := WriteApprovalClass(filepath.Join(home, ".zshrc")); cls != "shell_rc_write" {
			t.Errorf("WriteApprovalClass(~/.zshrc) = %q, want shell_rc_write", cls)
		}
	}
	if !IsBinaryDocumentPath("report.docx") || !IsBinaryDocumentPath("data.sqlite") {
		t.Errorf("expected binary document paths to be detected")
	}
}

func TestCredentialNameGlobsBroadRootAndLocations(t *testing.T) {
	home := t.TempDir()
	if realHome, err := filepath.EvalSymlinks(home); err == nil {
		home = realHome
	}
	hermesHome := filepath.Join(home, ".hermes")
	t.Setenv("HOME", home)
	t.Setenv("HERMES_HOME", hermesHome)

	for _, cred := range []string{".env", ".ENV.local", ".envrc", "server.pem", "PRIV.KEY", "cert.p12", "pfx.pfx", "id_rsa", "id_ed25519.pub", ".bash_history", ".netrc", "_netrc"} {
		if !IsCredentialName(cred) {
			t.Errorf("expected IsCredentialName(%q) = true", cred)
		}
	}
	for _, safe := range []string{"README.md", "main.go", "config.yaml"} {
		if IsCredentialName(safe) {
			t.Errorf("expected IsCredentialName(%q) = false", safe)
		}
	}

	if !IsBroadRoot("/") {
		t.Errorf("expected / to be broad root")
	}
	if !IsBroadRoot(home) {
		t.Errorf("expected guard home %q to be broad root", home)
	}
	if IsBroadRoot(filepath.Join(home, "project")) {
		t.Errorf("did not expect project subdir to be broad root")
	}

	files, dirs := CredentialLocations()
	if !files[DenyKey(filepath.Join(home, ".netrc"))] {
		t.Errorf("expected home .netrc in CredentialLocations files")
	}
	if !files[DenyKey(filepath.Join(hermesHome, "auth.json"))] {
		t.Errorf("expected hermes auth.json in CredentialLocations files")
	}
	wantSSH := DenyKey(filepath.Join(home, ".ssh"))
	wantVault := DenyKey(filepath.Join(hermesHome, "vault"))
	foundSSH, foundVault := false, false
	for _, d := range dirs {
		if d == wantSSH {
			foundSSH = true
		}
		if d == wantVault {
			foundVault = true
		}
	}
	if !foundSSH || !foundVault {
		t.Errorf("expected .ssh (%v) and vault (%v) in CredentialLocations dirs: %v", foundSSH, foundVault, dirs)
	}
}
