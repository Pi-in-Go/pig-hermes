package ohmyhermes_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/PiG/extensions/sdk/clihook"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/cli"
	ohmyhermes "github.com/Pi-in-Go/pig-hermes/oh-my-hermes"
)

func runCLI(args ...string) (clihook.Result, string, string) {
	var out, errBuf bytes.Buffer
	res := cli.Dispatch(clihook.Env{
		Args:   args,
		Stdout: &out,
		Stderr: &errBuf,
	})
	return res, out.String(), errBuf.String()
}

func TestExtendedCLISetupQuickstartRecommendProbe(t *testing.T) {
	omhHome := setupTempOMH(t)
	hermesHome := t.TempDir()
	t.Setenv("HERMES_HOME", hermesHome)

	// Ensure extension init/registration has run.
	_ = ohmyhermes.Extension()

	// 1. omh-setup --dry-run does not create files
	res, stdout, stderr := runCLI("omh-setup", "--dry-run", "--json", "--memory-mode", "auto-safe", "--default-executor", "codex")
	if !res.Handled || res.Exit != 0 {
		t.Fatalf("omh-setup --dry-run failed: handled=%v exit=%d stderr=%s", res.Handled, res.Exit, stderr)
	}
	var dryPayload map[string]any
	if err := json.Unmarshal([]byte(stdout), &dryPayload); err != nil {
		t.Fatalf("unmarshal dry-run json: %v (stdout=%s)", err, stdout)
	}
	if dryPayload["dry_run"] != true || dryPayload["memory_mode"] != "auto-safe" || dryPayload["default_executor"] != "codex" {
		t.Fatalf("unexpected dry-run payload: %v", dryPayload)
	}
	if _, err := os.Stat(filepath.Join(omhHome, "setup-profile.json")); !os.IsNotExist(err) {
		t.Fatalf("expected setup-profile.json NOT created on --dry-run")
	}

	// 2. omh-setup --yes creates all directories, setup-profile.json, and manifest.json
	res, stdout, stderr = runCLI("omh-setup", "--yes", "--memory-mode", "review-first", "--default-executor", "hermes")
	if !res.Handled || res.Exit != 0 {
		t.Fatalf("omh-setup --yes failed: handled=%v exit=%d stderr=%s", res.Handled, res.Exit, stderr)
	}
	if !strings.Contains(stdout, "Oh My Hermes (OMH) Setup") {
		t.Errorf("expected setup summary output, got: %s", stdout)
	}
	for _, sub := range []string{"routing", "dags", "teams", "loops", "memory", "documents", "runtime"} {
		st, err := os.Stat(filepath.Join(omhHome, sub))
		if err != nil || !st.IsDir() {
			t.Errorf("expected directory %s to exist after setup", sub)
		}
	}
	for _, f := range []string{"setup-profile.json", "manifest.json"} {
		if _, err := os.Stat(filepath.Join(omhHome, f)); err != nil {
			t.Errorf("expected %s to exist after setup: %v", f, err)
		}
	}

	// Invalid memory-mode fails with exit 2.
	res, _, _ = runCLI("omh-setup", "--memory-mode", "invalid")
	if !res.Handled || res.Exit != 2 {
		t.Errorf("expected exit 2 for invalid --memory-mode, got handled=%v exit=%d", res.Handled, res.Exit)
	}

	// 3. quickstart text & JSON
	res, stdout, stderr = runCLI("quickstart", "--source", "terminal")
	if !res.Handled || res.Exit != 0 {
		t.Fatalf("quickstart text failed: exit=%d stderr=%s", res.Exit, stderr)
	}
	for _, section := range []string{"Summary:", "First-value packs:", "Natural-language starters:", "Operator next actions:"} {
		if !strings.Contains(stdout, section) {
			t.Errorf("quickstart output missing section %q:\n%s", section, stdout)
		}
	}
	res, stdout, stderr = runCLI("quickstart", "--json", "--source", "hermes")
	if !res.Handled || res.Exit != 0 {
		t.Fatalf("quickstart --json failed: exit=%d stderr=%s", res.Exit, stderr)
	}
	var qs map[string]any
	if err := json.Unmarshal([]byte(stdout), &qs); err != nil {
		t.Fatalf("unmarshal quickstart json: %v", err)
	}
	if qs["schema"] != "omh_quickstart_card/v1" {
		t.Errorf("unexpected quickstart schema: %v", qs["schema"])
	}

	// 4. recommend text & JSON
	res, stdout, stderr = runCLI("recommend", "profile", "memory", "benchmark", "latency", "--limit", "3", "--json")
	if !res.Handled || res.Exit != 0 {
		t.Fatalf("recommend failed: exit=%d stderr=%s", res.Exit, stderr)
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(stdout), &rec); err != nil {
		t.Fatalf("unmarshal recommend json: %v", err)
	}
	recs, _ := rec["recommendations"].([]any)
	if len(recs) != 3 {
		t.Fatalf("expected 3 recommendations, got %d", len(recs))
	}
	first, _ := recs[0].(map[string]any)
	if first["id"] != "ulw-perf" {
		t.Errorf("expected top recommendation ulw-perf for perf query, got %v", first["id"])
	}

	// 5. probe --parity --roadmap --json
	res, stdout, stderr = runCLI("probe", "--parity", "--roadmap", "--json")
	if !res.Handled || res.Exit != 0 {
		t.Fatalf("probe failed: exit=%d stderr=%s", res.Exit, stderr)
	}
	var pr map[string]any
	if err := json.Unmarshal([]byte(stdout), &pr); err != nil {
		t.Fatalf("unmarshal probe json: %v", err)
	}
	if pr["parity"] == nil || pr["roadmap"] == nil {
		t.Errorf("expected parity and roadmap in probe output: %v", pr)
	}
}

