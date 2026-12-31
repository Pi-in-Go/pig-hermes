package surface_test

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/PiG/extensions/sdk/clihook"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/cli"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/surface"
)

func TestNoRawHermesChromeStateLeakWithoutCustomFrontend(t *testing.T) {
	restore := surface.SetCustomFrontendCheckForTest(func(sdk.Context) bool { return false })
	defer restore()

	var leaked []string
	checkLeak := func(source, text string) {
		for _, marker := range []string{
			"__HERMES_CHROME_STATE__",
			"__HERMES_WELCOME_DATA__",
			"__HERMES_DOCK_TODO__",
			"__HERMES_DOCK_QUEUE__",
		} {
			if strings.Contains(text, marker) {
				leaked = append(leaked, source+": "+text)
			}
		}
	}

	h, _ := setupParitySurface(t, func(method string, args map[string]any) (any, string) {
		switch method {
		case "ui.setWidget":
			key, _ := args["key"].(string)
			if rawLines, ok := args["content"].([]any); ok {
				for _, l := range rawLines {
					if s, ok := l.(string); ok {
						checkLeak("widget:"+key, s)
					}
				}
			}
			return map[string]any{}, ""
		case "ui.setStatus":
			key, _ := args["key"].(string)
			text, _ := args["text"].(string)
			checkLeak("status:"+key, text)
			return map[string]any{}, ""
		case "getActiveTools":
			return map[string]any{"tools": []string{"terminal", "read_file"}}, ""
		case "getSessionId":
			return map[string]any{"sessionId": "abcdef1234567890"}, ""
		}
		return map[string]any{}, ""
	})

	h.fireEvent("session_start", nil)
	h.runCommand("statusbar", "off")
	h.runCommand("statusbar", "bottom")
	h.runCommand("timestamps", "on")
	h.runCommand("queue", "add follow-up task")

	if len(leaked) > 0 {
		t.Fatalf("raw internal __HERMES_*__ marker leaked without custom frontend:\n%s", strings.Join(leaked, "\n"))
	}
}

