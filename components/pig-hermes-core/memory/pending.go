package memory

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const PendingChangesSchema = "hermes_pending_memory/v1"

// PendingChange is a memory batch held for review before it is applied.
type PendingChange struct {
	Schema     string      `json:"schema"`
	ID         string      `json:"id"`
	SessionID  string      `json:"session_id,omitempty"`
	Target     Target      `json:"target"`
	Operations []Operation `json:"operations"`
	Summary    string      `json:"summary"`
	CreatedAt  string      `json:"created_at"`
}

type pendingChangesFile struct {
	Schema  string          `json:"schema"`
	Changes []PendingChange `json:"changes"`
}

// PendingStore persists pending memory changes under <memoriesDir>/PENDING.json.
type PendingStore struct {
	mu   sync.Mutex
	path string
}

// PendingStore returns the review queue for this store's memories directory.
func (s *Store) PendingStore() *PendingStore {
	if s == nil {
		return nil
	}
	return NewPendingStore(s.dir)
}

// NewPendingStore creates a review queue rooted at memoriesDir.
func NewPendingStore(memoriesDir string) *PendingStore {
	if memoriesDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			memoriesDir = filepath.Join(home, ".hermes", "memories")
		}
	}
	return &PendingStore{path: filepath.Join(memoriesDir, "PENDING.json")}
}

func (p *PendingStore) loadLocked() (pendingChangesFile, error) {
	doc := pendingChangesFile{Schema: PendingChangesSchema}
	raw, err := os.ReadFile(p.path)
	if err != nil {
		if os.IsNotExist(err) {
			return doc, nil
		}
		return doc, err
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &doc); err != nil {
			return doc, err
		}
	}
	if doc.Schema == "" {
		doc.Schema = PendingChangesSchema
	}
	return doc, nil
}

func (p *PendingStore) saveLocked(doc pendingChangesFile) error {
	doc.Schema = PendingChangesSchema
	if len(doc.Changes) == 0 {
		if err := os.Remove(p.path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(p.path, string(raw)+"\n")
}

func pendingChangeSummary(target Target, ops []Operation) string {
	if len(ops) == 1 {
		op := ops[0]
		text := op.Content
		if op.Action == "remove" {
			text = op.OldText
		}
		if len(text) > 80 {
			text = text[:77] + "..."
		}
		return fmt.Sprintf("%s %s: %s", target, op.Action, text)
	}
	return fmt.Sprintf("%s batch of %d operation(s)", target, len(ops))
}

// Add queues a memory change for review.
func (p *PendingStore) Add(sessionID string, target Target, ops []Operation) (PendingChange, error) {
	if p == nil {
		return PendingChange{}, fmt.Errorf("pending memory store unavailable")
	}
	if len(ops) == 0 {
		return PendingChange{}, fmt.Errorf("no memory operations to review")
	}
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	rec := PendingChange{
		Schema:     PendingChangesSchema,
		ID:         "mem-" + hex.EncodeToString(buf[:]),
		SessionID:  sessionID,
		Target:     target,
		Operations: append([]Operation(nil), ops...),
		Summary:    pendingChangeSummary(target, ops),
		CreatedAt:  time.Now().UTC().Format(time.RFC3339),
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	doc, err := p.loadLocked()
	if err != nil {
		return PendingChange{}, err
	}
	doc.Changes = append(doc.Changes, rec)
	if err := p.saveLocked(doc); err != nil {
		return PendingChange{}, err
	}
	return rec, nil
}

// List returns queued memory changes in creation order.
func (p *PendingStore) List() ([]PendingChange, error) {
	if p == nil {
		return nil, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	doc, err := p.loadLocked()
	if err != nil {
		return nil, err
	}
	out := make([]PendingChange, len(doc.Changes))
	copy(out, doc.Changes)
	return out, nil
}

// Get retrieves one queued change by ID.
func (p *PendingStore) Get(id string) (PendingChange, bool, error) {
	if p == nil {
		return PendingChange{}, false, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	doc, err := p.loadLocked()
	if err != nil {
		return PendingChange{}, false, err
	}
	for _, c := range doc.Changes {
		if c.ID == id {
			return c, true, nil
		}
	}
	return PendingChange{}, false, nil
}

// Remove drops one queued change by ID.
func (p *PendingStore) Remove(id string) error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	doc, err := p.loadLocked()
	if err != nil {
		return err
	}
	kept := doc.Changes[:0]
	for _, c := range doc.Changes {
		if c.ID != id {
			kept = append(kept, c)
		}
	}
	doc.Changes = kept
	return p.saveLocked(doc)
}
