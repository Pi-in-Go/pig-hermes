package surface

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
)

// ── /export [profile] [-o output.tar.gz] ─────────────────────────────────────

var profileExportIncludeRoot = map[string]bool{
	"config.yaml": true,
	"SOUL.md":     true,
	"skills":      true,
	"skins":       true,
	"memories":    true,
	"prompts":     true,
	"hooks":       true,
	"plugins":     true,
}

var profileExportCredentialNames = map[string]bool{
	".env":         true,
	"auth.json":    true,
	"auth.lock":    true,
	"bot-desktop":  true,
	"state.db":     true,
	"state.db-wal": true,
	"state.db-shm": true,
}

func (s *state) cmdExport(ctx sdk.Context, args string) error {
	tokens := strings.Fields(strings.TrimSpace(args))
	var profileName, outPath string
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		switch {
		case tok == "-o" || tok == "--output":
			if i+1 >= len(tokens) {
				s.show(ctx, "Usage: /export [profile] [-o output.tar.gz]")
				return nil
			}
			outPath = tokens[i+1]
			i++
		case strings.HasPrefix(tok, "-o="):
			outPath = strings.TrimPrefix(tok, "-o=")
		case strings.HasPrefix(tok, "--output="):
			outPath = strings.TrimPrefix(tok, "--output=")
		case strings.HasPrefix(tok, "-"):
			s.show(ctx, fmt.Sprintf("Unknown /export flag %q.\nUsage: /export [profile] [-o output.tar.gz]", tok))
			return nil
		default:
			if profileName == "" {
				profileName = tok
			} else {
				s.show(ctx, "Usage: /export [profile] [-o output.tar.gz]")
				return nil
			}
		}
	}
	if profileName == "" {
		profileName = s.paths.ProfileName
		if profileName == "" {
			profileName = "default"
		}
	}

	rootHome := s.paths.RootHome
	if rootHome == "" {
		rootHome = s.paths.Home
	}
	profilesDir := s.paths.ProfilesDir
	if profilesDir == "" && rootHome != "" {
		profilesDir = filepath.Join(rootHome, "profiles")
	}

	profileDir := s.paths.Home
	if profileName == "default" {
		if rootHome != "" {
			profileDir = rootHome
		}
	} else if profileName != s.paths.ProfileName {
		if !paths.ValidateProfileName(profileName) {
			s.show(ctx, fmt.Sprintf("Error: invalid profile name %q", profileName))
			return nil
		}
		profileDir = filepath.Join(profilesDir, profileName)
	}
	if info, err := os.Stat(profileDir); err != nil || !info.IsDir() {
		s.show(ctx, fmt.Sprintf("Error: profile %q not found at %s", profileName, profileDir))
		return nil
	}

	if outPath == "" {
		exportDir := filepath.Join(rootHome, "exports")
		if err := os.MkdirAll(exportDir, 0o700); err != nil {
			s.show(ctx, fmt.Sprintf("Error: %v", err))
			return nil
		}
		outPath = filepath.Join(exportDir, fmt.Sprintf("%s-%s.tar.gz", profileName, time.Now().Format("20060102-150405")))
	} else if !filepath.IsAbs(outPath) {
		if cwd := strings.TrimSpace(ctx.Cwd()); cwd != "" {
			outPath = filepath.Join(cwd, outPath)
		}
	}
	if !strings.HasSuffix(outPath, ".tar.gz") && !strings.HasSuffix(outPath, ".tgz") {
		outPath += ".tar.gz"
	}

	if err := exportProfileArchive(profileName, profileDir, outPath); err != nil {
		s.show(ctx, fmt.Sprintf("Error: %v", err))
		return nil
	}
	s.show(ctx, fmt.Sprintf("  Exported profile '%s' to %s\n  Share this archive — credentials (.env, auth.json) were excluded.", profileName, outPath))
	return nil
}

func exportProfileArchive(profileName, profileDir, outPath string) error {
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	f, err := os.Create(outPath)
	if err != nil {
		return err
	}

	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)

	walkErr := filepath.WalkDir(profileDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		rel, err := filepath.Rel(profileDir, path)
		if err != nil || rel == "." {
			return nil
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) == 0 {
			return nil
		}
		// Root-level allow-list for default profile (mirrors upstream _DEFAULT_EXPORT_INCLUDE_ROOT).
		if profileName == "default" && !profileExportIncludeRoot[parts[0]] {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if profileExportCredentialNames[d.Name()] || strings.HasSuffix(d.Name(), ".lock") || strings.HasSuffix(d.Name(), ".pid") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil || (!info.Mode().IsRegular() && !info.IsDir()) {
			return nil
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return nil
		}
		hdr.Name = filepath.ToSlash(filepath.Join(profileName, rel))
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rf, err := os.Open(path)
		if err != nil {
			return nil
		}
		_, copyErr := io.Copy(tw, rf)
		_ = rf.Close()
		return copyErr
	})
	twErr := tw.Close()
	gzErr := gz.Close()
	fErr := f.Close()
	if walkErr != nil {
		return walkErr
	}
	if twErr != nil {
		return twErr
	}
	if gzErr != nil {
		return gzErr
	}
	return fErr
}

// ── /import <archive.tar.gz> [--name <name>] ─────────────────────────────────

