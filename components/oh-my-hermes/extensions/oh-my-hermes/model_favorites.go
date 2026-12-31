package ohmyhermes

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// ChoiceMark is the shared selection marker aligned with oh-my-hermes v1.3.1
// (`src/tui/prompts.py` CHOICE_MARK).
const ChoiceMark = "▸ "

const modelFavoritesFilename = "model-favorites.json"

func modelFavoritesPath(omhHome string) string {
	return filepath.Join(omhHome, modelFavoritesFilename)
}

// ModelFavKey builds the canonical "<providerSlug>/<model>" key used by
// oh-my-hermes v1.3.1 (`apps/omher/src/chat/model/modelFavorites.ts`).
func ModelFavKey(providerSlug, model string) string {
	p := strings.TrimSpace(providerSlug)
	m := strings.TrimSpace(model)
	if p == "" || m == "" {
		return ""
	}
	return p + "/" + m
}

// ReadModelFavorites loads persisted unique "<provider>/<model>" favorites from
// <hermesHome>/omh/model-favorites.json, filtering malformed entries.
func ReadModelFavorites(hermesHome string) []string {
	if strings.TrimSpace(hermesHome) == "" {
		return nil
	}
	raw, err := os.ReadFile(modelFavoritesPath(hermesHome))
	if err != nil || len(raw) == 0 {
		return nil
	}
	var parsed []string
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	seen := make(map[string]bool, len(parsed))
	out := make([]string, 0, len(parsed))
	for _, item := range parsed {
		item = strings.TrimSpace(item)
		if !strings.Contains(item, "/") || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

// IsModelFavorite reports whether either "<provider>/<model>" or the bare model ID
// (for custom/providerless entries) is starred in favs.
func IsModelFavorite(favs map[string]bool, providerSlug, model string) bool {
	if len(favs) == 0 {
		return false
	}
	if key := ModelFavKey(providerSlug, model); key != "" && favs[key] {
		return true
	}
	return favs[strings.TrimSpace(model)]
}

// ToggleModelFavorite adds or removes key ("<provider>/<model>") in
// <hermesHome>/omh/model-favorites.json and returns whether it is now starred.
func ToggleModelFavorite(hermesHome, key string) (bool, error) {
	key = strings.TrimSpace(key)
	slash := strings.IndexByte(key, '/')
	if slash <= 0 || slash >= len(key)-1 {
		return false, nil
	}
	cur := ReadModelFavorites(hermesHome)
	var next []string
	removed := false
	for _, item := range cur {
		if item == key {
			removed = true
			continue
		}
		next = append(next, item)
	}
	starred := false
	if !removed {
		next = append(next, key)
		starred = true
	}
	path := modelFavoritesPath(hermesHome)
	if len(next) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return false, err
		}
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return false, err
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return false, err
	}
	return starred, nil
}
