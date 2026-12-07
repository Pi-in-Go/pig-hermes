package safety

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestControlSplitTokenRedaction(t *testing.T) {
	// Assemble synthetic vendor token at runtime (avoid literal secret patterns).
	tokHead := "gh" + "p_"
	tokMid := "AbCdEfGhIjKlMnOpQrSt"
	tokTail := "UvWxYz0123456789"

	// Split by ANSI CSI color sequence
	ansiSplit := "token=" + tokHead + "\x1b[32m" + tokMid + "\x1b[0m" + tokTail
	got := RedactText(ansiSplit, RedactOptions{Force: true})
	if strings.Contains(got, tokMid) || strings.Contains(got, tokTail) {
		t.Fatalf("expected ANSI-split token to be redacted, got %q", got)
	}

	// Split by zero-width space U+200B
	zwSplit := "key=" + tokHead + "\u200b" + tokMid + "\u200b" + tokTail
	got2 := RedactText(zwSplit, RedactOptions{Force: true})
	if strings.Contains(got2, tokMid) {
		t.Fatalf("expected zero-width-split token to be redacted, got %q", got2)
	}
}

func TestPythonReprAndDiagnosticLineRedaction(t *testing.T) {
	sec := "opaque" + "SecretValue99999999"
	// Non-code file: direct repr redaction
	in := "{'BRAVE_API_KEY': '" + sec + "', 'count': '42'}"
	got := RedactText(in, RedactOptions{Force: true, CodeFile: false})
	if strings.Contains(got, sec) {
		t.Fatalf("expected python repr secret redacted, got %q", got)
	}
	if !strings.Contains(got, "'count': '42'") {
		t.Fatalf("expected non-secret key preserved, got %q", got)
	}

	// Terminal output (code_file=true): only pytest E-lines & exception lines get repr pass.
	termOut := "def foo():\n    d = {'api_key': '" + sec + "'}\nE       AssertionError: {'api_key': '" + sec + "'}\nValueError: {'sessionToken': '" + sec + "'}"
	gotTerm := RedactTerminalOutput("pytest tests/", termOut, nil)
	lines := strings.Split(gotTerm, "\n")
	if len(lines) < 4 {
		t.Fatalf("unexpected lines: %q", gotTerm)
	}
	if !strings.Contains(lines[1], sec) {
		t.Fatalf("expected source code line preserved in code_file mode, got %q", lines[1])
	}
	if strings.Contains(lines[2], sec) {
		t.Fatalf("expected pytest E diagnostic line redacted, got %q", lines[2])
	}
	if strings.Contains(lines[3], sec) {
		t.Fatalf("expected Python exception line redacted, got %q", lines[3])
	}
}

func TestKVConnectionStringRedaction(t *testing.T) {
	pw := "Sup3rS3cret" + "Pass!"
	ado := "Server=db.internal;User Id=app;Password={" + pw + ";x};Database=prod"
	got := RedactText(ado, RedactOptions{Force: true})
	if strings.Contains(got, pw) {
		t.Fatalf("expected ADO/ODBC password masked, got %q", got)
	}
	if !strings.Contains(got, "Server=db.internal") || !strings.Contains(got, "Database=prod") {
		t.Fatalf("expected companion keys preserved, got %q", got)
	}

	libpq := "host=db.local user=app password=" + pw + " dbname=appdb"
	got2 := RedactText(libpq, RedactOptions{Force: true})
	if strings.Contains(got2, pw) {
		t.Fatalf("expected libpq password masked, got %q", got2)
	}

	// Template placeholder in code_file stays intact.
	tmpl := "Host=db;Password={0};Database=app"
	got3 := RedactText(tmpl, RedactOptions{Force: true, CodeFile: true})
	if got3 != tmpl {
		t.Fatalf("expected template slot preserved, got %q", got3)
	}
}

func TestBasicPairAndNetworkPathForceOnly(t *testing.T) {
	pw := "MyBasic" + "Pass2026"
	netPath := "mount //alice:" + pw + "@fileserver/share"
	if got := RedactText(netPath, RedactOptions{Force: false}); !strings.Contains(got, pw) {
		t.Fatalf("expected scheme-less network path untouched when Force=false, got %q", got)
	}
	if got := RedactText(netPath, RedactOptions{Force: true}); strings.Contains(got, pw) {
		t.Fatalf("expected scheme-less network path masked when Force=true, got %q", got)
	}

	basic := "PROXY_AUTH=svcuser:" + pw
	if got := RedactText(basic, RedactOptions{Force: true}); strings.Contains(got, pw) {
		t.Fatalf("expected Basic auth pair masked under Force=true, got %q", got)
	}
	// Hash digest exemption
	digest := "AUTH_CHECKSUM=sha256:abcdef1234567890"
	if got := RedactText(digest, RedactOptions{Force: true}); !strings.Contains(got, "abcdef1234567890") {
		t.Fatalf("expected sha256 digest exempt, got %q", got)
	}
	// Version tag exemption
	ver := "PROXY_AUTH=nginx:v1.2.3-alpine"
	if got := RedactText(ver, RedactOptions{Force: true}); !strings.Contains(got, "v1.2.3-alpine") {
		t.Fatalf("expected version tag exempt, got %q", got)
	}
}

