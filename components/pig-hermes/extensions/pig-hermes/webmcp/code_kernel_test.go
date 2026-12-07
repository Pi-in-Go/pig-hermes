package webmcp

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPersistentPythonKernelStateAndReset(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	key := "test-session:python"
	res1 := handleExecuteCodeWithRedact(ctx, map[string]any{
		"code":        "x = 41\nprint(x)",
		"language":    "python",
		"persistent":  true,
		"_kernel_key": key,
	}, 15, 65536, nil)
	if res1.IsError || !strings.Contains(res1.Content, "41") {
		t.Fatalf("first persistent cell failed: %+v", res1)
	}

	// Second call sees `x` from first call.
	res2 := handleExecuteCodeWithRedact(ctx, map[string]any{
		"code":        "print(x + 1)",
		"language":    "python",
		"persistent":  true,
		"_kernel_key": key,
	}, 15, 65536, nil)
	if res2.IsError || !strings.Contains(res2.Content, "42") {
		t.Fatalf("second persistent cell did not preserve state: %+v", res2)
	}

	// Reset clears state.
	res3 := handleExecuteCodeWithRedact(ctx, map[string]any{
		"code":        "print('x' in globals())",
		"language":    "python",
		"persistent":  true,
		"reset":       true,
		"_kernel_key": key,
	}, 15, 65536, nil)
	if res3.IsError || !strings.Contains(res3.Content, "False") {
		t.Fatalf("reset kernel did not clear globals: %+v", res3)
	}
}