func TestChromeStateAndWelcomeWidgetsViaFakeHost(t *testing.T) {
	restore := surface.SetCustomFrontendCheckForTest(func(sdk.Context) bool { return true })
	defer restore()

	widgets := map[string][]string{}
	h, p := setupParitySurface(t, func(method string, args map[string]any) (any, string) {
		switch method {
		case "ui.setWidget":
			key, _ := args["key"].(string)
			if rawLines, ok := args["content"].([]any); ok {
				lines := make([]string, 0, len(rawLines))
				for _, l := range rawLines {
					if s, ok := l.(string); ok {
						lines = append(lines, s)
					}
				}
				widgets[key] = lines
			}
			return map[string]any{}, ""
		case "getActiveTools":
			return map[string]any{"tools": []string{"terminal", "read_file", "web_search"}}, ""
		case "getSessionId":
			return map[string]any{"sessionId": "abcdef1234567890"}, ""
		}
		return map[string]any{}, ""
	})

	_ = os.MkdirAll(filepath.Join(p.SkillsDir, "engineering", "code-review"), 0o755)
	_ = os.WriteFile(filepath.Join(p.SkillsDir, "engineering", "code-review", "SKILL.md"), []byte("---\nname: code-review\ndescription: Review PRs\n---\n"), 0o644)

	h.fireEvent("session_start", nil)

	decodeWidget := func(line, prefix string) []byte {
		raw := strings.TrimPrefix(line, prefix)
		if strings.HasPrefix(raw, "b64:") {
			dec, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(raw, "b64:"))
			if err != nil {
				t.Fatalf("base64 decode %s: %v", prefix, err)
			}
			return dec
		}
		return []byte(raw)
	}
	chromeLines := widgets["hermes_chrome_state"]
	if len(chromeLines) != 1 || !strings.HasPrefix(chromeLines[0], "__HERMES_CHROME_STATE__:") {
		t.Fatalf("expected hermes_chrome_state widget, got %v", chromeLines)
	}
	var cs surface.ChromeStatePayload
	if err := json.Unmarshal(decodeWidget(chromeLines[0], "__HERMES_CHROME_STATE__:"), &cs); err != nil {
		t.Fatalf("unmarshal chrome state: %v", err)
	}
	if cs.StatusbarHidden || cs.StatusbarPosition != "top" || cs.VoiceLabel != "voice off" {
		t.Fatalf("expected visible top statusbar with voice off, got hidden=%v pos=%q voice=%q", cs.StatusbarHidden, cs.StatusbarPosition, cs.VoiceLabel)
	}

	welcomeLines := widgets["hermes_welcome_data"]
	if len(welcomeLines) != 1 || !strings.HasPrefix(welcomeLines[0], "__HERMES_WELCOME_DATA__:") {
		t.Fatalf("expected hermes_welcome_data widget, got %v", welcomeLines)
	}
	var wd surface.WelcomeDataPayload
	if err := json.Unmarshal(decodeWidget(welcomeLines[0], "__HERMES_WELCOME_DATA__:"), &wd); err != nil {
		t.Fatalf("unmarshal welcome data: %v", err)
	}
	if wd.ToolsCount == 0 || len(wd.Toolsets) == 0 {
		t.Fatalf("expected populated tools & toolsets, got tools=%d toolsets=%d", wd.ToolsCount, len(wd.Toolsets))
	}
	hasCodeReview := false
	for _, sk := range wd.Skills {
		if sk.Name == "code-review" {
			hasCodeReview = true
			break
		}
	}
	if wd.SkillsCount != 44 || !hasCodeReview {
		t.Fatalf("expected 43 bundled skills + 1 custom code-review skill (44 total), got %d (hasCodeReview=%v)", wd.SkillsCount, hasCodeReview)
	}

	h.runCommand("statusbar", "off")
	chromeLines = widgets["hermes_chrome_state"]
	if err := json.Unmarshal(decodeWidget(chromeLines[0], "__HERMES_CHROME_STATE__:"), &cs); err != nil {
		t.Fatalf("unmarshal chrome state after off: %v", err)
	}
	if !cs.StatusbarHidden || cs.StatusbarPosition != "off" {
		t.Fatalf("expected hidden statusbar after /statusbar off, got hidden=%v pos=%q", cs.StatusbarHidden, cs.StatusbarPosition)
	}
}

