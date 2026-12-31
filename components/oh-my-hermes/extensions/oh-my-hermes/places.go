package ohmyhermes

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	hermespaths "github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
)

const HandoverSchema = "omh_handover/v1"

// HandoverRecord is one proposed measured handover (upstream v7 handover
// replaces `/persistent outcome`: target, measurement, and token budget).
type HandoverRecord struct {
	Schema      string `json:"schema"`
	HandoverID  string `json:"handover_id"`
	SessionID   string `json:"session_id,omitempty"`
	Target      string `json:"target"`
	Measurement string `json:"measurement,omitempty"`
	TokenBudget int    `json:"token_budget,omitempty"`
	Status      string `json:"status"`
	CreatedAt   string `json:"created_at"`
}

type handoverFile struct {
	Schema  string           `json:"schema"`
	Records []HandoverRecord `json:"records"`
}

type handoverState struct {
	Enabled   bool   `json:"enabled"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

func handoverDir(pathsFn func() OMHPaths) string {
	return filepath.Join(pathsFn().RuntimeDir, "handover")
}

func handoverRecordsPath(pathsFn func() OMHPaths) string {
	return filepath.Join(handoverDir(pathsFn), "records.json")
}

func handoverStatePath(pathsFn func() OMHPaths) string {
	return filepath.Join(handoverDir(pathsFn), "state.json")
}

func loadHandoverFile(pathsFn func() OMHPaths) handoverFile {
	doc := handoverFile{Schema: HandoverSchema}
	_, _ = readJSON(handoverRecordsPath(pathsFn), &doc)
	if doc.Schema == "" {
		doc.Schema = HandoverSchema
	}
	return doc
}

func loadHandoverState(pathsFn func() OMHPaths) handoverState {
	var st handoverState
	_, _ = readJSON(handoverStatePath(pathsFn), &st)
	return st
}

func saveHandoverState(pathsFn func() OMHPaths, enabled bool) error {
	if err := os.MkdirAll(handoverDir(pathsFn), 0o755); err != nil {
		return err
	}
	return atomicWriteJSON(handoverStatePath(pathsFn), handoverState{
		Enabled:   enabled,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *surfaceState) recordHandover(ctx sdk.Context, target, measurement string, budget int) (HandoverRecord, error) {
	pathsFn := s.paths
	doc := loadHandoverFile(pathsFn)
	rec := HandoverRecord{
		Schema:      HandoverSchema,
		HandoverID:  newShortID("hand"),
		SessionID:   resolveSessionID(ctx),
		Target:      strings.TrimSpace(target),
		Measurement: strings.TrimSpace(measurement),
		TokenBudget: budget,
		Status:      "proposed",
		CreatedAt:   time.Now().UTC().Format(time.RFC3339),
	}
	if rec.Measurement == "" {
		rec.Measurement = "verification command exits 0 on the current commit"
	}
	if rec.TokenBudget <= 0 {
		rec.TokenBudget = 40000
	}
	doc.Records = append(doc.Records, rec)
	if err := os.MkdirAll(handoverDir(pathsFn), 0o755); err != nil {
		return HandoverRecord{}, err
	}
	if err := atomicWriteJSON(handoverRecordsPath(pathsFn), doc); err != nil {
		return HandoverRecord{}, err
	}
	return rec, nil
}

type cronInboxJob struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	ScheduleDisplay string `json:"schedule_display"`
	State           string `json:"state"`
	LastStatus      string `json:"last_status"`
	LastError       string `json:"last_error"`
	NextRunAt       string `json:"next_run_at"`
	LastRunAt       string `json:"last_run_at"`
}

func readCronInboxJobs() []cronInboxJob {
	hp := hermespaths.ResolveProfilePaths("")
	raw, err := os.ReadFile(hp.CronJobsFile)
	if err != nil || len(raw) == 0 {
		return nil
	}
	var envelope struct {
		Jobs []cronInboxJob `json:"jobs"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil && len(envelope.Jobs) > 0 {
		return envelope.Jobs
	}
	var list []cronInboxJob
	if err := json.Unmarshal(raw, &list); err == nil {
		return list
	}
	return nil
}

