package ohmyhermes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/memory"
	hermespaths "github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/usage"
)

const (
	MemoryRecordsSchema = "omh_memory_records/v1"

	defaultEvidenceTimeoutSec = 60
	maxEvidenceTimeoutSec     = 180
	defaultEvidenceTruncate   = 4000
	maxEvidenceTruncate       = 20000
	maxEvidenceCommands       = 8
)

// --- Structured OMH Memory Records Store (backed by OmhMemoryProvider + <omh_home>/memory/records.json) ---

// OMHMemoryRecord represents a managed memory record for omh_memory CRUD.
type OMHMemoryRecord struct {
	RecordID       string   `json:"record_id"`
	RecordType     string   `json:"record_type"` // fact, decision, lesson, procedure, episode
	Summary        string   `json:"summary"`
	Subject        string   `json:"subject,omitempty"`
	Tags           []string `json:"tags,omitempty"`
	Scope          string   `json:"scope"`           // project, user
	RetentionClass string   `json:"retention_class"` // durable, standard, volatile
	Status         string   `json:"status"`          // pending, confirmed, retired
	RetireReason   string   `json:"retire_reason,omitempty"`
	ConfirmCount   int      `json:"confirm_count"`
	NoteID         string   `json:"note_id,omitempty"`
	CreatedAt      string   `json:"created_at"`
	UpdatedAt      string   `json:"updated_at"`
}

type omhMemoryRecordsFile struct {
	Schema  string            `json:"schema"`
	Records []OMHMemoryRecord `json:"records"`
}

type omhMemoryRecordStore struct {
	mu    sync.RWMutex
	paths func() OMHPaths
}

func newOMHMemoryRecordStore(pathsFn func() OMHPaths) *omhMemoryRecordStore {
	if pathsFn == nil {
		pathsFn = func() OMHPaths { return ResolvePaths("") }
	}
	return &omhMemoryRecordStore{paths: pathsFn}
}

func (s *omhMemoryRecordStore) filePath() string {
	return filepath.Join(s.paths().MemoryDir, "records.json")
}

func (s *omhMemoryRecordStore) loadLocked() (omhMemoryRecordsFile, error) {
	doc := omhMemoryRecordsFile{Schema: MemoryRecordsSchema}
	exists, err := readJSON(s.filePath(), &doc)
	if err != nil {
		return doc, err
	}
	if !exists {
		doc.Schema = MemoryRecordsSchema
	}
	return doc, nil
}

func (s *omhMemoryRecordStore) list() ([]OMHMemoryRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	doc, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	out := make([]OMHMemoryRecord, len(doc.Records))
	copy(out, doc.Records)
	return out, nil
}

func (s *omhMemoryRecordStore) capture(rec OMHMemoryRecord) (OMHMemoryRecord, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	if rec.RecordID == "" {
		rec.RecordID = newShortID("mem")
	}
	if rec.RecordType == "" {
		rec.RecordType = "fact"
	}
	if rec.Scope == "" {
		rec.Scope = "project"
	}
	if rec.RetentionClass == "" {
		rec.RetentionClass = "standard"
	}
	if rec.Status == "" {
		rec.Status = "pending"
	}
	rec.CreatedAt = now
	rec.UpdatedAt = now

	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.loadLocked()
	if err != nil {
		return OMHMemoryRecord{}, err
	}
	doc.Records = append(doc.Records, rec)
	if err := atomicWriteJSON(s.filePath(), doc); err != nil {
		return OMHMemoryRecord{}, err
	}
	return rec, nil
}

func (s *omhMemoryRecordStore) update(recordID string, fn func(*OMHMemoryRecord) error) (OMHMemoryRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.loadLocked()
	if err != nil {
		return OMHMemoryRecord{}, err
	}
	for i := range doc.Records {
		if doc.Records[i].RecordID == recordID {
			if err := fn(&doc.Records[i]); err != nil {
				return OMHMemoryRecord{}, err
			}
			doc.Records[i].UpdatedAt = time.Now().UTC().Format(time.RFC3339)
			if err := atomicWriteJSON(s.filePath(), doc); err != nil {
				return OMHMemoryRecord{}, err
			}
			return doc.Records[i], nil
		}
	}
	return OMHMemoryRecord{}, fmt.Errorf("memory record %q not found", recordID)
}

