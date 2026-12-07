package surface

import (
	"strings"
	"testing"

	sdk "github.com/MichaelKinsy/PiG/extensions/sdk"
)

func TestWrapHermesAutocompleteProviderOrderingAndUpstreamScoring(t *testing.T) {
	base := &sdk.AutocompleteProvider{
		GetSuggestions: func(_ sdk.Context, _ []string, _, _ int, _ bool) (*sdk.AutocompleteSuggestions, error) {
			return &sdk.AutocompleteSuggestions{
				Prefix: "/",
				Items: []sdk.AutocompleteItem{
					{Value: "settings", Label: "settings", Description: "Open settings menu"},
					{Value: "clear", Label: "clear", Description: "Clear screen"},
					{Value: "memory", Label: "memory", Description: "[t] Show, add, or clear bounded MEMORY.md & USER.md gauges"},
					{Value: "model", Label: "model", Description: "<provider/model> — Select model"},
					{Value: "status", Label: "status", Description: "Show session, model, token, and context info"},
					{Value: "new", Label: "new", Description: "Start a new session"},
					{Value: "reset", Label: "reset", Description: "Reset session"},
					{Value: "save", Label: "save", Description: "Export session"},
				},
			}, nil
		},
	}

	wrapped := WrapHermesAutocompleteProvider(base)
	sugg, err := wrapped.GetSuggestions(sdk.Context{}, []string{"/"}, 0, 1, false)
	if err != nil || sugg == nil {
		t.Fatalf("GetSuggestions(/): sugg=%v err=%v", sugg, err)
	}
	// Upstream bare / order: GATEWAY_KNOWN_COMMANDS first (new, reset, save, status, model, memory),
	// then cli_only (clear), then PiG settings.
	wantOrder := []string{"new", "reset", "save", "status", "model", "memory", "clear", "settings"}
	for i, want := range wantOrder {
		if sugg.Items[i].Value != want {
			t.Fatalf("item[%d] = %q, want %q (all=%+v)", i, sugg.Items[i].Value, want, sugg.Items)
		}
	}
	if !strings.Contains(sugg.Items[0].Description, "(usage: /new [name])") {
		t.Fatalf("expected upstream usage suffix on /new, got %q", sugg.Items[0].Description)
	}
	if !strings.Contains(sugg.Items[1].Description, "(alias for /new)") {
		t.Fatalf("expected upstream alias suffix on /reset, got %q", sugg.Items[1].Description)
	}

	filtered, err := wrapped.GetSuggestions(sdk.Context{}, []string{"/mo"}, 0, 3, false)
	if err != nil || filtered == nil || len(filtered.Items) == 0 {
		t.Fatalf("GetSuggestions(/mo): filtered=%v err=%v", filtered, err)
	}
	if filtered.Items[0].Value != "model" {
		t.Fatalf("expected /mo top item = model, got %q", filtered.Items[0].Value)
	}
	for _, it := range filtered.Items {
		if it.Value == "save" || it.Value == "new" {
			t.Fatalf("/mo must not match %q (no substring 'mo' in name or desc)", it.Value)
		}
	}
}