// placesInbox collects scheduled jobs and recent run results for /inbox.
func (s *surfaceState) placesInbox() []string {
	var items []string
	for _, job := range readCronInboxJobs() {
		name := strings.TrimSpace(job.Name)
		if name == "" {
			name = strings.TrimSpace(job.ID)
		}
		if name == "" {
			name = "scheduled job"
		}
		when := strings.TrimSpace(job.NextRunAt)
		if when == "" {
			when = strings.TrimSpace(job.ScheduleDisplay)
		}
		line := fmt.Sprintf("⏱ %s", name)
		if when != "" {
			line += " — " + when
		}
		if job.State != "" {
			line += " [" + job.State + "]"
		}
		if job.LastStatus != "" {
			line += " last=" + job.LastStatus
		}
		if job.LastError != "" {
			line += " error=" + job.LastError
		}
		items = append(items, line)
	}
	if comps, err := s.completionsList(); err == nil && len(comps) > 0 {
		start := len(comps) - 5
		if start < 0 {
			start = 0
		}
		for i := len(comps) - 1; i >= start; i-- {
			rec := comps[i]
			mark := "✓"
			if !rec.Verified {
				mark = "!"
			}
			items = append(items, fmt.Sprintf("%s completion %s — %s", mark, rec.RecordID, rec.Task))
		}
	}
	return items
}

func (s *surfaceState) completionsList() ([]CompletionRecord, error) {
	if s == nil || s.paths == nil {
		return nil, nil
	}
	return NewCompletionStore(s.paths).List()
}

// placesSignals collects items that need a person: failed DAGs, ready DAG
// frontiers, active loops, pending memory records, and unverified completions.
func (s *surfaceState) placesSignals() []string {
	var items []string
	if s.dags != nil {
		if runs, err := s.dags.List(); err == nil {
			for _, run := range runs {
				switch strings.ToLower(run.Status) {
				case "failed":
					items = append(items, fmt.Sprintf("✗ DAG %s failed — %s", run.RunID, run.Title))
				case "active", "":
					if ready := ReadyNodes(run); len(ready) > 0 {
						items = append(items, fmt.Sprintf("▶ DAG %s ready — %s", run.RunID, strings.Join(ready, ", ")))
					}
				}
			}
		}
	}
	if s.loops != nil {
		if loops, err := s.loops.List(); err == nil {
			for _, lp := range loops {
				if strings.EqualFold(lp.Status, "active") {
					items = append(items, fmt.Sprintf("↻ Loop %s active (%d/%d) — %s", lp.LoopID, lp.Iteration, lp.MaxIterations, lp.Goal))
				}
			}
		}
	}
	if s.paths != nil {
		recs, _ := newOMHMemoryRecordStore(s.paths).list()
		for _, r := range recs {
			if r.Status == "pending" {
				items = append(items, fmt.Sprintf("◇ Memory %s pending — %s", r.RecordID, r.Summary))
			}
		}
	}
	if comps, err := s.completionsList(); err == nil {
		for _, rec := range comps {
			if !rec.Verified {
				items = append(items, fmt.Sprintf("! Completion %s unverified — %s", rec.RecordID, rec.Task))
			}
		}
	}
	return items
}

type artifactEntry struct {
	Path string
	Size int64
}

