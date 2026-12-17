package ohmyhermes_test

import (
	"path/filepath"
	"strings"
	"testing"

	ohmyhermes "github.com/Pi-in-Go/pig-hermes/oh-my-hermes"
)

func TestModelFavoritesPersistenceAndCommand(t *testing.T) {
	omhHome := setupTempOMH(t)
	home := filepath.Dir(omhHome)
	key := ohmyhermes.ModelFavKey("anthropic", "claude-sonnet-4-6")
	if key != "anthropic/claude-sonnet-4-6" {
		t.Fatalf("unexpected ModelFavKey: %q", key)
	}

	starred, err := ohmyhermes.ToggleModelFavorite(omhHome, key)
	if err != nil || !starred {
		t.Fatalf("expected ToggleModelFavorite add to return starred=true, err=nil; got %v, %v", starred, err)
	}
	list := ohmyhermes.ReadModelFavorites(omhHome)
	if len(list) != 1 || list[0] != key {
		t.Fatalf("expected persisted [ %s ], got %v", key, list)
	}
	favMap := map[string]bool{key: true}
	if !ohmyhermes.IsModelFavorite(favMap, "anthropic", "claude-sonnet-4-6") {
		t.Fatalf("expected IsModelFavorite=true")
	}

	// Verify malformed key is ignored cleanly.
	if ok, err := ohmyhermes.ToggleModelFavorite(omhHome, "no-slash"); err != nil || ok {
		t.Fatalf("expected invalid favorite key ignored, got ok=%v err=%v", ok, err)
	}

	// Verify toggle off removes the key and cleans up file.
	starred, err = ohmyhermes.ToggleModelFavorite(omhHome, key)
	if err != nil || starred {
		t.Fatalf("expected ToggleModelFavorite remove to return starred=false, got %v, %v", starred, err)
	}
	if got := ohmyhermes.ReadModelFavorites(omhHome); len(got) != 0 {
		t.Fatalf("expected empty favorites after toggle-off, got %v", got)
	}

	// Exercise /omh-model fav and favs commands via fake host.
	h := StartHost(t, ohmyhermes.Extension(), HostOptions{
		Mode: "tui",
		Cwd:  filepath.Join(home, "ws"),
	})
	if errMsg := h.Command("omh-model", "fav openai/gpt-5.4"); errMsg != "" {
		t.Fatalf("/omh-model fav failed: %s", errMsg)
	}
	if errMsg := h.Command("omh-model", "favs"); errMsg != "" {
		t.Fatalf("/omh-model favs failed: %s", errMsg)
	}
	if len(ohmyhermes.ReadModelFavorites(omhHome)) != 1 {
		t.Fatalf("expected /omh-model fav to persist favorite")
	}
	if !strings.Contains(ohmyhermes.ChoiceMark, "▸") {
		t.Fatalf("expected shared OMH choice mark")
	}
}
