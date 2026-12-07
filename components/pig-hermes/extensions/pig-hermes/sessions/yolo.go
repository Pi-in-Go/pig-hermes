package sessions

import (
	"encoding/json"
	"strings"
	"sync"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
)

const yoloEntryType = "hermes_yolo"

var (
	yoloMu          sync.RWMutex
	yoloBySession   = make(map[string]bool)
	yoloLaunchFixed bool
)

// FreezeLaunchYolo marks process-level --yolo / HERMES_YOLO_MODE as frozen so
// per-session restores never override a launch-wide bypass.
func FreezeLaunchYolo(enabled bool) {
	yoloMu.Lock()
	yoloLaunchFixed = enabled
	yoloMu.Unlock()
}

// IsLaunchYoloFrozen reports whether process-level --yolo / HERMES_YOLO_MODE is active.
func IsLaunchYoloFrozen() bool {
	yoloMu.RLock()
	defer yoloMu.RUnlock()
	return yoloLaunchFixed
}

// IsSessionYoloEnabled reports whether sessionKey has per-session YOLO enabled
// (or process-wide launch YOLO is frozen on).
func IsSessionYoloEnabled(sessionKey string) bool {
	yoloMu.RLock()
	defer yoloMu.RUnlock()
	if yoloLaunchFixed {
		return true
	}
	if strings.TrimSpace(sessionKey) == "" {
		return false
	}
	return yoloBySession[sessionKey]
}

// ToggleSessionYolo flips (when explicit==nil) or sets per-session YOLO for sessionKey,
// persists the custom entry to the active session log via ctx.AppendEntry BEFORE flipping
// the live flag (matching upstream tools/approval_yolo.py:toggle_session_yolo), and syncs cfg.
func ToggleSessionYolo(ctx sdk.Context, cfg *config.Config, explicit *bool) bool {
	sid := currentSessionID(ctx)
	persisted, hasPersisted := readPersistedYolo(ctx)

	var next bool
	if explicit != nil {
		next = *explicit
	} else {
		cur := IsSessionYoloEnabled(sid) || (hasPersisted && persisted)
		next = !cur
	}

	// Persist BEFORE flipping live state.
	_ = ctx.AppendEntry(yoloEntryType, map[string]any{
		"session_id": sid,
		"yolo_mode":  next,
	})

	yoloMu.Lock()
	if sid != "" {
		if next {
			yoloBySession[sid] = true
		} else {
			delete(yoloBySession, sid)
		}
	}
	yoloMu.Unlock()

	if cfg != nil {
		cfg.SetYolo(next || IsLaunchYoloFrozen())
	}
	return next
}

// RestoreSessionYolo re-arms a persisted per-session YOLO flag on session start/resume.
func RestoreSessionYolo(ctx sdk.Context, cfg *config.Config) bool {
	if IsLaunchYoloFrozen() {
		return false
	}
	sid := currentSessionID(ctx)
	persisted, ok := readPersistedYolo(ctx)
	if !ok {
		return false
	}
	yoloMu.Lock()
	if sid != "" {
		if persisted {
			yoloBySession[sid] = true
		} else {
			delete(yoloBySession, sid)
		}
	}
	yoloMu.Unlock()
	if cfg != nil {
		cfg.SetYolo(persisted)
	}
	return persisted
}

// TransferSessionYolo moves live YOLO bypass state from oldKey to newKey (e.g. /branch or compaction rotation)
// and persists it on the new session if active.
func TransferSessionYolo(ctx sdk.Context, oldKey, newKey string) {
	if oldKey == "" || newKey == "" || oldKey == newKey {
		return
	}
	yoloMu.Lock()
	wasEnabled := yoloBySession[oldKey]
	if wasEnabled {
		yoloBySession[newKey] = true
		delete(yoloBySession, oldKey)
	}
	yoloMu.Unlock()
	if wasEnabled {
		_ = ctx.AppendEntry(yoloEntryType, map[string]any{
			"session_id": newKey,
			"yolo_mode":  true,
		})
	}
}

func currentSessionID(ctx sdk.Context) (sid string) {
	defer func() {
		if recover() != nil {
			sid = "default"
		}
	}()
	if id, err := ctx.GetSessionID(); err == nil && strings.TrimSpace(id) != "" {
		return strings.TrimSpace(id)
	}
	return "default"
}

func readPersistedYolo(ctx sdk.Context) (val bool, found bool) {
	defer func() {
		if recover() != nil {
			val, found = false, false
		}
	}()
	rawEntries, err := ctx.GetEntries()
	if err != nil || len(rawEntries) == 0 {
		return false, false
	}
	for i := len(rawEntries) - 1; i >= 0; i-- {
		var entry struct {
			Type       string          `json:"type"`
			CustomType string          `json:"customType"`
			Data       json.RawMessage `json:"data"`
		}
		if json.Unmarshal(rawEntries[i], &entry) != nil {
			continue
		}
		if entry.CustomType != yoloEntryType && entry.Type != yoloEntryType {
			continue
		}
		var payload struct {
			YoloMode *bool `json:"yolo_mode"`
		}
		if json.Unmarshal(entry.Data, &payload) == nil && payload.YoloMode != nil {
			return *payload.YoloMode, true
		}
	}
	return false, false
}
