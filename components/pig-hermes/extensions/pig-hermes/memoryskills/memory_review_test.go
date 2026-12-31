package memoryskills

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Pi-in-Go/pig-hermes/pig-hermes/internal/testctx"
)

func TestMemoryReviewQueuesPendingChangeAndBlocksImmediateWrite(t *testing.T) {
	p, cfg, store := makeTestProfile(t)
	cfg.MemoryReviewChanges = true
	ctx := testctx.New(t, "")

	res := handleMemoryToolWithConfig(ctx, store, cfg, map[string]any{
		"target":  "memory",
		"action":  "add",
		"content": "Pending reviewed memory entry",
	})
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Content)
	}
	payload := decodeToolJSON(t, res)
	if payload["pending_review"] != true || payload["pending_id"] == "" {
		t.Fatalf("expected pending_review payload, got %v", payload)
	}
	entries, _, _, err := store.ReadLive("memory")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("review gate must not write immediately, got entries %v", entries)
	}
	pending := store.PendingStore()
	changes, err := pending.List()
	if err != nil || len(changes) != 1 {
		t.Fatalf("expected 1 pending change, got %+v (err=%v)", changes, err)
	}
	if _, statErr := os.Stat(filepath.Join(p.MemoriesDir, "PENDING.json")); statErr != nil {
		t.Fatalf("expected PENDING.json on disk: %v", statErr)
	}
	if err := pending.Remove(changes[0].ID); err != nil {
		t.Fatal(err)
	}
	changes, _ = pending.List()
	if len(changes) != 0 {
		t.Fatalf("pending change not removed: %+v", changes)
	}
}