func TestOnboardFlagPreprocessorAndSessionStartCard(t *testing.T) {
	setupTempOMH(t)
	t.Setenv(ohmyhermes.EnvOMHTUIOnboard, "")
	t.Cleanup(func() { ohmyhermes.SetOMHOnboardOverride("") })
	_ = ohmyhermes.Extension()

	// Unknown onboard name rejected with exit 2.
	res, _, stderr := runCLI("--onboard", "unknown-flow")
	if !res.Handled || res.Exit != 2 || !strings.Contains(stderr, "unknown --onboard target") {
		t.Fatalf("expected exit 2 for unknown --onboard target, got handled=%v exit=%d stderr=%s", res.Handled, res.Exit, stderr)
	}

	// Valid --onboard model-setup sets in-process onboard override and strips flag without mutating os.Environ.
	res, _, stderr = runCLI("--onboard", "model-setup", "other-arg")
	if res.Handled || stderr != "" {
		t.Fatalf("expected --onboard model-setup to pass remaining args through, got handled=%v stderr=%s", res.Handled, stderr)
	}
	if got := ohmyhermes.ResolveOMHOnboard(); got != "model-setup" {
		t.Fatalf("expected ResolveOMHOnboard()=model-setup, got %q", got)
	}
	if got := os.Getenv(ohmyhermes.EnvOMHTUIOnboard); got != "" {
		t.Fatalf("expected %s env var to remain unmutated, got %q", ohmyhermes.EnvOMHTUIOnboard, got)
	}
	if len(res.Args) != 1 || res.Args[0] != "other-arg" {
		t.Fatalf("expected remaining args [other-arg], got %v", res.Args)
	}

	// OnSessionStart emits guided model-setup onboarding card when OMH_TUI_ONBOARD=model-setup.
	h := StartHost(t, ohmyhermes.Extension(), HostOptions{
		Mode:  "print",
		HasUI: sdk.Bool(false),
		Cwd:   t.TempDir(),
	})
	h.FireAll(sdk.EventSessionStart, map[string]any{})
	msgs := h.CallsTo("sendMessage")
	foundCard := false
	for _, m := range msgs {
		txt, _ := m.Args["content"].(string)
		if txt == "" {
			if msgObj, ok := m.Args["message"].(map[string]any); ok {
				txt, _ = msgObj["content"].(string)
			}
		}
		if strings.Contains(txt, "OMH Guided Model Setup Onboarding") {
			foundCard = true
			break
		}
	}
	if !foundCard {
		t.Errorf("expected OnSessionStart to send guided model-setup onboarding card; sendMessage calls=%d", len(msgs))
	}
}

