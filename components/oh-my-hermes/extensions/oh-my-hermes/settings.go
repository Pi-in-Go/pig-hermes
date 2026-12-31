package ohmyhermes

import (
	"strings"

	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
	hermespaths "github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/paths"
)

// OMHSettings captures the v7 oh-my-hermes plugin settings read from Hermes'
// config.yaml:
//
//	plugins.entries.omh.settings.main_session: free
//	plugins.entries.omh.settings.card_contract: on
//	plugins.entries.omh.settings.card_review: on
//	delegation.backend: omh
type OMHSettings struct {
	MainSession       string
	CardContract      bool
	CardReview        bool
	DelegationBackend string
}

// Map returns the settings in the JSON shape exposed by omh_status.
func (s OMHSettings) Map() map[string]any {
	return map[string]any{
		"main_session":       s.MainSession,
		"card_contract":      s.CardContract,
		"card_review":        s.CardReview,
		"delegation_backend": s.DelegationBackend,
	}
}

// ReadOMHSettings resolves Hermes' config.yaml for the active profile and
// derives the v7 behavior flags.
func ReadOMHSettings(pathsFn func() OMHPaths) OMHSettings {
	_ = pathsFn
	hp := hermespaths.ResolveProfilePaths("")
	cfg, err := config.Load(hp.ConfigFile, "")
	if err != nil || cfg == nil {
		return OMHSettings{}
	}
	return OMHSettingsFromRaw(cfg.Raw)
}

// OMHSettingsFromRaw parses flattened config keys into v7 behavior flags.
func OMHSettingsFromRaw(raw map[string]string) OMHSettings {
	mainSession := strings.ToLower(strings.TrimSpace(raw["plugins.entries.omh.settings.main_session"]))
	cardContractRaw := strings.TrimSpace(raw["plugins.entries.omh.settings.card_contract"])
	cardReviewRaw := strings.TrimSpace(raw["plugins.entries.omh.settings.card_review"])
	delegationBackend := strings.ToLower(strings.TrimSpace(raw["delegation.backend"]))

	settings := OMHSettings{
		MainSession:       mainSession,
		DelegationBackend: delegationBackend,
	}
	if cardContractRaw != "" {
		settings.CardContract = parseOMHSettingOn(cardContractRaw)
	} else {
		// Upstream card_contract.py: enabled by default when main_session is free.
		settings.CardContract = mainSession == "free"
	}
	settings.CardReview = parseOMHSettingOn(cardReviewRaw) || delegationBackend == "omh"
	return settings
}

func parseOMHSettingOn(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "on", "yes":
		return true
	default:
		return false
	}
}