func (s *omhMemoryRecordStore) recall(query string, limit int) ([]OMHMemoryRecord, error) {
	if limit < 1 {
		limit = 5
	}
	if limit > 6 {
		limit = 6
	}
	recs, err := s.list()
	if err != nil {
		return nil, err
	}
	var active []OMHMemoryRecord
	for _, r := range recs {
		if r.Status != "retired" {
			active = append(active, r)
		}
	}
	if len(active) == 0 {
		return nil, nil
	}
	tokens := tokenizeQuery(query)
	if len(tokens) == 0 {
		if len(active) > limit {
			active = active[len(active)-limit:]
		}
		for i, j := 0, len(active)-1; i < j; i, j = i+1, j-1 {
			active[i], active[j] = active[j], active[i]
		}
		return active, nil
	}
	type scored struct {
		rec   OMHMemoryRecord
		score int
		idx   int
	}
	var hits []scored
	for i, r := range active {
		hay := strings.ToLower(r.Summary + " " + r.Subject + " " + r.RecordType + " " + strings.Join(r.Tags, " "))
		sc := 0
		for _, tok := range tokens {
			if strings.Contains(hay, tok) {
				sc++
			}
		}
		if sc > 0 {
			if r.Status == "confirmed" {
				sc++
			}
			hits = append(hits, scored{rec: r, score: sc, idx: i})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].idx > hits[j].idx
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]OMHMemoryRecord, len(hits))
	for i, h := range hits {
		out[i] = h.rec
	}
	return out, nil
}

// --- Evidence Gathering Allowlist & Security Checks ---

var shellMetacharacters = []string{";", "|", "&", "$", "(", ")", "`", ">", "<", "\n", "\r"}

var allowlistedEvidencePrefixes = [][]string{
	{"go", "test"},
	{"go", "vet"},
	{"git", "status"},
	{"git", "diff"},
	{"pytest"},
	{"python3", "-m", "unittest"},
	{"npm", "test"},
	{"npm", "run", "check"},
}

func isPathEscapeArg(val string) bool {
	if val == "" {
		return false
	}
	if filepath.IsAbs(val) || strings.HasPrefix(val, "/") || strings.HasPrefix(val, "\\") {
		return true
	}
	// Windows drive-letter prefix (e.g. C:\ or C:/)
	if len(val) >= 2 && ((val[0] >= 'a' && val[0] <= 'z') || (val[0] >= 'A' && val[0] <= 'Z')) && val[1] == ':' {
		return true
	}
	cleaned := filepath.Clean(filepath.FromSlash(val))
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) || filepath.IsAbs(cleaned) {
		return true
	}
	for _, part := range strings.FieldsFunc(val, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return true
		}
	}
	return false
}

func normalizeFlagName(arg string) (string, string, bool) {
	if !strings.HasPrefix(arg, "-") || arg == "-" || arg == "--" {
		return "", "", false
	}
	name := arg
	val := ""
	if idx := strings.IndexByte(arg, '='); idx >= 0 {
		name = arg[:idx]
		val = arg[idx+1:]
	}
	return name, val, true
}

func validateEvidenceArgs(prefix, args []string) error {
	isGitDiff := len(prefix) == 2 && prefix[0] == "git" && prefix[1] == "diff"
	isGo := len(prefix) >= 1 && prefix[0] == "go"
	isNpm := len(prefix) >= 1 && prefix[0] == "npm"
	isPytest := len(prefix) >= 1 && prefix[0] == "pytest"

	for _, arg := range args {
		if flagName, flagVal, isFlag := normalizeFlagName(arg); isFlag {
			trimmed := strings.TrimLeft(flagName, "-")
			switch {
			case isGitDiff:
				switch flagName {
				case "--output", "--ext-diff", "--textconv", "--no-index":
					return fmt.Errorf("disallowed git diff flag %q", arg)
				}
			case isGo:
				switch trimmed {
				case "exec", "toolexec", "vettool", "C", "o", "overlay", "modfile", "outputdir":
					return fmt.Errorf("disallowed go flag %q", arg)
				}
				if strings.HasSuffix(trimmed, "profile") {
					return fmt.Errorf("disallowed go profile flag %q", arg)
				}
			case isNpm:
				if flagName == "--prefix" || flagName == "-C" {
					return fmt.Errorf("disallowed npm flag %q", arg)
				}
			case isPytest:
				if flagName == "--rootdir" || flagName == "-c" || flagName == "-p" || flagName == "--basetemp" {
					return fmt.Errorf("disallowed pytest flag %q", arg)
				}
			}
			if flagVal != "" && isPathEscapeArg(flagVal) {
				return fmt.Errorf("disallowed path argument %q (must stay within workdir)", arg)
			}
			continue
		}

		if isPathEscapeArg(arg) {
			return fmt.Errorf("disallowed path argument %q (must stay within workdir)", arg)
		}
	}
	return nil
}