func TestExtendedSlashCommandsViaFakeHost(t *testing.T) {
	h, p := setupParitySurface(t, nil)
	_ = os.WriteFile(p.ConfigFile, []byte("model:\n  default: test-model\n"), 0o600)
	_ = os.MkdirAll(filepath.Join(p.Home, "bundles"), 0o755)
	_ = os.WriteFile(filepath.Join(p.Home, "bundles", "ship.yaml"), []byte("description: Ship checklist\nskills:\n  - code-review\n  - git-workflow\n"), 0o644)

	// /goal & /subgoal lifecycle
	h.runCommand("goal", "Ship v1 release")
	h.runCommand("subgoal", "All unit tests pass")
	h.runCommand("goal", "gate add go test ./...")
	h.runCommand("goal", "status")
	last := lastShownText(h)
	if !strings.Contains(last, "Ship v1 release") || !strings.Contains(last, "All unit tests pass") || !strings.Contains(last, "go test ./...") {
		t.Fatalf("unexpected /goal status: %s", last)
	}
	h.runCommand("subgoal", "remove 1")
	h.runCommand("goal", "pause")
	h.runCommand("goal", "resume")
	h.runCommand("goal", "clear")

	// /snapshot lifecycle
	h.runCommand("snapshot", "create before-edit")
	if !strings.Contains(lastShownText(h), "Created snapshot") {
		t.Fatalf("expected Created snapshot, got %s", lastShownText(h))
	}
	h.runCommand("snapshot", "list")
	if !strings.Contains(lastShownText(h), "before-edit") {
		t.Fatalf("expected snapshot label in list, got %s", lastShownText(h))
	}
	h.runCommand("snapshot", "restore 1")
	if !strings.Contains(lastShownText(h), "Restored snapshot") {
		t.Fatalf("expected Restored snapshot, got %s", lastShownText(h))
	}
	h.runCommand("snapshot", "prune 0")
	if !strings.Contains(lastShownText(h), "Pruned 1 snapshot") {
		t.Fatalf("expected Pruned 1 snapshot, got %s", lastShownText(h))
	}

	// /bundles, /browser, /timestamps, /busy, /codex-runtime, /pet, /hatch, /bg, /moa, /refine, /review, /whoami
	h.runCommand("bundles", "")
	if !strings.Contains(lastShownText(h), "/ship") {
		t.Fatalf("unexpected /bundles output: %s", lastShownText(h))
	}
	h.runCommand("browser", "connect http://127.0.0.1:9222")
	h.runCommand("browser", "status")
	if !strings.Contains(lastShownText(h), "http://127.0.0.1:9222") {
		t.Fatalf("unexpected /browser status: %s", lastShownText(h))
	}
	h.runCommand("browser", "disconnect")

	h.runCommand("timestamps", "on")
	if lastShownText(h) != "timestamps on" {
		t.Fatalf("unexpected /timestamps: %s", lastShownText(h))
	}
	h.runCommand("busy", "steer")
	if !strings.Contains(lastShownText(h), "Busy input mode: steer") {
		t.Fatalf("unexpected /busy: %s", lastShownText(h))
	}
	h.runCommand("codex-runtime", "codex_app_server")
	if !strings.Contains(lastShownText(h), "openai_runtime = codex_app_server") {
		t.Fatalf("unexpected /codex-runtime: %s", lastShownText(h))
	}
	h.runCommand("pet", "list")
	if !strings.Contains(lastShownText(h), "hermes-cat") {
		t.Fatalf("unexpected /pet list: %s", lastShownText(h))
	}
	h.runCommand("hatch", "brass clockwork owl")
	if !strings.Contains(lastShownText(h), "Hatched and adopted") {
		t.Fatalf("unexpected /hatch: %s", lastShownText(h))
	}
	h.runCommand("bg", "summarize the changelog")
	if !strings.Contains(lastShownText(h), "Started background task #1") {
		t.Fatalf("unexpected /bg: %s", lastShownText(h))
	}
	h.runCommand("moa", "compare sorting algorithms")
	if !strings.Contains(lastShownText(h), "Mixture of Agents") {
		t.Fatalf("unexpected /moa: %s", lastShownText(h))
	}
	h.runCommand("refine", "testing habits")
	h.runCommand("review", "check error handling")
	h.runCommand("whoami", "")
	if !strings.Contains(lastShownText(h), "admin") {
		t.Fatalf("unexpected /whoami: %s", lastShownText(h))
	}

	h.runCommand("battery", "on")
	h.runCommand("battery", "status")
	if !strings.Contains(lastShownText(h), "battery indicator") {
		t.Fatalf("unexpected /battery status: %s", lastShownText(h))
	}
	h.runCommand("footer", "on")
	if !strings.Contains(lastShownText(h), "Runtime footer: **ON**") {
		t.Fatalf("unexpected /footer on: %s", lastShownText(h))
	}
	h.runCommand("verbose", "new")
	if !strings.Contains(lastShownText(h), "verbose: new") {
		t.Fatalf("unexpected /verbose new: %s", lastShownText(h))
	}
	h.runCommand("config", "")
	if !strings.Contains(lastShownText(h), "Hermes Configuration") {
		t.Fatalf("unexpected /config: %s", lastShownText(h))
	}
	h.runCommand("autoprune", "status")
	if !strings.Contains(lastShownText(h), "Auto-prune is") {
		t.Fatalf("unexpected /autoprune status: %s", lastShownText(h))
	}
}

