package surface

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func decodeSessionsPayload(t *testing.T, lines []string) sessionsOverlayPayload {
	t.Helper()
	var b strings.Builder
	found := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !found {
			if idx := strings.Index(trimmed, "__HERMES_OVERLAY_B64__:"); idx >= 0 {
				b.WriteString(trimmed[idx+len("__HERMES_OVERLAY_B64__:"):])
				found = true
			}
			continue
		}
		b.WriteString(trimmed)
	}
	if !found {
		t.Fatalf("no sessions overlay payload in lines")
	}
	raw, err := base64.StdEncoding.DecodeString(b.String())
	if err != nil {
		t.Fatalf("decode sessions base64: %v", err)
	}
	var env struct {
		Kind string          `json:"kind"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("decode sessions envelope: %v", err)
	}
	if env.Kind != "sessions" {
		t.Fatalf("expected sessions overlay, got %q", env.Kind)
	}
	var payload sessionsOverlayPayload
	if err := json.Unmarshal(env.Data, &payload); err != nil {
		t.Fatalf("decode sessions payload: %v", err)
	}
	return payload
}

func TestSessionsOverlayMetadataAndKeys(t *testing.T) {
	now := time.Now().UTC()
	oldStart := now.Add(-(72*time.Hour + time.Hour)).Format(time.RFC3339)
	live := []sessionListItem{{ID: "sess-live", Title: "Live session", Source: "live"}}
	stored := []sessionListItem{
		{
			ID:           "sess-old",
			Title:        "Older session",
			Source:       "pig",
			MessageCount: 8,
			StartedAt:    oldStart,
			UpdatedAt:    now.Format(time.RFC3339), // age must use started_at like upstream
		},
		{
			ID:           "sess-new",
			Title:        "Fresh session",
			Source:       "pig",
			MessageCount: 2,
			StartedAt:    now.Format(time.RFC3339),
			UpdatedAt:    now.Format(time.RFC3339),
		},
	}
	comp := &sessionsOverlayComponent{
		live:   live,
		stored: stored,
		model:  "gpt-6.1-sol",
		sel:    1,
	}
	payload := decodeSessionsPayload(t, comp.Render(120))
	if payload.LiveCount != 1 || payload.ResumableCount != 2 || payload.Selected != 1 {
		t.Fatalf("unexpected sessions counts/selection: %+v", payload)
	}
	if len(payload.Rows) != 3 {
		t.Fatalf("expected 3 session rows, got %d", len(payload.Rows))
	}
	liveRow := payload.Rows[0]
	if liveRow.Kind != "live" || !liveRow.Current || liveRow.Status != "idle" || liveRow.Model != "gpt-6.1-sol" || liveRow.Title != "Live session" {
		t.Fatalf("unexpected live row metadata: %+v", liveRow)
	}
	oldRow := payload.Rows[1]
	if oldRow.Kind != "history" || oldRow.Age != "3d ago" || oldRow.MessageCount != 8 || oldRow.Title != "Older session" || oldRow.ConfirmDel {
		t.Fatalf("history row age/messages must come from started_at, got %+v", oldRow)
	}
	if payload.Rows[2].Age != "today" {
		t.Fatalf("expected today age for fresh session, got %q", payload.Rows[2].Age)
	}

	// New-row prompt editing: type, backspace, move down/up, Enter starts a new session.
	comp.sel = 0
	if _, err := comp.HandleInput("a"); err != nil {
		t.Fatal(err)
	}
	if _, err := comp.HandleInput("b"); err != nil {
		t.Fatal(err)
	}
	if _, err := comp.HandleInput("\x7f"); err != nil {
		t.Fatal(err)
	}
	if _, err := comp.HandleInput("\x1b[B"); err != nil { // move down to live list
		t.Fatal(err)
	}
	if comp.sel != 1 {
		t.Fatalf("expected down to select row 1, got %d", comp.sel)
	}
	if _, err := comp.HandleInput("\x1b[A"); err != nil { // back to +new
		t.Fatal(err)
	}
	if comp.sel != 0 {
		t.Fatalf("expected up back to +new, got %d", comp.sel)
	}
	enterRes, _ := comp.HandleInput("\r")
	val, _ := enterRes.Value.(map[string]any)
	if !enterRes.Done || val["action"] != "new" || val["prompt"] != "a" {
		t.Fatalf("unexpected new-row Enter result: done=%v value=%+v", enterRes.Done, val)
	}

	// Ctrl+N creates a new live session immediately; Ctrl+R refreshes.
	comp2 := &sessionsOverlayComponent{live: live, stored: stored, sel: 1}
	ctrlN, _ := comp2.HandleInput("\x0e")
	if v, _ := ctrlN.Value.(map[string]any); !ctrlN.Done || v["action"] != "new" {
		t.Fatalf("Ctrl+N should return new action, got %+v", ctrlN.Value)
	}
	ctrlR, _ := comp2.HandleInput("\x12")
	if v, _ := ctrlR.Value.(map[string]any); !ctrlR.Done || v["action"] != "refresh" {
		t.Fatalf("Ctrl+R should return refresh action, got %+v", ctrlR.Value)
	}

	// History row: d arms delete, second d deletes the session id.
	comp3 := &sessionsOverlayComponent{live: live, stored: stored, sel: 2}
	if _, err := comp3.HandleInput("d"); err != nil {
		t.Fatal(err)
	}
	armed := decodeSessionsPayload(t, comp3.Render(120))
	if !armed.Rows[1].ConfirmDel {
		t.Fatalf("expected first d to arm delete on history row: %+v", armed.Rows[1])
	}
	delRes, _ := comp3.HandleInput("d")
	delVal, _ := delRes.Value.(map[string]any)
	if !delRes.Done || delVal["action"] != "delete" || delVal["id"] != "sess-old" {
		t.Fatalf("unexpected second-d delete result: %+v", delRes.Value)
	}

	// q cancels the picker.
	cancelRes, _ := comp2.HandleInput("q")
	if v, _ := cancelRes.Value.(map[string]any); v["action"] != "cancel" {
		t.Fatalf("expected q cancel, got %+v", cancelRes.Value)
	}

	// relativeSessionAgeString covers the empty / today / yesterday / days paths.
	if got := relativeSessionAgeString(""); got != "today" {
		t.Fatalf("empty age = %q, want today", got)
	}
	if got := relativeSessionAgeString(now.Add(-30 * time.Hour).Format(time.RFC3339)); got != "yesterday" {
		t.Fatalf("30h age = %q, want yesterday", got)
	}
	if got := relativeSessionAgeString(now.Add(-4 * 24 * time.Hour).Format(time.RFC3339)); got != "4d ago" {
		t.Fatalf("4d age = %q, want 4d ago", got)
	}
}