func (s *state) cmdImport(ctx sdk.Context, args string) error {
	tokens := strings.Fields(strings.TrimSpace(args))
	var archiveParts []string
	var name string
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		switch {
		case tok == "--name" || tok == "-n":
			if i+1 >= len(tokens) {
				s.show(ctx, "Usage: /import <archive.tar.gz> [--name <name>]")
				return nil
			}
			name = tokens[i+1]
			i++
		case strings.HasPrefix(tok, "--name="):
			name = strings.TrimPrefix(tok, "--name=")
		case strings.HasPrefix(tok, "-"):
			s.show(ctx, fmt.Sprintf("Unknown /import flag %q.\nUsage: /import <archive.tar.gz> [--name <name>]", tok))
			return nil
		default:
			archiveParts = append(archiveParts, tok)
		}
	}
	if len(archiveParts) == 0 {
		s.show(ctx, "Usage: /import <archive.tar.gz> [--name <name>]")
		return nil
	}
	archivePath := strings.Join(archiveParts, " ")
	if !filepath.IsAbs(archivePath) {
		if _, err := os.Stat(archivePath); err != nil {
			if cwd := strings.TrimSpace(ctx.Cwd()); cwd != "" {
				candidate := filepath.Join(cwd, archivePath)
				if _, err2 := os.Stat(candidate); err2 == nil {
					archivePath = candidate
				}
			}
		}
	}
	profilesDir := s.paths.ProfilesDir
	if profilesDir == "" {
		rootHome := s.paths.RootHome
		if rootHome == "" {
			rootHome = s.paths.Home
		}
		if rootHome != "" {
			profilesDir = filepath.Join(rootHome, "profiles")
		}
	}
	profileDir, importedName, err := importProfileArchive(archivePath, profilesDir, name)
	if err != nil {
		s.show(ctx, fmt.Sprintf("Error: %v", err))
		return nil
	}
	s.show(ctx, fmt.Sprintf("  Imported profile '%s' to %s\n  Use it with: pig-hermes -p %s", importedName, profileDir, importedName))
	return nil
}

func importProfileArchive(archivePath, profilesDir, explicitName string) (string, string, error) {
	f, err := os.Open(archivePath)
	if err != nil {
		return "", "", fmt.Errorf("archive not found: %s", archivePath)
	}
	defer f.Close()

	// Pass 1: inspect top-level directory.
	gz1, err := gzip.NewReader(f)
	if err != nil {
		return "", "", fmt.Errorf("invalid tar.gz archive: %w", err)
	}
	tr1 := tar.NewReader(gz1)
	topDirs := make(map[string]bool)
	for {
		hdr, err := tr1.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			_ = gz1.Close()
			return "", "", fmt.Errorf("reading archive: %w", err)
		}
		clean := filepath.ToSlash(filepath.Clean(hdr.Name))
		if clean == "." || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "..") {
			_ = gz1.Close()
			return "", "", fmt.Errorf("unsafe path in archive: %s", hdr.Name)
		}
		parts := strings.Split(clean, "/")
		if len(parts) > 0 && parts[0] != "" {
			topDirs[parts[0]] = true
		}
	}
	_ = gz1.Close()

	if len(topDirs) != 1 {
		return "", "", fmt.Errorf("profile archive must contain exactly one top-level directory")
	}
	var archiveRoot string
	for k := range topDirs {
		archiveRoot = k
	}

	targetName := strings.TrimSpace(explicitName)
	if targetName == "" {
		targetName = archiveRoot
	}
	targetName = strings.ToLower(strings.TrimSpace(targetName))
	if targetName == "default" {
		return "", "", fmt.Errorf("cannot import as 'default' — specify a different name with --name <name>")
	}
	if !paths.ValidateProfileName(targetName) {
		return "", "", fmt.Errorf("invalid profile name %q", targetName)
	}

	targetDir := filepath.Join(profilesDir, targetName)
	if _, err := os.Stat(targetDir); err == nil {
		return "", "", fmt.Errorf("profile %q already exists at %s", targetName, targetDir)
	}
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return "", "", err
	}
	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			_ = os.RemoveAll(targetDir)
		}
	}()

	// Pass 2: extract entries into targetDir.
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", "", err
	}
	gz2, err := gzip.NewReader(f)
	if err != nil {
		return "", "", err
	}
	defer gz2.Close()
	tr2 := tar.NewReader(gz2)
	for {
		hdr, err := tr2.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", "", err
		}
		clean := filepath.ToSlash(filepath.Clean(hdr.Name))
		rel := strings.TrimPrefix(clean, archiveRoot)
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" {
			continue
		}
		dst := filepath.Join(targetDir, filepath.FromSlash(rel))
		if !strings.HasPrefix(filepath.Clean(dst), filepath.Clean(targetDir)+string(os.PathSeparator)) {
			return "", "", fmt.Errorf("unsafe archive entry %q", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return "", "", err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return "", "", err
			}
			wf, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				return "", "", err
			}
			_, copyErr := io.Copy(wf, io.LimitReader(tr2, 64<<20))
			_ = wf.Close()
			if copyErr != nil {
				return "", "", copyErr
			}
		}
	}
	cleanupOnErr = false
	return targetDir, targetName, nil
}
