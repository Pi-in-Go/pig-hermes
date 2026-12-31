package checkpoints

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileVersionsListContentAndRestore(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	notePath := filepath.Join(work, "notes.txt")
	if err := os.WriteFile(notePath, []byte("alpha\nbeta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr := NewManager(home)
	if _, err := mgr.Create(work, "first version"); err != nil {
		t.Fatalf("create first: %v", err)
	}
	if err := os.WriteFile(notePath, []byte("alpha\nBETA\ngamma\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Create(work, "second version"); err != nil {
		t.Fatalf("create second: %v", err)
	}

	versions, err := mgr.FileVersions(work, "notes.txt")
	if err != nil {
		t.Fatalf("FileVersions: %v", err)
	}
	if len(versions) != 2 {
		t.Fatalf("FileVersions = %d versions, want 2: %+v", len(versions), versions)
	}
	if !strings.Contains(versions[0].Reason, "second version") || !strings.Contains(versions[1].Reason, "first version") {
		t.Fatalf("versions not newest-first with reasons: %+v", versions)
	}
	content, err := mgr.FileVersionContent(work, "notes.txt", versions[1].Hash)
	if err != nil || string(content) != "alpha\nbeta\n" {
		t.Fatalf("FileVersionContent oldest = %q (err=%v), want original", content, err)
	}

	res := mgr.RestoreFileVersion(work, "notes.txt", versions[1].Hash)
	if !res.Success {
		t.Fatalf("RestoreFileVersion failed: %+v", res)
	}
	got, err := os.ReadFile(notePath)
	if err != nil || string(got) != "alpha\nbeta\n" {
		t.Fatalf("restored file = %q (err=%v), want original", got, err)
	}
	if res.PreRestoreHash == "" || res.RestoredTo == "" {
		t.Fatalf("expected restore hashes, got %+v", res)
	}
}

func TestFileVersionsRejectEscapeAndInvalidRefs(t *testing.T) {
	home := t.TempDir()
	work := t.TempDir()
	mgr := NewManager(home)
	if _, err := mgr.FileVersions(work, "../outside.txt"); err == nil {
		t.Fatal("expected path escape rejection")
	}
	if _, err := mgr.FileVersionContent(work, "notes.txt", "--output=/tmp/x"); err == nil {
		t.Fatal("expected invalid ref rejection")
	}
	res := mgr.RestoreFileVersion(work, "../outside.txt", "abcdef")
	if res.Success {
		t.Fatal("expected restore escape rejection")
	}
}
