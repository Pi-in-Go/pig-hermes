package toolpolicy

import "testing"

func TestParseRulesAndStrictestWins(t *testing.T) {
	rules, err := ParseRules(map[string]string{
		"send_message":             "allow",
		"send_*":                   "ask",
		"send_message(to=bad@*)":   "deny",
		"send_message(to=alice@*)": "allow",
		"web_search":               "allow",
	})
	if err != nil {
		t.Fatalf("ParseRules: %v", err)
	}
	if verb, _, matched := Evaluate(rules, "send_message", map[string]any{"to": "ok@example.com"}); verb != "ask" || len(matched) < 2 {
		t.Fatalf("allow + ask should resolve to strictest ask, got verb=%q matched=%v", verb, matched)
	}
	if verb, _, _ := Evaluate(rules, "send_message", map[string]any{"to": "bad@example.com"}); verb != "deny" {
		t.Fatalf("targeted deny should win, got %q", verb)
	}
	if verb, _, _ := Evaluate(rules, "send_message", map[string]any{"to": "Alice <alice@example.com>"}); verb != "ask" {
		t.Fatalf("specific allow must not loosen broader ask, got %q", verb)
	}
	if verb, _, _ := Evaluate(rules, "web_search", map[string]any{"query": "x"}); verb != "allow" {
		t.Fatalf("web_search allow expected, got %q", verb)
	}
	if verb, _, _ := Evaluate(rules, "read_file", map[string]any{"path": "x"}); verb != "" {
		t.Fatalf("unmatched tool should have no verb, got %q", verb)
	}
}

func TestTargetedRuleMatchesRecipientListAndNestedArgs(t *testing.T) {
	rules, err := ParseRules(map[string]string{
		"send_message(to=blocked@*)": "deny",
		"mcp_gmail_*":                "deny",
	})
	if err != nil {
		t.Fatal(err)
	}
	if verb, _, _ := Evaluate(rules, "send_message", map[string]any{
		"to": "ok@a.example, Bob <blocked@b.example>",
	}); verb != "deny" {
		t.Fatalf("recipient list should match targeted deny, got %q", verb)
	}
	if verb, _, _ := Evaluate(rules, "mcp_gmail_send", map[string]any{}); verb != "deny" {
		t.Fatalf("mcp glob should match, got %q", verb)
	}
	if verb, _, _ := Evaluate(rules, "send_message", map[string]any{
		"to": []any{"ok@a.example", map[string]any{"address": "blocked@b.example"}},
	}); verb != "deny" {
		t.Fatalf("nested argument values should match targeted deny, got %q", verb)
	}
}

func TestSendMessageActionDefaultAndExplain(t *testing.T) {
	rules, err := ParseRules(map[string]string{
		"send_message(action=send)": "ask",
	})
	if err != nil {
		t.Fatal(err)
	}
	if verb, _, _ := Evaluate(rules, "send_message", map[string]any{}); verb != "ask" {
		t.Fatalf("missing action should read as send, got %q", verb)
	}
	if verb, _, _ := Evaluate(rules, "send_message", map[string]any{"action": "list"}); verb != "" {
		t.Fatalf("list action should not match send rule, got %q", verb)
	}
	payload := Explain(rules, "send_message", map[string]any{"action": "send"})
	if payload["verdict"] != "ask" {
		t.Fatalf("Explain verdict = %v, want ask", payload["verdict"])
	}
	if deciding, _ := payload["deciding_rules"].([]string); len(deciding) != 1 || deciding[0] != "send_message(action=send)" {
		t.Fatalf("Explain deciding_rules = %v", payload["deciding_rules"])
	}
}

func TestMalformedRulesFailClosed(t *testing.T) {
	if _, err := ParseRules(map[string]string{"terminal": "maybe"}); err == nil {
		t.Fatal("expected invalid verb error")
	}
	if _, err := ParseRules(map[string]string{"send_message(bad": "deny"}); err == nil {
		t.Fatal("expected malformed targeted rule error")
	}
	if _, err := ParseRules(map[string]string{"tool[": "deny"}); err == nil {
		t.Fatal("expected invalid glob error")
	}
}
