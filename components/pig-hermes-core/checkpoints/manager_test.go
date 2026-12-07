package checkpoints

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckpointCreateDiffAndRestore(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	notePath := filepath.Join(work, "notes.txt")
	if err := os.WriteFile(notePath, []byte("alpha\nbeta\ngamma\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := NewManager(home)
	sha1, err := mgr.EnsureTurnSnapshot(work, "before write_file notes.txt")
	if err != nil || sha1 == "" {
		t.Fatalf("EnsureTurnSnapshot failed: sha=%q err=%v", sha1, err)
	}

	// Modify file and verify Diff against session baseline.
	if err := os.WriteFile(notePath, []byte("alpha\nBETA\ngamma\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	base := mgr.SessionBaseline(work)
	if base != sha1 {
		t.Fatalf("SessionBaseline = %q, want %q", base, sha1)
	}
	diffRes := mgr.Diff(work, base, false)
	if !diffRes.Success || !strings.Contains(diffRes.Diff, "+BETA") {
		t.Fatalf("expected +BETA in diff, got %+v", diffRes)
	}

	// Restore working tree back to checkpoint 1.
	entries := mgr.List(work)
	if len(entries) == 0 {
		t.Fatal("expected at least 1 checkpoint entry")
	}
	rest := mgr.Restore(work, entries[0].Hash, "", true)
	if !rest.Success {
		t.Fatalf("Restore failed: %+v", rest)
	}
	got, err := os.ReadFile(notePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "alpha\nbeta\ngamma\n" {
		t.Fatalf("restored content = %q, want original", string(got))
	}
}
