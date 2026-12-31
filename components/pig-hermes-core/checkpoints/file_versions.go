package checkpoints

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/safety"
)

// FileVersion is one retained checkpoint version of a single file.
type FileVersion struct {
	Hash      string `json:"hash"`
	ShortHash string `json:"short_hash"`
	Timestamp string `json:"timestamp"`
	Reason    string `json:"reason"`
	Blob      string `json:"blob"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
}

// FileVersionResult describes a single-file version restore.
type FileVersionResult struct {
	Success        bool   `json:"success"`
	Path           string `json:"path"`
	RestoredTo     string `json:"restored_to"`
	PreRestoreHash string `json:"pre_restore_hash,omitempty"`
	Error          string `json:"error,omitempty"`
}

var fileVersionRefRe = regexp.MustCompile(`^[0-9a-fA-F]{4,64}$`)

func runShadowGitLiteral(storeDir, workTree string, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	env := safety.ScrubChildEnv(os.Environ(), nil)
	env = append(env,
		"GIT_DIR="+storeDir,
		"GIT_AUTHOR_NAME=Hermes Checkpoint",
		"GIT_AUTHOR_EMAIL=checkpoint@hermes.local",
		"GIT_COMMITTER_NAME=Hermes Checkpoint",
		"GIT_COMMITTER_EMAIL=checkpoint@hermes.local",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_LITERAL_PATHSPECS=1",
	)
	if workTree != "" {
		env = append(env, "GIT_WORK_TREE="+workTree)
		cmd.Dir = workTree
	}
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

// normalizeFileVersionPath validates path stays inside workDir and returns
// workDir and its slash-separated relative name.
func normalizeFileVersionPath(workDir, path string) (string, string, error) {
	absDir, err := filepath.Abs(strings.TrimSpace(workDir))
	if err != nil {
		return "", "", err
	}
	raw := strings.TrimSpace(path)
	if raw == "" || strings.ContainsRune(raw, 0) {
		return "", "", fmt.Errorf("invalid file path")
	}
	if strings.HasPrefix(raw, "~") {
		if home, herr := os.UserHomeDir(); herr == nil && home != "" {
			raw = filepath.Join(home, strings.TrimPrefix(raw, "~"))
		}
	}
	if filepath.IsAbs(raw) {
		rel, rerr := filepath.Rel(absDir, raw)
		if rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return "", "", fmt.Errorf("file is outside the session folder")
		}
		raw = rel
	}
	clean := filepath.Clean(raw)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.IsAbs(clean) {
		return "", "", fmt.Errorf("file is outside the session folder")
	}
	// Refuse symlinks at any component below the root.
	target := absDir
	for _, part := range strings.Split(clean, string(filepath.Separator)) {
		target = filepath.Join(target, part)
		if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return "", "", fmt.Errorf("symbolic links have no file versions")
		}
	}
	realRoot := absDir
	if resolved, err := filepath.EvalSymlinks(absDir); err == nil {
		realRoot = resolved
	}
	if resolvedTarget, err := filepath.EvalSymlinks(filepath.Dir(target)); err == nil {
		if rel, rerr := filepath.Rel(realRoot, resolvedTarget); rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", "", fmt.Errorf("file is outside the session folder")
		}
	}
	return absDir, filepath.ToSlash(clean), nil
}

// FileVersions lists retained checkpoint versions for one file, newest first.
func (m *Manager) FileVersions(workDir, path string) ([]FileVersion, error) {
	if m == nil {
		return nil, fmt.Errorf("checkpoint manager not initialized")
	}
	absDir, rel, err := normalizeFileVersionPath(workDir, path)
	if err != nil {
		return nil, err
	}
	store := m.storeDir()
	if _, err := os.Stat(filepath.Join(store, "HEAD")); err != nil {
		return nil, nil
	}
	ref := m.refName(projectHash(absDir))
	if _, _, err := runShadowGitLiteral(store, "", "rev-parse", "--verify", ref); err != nil {
		return nil, nil
	}
	out, _, err := runShadowGitLiteral(store, "", "log", "-n50", "--format=%H%x09%h%x09%cI%x09%s", ref, "--", rel)
	if err != nil || strings.TrimSpace(out) == "" {
		return nil, nil
	}
	var versions []FileVersion
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		parts := strings.SplitN(line, "\t", 4)
		if len(parts) < 4 {
			continue
		}
		commit, short, ts, reason := parts[0], parts[1], parts[2], parts[3]
		blobOut, _, bloberr := runShadowGitLiteral(store, "", "rev-parse", commit+":"+rel)
		if bloberr != nil || strings.TrimSpace(blobOut) == "" {
			continue
		}
		content, _, showErr := runShadowGitLiteral(store, "", "show", commit+":"+rel)
		if showErr != nil {
			continue
		}
		sum := sha256.Sum256([]byte(content))
		versions = append(versions, FileVersion{
			Hash:      commit,
			ShortHash: short,
			Timestamp: ts,
			Reason:    reason,
			Blob:      strings.TrimSpace(blobOut),
			Size:      int64(len(content)),
			SHA256:    hex.EncodeToString(sum[:]),
		})
	}
	return versions, nil
}

// FileVersionContent returns the bytes of one retained version of path.
func (m *Manager) FileVersionContent(workDir, path, ref string) ([]byte, error) {
	if m == nil {
		return nil, fmt.Errorf("checkpoint manager not initialized")
	}
	_, rel, err := normalizeFileVersionPath(workDir, path)
	if err != nil {
		return nil, err
	}
	ref = strings.TrimSpace(ref)
	if !fileVersionRefRe.MatchString(ref) {
		return nil, fmt.Errorf("invalid version reference %q", ref)
	}
	store := m.storeDir()
	out, stderr, err := runShadowGitLiteral(store, "", "show", ref+":"+rel)
	if err != nil {
		return nil, fmt.Errorf("read version %s of %s: %s", shortHash(ref), rel, strings.TrimSpace(stderr))
	}
	return []byte(out), nil
}

// RestoreFileVersion restores one file to a retained version, taking a
// pre-restore safety checkpoint first. Paths are exact names, never pathspecs.
func (m *Manager) RestoreFileVersion(workDir, path, ref string) FileVersionResult {
	if m == nil {
		return FileVersionResult{Error: "checkpoint manager not initialized"}
	}
	absDir, rel, err := normalizeFileVersionPath(workDir, path)
	if err != nil {
		return FileVersionResult{Path: path, Error: err.Error()}
	}
	content, err := m.FileVersionContent(absDir, path, ref)
	if err != nil {
		return FileVersionResult{Path: rel, Error: err.Error()}
	}
	preHash, _ := m.Create(absDir, "pre-file-version restore "+filepath.Base(rel))
	target := filepath.Join(absDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return FileVersionResult{Path: rel, Error: err.Error()}
	}
	perm := os.FileMode(0o644)
	if info, err := os.Lstat(target); err == nil {
		if !info.Mode().IsRegular() {
			return FileVersionResult{Path: rel, Error: "only regular files have versions"}
		}
		perm = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".hermes-version-*.tmp")
	if err != nil {
		return FileVersionResult{Path: rel, Error: err.Error()}
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return FileVersionResult{Path: rel, Error: err.Error()}
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return FileVersionResult{Path: rel, Error: err.Error()}
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return FileVersionResult{Path: rel, Error: err.Error()}
	}
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return FileVersionResult{Path: rel, Error: err.Error()}
	}
	return FileVersionResult{
		Success:        true,
		Path:           rel,
		RestoredTo:     shortHash(ref),
		PreRestoreHash: shortHash(preHash),
	}
}