func TestExtendedToolsV7StatusAndRetiredToolsRemoved(t *testing.T) {
	setupTempOMH(t)
	hermesHome := t.TempDir()
	t.Setenv("HERMES_HOME", hermesHome)
	t.Setenv("OMH_LSP_TOOLS", "1")
	cwd := t.TempDir()

	if err := os.WriteFile(filepath.Join(hermesHome, "config.yaml"), []byte("plugins:\n  entries:\n    omh:\n      settings:\n        main_session: free\n        card_contract: on\n        card_review: on\ndelegation:\n  backend: omh\n"), 0o600); err != nil {
		t.Fatalf("write config.yaml: %v", err)
	}

	h := StartHost(t, ohmyhermes.Extension(), HostOptions{
		Mode: "print",
		Cwd:  cwd,
	})

	// Verify the consolidated v7 tool surface is registered.
	expected := []string{
		"omh_delegate_route", "omh_dag", "omh_loop",
		"omh_todo", "omh_completion", "omh_run_summary", "omh_remember",
		"omh_roles", "omh_role", "omh_maestro",
		"omh_status", "omh_memory", "omh_gather_evidence",
		"lsp_definition", "lsp_references", "lsp_rename", "lsp_diagnostics",
	}
	for _, name := range expected {
		if !h.tools[name] {
			t.Errorf("expected tool %q to be registered", name)
		}
	}
	for _, retired := range []string{
		"omh_capabilities", "omh_context", "omh_document_plan", "omh_hud",
		"omh_interact", "omh_probe", "omh_recommend", "omh_resume",
		"omh_route_answer", "omh_search", "omh_source_trust", "omh_team",
	} {
		if h.tools[retired] {
			t.Errorf("retired v6 tool %q must not be registered in v7", retired)
		}
	}

	// omh_status covers the retired omh_hud presets and exposes v7 settings.
	for _, preset := range []string{"minimal", "focused", "full"} {
		raw, errMsg := h.Tool("omh_status", map[string]any{"preset": preset, "tokens_remaining": 42000, "limit": 3})
		if errMsg != "" {
			t.Fatalf("omh_status(%s) transport error: %s", preset, errMsg)
		}
		p, isErr := parseToolJSON(t, raw)
		if isErr || p["ok"] != true || p["schema"] != "omh_status/v1" || p["preset"] != preset {
			t.Fatalf("unexpected omh_status(%s) result: %v", preset, p)
		}
		metrics, _ := p["metrics"].(map[string]any)
		if metrics["tokens_remaining"] != float64(42000) {
			t.Fatalf("omh_status(%s) metrics = %v, want tokens_remaining=42000", preset, metrics)
		}
		settings, _ := p["settings"].(map[string]any)
		if settings["main_session"] != "free" || settings["card_contract"] != true || settings["card_review"] != true || settings["delegation_backend"] != "omh" {
			t.Fatalf("omh_status(%s) settings = %v, want v7 config values", preset, settings)
		}
		if preset != "minimal" && p["dags"] == nil {
			t.Errorf("omh_status(%s) missing dags summary", preset)
		}
		if preset == "full" && (p["teams"] == nil || p["loops"] == nil) {
			t.Errorf("omh_status(full) missing teams/loops summaries")
		}
	}
	raw, _ := h.Tool("omh_status", map[string]any{"preset": "bogus"})
	if p, isErr := parseToolJSON(t, raw); !isErr || p["ok"] != false {
		t.Fatalf("expected invalid preset error, got isErr=%v payload=%v", isErr, p)
	}
}