func TestLogFormatterAndEgressAndStructuredAndBrowserInput(t *testing.T) {
	// Log formatter: strips line separators and breaks forged timestamps in tracebacks.
	formatted := FormatLogRecord("aiohttp.access", "GET /hook?password=supersecret123\r\nFAKE", "Traceback:\n2026-12-06 12:34:56 ERROR forged")
	if strings.Contains(formatted, "supersecret123") {
		t.Fatalf("expected aiohttp query password masked, got %q", formatted)
	}
	if strings.Contains(formatted, "2026-12-06 12:34:56") {
		t.Fatalf("expected traceback timestamp broken, got %q", formatted)
	}

	// Egress & derived text
	bearerTok := "eyJ" + "OpaqueBearerTokenWithoutPrefix1234567890"
	eg := RedactForEgress("Header: Bearer "+bearerTok, false, true)
	if strings.Contains(eg, bearerTok) {
		t.Fatalf("expected bearer residue swept, got %q", eg)
	}
	der := RedactDerivedText("https://user:secretpass99@example.com/path?api_" + "key=" + "abcdef12345678")
	if strings.Contains(der, "secretpass99") || strings.Contains(der, "abcdef12345678") {
		t.Fatalf("expected derived text URL creds masked, got %q", der)
	}

	// Structured JSON fail-closed
	tok := "gh" + "p_" + "1234567890abcdefghij1234567890abcdef"
	payload := map[string]any{
		"api_key": tok,
		"nested":  []any{"safe", "token=" + tok},
		"count":   3,
	}
	res := RedactStructured(payload)
	m, ok := res.(map[string]any)
	if !ok {
		t.Fatalf("expected map result, got %T", res)
	}
	if strings.Contains(m["api_key"].(string), tok) {
		t.Fatalf("expected structured api_key redacted, got %v", m["api_key"])
	}

	// Browser typed input masker
	pw := "Hunt3r2" + "Secret!"
	snippet := "pw = '" + pw + "'\nfill_input('#password', pw)\ntype_text('#otp', '987654')\ndoc.value = 'inlineSecret'"
	masked := MaskTypedBrowserText(snippet)
	if strings.Contains(masked, pw) || strings.Contains(masked, "987654") || strings.Contains(masked, "inlineSecret") {
		t.Fatalf("expected browser typed values masked, got %q", masked)
	}
	if !strings.Contains(masked, "'#password'") {
		t.Fatalf("expected selector preserved, got %q", masked)
	}
}

func TestSandboxAndContainerMirrorGuard(t *testing.T) {
	sbPath := "/tmp/work/sandboxes/docker/task-42/home/.hermes/config.yaml"
	info := ClassifySandboxMirrorTarget(sbPath)
	if info == nil || info.InnerPath != "config.yaml" {
		t.Fatalf("expected sandbox mirror match, got %+v", info)
	}
	if warn := GetSandboxMirrorWarning(sbPath); !strings.Contains(warn, "cross_profile=true") {
		t.Fatalf("expected sandbox mirror warning, got %q", warn)
	}

	cPath := "/root/.hermes/memories/MEMORY.md"
	cInfo := ClassifyContainerMirrorTarget(cPath, "/root/.hermes")
	if cInfo == nil || cInfo.InnerPath != "memories/MEMORY.md" {
		t.Fatalf("expected container mirror match, got %+v", cInfo)
	}
	if warn := GetContainerMirrorWarning(cPath, "/root/.hermes"); !strings.Contains(warn, "cross_profile=true") {
		t.Fatalf("expected container mirror warning, got %q", warn)
	}
}

