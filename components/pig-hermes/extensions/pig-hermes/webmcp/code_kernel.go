package webmcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/binutil"
	"github.com/Pi-in-Go/pig-hermes/components/pig-hermes-core/safety"
)

const (
	defaultMaxSessionKernels = 4
	defaultKernelIdleTimeout = 30 * time.Minute
)

const pythonKernelDriver = `
import io, json, sys, traceback, contextlib

_ns = {"__name__": "__main__"}
sys.stdout.reconfigure(encoding="utf-8", errors="replace")
sys.stderr.reconfigure(encoding="utf-8", errors="replace")

for _raw in sys.stdin:
    _raw = _raw.strip()
    if not _raw:
        continue
    try:
        _req = json.loads(_raw)
    except Exception as _e:
        sys.stdout.write(json.dumps({"exit_code": 1, "stdout": "", "stderr": str(_e)}) + "\n")
        sys.stdout.flush()
        continue
    if _req.get("op") == "shutdown":
        break
    _code = _req.get("code", "")
    _out = io.StringIO()
    _err = io.StringIO()
    _rc = 0
    try:
        with contextlib.redirect_stdout(_out), contextlib.redirect_stderr(_err):
            exec(compile(_code, "<cell>", "exec"), _ns, _ns)
    except SystemExit as _se:
        _rc = _se.code if isinstance(_se.code, int) else 0
    except Exception:
        _rc = 1
        traceback.print_exc(file=_err)
    sys.stdout.write(json.dumps({"exit_code": _rc, "stdout": _out.getvalue(), "stderr": _err.getvalue()}) + "\n")
    sys.stdout.flush()
`

type persistentPyKernel struct {
	mu       sync.Mutex
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	stdout   *bufio.Reader
	lastUsed time.Time
	dead     bool
}

type kernelPool struct {
	mu      sync.Mutex
	kernels map[string]*persistentPyKernel
}

var defaultKernelPool = &kernelPool{
	kernels: make(map[string]*persistentPyKernel),
}

func (p *kernelPool) getOrStart(key string, reset bool) (*persistentPyKernel, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	// Idle reaper pass.
	now := time.Now()
	for k, kern := range p.kernels {
		if now.Sub(kern.lastUsed) > defaultKernelIdleTimeout || kern.dead {
			kern.close()
			delete(p.kernels, k)
		}
	}

	if reset {
		if old, ok := p.kernels[key]; ok {
			old.close()
			delete(p.kernels, key)
		}
	}
	if existing, ok := p.kernels[key]; ok && !existing.dead {
		existing.lastUsed = now
		return existing, nil
	}

	// Pool cap eviction (LRU).
	if len(p.kernels) >= defaultMaxSessionKernels {
		var oldestKey string
		var oldestTime time.Time
		for k, kern := range p.kernels {
			if oldestKey == "" || kern.lastUsed.Before(oldestTime) {
				oldestKey = k
				oldestTime = kern.lastUsed
			}
		}
		if oldestKey != "" {
			p.kernels[oldestKey].close()
			delete(p.kernels, oldestKey)
		}
	}

	pyBin, err := binutil.FindPython3()
	if err != nil {
		return nil, fmt.Errorf("python3 not found in PATH: %w", err)
	}
	cmd := exec.Command(pyBin, "-u", "-c", pythonKernelDriver)
	cmd.Env = safety.ScrubChildEnv(os.Environ(), nil)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, err
	}
	kern := &persistentPyKernel{
		cmd:      cmd,
		stdin:    stdin,
		stdout:   bufio.NewReaderSize(stdoutPipe, 64*1024),
		lastUsed: now,
	}
	p.kernels[key] = kern
	return kern, nil
}

func (k *persistentPyKernel) close() {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.dead {
		return
	}
	k.dead = true
	if k.stdin != nil {
		_, _ = io.WriteString(k.stdin, `{"op":"shutdown"}`+"\n")
		_ = k.stdin.Close()
	}
	if k.cmd != nil && k.cmd.Process != nil {
		_ = k.cmd.Process.Kill()
		_ = k.cmd.Wait()
	}
}

type kernelCellResponse struct {
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
}

func (k *persistentPyKernel) eval(ctx context.Context, code string) (kernelCellResponse, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.dead {
		return kernelCellResponse{}, fmt.Errorf("kernel is closed")
	}
	reqLine, err := json.Marshal(map[string]any{"code": code})
	if err != nil {
		return kernelCellResponse{}, err
	}
	if _, err := k.stdin.Write(append(reqLine, '\n')); err != nil {
		k.dead = true
		return kernelCellResponse{}, err
	}

	type readRes struct {
		line string
		err  error
	}
	ch := make(chan readRes, 1)
	go func() {
		l, e := k.stdout.ReadString('\n')
		ch <- readRes{line: l, err: e}
	}()

	select {
	case <-ctx.Done():
		k.dead = true
		if k.cmd != nil && k.cmd.Process != nil {
			_ = k.cmd.Process.Kill()
		}
		return kernelCellResponse{}, ctx.Err()
	case r := <-ch:
		if r.err != nil {
			k.dead = true
			return kernelCellResponse{}, r.err
		}
		k.lastUsed = time.Now()
		var resp kernelCellResponse
		if err := json.Unmarshal([]byte(strings.TrimSpace(r.line)), &resp); err != nil {
			return kernelCellResponse{}, err
		}
		return resp, nil
	}
}