func TestOMHV7PlacesHandoverAndSettingsBehavior(t *testing.T) {
	omhHome := setupTempOMH(t)
	hermesHome := t.TempDir()
	t.Setenv("HERMES_HOME", hermesHome)
	if err := os.WriteFile(filepath.Join(hermesHome, "config.yaml"), []byte("plugins:\n  entries:\n    omh:\n      settings:\n        main_session: free\n        card_review: on\ndelegation:\n  backend: omh\n"), 0o600); err != nil {
		t.Fatalf("write config.yaml: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(hermesHome, "cron"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hermesHome, "cron", "jobs.json"), []byte(`{"jobs":[{"id":"j1","name":"nightly-review","schedule_display":"0 9 * * *","state":"scheduled","next_run_at":"2027-01-01T09:00:00Z"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	pathsFn := func() ohmyhermes.OMHPaths { return ohmyhermes.ResolvePaths(omhHome) }
	dags := ohmyhermes.NewDAGStore(pathsFn)
	if _, _, err := dags.Create("sess-v7", "dag-ready", "Ready DAG", []ohmyhermes.DAGNode{
		{ID: "plan", Title: "Plan"},
		{ID: "build", Title: "Build", DependsOn: []string{"plan"}},
	}); err != nil {
		t.Fatalf("seed DAG: %v", err)
	}
	if _, err := dags.SetStatus("dag-ready", "failed"); err != nil {
		t.Fatalf("fail DAG: %v", err)
	}
	loops := ohmyhermes.NewLoopStore(pathsFn)
	if _, err := loops.Create("sess-v7", "loop-v7", "Converge tests", "workspace-write", 3); err != nil {
		t.Fatalf("seed loop: %v", err)
	}
	completions := ohmyhermes.NewCompletionStore(pathsFn)
	if _, err := completions.Record("sess-v7", "comp-v7", "Prepared only", []string{"wrote patch"}, nil); err != nil {
		t.Fatalf("seed completion: %v", err)
	}

	h := StartHost(t, ohmyhermes.Extension(), HostOptions{Mode: "print", Cwd: t.TempDir()})
	lastMessage := func() string {
		calls := h.CallsTo("sendMessage")
		for i := len(calls) - 1; i >= 0; i-- {
			content, _ := calls[i].Args["content"].(string)
			if content == "" {
				if msg, ok := calls[i].Args["message"].(map[string]any); ok {
					content, _ = msg["content"].(string)
				}
			}
			if content != "" {
				return content
			}
		}
		return ""
	}

	// /places hub and tabs render real state.
	if errMsg := h.Command("places", ""); errMsg != "" {
		t.Fatalf("/places failed: %s", errMsg)
	}
	if out := lastMessage(); !strings.Contains(out, "OMH Places") || !strings.Contains(out, "Signals") || !strings.Contains(out, "Inbox") {
		t.Fatalf("unexpected /places output: %s", out)
	}
	if errMsg := h.Command("inbox", ""); errMsg != "" {
		t.Fatalf("/inbox failed: %s", errMsg)
	}
	if out := lastMessage(); !strings.Contains(out, "nightly-review") || !strings.Contains(out, "comp-v7") {
		t.Fatalf("unexpected /inbox output: %s", out)
	}
	if errMsg := h.Command("signals", ""); errMsg != "" {
		t.Fatalf("/signals failed: %s", errMsg)
	}
	if out := lastMessage(); !strings.Contains(out, "dag-ready") || !strings.Contains(out, "loop-v7") || !strings.Contains(out, "comp-v7") {
		t.Fatalf("unexpected /signals output: %s", out)
	}
	if errMsg := h.Command("artifacts", ""); errMsg != "" {
		t.Fatalf("/artifacts failed: %s", errMsg)
	}
	if out := lastMessage(); !strings.Contains(out, "runtime/") {
		t.Fatalf("unexpected /artifacts output: %s", out)
	}

	// /handover status reflects config, and creating/list/on/off persist.
	if errMsg := h.Command("handover", ""); errMsg != "" {
		t.Fatalf("/handover failed: %s", errMsg)
	}
	if out := lastMessage(); !strings.Contains(out, "main_session:       free") || !strings.Contains(out, "card_review:        on") || !strings.Contains(out, "delegation.backend: omh") || !strings.Contains(out, "card_contract:      on") {
		t.Fatalf("unexpected /handover status: %s", out)
	}
	if errMsg := h.Command("handover", "propagate the fix budget=12000"); errMsg != "" {
		t.Fatalf("/handover create failed: %s", errMsg)
	}
	if out := lastMessage(); !strings.Contains(out, "Handover recorded") || !strings.Contains(out, "12000") {
		t.Fatalf("unexpected /handover create output: %s", out)
	}
	rawRec, err := os.ReadFile(filepath.Join(omhHome, "runtime", "handover", "records.json"))
	if err != nil || !strings.Contains(string(rawRec), "propagate the fix") || !strings.Contains(string(rawRec), "12000") {
		t.Fatalf("handover record not persisted: err=%v raw=%s", err, string(rawRec))
	}
	if errMsg := h.Command("handover", "list"); errMsg != "" {
		t.Fatalf("/handover list failed: %s", errMsg)
	}
	if out := lastMessage(); !strings.Contains(out, "propagate the fix") {
		t.Fatalf("unexpected /handover list output: %s", out)
	}
	if errMsg := h.Command("handover", "on"); errMsg != "" {
		t.Fatalf("/handover on failed: %s", errMsg)
	}
	if out := lastMessage(); !strings.Contains(out, "enabled") {
		t.Fatalf("unexpected /handover on output: %s", out)
	}

	// main_session/card_contract/card_review settings alter the main calibration prompt.
	resRaw := h.Fire(sdk.EventBeforeAgentStart, map[string]any{
		"prompt": "ship it",
		"systemPromptOptions": map[string]any{
			"sections": map[string]any{},
		},
	})
	var resp struct {
		PigPromptOptions struct {
			Sections map[string]string `json:"sections"`
		} `json:"_pigPromptOptions"`
	}
	if err := json.Unmarshal(resRaw, &resp); err != nil {
		t.Fatalf("unmarshal before_agent_start: %v", err)
	}
	cal := resp.PigPromptOptions.Sections[ohmyhermes.SectionOMHMainCalibration]
	if !strings.Contains(cal, "main_session: free") || !strings.Contains(cal, "card_contract: on") || !strings.Contains(cal, "card_review: on") {
		t.Fatalf("v7 settings not reflected in main calibration prompt: %q", cal)
	}
}

func TestOMHMemoryFullCRUDLifecycle(t *testing.T) {
	setupTempOMH(t)
	t.Setenv("HERMES_HOME", t.TempDir())
	h := StartHost(t, ohmyhermes.Extension(), HostOptions{Mode: "print", Cwd: t.TempDir()})

	// Capture
	raw, errMsg := h.Tool("omh_memory", map[string]any{
		"action":          "capture",
		"summary":         "Always run go test -race on concurrency changes",
		"record_type":     "lesson",
		"subject":         "go-testing",
		"tags":            []string{"go", "race"},
		"scope":           "project",
		"retention_class": "durable",
	})
	if errMsg != "" {
		t.Fatalf("capture transport error: %s", errMsg)
	}
	p, isErr := parseToolJSON(t, raw)
	if isErr || p["ok"] != true {
		t.Fatalf("capture failed: %v", p)
	}
	rec := p["record"].(map[string]any)
	recID := rec["record_id"].(string)
	if rec["status"] != "pending" {
		t.Fatalf("expected status=pending, got %v", rec["status"])
	}

	// Confirm
	raw, _ = h.Tool("omh_memory", map[string]any{"action": "confirm", "record_id": recID})
	p, isErr = parseToolJSON(t, raw)
	if isErr || p["record"].(map[string]any)["status"] != "confirmed" {
		t.Fatalf("confirm failed: %v", p)
	}

	// Correct
	raw, _ = h.Tool("omh_memory", map[string]any{
		"action":    "correct",
		"record_id": recID,
		"summary":   "Always run go test -race -count=1 on concurrency changes",
	})
	p, isErr = parseToolJSON(t, raw)
	if isErr || !strings.Contains(p["record"].(map[string]any)["summary"].(string), "-count=1") {
		t.Fatalf("correct failed: %v", p)
	}

	// Recall
	raw, _ = h.Tool("omh_memory", map[string]any{"action": "recall", "query": "concurrency race", "limit": 5})
	p, isErr = parseToolJSON(t, raw)
	if isErr || int(p["count"].(float64)) != 1 {
		t.Fatalf("recall failed: %v", p)
	}

	// Blocks + Read
	raw, _ = h.Tool("omh_memory", map[string]any{"action": "blocks"})
	p, isErr = parseToolJSON(t, raw)
	if isErr || p["ok"] != true {
		t.Fatalf("blocks failed: %v", p)
	}
	raw, _ = h.Tool("omh_memory", map[string]any{"action": "read", "label": "omh_records"})
	p, isErr = parseToolJSON(t, raw)
	if isErr || int(p["count"].(float64)) != 1 {
		t.Fatalf("read omh_records failed: %v", p)
	}

	// Retire
	raw, _ = h.Tool("omh_memory", map[string]any{"action": "retire", "record_id": recID, "reason": "superseded"})
	p, isErr = parseToolJSON(t, raw)
	if isErr || p["record"].(map[string]any)["status"] != "retired" {
		t.Fatalf("retire failed: %v", p)
	}

	// Status reflects retired record
	raw, _ = h.Tool("omh_memory", map[string]any{"action": "status"})
	p, isErr = parseToolJSON(t, raw)
	if isErr || int(p["records_retired"].(float64)) != 1 {
		t.Fatalf("expected records_retired=1, got: %v", p)
	}
}

func TestOMHGatherEvidenceAllowlistMetacharactersAndPathEscape(t *testing.T) {
	setupTempOMH(t)
	root := t.TempDir()
	h := StartHost(t, ohmyhermes.Extension(), HostOptions{Mode: "print", Cwd: root})

	// 1. Reject disallowed command
	raw, _ := h.Tool("omh_gather_evidence", map[string]any{
		"project_root": root,
		"commands":     []string{"rm -rf /"},
	})
	p, isErr := parseToolJSON(t, raw)
	if !isErr || !strings.Contains(p["error"].(string), "allowlist") {
		t.Fatalf("expected allowlist rejection, got isErr=%v payload=%v", isErr, p)
	}

	// 2. Reject shell metacharacters even on allowlisted prefix
	for _, bad := range []string{
		"git status; echo pwned",
		"git status | cat",
		"git status && ls",
		"go test $(whoami)",
		"go vet `id`",
		"git diff > /tmp/out",
		"git diff < /etc/passwd",
	} {
		raw, _ = h.Tool("omh_gather_evidence", map[string]any{
			"project_root": root,
			"commands":     []string{bad},
		})
		p, isErr = parseToolJSON(t, raw)
		if !isErr || !strings.Contains(p["error"].(string), "metacharacter") {
			t.Fatalf("expected metacharacter rejection for %q, got isErr=%v payload=%v", bad, isErr, p)
		}
	}

	// 3. Reject workdir escaping project_root
	raw, _ = h.Tool("omh_gather_evidence", map[string]any{
		"project_root": root,
		"workdir":      filepath.Join(root, ".."),
		"commands":     []string{"git status"},
	})
	p, isErr = parseToolJSON(t, raw)
	if !isErr || !strings.Contains(p["error"].(string), "escapes project_root") {
		t.Fatalf("expected path escape rejection, got isErr=%v payload=%v", isErr, p)
	}

	// 3b. Reject project_root escaping session cwd
	outsideRoot := t.TempDir()
	raw, _ = h.Tool("omh_gather_evidence", map[string]any{
		"project_root": outsideRoot,
		"commands":     []string{"git status"},
	})
	p, isErr = parseToolJSON(t, raw)
	if !isErr || !strings.Contains(p["error"].(string), "escapes session cwd") {
		t.Fatalf("expected project_root escape rejection, got isErr=%v payload=%v", isErr, p)
	}

	// 3c. Reject dangerous per-prefix flags and escaping operands
	for _, bad := range []string{
		"git diff --output /tmp/pwn",
		"git diff --output=/tmp/pwn",
		"git diff --ext-diff",
		"git diff --textconv",
		"git diff --no-index a b",
		"go test -exec /bin/sh ./...",
		"go test -exec=/bin/sh ./...",
		"go test -toolexec=/bin/sh ./...",
		"go vet -vettool=/bin/sh ./...",
		"go test -C .. ./...",
		"go test -o out.bin ./...",
		"go test -cpuprofile=cpu.out ./...",
		"npm test --prefix /tmp",
		"npm test -C ..",
		"pytest --rootdir=/tmp",
		"pytest -c /tmp/pytest.ini",
		"pytest -p evil",
		"pytest --basetemp=/tmp/bt",
		"git diff ../secret",
		"git diff /etc/passwd",
	} {
		raw, _ = h.Tool("omh_gather_evidence", map[string]any{
			"project_root": root,
			"commands":     []string{bad},
		})
		p, isErr = parseToolJSON(t, raw)
		if !isErr || !strings.Contains(p["error"].(string), "disallowed") {
			t.Fatalf("expected dangerous flag/arg rejection for %q, got isErr=%v payload=%v", bad, isErr, p)
		}
	}
	// Isolate child `go vet` / `go test` from any outer GOWORK in the test environment.
	t.Setenv("GOWORK", "off")
	// 4. Execute allowlisted command inside a tiny Go package in project_root
	goMod := "module example.com/evtest\n\ngo 1.22\n"
	goSrc := "package evtest\n\nfunc Add(a, b int) int { return a + b }\n"
	goTst := "package evtest\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) { if Add(2, 3) != 5 { t.Fatal(\"bad\") } }\n"
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "add.go"), []byte(goSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "add_test.go"), []byte(goTst), 0o600); err != nil {
		t.Fatal(err)
	}

	raw, errMsg := h.Tool("omh_gather_evidence", map[string]any{
		"project_root": root,
		"commands":     []string{"go vet ./...", "go test ./..."},
		"timeout":      30,
		"truncate":     2000,
	})
	if errMsg != "" {
		t.Fatalf("omh_gather_evidence transport error: %s", errMsg)
	}
	p, isErr = parseToolJSON(t, raw)
	if isErr || p["ok"] != true || p["all_passed"] != true {
		t.Fatalf("expected allowlisted go vet + go test to pass, got isErr=%v payload=%v", isErr, p)
	}
}