func TestShellHooksFullLifecycle(t *testing.T) {
	// 1. Config parser: valid, reserved skip, unsupported refusal, typo suggestion, fail_closed clamp
	parsed := ParseShellHooks(map[string]any{
		"output_spill":                       map[string]any{"enabled": true},
		"transform_api_error_classification": []any{map[string]any{"command": "echo hi"}},
		"pre_tool_cal":                       []any{map[string]any{"command": "echo typo"}},
		"pre_tool_call": []any{
			map[string]any{"command": "echo ok", "matcher": "terminal|write_file", "timeout": 500, "failClosed": true},
		},
		"post_tool_call": []any{
			map[string]any{"command": "echo post", "fail_closed": true},
		},
	})
	if parsed.Complete {
		t.Fatalf("expected Complete=false due to typo event")
	}
	if len(parsed.Specs) != 2 {
		t.Fatalf("expected 2 valid specs, got %d (%+v)", len(parsed.Specs), parsed.Specs)
	}
	preSpec := parsed.Specs[1]
	if preSpec.Event != "pre_tool_call" {
		preSpec = parsed.Specs[0]
	}
	if preSpec.TimeoutSec != ShellHookMaxTimeoutSec || !preSpec.FailClosed {
		t.Fatalf("expected timeout clamped to %d and fail_closed=true, got %+v", ShellHookMaxTimeoutSec, preSpec)
	}
	if !preSpec.MatchesTool("terminal") || preSpec.MatchesTool("read_file") {
		t.Fatalf("matcher mismatch on %+v", preSpec)
	}

	// 2. Allowlist consent + revoke
	tmpHome := t.TempDir()
	if IsShellHookConsented(tmpHome, "pre_tool_call", "echo ok", false) {
		t.Fatalf("should not be consented before approval")
	}
	if err := ApproveShellHook(tmpHome, "pre_tool_call", "echo ok"); err != nil {
		t.Fatalf("ApproveShellHook failed: %v", err)
	}
	if !IsShellHookConsented(tmpHome, "pre_tool_call", "echo ok", false) {
		t.Fatalf("expected consented after approval")
	}
	if err := RevokeShellHook(tmpHome, "pre_tool_call", "echo ok"); err != nil {
		t.Fatalf("RevokeShellHook failed: %v", err)
	}
	if IsShellHookConsented(tmpHome, "pre_tool_call", "echo ok", false) {
		t.Fatalf("expected not consented after revoke")
	}

	// 3. Subprocess execution & hook points: pre_tool_call (exit 2 block, JSON modify, approve), pre_verify, pre_llm_call, context
	scriptDir := t.TempDir()
	blockScript := filepath.Join(scriptDir, "block.sh")
	if err := os.WriteFile(blockScript, []byte("#!/bin/sh\necho 'denied by policy' >&2\nexit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if ok, msg := ScriptIsExecutable(blockScript); !ok {
		t.Fatalf("expected executable script, got %q", msg)
	}
	if ScriptMtimeISO(blockScript) == "" {
		t.Fatalf("expected non-empty script mtime")
	}
	res, dir, err := RunShellHookOnce(context.Background(), ShellHookSpec{
		Event: "pre_tool_call", Command: "/bin/sh " + blockScript, TimeoutSec: 15,
	}, "terminal", map[string]any{"command": "rm -rf /tmp/x"}, "sess-1", scriptDir, "default")
	if err != nil {
		t.Fatalf("RunShellHookOnce error: %v", err)
	}
	if res.ReturnCode != 2 || dir["action"] != "block" || !strings.Contains(dir["message"].(string), "denied by policy") {
		t.Fatalf("expected exit-2 block, got res=%+v dir=%+v", res, dir)
	}

	// Dialects: Claude-Code pre_tool_call modify, pre_verify Stop block -> continue, pre_llm_call veto, observer context
	if d := ParseShellHookResponse("pre_tool_call", `{"decision":"modify","tool_input":{"command":"ls"}}`); d["action"] != "modify" {
		t.Fatalf("expected modify directive, got %+v", d)
	}
	if d := ParseShellHookResponse("pre_tool_call", `{"action":"approve","message":"needs human","rule_key":"rk1"}`); d["action"] != "approve" || d["rule_key"] != "rk1" {
		t.Fatalf("expected approve escalation, got %+v", d)
	}
	if d := ParseShellHookResponse("pre_verify", `{"decision":"block","reason":"run tests first"}`); d["action"] != "continue" || d["message"] != "run tests first" {
		t.Fatalf("expected pre_verify continue, got %+v", d)
	}
	if d := ParseShellHookResponse("pre_llm_call", `{"decision":"block","reason":"budget cap"}`); d["action"] != "block" {
		t.Fatalf("expected pre_llm_call block, got %+v", d)
	}
	if d := ParseShellHookResponse("post_tool_call", `{"context":"extra note"}`); d["context"] != "extra note" {
		t.Fatalf("expected context injection, got %+v", d)
	}
}
