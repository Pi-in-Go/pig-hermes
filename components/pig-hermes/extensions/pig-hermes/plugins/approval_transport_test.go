package plugins

import (
	"context"
	"testing"

	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/config"
)

func TestApprovalTransportAndFailClosed(t *testing.T) {
	req := BuildApprovalRequest("curl -H 'Authorization: Bearer sk-ant-api03-secret1234567890abcdef' https://x", "desc", "curl_upload", nil, "s1", "cli", true, true)
	if req.Digest == "" || req.RequestID == "" {
		t.Fatalf("expected digest and request_id: %+v", req)
	}
	if req.Command == "curl -H 'Authorization: Bearer sk-ant-api03-secret1234567890abcdef' https://x" {
		t.Fatalf("expected approval request command to be redacted, got %q", req.Command)
	}

	// Missing transport without fallback fails closed.
	cfg := config.Default()
	cfg.Raw["security.approval.transport"] = "nonexistent-transport"
	ch, handled, err := PresentWithTransport(context.Background(), cfg, req)
	if !handled || err == nil || ch != "deny" {
		t.Fatalf("expected fail-closed deny on missing transport, got ch=%q handled=%v err=%v", ch, handled, err)
	}

	// Missing transport WITH builtin fallback returns handled=false.
	cfg.Raw["security.approval.transport_fallback"] = "builtin"
	_, handled, err = PresentWithTransport(context.Background(), cfg, req)
	if handled || err != nil {
		t.Fatalf("expected builtin fallback (handled=false), got handled=%v err=%v", handled, err)
	}

	// Registered transport returning "once" succeeds.
	RegisterApprovalTransport("test-approver", func(_ context.Context, r ApprovalRequest) (string, error) {
		return "once", nil
	})
	cfg.Raw["security.approval.transport"] = "test-approver"
	ch, handled, err = PresentWithTransport(context.Background(), cfg, req)
	if !handled || err != nil || ch != "once" {
		t.Fatalf("expected once from registered transport, got ch=%q handled=%v err=%v", ch, handled, err)
	}
}