// placesArtifacts lists persisted OMH state files for /artifacts.
func (s *surfaceState) placesArtifacts() []artifactEntry {
	if s == nil || s.paths == nil {
		return nil
	}
	home := s.paths().Home
	roots := []string{
		filepath.Join(home, "documents"),
		filepath.Join(home, "handover"),
		filepath.Join(home, "runtime"),
	}
	var out []artifactEntry
	const maxArtifacts = 50
	for _, root := range roots {
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if d.IsDir() {
				if strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasPrefix(d.Name(), ".") || strings.HasSuffix(d.Name(), ".lock") {
				return nil
			}
			rel, err := filepath.Rel(home, path)
			if err != nil {
				rel = path
			}
			size := int64(0)
			if fi, err := d.Info(); err == nil {
				size = fi.Size()
			}
			out = append(out, artifactEntry{Path: filepath.ToSlash(rel), Size: size})
			if len(out) >= maxArtifacts {
				return filepath.SkipAll
			}
			return nil
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func (s *surfaceState) renderPlacesHub() string {
	inbox := s.placesInbox()
	signals := s.placesSignals()
	artifacts := s.placesArtifacts()
	dags, _ := s.dags.List()
	activeDAGs := 0
	for _, d := range dags {
		if strings.EqualFold(d.Status, "active") {
			activeDAGs++
		}
	}
	teams, _ := s.teams.List()
	return strings.Join([]string{
		"⚚ OMH Places",
		fmt.Sprintf("  Inbox      %d item(s)", len(inbox)),
		fmt.Sprintf("  Signals    %d need you", len(signals)),
		fmt.Sprintf("  Artifacts  %d file(s)", len(artifacts)),
		fmt.Sprintf("  Board      %d DAG run(s) (%d active)", len(dags), activeDAGs),
		fmt.Sprintf("  Bots       %d team(s), %d delegation(s)", len(teams), len(s.teams.Delegations())),
		"  Use /inbox, /signals, /artifacts, /dag, /bots",
	}, "\n")
}

func (s *surfaceState) renderInbox() string {
	items := s.placesInbox()
	if len(items) == 0 {
		return "⚚ OMH Inbox\n  Inbox is empty."
	}
	return "⚚ OMH Inbox\n  " + strings.Join(items, "\n  ")
}

func (s *surfaceState) renderSignals() string {
	items := s.placesSignals()
	if len(items) == 0 {
		return "⚚ OMH Signals\n  No signals need you."
	}
	return "⚚ OMH Signals\n  " + strings.Join(items, "\n  ")
}

func (s *surfaceState) renderArtifacts() string {
	items := s.placesArtifacts()
	if len(items) == 0 {
		return "⚚ OMH Artifacts\n  No artifacts yet."
	}
	lines := make([]string, 0, len(items))
	for _, it := range items {
		lines = append(lines, fmt.Sprintf("%s (%d B)", it.Path, it.Size))
	}
	return "⚚ OMH Artifacts\n  " + strings.Join(lines, "\n  ")
}

func (s *surfaceState) renderHandoverStatus() string {
	settings := ReadOMHSettings(s.paths)
	st := loadHandoverState(s.paths)
	doc := loadHandoverFile(s.paths)
	mainSession := settings.MainSession
	if mainSession == "" {
		mainSession = "default"
	}
	delegation := settings.DelegationBackend
	if delegation == "" {
		delegation = "hermes"
	}
	return strings.Join([]string{
		"⚚ OMH Handover",
		fmt.Sprintf("  main_session:       %s", mainSession),
		fmt.Sprintf("  card_contract:      %s", onOff(settings.CardContract)),
		fmt.Sprintf("  card_review:        %s", onOff(settings.CardReview)),
		fmt.Sprintf("  delegation.backend: %s", delegation),
		fmt.Sprintf("  handover:           %s", onOff(st.Enabled)),
		fmt.Sprintf("  records:            %d", len(doc.Records)),
		"  Use /handover <target> [budget=N] to record a measured handover.",
	}, "\n")
}

func onOff(v bool) string {
	if v {
		return "on"
	}
	return "off"
}

func (s *surfaceState) runHandover(ctx sdk.Context, args string) error {
	raw := strings.TrimSpace(args)
	fields := strings.Fields(raw)
	if raw == "" || (len(fields) == 1 && strings.EqualFold(fields[0], "status")) {
		s.show(ctx, s.renderHandoverStatus())
		return nil
	}
	switch strings.ToLower(fields[0]) {
	case "list":
		doc := loadHandoverFile(s.paths)
		if len(doc.Records) == 0 {
			s.show(ctx, "⚚ OMH Handover\n  No handover records.")
			return nil
		}
		var lines []string
		for i := len(doc.Records) - 1; i >= 0; i-- {
			r := doc.Records[i]
			lines = append(lines, fmt.Sprintf("%s [%s] %s — %s (budget=%d)", r.HandoverID, r.Status, r.Target, r.Measurement, r.TokenBudget))
		}
		s.show(ctx, "⚚ OMH Handover\n  "+strings.Join(lines, "\n  "))
		return nil
	case "on":
		if err := saveHandoverState(s.paths, true); err != nil {
			s.show(ctx, "handover error: "+err.Error())
			return nil
		}
		s.show(ctx, "OMH handover enabled.")
		return nil
	case "off":
		if err := saveHandoverState(s.paths, false); err != nil {
			s.show(ctx, "handover error: "+err.Error())
			return nil
		}
		s.show(ctx, "OMH handover disabled.")
		return nil
	}

	budget := 40000
	var targetParts []string
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		switch {
		case strings.HasPrefix(f, "budget="):
			if n, err := strconv.Atoi(strings.TrimPrefix(f, "budget=")); err == nil && n > 0 {
				budget = n
			}
		case f == "--budget" && i+1 < len(fields):
			i++
			if n, err := strconv.Atoi(fields[i]); err == nil && n > 0 {
				budget = n
			}
		default:
			targetParts = append(targetParts, f)
		}
	}
	target := strings.TrimSpace(strings.Join(targetParts, " "))
	if target == "" {
		s.show(ctx, "Usage: /handover <target> [budget=N] | status | list | on | off")
		return nil
	}
	rec, err := s.recordHandover(ctx, target, "", budget)
	if err != nil {
		s.show(ctx, "handover error: "+err.Error())
		return nil
	}
	s.show(ctx, fmt.Sprintf("Handover recorded: %s\n  target: %s\n  measurement: %s\n  token budget: %d",
		rec.HandoverID, rec.Target, rec.Measurement, rec.TokenBudget))
	return nil
}