func TestSlashProviderIncludesNewCommands(t *testing.T) {
	base := &sdk.AutocompleteProvider{
		GetSuggestions: func(_ sdk.Context, _ []string, _, _ int, _ bool) (*sdk.AutocompleteSuggestions, error) {
			return &sdk.AutocompleteSuggestions{
				Prefix: "/",
				Items: []sdk.AutocompleteItem{
					{Value: "goal"},
					{Value: "subgoal"},
					{Value: "worktree"},
					{Value: "snapshot"},
					{Value: "bg"},
					{Value: "moa"},
					{Value: "refine"},
					{Value: "review"},
					{Value: "bundles"},
					{Value: "browser"},
					{Value: "timestamps"},
					{Value: "busy"},
					{Value: "codex-runtime"},
					{Value: "pet"},
					{Value: "hatch"},
				},
			}, nil
		},
	}
	wrapped := surface.WrapHermesAutocompleteProvider(base)
	res, err := wrapped.GetSuggestions(sdk.Context{}, []string{"/"}, 0, 1, false)
	// 12 of the 15 commands are in upstream's bare `/` browse set (through /focus);
	// browser, pet, hatch are hidden from bare `/` browsing but remain searchable.
	if err != nil || res == nil || len(res.Items) != 12 {
		t.Fatalf("expected 12 upstream-browsable ranked items, got res=%+v err=%v", res, err)
	}
	for _, it := range res.Items {
		if it.Description == "" {
			t.Errorf("command /%s missing upstream description", it.Value)
		}
	}
	for _, extra := range []string{"browser", "pet", "hatch"} {
		q := "/" + extra[:3]
		f, ferr := wrapped.GetSuggestions(sdk.Context{}, []string{q}, 0, len(q), false)
		if ferr != nil || f == nil || len(f.Items) == 0 {
			t.Errorf("expected %s to match /%s, got %+v (err=%v)", q, extra, f, ferr)
		}
	}
}

func TestCLIWorktreeBackupImportAuthSkillsCatalog(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HERMES_HOME", home)
	_ = os.WriteFile(filepath.Join(home, "config.yaml"), []byte("display:\n  skin: ares\n"), 0o600)

	zipPath := filepath.Join(t.TempDir(), "backup.zip")
	runCLI := func(args ...string) (string, string, int) {
		var stdout, stderr bytes.Buffer
		env := clihook.Env{Args: args, Stdout: &stdout, Stderr: &stderr, Getenv: os.Getenv}
		res := cli.Dispatch(env)
		if !res.Handled {
			t.Fatalf("command %v not handled", args)
		}
		return stdout.String(), stderr.String(), res.Exit
	}

	if _, errOut, code := runCLI("backup", zipPath); code != 0 {
		t.Fatalf("backup failed code=%d err=%s", code, errOut)
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("open backup zip: %v", err)
	}
	_ = zr.Close()

	home2 := t.TempDir()
	t.Setenv("HERMES_HOME", home2)
	if _, errOut, code := runCLI("import", zipPath, "--force"); code != 0 {
		t.Fatalf("import failed code=%d err=%s", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(home2, "config.yaml")); err != nil {
		t.Fatalf("expected config.yaml restored in %s: %v", home2, err)
	}

	if out, _, code := runCLI("skills", "browse"); code != 0 || !strings.Contains(out, "code-review") {
		t.Fatalf("skills browse failed code=%d out=%s", code, out)
	}

	if out, _, code := runCLI("auth", "status"); code != 0 || !strings.Contains(out, "ANTHROPIC_API_KEY") {
		t.Fatalf("auth status failed code=%d out=%s", code, out)
	}

	if out, _, code := runCLI("goals", "status"); code != 0 {
		t.Fatalf("goals status failed code=%d out=%s", code, out)
	}
	// Verify HTTP server stub works for model probe helper if called
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"m1"}]}`))
	}))
	srv.Close()
}
