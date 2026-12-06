package surface

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/memory"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
	"github.com/Pi-in-Go/pig-hermes/pig-hermes/agents"
)

func setupDashboardFixture(t *testing.T) (paths.ProfilePaths, *config.Config, *memory.Store) {
	t.Helper()
	home := t.TempDir()
	p := paths.ProfilePaths{
		RootHome:      home,
		ProfileName:   "testprof",
		Home:          home,
		ConfigFile:    filepath.Join(home, "config.yaml"),
		EnvFile:       filepath.Join(home, ".env"),
		MemoriesDir:   filepath.Join(home, "memories"),
		SkillsDir:     filepath.Join(home, "skills"),
		CronDir:       filepath.Join(home, "cron"),
		CronJobsFile:  filepath.Join(home, "cron", "jobs.json"),
		ProfilesDir:   filepath.Join(home, "profiles"),
		ActiveProfile: filepath.Join(home, "active_profile"),
		SoulFile:      filepath.Join(home, "SOUL.md"),
		CacheDir:      filepath.Join(home, "cache"),
	}

	if err := os.MkdirAll(p.MemoriesDir, 0o755); err != nil {
		t.Fatalf("mkdir memories: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(p.SkillsDir, "code-review"), 0o755); err != nil {
		t.Fatalf("mkdir skills: %v", err)
	}
	if err := os.MkdirAll(p.CronDir, 0o755); err != nil {
		t.Fatalf("mkdir cron: %v", err)
	}

	cfgYAML := strings.Join([]string{
		"model: claude-sonnet-4",
		"provider: anthropic",
		"skin: ares",
		"toolset: full",
		"OPENAI_API_KEY: sk-super-secret-value-123456",
		"SLACK_BOT_TOKEN: xoxb-very-secret-token-999999",
	}, "\n") + "\n"
	if err := os.WriteFile(p.ConfigFile, []byte(cfgYAML), 0o600); err != nil {
		t.Fatalf("write config.yaml: %v", err)
	}

	envContent := "ANTHROPIC_API_KEY=sk-ant-secret-key-abcdef\nGITHUB_TOKEN=ghp_secret_token_xyz123\nHERMES_THEME=gold\n"
	if err := os.WriteFile(p.EnvFile, []byte(envContent), 0o600); err != nil {
		t.Fatalf("write .env: %v", err)
	}

	if err := os.WriteFile(p.SoulFile, []byte("# Hermes Soul\n"), 0o600); err != nil {
		t.Fatalf("write SOUL.md: %v", err)
	}

	if err := os.WriteFile(filepath.Join(p.MemoriesDir, "MEMORY.md"), []byte("Prefer concise Go code.\n§\nAlways run race detector."), 0o600); err != nil {
		t.Fatalf("write MEMORY.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(p.MemoriesDir, "USER.md"), []byte("Timezone: UTC"), 0o600); err != nil {
		t.Fatalf("write USER.md: %v", err)
	}

	skillMD := "---\nname: code-review\ndescription: Structured Go code review checklist\n---\n# Code Review\n"
	if err := os.WriteFile(filepath.Join(p.SkillsDir, "code-review", "SKILL.md"), []byte(skillMD), 0o644); err != nil {
		t.Fatalf("write SKILL.md: %v", err)
	}

	cronStore := agents.NewCronStore(p.CronJobsFile)
	if _, err := cronStore.Create(agents.CreateJobRequest{
		Name:     "nightly-digest",
		Prompt:   "Summarize daily activity",
		Schedule: "0 9 * * *",
	}); err != nil {
		t.Fatalf("create cron job: %v", err)
	}

	cfg, err := config.Load(p.ConfigFile, p.EnvFile)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	memStore := memory.NewStore(p.MemoriesDir, cfg.MemoryLimit, cfg.UserLimit)
	return p, cfg, memStore
}

func TestDashboardHandlerEndpoints(t *testing.T) {
	p, cfg, memStore := setupDashboardFixture(t)
	ts := httptest.NewServer(newDashboardHandler(p, cfg, memStore))
	defer ts.Close()

	t.Run("GET / serves HTML with PIG HERMES and tabs", func(t *testing.T) {
		resp, err := http.Get(ts.URL + "/")
		if err != nil {
			t.Fatalf("GET /: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		bodyBytes, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		body := string(bodyBytes)
		for _, want := range []string{
			"PIG HERMES",
			"Overview",
			"Memory",
			"Skills",
			"Cron",
			"Config &amp; Models",
			"Sessions",
			"#101014",
			"#1a1a2e",
			"#FFD700",
			"#25C99B",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("GET / HTML missing %q", want)
			}
		}
	})

	t.Run("GET /api/overview returns counts and status", func(t *testing.T) {
		resp, err := http.Get(ts.URL + "/api/overview")
		if err != nil {
			t.Fatalf("GET /api/overview: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		var ov dashboardOverviewResponse
		if err := json.NewDecoder(resp.Body).Decode(&ov); err != nil {
			t.Fatalf("decode overview: %v", err)
		}
		if ov.Profile != "testprof" {
			t.Errorf("profile = %q, want testprof", ov.Profile)
		}
		if !ov.ConfigExists || !ov.SoulExists {
			t.Errorf("expected config_exists and soul_exists true, got config=%v soul=%v", ov.ConfigExists, ov.SoulExists)
		}
		if ov.Counts.Skills != 1 {
			t.Errorf("skills count = %d, want 1", ov.Counts.Skills)
		}
		if ov.Counts.MemoryEntries != 2 {
			t.Errorf("memory_entries = %d, want 2", ov.Counts.MemoryEntries)
		}
		if ov.Counts.UserEntries != 1 {
			t.Errorf("user_entries = %d, want 1", ov.Counts.UserEntries)
		}
		if ov.Counts.CronJobs != 1 {
			t.Errorf("cron_jobs = %d, want 1", ov.Counts.CronJobs)
		}
	})

	t.Run("GET and PUT /api/memory round-trip with 0600 permissions", func(t *testing.T) {
		resp, err := http.Get(ts.URL + "/api/memory")
		if err != nil {
			t.Fatalf("GET /api/memory: %v", err)
		}
		defer resp.Body.Close()
		var got dashboardMemoryResponse
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatalf("decode memory: %v", err)
		}
		if !strings.Contains(got.Memory.Content, "Prefer concise Go code.") {
			t.Errorf("unexpected initial MEMORY.md content: %q", got.Memory.Content)
		}
		if got.User.Content != "Timezone: UTC" {
			t.Errorf("unexpected initial USER.md content: %q", got.User.Content)
		}

		payload := `{"target":"memory","content":"Updated memory entry\n§\nSecond entry"}`
		req, err := http.NewRequest(http.MethodPut, ts.URL+"/api/memory", bytes.NewBufferString(payload))
		if err != nil {
			t.Fatalf("new PUT request: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		putResp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("PUT /api/memory: %v", err)
		}
		defer putResp.Body.Close()
		if putResp.StatusCode != http.StatusOK {
			t.Fatalf("PUT /api/memory status = %d, want 200", putResp.StatusCode)
		}
		var updated dashboardMemoryResponse
		if err := json.NewDecoder(putResp.Body).Decode(&updated); err != nil {
			t.Fatalf("decode updated memory: %v", err)
		}
		if len(updated.Memory.Entries) != 2 || updated.Memory.Entries[0] != "Updated memory entry" {
			t.Errorf("unexpected updated entries: %#v", updated.Memory.Entries)
		}

		fi, err := os.Stat(filepath.Join(p.MemoriesDir, "MEMORY.md"))
		if err != nil {
			t.Fatalf("stat MEMORY.md: %v", err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("MEMORY.md perm = %o, want 0600", fi.Mode().Perm())
		}
	})

	t.Run("GET /api/skills lists and filters skills", func(t *testing.T) {
		resp, err := http.Get(ts.URL + "/api/skills?q=review")
		if err != nil {
			t.Fatalf("GET /api/skills: %v", err)
		}
		defer resp.Body.Close()
		var out struct {
			Count  int                  `json:"count"`
			Skills []dashboardSkillItem `json:"skills"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode skills: %v", err)
		}
		if out.Count != 1 || len(out.Skills) != 1 || out.Skills[0].Name != "code-review" {
			t.Errorf("unexpected skills response: %+v", out)
		}
	})

	t.Run("GET /api/config masks secrets and PUT updates config.yaml", func(t *testing.T) {
		resp, err := http.Get(ts.URL + "/api/config")
		if err != nil {
			t.Fatalf("GET /api/config: %v", err)
		}
		defer resp.Body.Close()
		rawBody, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read /api/config: %v", err)
		}
		bodyStr := string(rawBody)
		for _, leaked := range []string{
			"sk-super-secret-value-123456",
			"xoxb-very-secret-token-999999",
			"sk-ant-secret-key-abcdef",
			"ghp_secret_token_xyz123",
		} {
			if strings.Contains(bodyStr, leaked) {
				t.Errorf("/api/config leaked secret %q in response: %s", leaked, bodyStr)
			}
		}

		var cfgResp dashboardConfigResponse
		if err := json.Unmarshal(rawBody, &cfgResp); err != nil {
			t.Fatalf("decode /api/config: %v", err)
		}
		if cfgResp.Model != "claude-sonnet-4" || cfgResp.Provider != "anthropic" || cfgResp.Skin != "ares" {
			t.Errorf("unexpected config fields: %+v", cfgResp)
		}
		if cfgResp.EnvKeys["HERMES_THEME"] != "gold" {
			t.Errorf("non-secret env key HERMES_THEME = %q, want gold", cfgResp.EnvKeys["HERMES_THEME"])
		}
		if cfgResp.EnvKeys["GITHUB_TOKEN"] == "" || cfgResp.EnvKeys["GITHUB_TOKEN"] == "ghp_secret_token_xyz123" {
			t.Errorf("GITHUB_TOKEN should be masked, got %q", cfgResp.EnvKeys["GITHUB_TOKEN"])
		}

		putBody := `{"model":"gpt-4o","skin":"poseidon"}`
		req, err := http.NewRequest(http.MethodPut, ts.URL+"/api/config", bytes.NewBufferString(putBody))
		if err != nil {
			t.Fatalf("new PUT /api/config: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		putResp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("PUT /api/config: %v", err)
		}
		defer putResp.Body.Close()
		if putResp.StatusCode != http.StatusOK {
			t.Fatalf("PUT /api/config status = %d, want 200", putResp.StatusCode)
		}
		var updated dashboardConfigResponse
		if err := json.NewDecoder(putResp.Body).Decode(&updated); err != nil {
			t.Fatalf("decode PUT /api/config: %v", err)
		}
		if updated.Model != "gpt-4o" || updated.Skin != "poseidon" {
			t.Errorf("updated config = (%q, %q), want (gpt-4o, poseidon)", updated.Model, updated.Skin)
		}
		fi, err := os.Stat(p.ConfigFile)
		if err != nil {
			t.Fatalf("stat config.yaml: %v", err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("config.yaml perm = %o, want 0600", fi.Mode().Perm())
		}
	})

	t.Run("GET /api/cron returns scheduled jobs", func(t *testing.T) {
		resp, err := http.Get(ts.URL + "/api/cron")
		if err != nil {
			t.Fatalf("GET /api/cron: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		var out struct {
			Count int              `json:"count"`
			Jobs  []agents.CronJob `json:"jobs"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode cron: %v", err)
		}
		if out.Count != 1 || len(out.Jobs) != 1 || out.Jobs[0].Name != "nightly-digest" {
			t.Errorf("unexpected cron response: %+v", out)
		}
	})

	t.Run("GET /api/sessions returns valid JSON payload", func(t *testing.T) {
		resp, err := http.Get(ts.URL + "/api/sessions")
		if err != nil {
			t.Fatalf("GET /api/sessions: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		var out struct {
			Count    int                    `json:"count"`
			Sessions []dashboardSessionItem `json:"sessions"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode sessions: %v", err)
		}
		if out.Sessions == nil {
			t.Errorf("sessions slice should be non-nil JSON array")
		}
	})
}

func TestDashboardCLIHelpAndInvalidFlags(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := runDashboardCLIWithIO([]string{"--help"}, &out, &errOut); code != 0 {
		t.Fatalf("--help exit = %d, want 0", code)
	}
	if !strings.Contains(out.String(), "pig-hermes dashboard") {
		t.Errorf("unexpected --help output: %q", out.String())
	}

	out.Reset()
	errOut.Reset()
	if code := runDashboardCLIWithIO([]string{"--port", "99999"}, &out, &errOut); code != 2 {
		t.Fatalf("invalid --port exit = %d, want 2", code)
	}
}