func validateEvidenceCommand(raw string) ([]string, error) {
	cmdStr := strings.TrimSpace(raw)
	if cmdStr == "" {
		return nil, fmt.Errorf("empty command")
	}
	for _, meta := range shellMetacharacters {
		if strings.Contains(cmdStr, meta) {
			return nil, fmt.Errorf("rejected shell metacharacter %q in command %q", meta, cmdStr)
		}
	}
	fields := strings.Fields(cmdStr)
	if len(fields) == 0 {
		return nil, fmt.Errorf("empty command")
	}
	for _, prefix := range allowlistedEvidencePrefixes {
		if len(fields) >= len(prefix) {
			matched := true
			for i, tok := range prefix {
				if fields[i] != tok {
					matched = false
					break
				}
			}
			if matched {
				if err := validateEvidenceArgs(prefix, fields[len(prefix):]); err != nil {
					return nil, err
				}
				return fields, nil
			}
		}
	}
	return nil, fmt.Errorf("command %q is not in the omh_gather_evidence allowlist (allowed: go test, go vet, git status, git diff, pytest, python3 -m unittest, npm test, npm run check)", cmdStr)
}

func resolveConfinedWorkdir(sessionCwd, projectRoot, workdir string) (string, string, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return "", "", fmt.Errorf("project_root is required")
	}
	absRoot, err := filepath.Abs(filepath.Clean(projectRoot))
	if err != nil {
		return "", "", fmt.Errorf("invalid project_root: %w", err)
	}
	if evalRoot, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = evalRoot
	}
	info, err := os.Stat(absRoot)
	if err != nil || !info.IsDir() {
		return "", "", fmt.Errorf("project_root %q is not an accessible directory", absRoot)
	}

	if strings.TrimSpace(sessionCwd) != "" {
		absCwd, err := filepath.Abs(filepath.Clean(sessionCwd))
		if err != nil {
			return "", "", fmt.Errorf("invalid session cwd: %w", err)
		}
		if evalCwd, err := filepath.EvalSymlinks(absCwd); err == nil {
			absCwd = evalCwd
		}
		relRoot, err := filepath.Rel(absCwd, absRoot)
		if err != nil || relRoot == ".." || strings.HasPrefix(relRoot, ".."+string(filepath.Separator)) || filepath.IsAbs(relRoot) {
			return "", "", fmt.Errorf("project_root %q escapes session cwd %q", projectRoot, absCwd)
		}
	}

	target := absRoot
	if strings.TrimSpace(workdir) != "" {
		wd := strings.TrimSpace(workdir)
		if !filepath.IsAbs(wd) {
			wd = filepath.Join(absRoot, wd)
		}
		absWD, err := filepath.Abs(filepath.Clean(wd))
		if err != nil {
			return "", "", fmt.Errorf("invalid workdir: %w", err)
		}
		if evalWD, err := filepath.EvalSymlinks(absWD); err == nil {
			absWD = evalWD
		}
		rel, err := filepath.Rel(absRoot, absWD)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return "", "", fmt.Errorf("workdir %q escapes project_root %q", workdir, absRoot)
		}
		wInfo, err := os.Stat(absWD)
		if err != nil || !wInfo.IsDir() {
			return "", "", fmt.Errorf("workdir %q is not an accessible directory", absWD)
		}
		target = absWD
	}
	return absRoot, target, nil
}

func truncateTail(s string, maxChars int) (string, bool) {
	if maxChars <= 0 || len(s) <= maxChars {
		return s, false
	}
	return s[len(s)-maxChars:], true
}

var validSubjectSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,47}$`)

// --- Registration of the v7 OMH status, memory, and evidence tools ---

func registerExtendedTools(
	ext *sdk.Extension,
	pathsFn func() OMHPaths,
	router *RouteRouter,
	dags *DAGStore,
	teams *TeamStore,
	loops *LoopStore,
	completions *CompletionStore,
	memProv *OmhMemoryProvider,
) {
	if pathsFn == nil {
		pathsFn = func() OMHPaths { return ResolvePaths("") }
	}
	memRecords := newOMHMemoryRecordStore(pathsFn)
	registerOnboardSessionHook(ext, pathsFn, router)

	// 1. omh_status (v7: also covers the retired omh_hud telemetry presets)
	ext.RegisterTool(sdk.ToolDefinition{
		Name:          "omh_status",
		Label:         "OMH Status",
		Description:   "Return OMH runtime status including profile, active DAGs, teams, loops, memory records, routing overrides, HUD telemetry presets (minimal|focused|full), and v7 settings.",
		PromptSnippet: "Read OMH runtime status and HUD telemetry (preset: minimal|focused|full) with omh_status.",
		Parameters: sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"limit":                     map[string]any{"type": "integer", "description": "Max recent items to summarize (default 5)"},
				"preset":                    map[string]any{"type": "string", "enum": []string{"minimal", "focused", "full"}},
				"tokens_remaining":          map[string]any{"type": "number"},
				"token_budget":              map[string]any{"type": "number"},
				"input_tokens":              map[string]any{"type": "number"},
				"output_tokens":             map[string]any{"type": "number"},
				"context_remaining_percent": map[string]any{"type": "number"},
			},
		},
		Execute: func(ctx sdk.Context, params map[string]any) (any, error) {
			preset := strings.ToLower(strings.TrimSpace(paramString(params, "preset")))
			if preset == "" {
				preset = "focused"
			}
			switch preset {
			case "minimal", "focused", "full":
			default:
				return errorToolResult(fmt.Sprintf("invalid preset %q (valid: minimal, focused, full)", preset)), nil
			}
			limit := paramInt(params, "limit", 5)
			if limit < 1 {
				limit = 5
			}
			p := pathsFn()
			hp := hermespaths.ResolveProfilePaths("")

			dagList, _ := dags.List()
			teamList, _ := teams.List()
			loopList, _ := loops.List()
			recs, _ := memRecords.list()
			notes, _ := memProv.Recall("", limit)
			_, overridden, _ := router.AllChains()

			activeDAGs := 0
			for _, d := range dagList {
				if d.Status == "active" {
					activeDAGs++
				}
			}
			activeTeams := 0
			for _, tm := range teamList {
				if tm.Status == "active" {
					activeTeams++
				}
			}
			activeLoops := 0
			for _, lp := range loopList {
				if lp.Status == "active" {
					activeLoops++
				}
			}
			var overrideKeys []string
			for k := range overridden {
				overrideKeys = append(overrideKeys, k)
			}
			sort.Strings(overrideKeys)

			var sp SetupProfile
			hasProfile, _ := readJSON(filepath.Join(p.Home, "setup-profile.json"), &sp)

			inTok, outTok, cost, turns, toolCalls := usage.Default().Totals()
			metrics := map[string]any{
				"input_tokens":  inTok,
				"output_tokens": outTok,
				"cost_usd":      cost,
				"turns":         turns,
				"tool_calls":    toolCalls,
			}
			for _, k := range []string{"tokens_remaining", "token_budget", "input_tokens", "output_tokens", "context_remaining_percent"} {
				if v, ok := params[k]; ok && v != nil {
					metrics[k] = v
				}
			}

			payload := map[string]any{
				"ok":                true,
				"schema":            "omh_status/v1",
				"preset":            preset,
				"omh_home":          p.Home,
				"hermes_profile":    hp.ProfileName,
				"setup_initialized": hasProfile || fileExists(filepath.Join(p.Home, "manifest.json")),
				"memory_mode":       sp.MemoryMode,
				"default_executor":  sp.DefaultExecutor,
				"counts": map[string]any{
					"dags_total":        len(dagList),
					"dags_active":       activeDAGs,
					"teams_total":       len(teamList),
					"teams_active":      activeTeams,
					"loops_total":       len(loopList),
					"loops_active":      activeLoops,
					"memory_records":    len(recs),
					"episodic_notes":    len(notes),
					"routing_overrides": len(overrideKeys),
				},
				"routing_overrides": overrideKeys,
				"metrics":           metrics,
				"summary": map[string]any{
					"dags":        len(dagList),
					"teams":       len(teamList),
					"loops":       len(loopList),
					"delegations": len(teams.Delegations()),
				},
				"settings": ReadOMHSettings(pathsFn).Map(),
			}

			if preset == "focused" || preset == "full" {
				activeDAGSummaries := make([]map[string]any, 0, limit)
				for _, d := range dagList {
					if d.Status == "active" || preset == "full" {
						activeDAGSummaries = append(activeDAGSummaries, map[string]any{
							"run_id": d.RunID,
							"title":  d.Title,
							"status": d.Status,
							"nodes":  len(d.Nodes),
							"ready":  ReadyNodes(d),
						})
						if len(activeDAGSummaries) >= limit {
							break
						}
					}
				}
				payload["dags"] = activeDAGSummaries
			}
			if preset == "full" {
				teamSummaries := make([]map[string]any, 0, limit)
				for _, tm := range teamList {
					teamSummaries = append(teamSummaries, map[string]any{
						"team_id": tm.TeamID,
						"title":   tm.Title,
						"status":  tm.Status,
						"lanes":   len(tm.Lanes),
					})
					if len(teamSummaries) >= limit {
						break
					}
				}
				loopSummaries := make([]map[string]any, 0, limit)
				for _, lp := range loopList {
					loopSummaries = append(loopSummaries, map[string]any{
						"loop_id":        lp.LoopID,
						"goal":           lp.Goal,
						"status":         lp.Status,
						"iteration":      lp.Iteration,
						"max_iterations": lp.MaxIterations,
					})
					if len(loopSummaries) >= limit {
						break
					}
				}
				payload["teams"] = teamSummaries
				payload["loops"] = loopSummaries
			}
			return jsonToolResult(payload, false), nil
		},
	})

	// 2. omh_memory (full upstream action set backed by OmhMemoryProvider)
	ext.RegisterTool(sdk.ToolDefinition{
		Name:          "omh_memory",
		Label:         "OMH Memory",
		Description:   "Manage OMH memory records and inspect Hermes memory blocks (status, blocks, read, capture, recall, confirm, correct, retire).",
		PromptSnippet: "Manage OMH durable memory records and inspect memory blocks with omh_memory (status, blocks, read, capture, recall, confirm, correct, retire).",
		Parameters: sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"action":          map[string]any{"type": "string", "enum": []string{"status", "blocks", "read", "capture", "recall", "confirm", "correct", "retire"}},
				"label":           map[string]any{"type": "string", "description": "Memory block label for read (e.g. memory, user, omh_notes, omh_records)"},
				"summary":         map[string]any{"type": "string", "description": "Summary text for capture/correct (max 500 chars)"},
				"record_type":     map[string]any{"type": "string", "enum": []string{"fact", "decision", "lesson", "procedure", "episode"}},
				"tags":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"subject":         map[string]any{"type": "string"},
				"scope":           map[string]any{"type": "string", "enum": []string{"project", "user"}},
				"retention_class": map[string]any{"type": "string", "enum": []string{"durable", "standard", "volatile"}},
				"query":           map[string]any{"type": "string"},
				"limit":           map[string]any{"type": "integer"},
				"record_id":       map[string]any{"type": "string"},
				"reason":          map[string]any{"type": "string", "enum": []string{"no_longer_true", "superseded", "user_asked"}},
			},
		},
		Execute: func(ctx sdk.Context, params map[string]any) (any, error) {
			action := strings.ToLower(paramString(params, "action"))
			if action == "" {
				action = "status"
			}
			sessionID := resolveSessionID(ctx)
			p := pathsFn()
			hp := hermespaths.ResolveProfilePaths("")

			switch action {
			case "status":
				recs, err := memRecords.list()
				if err != nil {
					return errorToolResult(err.Error()), nil
				}
				notes, _ := memProv.Recall("", 100)
				activeCount, confirmedCount, retiredCount := 0, 0, 0
				for _, r := range recs {
					switch r.Status {
					case "confirmed":
						confirmedCount++
						activeCount++
					case "retired":
						retiredCount++
					default:
						activeCount++
					}
				}
				return jsonToolResult(map[string]any{
					"ok":              true,
					"provider":        memProv.Name(),
					"omh_memory_dir":  p.MemoryDir,
					"records_total":   len(recs),
					"records_active":  activeCount,
					"records_confirm": confirmedCount,
					"records_retired": retiredCount,
					"episodic_notes":  len(notes),
					"hermes_memories": hp.MemoriesDir,
				}, false), nil

			case "blocks":
				memFile := filepath.Join(hp.MemoriesDir, "MEMORY.md")
				userFile := filepath.Join(hp.MemoriesDir, "USER.md")
				blocks := []map[string]any{
					{"label": "memory", "path": memFile, "exists": fileExists(memFile), "owner": "hermes"},
					{"label": "user", "path": userFile, "exists": fileExists(userFile), "owner": "hermes"},
					{"label": "omh_notes", "path": p.MemoryNotesFile, "exists": fileExists(p.MemoryNotesFile), "owner": "omh"},
					{"label": "omh_records", "path": memRecords.filePath(), "exists": fileExists(memRecords.filePath()), "owner": "omh"},
				}
				return jsonToolResult(map[string]any{"ok": true, "blocks": blocks}, false), nil

			case "read":
				label := strings.ToLower(paramString(params, "label"))
				if label == "" {
					return errorToolResult("label is required for read"), nil
				}
				switch label {
				case "memory", "user":
					st := memory.NewStore(hp.MemoriesDir, 0, 0)
					target := memory.TargetMemory
					if label == "user" {
						target = memory.TargetUser
					}
					entries, used, limit, err := st.ReadLive(target)
					if err != nil {
						return errorToolResult(err.Error()), nil
					}
					return jsonToolResult(map[string]any{"ok": true, "label": label, "entries": entries, "count": len(entries), "chars_used": used, "chars_limit": limit}, false), nil
				case "omh_notes":
					notes, err := memProv.Recall("", paramInt(params, "limit", 20))
					if err != nil {
						return errorToolResult(err.Error()), nil
					}
					return jsonToolResult(map[string]any{"ok": true, "label": label, "notes": notes, "count": len(notes)}, false), nil
				case "omh_records":
					recs, err := memRecords.list()
					if err != nil {
						return errorToolResult(err.Error()), nil
					}
					return jsonToolResult(map[string]any{"ok": true, "label": label, "records": recs, "count": len(recs)}, false), nil
				default:
					return errorToolResult(fmt.Sprintf("unknown memory block label %q", label)), nil
				}

			case "capture":
				summary := paramString(params, "summary")
				if summary == "" {
					return errorToolResult("summary is required for capture"), nil
				}
				if len(summary) > 500 {
					return errorToolResult("summary exceeds 500 characters"), nil
				}
				recType := strings.ToLower(paramString(params, "record_type"))
				if recType == "" {
					recType = "fact"
				}
				switch recType {
				case "fact", "decision", "lesson", "procedure", "episode":
				default:
					return errorToolResult(fmt.Sprintf("invalid record_type %q", recType)), nil
				}
				tags := paramStringSlice(params, "tags")
				if len(tags) > 8 {
					tags = tags[:8]
				}
				subject := strings.ToLower(paramString(params, "subject"))
				if subject != "" && !validSubjectSlugRe.MatchString(subject) {
					return errorToolResult(fmt.Sprintf("invalid subject slug %q", subject)), nil
				}
				scope := strings.ToLower(paramString(params, "scope"))
				if scope == "" {
					scope = "project"
				}
				if scope != "project" && scope != "user" {
					return errorToolResult(fmt.Sprintf("invalid scope %q", scope)), nil
				}
				ret := strings.ToLower(paramString(params, "retention_class"))
				if ret == "" {
					ret = "standard"
				}
				if ret != "durable" && ret != "standard" && ret != "volatile" {
					return errorToolResult(fmt.Sprintf("invalid retention_class %q", ret)), nil
				}

				note, err := memProv.Remember(sessionID, "memory_capture:"+recType, summary, tags)
				if err != nil {
					return errorToolResult(err.Error()), nil
				}
				rec, err := memRecords.capture(OMHMemoryRecord{
					RecordType:     recType,
					Summary:        summary,
					Subject:        subject,
					Tags:           tags,
					Scope:          scope,
					RetentionClass: ret,
					Status:         "pending",
					NoteID:         note.NoteID,
				})
				if err != nil {
					return errorToolResult(err.Error()), nil
				}
				return jsonToolResult(map[string]any{"ok": true, "record": rec}, false), nil

			case "recall":
				q := paramString(params, "query")
				limit := paramInt(params, "limit", 5)
				if limit < 1 {
					limit = 1
				}
				if limit > 6 {
					limit = 6
				}
				recs, err := memRecords.recall(q, limit)
				if err != nil {
					return errorToolResult(err.Error()), nil
				}
				notes, err := memProv.Recall(q, limit)
				if err != nil {
					return errorToolResult(err.Error()), nil
				}
				return jsonToolResult(map[string]any{
					"ok":      true,
					"query":   q,
					"records": recs,
					"notes":   notes,
					"count":   len(recs),
				}, false), nil

			case "confirm":
				recID := paramString(params, "record_id")
				if recID == "" {
					return errorToolResult("record_id is required for confirm"), nil
				}
				updated, err := memRecords.update(recID, func(r *OMHMemoryRecord) error {
					if r.Status == "retired" {
						return fmt.Errorf("cannot confirm retired record %q", recID)
					}
					r.Status = "confirmed"
					r.ConfirmCount++
					return nil
				})
				if err != nil {
					return errorToolResult(err.Error()), nil
				}
				return jsonToolResult(map[string]any{"ok": true, "record": updated}, false), nil

			case "correct":
				recID := paramString(params, "record_id")
				summary := paramString(params, "summary")
				if recID == "" || summary == "" {
					return errorToolResult("record_id and summary are required for correct"), nil
				}
				if len(summary) > 500 {
					return errorToolResult("summary exceeds 500 characters"), nil
				}
				updated, err := memRecords.update(recID, func(r *OMHMemoryRecord) error {
					if r.Status == "retired" {
						return fmt.Errorf("cannot correct retired record %q", recID)
					}
					r.Summary = summary
					if tags := paramStringSlice(params, "tags"); len(tags) > 0 {
						if len(tags) > 8 {
							tags = tags[:8]
						}
						r.Tags = tags
					}
					return nil
				})
				if err != nil {
					return errorToolResult(err.Error()), nil
				}
				_, _ = memProv.Remember(sessionID, "memory_correct", fmt.Sprintf("[%s] %s", recID, summary), updated.Tags)
				return jsonToolResult(map[string]any{"ok": true, "record": updated}, false), nil

			case "retire":
				recID := paramString(params, "record_id")
				reason := strings.ToLower(paramString(params, "reason"))
				if recID == "" {
					return errorToolResult("record_id is required for retire"), nil
				}
				if reason == "" {
					reason = "no_longer_true"
				}
				switch reason {
				case "no_longer_true", "superseded", "user_asked":
				default:
					return errorToolResult(fmt.Sprintf("invalid retire reason %q", reason)), nil
				}
				updated, err := memRecords.update(recID, func(r *OMHMemoryRecord) error {
					r.Status = "retired"
					r.RetireReason = reason
					return nil
				})
				if err != nil {
					return errorToolResult(err.Error()), nil
				}
				return jsonToolResult(map[string]any{"ok": true, "record": updated}, false), nil

			default:
				return errorToolResult(fmt.Sprintf("unknown omh_memory action %q", action)), nil
			}
		},
	})

	// 3. omh_gather_evidence
	ext.RegisterTool(sdk.ToolDefinition{
		Name:          "omh_gather_evidence",
		Label:         "OMH Gather Evidence",
		Description:   "Execute strictly allowlisted verification commands confined to project_root/workdir with timeout and tail truncation.",
		PromptSnippet: "Run allowlisted verification commands (go test, go vet, git status, git diff, pytest, unittest, npm test/check) with omh_gather_evidence.",
		Parameters: sdk.Schema{
			"type": "object",
			"properties": map[string]any{
				"commands":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": maxEvidenceCommands},
				"project_root": map[string]any{"type": "string"},
				"workdir":      map[string]any{"type": "string"},
				"timeout":      map[string]any{"type": "integer", "minimum": 1, "maximum": maxEvidenceTimeoutSec},
				"truncate":     map[string]any{"type": "integer", "minimum": 100, "maximum": maxEvidenceTruncate},
			},
			"required": []string{"commands"},
		},
		Execute: func(ctx sdk.Context, params map[string]any) (any, error) {
			cmds := paramStringSlice(params, "commands")
			if len(cmds) == 0 {
				return errorToolResult("commands must contain at least one verification command"), nil
			}
			if len(cmds) > maxEvidenceCommands {
				return errorToolResult(fmt.Sprintf("commands exceeds maximum of %d", maxEvidenceCommands)), nil
			}

			sessionCwd := ctx.Cwd()
			projectRoot := paramString(params, "project_root")
			if projectRoot == "" {
				projectRoot = sessionCwd
			}
			workdir := paramString(params, "workdir")
			absRoot, runDir, err := resolveConfinedWorkdir(sessionCwd, projectRoot, workdir)
			if err != nil {
				return errorToolResult(err.Error()), nil
			}

			timeoutSec := paramInt(params, "timeout", defaultEvidenceTimeoutSec)
			if timeoutSec < 1 {
				timeoutSec = defaultEvidenceTimeoutSec
			}
			if timeoutSec > maxEvidenceTimeoutSec {
				timeoutSec = maxEvidenceTimeoutSec
			}
			truncMax := paramInt(params, "truncate", defaultEvidenceTruncate)
			if truncMax < 100 {
				truncMax = 100
			}
			if truncMax > maxEvidenceTruncate {
				truncMax = maxEvidenceTruncate
			}

			// Validate ALL commands before executing any of them.
			parsed := make([][]string, len(cmds))
			for i, rawCmd := range cmds {
				argv, err := validateEvidenceCommand(rawCmd)
				if err != nil {
					return errorToolResult(err.Error()), nil
				}
				parsed[i] = argv
			}

			results := make([]map[string]any, 0, len(parsed))
			allPassed := true
			for i, argv := range parsed {
				parentCtx, parentCancel := context.WithCancel(context.Background())
				if done := ctx.Done(); done != nil {
					go func() {
						select {
						case <-done:
							parentCancel()
						case <-parentCtx.Done():
						}
					}()
				}
				runCtx, cancel := context.WithTimeout(parentCtx, time.Duration(timeoutSec)*time.Second)
				cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
				cmd.Dir = runDir
				cmd.WaitDelay = 2 * time.Second
				setProcGroup(cmd)
				cmd.Cancel = func() error {
					return killProcGroup(cmd)
				}
				var outBuf bytes.Buffer
				cmd.Stdout = &outBuf
				cmd.Stderr = &outBuf

				start := time.Now()
				runErr := cmd.Run()
				durMs := time.Since(start).Milliseconds()
				timedOut := errors.Is(runCtx.Err(), context.DeadlineExceeded)
				cancel()
				parentCancel()

				exitCode := 0
				if runErr != nil && !errors.Is(runErr, exec.ErrWaitDelay) {
					allPassed = false
					var ee *exec.ExitError
					if errors.As(runErr, &ee) {
						exitCode = ee.ExitCode()
					} else {
						exitCode = -1
					}
				} else if errors.Is(runErr, exec.ErrWaitDelay) && timedOut {
					allPassed = false
					exitCode = -1
				}
				tail, truncated := truncateTail(outBuf.String(), truncMax)
				results = append(results, map[string]any{
					"command":     cmds[i],
					"exit_code":   exitCode,
					"timed_out":   timedOut,
					"duration_ms": durMs,
					"truncated":   truncated,
					"output_tail": tail,
				})
			}

			return jsonToolResult(map[string]any{
				"ok":           true,
				"schema":       "omh_gather_evidence/v1",
				"project_root": absRoot,
				"workdir":      runDir,
				"all_passed":   allPassed,
				"results":      results,
			}, false), nil
		},
	})

}
