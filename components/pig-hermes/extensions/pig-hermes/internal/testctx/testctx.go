// Package testctx provides a real host-backed sdk.Context over net.Pipe() for
// unit tests, so product code never needs recover() guards for a zero Context.
package testctx

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"testing"
	"time"

	sdk "github.com/Pi-in-Go/PiG/extensions/sdk"
)

// ProjectTrustState mirrors PiG's three-state project trust model for tests.
type ProjectTrustState string

const (
	ProjectTrustStateTrusted   ProjectTrustState = "trusted"
	ProjectTrustStateRefused   ProjectTrustState = "refused"
	ProjectTrustStateUndecided ProjectTrustState = "undecided"
)

// New starts an in-memory sdk.Extension over net.Pipe() with a minimal fake
// host responding to host RPCs with safe empty defaults, returning a real
// sdk.Context wired to that host. The connection shuts down on t.Cleanup.
func New(t *testing.T, cwd string) sdk.Context {
	return NewWithTrustState(t, cwd, ProjectTrustStateUndecided, false)
}

// NewWithTrust is like New but configures the fake host's isProjectTrusted reply
// ("trusted" when hostTrusted, "refused" otherwise).
func NewWithTrust(t *testing.T, cwd string, hostTrusted bool) sdk.Context {
	state := ProjectTrustStateRefused
	if hostTrusted {
		state = ProjectTrustStateTrusted
	}
	return NewWithTrustState(t, cwd, state, false)
}

// NewWithTrustState starts a fake host answering isProjectTrusted / projectTrustState
// according to state, or returning an RPC error when state == "" or undecided.
// hasUI sets the ready frame's state.hasUI flag.
func NewWithTrustState(t *testing.T, cwd string, state ProjectTrustState, hasUI bool) sdk.Context {
	t.Helper()
	if cwd == "" {
		cwd = t.TempDir()
	}
	extConn, hostConn := net.Pipe()
	ext := sdk.New("pig-hermes-test")
	ctxCh := make(chan sdk.Context, 1)
	releaseCh := make(chan struct{})
	ext.Command("__test_ctx", "capture test context", func(ctx sdk.Context, _ string) error {
		ctxCh <- ctx
		<-releaseCh
		return nil
	})
	done := make(chan error, 1)
	go func() {
		done <- ext.RunWithConn(extConn)
	}()

	readFrame := func() ([]byte, error) {
		var hdr [4]byte
		if _, err := io.ReadFull(hostConn, hdr[:]); err != nil {
			return nil, err
		}
		buf := make([]byte, binary.BigEndian.Uint32(hdr[:]))
		if _, err := io.ReadFull(hostConn, buf); err != nil {
			return nil, err
		}
		return buf, nil
	}
	writeFrame := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], uint32(len(b)))
		if _, err := hostConn.Write(hdr[:]); err != nil {
			return err
		}
		_, err = hostConn.Write(b)
		return err
	}

	// Read register frame.
	if _, err := readFrame(); err != nil {
		t.Fatalf("testctx: read register frame: %v", err)
	}
	// Send ready frame.
	if err := writeFrame(map[string]any{
		"type": "ready",
		"ready": map[string]any{
			"cwd":   cwd,
			"width": 120,
			"state": map[string]any{
				"hasUI": hasUI,
			},
		},
	}); err != nil {
		t.Fatalf("testctx: write ready frame: %v", err)
	}

	// Background host loop answering RPCs and dispatching the command response.
	go func() {
		for {
			raw, err := readFrame()
			if err != nil {
				return
			}
			var env struct {
				Type string `json:"type"`
				ID   string `json:"id"`
				Call *struct {
					Method string `json:"method"`
				} `json:"call"`
			}
			if json.Unmarshal(raw, &env) != nil {
				continue
			}
			if env.Type == "call" && env.Call != nil {
				var res any = map[string]any{}
				var rpcErr string
				switch env.Call.Method {
				case "getSessionID":
					res = map[string]any{"sessionId": "test-session"}
				case "getEntries":
					res = map[string]any{"entries": []any{}}
				case "getAllTools":
					res = map[string]any{"tools": []any{}}
				case "getActiveTools":
					res = map[string]any{"tools": []string{}}
				case "isProjectTrusted":
					switch state {
					case ProjectTrustStateTrusted:
						res = map[string]any{"trusted": true}
					case ProjectTrustStateRefused:
						res = map[string]any{"trusted": false}
					default:
						rpcErr = "project trust undecided"
					}
				case "projectTrustState":
					if state == "" {
						rpcErr = "unknown method: projectTrustState"
					} else {
						res = map[string]any{"state": string(state)}
					}
				}
				callRes := map[string]any{"result": res}
				if rpcErr != "" {
					callRes = map[string]any{"error": rpcErr}
				}
				_ = writeFrame(map[string]any{
					"type":        "call_result",
					"id":          env.ID,
					"call_result": callRes,
				})
			}
		}
	}()

	// Invoke __test_ctx to obtain a live sdk.Context.
	if err := writeFrame(map[string]any{
		"type": "request",
		"id":   "req-test-ctx",
		"request": map[string]any{
			"method": "command",
			"tool":   "__test_ctx",
			"args":   "",
		},
	}); err != nil {
		t.Fatalf("testctx: write command request: %v", err)
	}

	var ctx sdk.Context
	select {
	case ctx = <-ctxCh:
	case <-time.After(5 * time.Second):
		t.Fatalf("testctx: timed out waiting for sdk.Context")
	}

	t.Cleanup(func() {
		close(releaseCh)
		_ = writeFrame(map[string]any{
			"type":     "shutdown",
			"shutdown": map[string]any{"reason": "test"},
		})
		_ = hostConn.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	})
	return ctx
}
