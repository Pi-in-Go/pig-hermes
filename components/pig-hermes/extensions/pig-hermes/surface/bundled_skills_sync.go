package surface

import (
	"crypto/md5"
	"embed"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed all:bundled_skills
var bundledSkillsFS embed.FS

// SyncBundledSkills seeds upstream Hermes's 44 bundled skills into skillsDir
// on first run (without overwriting user-modified skills) and writes
// `.bundled_manifest` with `<name>:<md5>` entries matching upstream
// tools/skills_sync.py.
func SyncBundledSkills(skillsDir string) error {
	if strings.TrimSpace(skillsDir) == "" {
		return nil
	}
	if err := os.MkdirAll(skillsDir, 0o755); err != nil {
		return err
	}
	manifestPath := filepath.Join(skillsDir, ".bundled_manifest")
	existingManifest := map[string]string{}
	if raw, err := os.ReadFile(manifestPath); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if k, v, ok := strings.Cut(line, ":"); ok {
				existingManifest[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
	}

	changed := false
	err := fs.WalkDir(bundledSkillsFS, "bundled_skills", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		if d.Name() != "SKILL.md" {
			return nil
		}
		rel := strings.TrimPrefix(p, "bundled_skills/")
		skillName := filepath.Base(filepath.Dir(rel))
		data, err := bundledSkillsFS.ReadFile(p)
		if err != nil {
			return err
		}
		sum := md5.Sum(data)
		hash := hex.EncodeToString(sum[:])

		dstPath := filepath.Join(skillsDir, filepath.FromSlash(rel))
		if _, statErr := os.Stat(dstPath); os.IsNotExist(statErr) {
			if _, recorded := existingManifest[skillName]; !recorded {
				if mkErr := os.MkdirAll(filepath.Dir(dstPath), 0o755); mkErr != nil {
					return mkErr
				}
				if wErr := os.WriteFile(dstPath, data, 0o644); wErr != nil {
					return wErr
				}
				existingManifest[skillName] = hash
				changed = true
			}
		} else if _, recorded := existingManifest[skillName]; !recorded {
			existingManifest[skillName] = hash
			changed = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	if changed || len(existingManifest) == 0 {
		keys := make([]string, 0, len(existingManifest))
		for k := range existingManifest {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var b strings.Builder
		for _, k := range keys {
			b.WriteString(k)
			b.WriteByte(':')
			b.WriteString(existingManifest[k])
			b.WriteByte('\n')
		}
		_ = os.WriteFile(manifestPath, []byte(b.String()), 0o644)
	}
	return nil
}

// skillRequiresUnavailableToolset reports whether a SKILL.md frontmatter
// declares `requires_toolsets: [kanban]` (or another toolset not active in
// default hermes-cli), matching upstream's 43-of-44 discovery filtering.
func skillRequiresUnavailableToolset(skillPath string) bool {
	raw, err := os.ReadFile(skillPath)
	if err != nil {
		return false
	}
	txt := string(raw)
	if !strings.HasPrefix(txt, "---") {
		return false
	}
	end := strings.Index(txt[3:], "\n---")
	if end < 0 {
		return false
	}
	fm := txt[3 : 3+end]
	for _, line := range strings.Split(fm, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "requires_toolsets:") {
			val := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "requires_toolsets:")))
			if strings.Contains(val, "kanban") {
				return true
			}
		}
	}
	return false
}
